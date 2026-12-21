//go:build unit

package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestClaudeRelay404Policy(t *testing.T) {
	const model = "claude-fable-5-2"
	const body = `{"error":{"message":"Model \"claude-fable-5-2\" is not supported by any configured account in this group","type":"model_not_found"},"type":"error"}`
	for _, tc := range []struct {
		pool, pass, rule, wantNext bool
		body                       string
	}{
		{true, false, false, false, body}, {true, true, false, false, body}, {true, true, true, true, body},
		{true, false, true, true, body}, {true, true, true, false, `{"error":{"message":"route missing","type":"not_found_error"}}`},
		{false, false, false, true, body},
	} {
		t.Run(fmt.Sprintf("pool=%v_pass=%v_rule=%v_next=%v", tc.pool, tc.pass, tc.rule, tc.wantNext), func(t *testing.T) {
			repo := &modelNotFoundAccountRepoStub{}
			svc := &GatewayService{rateLimitService: &RateLimitService{accountRepo: repo}}
			account := &Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true,
				Credentials: map[string]any{"pool_mode": tc.pool, "temp_unschedulable_enabled": tc.rule,
					"temp_unschedulable_rules": []any{map[string]any{"error_code": 404, "scope": "model", "duration_minutes": 15, "keywords": []any{"model_not_found", "is not supported by any configured account in this group"}}},
					"model_mapping":            map[string]any{model: model}}, Extra: map[string]any{"anthropic_passthrough": tc.pass}}
			require.False(t, svc.shouldFailoverUpstreamError(404))
			require.False(t, svc.shouldRetryUpstreamError(account, 404))
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
			resp := &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(tc.body))}
			_, err := svc.handleErrorResponse(context.Background(), resp, c, account, model)
			var fail *UpstreamFailoverError
			next := errors.As(err, &fail) && fail.ShouldRetryNextAccount()
			require.Equal(t, tc.wantNext, next)
			require.Zero(t, repo.tempCalls)
			if next {
				require.False(t, c.Writer.Written())
				require.False(t, fail.RetryableOnSameAccount)
				require.Len(t, repo.modelRateLimitCalls, 1)
				require.Equal(t, model, repo.modelRateLimitCalls[0].scope)
			} else {
				require.Equal(t, 502, rec.Code)
				require.Len(t, repo.modelRateLimitCalls, 0)
			}
		})
	}
}
