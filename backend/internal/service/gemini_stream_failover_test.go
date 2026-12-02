//go:build unit

package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const geminiTestUnavailableStream = "event: error\ndata: {\"error\":{\"code\":503,\"status\":\"UNAVAILABLE\",\"message\":\"Capacity exhausted\"}}\n\n"
const geminiTestPermissionStream = "event: error\ndata: {\"error\":{\"code\":403,\"status\":\"PERMISSION_DENIED\",\"message\":\"Permission denied\"}}\n\n"

func TestGeminiTextStreamStartupFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for name, forward := range map[string]func(*GeminiMessagesCompatService, context.Context, *gin.Context) (*ForwardResult, error){
		"native": func(svc *GeminiMessagesCompatService, ctx context.Context, c *gin.Context) (*ForwardResult, error) {
			return svc.ForwardNative(ctx, c, geminiSignalTestAccount(), "gemini-3.7-flash", "streamGenerateContent", true, geminiSignalTestRequest())
		},
		"messages": func(svc *GeminiMessagesCompatService, ctx context.Context, c *gin.Context) (*ForwardResult, error) {
			return svc.Forward(ctx, c, geminiSignalTestAccount(), []byte(`{"model":"gemini-3.7-flash","max_tokens":32,"stream":true,"messages":[{"role":"user","content":"test"}]}`))
		},
		"chat completions": func(svc *GeminiMessagesCompatService, ctx context.Context, c *gin.Context) (*ForwardResult, error) {
			return svc.ForwardAsChatCompletions(ctx, c, geminiSignalTestAccount(), []byte(`{"model":"gemini-3.7-flash","stream":true,"messages":[{"role":"user","content":"test"}]}`))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Run("provider capacity before output", func(t *testing.T) {
				svc := newGeminiSignalService("text/event-stream", ": ping\n\n"+geminiTestUnavailableStream)
				c, rec := newGeminiNativeTestContext(t)
				result, err := forward(svc, context.Background(), c)
				var failover *UpstreamFailoverError
				require.ErrorAs(t, err, &failover)
				require.Equal(t, http.StatusServiceUnavailable, failover.StatusCode)
				require.Nil(t, result)
				require.False(t, c.Writer.Written())
				require.Empty(t, rec.Body.String())
			})
			t.Run("permission denial stops", func(t *testing.T) {
				svc := newGeminiSignalService("text/event-stream", geminiTestPermissionStream)
				c, rec := newGeminiNativeTestContext(t)
				_, err := forward(svc, context.Background(), c)
				var failover *UpstreamFailoverError
				require.False(t, errors.As(err, &failover))
				require.Contains(t, rec.Body.String(), "Permission denied")
			})
			t.Run("unclassified error frame does not switch", func(t *testing.T) {
				svc := newGeminiSignalService("text/event-stream", "event: error\n\n")
				c, _ := newGeminiNativeTestContext(t)
				result, err := forward(svc, context.Background(), c)
				require.ErrorContains(t, err, "error event has no payload")
				require.Nil(t, result)
				var failover *UpstreamFailoverError
				require.False(t, errors.As(err, &failover))
			})
			t.Run("capacity error after output stops", func(t *testing.T) {
				partial := "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"partial\"}]}}],\"usageMetadata\":{\"promptTokenCount\":8,\"candidatesTokenCount\":2}}\n\n"
				svc := newGeminiSignalService("text/event-stream", partial+geminiTestUnavailableStream)
				c, rec := newGeminiNativeTestContext(t)
				result, err := forward(svc, context.Background(), c)
				var failover *UpstreamFailoverError
				require.False(t, errors.As(err, &failover))
				require.NotNil(t, result)
				require.Equal(t, 8, result.Usage.InputTokens)
				require.Equal(t, 2, result.Usage.OutputTokens)
				require.Contains(t, rec.Body.String(), "partial")
				if name == "native" {
					require.Contains(t, rec.Body.String(), "Capacity exhausted")
				} else {
					require.Contains(t, rec.Body.String(), "Upstream service temporarily unavailable")
				}
				require.NotContains(t, rec.Body.String(), "message_stop")
				require.NotContains(t, rec.Body.String(), "[DONE]")
			})
		})
	}
}

func TestGeminiNativeBoundCacheDoesNotSwitchOnStreamError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := newGeminiSignalService("text/event-stream", geminiTestUnavailableStream)
	c, rec := newGeminiNativeTestContext(t)
	ctx := WithGeminiCachedContentBound(c.Request.Context())
	_, err := svc.ForwardNative(ctx, c, geminiSignalTestAccount(), "gemini-3.7-flash", "streamGenerateContent", true, geminiSignalTestRequest())
	require.NoError(t, err)
	require.Equal(t, geminiTestUnavailableStream, rec.Body.String())
}

func TestGeminiTextStreamStartupTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := newGeminiSignalService("text/event-stream", "")
	svc.cfg.Gateway.StreamDataIntervalTimeout = 1
	c, rec := newGeminiNativeTestContext(t)
	reader, writer := io.Pipe()
	defer writer.Close()
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       reader,
	}
	err := svc.prepareGeminiTextStream(c.Request.Context(), c, resp, geminiSignalTestAccount(), geminiSignalTestRequest(), "gemini-3.7-flash", "gemini-3.7-flash", "")
	var failover *UpstreamFailoverError
	require.ErrorAs(t, err, &failover)
	require.Equal(t, http.StatusGatewayTimeout, failover.StatusCode)
	require.False(t, c.Writer.Written())
	require.Empty(t, rec.Body.String())
}

func TestGeminiStreamErrorClassification(t *testing.T) {
	for _, sample := range []struct {
		raw   string
		retry bool
	}{
		{`{"response":{"error":{"status":"RESOURCE_EXHAUSTED"}}}`, true},
		{`{"error":{"code":502}}`, true},
		{`{"error":{"message":"Unknown error"}}`, false},
		{`{"error":{"code":503,"status":"PERMISSION_DENIED"}}`, false},
		{`{"error":{"code":503,"status":"UNAVAILABLE"},"promptFeedback":{"blockReason":"SAFETY"}}`, false},
		{`{"error":{"code":503,"status":"UNAVAILABLE"},"candidates":[{"finishReason":"SAFETY"}]}`, false},
		{`{"error":{"code":503,"status":"UNAVAILABLE"},"usageMetadata":{"candidatesTokenCount":10}}`, false},
		{`{"error":{"code":503,"status":"UNAVAILABLE"},"candidates":[{"content":{"parts":[{"text":"partial"}]}}]}`, false},
		{`{"promptFeedback":{"blockReason":"SAFETY"}}`, false},
		{`{"candidates":[{"finishReason":"MAX_TOKENS"}]}`, false},
	} {
		sig, _ := geminiStreamErrorSignal([]byte(sample.raw))
		require.Equal(t, sample.retry, sig.retryableStreamError(), sample.raw)
	}
}
