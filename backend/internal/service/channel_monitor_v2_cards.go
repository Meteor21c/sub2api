package service

import (
	"context"
	"sort"
	"time"
)

// ChannelMonitorV2Cards is a narrow projection of the same platform/group
// rollups as the diagnostics matrix. Do not serialize operational counters,
// thresholds, ignored error categories or per-user data here.
type ChannelMonitorV2Cards struct {
	Coverage               ChannelMonitorV2Coverage `json:"coverage"`
	RefreshIntervalSeconds int                      `json:"refresh_interval_seconds"`
	Items                  []ChannelMonitorV2Card   `json:"items"`
}

type ChannelMonitorV2Card struct {
	Platform       string                       `json:"platform"`
	GroupID        int64                        `json:"group_id"`
	GroupName      string                       `json:"group_name"`
	RateMultiplier *float64                     `json:"rate_multiplier"`
	Summary        ChannelMonitorV2CardMetrics  `json:"summary"`
	Buckets        []ChannelMonitorV2CardBucket `json:"buckets"`
}

type ChannelMonitorV2CardBucket struct {
	BucketStart time.Time `json:"bucket_start"`
	ChannelMonitorV2CardMetrics
}

type ChannelMonitorV2CardMetrics struct {
	State             string   `json:"state"`
	Availability      *float64 `json:"availability"`
	AvailabilityState string   `json:"availability_state"`
	TTFTP50Ms         *int64   `json:"ttft_p50_ms"`
	CacheRate         *float64 `json:"cache_rate"`
	TTFTState         string   `json:"ttft_state"`
}

func channelMonitorV2CardMetrics(m ChannelMonitorV2Metric, health ChannelMonitorV2Health) ChannelMonitorV2CardMetrics {
	if m.RequestCount == 0 {
		return ChannelMonitorV2CardMetrics{State: "empty", AvailabilityState: "unknown", TTFTState: "unknown"}
	}
	if m.EligibleRequestCount() == 0 {
		return ChannelMonitorV2CardMetrics{State: "no_eligible_samples", AvailabilityState: "unknown", TTFTState: "unknown"}
	}
	available := 1 - m.ErrorRate
	result := ChannelMonitorV2CardMetrics{
		State: health.Overall, Availability: &available, AvailabilityState: health.ErrorRate,
		TTFTP50Ms: m.TTFT.P50Ms, TTFTState: health.TTFT,
	}
	if m.CacheRateDenominator > 0 {
		result.CacheRate = &m.CacheRate
	}
	return result
}

// Cards uses the same repository filtering as Matrix. A nil rates map means
// rate lookup failed; an empty map means the viewer has no overrides.
func (s *ChannelMonitorV2Service) Cards(ctx context.Context, filter ChannelMonitorV2Filter, rates map[int64]float64) (*ChannelMonitorV2Cards, error) {
	cfg, err := s.getEnabledConfig(ctx)
	if err != nil {
		return nil, err
	}
	cardConfig := *cfg
	cardConfig.HealthThresholds = NormalizeChannelMonitorV2HealthThresholds(cfg.HealthThresholds)
	cardConfig.HealthThresholds.MinimumSample = cardConfig.HealthThresholds.CardMinimumSample
	matrix, err := s.repo.GetMatrix(ctx, filter, cardConfig, ChannelMonitorV2GroupByPlatformGroup, false)
	if err != nil {
		return nil, err
	}
	out := &ChannelMonitorV2Cards{
		RefreshIntervalSeconds: cfg.RefreshIntervalSeconds,
		Coverage:               matrix.Coverage,
		Items:                  make([]ChannelMonitorV2Card, 0, len(matrix.Items)),
	}
	now := s.now()
	sort.SliceStable(matrix.Items, func(i, j int) bool {
		a, b := matrix.Items[i].ActiveGroup, matrix.Items[j].ActiveGroup
		if a == nil || b == nil {
			return a != nil
		}
		return a.SortOrder < b.SortOrder
	})
	for i := range matrix.Items {
		row := &matrix.Items[i]
		// Historical traffic can outlive a group. Never advertise deleted or
		// disabled groups as available channels.
		if row.GroupID == nil || row.ActiveGroup == nil {
			continue
		}
		card := ChannelMonitorV2Card{
			Platform: row.Platform, GroupID: *row.GroupID, GroupName: row.GroupName,
			Summary: channelMonitorV2CardMetrics(row.Metrics, row.Health),
			Buckets: make([]ChannelMonitorV2CardBucket, 0, len(row.Buckets)),
		}
		if rates != nil {
			rate, exists := rates[card.GroupID]
			if !exists {
				rate = row.ActiveGroup.RateMultiplier
			}
			rate *= row.ActiveGroup.PeakMultiplierAt(now)
			card.RateMultiplier = &rate
		}
		for _, bucket := range row.Buckets {
			card.Buckets = append(card.Buckets, ChannelMonitorV2CardBucket{
				BucketStart:                 bucket.BucketStart,
				ChannelMonitorV2CardMetrics: channelMonitorV2CardMetrics(bucket.Metrics, bucket.Health),
			})
		}
		out.Items = append(out.Items, card)
	}
	return out, nil
}
