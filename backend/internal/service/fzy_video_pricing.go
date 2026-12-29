package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"
	"github.com/tidwall/gjson"
	"golang.org/x/sync/singleflight"
)

const fzyMarketplaceURL = "https://admin-aigc.fzyinghe.com/admin-api/router/aiModel/marketplace/byApiKey"
const fzyPricingSource = "fzyinghe-marketplace-by-api-key"

var fzyVideoMarkup = decimal.RequireFromString("1.15")

// FZYVideoPriceSnapshot freezes the selected account's tariff before creation.
// The site's explicitly chosen currency policy maps CNY 1 to USD balance 1.
// Empty BillingMode remains token for reservations created before this change.
type FZYVideoPriceSnapshot struct {
	Model                 string              `json:"model"`
	SceneCode             string              `json:"scene_code"`
	SceneName             string              `json:"scene_name"`
	Currency              string              `json:"currency"`
	BillingMode           string              `json:"billing_mode,omitempty"`
	OfficialPerMillion    string              `json:"official_per_million"`
	DiscountRate          string              `json:"discount_rate"`
	MarkupRate            string              `json:"markup_rate"`
	SalePerMillion        string              `json:"sale_per_million"`
	OfficialPerSecond     string              `json:"official_per_second,omitempty"`
	SalePerSecond         string              `json:"sale_per_second,omitempty"`
	OfficialPerTask       string              `json:"official_per_task,omitempty"`
	UpstreamPerTask       string              `json:"upstream_per_task,omitempty"`
	SalePerTask           string              `json:"sale_per_task,omitempty"`
	GroupID               int64               `json:"group_id,omitempty"`
	Resolution            string              `json:"resolution,omitempty"`
	FrameRate             int                 `json:"frame_rate,omitempty"`
	Surcharges            []FZYVideoSurcharge `json:"surcharges,omitempty"`
	ExpectedInputVideo    bool                `json:"expected_input_video,omitempty"`
	InputImageCount       int                 `json:"input_image_count,omitempty"`
	AspectRatio           string              `json:"aspect_ratio,omitempty"`
	ModelSelectedDuration bool                `json:"model_selected_duration,omitempty"`
	InputVideoSeconds     float64             `json:"input_video_seconds,omitempty"`
	Audio                 *bool               `json:"output_audio,omitempty"`
}

// FZYVideoSurcharge freezes only documented, independently reported usage metrics.
type FZYVideoSurcharge struct {
	Code              string `json:"code"`
	MetricKey         string `json:"metric_key"`
	Unit              string `json:"unit"`
	FreeUnits         int    `json:"free_units"`
	OfficialUnitPrice string `json:"official_unit_price"`
	SaleUnitPrice     string `json:"sale_unit_price"`
}
type FZYVideoProviderUsage struct {
	OutputSeconds   *float64 `json:"output_seconds,omitempty"`
	InputSeconds    *float64 `json:"input_seconds,omitempty"`
	InputImageCount *int     `json:"input_image_count,omitempty"`
}

func ParseFZYVideoProviderUsage(body []byte) *FZYVideoProviderUsage {
	var usage FZYVideoProviderUsage
	value := gjson.GetBytes(body, "provider_video_usage")
	if !value.IsObject() || json.Unmarshal([]byte(value.Raw), &usage) != nil {
		return nil
	}
	return &usage
}
func fzyValidSeconds(value *float64) bool {
	return value != nil && !math.IsNaN(*value) && !math.IsInf(*value, 0) && *value >= 0 && *value <= 86400
}
func (p FZYVideoPriceSnapshot) priceUnitsForProviderUsage(outputTokens, durationSeconds int, usage *FZYVideoProviderUsage) (decimal.Decimal, decimal.Decimal, error) {
	if p.Model != "MiniMax-H3" || p.IsPerTask() {
		return p.priceUnits(outputTokens, durationSeconds)
	}
	if len(p.Surcharges) != 2 {
		return decimal.Zero, decimal.Zero, errors.New("provider input tariff snapshot is missing")
	}
	if usage == nil || !fzyValidSeconds(usage.OutputSeconds) || *usage.OutputSeconds <= 0 {
		return decimal.Zero, decimal.Zero, errors.New("provider output seconds are missing")
	}
	official, e1 := decimal.NewFromString(p.OfficialPerSecond)
	sale, e2 := decimal.NewFromString(p.SalePerSecond)
	if e1 != nil || e2 != nil || !official.IsPositive() || !sale.IsPositive() {
		return decimal.Zero, decimal.Zero, errors.New("video frozen price is invalid")
	}
	official = official.Mul(decimal.NewFromFloat(*usage.OutputSeconds))
	sale = sale.Mul(decimal.NewFromFloat(*usage.OutputSeconds))
	for _, extra := range p.Surcharges {
		units := decimal.Zero
		switch extra.Code {
		case "input_video_seconds":
			if p.ExpectedInputVideo && !fzyValidSeconds(usage.InputSeconds) {
				return decimal.Zero, decimal.Zero, errors.New("provider input video seconds are missing")
			}
			if usage.InputSeconds != nil {
				if !fzyValidSeconds(usage.InputSeconds) {
					return decimal.Zero, decimal.Zero, errors.New("provider input video seconds are invalid")
				}
				units = decimal.NewFromFloat(*usage.InputSeconds)
			}
		case "extra_images":
			if p.InputImageCount > extra.FreeUnits && usage.InputImageCount == nil {
				return decimal.Zero, decimal.Zero, errors.New("provider input image count is missing")
			}
			if usage.InputImageCount != nil {
				if *usage.InputImageCount < 0 || *usage.InputImageCount > 100 {
					return decimal.Zero, decimal.Zero, errors.New("provider input image count is invalid")
				}
				n := *usage.InputImageCount - extra.FreeUnits
				if n > 0 {
					units = decimal.NewFromInt(int64(n))
				}
			}
		default:
			return decimal.Zero, decimal.Zero, errors.New("provider surcharge is unsupported")
		}
		op, oe := decimal.NewFromString(extra.OfficialUnitPrice)
		sp, se := decimal.NewFromString(extra.SaleUnitPrice)
		if oe != nil || se != nil || !op.IsPositive() || !sp.IsPositive() {
			return decimal.Zero, decimal.Zero, errors.New("provider surcharge price is invalid")
		}
		official = official.Add(op.Mul(units))
		sale = sale.Add(sp.Mul(units))
	}
	return official, sale, nil
}
func (p FZYVideoPriceSnapshot) ProviderCostForProviderUsage(tokens, duration int, usage *FZYVideoProviderUsage) (float64, error) {
	official, _, err := p.priceUnitsForProviderUsage(tokens, duration, usage)
	if err != nil {
		return 0, err
	}
	if p.IsPerTask() {
		return fixedVideoProviderCost(p)
	}
	discount, err := decimal.NewFromString(p.DiscountRate)
	if err != nil || !discount.IsPositive() {
		return 0, errors.New("video provider discount is invalid")
	}
	return official.Mul(discount).Round(UsageBillingMonetaryScale).InexactFloat64(), nil
}
func (p FZYVideoPriceSnapshot) IsPerSecond() bool          { return p.BillingMode == "second" }
func (p FZYVideoPriceSnapshot) IsPerTask() bool            { return p.BillingMode == "task" }
func (p FZYVideoPriceSnapshot) RequiresOutputTokens() bool { return !p.IsPerSecond() && !p.IsPerTask() }

func fixedVideoProviderCost(p FZYVideoPriceSnapshot) (float64, error) {
	upstream, err := decimal.NewFromString(p.UpstreamPerTask)
	if err != nil || !upstream.IsPositive() {
		return 0, errors.New("video frozen provider price is invalid")
	}
	return upstream.Round(UsageBillingMonetaryScale).InexactFloat64(), nil
}
func (p FZYVideoPriceSnapshot) priceUnits(outputTokens, durationSeconds int) (decimal.Decimal, decimal.Decimal, error) {
	if p.IsPerTask() {
		reference := p.OfficialPerTask
		if reference == "" {
			reference = p.UpstreamPerTask
		}
		official, e1 := decimal.NewFromString(reference)
		sale, e2 := decimal.NewFromString(p.SalePerTask)
		if e1 != nil || e2 != nil || !official.IsPositive() || !sale.IsPositive() {
			return decimal.Zero, decimal.Zero, errors.New("video frozen task price is invalid")
		}
		return official, sale, nil
	}
	if p.Model == "MiniMax-H3" {
		return decimal.Zero, decimal.Zero, errors.New("provider video input usage is required")
	}
	officialValue, saleValue := p.OfficialPerMillion, p.SalePerMillion
	units := decimal.NewFromInt(int64(outputTokens)).Div(decimal.NewFromInt(1000000))
	if p.IsPerSecond() {
		if durationSeconds <= 0 || durationSeconds > 30 {
			return decimal.Zero, decimal.Zero, errors.New("provider video duration is missing or unsupported")
		}
		officialValue, saleValue = p.OfficialPerSecond, p.SalePerSecond
		units = decimal.NewFromInt(int64(durationSeconds))
	} else if outputTokens <= 0 {
		return decimal.Zero, decimal.Zero, errors.New("provider output token count is missing")
	}
	official, e1 := decimal.NewFromString(officialValue)
	sale, e2 := decimal.NewFromString(saleValue)
	if e1 != nil || e2 != nil || !official.IsPositive() || !sale.IsPositive() {
		return decimal.Zero, decimal.Zero, errors.New("video frozen price is invalid")
	}
	return official.Mul(units), sale.Mul(units), nil
}
func (p FZYVideoPriceSnapshot) CostForOutputTokens(outputTokens int) (float64, error) {
	return p.CostForUsage(outputTokens, 0)
}
func (p FZYVideoPriceSnapshot) CostForUsage(outputTokens, durationSeconds int) (float64, error) {
	_, sale, err := p.priceUnits(outputTokens, durationSeconds)
	return sale.Round(UsageBillingMonetaryScale).InexactFloat64(), err
}
func (p FZYVideoPriceSnapshot) ProviderCostForOutputTokens(outputTokens int) (float64, error) {
	return p.ProviderCostForUsage(outputTokens, 0)
}
func (p FZYVideoPriceSnapshot) ProviderCostForUsage(outputTokens, durationSeconds int) (float64, error) {
	official, _, err := p.priceUnits(outputTokens, durationSeconds)
	if err != nil {
		return 0, err
	}
	if p.IsPerTask() {
		return fixedVideoProviderCost(p)
	}
	discount, err := decimal.NewFromString(p.DiscountRate)
	if err != nil || !discount.IsPositive() {
		return 0, errors.New("video provider discount is invalid")
	}
	return official.Mul(discount).Round(UsageBillingMonetaryScale).InexactFloat64(), nil
}

type fzyMarketplaceScenario struct {
	SceneCode             string            `json:"sceneCode"`
	SceneName             string            `json:"sceneName"`
	InputMode             string            `json:"inputMode"`
	Resolution            string            `json:"resolution"`
	OutputPricePerMillion json.Number       `json:"outputPricePerMillion"`
	InputPricePerMillion  json.Number       `json:"inputPricePerMillion"`
	MinPrice              json.Number       `json:"minPrice"`
	Surcharges            []json.RawMessage `json:"surcharges"`
	PricePerSecond        json.Number       `json:"pricePerSecond"`
	PricingCurrency       string            `json:"pricingCurrency"`
	TokenUnitSize         int               `json:"tokenUnitSize"`
}
type fzyMarketplaceEntry struct {
	InnerCode   string      `json:"innerCode"`
	Discount    json.Number `json:"discount"`
	BillingRule struct {
		DisplayMode     string                   `json:"displayMode"`
		PricingCurrency string                   `json:"pricingCurrency"`
		TokenUnitSize   int                      `json:"tokenUnitSize"`
		ScenarioRules   []fzyMarketplaceScenario `json:"scenarioRules"`
	} `json:"billingRule"`
}

func fzyValidateMarketplaceEnvelope(body []byte) error {
	if !gjson.ValidBytes(body) {
		return errors.New("provider marketplace returned non-JSON response")
	}
	var envelope struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return errors.New("provider marketplace response is invalid")
	}
	if envelope.Code != 200 {
		return fmt.Errorf("provider marketplace returned code %d", envelope.Code)
	}
	if !gjson.GetBytes(body, "data").IsArray() {
		return errors.New("provider marketplace response is invalid")
	}
	return nil
}

func fzyMarketplaceModel(body []byte, model string) (*fzyMarketplaceEntry, error) {
	if err := fzyValidateMarketplaceEnvelope(body); err != nil {
		return nil, err
	}
	var marketplace struct {
		Code int                   `json:"code"`
		Data []fzyMarketplaceEntry `json:"data"`
	}
	if err := json.Unmarshal(body, &marketplace); err != nil || marketplace.Code != 200 {
		return nil, errors.New("provider marketplace response is invalid")
	}
	for _, entry := range marketplace.Data {
		if entry.InnerCode == model {
			if entry.BillingRule.DisplayMode != "VIDEO_SCENARIOS" {
				return nil, errors.New("provider video scenario pricing is unavailable")
			}
			return &entry, nil
		}
	}
	return nil, fmt.Errorf("provider model %s is not in the key-specific marketplace", model)
}
func fzyScenarioResolutions(value string) []string {
	var values []string
	for _, part := range strings.Split(strings.ToLower(value), "/") {
		part = strings.TrimSpace(part)
		switch part {
		case "4k":
			values = append(values, "4K")
		case "2k":
			values = append(values, "2K")
		case "768p":
			values = append(values, "768P")
		case "480p", "720p", "1080p":
			values = append(values, part)
		}
	}
	return values
}
func fzyDocumentedResolutions(model string) []string {
	switch model {
	case "doubao-seedance-1.5-pro":
		return []string{"480p", "720p", "1080p"}
	case "doubao-seedance-2.0", "doubao-seedance-2.5":
		return []string{"480p", "720p", "1080p", "4K"}
	case "doubao-seedance-2.0-fast", "doubao-seedance-2.0-mini", "doubao-seedance-2.5-flash":
		return []string{"480p", "720p"}
	case "doubao-seedance-2.6":
		return []string{"720p", "1080p", "4K"}
	case "doubao-seedance-2.6-flash":
		return []string{"480p", "720p", "1080p"}
	case "kling-v3", "kling-v3-omni":
		return []string{"720p", "1080p", "4K"}
	case "MiniMax-H3":
		return []string{"768P", "2K"}
	case "tencent-mps-superres":
		return []string{"720p", "1080p", "2K", "4K"}
	}
	return nil
}
func fzySupportedSceneResolutions(model, raw string) []string {
	prices := fzyScenarioResolutions(raw)
	documented := fzyDocumentedResolutions(model)
	if model == "doubao-seedance-1.5-pro" && len(prices) == 0 {
		return documented
	}
	allowed := []string{}
	for _, p := range prices {
		for _, d := range documented {
			if p == d {
				allowed = append(allowed, p)
				break
			}
		}
	}
	return allowed
}
func fzySceneValidInputs(model string, scene fzyMarketplaceScenario) bool {
	if model == "MiniMax-H3" {
		return scene.InputMode == "视频/图片输入"
	}
	if model == "tencent-mps-superres" {
		return scene.InputMode == "视频超分" && fzySceneFrameRate(scene) > 0
	}
	if model == "kling-v3-omni" {
		if !strings.Contains(scene.InputMode, "无参考视频") && !strings.Contains(scene.InputMode, "有参考视频") {
			return false
		}
		// The task API's documented restriction takes precedence over tariff rows.
		if strings.Contains(scene.InputMode, "有参考视频") && strings.Contains(scene.SceneName, "有声") {
			return false
		}
	}
	if model == "kling-v3" || model == "kling-v3-omni" || model == "doubao-seedance-1.5-pro" {
		return strings.Contains(scene.SceneName, "有声") || strings.Contains(scene.SceneName, "无声")
	}
	return scene.InputMode == "含输入视频" || scene.InputMode == "无输入视频"
}
func fzyScenarioInputs(model string, scene fzyMarketplaceScenario) (inputVideo, audio *bool) {
	if model == "MiniMax-H3" || model == "tencent-mps-superres" {
		return nil, nil
	}
	boolPtr := func(v bool) *bool { return &v }
	if model == "kling-v3" || model == "kling-v3-omni" || model == "doubao-seedance-1.5-pro" {
		audio = boolPtr(strings.Contains(scene.SceneName, "有声"))
	}
	if model == "kling-v3-omni" {
		inputVideo = boolPtr(strings.Contains(scene.InputMode, "有参考视频"))
	} else if model != "kling-v3" && model != "doubao-seedance-1.5-pro" {
		inputVideo = boolPtr(scene.InputMode == "含输入视频")
	}
	return
}
func fzyScenarioSnapshot(entry *fzyMarketplaceEntry, scene fzyMarketplaceScenario) (FZYVideoPriceSnapshot, error) {
	var empty FZYVideoPriceSnapshot
	if !fzySceneValidInputs(entry.InnerCode, scene) {
		return empty, errors.New("provider video scenario inputs are unsupported")
	}
	discount, err := decimal.NewFromString(entry.Discount.String())
	if err != nil || !discount.IsPositive() {
		return empty, errors.New("provider key discount is unavailable")
	}
	if scene.InputPricePerMillion != "" || scene.MinPrice != "" || len(scene.Surcharges) != 0 && entry.InnerCode != "MiniMax-H3" {
		return empty, errors.New("provider scenario has additional charges that are not supported")
	}
	currency := firstNonEmpty(scene.PricingCurrency, entry.BillingRule.PricingCurrency)
	if currency != "CNY" && currency != "USD" {
		return empty, errors.New("provider scenario currency is unsupported")
	}
	p := FZYVideoPriceSnapshot{Model: entry.InnerCode, SceneCode: scene.SceneCode, SceneName: scene.SceneName, Currency: currency, DiscountRate: discount.String(), MarkupRate: fzyVideoMarkup.String(), BillingMode: "token"}
	if entry.InnerCode == "MiniMax-H3" {
		seen := map[string]bool{}
		for _, raw := range scene.Surcharges {
			var v struct {
				Code       string      `json:"code"`
				MetricKey  string      `json:"metricKey"`
				UnitPrice  json.Number `json:"unitPrice"`
				UnitSize   int         `json:"unitSize"`
				Multiplier json.Number `json:"multiplier"`
			}
			if json.Unmarshal(raw, &v) != nil || v.UnitSize != 1 || v.Multiplier.String() != "1" {
				return empty, errors.New("provider surcharge unit is unsupported")
			}
			if seen[v.Code] {
				return empty, errors.New("provider surcharge is duplicated")
			}
			seen[v.Code] = true
			extra := FZYVideoSurcharge{Code: v.Code, MetricKey: v.MetricKey}
			switch v.Code {
			case "input_video_seconds":
				extra.Unit = "second"
				if v.MetricKey != "h3_input_video_seconds" {
					return empty, errors.New("provider surcharge metric is unsupported")
				}
			case "extra_images":
				extra.Unit = "image"
				extra.FreeUnits = 5
				if v.MetricKey != "h3_input_extra_images" {
					return empty, errors.New("provider surcharge metric is unsupported")
				}
			default:
				return empty, errors.New("provider surcharge is unsupported")
			}
			official, e := decimal.NewFromString(v.UnitPrice.String())
			if e != nil || !official.IsPositive() {
				return empty, errors.New("provider surcharge price is invalid")
			}
			extra.OfficialUnitPrice = official.String()
			extra.SaleUnitPrice = official.Mul(discount).Mul(fzyVideoMarkup).String()
			p.Surcharges = append(p.Surcharges, extra)
		}
		if len(p.Surcharges) != 2 {
			return empty, errors.New("provider input tariffs are unavailable")
		}
	}
	if entry.InnerCode == "tencent-mps-superres" {
		p.FrameRate = fzySceneFrameRate(scene)
	}
	if scene.PricePerSecond != "" {
		if entry.InnerCode != "kling-v3" && entry.InnerCode != "kling-v3-omni" && entry.InnerCode != "MiniMax-H3" {
			return empty, errors.New("provider model has an unsupported per-second tariff")
		}
		official, err := decimal.NewFromString(scene.PricePerSecond.String())
		if err != nil || !official.IsPositive() {
			return empty, errors.New("provider official per-second price is invalid")
		}
		p.BillingMode = "second"
		p.OfficialPerMillion, p.SalePerMillion = "0", "0"
		p.OfficialPerSecond, p.SalePerSecond = official.String(), official.Mul(discount).Mul(fzyVideoMarkup).String()
		return p, nil
	}
	if entry.InnerCode == "kling-v3" || entry.InnerCode == "kling-v3-omni" || entry.InnerCode == "MiniMax-H3" {
		return empty, errors.New("provider per-second scenario is unavailable")
	}
	unitSize := scene.TokenUnitSize
	if unitSize == 0 {
		unitSize = entry.BillingRule.TokenUnitSize
	}
	if unitSize != 1000000 {
		return empty, errors.New("provider token unit is unsupported")
	}
	official, err := decimal.NewFromString(scene.OutputPricePerMillion.String())
	if err != nil || !official.IsPositive() {
		return empty, errors.New("provider official token price is invalid")
	}
	p.OfficialPerMillion, p.SalePerMillion = official.String(), official.Mul(discount).Mul(fzyVideoMarkup).String()
	return p, nil
}
func ParseFZYVideoPriceSnapshot(body []byte, model string, requestBody []byte) (FZYVideoPriceSnapshot, error) {
	var empty FZYVideoPriceSnapshot
	entry, err := fzyMarketplaceModel(body, model)
	if err != nil {
		return empty, err
	}
	resolution := strings.ToLower(strings.TrimSpace(gjson.GetBytes(requestBody, "resolution").String()))
	if resolution == "" {
		resolution = "720p"
		if model == "kling-v3" || model == "kling-v3-omni" {
			resolution = "1080p"
		}
		if model == "MiniMax-H3" {
			resolution = "768p"
		}
	}
	audioValue := gjson.GetBytes(requestBody, "audio")
	audio := audioValue.Bool()
	if !audioValue.Exists() {
		audio = model != "kling-v3" && model != "kling-v3-omni"
	}
	if model == "doubao-seedance-2.6" || model == "doubao-seedance-2.6-flash" {
		if gjson.GetBytes(requestBody, "draft").Bool() {
			return empty, errors.New("draft mode is not supported for this model")
		}
		for _, item := range gjson.GetBytes(requestBody, "content").Array() {
			if strings.EqualFold(strings.TrimSpace(item.Get("type").String()), "draft_task") {
				return empty, errors.New("draft_task is not supported for this model")
			}
		}
	}
	if model == "doubao-seedance-2.5" && gjson.GetBytes(requestBody, "draft").Bool() && resolution != "480p" {
		return empty, errors.New("draft mode supports only 480p resolution")
	}
	inputVideo := fzyRequestHasInputVideo(requestBody)
	if model == "kling-v3-omni" && inputVideo && audio {
		return empty, errors.New("kling Omni reference video does not support audio generation")
	}
	for _, scene := range entry.BillingRule.ScenarioRules {
		if model == "tencent-mps-superres" && fzySceneFrameRate(scene) != fzyRequestFrameRate(requestBody) {
			continue
		}
		if model == "doubao-seedance-1.5-pro" {
			if !strings.Contains(scene.SceneName, "在线推理") {
				continue
			}
			validResolution := false
			for _, r := range fzySupportedSceneResolutions(model, scene.Resolution) {
				if strings.EqualFold(r, resolution) {
					validResolution = true
				}
			}
			if !validResolution {
				continue
			}
		} else {
			matches := false
			for _, part := range fzySupportedSceneResolutions(model, scene.Resolution) {
				if strings.EqualFold(part, resolution) {
					matches = true
					break
				}
			}
			if !matches {
				continue
			}
		}
		hasVideo, hasAudio := fzyScenarioInputs(model, scene)
		if hasVideo != nil && *hasVideo != inputVideo || hasAudio != nil && *hasAudio != audio {
			continue
		}
		price, err := fzyScenarioSnapshot(entry, scene)
		if err != nil {
			return empty, err
		}
		price.Resolution = resolution
		if model == "MiniMax-H3" {
			price.ExpectedInputVideo = inputVideo
			price.InputImageCount = fzyRequestImageCount(requestBody)
		}
		if resolution == "2k" {
			price.Resolution = "2K"
		}
		if resolution == "768p" {
			price.Resolution = "768P"
		}
		if resolution == "4k" {
			price.Resolution = "4K"
		}
		return price, nil
	}
	return empty, fmt.Errorf("no provider-priced scenario for %s", model)
}

// ParseFZYVideoCatalog publishes only sanitized, supported billing scenarios.
// A marketplace entry is a price catalog, so fields absent upstream are never invented.
func ParseFZYVideoCatalog(body []byte, model string) (map[string]any, error) {
	entry, err := fzyMarketplaceModel(body, model)
	if err != nil {
		return nil, err
	}
	var scenarios []map[string]any
	resolutions := map[string]bool{}
	modes := map[string]bool{}
	for _, scene := range entry.BillingRule.ScenarioRules {
		if model == "doubao-seedance-1.5-pro" && !strings.Contains(scene.SceneName, "在线推理") {
			continue
		}
		price, err := fzyScenarioSnapshot(entry, scene)
		if err != nil {
			continue
		}
		sceneResolutions := fzySupportedSceneResolutions(model, scene.Resolution)
		if len(sceneResolutions) == 0 {
			continue
		}
		for _, resolution := range sceneResolutions {
			resolutions[resolution] = true
		}
		modes[price.BillingMode] = true
		inputVideo, audio := fzyScenarioInputs(model, scene)
		row := map[string]any{"scene_code": price.SceneCode, "scene_name": price.SceneName, "resolutions": sceneResolutions, "billing_mode": price.BillingMode, "currency": price.Currency, "input_video": inputVideo, "audio": audio, "provider_discount_rate": price.DiscountRate, "markup_rate": price.MarkupRate}
		if len(price.Surcharges) > 0 {
			row["surcharges"] = price.Surcharges
		}
		if price.FrameRate > 0 {
			row["frame_rate"] = price.FrameRate
		}
		official, _ := decimal.NewFromString(price.OfficialPerMillion)
		if price.IsPerSecond() {
			official, _ = decimal.NewFromString(price.OfficialPerSecond)
			row["official_per_second"] = price.OfficialPerSecond
			row["upstream_per_second"] = official.Mul(decimal.RequireFromString(price.DiscountRate)).String()
			row["sale_per_second"] = price.SalePerSecond
		} else {
			row["official_per_million"] = price.OfficialPerMillion
			row["upstream_per_million"] = official.Mul(decimal.RequireFromString(price.DiscountRate)).String()
			row["sale_per_million"] = price.SalePerMillion
		}
		row["sale_rate_to_official"] = decimal.RequireFromString(price.DiscountRate).Mul(fzyVideoMarkup).String()
		scenarios = append(scenarios, row)
	}
	if len(scenarios) == 0 {
		return nil, errors.New("provider video scenarios are unsupported")
	}
	ordered := []string{}
	for _, resolution := range []string{"480p", "720p", "768P", "1080p", "2K", "4K"} {
		if resolutions[resolution] {
			ordered = append(ordered, resolution)
		}
	}
	billingModes := []string{}
	for _, mode := range []string{"token", "second"} {
		if modes[mode] {
			billingModes = append(billingModes, mode)
		}
	}
	return map[string]any{"source": fzyPricingSource, "fetched_at": time.Now().UTC().Format(time.RFC3339), "model": model, "resolutions": ordered, "billing_modes": billingModes, "scenarios": scenarios}, nil
}
func fzyRequestHasInputVideo(body []byte) bool {
	// Match the bridge's supported aliases and explicit media prefixes. An
	// opaque signed URL needs its typed prefix because it has no extension.
	for _, item := range gjson.GetBytes(body, "content").Array() {
		if item.Get("type").String() == "video_url" && fzyReferenceContainsVideo(item.Get("video_url"), "video") {
			return true
		}
	}
	if fzyReferenceContainsVideo(gjson.GetBytes(body, "video_list"), "video") {
		return true
	}
	for _, field := range []string{"reference_images", "images", "image", "start_image_url", "end_image_url"} {
		if fzyReferenceContainsVideo(gjson.GetBytes(body, field), "") {
			return true
		}
	}
	return false
}
func fzyReferenceContainsVideo(value gjson.Result, kind string) bool {
	if value.IsArray() {
		for _, item := range value.Array() {
			if fzyReferenceContainsVideo(item, kind) {
				return true
			}
		}
		return false
	}
	if value.IsObject() {
		for _, field := range []string{"url", "image_url", "video_url", "audio_url"} {
			if next := value.Get(field); next.Exists() {
				return fzyReferenceContainsVideo(next, kind)
			}
		}
		return false
	}
	raw := strings.TrimSpace(value.String())
	if raw == "" {
		return false
	}
	if kind == "video" {
		return true
	}
	if prefix, rest, ok := strings.Cut(raw, ":"); ok {
		switch strings.ToLower(prefix) {
		case "video":
			return strings.TrimSpace(rest) != ""
		case "image", "audio":
			return false
		case "reference", "start", "end":
			raw = strings.TrimSpace(rest)
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	name := firstNonEmpty(u.Query().Get("name"), u.Query().Get("filename"), u.Path)
	switch strings.ToLower(path.Ext(name)) {
	case ".mp4", ".mov", ".webm", ".m4v":
		return true
	}
	return false
}

const (
	fzyMarketplaceCacheFreshTTL   = 3 * time.Minute
	fzyMarketplaceCacheStaleTTL   = 15 * time.Minute
	fzyMarketplaceCacheMaxEntries = 64
	fzyMarketplaceFetchTimeout    = 8 * time.Second
)

var fzyMarketplaceHTTPClient = &http.Client{
	Timeout: fzyMarketplaceFetchTimeout,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

type fzyMarketplaceCacheEntry struct {
	payload   []byte
	fetchedAt time.Time
}

type fzyMarketplaceCatalogCache struct {
	mu       sync.RWMutex
	entries  map[string]fzyMarketplaceCacheEntry
	flight   singleflight.Group
	freshTTL time.Duration
	staleTTL time.Duration
	now      func() time.Time
}

func newFZYMarketplaceCatalogCache(freshTTL, staleTTL time.Duration, now func() time.Time) *fzyMarketplaceCatalogCache {
	if now == nil {
		now = time.Now
	}
	return &fzyMarketplaceCatalogCache{
		entries:  make(map[string]fzyMarketplaceCacheEntry),
		freshTTL: freshTTL,
		staleTTL: staleTTL,
		now:      now,
	}
}

var defaultFZYMarketplaceCatalogCache = newFZYMarketplaceCatalogCache(fzyMarketplaceCacheFreshTTL, fzyMarketplaceCacheStaleTTL, time.Now)

func fzyMarketplaceCacheKey(marketplaceURL, apiKey string) string {
	if marketplaceURL == "" {
		marketplaceURL = fzyMarketplaceURL
	}
	sum := sha256.Sum256([]byte(marketplaceURL + "\n" + apiKey))
	return hex.EncodeToString(sum[:])
}

func (c *fzyMarketplaceCatalogCache) get(key string) ([]byte, time.Duration, bool) {
	c.mu.RLock()
	entry, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok {
		return nil, 0, false
	}
	age := c.now().Sub(entry.fetchedAt)
	if age < 0 {
		age = 0
	}
	return append([]byte(nil), entry.payload...), age, true
}

func (c *fzyMarketplaceCatalogCache) put(key string, payload []byte) {
	now := c.now()
	copied := append([]byte(nil), payload...)
	c.mu.Lock()
	if len(c.entries) >= fzyMarketplaceCacheMaxEntries {
		if _, exists := c.entries[key]; !exists {
			oldestKey := ""
			var oldestTime time.Time
			for k, v := range c.entries {
				if oldestKey == "" || v.fetchedAt.Before(oldestTime) {
					oldestKey = k
					oldestTime = v.fetchedAt
				}
			}
			if oldestKey != "" {
				delete(c.entries, oldestKey)
			}
		}
	}
	c.entries[key] = fzyMarketplaceCacheEntry{payload: copied, fetchedAt: now}
	c.mu.Unlock()
}

// fetch coalesces concurrent read-only catalog probes per upstream API key,
// validates the catalog before caching, and serves bounded stale data during
// transient upstream hiccups. Paid task creation still uses FetchFZYVideoMarketplace directly.
func (c *fzyMarketplaceCatalogCache) fetch(ctx context.Context, client *http.Client, marketplaceURL, apiKey string) ([]byte, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, errors.New("provider API key is missing")
	}
	key := fzyMarketplaceCacheKey(marketplaceURL, apiKey)
	stale, age, hasCached := c.get(key)
	if hasCached && age < c.freshTTL {
		return stale, nil
	}
	// Detach from caller cancellation so a short client timeout (e.g. 5s probe)
	// does not abort a shared upstream refresh needed by concurrent callers.
	resCh := c.flight.DoChan(key, func() (any, error) {
		fetchCtx, cancel := context.WithTimeout(context.Background(), fzyMarketplaceFetchTimeout)
		defer cancel()
		payload, err := FetchFZYVideoMarketplace(fetchCtx, client, marketplaceURL, apiKey)
		if err != nil {
			return nil, err
		}
		if _, err := ParseFZYVideoCatalogBundle(payload, ""); err != nil {
			return nil, err
		}
		c.put(key, payload)
		return payload, nil
	})
	select {
	case res := <-resCh:
		if res.Err == nil {
			if payload, ok := res.Val.([]byte); ok {
				return append([]byte(nil), payload...), nil
			}
		}
		if hasCached && age < c.staleTTL {
			return stale, nil
		}
		return nil, res.Err
	case <-ctx.Done():
		if hasCached && age < c.staleTTL {
			return stale, nil
		}
		return nil, classifyFZYMarketplaceRequestError(ctx, ctx.Err())
	}
}

func classifyFZYMarketplaceRequestError(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled) {
		return errors.New("provider marketplace request canceled")
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return errors.New("provider marketplace request timed out")
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		if dnsErr.IsTimeout {
			return errors.New("provider marketplace DNS lookup timed out")
		}
		return errors.New("provider marketplace DNS lookup failed")
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return errors.New("provider marketplace network timeout")
	}
	return errors.New("provider marketplace request failed")
}

func FetchFZYVideoMarketplace(ctx context.Context, client *http.Client, marketplaceURL, apiKey string) ([]byte, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, errors.New("provider API key is missing")
	}
	if client == nil {
		client = fzyMarketplaceHTTPClient
	}
	if marketplaceURL == "" {
		marketplaceURL = fzyMarketplaceURL
	}
	u, err := url.Parse(marketplaceURL)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" {
		return nil, errors.New("provider marketplace URL is invalid")
	}
	query := u.Query()
	query.Set("apiKey", apiKey)
	u.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("provider marketplace request could not be created")
	}
	resp, err := client.Do(req)
	// URL errors may include the API key query. Never wrap them.
	if err != nil {
		return nil, classifyFZYMarketplaceRequestError(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("provider marketplace returned HTTP %d", resp.StatusCode)
	}
	payload, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if err != nil || len(payload) > 2<<20 {
		return nil, errors.New("provider marketplace response could not be read")
	}
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/html") || !gjson.ValidBytes(payload) {
		return nil, errors.New("provider marketplace returned non-JSON response")
	}
	return payload, nil
}
func FetchFZYVideoPriceSnapshot(ctx context.Context, client *http.Client, marketplaceURL, apiKey, model string, requestBody []byte) (FZYVideoPriceSnapshot, error) {
	payload, err := FetchFZYVideoMarketplace(ctx, client, marketplaceURL, apiKey)
	if err != nil {
		return FZYVideoPriceSnapshot{}, err
	}
	return ParseFZYVideoPriceSnapshot(payload, model, requestBody)
}
func (s *OpenAIGatewayService) FZYVideoCatalog(ctx context.Context, account *Account, model string) (map[string]any, error) {
	if !IsFZYPricedVideoAccount(account, model) {
		return nil, ErrFZYVideoBillingUnavailable
	}
	credential, err := resolveCredentialAccount(ctx, s.accountRepo, account)
	if err != nil {
		return nil, err
	}
	payload, err := defaultFZYMarketplaceCatalogCache.fetch(ctx, nil, "", credential.GetCredential("api_key"))
	if err != nil {
		return nil, err
	}
	return ParseFZYVideoCatalogBundle(payload, model)
}
func ParseFZYVideoCatalogBundle(payload []byte, selectedModel string) (map[string]any, error) {
	if err := fzyValidateMarketplaceEnvelope(payload); err != nil {
		return nil, err
	}
	available := []string{}
	models := []map[string]any{}
	result := map[string]any{"source": fzyPricingSource, "provider": "scenario-video", "fetched_at": time.Now().UTC().Format(time.RFC3339)}
	for _, model := range []string{"doubao-seedance-1.5-pro", "doubao-seedance-2.0", "doubao-seedance-2.0-fast", "doubao-seedance-2.0-mini", "doubao-seedance-2.5", "doubao-seedance-2.5-flash", "doubao-seedance-2.6", "doubao-seedance-2.6-flash", "kling-v3", "kling-v3-omni", "MiniMax-H3", "tencent-mps-superres"} {
		catalog, err := ParseFZYVideoCatalog(payload, model)
		if err != nil {
			continue
		}
		available = append(available, model)
		models = append(models, catalog)
		if model == selectedModel {
			for k, v := range catalog {
				result[k] = v
			}
		}
	}
	if len(models) == 0 {
		return nil, errors.New("provider has no supported video tariffs")
	}
	result["available_models"], result["models"] = available, models
	return result, nil
}

func fzySceneFrameRate(scene fzyMarketplaceScenario) int {
	for _, fps := range []int{30, 60, 120} {
		if strings.HasSuffix(scene.SceneCode, "-"+strconv.Itoa(fps)+"fps") {
			return fps
		}
	}
	return 0
}
func fzyRequestFrameRate(body []byte) int {
	fps := gjson.GetBytes(body, "frameRate")
	if !fps.Exists() {
		fps = gjson.GetBytes(body, "frame_rate")
	}
	return int(fps.Int())
}
func fzyRequestImageCount(body []byte) int {
	count := 0
	for _, item := range gjson.GetBytes(body, "content").Array() {
		if item.Get("type").String() == "image_url" {
			count++
		}
	}
	if count > 0 {
		return count
	}
	for _, field := range []string{"start_image_url", "end_image_url"} {
		if strings.TrimSpace(gjson.GetBytes(body, field).String()) != "" {
			count++
		}
	}
	for _, item := range gjson.GetBytes(body, "reference_images").Array() {
		v := strings.ToLower(strings.TrimSpace(item.String()))
		if !strings.HasPrefix(v, "video:") && !strings.HasPrefix(v, "audio:") {
			count++
		}
	}
	value := gjson.GetBytes(body, "input_image_count")
	if !value.Exists() {
		value = gjson.GetBytes(body, "inputImageCount")
	}
	if value := int(value.Int()); value > count {
		count = value
	}
	return count
}
