package handler

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Use the group-specific gateway catalog. Public model-plaza entries and
// broad wildcard permissions are not evidence that a model is available.
var todoModelID = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_./:+-]{0,159}$")
var todoNonChat = regexp.MustCompile("(?i)(^|[-/:_.])(image[0-9]*|imagen|imagine|images|dall-e|video|sora|veo[0-9]*|kling|wan[0-9]*|seedance|seedream|flux|recraft|embed(ding)?s?|rerank(er)?|moderation|speech|transcribe|whisper|audio|tts|asr|realtime|live|music|search|ocr|computer-use)([-/:_.0-9]|$)")

func todoTextModels(ids []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if seen[id] || !todoModelID.MatchString(id) || todoNonChat.MatchString(id) {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func (h *GatewayHandler) todoModels(ctx context.Context, group *service.Group) ([]string, error) {
	var ids []string
	platform := group.Platform
	switch {
	case platform == service.PlatformOpenAI && group.CodexModelsManifestConfig.Enabled:
		if h.openAIGatewayService == nil {
			return nil, errTodoGrant
		}
		catalog, _, err := h.openAIGatewayService.FetchPinnedOpenAIModelsList(ctx, group, h.maxAccountSwitches, "")
		var data struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err != nil || catalog == nil || json.Unmarshal(catalog.Body, &data) != nil {
			return nil, errTodoGrant
		}
		for _, model := range data.Data {
			ids = append(ids, model.ID)
		}
	case platform == service.PlatformComposite:
		ids = h.compositeAvailableModels(ctx, &group.ID, "/v1/chat/completions", false)
	case platform == service.PlatformTypeSafe:
		return []string{}, nil
	default:
		if h.gatewayService == nil {
			return nil, errTodoGrant
		}
		ids = h.gatewayService.GetAvailableModels(ctx, &group.ID, platform)
		if ids == nil && !service.IsMultiProtocolAPIKeyProvider(platform) {
			if _, ok := h.gatewayService.GetSchedulablePlatforms(ctx, &group.ID)[platform]; ok {
				ids = defaultModelIDsForPlatform(platform)
			}
		}
		if platform == service.PlatformAnthropic {
			ids = h.gatewayService.ExpandAnthropicLongContextModels(ctx, group, ids)
		}
	}
	if group.ModelAllowlistEnabled() {
		ids = group.ModelAllowlist.FilterForListing(ids)
	}
	return todoTextModels(ids), nil
}
