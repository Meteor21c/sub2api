package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func newOpenAICompactFallbackTestContext(t *testing.T, path string) *gin.Context {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, path, nil)
	return c
}

func TestCompactRotationRetainsOriginalModelAndProxy(t *testing.T) {
	for _, pass := range []bool{false, true} {
		for _, mode := range []string{"legacy", "native", "sse-json", "stream", "failed-json"} {
			t.Run(fmt.Sprintf("%s/pass=%t", mode, pass), func(t *testing.T) {
				path := "/v1/responses"
				input := `[{"type":"message","role":"user","content":"hello"},{"type":"compaction_trigger"}]`
				if mode == "legacy" {
					path += "/compact"
					input = `[]`
				}
				body := []byte(fmt.Sprintf(`{"model":"gpt-6.2-sol","input":%s,"instructions":"test","stream":%t}`, input, mode == "stream"))
				c := newOpenAICompactFallbackTestContext(t, path)
				c.Request.Body = io.NopCloser(bytes.NewReader(body))
				if mode != "legacy" {
					MarkOpenAINativeCompactionV2(c)
				}
				payload := `{"error":{"code":"context_length_exceeded","message":"context window exceeded"}}`
				contentType, code := "application/json", 400
				switch mode {
				case "stream", "sse-json":
					payload = "event: response.failed\ndata: " + `{"type":"response.failed","response":{"status":"failed","error":{"code":"context_length_exceeded","message":"context window exceeded"}}}` + "\n\n"
					contentType, code = "text/event-stream", 200
				case "failed-json":
					code, payload = 200, `{"status":"failed","error":{"code":"context_length_exceeded","message":"context window exceeded"}}`
				}
				upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {contentType}}, Body: io.NopCloser(strings.NewReader(payload))}}
				svc := &OpenAIGatewayService{accountRepo: &stubOpenAIAccountRepo{}, cfg: &config.Config{Gateway: config.GatewayConfig{OpenAICompactModel: "gpt-5.4"}}, httpUpstream: upstream}
				proxy := &Proxy{ID: 10, Name: "test-proxy", Protocol: "http", Host: "proxy.example", Port: 8080}
				a := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Concurrency: 1, Proxy: proxy, ProxyID: &proxy.ID,
					Credentials: map[string]any{"api_key": "test", "pool_mode": true, "pool_mode_retry_count": 5}, Extra: map[string]any{"openai_passthrough": pass, "openai_responses_supported": true}}
				result, err := svc.Forward(context.Background(), c, a, body)
				var failure *UpstreamFailoverError
				require.ErrorAs(t, err, &failure)
				require.Nil(t, result)
				require.False(t, failure.RetryableOnSameAccount)
				require.False(t, failure.ShouldReportAccountScheduleFailure())
				require.True(t, failure.ShouldRetryNextAccount())
				require.Equal(t, OpenAIContextLimitReason, failure.Reason)
				require.False(t, c.Writer.Written())
				require.Len(t, upstream.bodies, 1)
				require.Equal(t, "gpt-6.2-sol", gjson.GetBytes(upstream.bodies[0], "model").Str)
				require.Equal(t, mode != "legacy", HasCompactionTriggerInInput(upstream.bodies[0]))
				events, ok := c.MustGet(OpsUpstreamErrorsKey).([]*OpsUpstreamErrorEvent)
				require.True(t, ok)
				require.Len(t, events, 1)
				require.Equal(t, "failover", events[0].Kind)
				require.Equal(t, proxy.ID, *events[0].ProxyID)
				require.Equal(t, proxy.Name, events[0].ProxyName)
				require.Empty(t, events[0].UpstreamResponseBody)
			})
		}
	}
}

func TestCompactCapabilityFailureScope(t *testing.T) {
	c := newOpenAICompactFallbackTestContext(t, "/v1/responses")
	s := &OpenAIGatewayService{accountRepo: &stubOpenAIAccountRepo{}}
	a := &Account{ID: 217, Platform: PlatformOpenAI}
	const model = "gpt-6.2-sol"
	check := func(msg, body string) *UpstreamFailoverError {
		return s.responsesCapabilityFailure(c, a, model, 400, nil, []byte(body), msg, false)
	}
	require.Nil(t, check("context window exceeded", `{"error":{"code":"context_length_exceeded"}}`))
	require.Nil(t, check("model output is not supported", `{}`))
	require.NotNil(t, check("Model 'gpt-5.4' is not supported", `{"error":{"code":"invalid_parameter"}}`))
	msg := "Input context (~213644 tokens) exceeds gateway safety limit (160000 tokens)"
	require.Equal(t, OpenAIContextLimitReason, check(msg, `{}`).Reason)
	require.Equal(t, 160000, s.OpenAIContextLimit(217, model))
	require.Zero(t, s.OpenAIContextLimit(217, "gpt-6.3-astra"))
	require.Zero(t, s.OpenAIContextLimit(218, model))
	s.windowLimits[openAIWindowKey{217, model}] = openAIWindowLimit{160000, time.Now().Add(-time.Second)}
	require.Zero(t, s.OpenAIContextLimit(217, model))
	require.Zero(t, observedOpenAIContextLimit("quoted "+msg))
	require.Zero(t, observedOpenAIContextLimit("Input context (~123 tokens) exceeds gateway safety limit (160000 tokens)"))
	MarkOpenAINativeCompactionV2(c)
	for _, message := range []string{"The requested model is not supported", "The model `x` does not exist", "unsupported model: x"} {
		require.NotNil(t, check(message, `{}`))
	}
	for _, message := range []string{"This model output format is not supported", "Parameter tools is not supported for this model", "request rejected by policy"} {
		require.Nil(t, check(message, `{}`))
	}
	require.Nil(t, check(msg, `{"response":{"usage":{"input_tokens":5}}}`))
	require.Nil(t, check(msg, `{"response":{"output":[{"type":"function_call"}]}}`))
	require.True(t, OpenAIWindowReplaySafe([]byte(`{"input":[{"type":"compaction","encrypted_content":"x"}]}`)))
	require.False(t, OpenAIWindowReplaySafe([]byte(`{"input":`+strings.Repeat("[", 70)+`1`+strings.Repeat("]", 70)+`}`)))
	for _, body := range []string{`{"previous_response_id":"resp_x"}`, `{"conversation":{"id":"c"}}`, `{"input":[{"type":"item_reference"}]}`, `{"tools":[{"vector_store_ids":["x"]}]}`, `{"input":[{"content":[{"file_id":"x"}]}]}`} {
		require.False(t, OpenAIWindowReplaySafe([]byte(body)))
	}
}

func TestCompactStageAcceptsLargeEventWithUsage(t *testing.T) {
	large := strings.Repeat("x", openAIFirstOutputStageMaxBytes+1024)
	body := "data: " + `{"type":"response.created","response":{"id":"resp_x","metadata":{"history":"` + large + `"}}}` + "\n\n" +
		"data: " + `{"type":"response.completed","response":{"id":"resp_x","status":"completed","output":[{"type":"compaction","encrypted_content":"done"}],"usage":{"input_tokens":500,"input_tokens_details":{"cached_tokens":400},"output_tokens":3}}}` + "\n\n"
	for _, pass := range []bool{false, true} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		MarkOpenAINativeCompactionV2(c)
		s := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{OpenAIFirstOutputTimeoutSeconds: 30}}}
		account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
		resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body))}
		var usage *OpenAIUsage
		if pass {
			got, err := s.handleStreamingResponsePassthrough(c.Request.Context(), resp, c, account, time.Now(), "gpt-6.2-sol", "gpt-6.2-sol")
			require.NoError(t, err)
			usage = got.usage
		} else {
			got, err := s.handleStreamingResponse(c.Request.Context(), resp, c, account, time.Now(), "gpt-6.2-sol", "gpt-6.2-sol")
			require.NoError(t, err)
			usage = got.usage
		}
		require.Equal(t, 500, usage.InputTokens)
		require.Equal(t, 400, usage.CacheReadInputTokens)
		require.Equal(t, 3, usage.OutputTokens)
		require.Equal(t, 1, bytes.Count(rec.Body.Bytes(), []byte("response.completed")))
		require.True(t, bytes.Contains(rec.Body.Bytes(), []byte(large)))
	}
}
