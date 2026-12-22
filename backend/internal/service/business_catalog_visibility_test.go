//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type catalogVisibilityRepo struct {
	AccountRepository
	account *Account
	groups  map[int64][]Account
}

func (r catalogVisibilityRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	if id != r.account.ID {
		return nil, ErrAccountNotFound
	}
	return r.account, nil
}

func (r catalogVisibilityRepo) ListSchedulableByGroupID(_ context.Context, id int64) ([]Account, error) {
	return r.groups[id], nil
}

func (r catalogVisibilityRepo) ListModelAvailabilityCandidates(_ context.Context, id *int64, _ []string, _ bool) ([]Account, error) {
	return r.groups[*id], nil
}

func TestBusinessCatalogVisibilityPreviewsGroupPoliciesWithoutMutatingModels(t *testing.T) {
	_, store, upstream, request := catalogActionFixture(t, catalogNewList)
	target := store.account
	model := request.Added[0]
	already := *target
	already.ID = 2
	already.Credentials = map[string]any{"model_mapping": map[string]any{model: model}}

	target.Groups = []*Group{
		{ID: 1, Name: "新增", Platform: PlatformOpenAI, Status: StatusActive},
		{ID: 2, Name: "已有", Platform: PlatformOpenAI, Status: StatusActive},
		{ID: 3, Name: "白名单", Platform: PlatformOpenAI, Status: StatusActive, ModelAllowlist: GroupModelAllowlist{Enabled: true, Models: []string{"gpt-6"}}},
		{ID: 4, Name: "定价限制", Platform: PlatformOpenAI, Status: StatusActive},
		{ID: 5, Name: "平台", Platform: PlatformGemini, Status: StatusActive},
		{ID: 6, Name: "停用", Platform: PlatformOpenAI, Status: StatusDisabled},
		{ID: 7, Name: "上游目录", Platform: PlatformOpenAI, Status: StatusActive, CodexModelsManifestConfig: GroupCodexModelsManifestConfig{Enabled: true}},
		{ID: 8, Name: "组合分组", Platform: PlatformComposite, Status: StatusActive},
	}
	svc := &GatewayService{
		accountRepo: catalogVisibilityRepo{account: target, groups: map[int64][]Account{
			1: {*target}, 2: {*target, already}, 3: {*target}, 4: {*target}, 5: {*target}, 8: {*target},
		}},
		channelService: newTestChannelService(makeStandardRepo(Channel{
			ID: 1, Status: StatusActive, GroupIDs: []int64{4}, RestrictModels: true,
			ModelPricing: []ChannelModelPricing{{Platform: PlatformOpenAI, Models: []string{"gpt-6"}}},
		}, map[int64]string{4: PlatformOpenAI})),
	}
	out, err := svc.PreviewBusinessCatalogVisibility(context.Background(), target.ID, request.CheckedAt, request.Added)
	require.NoError(t, err)
	require.Equal(t, []BusinessCatalogModelVisibility{{Model: model, Groups: []BusinessCatalogGroupVisibility{
		{1, "新增", "visible"},
		{2, "已有", "already_visible"},
		{3, "白名单", "allowlist"},
		{4, "定价限制", "channel_pricing"},
		{5, "平台", "platform"},
		{6, "停用", "disabled"},
		{7, "上游目录", "dynamic"},
		{8, "组合分组", "visible"},
	}}}, out)
	require.NotContains(t, target.GetModelMapping(), model)
	require.Empty(t, upstream.requests)
	require.NotContains(t, svc.GetAvailableModels(context.Background(), &target.Groups[0].ID, PlatformOpenAI), model)
}

func TestBusinessCatalogVisibilityCompositeNewAccountClaimControlsPricing(t *testing.T) {
	_, store, upstream, request := catalogActionFixture(t, catalogNewList)
	target := store.account
	model := request.Added[0]
	target.Platform = PlatformDeepseek
	group := &Group{ID: 1, Name: "组合", Platform: PlatformComposite, Status: StatusActive}
	target.Groups = []*Group{group}
	// DeepSeek gains ownership despite the model ID's OpenAI-looking prefix.
	// Pricing in the DeepSeek scope admits the exact public ID.
	channel := Channel{
		ID: 1, Status: StatusActive, GroupIDs: []int64{group.ID}, RestrictModels: true,
		ModelPricing: []ChannelModelPricing{{Platform: PlatformDeepseek, Models: []string{model}}},
	}
	svc := &GatewayService{
		accountRepo:    catalogVisibilityRepo{account: target, groups: map[int64][]Account{group.ID: {*target}}},
		channelService: newTestChannelService(makeStandardRepo(channel, map[int64]string{group.ID: PlatformComposite})),
	}
	resp, err := svc.PreviewBusinessCatalogVisibility(context.Background(), target.ID, request.CheckedAt, request.Added)
	require.NoError(t, err)
	require.Equal(t, "visible", resp[0].Groups[0].Status)
	require.NotContains(t, target.GetModelMapping(), model)
	require.Empty(t, upstream.requests)
}

func TestBusinessCatalogVisibilityRejectsStaleOrIneligibleSelection(t *testing.T) {
	_, store, _, request := catalogActionFixture(t, catalogNewList)
	svc := &GatewayService{accountRepo: catalogVisibilityRepo{account: store.account}}
	ctx := context.Background()
	for _, tt := range []struct {
		at     string
		models []string
	}{
		{"", request.Added},
		{"2020-01-01T00:00:00Z", request.Added},
		{request.CheckedAt, nil},
		{request.CheckedAt, request.Removed},
		{request.CheckedAt, []string{request.Added[0], request.Added[0]}},
	} {
		result, err := svc.PreviewBusinessCatalogVisibility(ctx, store.account.ID, tt.at, tt.models)
		require.ErrorIs(t, err, ErrCatalogChanged)
		require.Nil(t, result)
	}
	result, err := svc.PreviewBusinessCatalogVisibility(ctx, store.account.ID, request.CheckedAt, request.Added)
	require.NoError(t, err)
	require.Equal(t, []BusinessCatalogModelVisibility{{Model: request.Added[0], Groups: []BusinessCatalogGroupVisibility{}}}, result)
	cooldown := time.Now().Add(time.Hour)
	store.account.TempUnschedulableUntil = &cooldown
	_, err = svc.PreviewBusinessCatalogVisibility(ctx, store.account.ID, request.CheckedAt, request.Added)
	require.ErrorIs(t, err, ErrCatalogUnavailable)
}
