package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/tidwall/gjson"
)

func hajimiVideoAmount(row map[string]any, field string) (decimal.Decimal, error) {
	value, err := decimal.NewFromString(fmt.Sprint(row[field]))
	if err != nil || value.Exponent() < -UsageBillingMonetaryScale || value.Exponent() > 6 || !value.IsPositive() ||
		value.GreaterThan(decimal.NewFromInt(1_000_000)) {
		return decimal.Zero, errors.New("invalid fixed video tariff")
	}
	return value, nil
}

func hajimiVideoPrice(account *Account, model string) (FZYVideoPriceSnapshot, error) {
	if !IsHajimiVideoAccount(account) || !hajimiVideoModelMapped(account, model) {
		return FZYVideoPriceSnapshot{}, ErrFZYVideoBillingUnavailable
	}
	modelPrices, _ := account.Extra["hajimi_video_prices"].(map[string]any)
	row, _ := modelPrices[model].(map[string]any)
	upstream, upErr := hajimiVideoAmount(row, "upstream_per_task")
	sale, saleErr := hajimiVideoAmount(row, "sale_per_task")
	if upErr != nil || saleErr != nil {
		return FZYVideoPriceSnapshot{}, ErrFZYVideoBillingUnavailable
	}

	price := FZYVideoPriceSnapshot{
		Model: model, SceneCode: "hajimi-fixed-video", SceneName: "视频生成",
		Currency: "CNY", BillingMode: "task", OfficialPerMillion: "0", SalePerMillion: "0",
		UpstreamPerTask: upstream.String(), SalePerTask: sale.String(),
		DiscountRate: "1", MarkupRate: sale.Div(upstream).String(),
	}
	if row["official_per_task"] != nil {
		official, err := hajimiVideoAmount(row, "official_per_task")
		if err != nil {
			return FZYVideoPriceSnapshot{}, err
		}
		price.OfficialPerTask = official.String()
		price.DiscountRate = upstream.Div(official).String()
	}
	return price, nil
}

// Use explicit identity mappings so a documented but unauthorized provider model
// stays disabled and the model name sent upstream does not change case.
func hajimiVideoModelMapped(account *Account, model string) bool {
	return IsHajimiVideoModel(model) && account.GetModelMapping()[model] == model
}

// HajimiVideoGroupAccount finds a representative account for read-only pricing
// in the authenticated key's group. A Hajimi group has one upstream tariff table.
func (s *OpenAIGatewayService) HajimiVideoGroupAccount(ctx context.Context, groupID *int64, model string) (*Account, error) {
	if groupID == nil || (s.cfg != nil && s.cfg.RunMode == config.RunModeSimple) {
		return nil, nil
	}
	accounts, err := s.listSchedulableAccounts(ctx, groupID, PlatformGrok)
	if err != nil {
		return nil, err
	}
	var selected *Account
	for i := range accounts {
		account := &accounts[i]
		if !IsHajimiVideoAccount(account) || (model != "" && !hajimiVideoModelMapped(account, model)) {
			continue
		}
		if eligible, _ := account.GrokMediaGenerationEligibility(); !eligible {
			continue
		}
		if selected == nil || account.Priority < selected.Priority || (account.Priority == selected.Priority && account.ID < selected.ID) {
			selected = account
		}
	}
	// Scheduler candidates are compact projections. Read the account payload
	// through the same hydration path used for paid submissions.
	return s.schedulerSnapshot.hydrateSelectedAccount(ctx, groupID, selected)
}

func (s *OpenAIGatewayService) PrepareHajimiVideoBilling(account *Account, apiKey *APIKey, model string, body []byte) (*FZYVideoBillingJob, error) {
	if apiKey == nil || apiKey.Group == nil || apiKey.User == nil || apiKey.Group.IsSubscriptionType() ||
		(s.cfg != nil && s.cfg.RunMode == config.RunModeSimple) {
		return nil, ErrFZYVideoBillingUnavailable
	}
	price, err := hajimiVideoPrice(account, model)
	if err != nil {
		return nil, err
	}
	price.GroupID = apiKey.Group.ID
	price.Resolution = gjson.GetBytes(body, "resolution").String()
	price.AspectRatio = gjson.GetBytes(body, "aspect_ratio").String()
	duration := gjson.GetBytes(body, "seconds")
	if !duration.Exists() {
		duration = gjson.GetBytes(body, "duration")
	}
	amount, err := price.CostForUsage(0, 0)
	if err != nil || amount <= 0 {
		return nil, ErrFZYVideoBillingUnavailable
	}
	return &FZYVideoBillingJob{
		ID: uuid.NewString(), AccountID: account.ID, UserID: apiKey.User.ID, APIKeyID: apiKey.ID,
		Price: price, HoldAmount: math.Min(FZYVideoMaxHold, amount), DurationSeconds: int(duration.Int()),
		Status: "reserved", CreatedAt: time.Now().UTC(),
	}, nil
}

func HajimiVideoCatalog(account *Account) map[string]any {
	type catalogModel struct {
		HajimiVideoModel
		Provider         string           `json:"provider"`
		PricingAvailable bool             `json:"pricing_available"`
		Scenarios        []map[string]any `json:"scenarios"`
	}
	available := []string{}
	models := []catalogModel{}
	for _, model := range HajimiVideoModels() {
		if !hajimiVideoModelMapped(account, model.Model) {
			continue
		}
		row := catalogModel{HajimiVideoModel: model, Provider: "fixed-video", Scenarios: []map[string]any{}}
		if price, err := hajimiVideoPrice(account, model.Model); err == nil {
			scenario := (&FZYVideoBillingJob{Price: price}).PricingPreview()
			delete(scenario, "precharge_amount")
			delete(scenario, "reserved_amount")
			scenario["resolutions"] = model.Resolutions
			row.PricingAvailable = true
			row.Scenarios = append(row.Scenarios, scenario)
		}
		available = append(available, model.Model)
		models = append(models, row)
	}
	return map[string]any{"provider": "fixed-video", "available_models": available, "models": models}
}

func (s *OpenAIGatewayService) ResolveHajimiVideoAccount(ctx context.Context, groupID *int64, taskID string, userID, keyID int64) (int64, error) {
	if groupID == nil || !hajimiVideoTaskIDPattern.MatchString(taskID) {
		return 0, nil
	}
	repo, err := s.FZYVideoBillingRepository()
	if err != nil {
		return 0, err
	}
	return repo.ResolveHajimiVideoAccount(ctx, *groupID, taskID, userID, keyID)
}
