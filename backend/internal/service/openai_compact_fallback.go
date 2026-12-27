package service

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// Used for *ordering only* after a real rejection. Fail open for huge bodies,
// unsupported input shapes or tokenizers. Never use estimates for accounting.
func EstimateOpenAIWindowInput(body []byte) int {
	if len(body) > 4<<20 {
		return 0
	}
	var req openAIInputTokensCountRequest
	if json.Unmarshal(body, &req) != nil {
		return 0
	}
	n, err := estimateOpenAIInputTokens(req)
	if err != nil {
		return 0
	}
	return n
}

// A stateless transcript (including prior compaction items) can travel with a
// retry. Upstream object IDs cannot. Inspect only on a potential rotation.
func OpenAIWindowReplaySafe(body []byte) bool {
	req := gjson.ParseBytes(body)
	if req.Get("previous_response_id").Str != "" || req.Get("conversation").Type != gjson.Null {
		return false
	}
	var bound func(gjson.Result, int) bool
	bound = func(v gjson.Result, depth int) bool {
		if depth > 64 {
			return true // Unknown nesting: don't replay on a different account.
		}
		if !v.IsObject() && !v.IsArray() {
			return false
		}
		found := false
		v.ForEach(func(k, child gjson.Result) bool {
			switch k.Str {
			case "parameters":
				return true
			case "file_id", "file_ids", "vector_store_ids", "container_id":
				found = child.Type != gjson.Null
			case "container":
				found = child.Str != "" || bound(child, depth+1)
			case "type":
				found = child.Str == "item_reference"
			default:
				found = bound(child, depth+1)
			}
			return !found
		})
		return found
	}
	return !bound(req.Get("input"), 0) && !bound(req.Get("tools"), 0)
}

const (
	OpenAIContextLimitReason     GatewayFailureReason = "openai_context_limit"
	OpenAIModelUnavailableReason GatewayFailureReason = "openai_model_unavailable"
)

var (
	openAISafetyLimit       = regexp.MustCompile(`(?i)^input context \(~?([0-9]{1,9}) tokens\) exceeds gateway safety limit \(([0-9]{1,9}) tokens\)[.!]?$`)
	openAIQuotedUnsupported = regexp.MustCompile("(?i)^(?:the )?model ['\"`][a-z0-9_.:/-]{1,128}['\"`] is not supported(?: by any configured account in this group)?[.!]?$")
)

func isExplicitOpenAICompactContext(c *gin.Context) bool {
	return isOpenAIResponsesCompactPath(c) || isOpenAINativeCompactionV2(c)
}

func isExplicitOpenAIModelAvailabilityMessage(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	if openAIQuotedUnsupported.MatchString(value) {
		return true
	}
	for _, phrase := range []string{"model not found", "model does not exist", "model is unavailable",
		"model is not available", "model is unsupported", "model is not supported", "unsupported model"} {
		if strings.Contains(value, phrase) {
			return true
		}
	}
	if strings.HasPrefix(value, "the model ") || strings.HasPrefix(value, "model ") {
		return strings.Contains(value, " does not exist") || strings.Contains(value, " was not found") ||
			strings.Contains(value, " is unavailable") || strings.Contains(value, " is not available")
	}
	return false
}

func isOpenAICompactModelFailure(status int, message string, payload []byte) bool {
	if status == http.StatusRequestEntityTooLarge {
		return isOpenAIContextWindowError(message, payload)
	}
	if status != http.StatusBadRequest && status != http.StatusNotFound {
		return false
	}
	if isOpenAIContextWindowError(message, payload) || isExplicitOpenAIModelAvailabilityMessage(message) {
		return true
	}
	root := gjson.ParseBytes(payload)
	for _, path := range []string{"error.code", "error.type", "response.error.code", "response.error.type", "code"} {
		switch strings.ToLower(root.Get(path).Str) {
		case "model_not_found", "model_not_available", "unsupported_model", "invalid_model":
			return true
		}
	}
	return (root.Get("response.status").Str == "failed" || root.Get("status").Str == "failed") &&
		root.Get("error").Type == gjson.Null && root.Get("response.error").Type == gjson.Null &&
		(message == "" || message == "Upstream compact response failed")
}

// Only trust an explicit, numeric provider limit. A generic 400, an estimate
// alone, or an error mentioning another model cannot establish a window.
func observedOpenAIContextLimit(message string) int {
	match := openAISafetyLimit.FindStringSubmatch(strings.TrimSpace(message))
	if match == nil {
		return 0
	}
	used, _ := strconv.Atoi(match[1])
	limit, _ := strconv.Atoi(match[2])
	if limit < 1024 || used <= limit {
		return 0
	}
	return limit
}

type openAIWindowKey struct {
	account int64
	model   string
}

type openAIWindowLimit struct {
	tokens  int
	expires time.Time
}

func (s *OpenAIGatewayService) rememberContextLimit(account int64, model string, limit int) {
	if s == nil || account <= 0 || model == "" || len(model) > 256 || limit == 0 {
		return
	}
	s.windowMu.Lock()
	defer s.windowMu.Unlock()
	if s.windowLimits == nil {
		s.windowLimits = make(map[openAIWindowKey]openAIWindowLimit)
	}
	key := openAIWindowKey{account, model}
	if _, ok := s.windowLimits[key]; !ok && len(s.windowLimits) >= 1024 {
		for k := range s.windowLimits {
			delete(s.windowLimits, k)
			break
		}
	}
	s.windowLimits[key] = openAIWindowLimit{limit, time.Now().Add(time.Hour)}
}

func (s *OpenAIGatewayService) OpenAIContextLimit(account int64, model string) int {
	s.windowMu.RLock()
	entry, ok := s.windowLimits[openAIWindowKey{account, model}]
	s.windowMu.RUnlock()
	if ok && time.Now().Before(entry.expires) {
		return entry.tokens
	}
	return 0
}

// The handler owns account selection and the retry budget. Never rewrite the
// client model or retry an incompatible account here. Do not retain raw SSE
// terminals, which may include the whole conversation.
func (s *OpenAIGatewayService) responsesCapabilityFailure(c *gin.Context, account *Account, model string, status int, headers http.Header, payload []byte, message string, passthrough bool) *UpstreamFailoverError {
	return s.classifyResponsesCapabilityFailure(c, account, model, status, headers, payload, message, passthrough, isExplicitOpenAICompactContext(c))
}

func (s *OpenAIGatewayService) classifyResponsesCapabilityFailure(c *gin.Context, account *Account, model string, status int, headers http.Header, payload []byte, message string, passthrough, compact bool) *UpstreamFailoverError {
	if s == nil || s.accountRepo == nil || account == nil || !account.IsOpenAI() ||
		(status != 400 && status != 404 && status != 413) || c == nil ||
		c.Request == nil || c.Request.Context().Err() != nil || GetOpsCyberPolicy(c) != nil || GetOpsOpenAISafety(c) != nil {
		return nil
	}
	message = strings.TrimSpace(message)
	limit := observedOpenAIContextLimit(message)
	if status == 413 && limit == 0 && (!compact || !isOpenAIContextWindowError(message, payload)) {
		return nil
	}
	if limit == 0 && !openAIQuotedUnsupported.MatchString(message) && (!compact || !isOpenAICompactModelFailure(status, message, payload)) {
		return nil
	}
	if hit, _, _ := detectOpenAICyberPolicy(payload); hit || isOpenAIUpstreamSafetyRefusal(status, payload) ||
		isClaudeSafeguardForAccount(account, status, payload, model) {
		return nil
	}
	root := gjson.ParseBytes(payload)
	for _, prefix := range []string{"", "response."} {
		if root.Get(prefix+"output.#").Int() > 0 || root.Get(prefix+"usage").Type != gjson.Null {
			return nil
		}
	}
	e := &UpstreamFailoverError{
		Stage: GatewayFailureStageRequestCompatibility, Scope: GatewayFailureScopeRequest, NextAccountAction: NextAccountRetry,
		StatusCode: status, ClientStatusCode: status, Reason: OpenAIModelUnavailableReason,
		ClientMessage: "The selected model is unavailable for this request in this group.",
	}
	if limit > 0 || isOpenAIContextWindowError(message, payload) {
		s.rememberContextLimit(account.ID, model, limit)
		e.Reason = OpenAIContextLimitReason
		e.ClientStatusCode = http.StatusBadRequest
		e.ClientMessage = "Input exceeds the available context window. Reduce the conversation or start a new session."
	}
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID: opsUpstreamProxyID(account), ProxyName: opsUpstreamProxyName(account), Platform: account.Platform,
		AccountID: account.ID, AccountName: account.Name, UpstreamStatusCode: status, UpstreamRequestID: headers.Get("x-request-id"),
		Passthrough: passthrough, Kind: "failover", Reason: string(e.Reason), Message: e.ClientMessage,
	})
	return e
}
