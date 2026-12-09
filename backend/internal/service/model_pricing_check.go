package service

import (
	"context"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
)

// ModelPricingCheckItem describes whether a single model resolves to valid billing
// pricing under the given platform and bound groups.
type ModelPricingCheckItem struct {
	Model          string   `json:"model"`
	Priced         bool     `json:"priced"`
	Source         string   `json:"source,omitempty"`
	BillingMode    string   `json:"billing_mode,omitempty"`
	MissingGroupID []int64  `json:"missing_group_ids,omitempty"`
	MissingGroups  []string `json:"missing_groups,omitempty"`
}

// CheckModelPricingCoverage evaluates each model against the same ModelPricingResolver
// chain used by gateway request preflight and billing (Group -> Channel -> LiteLLM -> Fallback).
// When groups are provided, a model is considered fully priced only if it has pricing
// coverage in every supplied group; otherwise missing group IDs/names are reported.
func CheckModelPricingCoverage(
	ctx context.Context,
	resolver *ModelPricingResolver,
	models []string,
	groups []*Group,
	platform string,
) []ModelPricingCheckItem {
	if ctx == nil {
		ctx = context.Background()
	}
	normalizedPlatform := strings.ToLower(strings.TrimSpace(platform))
	requireExplicitClaudeRate := platformRequiresExplicitClaudeRate(normalizedPlatform)

	results := make([]ModelPricingCheckItem, 0, len(models))
	seen := make(map[string]struct{}, len(models))

	for _, rawModel := range models {
		model := strings.TrimSpace(rawModel)
		if model == "" {
			continue
		}
		dedupKey := strings.ToLower(model)
		if _, exists := seen[dedupKey]; exists {
			continue
		}
		seen[dedupKey] = struct{}{}

		if resolver == nil {
			results = append(results, ModelPricingCheckItem{Model: model, Priced: false})
			continue
		}

		if len(groups) == 0 {
			checkCtx := ctx
			if isConcreteRequestPlatform(normalizedPlatform) {
				checkCtx = WithResolvedTargetPlatform(checkCtx, normalizedPlatform)
			}
			resolved := resolver.Resolve(checkCtx, PricingInput{Model: model})
			unpriced := modelUnpricedForBilling(checkCtx, resolver, model, requireExplicitClaudeRate)
			item := ModelPricingCheckItem{
				Model:  model,
				Priced: !unpriced,
			}
			if !unpriced && resolved != nil {
				item.Source = resolved.Source
				item.BillingMode = string(resolved.Mode)
			}
			results = append(results, item)
			continue
		}

		var missingIDs []int64
		var missingNames []string
		lastSource := ""
		lastMode := ""

		for _, group := range groups {
			if group == nil {
				continue
			}
			groupCopy := *group
			groupCopy.Hydrated = true
			groupCtx := context.WithValue(ctx, ctxkey.Group, &groupCopy)
			if group.Platform == PlatformComposite && isConcreteRequestPlatform(normalizedPlatform) {
				groupCtx = WithResolvedTargetPlatform(groupCtx, normalizedPlatform)
			}
			groupRequiresExplicitClaude := requireExplicitClaudeRate || platformRequiresExplicitClaudeRate(group.Platform)
			if modelUnpricedForBilling(groupCtx, resolver, model, groupRequiresExplicitClaude) {
				missingIDs = append(missingIDs, group.ID)
				if strings.TrimSpace(group.Name) != "" {
					missingNames = append(missingNames, group.Name)
				}
				continue
			}
			gid := group.ID
			if resolved := resolver.Resolve(groupCtx, PricingInput{Model: model, GroupID: &gid, Group: &groupCopy}); resolved != nil {
				lastSource = resolved.Source
				lastMode = string(resolved.Mode)
			}
		}

		item := ModelPricingCheckItem{
			Model:          model,
			Priced:         len(missingIDs) == 0,
			MissingGroupID: missingIDs,
			MissingGroups:  missingNames,
		}
		if item.Priced {
			item.Source = lastSource
			item.BillingMode = lastMode
		}
		results = append(results, item)
	}

	return results
}

func platformRequiresExplicitClaudeRate(platform string) bool {
	p := strings.ToLower(strings.TrimSpace(platform))
	return IsCNProvider(p) || p == PlatformOpenCodeGo || p == PlatformOllamaCloud
}
