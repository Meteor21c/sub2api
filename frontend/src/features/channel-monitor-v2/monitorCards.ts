import type { CardState, MonitorCard, MonitorCardMetrics, MonitorCoverage, MonitorRange } from '@/api/channelMonitorV2'

export const cardRanges = ['90m', '24h', '7d', '30d'] as const
export const cardStates: CardState[] = ['healthy', 'warning', 'critical', 'unknown', 'no_eligible_samples', 'empty']

export function cardRange(value: unknown): MonitorRange {
  return cardRanges.find(range => range === value) ?? '90m'
}

export function cardTitle(name: string): string {
  // Keep the original group name in the title attribute for API key lookup.
  return name.replace(/_/g, ' ')
    .replace(/^codex\b/i, 'Codex').replace(/^claude\b/i, 'Claude')
    .replace(/\bplus\b/i, 'Plus').replace(/\bpro\b/i, 'Pro').replace(/\s*kiro$/i, ' Kiro')
}

export function groupCards(items: MonitorCard[]) {
  const byPlatform = new Map<string, MonitorCard[]>()
  for (const card of items) {
    const list = byPlatform.get(card.platform) ?? []
    list.push(card)
    byPlatform.set(card.platform, list)
  }
  return Array.from(byPlatform, ([platform, cards]) => ({ platform, cards }))
}

export interface CardInterval {
  start: number
  end: number
  bucket: number
}

// V2 stores only buckets with traffic. Never shift sparse records together or
// turn a future bucket / a period before aggregation began into an outage.
export function coveredIntervals(coverage: MonitorCoverage): CardInterval[] {
  const start = Date.parse(coverage.requested_start)
  const step = coverage.bucket_seconds * 1000
  const through = Date.parse(coverage.data_through)
  const end = Math.min(through, coverage.requested_end ? Date.parse(coverage.requested_end) : through)
  const from = Math.max(start, Date.parse(coverage.coverage_start))
  if (![start, step, end, from].every(Number.isFinite) || step <= 0 || end <= from) return []
  const result: CardInterval[] = []
  const first = start + Math.floor((from - start) / step) * step
  for (let bucket = first; bucket < end && result.length < 30; bucket += step) {
    result.push({ bucket, start: Math.max(from, bucket), end: Math.min(bucket + step, end) })
  }
  return result
}

export function cardHistory(intervals: CardInterval[], card: MonitorCard) {
  const points = new Map(card.buckets.map(b => [Date.parse(b.bucket_start), b]))
  return intervals.map(interval => ({
    ...interval,
    point: points.get(interval.bucket),
    state: points.get(interval.bucket)?.state ?? 'empty',
  }))
}

export function cardPercent(value: number | null): string {
  if (value == null || !Number.isFinite(value)) return '—'
  // Keep rare failures visible even when one-decimal rounding would show 100%.
  if (value > 0 && value < 0.0005) return '<0.1%'
  if (value < 1 && value > 0.9995) return '>99.9%'
  return (value * 100).toFixed(1) + '%'
}

export function cardLatency(ms: number | null): string {
  if (ms == null || !Number.isFinite(ms)) return '—'
  return ms >= 1000 ? (ms / 1000).toFixed(1) + 's' : Math.round(ms) + 'ms'
}

export function cardMultiplier(value: number | null): string {
  if (value == null || !Number.isFinite(value)) return '—'
  return Intl.NumberFormat('en-US', { maximumFractionDigits: 8, useGrouping: false }).format(value) + '×'
}

export function displayMetrics(value: MonitorCardMetrics) {
  return {
    availability: cardPercent(value.availability),
    latency: cardLatency(value.ttft_p50_ms),
    cache: cardPercent(value.cache_rate),
  }
}

// Use one time zone for short windows and daily boundaries, independently
// of the device time zone. The page labels this explicitly.
const clock = new Intl.DateTimeFormat('en-GB', { timeZone: 'Asia/Shanghai', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
const day = new Intl.DateTimeFormat('en-US', { timeZone: 'Asia/Shanghai', month: '2-digit', day: '2-digit' })

export function cardTime(time: number, range?: MonitorRange): string {
  if (!Number.isFinite(time)) return '—'
  if (range === '90m') return clock.format(time)
  if (range === '30d') return day.format(time)
  return day.format(time) + ' ' + clock.format(time)
}
