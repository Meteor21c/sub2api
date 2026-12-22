package service

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
)

const maxCatalogVisibilityGroups = 64

// BusinessCatalogModelVisibility reports the exact IDs listed for keys with the
// indicated group in the regular /v1/models response.
type BusinessCatalogModelVisibility struct {
	Model  string                           `json:"model"`
	Groups []BusinessCatalogGroupVisibility `json:"groups"`
}

type BusinessCatalogGroupVisibility struct {
	GroupID int64  `json:"group_id"`
	Name    string `json:"name"`
	Status  string `json:"status"`
}

// PreviewBusinessCatalogVisibility applies pending additions to a local copy
// only. This path never probes the provider or publishes hypothetical mappings
// into either the scheduler or the gateway's model-list cache.
func (s *GatewayService) PreviewBusinessCatalogVisibility(ctx context.Context, accountID int64, checkedAt string, models []string) ([]BusinessCatalogModelVisibility, error) {
	if accountID <= 0 || checkedAt == "" || len(models) == 0 || len(models) > catalogMaxIDs {
		return nil, ErrCatalogChanged
	}
	if s == nil || s.accountRepo == nil {
		return nil, ErrCatalogUnavailable
	}
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil {
		if errors.Is(err, ErrAccountNotFound) {
			return nil, ErrCatalogUnavailable
		}
		return nil, err
	}
	if !catalogTextAccount(account) || !account.IsSchedulable() {
		return nil, ErrCatalogUnavailable
	}
	row := catalogRow(account, savedCatalog(account), time.Now().UTC())
	if req := (CatalogSyncRequest{CheckedAt: checkedAt, Added: models}); !req.validSelection(row) {
		return nil, ErrCatalogChanged
	}

	groupIDs, hydrated := catalogVisibilityGroupBindings(account)
	if len(groupIDs) > maxCatalogVisibilityGroups {
		return nil, ErrCatalogUnavailable
	}
	out := make([]BusinessCatalogModelVisibility, len(models))
	for i, model := range models {
		out[i] = BusinessCatalogModelVisibility{Model: model, Groups: make([]BusinessCatalogGroupVisibility, 0, len(groupIDs))}
	}

	for _, id := range groupIDs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		group := hydrated[id]
		if group == nil {
			if s.groupRepo == nil {
				return nil, ErrCatalogUnavailable
			}
			group, err = s.groupRepo.GetByIDLite(ctx, id)
			if errors.Is(err, ErrGroupNotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if group == nil {
				continue
			}
		}
		statuses, err := s.previewCatalogGroup(ctx, group, account, models)
		if err != nil {
			return nil, err
		}
		for i, status := range statuses {
			out[i].Groups = append(out[i].Groups, BusinessCatalogGroupVisibility{GroupID: id, Name: group.Name, Status: status})
		}
	}
	return out, nil
}

func catalogVisibilityGroupBindings(account *Account) ([]int64, map[int64]*Group) {
	ids := slices.Clone(account.GroupIDs)
	groups := make(map[int64]*Group, len(account.Groups))
	for _, group := range account.Groups {
		if group != nil {
			groups[group.ID] = group
			ids = append(ids, group.ID)
		}
	}
	for _, group := range account.AccountGroups {
		if group.Group != nil {
			groups[group.GroupID] = group.Group
		}
		ids = append(ids, group.GroupID)
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	for len(ids) > 0 && ids[0] <= 0 {
		ids = ids[1:]
	}
	return ids, groups
}

func (s *GatewayService) previewCatalogGroup(ctx context.Context, group *Group, account *Account, models []string) ([]string, error) {
	statuses := make([]string, len(models))
	if !group.IsActive() {
		for i := range statuses {
			statuses[i] = "disabled"
		}
		return statuses, nil
	}
	var listingChannel *channelLookup
	if s.channelService != nil {
		var err error
		listingChannel, err = s.channelService.lookupGroupChannel(ctx, group.ID)
		if err != nil {
			return nil, err
		}
		if listingChannel != nil && (!listingChannel.channel.RestrictModels || listingChannel.channel.BillingModelSource == BillingModelSourceUpstream) {
			listingChannel = nil
		}
	}
	// A pinned OpenAI group obtains its list from live upstream discovery.
	// Its static filters can still tell us whether a proposed ID is excluded.
	if group.Platform == PlatformOpenAI && group.CodexModelsManifestConfig.Enabled {
		for i, model := range models {
			switch {
			case group.ModelAllowlistEnabled() && len(group.ModelAllowlist.FilterForListing([]string{model})) == 0:
				statuses[i] = "allowlist"
			case listingChannel != nil && !allowsChannelListingModel(listingChannel, group.ID, listingChannel.platform, model):
				statuses[i] = "channel_pricing"
			default:
				statuses[i] = "dynamic"
			}
		}
		return statuses, nil
	}

	accounts, err := s.listModelCatalogAccounts(ctx, &group.ID)
	if err != nil {
		return nil, err
	}
	projected := catalogAccountsWithAdditions(accounts, account.ID, models)

	var routes []CompositeModelRoute
	if group.Platform == PlatformComposite && s.compositeResolver != nil && s.compositeResolver.repo != nil {
		routes, err = s.compositeResolver.repo.ListByGroup(ctx, group.ID, false)
		if err != nil {
			return nil, err
		}
	}
	var beforePricing, afterPricing ChannelModelFilter
	if listingChannel != nil {
		if listingChannel.platform == PlatformComposite {
			ownership, err := s.accountRepo.ListModelAvailabilityCandidates(ctx, &group.ID, compositeOwnershipQueryPlatforms(), false)
			if err != nil {
				return nil, err
			}
			beforePricing = compositeChannelModelFilterForSnapshots(listingChannel, group.ID, "", routes, true, ownership, true)
			afterPricing = compositeChannelModelFilterForSnapshots(listingChannel, group.ID, "", routes, true, catalogAccountsWithAdditions(ownership, account.ID, models), true)
		} else {
			afterPricing = func(id string) bool {
				return allowsChannelListingModel(listingChannel, group.ID, listingChannel.platform, id)
			}
			beforePricing = afterPricing
		}
	}
	before := catalogVisibilitySource(group, accounts, routes)
	after := catalogVisibilitySource(group, projected, routes)
	afterAllowlist := after
	if group.ModelAllowlistEnabled() {
		before = group.ModelAllowlist.FilterForListing(before)
		afterAllowlist = group.ModelAllowlist.FilterForListing(after)
	}
	beforeSet := catalogModelIDSet(beforePricing.FilterIDs(before))
	allowlistSet := catalogModelIDSet(afterAllowlist)
	for i, model := range models {
		_, listedBefore := beforeSet[model]
		_, allowedAfter := allowlistSet[model]
		switch {
		case allowedAfter && afterPricing != nil && !afterPricing(model):
			statuses[i] = "channel_pricing"
		case allowedAfter && listedBefore:
			statuses[i] = "already_visible"
		case allowedAfter:
			statuses[i] = "visible"
		case group.ModelAllowlistEnabled() && len(group.ModelAllowlist.FilterForListing([]string{model})) == 0:
			statuses[i] = "allowlist"
		case group.Platform != PlatformComposite && group.Platform != account.Platform &&
			(!mixedListingAccountAllowed(group.Platform, account) || !mixedListingModelAllowed(group.Platform, model)):
			statuses[i] = "platform"
		default:
			statuses[i] = "not_listed"
		}
	}
	return statuses, nil
}

func catalogAccountsWithAdditions(accounts []Account, accountID int64, models []string) []Account {
	out := slices.Clone(accounts)
	for i := range out {
		if out[i].ID != accountID {
			continue
		}
		old, _ := out[i].Credentials["model_mapping"].(map[string]any)
		mapping := maps.Clone(old)
		if mapping == nil {
			mapping = make(map[string]any, len(models))
		}
		for _, model := range models {
			mapping[model] = model
		}
		credentials := maps.Clone(out[i].Credentials)
		if credentials == nil {
			credentials = make(map[string]any, 1)
		}
		credentials["model_mapping"] = mapping
		out[i].Credentials = credentials
		break
	}
	return out
}

func catalogVisibilitySource(group *Group, accounts []Account, routes []CompositeModelRoute) []string {
	platform := group.Platform
	if platform == PlatformComposite {
		var models []string
		platforms := make(map[string]bool, len(accounts))
		for _, account := range accounts {
			platforms[strings.TrimSpace(account.Platform)] = true
		}
		for _, provider := range domain.CompositePrecedencePlatformIDs() {
			ids, _ := availableModelIDsFromAccounts(accounts, provider)
			if len(ids) == 0 && (provider != PlatformOpenAI || ids == nil) &&
				platforms[provider] && !IsMultiProtocolAPIKeyProvider(provider) {
				ids = DefaultModelIDsForPlatform(provider)
			}
			models = append(models, ids...)
		}
		for _, route := range routes {
			if route.Enabled && route.MatchType == CompositeRouteMatchExact {
				if id := strings.TrimSpace(route.PublicModel); id != "" {
					models = append(models, id)
				}
			}
		}
		if len(models) == 0 {
			return DefaultModelIDsForPlatform(platform)
		}
		return mergeModelListingIDs(models, nil)
	}

	models, _ := availableModelIDsFromAccounts(accounts, platform)
	if platform == PlatformAnthropic {
		source := models
		if group.ModelAllowlistEnabled() {
			source = ModelListingSource(platform, models, DefaultModelIDsForPlatform(platform))
		} else if len(source) == 0 {
			source = DefaultModelIDsForPlatform(platform)
		}
		expanded := expandAnthropicLongContextModels(group, source, accounts)
		if len(models) > 0 || len(expanded) > len(source) || group.ModelAllowlistEnabled() {
			models = expanded
		}
	}
	if group.ModelAllowlistEnabled() {
		return ModelListingSource(platform, models, DefaultModelIDsForPlatform(platform))
	}
	if len(models) > 0 || (platform == PlatformOpenAI && models != nil) {
		return models
	}
	switch platform {
	case PlatformOpenAI, PlatformGemini, PlatformGrok, PlatformTypeSafe, PlatformOllamaCloud:
		return DefaultModelIDsForPlatform(platform)
	default:
		return DefaultModelIDsForPlatform(PlatformAnthropic)
	}
}

func catalogModelIDSet(models []string) map[string]struct{} {
	set := make(map[string]struct{}, len(models))
	for _, model := range models {
		set[model] = struct{}{}
	}
	return set
}
