//go:build unit

package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type fzyMissingUsageRepo struct {
	fzyAssetReconcileBillingRepoStub
	observed []string
	err      error
}

func (r *fzyMissingUsageRepo) DeferFZYVideoUsage(_ context.Context, id string) (FZYVideoUsageUpdate, error) {
	r.observed = append(r.observed, id)
	return FZYVideoUsageUpdate{Checks: len(r.observed)}, r.err
}

func TestFZYVideoMissingUsageReconciliation(t *testing.T) {
	const done = `{"status":"done","result_expired":true,"video":{"url":"https://example.invalid/expired"}}`
	const late = `{"status":"done","video":{"url":"https://example.invalid/output"},"provider_token_usage":{"completion_tokens":42}}`
	for _, tc := range []struct {
		name, body                                   string
		confirmed, deferUsage, expectError, loadUser bool
	}{
		{name: "completed", body: done, deferUsage: true},
		{name: "expired after success", body: `{"status":"expired"}`, confirmed: true, deferUsage: true},
		{name: "failure after success", body: `{"status":"failed"}`, confirmed: true, deferUsage: true},
		{name: "pending after success", body: `{"status":"pending"}`, confirmed: true, deferUsage: true},
		{name: "404 after success", confirmed: true, deferUsage: true},
		{name: "404 alone is not success", expectError: true},
		{name: "done without usable result", body: `{"status":"done"}`},
		// The stub rejects a billing user lookup. Reaching that lookup proves
		// positive usage exits the missing-usage path.
		{name: "late usage", body: late, confirmed: true, loadUser: true, expectError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodGet || req.Header.Get("X-Meteor-Billing-Only") != "1" {
					t.Error("expected a billing-only status lookup")
				}
				if tc.body == "" {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			account := fzyAssetTestAccount()
			account.Credentials["base_url"] = server.URL + "/provider/fzyinghe/v1"
			repo := &fzyMissingUsageRepo{}
			users := &fzyAssetReconcileUserRepoStub{}
			svc := &OpenAIGatewayService{
				cfg:         &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true}}},
				accountRepo: &fzyAssetReconcileAccountRepoStub{account: account}, userRepo: users, usageBillingRepo: repo,
			}
			job := &FZYVideoBillingJob{ID: "test-reservation", TaskID: "test-task", AccountID: account.ID, UserID: 11, APIKeyID: 22, Status: "pending", Price: FZYVideoPriceSnapshot{Model: "tencent-mps-superres", BillingMode: "token"}}
			if tc.confirmed {
				since := time.Now().Add(-time.Hour)
				job.MissingUsageSince = &since
			}
			err := svc.reconcileFZYVideoJob(context.Background(), repo, job)
			require.Equal(t, tc.expectError, err != nil, "unexpected reconcile result: %v", err)
			require.Equal(t, tc.loadUser, users.loads == 1)
			require.Empty(t, repo.releases)
			if tc.deferUsage {
				require.Equal(t, []string{job.ID}, repo.observed)
			} else {
				require.Empty(t, repo.observed)
			}
		})
	}
}

func TestFZYVideoClientRecordsFirstMissingUsageOnly(t *testing.T) {
	repo := &fzyMissingUsageRepo{}
	svc := &OpenAIGatewayService{usageBillingRepo: repo}
	ctx := context.Background()
	job := &FZYVideoBillingJob{ID: "test-reservation", Status: "pending", Price: FZYVideoPriceSnapshot{BillingMode: "token"}}
	require.NoError(t, svc.ObserveFZYVideoMissingUsage(ctx, job))
	since := time.Now().Add(-time.Hour)
	job.MissingUsageSince = &since
	require.NoError(t, svc.ObserveFZYVideoMissingUsage(ctx, job))
	job.MissingUsageSince = nil
	for _, mode := range []string{"second", "task"} {
		job.Price.BillingMode = mode
		require.NoError(t, svc.ObserveFZYVideoMissingUsage(ctx, job))
	}
	job.Price.BillingMode = "token"
	for _, status := range []string{"manual_review", "released", "settled", "reserved"} {
		job.Status = status
		require.NoError(t, svc.ObserveFZYVideoMissingUsage(ctx, job))
	}
	require.Equal(t, []string{job.ID}, repo.observed)
	job.Status = "pending"
	repo.err = errors.New("write failed")
	require.ErrorIs(t, svc.ObserveFZYVideoMissingUsage(ctx, job), repo.err)
}
