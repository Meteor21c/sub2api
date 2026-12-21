package repository

import (
	"context"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestCatalogProbeSchedulerProjection(t *testing.T) {
	snap := map[string]any{"paused": map[string]any{"b": true}, "until": time.Now().Add(time.Hour).Format(time.RFC3339), "seen": map[string]any{"a": true}, "pending": []string{"new"}}
	a := service.Account{ID: 1, Status: service.StatusActive, Platform: service.PlatformAnthropic, Type: service.AccountTypeAPIKey, Schedulable: true,
		Credentials: map[string]any{"model_mapping": map[string]any{"alias": "b", "a": "a"}},
		Extra:       map[string]any{service.CatalogProbeEnabledKey: true, service.CatalogProbeKey: snap}}
	projected := buildSchedulerMetadataAccount(a)
	require.False(t, projected.IsSchedulableForModel("alias"))
	require.True(t, projected.IsSchedulableForModel("a"))
	require.Len(t, projected.Extra[service.CatalogProbeKey], 2)
	require.Len(t, snap, 4)
}

func TestCatalogProbeAtomicWrite(t *testing.T) {
	for _, rows := range []int64{0, 1} {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
		t.Cleanup(func() { _ = client.Close() })
		repo := newAccountRepositoryWithSQL(client, db, nil)
		a := &service.Account{ID: 1, Platform: service.PlatformAnthropic, Credentials: map[string]any{}, Extra: map[string]any{service.CatalogProbeEnabledKey: true}}
		mock.ExpectBegin()
		mock.ExpectExec("(?s)UPDATE accounts SET extra=jsonb_set.*credentials=.*upstream_catalog_probe_enabled.*anthropic_apikey_auth_scheme").
			WithArgs(sqlmock.AnyArg(), a.ID, a.Platform, "{}", nil, "null", "").WillReturnResult(sqlmock.NewResult(0, rows))
		if rows == 1 {
			mock.ExpectExec("INSERT INTO scheduler_outbox").WillReturnResult(sqlmock.NewResult(1, 1))
			mock.ExpectCommit()
		} else {
			mock.ExpectRollback()
		}
		require.NoError(t, repo.SaveCatalogProbe(context.Background(), a, &service.CatalogProbeSnapshot{Status: "ok"}))
		require.NoError(t, mock.ExpectationsWereMet())
	}
}

func TestBusinessCatalogMappingCommitRequiresMatchingAccount(t *testing.T) {
	for _, rows := range []int64{0, 1} {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
		t.Cleanup(func() { _ = client.Close() })
		repo := newAccountRepositoryWithSQL(client, db, nil)
		a := &service.Account{ID: 11, Platform: service.PlatformAnthropic, Credentials: map[string]any{"api_key": "fixture"}, Extra: map[string]any{service.CatalogProbeEnabledKey: true}}
		mock.ExpectBegin()
		mock.ExpectExec("(?s)UPDATE accounts SET extra=jsonb_set.*credentials=jsonb_set.*model_mapping.*WHERE id=.*credentials=.*upstream_catalog_probe_enabled.*anthropic_apikey_auth_scheme").
			WithArgs(sqlmock.AnyArg(), a.ID, a.Platform, `{"api_key":"fixture"}`, nil, "null", "", `{"claude-test":"claude-test"}`).WillReturnResult(sqlmock.NewResult(0, rows))
		if rows == 1 {
			mock.ExpectExec("INSERT INTO scheduler_outbox").WillReturnResult(sqlmock.NewResult(1, 1))
			mock.ExpectCommit()
		} else {
			mock.ExpectRollback()
		}
		err = repo.WriteBusinessCatalog(context.Background(), a, &service.CatalogProbeSnapshot{Status: "ok"}, map[string]any{"claude-test": "claude-test"})
		if rows == 1 {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, service.ErrCatalogChanged)
		}
		require.NoError(t, mock.ExpectationsWereMet())
	}
}
