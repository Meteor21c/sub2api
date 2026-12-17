//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func reviewPricingFixture(t *testing.T) (*OpenAIGatewayService, *OpenAIRecordUsageInput, *openAIRecordUsageLogRepoStub, *openAIRecordUsageUserRepoStub, Channel) {
	t.Helper()
	logs := &openAIRecordUsageLogRepoStub{inserted: true}
	users := &openAIRecordUsageUserRepoStub{}
	s := newOpenAIRecordUsageServiceForTest(logs, users, &openAIRecordUsageSubRepoStub{}, nil)
	g := &Group{ID: 41, Platform: PlatformOpenAI, RateMultiplier: 0.16, LongContextPricingEnabled: true}
	ch := Channel{ID: 9, Name: "review-fixture", Status: StatusActive, GroupIDs: []int64{g.ID}, ApplyPricingToAccountStats: true,
		BillingModelSource: BillingModelSourceResponse, ModelPricing: []ChannelModelPricing{{
			Platform: PlatformOpenAI, Models: []string{codexAutoReviewModel, solReviewModel}, BillingMode: BillingModeToken,
		}},
	}
	s.channelService = newTestChannelServiceWithCache(t, populateChannelCache([]Channel{ch}, map[int64]string{g.ID: g.Platform}))
	s.billingService.pricingService = &PricingService{cfg: s.cfg, pricingData: map[string]*LiteLLMModelPricing{
		codexAutoReviewModel: {InputCostPerToken: 0.2e-6, OutputCostPerToken: 1.2e-6, CacheReadInputTokenCost: 0.02e-6},
		solReviewModel:       {InputCostPerToken: 2e-6, OutputCostPerToken: 10e-6, CacheReadInputTokenCost: 0.1e-6},
	}}
	s.resolver = NewModelPricingResolver(s.channelService, s.billingService)
	a := &Account{ID: 82, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, GroupIDs: []int64{g.ID}, Credentials: map[string]any{
		"base_url": "https://api.viapi.cc/v1/", "model_mapping": map[string]any{codexAutoReviewModel: codexAutoReviewModel, solReviewModel: solReviewModel},
	}}
	mapping := s.channelService.ResolveChannelMapping(context.Background(), g.ID, codexAutoReviewModel)
	in := &OpenAIRecordUsageInput{Account: a, User: &User{ID: 77}, APIKey: &APIKey{ID: 6, GroupID: &g.ID, Group: g},
		ChannelUsageFields: mapping.ToUsageFields(codexAutoReviewModel, codexAutoReviewModel),
		Result: &OpenAIForwardResult{RequestID: "review-sample", Model: codexAutoReviewModel, UpstreamModel: codexAutoReviewModel,
			UpstreamResponseModel: solReviewModel, Duration: time.Second, Usage: OpenAIUsage{InputTokens: 16000, OutputTokens: 1100, CacheReadInputTokens: 6000}},
	}
	return s, in, logs, users, ch
}

func TestMeteorReviewTariff(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*OpenAIRecordUsageInput)
		priced bool
	}{
		{"confirmed", func(*OpenAIRecordUsageInput) {}, true},
		{"stream", func(in *OpenAIRecordUsageInput) { in.Result.Stream = true }, true},
		{"websocket", func(in *OpenAIRecordUsageInput) { in.Result.OpenAIWSMode = true }, true},
		{"missing route", func(*OpenAIRecordUsageInput) {}, false},
		{"different group", func(in *OpenAIRecordUsageInput) { in.APIKey.Group.ID = 33 }, false},
		{"different account", func(in *OpenAIRecordUsageInput) { in.Account.ID++ }, false},
		{"account remaps", func(in *OpenAIRecordUsageInput) {
			in.Account.Credentials["model_mapping"] = map[string]any{codexAutoReviewModel: solReviewModel}
		}, false},
		{"account no longer offers review", func(in *OpenAIRecordUsageInput) {
			in.Account.Credentials["model_mapping"] = map[string]any{solReviewModel: solReviewModel}
		}, false},
		{"different billing group id", func(in *OpenAIRecordUsageInput) {
			id := int64(41)
			in.APIKey.GroupID = &id
			in.APIKey.Group.ID = 42
		}, false},
		{"different origin", func(in *OpenAIRecordUsageInput) {
			in.Account.Credentials["base_url"] = "https://api.viapi.cc.other.invalid"
		}, false},
		{"same label", func(in *OpenAIRecordUsageInput) { in.Result.UpstreamResponseModel = codexAutoReviewModel }, false},
		{"absent", func(in *OpenAIRecordUsageInput) { in.Result.UpstreamResponseModel = "" }, false},
		{"conflicting", func(in *OpenAIRecordUsageInput) { in.Result.UpstreamResponseModelConflict = true }, false},
		{"arbitrary upgrade", func(in *OpenAIRecordUsageInput) { in.Result.UpstreamResponseModel = "gpt-6.3-astra" }, false},
		{"alias", func(in *OpenAIRecordUsageInput) { in.OriginalModel = "my-alias" }, false},
		{"admin requested", func(in *OpenAIRecordUsageInput) { in.BillingModelSource = BillingModelSourceRequested }, false},
		{"cyber blocked", func(in *OpenAIRecordUsageInput) { in.CyberBlocked = true }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(solReviewRouteEnv, "41:82")
			s, in, logs, users, _ := reviewPricingFixture(t)
			if tc.name == "missing route" {
				t.Setenv(solReviewRouteEnv, "")
			}
			tc.change(in)
			require.NoError(t, s.RecordUsage(context.Background(), in))
			require.Equal(t, 1, users.deductCalls)
			got := logs.lastLog
			require.NotNil(t, got)
			require.Equal(t, codexAutoReviewModel, got.Model)
			require.Equal(t, codexAutoReviewModel, *got.UpstreamModel)
			require.Equal(t, 10000, got.InputTokens)
			require.Equal(t, 6000, got.CacheReadTokens)
			want := (10000*0.2 + 1100*1.2 + 6000*0.02) / 1e6
			if tc.priced {
				want = (10000*2.0 + 1100*10 + 6000*0.1) / 1e6
				require.NotNil(t, got.PublicPricingModel())
				require.Equal(t, solReviewModel, *got.PublicPricingModel())
			} else {
				require.Nil(t, got.PublicPricingModel())
			}
			require.InDelta(t, want, got.TotalCost, 1e-12)
			if tc.name == "different group" {
				// This group has no matching stats card, so it falls back to TotalCost.
				require.Nil(t, got.AccountStatsCost)
			} else {
				require.NotNil(t, got.AccountStatsCost)
				require.InDelta(t, want, *got.AccountStatsCost, 1e-12)
			}
			require.InDelta(t, want*0.16, got.ActualCost, 1e-12)
			require.InDelta(t, want*0.16, users.lastAmount, 1e-12)
		})
	}
}

func TestMeteorReviewKeepsExplicitGroupPrice(t *testing.T) {
	t.Setenv(solReviewRouteEnv, "41:82")
	s, in, logs, _, _ := reviewPricingFixture(t)
	in.APIKey.Group.ModelPricing = []ChannelModelPricing{{Platform: PlatformOpenAI, Models: []string{codexAutoReviewModel}, BillingMode: BillingModeToken, InputPrice: testPtrFloat64(0.5e-6)}}
	require.NoError(t, s.RecordUsage(context.Background(), in))
	require.Nil(t, logs.lastLog.PublicPricingModel())
	require.InDelta(t, 10000*0.5e-6, logs.lastLog.InputCost, 1e-12)
}

func TestMeteorReviewRejectsUnapprovedPriceCards(t *testing.T) {
	t.Setenv(solReviewRouteEnv, "41:82")
	s, in, _, _, ch := reviewPricingFixture(t)
	group := in.APIKey.Group
	require.True(t, solReviewSchedule(context.Background(), s.resolver, s.billingService, group))
	for _, mode := range []BillingMode{BillingModeToken, BillingModePerRequest, BillingModeImage, BillingModeVideo} {
		ch.ModelPricing[0].BillingMode = mode
		ch.ModelPricing[0].InputPrice = testPtrFloat64(.6e-6)
		channel := newTestChannelServiceWithCache(t, populateChannelCache([]Channel{ch}, map[int64]string{group.ID: group.Platform}))
		require.False(t, solReviewSchedule(context.Background(), NewModelPricingResolver(channel, s.billingService), s.billingService, group))
	}
	group.ModelPricing = []ChannelModelPricing{{Platform: PlatformOpenAI, Models: []string{solReviewModel}, BillingMode: BillingModeToken, OutputPrice: testPtrFloat64(1e-4)}}
	require.False(t, solReviewSchedule(context.Background(), s.resolver, s.billingService, group))
}

func TestMeteorReviewPlazaSharesTariff(t *testing.T) {
	s, in, _, _, ch := reviewPricingFixture(t)
	plaza := newPlazaService([]Channel{ch}, []Group{*in.APIKey.Group}, s.billingService.pricingService)
	plaza.resolver, plaza.billingService = s.resolver, s.billingService
	plaza.accountRepo = plazaAccountCatalogStub{*in.Account}
	for _, route := range []string{"41:82", "41:23", ""} {
		t.Setenv(solReviewRouteEnv, route)
		groups, err := plaza.ListGroups(context.Background())
		require.NoError(t, err)
		require.Len(t, groups, 1)
		require.Len(t, groups[0].Models, 2)
		m := groups[0].Models[0]
		require.Equal(t, codexAutoReviewModel, m.Name)
		require.InDelta(t, 0.2e-6, *m.Pricing.InputPrice, 1e-12)
		if route == "41:82" {
			require.NotNil(t, m.ResponsePricing)
			require.Equal(t, solReviewModel, m.ResponsePricing.Name)
			require.InDelta(t, 2e-6, *m.ResponsePricing.Pricing.InputPrice, 1e-12)
			require.InDelta(t, 10e-6, *m.ResponsePricing.Pricing.OutputPrice, 1e-12)
			require.InDelta(t, .1e-6, *m.ResponsePricing.Pricing.CacheReadPrice, 1e-12)
		} else {
			require.Nil(t, m.ResponsePricing)
		}
		require.Nil(t, groups[0].Models[1].ResponsePricing)
	}
}
