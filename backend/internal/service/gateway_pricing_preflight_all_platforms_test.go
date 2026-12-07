//go:build unit

package service

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func newChannelServiceWithPlatformPricings(groupID int64, platform string, pricings []ChannelModelPricing) *ChannelService {
	ch := Channel{
		ID:           2,
		Name:         "platform-channel",
		Status:       StatusActive,
		ModelPricing: pricings,
		GroupIDs:     []int64{groupID},
	}
	cs := &ChannelService{}
	cs.cache.Store(populateChannelCache([]Channel{ch}, map[int64]string{groupID: platform}))
	return cs
}

func newPricingPreflightTestServiceForPlatform(upstream *httpUpstreamRecorder, groupID int64, platform string, channelPricings []ChannelModelPricing) *OpenAIGatewayService {
	bs := NewBillingService(nil, nil)
	svc := &OpenAIGatewayService{
		cfg:            rawChatCompletionsTestConfig(),
		httpUpstream:   upstream,
		billingService: bs,
		resolver:       NewModelPricingResolver(nil, bs),
	}
	if len(channelPricings) > 0 {
		svc.channelService = newChannelServiceWithPlatformPricings(groupID, platform, channelPricings)
		svc.resolver = NewModelPricingResolver(svc.channelService, bs)
	}
	return svc
}

func TestAllPlatformPricingPreflight_MinimaxUnpricedRejectedBeforeUpstream(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := &httpUpstreamRecorder{err: errors.New("must not reach upstream")}
	svc := newPricingPreflightTestService(upstream, 0, nil)
	account := &Account{
		ID:          212,
		Platform:    PlatformMiniMax,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"api_key":  "sk-minimax-test",
			"base_url": "https://api.example.com/v1",
		},
	}

	group := &Group{ID: 64, Name: "Minimax", Platform: PlatformMiniMax, Status: StatusActive, Hydrated: true}
	body := []byte(`{"model":"minimax-unpriced-m9","messages":[{"role":"user","content":"hi"}],"stream":false}`)
	c, rec, ctx := pricingPreflightContext("/v1/chat/completions", body, group)
	c.Set("ops_model", "minimax-unpriced-m9")

	_, err := svc.ForwardAsChatCompletions(ctx, c, account, body, "", "")
	assertPricingPreflightRejected(t, c, upstream, rec, err, "minimax-unpriced-m9")
}

func TestAllPlatformPricingPreflight_ChannelPricedMinimaxPasses(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := &httpUpstreamRecorder{err: errors.New("stop after capture")}
	inPrice := 5.0 / 1_000_000.0
	outPrice := 20.0 / 1_000_000.0
	svc := newPricingPreflightTestServiceForPlatform(upstream, 64, PlatformMiniMax, []ChannelModelPricing{
		{
			Platform:    PlatformMiniMax,
			Models:      []string{"minimax-unpriced-m9"},
			BillingMode: BillingModeToken,
			InputPrice:  &inPrice,
			OutputPrice: &outPrice,
		},
	})
	account := &Account{
		ID:          212,
		Platform:    PlatformMiniMax,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"api_key":  "sk-minimax-test",
			"base_url": "https://api.example.com/v1",
		},
	}

	group := &Group{ID: 64, Name: "Minimax", Platform: PlatformMiniMax, Status: StatusActive, Hydrated: true}
	body := []byte(`{"model":"minimax-unpriced-m9","messages":[{"role":"user","content":"hi"}],"stream":false}`)
	c, rec, ctx := pricingPreflightContext("/v1/chat/completions", body, group)
	c.Set("ops_model", "minimax-unpriced-m9")

	_, err := svc.ForwardAsChatCompletions(ctx, c, account, body, "", "")
	require.NotNil(t, upstream.lastReq, "channel-priced model must pass preflight")
	require.NotEqual(t, http.StatusBadRequest, rec.Code)
	require.Error(t, err)
}

func TestAllPlatformPricingPreflight_RequestedChannelPriceCoversMappedVendorModel(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := &httpUpstreamRecorder{err: errors.New("stop after capture")}
	inPrice := 5.0 / 1_000_000.0
	outPrice := 20.0 / 1_000_000.0
	svc := newPricingPreflightTestServiceForPlatform(upstream, 64, PlatformMiniMax, []ChannelModelPricing{
		{
			Platform:    PlatformMiniMax,
			Models:      []string{"minimax-custom-alias"},
			BillingMode: BillingModeToken,
			InputPrice:  &inPrice,
			OutputPrice: &outPrice,
		},
	})
	account := &Account{
		ID:          212,
		Platform:    PlatformMiniMax,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"api_key":  "sk-minimax-test",
			"base_url": "https://api.example.com/v1",
			"model_mapping": map[string]any{
				"minimax-custom-alias": "ep-vendor-unpriced-id",
			},
		},
	}

	group := &Group{ID: 64, Name: "Minimax", Platform: PlatformMiniMax, Status: StatusActive, Hydrated: true}
	body := []byte(`{"model":"minimax-custom-alias","messages":[{"role":"user","content":"hi"}],"stream":false}`)
	c, rec, ctx := pricingPreflightContext("/v1/chat/completions", body, group)
	c.Set("ops_model", "minimax-custom-alias")

	_, err := svc.ForwardAsChatCompletions(ctx, c, account, body, "", "")
	require.NotNil(t, upstream.lastReq, "mapped vendor model whose requested alias has channel pricing must pass preflight")
	require.NotEqual(t, http.StatusBadRequest, rec.Code)
	require.Error(t, err)
}

func TestAllPlatformPricingPreflight_ExplicitZeroChannelPricePasses(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := &httpUpstreamRecorder{err: errors.New("stop after capture")}
	zero := 0.0
	svc := newPricingPreflightTestServiceForPlatform(upstream, 64, PlatformMiniMax, []ChannelModelPricing{
		{
			Platform:    PlatformMiniMax,
			Models:      []string{"minimax-free-tier"},
			BillingMode: BillingModeToken,
			InputPrice:  &zero,
			OutputPrice: &zero,
		},
	})
	account := &Account{
		ID:          212,
		Platform:    PlatformMiniMax,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"api_key":  "sk-minimax-test",
			"base_url": "https://api.example.com/v1",
		},
	}

	group := &Group{ID: 64, Name: "Minimax", Platform: PlatformMiniMax, Status: StatusActive, Hydrated: true}
	body := []byte(`{"model":"minimax-free-tier","messages":[{"role":"user","content":"hi"}],"stream":false}`)
	c, rec, ctx := pricingPreflightContext("/v1/chat/completions", body, group)

	_, err := svc.ForwardAsChatCompletions(ctx, c, account, body, "", "")
	require.NotNil(t, upstream.lastReq, "explicitly $0 configured model must pass preflight")
	require.NotEqual(t, http.StatusBadRequest, rec.Code)
	require.Error(t, err)
}

func TestAllPlatformPricingPreflight_SimpleModeSkipsNonOllamaCloud(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := &httpUpstreamRecorder{err: errors.New("stop after capture")}
	svc := newPricingPreflightTestService(upstream, 0, nil)
	svc.cfg.RunMode = config.RunModeSimple
	account := &Account{
		ID:          212,
		Platform:    PlatformMiniMax,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{
			"api_key":  "sk-minimax-test",
			"base_url": "https://api.example.com/v1",
		},
	}

	body := []byte(`{"model":"minimax-unpriced-m9","messages":[{"role":"user","content":"hi"}],"stream":false}`)
	c, rec, ctx := pricingPreflightContext("/v1/chat/completions", body, nil)

	_, err := svc.ForwardAsChatCompletions(ctx, c, account, body, "", "")
	require.NotNil(t, upstream.lastReq, "simple mode skips non-ollama_cloud preflight")
	require.NotEqual(t, http.StatusBadRequest, rec.Code)
	require.Error(t, err)
}

func TestAllPlatformPricingPreflight_GeminiV1BetaEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)

	bs := NewBillingService(nil, nil)
	gw := &GatewayService{
		cfg:            rawChatCompletionsTestConfig(),
		billingService: bs,
		resolver:       NewModelPricingResolver(nil, bs),
	}
	account := &Account{
		ID:       301,
		Platform: PlatformGemini,
		Type:     AccountTypeAPIKey,
		Status:   StatusActive,
	}

	body := []byte(`{"contents":[{"parts":[{"text":"hi"}]}]}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-unpriced-999:generateContent", bytes.NewReader(body))
	ctx := context.Background()

	err := gw.EnforceRequestPricingPreflight(ctx, c, account, body, "gemini-unpriced-999")
	require.Error(t, err)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, "INVALID_ARGUMENT", gjson.Get(rec.Body.String(), "error.status").String())
	require.Contains(t, rec.Body.String(), "gemini-unpriced-999")
	require.True(t, IsResponseCommitted(c))
}

func TestCheckModelPricingCoverage_ResolvesBaseChannelGroupAndPartialCoverage(t *testing.T) {
	bs := NewBillingService(nil, nil)
	inPrice := 5.0 / 1_000_000.0
	outPrice := 20.0 / 1_000_000.0
	chSvc := newChannelServiceWithPlatformPricings(64, PlatformMiniMax, []ChannelModelPricing{
		{
			Platform:    PlatformMiniMax,
			Models:      []string{"minimax-channel-only"},
			BillingMode: BillingModeToken,
			InputPrice:  &inPrice,
			OutputPrice: &outPrice,
		},
	})
	resolver := NewModelPricingResolver(chSvc, bs)

	groupPriced := &Group{
		ID:       64,
		Name:     "Minimax-A",
		Platform: PlatformMiniMax,
		Status:   StatusActive,
		Hydrated: true,
		ModelPricing: []ChannelModelPricing{
			{
				Platform:    PlatformMiniMax,
				Models:      []string{"minimax-group-only"},
				BillingMode: BillingModeToken,
				InputPrice:  &inPrice,
				OutputPrice: &outPrice,
			},
		},
	}
	groupUnpriced := &Group{
		ID:       65,
		Name:     "Minimax-B",
		Platform: PlatformMiniMax,
		Status:   StatusActive,
		Hydrated: true,
	}

	// Single group (64): channel-only, group-only, and built-in minimax-m4 are priced; unknown is unpriced.
	single := CheckModelPricingCoverage(
		context.Background(),
		resolver,
		[]string{"minimax-channel-only", "minimax-group-only", "minimax-m4", "totally-unpriced-x"},
		[]*Group{groupPriced},
		PlatformMiniMax,
	)
	require.Len(t, single, 4)
	require.True(t, single[0].Priced)
	require.Equal(t, PricingSourceChannel, single[0].Source)
	require.True(t, single[1].Priced)
	require.Equal(t, PricingSourceGroup, single[1].Source)
	require.True(t, single[2].Priced)
	require.False(t, single[3].Priced)
	require.Equal(t, []int64{64}, single[3].MissingGroupID)
	require.Equal(t, []string{"Minimax-A"}, single[3].MissingGroups)

	// Multi-group (64 + 65): minimax-channel-only is missing in group 65 -> flagged with MissingGroups=["Minimax-B"].
	multi := CheckModelPricingCoverage(
		context.WithValue(context.Background(), ctxkey.Group, groupPriced),
		resolver,
		[]string{"minimax-channel-only", "minimax-m4"},
		[]*Group{groupPriced, groupUnpriced},
		PlatformMiniMax,
	)
	require.Len(t, multi, 2)
	require.False(t, multi[0].Priced)
	require.Equal(t, []int64{65}, multi[0].MissingGroupID)
	require.Equal(t, []string{"Minimax-B"}, multi[0].MissingGroups)
	require.True(t, multi[1].Priced)

	// Ollama Cloud claude-* without explicit group/channel price is reported unpriced.
	ollama := CheckModelPricingCoverage(
		context.Background(),
		resolver,
		[]string{"claude-sonnet-4-5"},
		nil,
		PlatformOllamaCloud,
	)
	require.Len(t, ollama, 1)
	require.False(t, ollama[0].Priced)
}
