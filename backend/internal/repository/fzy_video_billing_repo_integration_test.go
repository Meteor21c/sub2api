//go:build integration

package repository

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestFZYVideoBillingReserveSettleReleaseAndDeduplicate(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	// Exercise the same wrapper injected into the gateways since v0.2.22.
	repo := service.NewUsageBillingLaneCombiner(NewUsageBillingRepository(client, integrationDB))
	defer repo.Stop()
	user := mustCreateUser(t, client, &service.User{
		Email: fmt.Sprintf("fzy-video-%d@example.com", time.Now().UnixNano()), Balance: 1,
	})
	group := mustCreateGroup(t, client, &service.Group{
		Name: "fzy-video-" + uuid.NewString(), Platform: service.PlatformGrok,
		RateMultiplier: 1, SubscriptionType: service.SubscriptionTypeStandard,
	})
	account := mustCreateAccount(t, client, &service.Account{
		Name: "fzy-video-" + uuid.NewString(), Platform: service.PlatformGrok,
		Type: service.AccountTypeAPIKey,
	})
	key := mustCreateApiKey(t, client, &service.APIKey{
		UserID: user.ID, GroupID: &group.ID, Key: "sk-fzy-video-" + uuid.NewString(),
		Quota: 1, RateLimit5h: 1,
	})
	price := service.FZYVideoPriceSnapshot{
		Model: "doubao-seedance-2.0-mini", SceneCode: "mini-no-video", SceneName: "无输入视频",
		Currency: "CNY", OfficialPerMillion: "23", DiscountRate: "0.3",
		MarkupRate: "1.15", SalePerMillion: "7.935",
	}
	job := &service.FZYVideoBillingJob{
		ID: uuid.NewString(), UserID: user.ID, APIKeyID: key.ID, AccountID: account.ID,
		Price: price, HoldAmount: 0.2,
	}
	require.NoError(t, repo.ReserveFZYVideo(ctx, job))
	assertFZYVideoBalance(t, ctx, user.ID, 0.8, 0.2)
	require.NoError(t, repo.BindFZYVideo(ctx, job.ID, "fzy-task-"+job.ID))
	require.NoError(t, repo.BindFZYVideo(ctx, job.ID, "fzy-task-"+job.ID))
	loaded, err := repo.GetFZYVideoByTask(ctx, "fzy-task-"+job.ID, user.ID, key.ID, account.ID)
	require.NoError(t, err)
	require.NotNil(t, loaded)
	require.True(t, decimal.RequireFromString("7.935").Equal(decimal.RequireFromString(loaded.Price.SalePerMillion)))
	require.Equal(t, "pending", loaded.Status)
	require.Equal(t, "token", loaded.Price.BillingMode, "legacy empty mode must persist as token")

	const actual = 0.32211339
	cmd := &service.UsageBillingCommand{
		RequestID: service.StableGrokVideoBillingRequestID(loaded.TaskID),
		APIKeyID:  key.ID, UserID: user.ID, AccountID: account.ID,
		AccountType: service.AccountTypeAPIKey, Model: price.Model,
		OutputTokens: 40594, BalanceCost: actual,
		APIKeyQuotaCost: actual, APIKeyRateLimitCost: actual,
	}
	settled, err := repo.SettleFZYVideo(ctx, job.ID, 40594, actual, cmd)
	require.NoError(t, err)
	require.True(t, settled.Applied)
	assertFZYVideoBalance(t, ctx, user.ID, 0.67788661, 0)
	var quotaUsed float64
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT quota_used FROM api_keys WHERE id=$1", key.ID).Scan(&quotaUsed))
	require.InDelta(t, actual, quotaUsed, 1e-8)
	settled, err = repo.SettleFZYVideo(ctx, job.ID, 40594, actual, cmd)
	require.NoError(t, err)
	require.False(t, settled.Applied)
	assertFZYVideoBalance(t, ctx, user.ID, 0.67788661, 0)
	samples, err := repo.ListFZYVideoCostSamples(ctx, user.ID, 0, price.Model, 20)
	require.NoError(t, err)
	require.Len(t, samples, 1)
	require.Equal(t, int64(40594), samples[0].OutputTokens)
	require.InDelta(t, actual, decimal.RequireFromString(samples[0].ActualAmount).InexactFloat64(), 1e-8)
	require.Equal(t, uint64(0), repo.Stats().SingleApplies, "video settlement must not also run general usage billing")

	failed := &service.FZYVideoBillingJob{
		ID: uuid.NewString(), UserID: user.ID, APIKeyID: key.ID, AccountID: account.ID,
		Price: price, HoldAmount: 0.15,
	}
	require.NoError(t, repo.ReserveFZYVideo(ctx, failed))
	assertFZYVideoBalance(t, ctx, user.ID, 0.52788661, 0.15)
	released, err := repo.ReleaseFZYVideo(ctx, failed.ID)
	require.NoError(t, err)
	require.True(t, released)
	released, err = repo.ReleaseFZYVideo(ctx, failed.ID)
	require.NoError(t, err)
	require.False(t, released)
	assertFZYVideoBalance(t, ctx, user.ID, 0.67788661, 0)

	tooLarge := &service.FZYVideoBillingJob{
		ID: uuid.NewString(), UserID: user.ID, APIKeyID: key.ID, AccountID: account.ID,
		Price: price, HoldAmount: 2,
	}
	require.ErrorIs(t, repo.ReserveFZYVideo(ctx, tooLarge), service.ErrFZYVideoInsufficientBalance)
	assertFZYVideoBalance(t, ctx, user.ID, 0.67788661, 0)
}

func TestFZYVideoSecondBillingPersistsTariffAndSettlesWithoutTokens(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewUsageBillingRepository(client, integrationDB).(*usageBillingRepository)
	user := mustCreateUser(t, client, &service.User{Email: "kling-" + uuid.NewString() + "@example.com", Balance: 100})
	group := mustCreateGroup(t, client, &service.Group{Name: "kling-" + uuid.NewString(), Platform: service.PlatformGrok, RateMultiplier: 1, SubscriptionType: service.SubscriptionTypeStandard})
	account := mustCreateAccount(t, client, &service.Account{Name: "kling-" + uuid.NewString(), Platform: service.PlatformGrok, Type: service.AccountTypeAPIKey})
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, GroupID: &group.ID, Key: "sk-kling-" + uuid.NewString()})
	price := service.FZYVideoPriceSnapshot{Model: "kling-v3-omni", SceneCode: "noaudio-4k", SceneName: "无参考视频 无声 4K", Currency: "CNY", BillingMode: "second", OfficialPerMillion: "0", SalePerMillion: "0", OfficialPerSecond: "3", SalePerSecond: "2.2425", DiscountRate: "0.65", MarkupRate: "1.15", Resolution: "4K"}
	job := &service.FZYVideoBillingJob{ID: uuid.NewString(), UserID: user.ID, APIKeyID: key.ID, AccountID: account.ID, Price: price, DurationSeconds: 15, HoldAmount: 5}
	require.NoError(t, repo.ReserveFZYVideo(ctx, job), "the new migration must allow zero per-million prices for a seconds tariff")
	assertFZYVideoBalance(t, ctx, user.ID, 95, 5)
	taskID := "kling-task-" + job.ID
	require.NoError(t, repo.BindFZYVideo(ctx, job.ID, taskID))
	loaded, err := repo.GetFZYVideoByTask(ctx, taskID, user.ID, key.ID, account.ID)
	require.NoError(t, err)
	require.Equal(t, "second", loaded.Price.BillingMode)
	require.Equal(t, "4K", loaded.Price.Resolution)
	require.Equal(t, 15, loaded.DurationSeconds)
	require.True(t, decimal.RequireFromString("2.2425").Equal(decimal.RequireFromString(loaded.Price.SalePerSecond)))
	cmd := &service.UsageBillingCommand{RequestID: service.StableGrokVideoBillingRequestID(taskID), UserID: user.ID, APIKeyID: key.ID, AccountID: account.ID, AccountType: service.AccountTypeAPIKey, Model: price.Model, BalanceCost: 33.6375}
	result, err := repo.SettleFZYVideo(ctx, job.ID, 0, 33.6375, cmd)
	require.NoError(t, err)
	require.True(t, result.Applied)
	assertFZYVideoBalance(t, ctx, user.ID, 66.3625, 0)
	result, err = repo.SettleFZYVideo(ctx, job.ID, 0, 33.6375, cmd)
	require.NoError(t, err)
	require.False(t, result.Applied)
	assertFZYVideoBalance(t, ctx, user.ID, 66.3625, 0)
}

func assertFZYVideoBalance(t *testing.T, ctx context.Context, userID int64, wantBalance, wantFrozen float64) {
	t.Helper()
	var balance, frozen float64
	require.NoError(t, integrationDB.QueryRowContext(ctx,
		"SELECT balance,COALESCE(frozen_balance,0) FROM users WHERE id=$1", userID).Scan(&balance, &frozen))
	require.InDelta(t, wantBalance, balance, 1e-8)
	require.InDelta(t, wantFrozen, frozen, 1e-8)
}

func TestFZYVideoExtendedPriceSnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewUsageBillingRepository(client, integrationDB).(*usageBillingRepository)
	user := mustCreateUser(t, client, &service.User{Email: "fzy-snapshot-" + uuid.NewString() + "@example.com", Balance: 100})
	group := mustCreateGroup(t, client, &service.Group{Name: "fzy-snapshot-" + uuid.NewString(), Platform: service.PlatformGrok, RateMultiplier: 1, SubscriptionType: service.SubscriptionTypeStandard})
	account := mustCreateAccount(t, client, &service.Account{Name: "fzy-snapshot-" + uuid.NewString(), Platform: service.PlatformGrok, Type: service.AccountTypeAPIKey})
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, GroupID: &group.ID, Key: "sk-fzy-snapshot-" + uuid.NewString()})
	for _, name := range []string{"MiniMax-H3", "tencent-mps-superres"} {
		price := service.FZYVideoPriceSnapshot{Model: name, SceneCode: "frozen-scene", Currency: "CNY", BillingMode: "second", OfficialPerMillion: "0", SalePerMillion: "0", OfficialPerSecond: "0.5", SalePerSecond: "0.48875", DiscountRate: "0.85", MarkupRate: "1.15", Resolution: "768P", InputImageCount: 8, ExpectedInputVideo: true,
			Surcharges: []service.FZYVideoSurcharge{{Code: "input_video_seconds", MetricKey: "h3_input_video_seconds", Unit: "second", OfficialUnitPrice: "0.5", SaleUnitPrice: "0.48875"}, {Code: "extra_images", MetricKey: "h3_input_extra_images", Unit: "image", FreeUnits: 5, OfficialUnitPrice: "0.2", SaleUnitPrice: "0.1955"}}}
		if name == "tencent-mps-superres" {
			price.BillingMode, price.FrameRate, price.Resolution = "token", 60, "2K"
			price.OfficialPerMillion, price.SalePerMillion = "0.5325", "0.52051875"
			price.Surcharges, price.InputImageCount, price.ExpectedInputVideo = nil, 0, false
		}
		job := &service.FZYVideoBillingJob{ID: uuid.NewString(), UserID: user.ID, APIKeyID: key.ID, AccountID: account.ID, Price: price, DurationSeconds: 5, HoldAmount: 5, EstimatedSurchargeAmount: 0.41}
		require.NoError(t, repo.ReserveFZYVideo(ctx, job))
		taskID := "snapshot-" + job.ID
		require.NoError(t, repo.BindFZYVideo(ctx, job.ID, taskID))
		loaded, err := repo.GetFZYVideoByTask(ctx, taskID, user.ID, key.ID, account.ID)
		require.NoError(t, err)
		require.Equal(t, price, loaded.Price)
		require.InDelta(t, job.EstimatedSurchargeAmount, loaded.EstimatedSurchargeAmount, 1e-8)
		_, err = integrationDB.ExecContext(ctx, "UPDATE fzy_video_billing_jobs SET last_checked_at=NOW()-INTERVAL '31 seconds' WHERE id=$1", job.ID)
		require.NoError(t, err)
		pending, err := repo.ListPendingFZYVideos(ctx, 10)
		require.NoError(t, err)
		found := false
		for _, row := range pending {
			if row.ID == job.ID {
				require.Equal(t, price, row.Price)
				found = true
			}
		}
		require.True(t, found, "reconciliation must load the same frozen tariff")
		if name == "MiniMax-H3" {
			output, input, images := 5.0, 2.5, 8
			actual, err := loaded.Price.ProviderCostForProviderUsage(0, 5, &service.FZYVideoProviderUsage{OutputSeconds: &output, InputSeconds: &input, InputImageCount: &images})
			require.NoError(t, err)
			require.InDelta(t, 3.6975, actual, 1e-8, "material charges must survive a database reload")
		}
	}
}

func TestFZYVideoMissingUsageBackoffAndReview(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := service.NewUsageBillingLaneCombiner(NewUsageBillingRepository(client, integrationDB))
	defer repo.Stop()
	user := mustCreateUser(t, client, &service.User{Email: "review-" + uuid.NewString() + "@example.com", Balance: 10})
	group := mustCreateGroup(t, client, &service.Group{Name: "review-" + uuid.NewString(), Platform: service.PlatformGrok, RateMultiplier: 1, SubscriptionType: service.SubscriptionTypeStandard})
	account := mustCreateAccount(t, client, &service.Account{Name: "review-" + uuid.NewString(), Platform: service.PlatformGrok, Type: service.AccountTypeAPIKey})
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, GroupID: &group.ID, Key: "sk-review-" + uuid.NewString()})
	reserve := func(mode string) *service.FZYVideoBillingJob {
		t.Helper()
		price := service.FZYVideoPriceSnapshot{
			Model: "tencent-mps-superres", SceneCode: "4k", Currency: "CNY", BillingMode: mode, Resolution: "4K",
			OfficialPerMillion: "1", SalePerMillion: "1", DiscountRate: "1", MarkupRate: "1",
		}
		switch mode {
		case "task":
			price.Model, price.UpstreamPerTask, price.SalePerTask = "per-task", "1", "1.5"
		case "second":
			price.Model, price.OfficialPerSecond, price.SalePerSecond = "kling-v3", "1", "1"
		}
		job := &service.FZYVideoBillingJob{ID: uuid.NewString(), UserID: user.ID, APIKeyID: key.ID, AccountID: account.ID, Price: price, HoldAmount: 1, DurationSeconds: 10}
		job.TaskID = "test-" + job.ID
		require.NoError(t, repo.ReserveFZYVideo(ctx, job))
		require.NoError(t, repo.BindFZYVideo(ctx, job.ID, job.TaskID))
		return job
	}
	get := func(job *service.FZYVideoBillingJob) *service.FZYVideoBillingJob {
		t.Helper()
		loaded, err := repo.GetFZYVideoByTask(ctx, job.TaskID, user.ID, key.ID, account.ID)
		require.NoError(t, err)
		require.NotNil(t, loaded)
		require.Equal(t, job.Price, loaded.Price)
		return loaded
	}
	due := func(job *service.FZYVideoBillingJob) bool {
		t.Helper()
		rows, err := repo.ListPendingFZYVideos(ctx, 10)
		require.NoError(t, err)
		for _, row := range rows {
			if row.ID == job.ID {
				require.Equal(t, get(job).MissingUsageSince, row.MissingUsageSince)
				return true
			}
		}
		return false
	}
	exec := func(query, id string) {
		t.Helper()
		_, err := integrationDB.ExecContext(ctx, query, id)
		require.NoError(t, err)
	}
	// Age alone does not start the clock. Only confirmed completions may
	// block a later automatic refund.
	for _, mode := range []string{"second", "task", "token"} {
		job := reserve(mode)
		exec("UPDATE fzy_video_billing_jobs SET created_at=NOW()-INTERVAL '30 days' WHERE id=$1", job.ID)
		if mode != "token" {
			update, err := repo.DeferFZYVideoUsage(ctx, job.ID)
			require.NoError(t, err)
			require.Zero(t, update)
		}
		require.Nil(t, get(job).MissingUsageSince)
		released, err := repo.ReleaseFZYVideo(ctx, job.ID)
		require.NoError(t, err)
		require.True(t, released)
	}
	assertFZYVideoBalance(t, ctx, user.ID, 10, 0)
	job := reserve("token")
	exec("UPDATE fzy_video_billing_jobs SET created_at=NOW()-INTERVAL '40 days' WHERE id=$1", job.ID)
	require.True(t, due(job))
	claimed, err := repo.ClaimFZYVideoCheck(ctx, job.ID)
	require.NoError(t, err)
	require.True(t, claimed)
	claimed, err = repo.ClaimFZYVideoCheck(ctx, job.ID)
	require.NoError(t, err)
	require.False(t, claimed)

	// Race a status poll with the worker. Only one returns a first notice.
	type observation struct {
		update service.FZYVideoUsageUpdate
		err    error
	}
	events := make(chan observation, 6)
	for range cap(events) {
		go func() {
			update, err := repo.DeferFZYVideoUsage(ctx, job.ID)
			events <- observation{update, err}
		}()
	}
	first := 0
	for range cap(events) {
		event := <-events
		require.NoError(t, event.err)
		require.False(t, event.update.ManualReview)
		first += event.update.Checks
	}
	require.Equal(t, 1, first)
	since := get(job).MissingUsageSince
	require.NotNil(t, since)
	assertSchedule := func(seconds int) {
		t.Helper()
		var interval float64
		require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT EXTRACT(EPOCH FROM next_reconcile_at-updated_at) FROM fzy_video_billing_jobs WHERE id=$1", job.ID).Scan(&interval))
		require.InDelta(t, seconds, interval, 0.01)
		require.Equal(t, since, get(job).MissingUsageSince)
		require.False(t, due(job))
	}
	exec("UPDATE fzy_video_billing_jobs SET last_checked_at=NOW()-INTERVAL '1 minute' WHERE id=$1", job.ID)
	assertSchedule(300)
	claimed, err = repo.ClaimFZYVideoCheck(ctx, job.ID)
	require.NoError(t, err)
	require.False(t, claimed)
	for i, seconds := range []int{900, 3600, 14400, 14400} {
		exec("UPDATE fzy_video_billing_jobs SET next_reconcile_at=NOW() WHERE id=$1", job.ID)
		require.True(t, due(job))
		update, err := repo.DeferFZYVideoUsage(ctx, job.ID)
		require.NoError(t, err)
		require.Equal(t, service.FZYVideoUsageUpdate{Checks: i + 2}, update)
		assertSchedule(seconds)
	}
	released, err := repo.ReleaseFZYVideo(ctx, job.ID)
	require.NoError(t, err)
	require.False(t, released, "a later expired download must not release a successful job")
	exec("UPDATE fzy_video_billing_jobs SET missing_usage_since=NOW()-INTERVAL '23 hours',next_reconcile_at=NOW() WHERE id=$1", job.ID)
	update, err := repo.DeferFZYVideoUsage(ctx, job.ID)
	require.NoError(t, err)
	require.False(t, update.ManualReview)
	var capped bool
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT next_reconcile_at=missing_usage_since+INTERVAL '24 hours' FROM fzy_video_billing_jobs WHERE id=$1", job.ID).Scan(&capped))
	require.True(t, capped)
	exec("UPDATE fzy_video_billing_jobs SET missing_usage_since=NOW()-INTERVAL '24 hours',next_reconcile_at=NOW() WHERE id=$1", job.ID)
	update, err = repo.DeferFZYVideoUsage(ctx, job.ID)
	require.NoError(t, err)
	require.True(t, update.ManualReview)
	require.Equal(t, "manual_review", get(job).Status)
	require.False(t, due(job))
	update, err = repo.DeferFZYVideoUsage(ctx, job.ID)
	require.NoError(t, err)
	require.Zero(t, update)
	released, err = repo.ReleaseFZYVideo(ctx, job.ID)
	require.NoError(t, err)
	require.False(t, released)
	cmd := &service.UsageBillingCommand{RequestID: service.StableGrokVideoBillingRequestID(job.TaskID), UserID: user.ID, APIKeyID: key.ID, AccountID: account.ID, AccountType: service.AccountTypeAPIKey, Model: job.Price.Model, BalanceCost: 0.4, OutputTokens: 400000}
	_, err = repo.SettleFZYVideo(ctx, job.ID, 400000, 0.4, cmd)
	require.Error(t, err, "manual review must not allow an automatic charge")
	assertFZYVideoBalance(t, ctx, user.ID, 9, 1)

	// Late usage during backoff may settle immediately and exactly once.
	late := reserve("token")
	_, err = repo.DeferFZYVideoUsage(ctx, late.ID)
	require.NoError(t, err)
	cmd.RequestID = service.StableGrokVideoBillingRequestID(late.TaskID)
	cmd.RequestFingerprint = ""
	for _, applied := range []bool{true, false} {
		result, err := repo.SettleFZYVideo(ctx, late.ID, 400000, 0.4, cmd)
		require.NoError(t, err)
		require.Equal(t, applied, result.Applied)
	}
	update, err = repo.DeferFZYVideoUsage(ctx, late.ID)
	require.NoError(t, err)
	require.Zero(t, update)
	require.Equal(t, "settled", get(late).Status)
	assertFZYVideoBalance(t, ctx, user.ID, 8.6, 1)
}
