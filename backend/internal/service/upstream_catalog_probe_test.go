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

const catalogFull = `{"data":[{"id":"a"},{"id":"b"},{"id":"new"}]}`
const catalogWithoutB = `{"data":[{"id":"a"},{"id":"new"}]}`

func probeFixture() *Account {
	return &Account{ID: 1, Status: StatusActive, Type: AccountTypeAPIKey, Platform: PlatformAnthropic, Schedulable: true,
		Credentials: map[string]any{"base_url": "https://example.com", "api_key": "fixture", "model_mapping": map[string]any{"a": "a", "alias": "b", "wild-*": "x"}},
		Extra:       map[string]any{CatalogProbeEnabledKey: true}}
}

func observeCatalog(t *testing.T, a *Account, body string, at time.Time) *CatalogProbeSnapshot {
	t.Helper()
	snap := evaluateCatalog(a, []byte(body), at)
	raw, err := json.Marshal(snap)
	require.NoError(t, err)
	var v map[string]any
	require.NoError(t, json.Unmarshal(raw, &v))
	a.Extra[CatalogProbeKey] = v
	return snap
}

func TestCatalogProbeLifecycle(t *testing.T) {
	a := probeFixture()
	now := time.Now().UTC().Truncate(time.Second)
	first := observeCatalog(t, a, catalogFull, now.Add(-2*time.Hour))
	require.Equal(t, []string{"new"}, first.Pending)
	require.Empty(t, first.Missing)
	require.False(t, a.IsModelSupported("new"))
	second := observeCatalog(t, a, catalogWithoutB, now.Add(-time.Hour))
	require.Equal(t, []string{"b"}, second.Missing)
	require.True(t, a.IsSchedulableForModel("alias"))
	third := observeCatalog(t, a, catalogWithoutB, now)
	require.True(t, third.Paused["b"])
	require.Equal(t, now.Add(time.Hour).Format(time.RFC3339), third.NextAt)
	require.False(t, a.IsSchedulableForModel("alias"))
	require.True(t, a.IsSchedulableForModel("a"))
	require.True(t, a.Schedulable)
	a.Extra[CatalogProbeEnabledKey] = false
	require.True(t, a.IsSchedulableForModel("alias"))
	a.Extra[CatalogProbeEnabledKey] = true
	failed := observeCatalog(t, a, "", now.Add(time.Hour))
	require.Equal(t, third.Until, failed.Until)
	require.Empty(t, observeCatalog(t, a, "", now.Add(2*time.Hour)).Paused)
	require.Empty(t, observeCatalog(t, a, catalogFull, now.Add(3*time.Hour)).Paused)
	require.True(t, a.IsSchedulableForModel("alias"))
	require.Len(t, a.Credentials["model_mapping"], 3)
}

func TestCatalogProbeUnreliableAndRecovery(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	for _, bad := range []string{"", `{}`, `{"data":[]}`, `{"data":[{"id":"a"}],"has_more":true}`, `{"data":[{"id":"a"}],"nextPageToken":"next"}`, `{"data":[{"id":"a"},{}]}`, `{"data":[{"id":"unknown"}]}`, `{"error":"failed","data":[{"id":"a"}]}`, `{"data":[{"id":"a"}],"total":3}`} {
		a := probeFixture()
		observeCatalog(t, a, catalogFull, now.Add(-3*time.Hour))
		observeCatalog(t, a, catalogWithoutB, now.Add(-2*time.Hour))
		require.NotEqual(t, "ok", observeCatalog(t, a, bad, now.Add(-time.Hour)).Status)
		require.Empty(t, observeCatalog(t, a, catalogWithoutB, now).Paused)
		require.NotEmpty(t, observeCatalog(t, a, catalogWithoutB, now.Add(time.Hour)).Paused)
		require.Empty(t, observeCatalog(t, a, catalogFull, now.Add(2*time.Hour)).Paused)
	}
	for _, platform := range []string{PlatformOpenAI, PlatformAnthropic} {
		a := probeFixture()
		a.Platform = platform
		if platform == PlatformOpenAI {
			observeCatalog(t, a, catalogFull, now.Add(-2*time.Hour))
		}
		observeCatalog(t, a, catalogWithoutB, now.Add(-time.Hour))
		require.Empty(t, observeCatalog(t, a, catalogWithoutB, now).Paused)
	}
}

func TestCatalogProbeFable404Isolation(t *testing.T) {
	now := time.Now()
	for _, code := range []int{404, 429} {
		a := probeFixture()
		reason, _ := json.Marshal(TempUnschedState{StatusCode: code, Scope: TempUnschedScopeModel, Model: anthropicFableRateLimitKey})
		setAccountModelRateLimitSnapshot(a, anthropicFableRateLimitKey, now.Add(time.Hour), string(reason), now)
		require.False(t, a.IsSchedulableForModel("claude-fable-5"))
		require.Equal(t, code == 404, a.IsSchedulableForModel("claude-fable-5-2"))
	}
}

type catalogTestStore struct {
	account *Account
	saved   *CatalogProbeSnapshot
}

func (r *catalogTestStore) NextCatalogProbeAccount(context.Context, time.Time) (*Account, error) {
	return r.account, nil
}
func (r *catalogTestStore) SaveCatalogProbe(_ context.Context, _ *Account, s *CatalogProbeSnapshot) error {
	r.saved = s
	return nil
}

func TestCatalogProbeOnlyReadsBoundedModelList(t *testing.T) {
	for _, body := range []string{catalogFull, strings.Repeat("x", 512*1024+1)} {
		transport := &httpUpstreamRecorder{responses: []*http.Response{{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}}}
		svc := NewUpstreamBillingProbeService(nil, &AccountTestService{cfg: upstreamModelSyncTestConfig(), httpUpstream: transport}, nil)
		store := &catalogTestStore{account: probeFixture()}
		store.account.Schedulable = false
		require.NoError(t, svc.runCatalogTick(context.Background(), store))
		require.Nil(t, store.saved)
		require.Empty(t, transport.requests)
		store.account.Schedulable = true
		require.NoError(t, svc.runCatalogTick(context.Background(), store))
		require.Len(t, transport.requests, 1)
		require.Equal(t, "GET", transport.lastReq.Method)
		require.Equal(t, "/v1/models", transport.lastReq.URL.Path)
		require.Equal(t, body == catalogFull, store.saved.Status == "ok")
		svc.Stop()
	}
}

func BenchmarkCatalogProbeEvaluate(b *testing.B) {
	a := probeFixture()
	body := []byte(catalogFull)
	now := time.Now()
	b.ReportAllocs()
	for b.Loop() {
		evaluateCatalog(a, body, now)
	}
}
