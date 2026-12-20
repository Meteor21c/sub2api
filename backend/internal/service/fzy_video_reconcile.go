package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

// The normal status endpoint settles immediately. This small background pass
// handles tasks whose browser/client stopped polling after creation. It asks
// the bridge for status only: no video download and no server-side build/load.
func (s *OpenAIGatewayService) runFZYVideoReconciler() {
	ticker := time.NewTicker(90 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		if err := s.reconcileFZYVideoJobs(ctx); err != nil {
			logger.L().Warn("fzy_video.reconcile_pass_failed", zap.Error(err))
		}
		cancel()
	}
}

func (s *OpenAIGatewayService) reconcileFZYVideoJobs(ctx context.Context) error {
	repo, err := s.FZYVideoBillingRepository()
	if err != nil {
		return err
	}
	jobs, err := repo.ListPendingFZYVideos(ctx, 3)
	if err != nil {
		return err
	}
	for _, job := range jobs {
		claimed, err := repo.ClaimFZYVideoCheck(ctx, job.ID)
		if err != nil {
			logger.L().Warn("fzy_video.reconcile_claim_failed", zap.String("reservation_id", job.ID), zap.Error(err))
			continue
		}
		if !claimed {
			continue
		}
		if err := s.reconcileFZYVideoJob(ctx, repo, job); err != nil {
			logger.L().Warn("fzy_video.reconcile_job_failed", zap.String("reservation_id", job.ID), zap.Error(err))
		}
	}
	orphans, err := repo.ListStaleFZYReservations(ctx, 3)
	if err != nil {
		return err
	}
	for _, orphan := range orphans {
		logger.L().Error("fzy_video.unbound_reservation_expired", zap.String("reservation_id", orphan.ID))
		if err := s.ReleaseFZYVideoBilling(ctx, orphan.ID, orphan.UserID); err != nil {
			logger.L().Error("fzy_video.unbound_reservation_release_failed", zap.String("reservation_id", orphan.ID), zap.Error(err))
		}
	}
	return nil
}

type fzyReconcileQuotaUpdater struct{}

func (fzyReconcileQuotaUpdater) UpdateQuotaUsed(context.Context, int64, float64) error { return nil }
func (fzyReconcileQuotaUpdater) UpdateRateLimitUsage(context.Context, int64, float64) error {
	return nil
}

// ObserveFZYVideoMissingUsage handles a client status or download response.
// Only the worker advances an existing schedule. A client can still settle a
// pending job immediately when the provider returns real usage.
func (s *OpenAIGatewayService) ObserveFZYVideoMissingUsage(ctx context.Context, job *FZYVideoBillingJob) error {
	if job == nil || job.Status != "pending" || !job.Price.RequiresOutputTokens() || job.MissingUsageSince != nil {
		return nil
	}
	repo, err := s.FZYVideoBillingRepository()
	if err != nil {
		return err
	}
	return deferFZYVideoUsage(ctx, repo, job)
}

func deferFZYVideoUsage(ctx context.Context, repo FZYVideoBillingRepository, job *FZYVideoBillingJob) error {
	billingCtx, cancel := detachedBillingContext(ctx)
	defer cancel()
	update, err := repo.DeferFZYVideoUsage(billingCtx, job.ID)
	if err != nil {
		return err
	}
	switch {
	case update.ManualReview:
		logger.L().Warn("fzy_video.usage_manual_review", zap.String("reservation_id", job.ID),
			zap.String("model", job.Price.Model), zap.Int("checks", update.Checks))
	case update.Checks == 1:
		logger.L().Warn("fzy_video.usage_pending", zap.String("reservation_id", job.ID), zap.String("model", job.Price.Model))
	}
	return nil
}

func (s *OpenAIGatewayService) lookupFZYVideoStatus(ctx context.Context, job *FZYVideoBillingJob) (*Account, []byte, error) {
	account, err := s.accountRepo.GetByID(ctx, job.AccountID)
	if err != nil || job.Price.IsPerTask() && !IsHajimiVideoAccount(account) ||
		!job.Price.IsPerTask() && !IsFZYVideoBridgeAccount(account) {
		return nil, nil, errors.New("video provider account is unavailable")
	}
	credential := account
	if !job.Price.IsPerTask() {
		credential, err = resolveCredentialAccount(ctx, s.accountRepo, account)
		if err != nil {
			return nil, nil, err
		}
	}
	token := strings.TrimSpace(credential.GetCredential("api_key"))
	if token == "" {
		return nil, nil, errors.New("FZY video provider credential is unavailable")
	}
	target, err := buildGrokMediaURL(account, s.cfg, GrokMediaEndpointVideoStatus, job.TaskID)
	if err != nil {
		return nil, nil, err
	}
	ctx = WithHTTPUpstreamRedirectsDisabled(ctx)
	if job.Price.IsPerTask() {
		ctx = WithHTTPUpstreamPublicHostsOnly(ctx)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	var resp *http.Response
	if job.Price.IsPerTask() {
		proxyURL := ""
		if account.ProxyID != nil && account.Proxy != nil {
			proxyURL = account.Proxy.URL()
		}
		resp, err = s.httpUpstream.Do(req, proxyURL, account.ID, account.Concurrency)
	} else {
		req.Header.Set("X-Meteor-Billing-Only", "1")
		applyFZYAssetRequestHeaders(req.Header, account, fzyAssetRequestIdentity{userID: job.UserID})
		resp, err = (&http.Client{Timeout: 12 * time.Second}).Do(req)
	}
	if err != nil {
		return nil, nil, errors.New("video provider status request failed")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, errors.New("FZY video status lookup returned a non-success response")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || !gjson.ValidBytes(body) {
		return nil, nil, errors.New("FZY video status response is invalid")
	}
	if job.Price.IsPerTask() {
		body, err = NormalizeHajimiVideoStatus(body, job.TaskID, "")
		if err != nil {
			return nil, nil, err
		}
	}
	return account, body, nil
}

func (s *OpenAIGatewayService) reconcileFZYVideoJob(ctx context.Context, repo FZYVideoBillingRepository, job *FZYVideoBillingJob) error {
	if job == nil || job.TaskID == "" || job.Status != "pending" || s.accountRepo == nil || s.userRepo == nil {
		return ErrFZYVideoBillingUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	account, body, err := s.lookupFZYVideoStatus(ctx, job)
	if err != nil {
		if job.MissingUsageSince == nil {
			return err
		}
		// After a confirmed completion the upstream task or its URL can
		// disappear. Preserve the hold and honor the original review deadline.
		logger.L().Debug("fzy_video.usage_lookup_unavailable", zap.String("reservation_id", job.ID), zap.Error(err))
		return deferFZYVideoUsage(ctx, repo, job)
	}
	if !IsGrokVideoStatusBillable(body) {
		if job.MissingUsageSince != nil {
			return deferFZYVideoUsage(ctx, repo, job)
		}
		switch strings.ToLower(strings.TrimSpace(gjson.GetBytes(body, "status").String())) {
		case "failed", "expired", "cancelled", "canceled":
			return s.ReleaseFZYVideoBilling(ctx, job.ID, job.UserID)
		}
		return nil
	}
	usage := providerTokenUsageFromGrokStatus(body)
	if job.Price.RequiresOutputTokens() && usage.OutputTokens <= 0 {
		return deferFZYVideoUsage(ctx, repo, job)
	}
	user, err := s.userRepo.GetByID(ctx, job.UserID)
	if err != nil || user == nil {
		return errors.New("FZY video billing user is unavailable")
	}
	key, err := repo.LoadFZYVideoAPIKey(ctx, job.APIKeyID)
	if err != nil || key == nil || key.UserID != job.UserID {
		return errors.New("FZY video billing API key is unavailable")
	}
	key.User = user
	result := &OpenAIForwardResult{
		RequestID: StableGrokVideoBillingRequestID(job.TaskID), ResponseID: job.TaskID,
		Model: job.Price.Model, BillingModel: job.Price.Model, UpstreamModel: job.Price.Model,
		Usage: usage, VideoCount: 1, FZYVideoBill: job,
		VideoDurationSeconds: int(gjson.GetBytes(body, "video.duration").Int()),
		Duration:             time.Since(job.CreatedAt),
		FZYVideoUsage:        ParseFZYVideoProviderUsage(body),
	}
	return s.RecordUsage(ctx, &OpenAIRecordUsageInput{
		Result: result, APIKey: key, User: user, Account: account,
		QuotaPlatform: PlatformGrok, APIKeyService: fzyReconcileQuotaUpdater{},
		RequestPayloadHash: HashUsageRequestPayload([]byte(job.TaskID)),
	})
}
