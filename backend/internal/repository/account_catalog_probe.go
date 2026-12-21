package repository

import (
	"context"
	"encoding/json"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// The probe writes UTC RFC3339 seconds only, so text order is chronological.
// Hydrate only one due account, including its configured proxy.
func (r *accountRepository) NextCatalogProbeAccount(ctx context.Context, now time.Time) (*service.Account, error) {
	rows, err := r.sql.QueryContext(ctx, `
 SELECT id FROM accounts
 WHERE deleted_at IS NULL AND status='active' AND schedulable AND type='apikey'
   AND extra @> '{"upstream_catalog_probe_enabled":true}'::jsonb
   AND (NOT auto_pause_on_expired OR expires_at IS NULL OR expires_at > NOW())
   AND COALESCE(extra #>> '{upstream_catalog_probe,next_at}','') <= $1
 ORDER BY extra #>> '{upstream_catalog_probe,next_at}' NULLS FIRST, id
 LIMIT 1`, now.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return nil, rows.Err()
	}
	var id int64
	if err := rows.Scan(&id); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	account, err := r.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	snap, _ := account.Extra[service.CatalogProbeKey].(map[string]any)
	if next, _ := snap["next_at"].(string); next > now.UTC().Format(time.RFC3339) {
		return nil, nil
	}
	return account, nil
}

// Compare credentials, proxy, auth scheme and the previous observation under
// the same transaction as the outbox write. Never replace unrelated extra keys.
func (r *accountRepository) SaveCatalogProbe(ctx context.Context, a *service.Account, snap *service.CatalogProbeSnapshot) error {
	credentials, err := json.Marshal(normalizeJSONMap(a.Credentials))
	if err != nil {
		return err
	}
	payload, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	previous, err := json.Marshal(a.Extra[service.CatalogProbeKey])
	if err != nil {
		return err
	}
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	client := tx.Client()
	match, err := lockAndMatchProbeProxyIdentity(ctx, client, a)
	if err != nil || !match {
		return err
	}
	auth, _ := a.Extra["anthropic_apikey_auth_scheme"].(string)
	result, err := client.ExecContext(ctx, `
 UPDATE accounts SET extra=jsonb_set(extra,'{upstream_catalog_probe}',$1::jsonb),updated_at=NOW()
 WHERE id=$2 AND deleted_at IS NULL AND status='active' AND schedulable AND type='apikey'
   AND platform=$3 AND credentials=$4::jsonb AND proxy_id IS NOT DISTINCT FROM $5
   AND extra @> '{"upstream_catalog_probe_enabled":true}'::jsonb
   AND COALESCE(extra->'upstream_catalog_probe','null'::jsonb)=$6::jsonb
   AND COALESCE(extra->>'anthropic_apikey_auth_scheme','')=$7`,
		string(payload), a.ID, a.Platform, string(credentials), a.ProxyID, string(previous), auth)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	if err := enqueueSchedulerOutbox(ctx, client, service.SchedulerOutboxEventAccountChanged, &a.ID, nil, nil); err != nil {
		return err
	}
	return tx.Commit()
}
