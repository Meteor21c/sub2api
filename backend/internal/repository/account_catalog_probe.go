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
	err := r.WriteBusinessCatalog(ctx, a, snap, nil)
	if err == service.ErrCatalogChanged {
		return nil // another worker or an admin won the race
	}
	return err
}

func (r *accountRepository) WriteBusinessCatalog(ctx context.Context, a *service.Account, snap *service.CatalogProbeSnapshot, mapping map[string]any) error {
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
	if err != nil {
		return err
	}
	if !match {
		return service.ErrCatalogChanged
	}
	auth, _ := a.Extra["anthropic_apikey_auth_scheme"].(string)
	args := []any{string(payload), a.ID, a.Platform, string(credentials), a.ProxyID, string(previous), auth}
	setMapping := ""
	if mapping != nil {
		if len(mapping) == 0 || snap.Status != "ok" {
			return service.ErrCatalogUnavailable
		}
		encoded, err := json.Marshal(mapping)
		if err != nil {
			return err
		}
		args = append(args, string(encoded))
		setMapping = ", credentials=jsonb_set(credentials, '{model_mapping}', $8::jsonb)"
	}
	result, err := client.ExecContext(ctx, `
 UPDATE accounts SET extra=jsonb_set(extra,'{upstream_catalog_probe}',$1::jsonb),updated_at=NOW()`+setMapping+`
 WHERE id=$2 AND deleted_at IS NULL AND status='active' AND schedulable AND type='apikey'
   AND (NOT auto_pause_on_expired OR expires_at IS NULL OR expires_at > NOW())
   AND platform=$3 AND credentials=$4::jsonb AND proxy_id IS NOT DISTINCT FROM $5
   AND extra @> '{"upstream_catalog_probe_enabled":true}'::jsonb
   AND COALESCE(extra->'upstream_catalog_probe','null'::jsonb)=$6::jsonb
   AND COALESCE(extra->>'anthropic_apikey_auth_scheme','')=$7`,
		args...)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return service.ErrCatalogChanged
	}
	if err := enqueueSchedulerOutbox(ctx, client, service.SchedulerOutboxEventAccountChanged, &a.ID, nil, nil); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if mapping != nil {
		r.syncSchedulerAccountSnapshotDetached(ctx, a.ID)
	}
	return nil
}
