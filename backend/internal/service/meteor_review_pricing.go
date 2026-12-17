package service

import (
	"context"
	"math"
	"os"
	"strconv"
	"strings"
)

const (
	solReviewModel    = "gpt-6.1-sol"
	solReviewTier     = "review-sol-v1"
	solReviewRouteEnv = "METEOR_REVIEW_SOL_ROUTE"
)

// This is an operator-priced route, not permission for providers to choose
// arbitrary higher prices. Pin both IDs, the credential origin and the one
// reviewed model pair. A missing or malformed groupID:accountID disables it.
func solReviewRoute(account *Account, group *Group) bool {
	if account == nil || account.ID <= 0 || account.Platform != PlatformOpenAI || account.Type != AccountTypeAPIKey ||
		group == nil || group.ID <= 0 || group.Platform != PlatformOpenAI || group.IsSubscriptionType() {
		return false
	}
	if os.Getenv(solReviewRouteEnv) != strconv.FormatInt(group.ID, 10)+":"+strconv.FormatInt(account.ID, 10) {
		return false
	}
	switch strings.TrimSuffix(account.GetOpenAIBaseURL(), "/") {
	case "https://api.viapi.cc", "https://api.viapi.cc/v1":
		return account.IsModelSupported(codexAutoReviewModel) && account.GetMappedModel(codexAutoReviewModel) == codexAutoReviewModel
	}
	return false
}

// Empty token cards merely register model availability. Explicit group or
// channel review prices always take precedence over the route schedule.
func solReviewSchedule(ctx context.Context, resolver *ModelPricingResolver, billing *BillingService, group *Group) bool {
	if resolver == nil || resolver.channelService == nil || group == nil || billing == nil {
		return false
	}
	ctx = WithResolvedTargetPlatform(ctx, PlatformOpenAI)
	mapping := resolver.channelService.ResolveChannelMapping(ctx, group.ID, codexAutoReviewModel)
	if mapping.BillingModelSource != BillingModelSourceResponse || mapping.MappedModel != codexAutoReviewModel {
		return false
	}
	for _, model := range []string{codexAutoReviewModel, solReviewModel} {
		p := resolver.Resolve(ctx, PricingInput{Model: model, GroupID: &group.ID, Group: group})
		if !billing.HasIdentifiedPositiveTokenPricing(model) || p.Mode != BillingModeToken ||
			p.Source == PricingSourceGroup || !pricingNeedsFallback(p.channelPricing) ||
			(p.channelPricing != nil && len(p.channelPricing.Intervals) > 0) || p.BasePricing == nil ||
			p.BasePricing.InputPricePerToken <= 0 || p.BasePricing.OutputPricePerToken <= 0 {
			return false
		}
	}
	return true
}

func validReviewTokenCost(c *CostBreakdown) bool {
	return c != nil && (c.BillingMode == "" || c.BillingMode == string(BillingModeToken)) &&
		c.TotalCost > 0 && !math.IsInf(c.TotalCost, 0) && c.ActualCost >= 0 && !math.IsInf(c.ActualCost, 0)
}

// Called inside the response_model declaration guard (no conflicts or media).
func (s *OpenAIGatewayService) useSolReviewPrice(ctx context.Context, in *OpenAIRecordUsageInput, baseline, response string, baseCost, solCost *CostBreakdown) bool {
	if baseline != codexAutoReviewModel || response != solReviewModel || in == nil || in.Result == nil ||
		in.CyberBlocked || in.BillingModelSource != BillingModelSourceResponse || in.Result.UpstreamResponseModelConflict ||
		in.OriginalModel != codexAutoReviewModel || in.Result.Model != codexAutoReviewModel ||
		upstreamSentModel(in.Result.Model, in.Result.UpstreamModel) != codexAutoReviewModel ||
		(in.ChannelMappedModel != "" && in.ChannelMappedModel != codexAutoReviewModel) {
		return false
	}
	if in.APIKey == nil || in.APIKey.GroupID == nil || in.APIKey.Group == nil || in.APIKey.Group.ID != *in.APIKey.GroupID ||
		!solReviewRoute(in.Account, in.APIKey.Group) || !validReviewTokenCost(baseCost) || !validReviewTokenCost(solCost) {
		return false
	}
	return solReviewSchedule(ctx, s.resolver, s.billingService, in.APIKey.Group)
}

// Only the explicitly billed price card is public. Do not expose raw upstream
// metadata or infer a historical charge from a provider's response label.
func (l *UsageLog) PublicPricingModel() *string {
	if l == nil || l.BillingTier == nil || *l.BillingTier != solReviewTier ||
		l.RequestedModel != codexAutoReviewModel || l.Model != codexAutoReviewModel {
		return nil
	}
	model := solReviewModel
	return &model
}
