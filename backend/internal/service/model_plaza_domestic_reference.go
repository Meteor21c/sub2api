package service

import "strings"

// plazaDomesticOfficialPrice reports published mainland API list prices.
// It is an independent reference and does not participate in charging.
func plazaDomesticOfficialPrice(model string) (*PlazaOfficialPricing, bool) {
	name := strings.ToLower(strings.TrimSpace(model))
	if _, tail, ok := strings.Cut(name, "/"); ok {
		name = tail
	}
	if isDeepseekFlash41Snapshot(name) {
		name = deepseekFlash41
	}
	const perMillion = 1_000_000.0
	rates := func(input, output, read float64) *PlazaOfficialPricing {
		input /= perMillion
		output /= perMillion
		read /= perMillion
		return &PlazaOfficialPricing{Currency: "CNY", InputPrice: &input, OutputPrice: &output, CacheReadPrice: &read}
	}
	kimi := func(input, output, read float64) *PlazaOfficialPricing {
		p := rates(input, output, read)
		hour := 2 * *p.InputPrice
		p.CacheWritePrice = p.InputPrice
		p.CacheWrite1hPrice = &hour
		return p
	}
	switch name {
	// Use the mainland official peak tariff as Meteor’s fixed reference.
	// https://api-docs.deepseek.com/zh-cn/quick_start/pricing/
	case "deepseek-flash", "deepseek-v4-flash", "deepseek-v4-flash-0731", "deepseek-v4-flash-vision-exp", deepseekFlash41:
		return rates(2, 8, 0.04), true
	case "deepseek-v4-pro", "deepseek-v4-pro-0813":
		return rates(9, 27, 0.30), true
	// https://docs.bigmodel.cn/cn/guide/start/pricing
	case "glm-5.2", "glm-5.3":
		return rates(8, 28, 2), true
	case "glm-5.3-flash":
		return rates(0.8, 2.8, 0.23), true
	// https://platform.kimi.com/docs/pricing/chat
	case "kimi-k3":
		return kimi(20, 100, 2), true
	case "kimi-k3.1-pro":
		return kimi(13, 68, 1.3), true
	// https://platform.minimax.cn/docs/pricing/overview
	case "minimax-m4":
		return rates(5, 20, 0.3), true
	case "minimax-m3.1-flash":
		return rates(1, 4, 0.1), true
	// https://platform.stepfun.com/docs/zh/guides/pricing/details
	case "step-5-preview":
		return rates(7, 20, 0.7), true
	// Existing relay aliases without an official mainland tariff of their own.
	case "deepseek-v4.1-flash256k", "kimi-k3-1":
		return nil, true
	}
	return nil, false
}
