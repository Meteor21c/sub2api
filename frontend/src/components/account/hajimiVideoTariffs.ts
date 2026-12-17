export const HAJIMI_VIDEO_ORIGIN = 'https://canvas.hajimi.chat'
export const HAJIMI_VIDEO_PRICES_KEY = 'hajimi_video_prices'

export const hajimiVideoModels = [
  'seedance-2.0',
  'seedance-2.0-900',
  'sd 933',
  'TK-seedance-2.0',
  'TK-seedance-2.0-fast',
  'dola-seedance-20-fast-text-video',
  'MiniMax-H3',
  'sd2.5pp'
] as const

export const hajimiPriceFields = ['upstream_per_task', 'sale_per_task', 'official_per_task'] as const
export type HajimiVideoModel = typeof hajimiVideoModels[number]
export type HajimiPriceField = typeof hajimiPriceFields[number]
export type HajimiPriceDraft = Partial<Record<HajimiVideoModel, Partial<Record<HajimiPriceField, string>>>>

type HajimiPriceTable = Partial<Record<HajimiVideoModel, {
  upstream_per_task: number
  sale_per_task: number
  official_per_task?: number
}>>

export function isHajimiVideoBaseUrl(value: string): boolean {
  return /^https:\/\/canvas\.hajimi\.chat(?:\/v1)?\/?$/.test(value.trim())
}

export function readHajimiVideoPrices(extra?: Record<string, unknown>): HajimiPriceDraft {
  const table = extra?.[HAJIMI_VIDEO_PRICES_KEY] as Record<string, Record<string, unknown>> | undefined
  const draft: HajimiPriceDraft = {}
  for (const model of hajimiVideoModels) {
    const tariff = table?.[model]
    if (!tariff) continue
    const row: Partial<Record<HajimiPriceField, string>> = {}
    for (const field of hajimiPriceFields) {
      if (typeof tariff[field] === 'number' || typeof tariff[field] === 'string') {
        row[field] = String(tariff[field])
      }
    }
    draft[model] = row
  }
  return draft
}

export function buildHajimiVideoPrices(draft: HajimiPriceDraft): HajimiPriceTable | null {
  const table: HajimiPriceTable = {}
  for (const model of hajimiVideoModels) {
    const row = draft[model]
    if (!row) continue
    const upstream = row.upstream_per_task?.trim() ?? ''
    const sale = row.sale_per_task?.trim() ?? ''
    const official = row.official_per_task?.trim() ?? ''
    if (!upstream && !sale && !official) continue

    const upstreamPrice = Number(upstream)
    const salePrice = Number(sale)
    const officialPrice = Number(official)
    if (!validPrice(upstreamPrice) || !validPrice(salePrice) || (official && !validPrice(officialPrice))) {
      return null
    }
    table[model] = {
      upstream_per_task: upstreamPrice,
      sale_per_task: salePrice,
      ...(official ? { official_per_task: officialPrice } : {})
    }
  }
  return table
}

function validPrice(price: number): boolean {
  return Number.isFinite(price) && price >= 0.00000001 && price <= 1_000_000 && Number(price.toFixed(8)) === price
}
