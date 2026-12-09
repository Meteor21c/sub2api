package service

// 请求期 ollama_cloud 定价预检：在上游 I/O 之前拒绝无价可循的出站模型（客户端
// 得到 400），取代曾在 RecordUsage 成本计算里执行的异步阶段拒绝。异步阶段的拒绝
// 位置是错的——那时上游已被调用、响应已写给客户端（各 handler 先 Forward，再把
// RecordUsage 投递给后台 worker，其错误只在闭包里打日志），拒绝只会让 usage 整条
// 不落账，形成「请求成功但不计费」的静默漏损。
//
// 挂点（合计覆盖 ollama_cloud 的全部 HTTP 出站）：
//   - buildUpstreamRequest               原生 Responses 出站；三条入站路径的转换分支都经过它
//   - sendCCUpstreamRequest              raw CC 出站；三条入站路径的回退分支都经过它
//   - buildNativeAnthropicUpstreamRequest api_protocol=anthropic 的独立构造器
//
// 判定与计费同源：复用 RecordUsage → CalculateCostUnified → ModelPricingResolver
// 的同一条解析链（Group → Channel → LiteLLM → Fallback）。无价判定取
// calculateTokenCost 的失败条件（token 模式下 GetIntervalPricing 无价可取）；按次 /
// 图片 / 视频模式走 calculatePerRequestCost，从不因缺价报错，因此不视为未定价——
// 预检绝不会比计费更严格，「只有渠道价 / 分组价」的合法流量不会被误拒。
//
// 预检是主门；未定价请求被放行（理论上仅剩 body 无模型名等无法判定的形态）时，
// 计费侧回退到既有的零成本落账 + `openai_usage.pricing_missing_record_zero_cost`
// 告警路径——那条告警是放量观察断言的观测依据，不能被本门禁遮蔽。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

// openAIOllamaCloudUnpricedModelError 标记 ollama_cloud 出站模型名在计费同一条
// 解析链上无价可循。网关必须把它应答为 400 invalid_request_error，不得向上游转发，
// 也不得触发账号 failover。
type openAIOllamaCloudUnpricedModelError struct {
	model string
}

func (e *openAIOllamaCloudUnpricedModelError) Error() string {
	return fmt.Sprintf(
		"model %q has no pricing configured and cannot be billed: configure model pricing (base, group or channel) or adjust the account model_mapping/allowed_models",
		e.model,
	)
}

// respondOpenAIOllamaCloudUnpricedModelError 按 respondOpenAIStatelessFieldError 的
// 先例由服务层直接写出 400 invalid_request_error。写前 MarkResponseCommitted 与
// cyber_policy / grok content 拒绝同款：handler 侧 ensureForwardErrorResponse /
// ensureAnthropicErrorResponse 检测到响应已提交便不再追加 fallback 错误；返回的
// 错误非 UpstreamFailoverError——不换号、不写账号处置。错误信封按入站协议选择：
// /messages 入站（OpenAI 族原生 Anthropic / Messages 桥接链与 generic 链）为 Anthropic
// 风格，其余为 OpenAI 风格。
func respondOpenAIOllamaCloudUnpricedModelError(c *gin.Context, err *openAIOllamaCloudUnpricedModelError) {
	if c == nil {
		return
	}
	writeServiceLocalInvalidRequestResponse(c, err.Error())
}

// writeServiceLocalInvalidRequestResponse 写出服务层本地拦截的 400 invalid_request_error：
// 若并发排队心跳或 compact 保活已将响应头提交为 SSE（200 text/event-stream），改按入站协议
// 发送合规的 SSE 终止错误帧，避免向已开始的 SSE 流直接拼入裸 JSON；未开始流时保持原 400 JSON。
func writeServiceLocalInvalidRequestResponse(c *gin.Context, message string) {
	if c == nil {
		return
	}
	setOpsUpstreamError(c, http.StatusBadRequest, message, "")
	streamCommitted := StopOpenAICompactSSEKeepaliveCommitted(c)
	if c.Writer != nil && (streamCommitted || c.Writer.Written()) {
		MarkOpsStreamError(c, "invalid_request_error", message, http.StatusBadRequest)
		MarkResponseCommitted(c)
		path := ""
		if c.Request != nil && c.Request.URL != nil {
			path = c.Request.URL.Path
		}
		switch {
		case strings.Contains(path, "/responses"):
			reqID, _ := c.Get("request_id")
			respID, _ := reqID.(string)
			if strings.TrimSpace(respID) == "" {
				respID = fmt.Sprintf("resp_%d", time.Now().UnixNano())
			} else if !strings.HasPrefix(respID, "resp_") {
				respID = "resp_" + respID
			}
			model, _ := c.Get("ops_request_model")
			modelStr, _ := model.(string)
			eventBody, marshalErr := json.Marshal(map[string]any{
				"type":            "response.failed",
				"sequence_number": 0,
				"response": map[string]any{
					"id":         respID,
					"object":     "response",
					"created_at": time.Now().Unix(),
					"model":      modelStr,
					"status":     "failed",
					"output":     []any{},
					"error": map[string]any{
						"code":    "invalid_request_error",
						"message": message,
					},
				},
			})
			if marshalErr == nil {
				_, _ = fmt.Fprintf(c.Writer, "event: response.failed\ndata: %s\n\n", eventBody)
			}
		case strings.Contains(path, "/messages"):
			eventBody, marshalErr := json.Marshal(map[string]any{
				"type": "error",
				"error": map[string]any{
					"type":    "invalid_request_error",
					"message": message,
				},
			})
			if marshalErr == nil {
				_, _ = fmt.Fprintf(c.Writer, "event: error\ndata: %s\n\n", eventBody)
			}
		default:
			eventBody, marshalErr := json.Marshal(map[string]any{
				"error": map[string]any{
					"type":    "invalid_request_error",
					"message": message,
				},
			})
			if marshalErr == nil {
				_, _ = fmt.Fprintf(c.Writer, "data: %s\n\ndata: [DONE]\n\n", eventBody)
			}
		}
		if flusher, ok := c.Writer.(http.Flusher); ok {
			flusher.Flush()
		}
		return
	}
	MarkResponseCommitted(c)
	path := ""
	if c.Request != nil && c.Request.URL != nil {
		path = c.Request.URL.Path
	}
	payload := gin.H{"error": gin.H{"type": "invalid_request_error", "message": message}}
	switch {
	case strings.Contains(path, "/messages"):
		payload = gin.H{"type": "error", "error": gin.H{"type": "invalid_request_error", "message": message}}
	case strings.Contains(path, "/v1beta/"):
		payload = gin.H{"error": gin.H{"code": http.StatusBadRequest, "message": message, "status": "INVALID_ARGUMENT"}}
	}
	c.JSON(http.StatusBadRequest, payload)
}

// ollamaCloudBillingGroupFromContext 取认证时刻的计费分组（与利润门 D 同一口径：
// 即使 ClaudeCodeOnly 降级切组覆盖了 ctxkey.Group，计费永远按 apiKey 自身分组），
// 用于分组/渠道定价查找。ctx 无有效分组（内部调用、直接构造 service 的单测）时返回
// nil——等价于计费在无分组输入下的解析行为，不会让预检更严格。
func ollamaCloudBillingGroupFromContext(ctx context.Context) *Group {
	if ctx == nil {
		return nil
	}
	if billingGroup := gatewayTokenRequestBillingGroupFromContext(ctx); billingGroup != nil {
		return billingGroup
	}
	group, _ := ctx.Value(ctxkey.Group).(*Group)
	if IsGroupContextValid(group) {
		return group
	}
	return nil
}

// ollamaCloudModelUnpricedForBilling 报告模型在计费的解析链上是否无价可循。
// s.resolver 为 nil 时恒返回 false（放行）：生产 wire 必然注入 resolver，直接构造
// struct 的单测与内部调用不应被门禁拦截（与 resolveOpenAIChannelPricing 的 nil 守卫
// 同一取舍）。
func (s *OpenAIGatewayService) ollamaCloudModelUnpricedForBilling(ctx context.Context, model string) bool {
	if s == nil {
		return false
	}
	return ollamaCloudModelUnpricedForBilling(ctx, s.resolver, model)
}

// modelUnpricedForBilling reports whether a model lacks pricing on the unified
// billing resolution chain (Group -> Channel -> LiteLLM -> Fallback).
// Non-token billing modes (per_request / image / video) are priced via per-request
// logic and are never considered unpriced here. Explicit $0 token rates (BasePricing != nil)
// also count as priced.
func modelUnpricedForBilling(ctx context.Context, resolver *ModelPricingResolver, model string, requireExplicitClaudeRate bool) bool {
	if resolver == nil {
		return false
	}
	group := ollamaCloudBillingGroupFromContext(ctx)
	var groupID *int64
	if group != nil {
		gid := group.ID
		groupID = &gid
	}
	resolved := resolver.Resolve(ctx, PricingInput{Model: model, GroupID: groupID, Group: group})
	if resolved == nil {
		return true
	}
	// 与 RecordUsage 的 dropUnpricedClaudeBillingCandidates 对齐：ollama_cloud 上游不按全局
	// Claude 价卡对 claude-* 出站名计费，仅分组/渠道显式配置了单价卡（排除纯倍率卡）时放行。
	if requireExplicitClaudeRate &&
		strings.Contains(strings.ToLower(strings.TrimSpace(model)), "claude") &&
		!hasExplicitChannelOrGroupRate(resolved) {
		return true
	}
	// 与 CalculateCostUnified 的模式分发一致：按次/图片/视频模式由
	// calculatePerRequestCost 计价，缺价只会得到 0 而不会报错；只有 token 模式
	// 会在 GetIntervalPricing 无价可取时以 ErrModelPricingUnavailable 失败。
	if resolved.Mode != BillingModeToken {
		return false
	}
	// 定价上下文取 1 token（最低档）：GetIntervalPricing 返回 nil 与否只取决于
	// BasePricing 是否存在，与上下文档位无关，与 calculateTokenCost 的失败条件
	// 完全同一条链。
	return resolver.GetIntervalPricing(resolved, 1) == nil
}

// ollamaCloudModelUnpricedForBilling 是 OpenAI 网关与 generic 网关共用的无价判定。
func ollamaCloudModelUnpricedForBilling(ctx context.Context, resolver *ModelPricingResolver, model string) bool {
	return modelUnpricedForBilling(ctx, resolver, model, true)
}

func pricingPreflightContextForAccount(ctx context.Context, account *Account) context.Context {
	if ctx == nil || account == nil {
		return ctx
	}
	group := ollamaCloudBillingGroupFromContext(ctx)
	if group == nil || group.Platform != PlatformComposite {
		return ctx
	}
	if _, ok := ResolvedTargetPlatformFromContext(ctx); ok {
		return ctx
	}
	if isConcreteRequestPlatform(account.Platform) {
		return WithResolvedTargetPlatform(ctx, account.Platform)
	}
	return ctx
}

func collectRequestPricingPreflightCandidates(ctx context.Context, c *gin.Context, resolver *ModelPricingResolver, account *Account, outboundModel, fallbackModel string) []string {
	candidates := make([]string, 0, 4)
	seen := make(map[string]struct{}, 4)
	add := func(m string) {
		trimmed := strings.TrimSpace(m)
		if trimmed == "" {
			return
		}
		key := strings.ToLower(trimmed)
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		candidates = append(candidates, trimmed)
	}

	add(outboundModel)
	add(fallbackModel)
	if account != nil && strings.TrimSpace(fallbackModel) != "" {
		add(account.GetMappedModel(fallbackModel))
	}
	requestedModel := ""
	if c != nil {
		requestedModel = strings.TrimSpace(c.GetString("ops_model"))
		add(requestedModel)
	}
	if resolver != nil && resolver.channelService != nil {
		if group := ollamaCloudBillingGroupFromContext(ctx); group != nil {
			for _, src := range []string{requestedModel, strings.TrimSpace(fallbackModel)} {
				if src == "" {
					continue
				}
				if mapped := resolver.channelService.ResolveChannelMapping(ctx, group.ID, src); mapped.Mapped {
					add(mapped.MappedModel)
				}
			}
		}
	}
	return candidates
}

func checkRequestPricingPreflightCore(ctx context.Context, c *gin.Context, cfg *config.Config, resolver *ModelPricingResolver, account *Account, body []byte, fallbackModel string) *openAIOllamaCloudUnpricedModelError {
	if account == nil || resolver == nil {
		return nil
	}
	// Preserve exact upstream v0.2.28 strict rules for ollama_cloud.
	if account.IsOllamaCloud() {
		modelField := gjson.GetBytes(body, "model")
		model := strings.TrimSpace(modelField.String())
		if model == "" {
			model = strings.TrimSpace(fallbackModel)
		}
		if model == "" {
			if !modelField.Exists() {
				return nil
			}
			return &openAIOllamaCloudUnpricedModelError{model: ""}
		}
		pricingCtx := pricingPreflightContextForAccount(ctx, account)
		if !ollamaCloudModelUnpricedForBilling(pricingCtx, resolver, model) {
			return nil
		}
		logger.L().Warn("gateway.pricing_preflight_rejected_unpriced_model",
			zap.Int64("account_id", account.ID),
			zap.String("platform", account.Platform),
			zap.String("model", model),
		)
		return &openAIOllamaCloudUnpricedModelError{model: model}
	}

	// Simple mode does not bill user balance.
	if cfg != nil && cfg.RunMode == config.RunModeSimple {
		return nil
	}

	modelField := gjson.GetBytes(body, "model")
	outboundModel := strings.TrimSpace(modelField.String())
	if outboundModel == "" && strings.TrimSpace(fallbackModel) == "" {
		return nil
	}

	pricingCtx := pricingPreflightContextForAccount(ctx, account)
	candidates := collectRequestPricingPreflightCandidates(pricingCtx, c, resolver, account, outboundModel, fallbackModel)
	if len(candidates) == 0 {
		return nil
	}
	requireExplicitClaudeRate := accountServesHostedModels(account)
	for _, candidate := range candidates {
		if !modelUnpricedForBilling(pricingCtx, resolver, candidate, requireExplicitClaudeRate) {
			return nil
		}
	}

	primaryModel := candidates[0]
	var groupID int64
	if group := ollamaCloudBillingGroupFromContext(pricingCtx); group != nil {
		groupID = group.ID
	}
	logger.L().Warn("gateway.pricing_preflight_rejected_unpriced_model",
		zap.Int64("account_id", account.ID),
		zap.String("platform", account.Platform),
		zap.Int64("group_id", groupID),
		zap.String("model", primaryModel),
		zap.Strings("candidates", candidates),
	)
	return &openAIOllamaCloudUnpricedModelError{model: primaryModel}
}

func enforceRequestPricingPreflightCore(ctx context.Context, c *gin.Context, cfg *config.Config, resolver *ModelPricingResolver, account *Account, body []byte, fallbackModel string) error {
	if err := checkRequestPricingPreflightCore(ctx, c, cfg, resolver, account, body, fallbackModel); err != nil {
		respondOpenAIOllamaCloudUnpricedModelError(c, err)
		return err
	}
	return nil
}

// checkOpenAIRequestPricingPreflight checks whether an OpenAI/Grok/CN outbound request
// has valid billing pricing without writing an HTTP response (safe for upgraded WebSockets).
func (s *OpenAIGatewayService) checkOpenAIRequestPricingPreflight(ctx context.Context, c *gin.Context, account *Account, body []byte, fallbackModel string) *openAIOllamaCloudUnpricedModelError {
	if s == nil {
		return nil
	}
	return checkRequestPricingPreflightCore(ctx, c, s.cfg, s.resolver, account, body, fallbackModel)
}

// enforceOpenAIRequestPricingPreflightWithFallback enforces pricing preflight on HTTP
// gateways (including HTTP->WS v2 and Grok HTTP bridges) using an optional fallback model.
func (s *OpenAIGatewayService) enforceOpenAIRequestPricingPreflightWithFallback(ctx context.Context, c *gin.Context, account *Account, body []byte, fallbackModel string) error {
	if s == nil {
		return nil
	}
	return enforceRequestPricingPreflightCore(ctx, c, s.cfg, s.resolver, account, body, fallbackModel)
}

// enforceOllamaCloudRequestPricingPreflight 在上游 I/O 之前对所有平台的出站请求做
// 定价预检。未定价时写出 400 并返回类型化错误，调用方原样 `return nil, err` 即可
// 终止本次出站（构造的请求不会发出，上游零调用）。
func (s *OpenAIGatewayService) enforceOllamaCloudRequestPricingPreflight(ctx context.Context, c *gin.Context, account *Account, body []byte) error {
	if s == nil {
		return nil
	}
	return enforceRequestPricingPreflightCore(ctx, c, s.cfg, s.resolver, account, body, "")
}

// enforceOllamaCloudRequestPricingPreflight 是 generic 网关的同一请求期定价预检：
// 在上游 I/O 之前拒绝无价出站模型，与 OpenAI 网关共用 respondOpenAIOllamaCloudUnpricedModelError。
func (s *GatewayService) enforceOllamaCloudRequestPricingPreflight(ctx context.Context, c *gin.Context, account *Account, body []byte, fallbackModel string) error {
	if s == nil {
		return nil
	}
	return enforceRequestPricingPreflightCore(ctx, c, s.cfg, s.resolver, account, body, fallbackModel)
}

// EnforceRequestPricingPreflight exports the request-time unpriced-model gate for
// handlers dispatching to compatibility gateways (Gemini / Antigravity) that do not
// directly hold a ModelPricingResolver.
func (s *GatewayService) EnforceRequestPricingPreflight(ctx context.Context, c *gin.Context, account *Account, body []byte, fallbackModel string) error {
	return s.enforceOllamaCloudRequestPricingPreflight(ctx, c, account, body, fallbackModel)
}
