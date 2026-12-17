package service

import (
	"math"
	"time"
)

func (u TestUsage) billingTokens(a *Account) UsageTokens {
	if a != nil && isOpenAICompatibleGroupPlatform(a.Platform) {
		// In a Responses usage packet, input already includes cache reads.
		return (OpenAIUsage{
			InputTokens: u.PromptTokens, OutputTokens: u.CompletionTokens,
			CacheReadInputTokens: u.CachedTokens, CacheCreationInputTokens: u.CacheCreationTokens,
		}).billingUsageTokens()
	}
	return UsageTokens{InputTokens: u.PromptTokens, OutputTokens: u.CompletionTokens,
		CacheReadTokens: u.CachedTokens, CacheCreationTokens: u.CacheCreationTokens}
}

// No customer, group or bookkeeping multiplier enters internal probe costs.
// Missing usage, an unidentifiable price or a stale probe means "unpriced".
func estimatedModelTestCost(billing *BillingService, account *Account, model string, u TestUsage, at time.Time) *float64 {
	if account == nil || account.ID <= 0 || u.UsageSource != "upstream" || u.PromptTokens <= 0 ||
		u.CompletionTokens <= 0 || u.CachedTokens < 0 || u.CacheCreationTokens < 0 ||
		!billing.HasIdentifiedPositiveTokenPricing(model) {
		return nil
	}
	// Unverified token conventions (in particular native Gemini thoughts)
	// must not silently be costed as ordinary OpenAI text.
	if isOpenAICompatibleGroupPlatform(account.Platform) {
		if u.CachedTokens > u.PromptTokens || u.CacheCreationTokens > u.PromptTokens-u.CachedTokens {
			return nil
		}
	} else if account.Platform != PlatformAnthropic {
		return nil
	}
	snapshot := decodeUpstreamBillingProbeSnapshot(account.Extra)
	if snapshot == nil || snapshot.Status != UpstreamBillingProbeStatusOK || snapshot.ReceivedAt == nil ||
		snapshot.FreshUntil == nil || snapshot.ReceivedAt.After(at) || snapshot.FreshUntil.Before(at) {
		return nil
	}
	rate, ok := upstreamBillingRateAt(snapshot.Data, at)
	if !ok {
		return nil
	}
	longContext := accountStatsLongContextPricingEnabled(openAILongContextBillingGate(account))
	base := tryModelFilePricing(billing, model, u.billingTokens(account), "", at, longContext)
	if base == nil {
		return nil
	}
	cost := *base * rate
	if math.IsNaN(cost) || math.IsInf(cost, 0) || cost < 0 || cost >= 1e16 {
		return nil
	}
	return &cost
}
