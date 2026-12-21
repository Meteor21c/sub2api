package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type catalogActionStore struct {
	AccountRepository
	account *Account
	saved   *CatalogProbeSnapshot
	mapping map[string]any
	err     error
}

func (r *catalogActionStore) GetByID(_ context.Context, id int64) (*Account, error) {
	if id != r.account.ID {
		return nil, ErrAccountNotFound
	}
	return r.account, nil
}
func (r *catalogActionStore) FindByExtraField(_ context.Context, _ string, _ any) ([]Account, error) {
	disabled := *r.account
	disabled.ID = 2
	disabled.Schedulable = false
	media := *r.account
	media.ID = 3
	media.Credentials = map[string]any{"model_mapping": map[string]any{"gpt-image-2": "gpt-image-2"}}
	return []Account{*r.account, disabled, media}, nil
}
func (r *catalogActionStore) WriteBusinessCatalog(_ context.Context, _ *Account, s *CatalogProbeSnapshot, m map[string]any) error {
	if r.err != nil {
		return r.err
	}
	r.mapping = m
	r.saved = s
	return nil
}

const catalogNewList = `{"data":[{"id":"gpt-6"},{"id":"gpt-6.3-sol"},{"id":"gpt-image-2.6"},{"id":"grok-imagine-video"},{"id":"gemini-3-pro-image"},{"id":"seedance-2.0"}]}`

func catalogActionFixture(t *testing.T, body string) (*UpstreamBillingProbeService, *catalogActionStore, *httpUpstreamRecorder, *CatalogSyncRequest) {
	t.Helper()
	a := probeFixture()
	a.Platform = PlatformOpenAI
	a.Name = "text"
	a.Credentials["model_mapping"] = map[string]any{"gpt-6": "gpt-6", "gpt-5.6": "gpt-5.6", "local-alias": "gpt-6", "legacy-image": "gpt-image-2"}
	a.Extra["billing_secret"] = "fixture-sensitive"
	now := time.Now().UTC().Truncate(time.Second)
	observeCatalog(t, a, `{"data":[{"id":"gpt-6"},{"id":"gpt-5.6"}]}`, now.Add(-90*time.Minute))
	snap := observeCatalog(t, a, catalogNewList, now.Add(-30*time.Minute))
	store := &catalogActionStore{account: a}
	transport := &httpUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}}
	svc := NewUpstreamBillingProbeService(store, &AccountTestService{cfg: upstreamModelSyncTestConfig(), httpUpstream: transport}, nil)
	t.Cleanup(svc.Stop)
	svc.now = func() time.Time { return now }
	return svc, store, transport, &CatalogSyncRequest{CheckedAt: snap.CheckedAt, Added: []string{"gpt-6.3-sol"}, Removed: []string{"gpt-5.6"}}
}

func TestBusinessCatalogScopedListAndSync(t *testing.T) {
	svc, store, httpClient, req := catalogActionFixture(t, catalogNewList)
	rows, err := svc.BusinessCatalog(context.Background())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Empty(t, httpClient.requests)
	row := rows[0]
	require.Equal(t, 2, row.Count)
	require.Equal(t, req.Added, row.Added)
	require.Equal(t, req.Removed, row.Removed)
	require.Len(t, row.Changes, 1)
	require.Equal(t, req.Added, row.Changes[0].Added)
	require.Equal(t, req.Removed, row.Changes[0].Removed)
	data, err := json.Marshal(row)
	require.NoError(t, err)
	for _, forbidden := range []string{"image", "video", "seedance", "secret", "fixture", "api_key", "example.com"} {
		require.NotContains(t, string(data), forbidden)
	}
	result, err := svc.CheckBusinessCatalog(context.Background(), 1, req)
	require.NoError(t, err)
	require.Len(t, httpClient.requests, 1)
	require.Equal(t, "GET", httpClient.lastReq.Method)
	require.Equal(t, map[string]any{"gpt-6": "gpt-6", "local-alias": "gpt-6", "legacy-image": "gpt-image-2", "gpt-6.3-sol": "gpt-6.3-sol"}, store.mapping)
	require.Contains(t, store.account.Credentials["model_mapping"], "gpt-5.6")
	require.Empty(t, result.Added)
	require.Empty(t, result.Removed)
	require.NotEmpty(t, result.SyncedAt)
	require.Len(t, result.Changes, 2)
	require.True(t, result.Changes[0].Synced)
	require.Equal(t, req.Added, result.Changes[0].Added)
	require.Equal(t, req.Removed, result.Changes[0].Removed)
	require.Equal(t, row.Changes, result.Changes[1:])
	require.Equal(t, row.NextAt, result.NextAt)
}

func TestBusinessCatalogOnlyAppliesSelectedModels(t *testing.T) {
	for _, mode := range []string{"add", "remove", "both"} {
		t.Run(mode, func(t *testing.T) {
			const upstream = `{"data":[{"id":"gpt-6"},{"id":"gpt-5"},{"id":"gpt-6.3-sol"},{"id":"gpt-6.4"}]}`
			svc, store, _, req := catalogActionFixture(t, upstream)
			mapping, ok := store.account.Credentials["model_mapping"].(map[string]any)
			require.True(t, ok)
			mapping["gpt-5"] = "gpt-5"
			mapping["gpt-4"] = "gpt-4"
			snap := observeCatalog(t, store.account, upstream, svc.now().Add(-time.Minute))
			req.CheckedAt = snap.CheckedAt
			if mode == "add" {
				req.Removed = nil
			}
			if mode == "remove" {
				req.Added = nil
			}
			row, err := svc.CheckBusinessCatalog(context.Background(), 1, req)
			require.NoError(t, err)
			require.Equal(t, "gpt-4", store.mapping["gpt-4"])
			require.NotContains(t, store.mapping, "gpt-6.4")
			require.Equal(t, "gpt-6", store.mapping["local-alias"])
			require.Equal(t, "gpt-image-2", store.mapping["legacy-image"])
			require.Contains(t, row.Added, "gpt-6.4")
			require.Contains(t, row.Removed, "gpt-4")
			_, added := store.mapping["gpt-6.3-sol"]
			_, retained := store.mapping["gpt-5.6"]
			require.Equal(t, mode != "remove", added)
			require.Equal(t, mode == "add", retained)
			require.Len(t, row.Changes, len(snap.Changes)+1)
			require.Equal(t, CatalogChange{At: row.CheckedAt, Synced: true, Added: req.Added, Removed: req.Removed}, row.Changes[0])
			require.Equal(t, snap.Changes, row.Changes[1:])
			// The next hourly probe must keep unselected differences pending.
			store.account.Credentials["model_mapping"] = store.mapping
			store.account.Extra[CatalogProbeKey] = store.saved
			again := evaluateCatalog(store.account, []byte(upstream), svc.now().Add(time.Hour))
			require.Equal(t, row.Added, again.Pending)
			require.Equal(t, row.Removed, again.Missing)
			require.Equal(t, row.Changes, again.Changes)
		})
	}
}

func TestBusinessCatalogRejectsInvalidSelections(t *testing.T) {
	for _, selection := range []CatalogSyncRequest{
		{},
		{Added: []string{"gpt-6.3-sol", "gpt-6.3-sol"}},
		{Removed: []string{"gpt-5.6", "gpt-5.6"}},
		{Added: []string{"gpt-5.6"}},
		{Removed: []string{"gpt-6.3-sol"}},
		{Removed: []string{"local-alias"}},
		{Added: []string{"gpt-6.3-sol"}, Removed: []string{"gpt-6"}},
	} {
		svc, store, client, req := catalogActionFixture(t, catalogNewList)
		selection.CheckedAt = req.CheckedAt
		_, err := svc.CheckBusinessCatalog(context.Background(), 1, &selection)
		require.ErrorIs(t, err, ErrCatalogChanged)
		require.Empty(t, client.requests)
		require.Nil(t, store.saved)
		require.Nil(t, store.mapping)
	}
	// A different unselected item changed after preview. Do not accept the old selection.
	svc, store, _, req := catalogActionFixture(t, `{"data":[{"id":"gpt-6"},{"id":"gpt-6.3-sol"},{"id":"gpt-5.6"}]}`)
	req.Removed = nil
	_, err := svc.CheckBusinessCatalog(context.Background(), 1, req)
	require.ErrorIs(t, err, ErrCatalogChanged)
	require.Nil(t, store.mapping)
	require.NotNil(t, store.saved)
}

func TestBusinessCatalogRejectsStaleOrUnsafeSync(t *testing.T) {
	for _, body := range []string{"", `{"data":[]}`, `{"data":[{"id":"gpt-6"}],"has_more":true}`, `{"data":[{"id":"unknown"}]}`, `{"data":[{"id":"gpt-6"},{"id":"gpt-6.4"}]}`, `{"data":[{"id":"gpt-image-2"}]}`} {
		svc, r, _, req := catalogActionFixture(t, body)
		_, err := svc.CheckBusinessCatalog(context.Background(), 1, req)
		require.ErrorIs(t, err, ErrCatalogChanged)
		require.Nil(t, r.mapping)
		require.NotNil(t, r.saved)
		if r.saved.Status != "ok" {
			require.Equal(t, []string{"gpt-6", "gpt-6.3-sol"}, r.saved.Models)
			require.Len(t, r.saved.Changes, 1)
		}
	}
	svc, r, client, req := catalogActionFixture(t, catalogNewList)
	req.Added = append(req.Added, "gpt-image-2")
	_, err := svc.CheckBusinessCatalog(context.Background(), 1, req)
	require.ErrorIs(t, err, ErrCatalogChanged)
	req.Added = req.Added[:1]
	req.CheckedAt = "stale"
	_, err = svc.CheckBusinessCatalog(context.Background(), 1, req)
	require.ErrorIs(t, err, ErrCatalogChanged)
	r.account.Schedulable = false
	_, err = svc.CheckBusinessCatalog(context.Background(), 1, nil)
	require.ErrorIs(t, err, ErrCatalogUnavailable)
	require.Empty(t, client.requests)
	require.Nil(t, r.saved)
}

func TestBusinessCatalogLegacyBaselineAndAliasProtection(t *testing.T) {
	a := probeFixture()
	a.Credentials["model_mapping"] = map[string]any{"gpt-6": "gpt-6", "alias": "gpt-5"}
	a.Extra[CatalogProbeKey] = map[string]any{"status": "ok", "count": 4, "pending": []string{"gpt-image-2", "gpt-6.3-sol", "grok-imagine"}, "missing": []string{"gpt-5"}}
	prev := savedCatalog(a)
	require.Equal(t, []string{"gpt-6", "gpt-6.3-sol"}, prev.Models)
	row := catalogRow(a, prev, time.Now())
	require.Empty(t, row.Changes)
	require.Empty(t, row.Removed)
	require.Equal(t, []string{"gpt-5"}, row.Protected)
	require.Equal(t, []string{"gpt-6.3-sol"}, row.Added)
	mapping, ok := a.Credentials["model_mapping"].(map[string]any)
	require.True(t, ok)
	mapping["gpt-*"] = "any"
	row = catalogRow(a, prev, time.Now())
	require.Empty(t, row.Added)
	require.Empty(t, row.Removed)
}

func TestBusinessCatalogManualProbeDoesNotWriteMappings(t *testing.T) {
	svc, r, _, _ := catalogActionFixture(t, catalogNewList)
	result, err := svc.CheckBusinessCatalog(context.Background(), 1, nil)
	require.NoError(t, err)
	require.Equal(t, "ok", result.Status)
	require.Nil(t, r.mapping)
	require.NotNil(t, r.saved)
	require.Empty(t, result.SyncedAt)
}
