package service

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHajimiFixedTariffIsIndependentOfDurationAndFZYMiniMaxBilling(t *testing.T) {
	const model = "MiniMax-H3"
	account := &Account{ID: 99, Platform: PlatformGrok, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"base_url": "https://canvas.hajimi.chat/v1", "model_mapping": map[string]any{model: model}},
		Extra: map[string]any{"hajimi_video_prices": map[string]any{
			model: map[string]any{"upstream_per_task": 6, "sale_per_task": 6.9},
		}},
	}
	gateway := &OpenAIGatewayService{}
	key := &APIKey{ID: 5, Group: &Group{ID: 42}, User: &User{ID: 19}}
	for _, body := range []string{`{"duration":3}`, `{"seconds":15,"resolution":"720p"}`} {
		job, err := gateway.PrepareHajimiVideoBilling(account, key, model, []byte(body))
		require.NoError(t, err)
		require.Equal(t, 5.0, job.HoldAmount)
		require.False(t, job.Price.RequiresOutputTokens())
		require.Equal(t, int64(42), job.Price.GroupID)
		cost, err := calculateFZYVideoCostForProviderUsage(job, 0, 5, nil)
		require.NoError(t, err)
		require.Equal(t, 6.9, cost.ActualCost)
		upstream, err := job.Price.ProviderCostForProviderUsage(0, 0, nil)
		require.NoError(t, err)
		require.Equal(t, 6.0, upstream)
		preview := job.PricingPreview()
		require.Equal(t, "6.9", preview["sale_per_task"])
		require.NotContains(t, preview, "official_per_task")
		require.NotContains(t, preview, "upstream_per_task")
		require.NotContains(t, preview, "markup_rate")
	}

	catalog, err := json.Marshal(HajimiVideoCatalog(account))
	require.NoError(t, err)
	require.Contains(t, string(catalog), `"available_models":["MiniMax-H3"]`)
	require.Contains(t, string(catalog), `"pricing_available":true`)
	require.NotContains(t, string(catalog), "upstream_per_task")
	delete(account.Extra, "hajimi_video_prices")
	_, err = gateway.PrepareHajimiVideoBilling(account, key, model, nil)
	require.ErrorIs(t, err, ErrFZYVideoBillingUnavailable)
	catalog, err = json.Marshal(HajimiVideoCatalog(account))
	require.NoError(t, err)
	require.Contains(t, string(catalog), `"pricing_available":false`)
}
