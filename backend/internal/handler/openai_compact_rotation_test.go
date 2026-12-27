//go:build unit

package handler

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func rotationUpstreamResponse(code int, text string) *http.Response {
	kind := "application/json"
	if strings.HasPrefix(text, "data:") {
		kind = "text/event-stream"
	}
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {kind}}, Body: io.NopCloser(strings.NewReader(text))}
}

func rotationAccounts(count int) []service.Account {
	flags := make([]bool, count)
	for i := range flags {
		flags[i] = true
	}
	accounts := solToolsTestAccounts(flags...)
	for i := range accounts {
		creds := accounts[i].Credentials
		delete(creds, "model_mapping")
		creds["pool_mode"] = true
		creds["pool_mode_retry_count"] = 5
		creds["pool_mode_retry_status_codes"] = []any{float64(502)}
	}
	return accounts
}

const rotationSuccess = `{"id":"resp_ok","model":"gpt-6.2-sol","status":"completed","output":[{"type":"compaction","encrypted_content":"compact-ok"}],"usage":{"input_tokens":30,"input_tokens_details":{"cached_tokens":20},"output_tokens":1}}`
const rotationLimit = `{"error":{"code":"invalid_parameter","message":"Input context (~213644 tokens) exceeds gateway safety limit (160000 tokens)"}}`

func TestResponsesCompactRotationOnRealHandler(t *testing.T) {
	for _, native := range []bool{true, false} {
		for _, pass := range []bool{true, false} {
			t.Run(fmt.Sprintf("native=%t/pass=%t", native, pass), func(t *testing.T) {
				accounts := rotationAccounts(3)
				for i := range accounts {
					accounts[i].Extra["openai_passthrough"] = pass
				}
				body := `{"model":"gpt-6.2-sol","input":[{"type":"message","role":"user","content":"test"}],"instructions":"help"}`
				success := rotationSuccess
				if native {
					body = `{"model":"gpt-6.2-sol","input":[{"type":"message","role":"user","content":"test"},{"type":"compaction_trigger"}],"instructions":"help","stream":true}`
					success = "data: " + `{"type":"response.completed","response":` + success + "}\n\n"
				}
				up := newAstraProCapturedUpstream(rotationUpstreamResponse(502, `{"error":{"message":"upstream unavailable"}}`),
					rotationUpstreamResponse(400, `{"error":{"code":"invalid_parameter","message":"Model 'gpt-5.4' is not supported"}}`),
					rotationUpstreamResponse(200, success))
				h, _ := newSolToolsFailoverHandler(t, accounts, up)
				h.cfg.Gateway.OpenAICompactModel = "gpt-5.4"
				c, rec := newAstraProFailoverContext(t, body)
				if !native {
					c.Request.URL.Path += "/compact"
				}
				h.Responses(c)
				urls, ids, bodies := up.snapshot()
				require.Equal(t, []int64{1, 2, 3}, ids, rec.Body.String())
				for i, b := range bodies {
					require.Equal(t, "gpt-6.2-sol", gjson.GetBytes(b, "model").Str)
					require.Equal(t, native, service.HasCompactionTriggerInInput(b))
					require.Equal(t, !native, strings.HasSuffix(urls[i], "/compact"))
				}
				require.Equal(t, 200, rec.Code)
				require.Contains(t, rec.Body.String(), "compact-ok")
				require.NotContains(t, rec.Body.String(), "gpt-5.4")
			})
		}
	}
}

func TestResponsesWindowRotationAndExhaustion(t *testing.T) {
	const body = `{"model":"gpt-6.2-sol","input":"test","prompt_cache_key":"cache-key","stream":false}`
	for _, tc := range []struct {
		name  string
		input string
		calls int
		code  int
	}{
		{"rotate", body, 2, 200},
		{"bound", `{"model":"gpt-6.2-sol","input":[{"type":"item_reference","id":"msg_1"}]}`, 1, 400},
		{"exhausted", body, 2, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			last := rotationUpstreamResponse(200, rotationSuccess)
			if tc.name == "exhausted" {
				last = rotationUpstreamResponse(400, rotationLimit)
			}
			up := newAstraProCapturedUpstream(rotationUpstreamResponse(400, rotationLimit), last)
			h, repo := newSolToolsFailoverHandler(t, rotationAccounts(2), up)
			c, rec := newAstraProFailoverContext(t, tc.input)
			h.Responses(c)
			_, ids, bodies := up.snapshot()
			require.Equal(t, []int64{1, 2}[:tc.calls], ids, rec.Body.String())
			require.Equal(t, tc.code, rec.Code, rec.Body.String())
			require.Empty(t, repo.errorIDs())
			require.Empty(t, repo.rateLimitedAccountIDs())
			if tc.code == 400 {
				require.Equal(t, "context_length_exceeded", gjson.GetBytes(rec.Body.Bytes(), "error.code").Str)
			}
			if tc.calls == 2 {
				require.Equal(t, bodies[0], bodies[1])
				require.Equal(t, "cache-key", gjson.GetBytes(bodies[1], "prompt_cache_key").Str)
			}
		})
	}
}

func TestResponsesLearnedLimitOnlyReordersLongRequests(t *testing.T) {
	const limit = `{"error":{"message":"Input context (~2048 tokens) exceeds gateway safety limit (1024 tokens)"}}`
	for _, count := range []int{1, 2} {
		t.Run(fmt.Sprintf("accounts=%d", count), func(t *testing.T) {
			up := newAstraProCapturedUpstream(rotationUpstreamResponse(400, limit),
				rotationUpstreamResponse(200, rotationSuccess), rotationUpstreamResponse(200, rotationSuccess),
				rotationUpstreamResponse(200, rotationSuccess))
			h, _ := newSolToolsFailoverHandler(t, rotationAccounts(count), up)
			long := `{"model":"gpt-6.2-sol","input":"` + strings.Repeat(" hello", 2048) + `","stream":false}`
			for i, body := range []string{long, long, `{"model":"gpt-6.2-sol","input":"short","stream":false}`} {
				c, rec := newAstraProFailoverContext(t, body)
				h.Responses(c)
				if i == 0 && count == 1 {
					require.Equal(t, 400, rec.Code)
					continue
				}
				require.Equal(t, 200, rec.Code, rec.Body.String())
			}
			_, ids, _ := up.snapshot()
			if count == 1 {
				require.Equal(t, []int64{1, 1, 1}, ids, "a local estimate must not reject the last available account")
			} else {
				require.Equal(t, []int64{1, 2, 2, 1}, ids, "a learned limit must not change the short request's routing")
			}
		})
	}
}

func TestResponseDiagnosticIsKeyScopedAndExpires(t *testing.T) {
	var d openAIResponseDiagnostics
	now := time.Now()
	require.False(t, d.repeated(1, "a", now))
	require.False(t, d.repeated(2, "a", now))
	require.True(t, d.repeated(1, "a", now))
	require.False(t, d.repeated(1, "a", now.Add(3*time.Minute)))
}

func TestCompactWSWindowExhaustionIsNotAnOutage(t *testing.T) {
	c, _ := newAstraProFailoverContext(t, `{"model":"gpt-6.2-sol"}`)
	closeOpenAIWSFailoverExhausted(c, nil, &service.UpstreamFailoverError{
		Reason: service.OpenAIContextLimitReason, ClientStatusCode: 400, ClientMessage: "Context window exceeded.",
	})
	event := c.MustGet(service.OpsStreamErrorKey).(service.OpsStreamError)
	require.Equal(t, 400, event.IntendedStatus)
	require.Equal(t, "invalid_request_error", event.ErrType)
	require.False(t, event.CountTowardsSLA)
	require.True(t, event.RequestScoped)
}
