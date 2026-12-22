package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type cardMatrixRepo struct {
	*channelMonitorV2RepoStub
	thresholds ChannelMonitorV2HealthThresholds
}

func (r *cardMatrixRepo) GetMatrix(ctx context.Context, filter ChannelMonitorV2Filter, cfg ChannelMonitorV2Config, groupBy ChannelMonitorV2GroupBy, admin bool) (*ChannelMonitorV2Matrix, error) {
	r.thresholds = cfg.HealthThresholds
	return r.channelMonitorV2RepoStub.GetMatrix(ctx, filter, cfg, groupBy, admin)
}

func TestChannelMonitorV2CardsUseConfiguredScoringWithoutChangingDiagnostics(t *testing.T) {
	for _, tc := range []struct{ configured, expected int64 }{{0, 5}, {-1, 5}, {1, 1}, {9, 9}, {10001, 10000}} {
		cfg := ChannelMonitorV2Config{Enabled: true, RefreshIntervalSeconds: 60, HealthThresholds: DefaultChannelMonitorV2HealthThresholds()}
		cfg.HealthThresholds.CardMinimumSample = tc.configured
		repo := &cardMatrixRepo{channelMonitorV2RepoStub: &channelMonitorV2RepoStub{config: cfg, matrix: &ChannelMonitorV2Matrix{}}}
		svc := NewChannelMonitorV2Service(repo)
		cards, err := svc.Cards(context.Background(), ChannelMonitorV2Filter{}, nil)
		require.NoError(t, err)
		require.NotNil(t, cards.Items)
		require.Equal(t, 60, cards.RefreshIntervalSeconds)
		require.Equal(t, ChannelMonitorV2GroupByPlatformGroup, repo.group)
		require.False(t, repo.admin)
		require.Equal(t, tc.expected, repo.thresholds.MinimumSample)
		_, err = svc.Matrix(context.Background(), ChannelMonitorV2Filter{}, ChannelMonitorV2GroupByPlatformGroup, true)
		require.NoError(t, err)
		require.Equal(t, int64(50), repo.thresholds.MinimumSample)
	}
}

func TestChannelMonitorV2CardsProjectOnlySafeMetricsAndCurrentRate(t *testing.T) {
	groupID, deleted, second := int64(8), int64(9), int64(10)
	p50 := int64(5000)
	metric := ChannelMonitorV2Metric{
		SuccessRequests: 10, ErrorRequests: 2, RequestCount: 12, ErrorRate: 1.0 / 12, SuccessRate: 10.0 / 12,
		CacheRate: .75, CacheRateDenominator: 100, TTFT: ChannelMonitorV2Latency{P50Ms: &p50, SampleCount: 10},
	}
	group := newPeakGroup(true, "14:00", "18:00", 2)
	group.RateMultiplier, group.SortOrder = 0.35, 1
	row := ChannelMonitorV2MatrixRow{
		GroupID: &groupID, ActiveGroup: group, Platform: "openai", GroupName: "Plus",
		Metrics: metric, Health: ChannelMonitorV2Health{Overall: "healthy", ErrorRate: "warning", TTFT: "warning"},
		Buckets: []ChannelMonitorV2TrendPoint{
			{BucketStart: at(15, 0), Metrics: ChannelMonitorV2Metric{RequestCount: 1, ErrorRate: 1}, Health: ChannelMonitorV2Health{Overall: "unknown"}},
			{BucketStart: at(15, 5), Metrics: ChannelMonitorV2Metric{RequestCount: 5, CacheRateDenominator: 4}, Health: ChannelMonitorV2Health{Overall: "healthy"}},
			{BucketStart: at(15, 10), Metrics: ChannelMonitorV2Metric{RequestCount: 7, ErrorRequests: 7, IgnoredErrorRequests: 7}, Health: ChannelMonitorV2Health{Overall: "unknown"}},
		},
	}
	repo := &channelMonitorV2RepoStub{
		config: ChannelMonitorV2Config{Enabled: true},
		matrix: &ChannelMonitorV2Matrix{Items: []ChannelMonitorV2MatrixRow{
			{GroupID: &deleted, GroupName: "deleted"},
			{GroupID: &second, ActiveGroup: &Group{RateMultiplier: .2, SortOrder: 2}},
			row,
		}},
	}
	svc := NewChannelMonitorV2Service(repo)
	svc.now = func() time.Time { return at(15, 10) }
	cards, err := svc.Cards(context.Background(), ChannelMonitorV2Filter{}, map[int64]float64{groupID: 0.12})
	require.NoError(t, err)
	require.Len(t, cards.Items, 2)
	c := cards.Items[0]
	require.Equal(t, groupID, c.GroupID)
	require.InDelta(t, .24, *c.RateMultiplier, 1e-10)
	require.Equal(t, .2, *cards.Items[1].RateMultiplier)
	require.Equal(t, "empty", cards.Items[1].Summary.State)
	require.Nil(t, cards.Items[1].Summary.Availability)
	require.Equal(t, "healthy", c.Summary.State)
	require.Equal(t, "warning", c.Summary.AvailabilityState)
	require.InDelta(t, 11.0/12, *c.Summary.Availability, 1e-10)
	require.Equal(t, p50, *c.Summary.TTFTP50Ms)
	require.Equal(t, "warning", c.Summary.TTFTState)
	require.Equal(t, .75, *c.Summary.CacheRate)
	require.Equal(t, "unknown", c.Buckets[0].State)
	require.Equal(t, 0.0, *c.Buckets[0].Availability)
	require.Nil(t, c.Buckets[0].CacheRate)
	require.Nil(t, c.Buckets[0].TTFTP50Ms)
	require.Equal(t, 0.0, *c.Buckets[1].CacheRate)
	require.Equal(t, "no_eligible_samples", c.Buckets[2].State)
	require.Nil(t, c.Buckets[2].Availability)
	b, err := json.Marshal(cards)
	require.NoError(t, err)
	for _, forbidden := range []string{"deleted", "request_count", "success_requests", "error_requests", "cache_rate_denominator", "user_id", "upstream", "email", "rpm", "tpm", "sample_count", "0.35", "thresholds"} {
		require.NotContains(t, string(b), forbidden)
	}
	for _, test := range []struct {
		rates map[int64]float64
		want  *float64
	}{
		{nil, nil}, {map[int64]float64{}, new(0.7)}, {map[int64]float64{groupID: 0}, new(0.0)},
	} {
		view, err := svc.Cards(context.Background(), ChannelMonitorV2Filter{}, test.rates)
		require.NoError(t, err)
		require.Equal(t, test.want, view.Items[0].RateMultiplier)
	}
	require.Equal(t, 0.35, group.RateMultiplier)
}

func TestChannelMonitorV2CardMetricsRespectSampleAndThresholdBoundaries(t *testing.T) {
	cfg := DefaultChannelMonitorV2HealthThresholds()
	cfg.MinimumSample = cfg.CardMinimumSample
	cfg.WarningErrorRate = .01
	for _, tc := range []struct {
		requests int64
		errors   float64
		state    string
	}{
		{0, 0, "unknown"}, {1, 0, "unknown"}, {4, 1, "unknown"},
		{5, 0, "healthy"}, {100, .02, "warning"}, {5, .4, "critical"},
	} {
		metric := ChannelMonitorV2Metric{RequestCount: tc.requests, ErrorRate: tc.errors}
		out := channelMonitorV2CardMetrics(metric, ChannelMonitorV2HealthForWithThresholds(metric, cfg))
		require.Equal(t, tc.state, out.AvailabilityState)
		if tc.requests == 0 {
			require.Equal(t, "empty", out.State)
			require.Nil(t, out.Availability)
		} else if tc.requests < 5 {
			require.Equal(t, "unknown", out.State)
		}
	}
}

func TestChannelMonitorV2CardsRespectFeatureSwitch(t *testing.T) {
	svc := NewChannelMonitorV2Service(&channelMonitorV2RepoStub{})
	_, err := svc.Cards(context.Background(), ChannelMonitorV2Filter{}, nil)
	require.ErrorIs(t, err, ErrChannelMonitorDisabled)
}
