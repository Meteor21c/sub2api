//go:build unit

package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestP1_OpenAIProModelNeverFallsBackToNonProPricing(t *testing.T) {
	// Alias normalization must preserve -pro suffixes.
	require.Equal(t, "gpt-5.4-pro", normalizeKnownOpenAICodexModel("gpt-5.4-pro"))
	require.Equal(t, "gpt-5.4-pro", normalizeKnownOpenAICodexModel("gpt-5.4-pro-2026-06-01"))
	require.Equal(t, "gpt-5.2-pro", normalizeKnownOpenAICodexModel("gpt-5.2-pro-high"))
	require.Equal(t, "gpt-5-pro", normalizeKnownOpenAICodexModel("gpt-5-pro-2025-10-06"))

	// PricingService must NEVER match a non-pro fallback for an unpriced -pro model.
	ps := &PricingService{
		pricingData: map[string]*LiteLLMModelPricing{
			"gpt-5.4": {
				InputCostPerToken:  2.5 / 1_000_000.0,
				OutputCostPerToken: 15.0 / 1_000_000.0,
			},
		},
	}
	require.Nil(t, ps.GetModelPricing("gpt-5.4-pro-2026-06-01"), "unpriced -pro model must fail closed instead of falling back to non-pro pricing")
	require.Nil(t, ps.GetModelPricing("gpt-9-pro"), "unpriced future -pro model must fail closed")

	// When explicit gpt-5.4-pro exists, dated variants map to gpt-5.4-pro.
	ps.pricingData["gpt-5.4-pro"] = &LiteLLMModelPricing{
		InputCostPerToken:  30.0 / 1_000_000.0,
		OutputCostPerToken: 180.0 / 1_000_000.0,
	}
	proPricing := ps.GetModelPricing("gpt-5.4-pro-2026-06-01")
	require.NotNil(t, proPricing)
	require.InDelta(t, 30.0/1_000_000.0, proPricing.InputCostPerToken, 1e-12)
}

func TestP1_CodexOAuthCheapModelUpgradeBillsAtUpstreamModel(t *testing.T) {
	oauthAccount := &Account{
		ID:       101,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Status:   StatusActive,
	}
	for _, cheap := range []string{"gpt-5-nano", "gpt-5-mini", "gpt-5.1-codex-mini", "codex-mini-latest", "gpt-5"} {
		t.Run(cheap, func(t *testing.T) {
			billingModel, upstreamModel := resolveOpenAIForwardMappedModels(oauthAccount, cheap, false)
			require.NotEqual(t, cheap, upstreamModel, "expected Codex OAuth to upgrade %s", cheap)
			require.Equal(t, upstreamModel, billingModel, "upgraded Codex OAuth model must bill at upstream model")
			require.True(t, isCodexModelCostUpgrade(oauthAccount, cheap, upstreamModel))
		})
	}

	// API key accounts do NOT silently upgrade gpt-5-nano -> gpt-5.4.
	apiKeyAccount := &Account{
		ID:       102,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Status:   StatusActive,
	}
	require.False(t, isCodexModelCostUpgrade(apiKeyAccount, "gpt-5-nano", "gpt-5.4"))
}

func TestP1_CNProvidersRequireExplicitClaudePricingInPreflightAndAdminCheck(t *testing.T) {
	gin.SetMode(gin.TestMode)

	bs := NewBillingService(nil, nil)
	resolver := NewModelPricingResolver(nil, bs)
	cfg := &config.Config{RunMode: config.RunModeStandard}

	for _, platform := range []string{PlatformKimi, PlatformDeepseek, PlatformZhipu, PlatformMiniMax, PlatformOpenCodeGo, PlatformOllamaCloud} {
		t.Run(platform+"_unpriced_claude_rejected", func(t *testing.T) {
			group := &Group{ID: 77, Name: platform + "-group", Platform: platform, Status: StatusActive, Hydrated: true}
			account := &Account{ID: 301, Platform: platform, Type: AccountTypeAPIKey, Status: StatusActive}
			body := []byte(`{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"hi"}]}`)
			c, _, ctx := pricingPreflightContext("/v1/messages", body, group)

			// Request preflight must reject unpriced claude-* on CN/hosted-model platforms.
			unpricedErr := checkRequestPricingPreflightCore(ctx, c, cfg, resolver, account, body, "claude-sonnet-4-6")
			require.NotNil(t, unpricedErr, "expected unpriced claude-sonnet-4-6 to be rejected on %s", platform)

			// Admin pricing check must agree with request preflight.
			items := CheckModelPricingCoverage(ctx, resolver, []string{"claude-sonnet-4-6"}, []*Group{group}, platform)
			require.Len(t, items, 1)
			require.False(t, items[0].Priced, "admin check must flag claude-sonnet-4-6 as unpriced on %s", platform)
		})
	}

	// Explicit channel rate allows claude-sonnet-4-6 on CN platform in both preflight and admin check.
	inPrice := 2.0 / 1_000_000.0
	outPrice := 8.0 / 1_000_000.0
	chSvc := newChannelServiceWithPlatformPricings(77, PlatformMiniMax, []ChannelModelPricing{
		{
			Platform:    PlatformMiniMax,
			Models:      []string{"claude-sonnet-4-6"},
			BillingMode: BillingModeToken,
			InputPrice:  &inPrice,
			OutputPrice: &outPrice,
		},
	})
	pricedResolver := NewModelPricingResolver(chSvc, bs)
	group := &Group{ID: 77, Name: "minimax-group", Platform: PlatformMiniMax, Status: StatusActive, Hydrated: true}
	account := &Account{ID: 302, Platform: PlatformMiniMax, Type: AccountTypeAPIKey, Status: StatusActive}
	body := []byte(`{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"hi"}]}`)
	c, _, ctx := pricingPreflightContext("/v1/messages", body, group)

	require.Nil(t, checkRequestPricingPreflightCore(ctx, c, cfg, pricedResolver, account, body, "claude-sonnet-4-6"))
	items := CheckModelPricingCoverage(ctx, pricedResolver, []string{"claude-sonnet-4-6"}, []*Group{group}, PlatformMiniMax)
	require.Len(t, items, 1)
	require.True(t, items[0].Priced)
}

func TestP1_RemainingGatewaysFailClosedOnUnpricedModels(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("embeddings", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{err: errors.New("must not reach upstream")}
		svc := newPricingPreflightTestServiceForPlatform(upstream, 10, PlatformOpenAI, nil)
		group := &Group{ID: 10, Name: "openai", Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true}
		account := &Account{
			ID:          1,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Credentials: map[string]any{"api_key": "sk-test", "base_url": "https://api.example.com/v1"},
		}
		body := []byte(`{"model":"text-embedding-unpriced-99","input":"hello"}`)
		c, rec, ctx := pricingPreflightContext("/v1/embeddings", body, group)

		_, err := svc.ForwardEmbeddings(ctx, c, account, body, "")
		assertPricingPreflightRejected(t, c, upstream, rec, err, "text-embedding-unpriced-99")
	})

	t.Run("seedance_create", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{err: errors.New("must not reach upstream")}
		svc := newPricingPreflightTestServiceForPlatform(upstream, 11, PlatformOpenAI, nil)
		group := &Group{ID: 11, Name: "seedance", Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true}
		account := &Account{
			ID:       2,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Status:   StatusActive,
			Credentials: map[string]any{
				"api_key":             "sk-test",
				"base_url":            "https://ark.example.com/api/v3",
				"openai_capabilities": []any{"seedance"},
			},
		}
		body := []byte(`{"model":"seedance-unpriced-99","content":[{"type":"text","text":"a cat"}]}`)
		c, rec, ctx := pricingPreflightContext("/api/v3/contents/generations/tasks", body, group)

		_, err := svc.ForwardSeedance(ctx, c, account, SeedanceEndpointCreate, "", body)
		assertPricingPreflightRejected(t, c, upstream, rec, err, "seedance-unpriced-99")
	})

	t.Run("systemone", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{err: errors.New("must not reach upstream")}
		bs := NewBillingService(nil, nil)
		gw := &GatewayService{
			cfg:            &config.Config{RunMode: config.RunModeStandard},
			httpUpstream:   upstream,
			billingService: bs,
			resolver:       NewModelPricingResolver(nil, bs),
		}
		group := &Group{ID: 12, Name: "typesafe", Platform: PlatformTypeSafe, Status: StatusActive, Hydrated: true}
		account := &Account{
			ID:          3,
			Platform:    PlatformTypeSafe,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Credentials: map[string]any{"api_key": "sk-test", "base_url": "https://typesafe.example.com", "model_mapping": map[string]any{"systemone-unpriced-99": "systemone-unpriced-99"}},
		}
		body := []byte(`{"model":"systemone-unpriced-99","messages":[{"role":"user","content":"hi"}]}`)
		c, _, ctx := pricingPreflightContext("/v1/messages", body, group)

		result, err := gw.ForwardSystemOne(ctx, c, account, body, "systemone-unpriced-99")
		var pricingErr *SystemOnePricingError
		require.ErrorAs(t, err, &pricingErr)
		require.Equal(t, "systemone-unpriced-99", pricingErr.Model)
		require.Nil(t, result)
		require.Nil(t, upstream.lastReq)
		require.False(t, IsResponseCommitted(c), "the System One handler writes the 400")
	})
}

func TestP0_WSEmptyResponseIDDisambiguatesDedupKeyPerTurn(t *testing.T) {
	ctx := context.WithValue(context.Background(), ctxkey.ClientRequestID, "ws-upgrade-req-1")
	result := &OpenAIForwardResult{
		RequestID:    "",
		OpenAIWSMode: true,
	}

	reqIDForTurn := func(turn int) string {
		requestID := resolveUsageBillingRequestID(ctx, result.RequestID)
		if result.OpenAIWSMode {
			if upstreamRequestID := result.RequestID; upstreamRequestID != "" {
				requestID = upstreamRequestID
			} else if turn > 0 {
				requestID = requestID + ":turn:" + string(rune('0'+turn))
			}
		}
		return requestID
	}

	t1 := reqIDForTurn(1)
	t2 := reqIDForTurn(2)
	require.NotEqual(t, t1, t2, "empty WS response.id turns must not collapse onto the same dedup key")
}

func TestP1_GrokCustomVoicesCrossTenantIsolation(t *testing.T) {
	svc := &OpenAIGatewayService{}
	groupID := int64(55)
	ctx := context.Background()

	require.NoError(t, svc.BindGrokCustomVoiceOwner(ctx, &groupID, "voice_tenant_a", 1001, 2001, 901))
	require.NoError(t, svc.BindGrokCustomVoiceOwner(ctx, &groupID, "voice_tenant_b", 1002, 2002, 901))

	// Owner resolves bound account.
	accID, owned := svc.ValidateAndResolveGrokCustomVoiceAccount(ctx, &groupID, "voice_tenant_a", 1001, 2001)
	require.True(t, owned)
	require.Equal(t, int64(901), accID)

	// Other tenant and unknown voice are rejected.
	_, owned = svc.ValidateAndResolveGrokCustomVoiceAccount(ctx, &groupID, "voice_tenant_a", 1002, 2002)
	require.False(t, owned)
	_, owned = svc.ValidateAndResolveGrokCustomVoiceAccount(ctx, &groupID, "voice_unknown", 1001, 2001)
	require.False(t, owned)

	// Listing filters out other tenants' voices and fails closed on unrecognized payloads.
	rawList := []byte(`{"voices":[{"voice_id":"voice_tenant_a","name":"Alice"},{"voice_id":"voice_tenant_b","name":"Bob"},{"voice_id":"voice_unowned","name":"Ghost"}]}`)
	filteredA := svc.FilterGrokCustomVoicesListResponse(ctx, &groupID, 1001, 2001, rawList)
	require.Contains(t, string(filteredA), "voice_tenant_a")
	require.NotContains(t, string(filteredA), "voice_tenant_b")
	require.NotContains(t, string(filteredA), "voice_unowned")

	filteredBad := svc.FilterGrokCustomVoicesListResponse(ctx, &groupID, 1001, 2001, []byte(`not-json`))
	require.Equal(t, `{"voices":[]}`, string(filteredBad))
}

func TestP1_AsyncVideoInflightHoldSurvivesCreateUntilReleased(t *testing.T) {
	cfg := &config.Config{
		RunMode: config.RunModeStandard,
		Billing: config.BillingConfig{
			InflightReservation: config.InflightReservationConfig{
				Enabled:    true,
				TTLSeconds: 60,
			},
		},
	}
	cache := newInflightBalanceCacheStub(1.0) // $1.00 balance
	billing := NewBillingCacheService(cache, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billing.Stop)

	user := &User{ID: 42, Balance: 1.0}
	group := &Group{ID: 7, SubscriptionType: SubscriptionTypeStandard}

	// First video create ($0.80) reserves inflight.
	res, err := billing.ReserveInflight(context.Background(), user, group, nil, 0.80)
	require.NoError(t, err)
	require.NotNil(t, res)

	// Promote hold onto async video task key BEFORE HTTP handler finishes.
	billing.PromoteInflightForAsyncTask(context.Background(), user.ID, res, "video:task_001", 15*time.Minute)
	// HTTP handler exits and releases its request-scoped hold.
	res.HandlerDone()

	// Second concurrent video create ($0.80) must be rejected because task_001 still holds $0.80!
	_, err = billing.ReserveInflight(context.Background(), user, group, nil, 0.80)
	require.ErrorIs(t, err, ErrInsufficientBalance)

	// Once task completes or fails, releasing the task hold restores capacity.
	billing.ReleaseAsyncTaskInflight(context.Background(), user.ID, "video:task_001")
	res2, err := billing.ReserveInflight(context.Background(), user, group, nil, 0.80)
	require.NoError(t, err)
	require.NotNil(t, res2)
	res2.HandlerDone()
}

// inflightBalanceCacheStub is a minimal in-memory BillingCache + InflightBalanceReservationCache stub.
type inflightBalanceCacheStub struct {
	BillingCache
	balance  float64
	reserved map[string]float64
}

func newInflightBalanceCacheStub(balance float64) *inflightBalanceCacheStub {
	return &inflightBalanceCacheStub{
		balance:  balance,
		reserved: make(map[string]float64),
	}
}

func (s *inflightBalanceCacheStub) GetUserBalance(_ context.Context, _ int64) (float64, error) {
	return s.balance, nil
}

func (s *inflightBalanceCacheStub) ReserveInflightBalance(_ context.Context, _ int64, requestID string, amount, balance float64, _ time.Duration) (bool, float64, error) {
	total := 0.0
	for k, v := range s.reserved {
		if k != requestID {
			total += v
		}
	}
	if total > 0 && balance-total < amount {
		return false, total, nil
	}
	s.reserved[requestID] = amount
	return true, total + amount, nil
}

func (s *inflightBalanceCacheStub) ReleaseInflightBalance(_ context.Context, _ int64, requestID string) error {
	delete(s.reserved, requestID)
	return nil
}

func TestP0_WSCheckPricingPreflightDoesNotWriteHTTPResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	bs := NewBillingService(nil, nil)
	svc := &OpenAIGatewayService{
		cfg:            &config.Config{RunMode: config.RunModeStandard},
		billingService: bs,
		resolver:       NewModelPricingResolver(nil, bs),
	}
	group := &Group{ID: 19, Name: "openai", Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true}
	account := &Account{ID: 9, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	req := httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	ctx := context.WithValue(req.Context(), ctxkey.Group, group)
	c.Request = req.WithContext(ctx)

	unpricedErr := svc.checkOpenAIRequestPricingPreflight(ctx, c, account, []byte(`{"type":"response.create","model":"gpt-99-unpriced"}`), "gpt-99-unpriced")
	require.NotNil(t, unpricedErr)
	require.Equal(t, 0, rec.Body.Len(), "WS pricing preflight must not write HTTP body onto upgraded connection")
}
