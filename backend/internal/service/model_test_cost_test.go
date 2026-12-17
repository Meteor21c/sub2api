//go:build unit

package service

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBusinessMonitorModelTestUsesMeasuredUsageAndFreshProbe(t *testing.T) {
	s, in, _, _, _ := reviewPricingFixture(t)
	now := time.Now()
	received, fresh := now.Add(-time.Minute), now.Add(time.Minute)
	account := in.Account
	u := TestUsage{PromptTokens: 16000, CompletionTokens: 1100, CachedTokens: 6000, UsageSource: "upstream"}
	snapshot := &UpstreamBillingProbeSnapshot{Status: "ok", ReceivedAt: &received, FreshUntil: &fresh,
		Data: map[string]any{"billing_scope": "token", "resolved_rate_multiplier": 0.13, "peak_rate_enabled": false}}
	account.Extra = map[string]any{UpstreamBillingProbeExtraKey: snapshot}
	cost := func(u TestUsage, model string, at time.Time) *float64 {
		return estimatedModelTestCost(s.billingService, account, model, u, at)
	}
	got := cost(u, solReviewModel, now)
	require.NotNil(t, got)
	require.InDelta(t, (10000*2+1100*10+6000*.1)*.13/1e6, *got, 1e-12)
	require.Equal(t, 10000, u.billingTokens(account).InputTokens)
	require.Equal(t, 16000, u.billingTokens(&Account{Platform: PlatformAnthropic}).InputTokens)
	require.Nil(t, cost(u, solReviewModel, fresh.Add(time.Second)))
	require.Nil(t, cost(u, solReviewModel, received.Add(-time.Second)))
	require.Nil(t, cost(u, "missing-benchmark-price", now))
	for _, source := range []string{"", "mixed", "estimated"} {
		v := u
		v.UsageSource = source
		require.Nil(t, cost(v, solReviewModel, now))
	}
	bad := u
	bad.CachedTokens = bad.PromptTokens + 1
	require.Nil(t, cost(bad, solReviewModel, now))
	snapshot.Data["resolved_rate_multiplier"] = 0
	require.NotNil(t, cost(u, solReviewModel, now))
	require.Zero(t, *cost(u, solReviewModel, now))
	snapshot.Status = "failed"
	require.Nil(t, cost(u, solReviewModel, now))
	account.Extra = nil
	require.Nil(t, cost(u, solReviewModel, now))
	for _, v := range []any{&ModelTestJob{UpstreamTestCost: got}, &AccountTestDebugResult{upstreamTestCost: got}} {
		encoded, err := json.Marshal(v)
		require.NoError(t, err)
		require.NotContains(t, string(encoded), "test_cost")
		require.NotContains(t, string(encoded), "TestCost")
	}
}

func TestBusinessMonitorTestCostsStaySeparateAcrossDays(t *testing.T) {
	wallet := func(known bool) BusinessMonitorWallet {
		w := BusinessMonitorWallet{CostVersion: businessCostVersion, Revenue: 5, RequestCount: 1, BalanceComplete: true,
			BalanceStart: businessAmount(10), BalanceEnd: businessAmount(8.75),
			ExpectedCost: businessAmount(0), SubscriptionExpectedCost: businessAmount(0)}
		businessApplyProbeCost(&w, businessAccount{ProbeRate: businessAmount(.1), RateStatus: "ok"},
			BusinessMonitorCostBasis{StandardCost: 10, RequestCount: 1, Revenue: 5})
		c := BusinessMonitorTestCosts{Runs: 1}
		if known {
			c.PricedRuns, c.EstimatedCost = 1, .25
		}
		businessApplyTestCosts(&w, c)
		businessFinalizeWallet(&w)
		return w
	}
	first, second := wallet(true), wallet(false)
	require.Zero(t, *first.Deviation)
	require.Equal(t, 3.75, *first.GrossProfit)
	require.Nil(t, second.ExpectedCost)
	require.Nil(t, second.Deviation)
	require.True(t, second.Partial)
	require.Equal(t, 1.0, *businessWalletEstimate(second).Cost)
	for i := 0; i < 2; i++ {
		businessApplyCreditOverride(&first, businessAmount(.5), "same edit")
		require.NotNil(t, first.Deviation)
		require.Equal(t, .5, *first.Deviation)
		require.Equal(t, 1.25, *first.ExpectedCost)
	}
	businessMergeWallet(&first, second)
	s := businessSummarize([]BusinessMonitorWallet{first})
	require.Equal(t, BusinessMonitorTestCosts{Runs: 2, PricedRuns: 1, EstimatedCost: .25}, s.TestCosts)
	require.Equal(t, int64(2), s.Estimate.CoveredRequests)
	require.Equal(t, 10.0, s.Revenue)
	require.Equal(t, 2.25, *s.Estimate.Cost)
	require.Equal(t, 7.75, *s.Estimate.GrossProfit)
	require.Nil(t, s.ExpectedCost)
}

func TestBusinessMonitorTestOnlyWallet(t *testing.T) {
	for _, known := range []bool{true, false} {
		w := BusinessMonitorWallet{ExpectedCost: businessAmount(0), SubscriptionExpectedCost: businessAmount(0)}
		c := BusinessMonitorTestCosts{Runs: 1}
		if known {
			c.PricedRuns, c.EstimatedCost = 1, .5
		}
		businessApplyTestCosts(&w, c)
		businessFinalizeWallet(&w)
		s := businessSummarize([]BusinessMonitorWallet{w})
		require.Zero(t, s.Revenue)
		require.Zero(t, s.Estimate.CoveredRequests)
		if known {
			require.Equal(t, .5, *s.Estimate.Cost)
			require.Equal(t, -.5, *s.Estimate.GrossProfit)
		} else {
			require.Nil(t, s.Estimate.Cost)
			require.Nil(t, s.Estimate.GrossProfit)
		}
	}
}
