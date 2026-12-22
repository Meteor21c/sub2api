import { flushPromises, mount } from '@vue/test-utils'
import { reactive } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { MonitorCardsResponse, MonitorCardMetrics } from '@/api/channelMonitorV2'
import { cardHistory, cardMultiplier, cardPercent, cardTime, coveredIntervals } from '@/features/channel-monitor-v2/monitorCards'
import ChannelStatusCardsView from '../ChannelStatusCardsView.vue'

const api = vi.hoisted(() => ({ getCards: vi.fn(), admin: false, replace: vi.fn() }))
const route = reactive({ query: { range: '90m' } })
vi.mock('@/api/channelMonitorV2', () => ({ getCards: api.getCards }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ isAdmin: api.admin }) }))
vi.mock('vue-router', () => ({ useRoute: () => route, useRouter: () => ({ replace: api.replace }) }))
vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string, opts?: { value: string }) => key + (opts?.value ?? '') }),
}))

function fixture(name = 'codex_plus'): MonitorCardsResponse {
  const summary: MonitorCardMetrics = {
    state: 'healthy', availability: 0.998, availability_state: 'healthy', ttft_state: 'warning', ttft_p50_ms: 10000, cache_rate: 0,
  }
  return {
    refresh_interval_seconds: 60,
    coverage: {
      requested_start: '2026-12-17T06:40:00Z', requested_end: '2026-12-17T08:10:00Z',
      coverage_start: '2026-12-17T06:45:00Z', data_through: '2026-12-17T08:08:00Z',
      computed_at: '2026-12-17T08:09:00Z', aggregation_lag_seconds: 60, bucket_seconds: 300, coverage_complete: false,
    },
    items: [{
      platform: 'openai', group_id: 12, group_name: name, rate_multiplier: 0.13, summary,
      buckets: [
        { ...summary, bucket_start: '2026-12-17T06:45:00Z' },
        { ...summary, bucket_start: '2026-12-17T08:05:00Z', state: 'unknown', availability: 0, cache_rate: null },
      ],
    }],
  }
}

function mountPage() {
  return mount(ChannelStatusCardsView, { global: { stubs: { RouterLink: true } } })
}
beforeEach(() => {
  vi.useFakeTimers()
  route.query = { range: '90m' }
  api.admin = false
  api.getCards.mockReset().mockResolvedValue(fixture())
  api.replace.mockReset().mockImplementation(({ query }) => { route.query = query })
})
afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
})

describe('channel status cards', () => {
  it('shows rates and summaries without diagnostic tabs; keeps sparse/no-traffic and small-sample slots distinct', async () => {
    const page = mountPage()
    await flushPromises()
    expect(api.getCards).toHaveBeenCalledTimes(1)
    expect(api.getCards).toHaveBeenCalledWith('90m', false, expect.any(AbortSignal))
    expect(page.text()).toContain('Codex Plus')
    for (const label of ['99.8%', '10.0s', '0.0%', '0.13×']) expect(page.text()).toContain(label)
    expect(page.find('router-link-stub').exists()).toBe(false)
    expect(page.find('[role="tab"]').exists()).toBe(false)
    const slots = page.findAll('.segment')
    expect(slots).toHaveLength(17)
    expect(slots[0].attributes('data-state')).toBe('healthy')
    expect(slots[1].attributes('data-state')).toBe('empty')
    expect(slots[16].attributes('data-state')).toBe('unknown')
    await slots[16].trigger('click')
    expect(page.get('[role="tooltip"]').text()).toContain('16:05 – 16:08')
    expect(page.get('[role="tooltip"]').text()).toContain('0.0%')
    await slots[16].trigger('keydown', { key: 'Escape' })
    expect(page.find('[role="tooltip"]').exists()).toBe(false)
    page.unmount()
  })

  it('uses server bands and does not paint a low-sample 100% result green', async () => {
    const response = fixture()
    const row = response.items[0]
    row.summary = { ...row.summary, availability: 1, availability_state: 'unknown', state: 'unknown' }
    response.items.push({ ...row, group_id: 14, summary: { ...row.summary, availability: 0.98, availability_state: 'warning', state: 'warning' } })
    api.getCards.mockResolvedValueOnce(response)
    const page = mountPage()
    await flushPromises()
    const cards = page.findAll('.channel-card')
    expect(cards[0].get('dd').text()).toBe('100.0%')
    expect(cards[0].get('dd').classes()).not.toContain('good')
    expect(cards[1].get('dd').classes()).toContain('watch')
    page.unmount()
  })

  it('distinguishes a bucket of excluded requests from no traffic', async () => {
    const response = fixture()
    const row = response.items[0]
    row.summary = {
      state: 'no_eligible_samples', availability: null, availability_state: 'unknown',
      ttft_p50_ms: null, ttft_state: 'unknown', cache_rate: null,
    }
    row.buckets = [{ ...row.summary, bucket_start: '2026-12-17T06:45:00Z' }]
    api.getCards.mockResolvedValueOnce(response)
    const page = mountPage()
    await flushPromises()
    const card = page.get('.channel-card')
    expect(card.get('.status-pill').text()).toContain('channelMonitorV2.cards.states.no_eligible_samples')
    expect(card.get('dd').text()).toBe('—')
    const slots = card.findAll('.segment')
    expect(slots[0].attributes('data-state')).toBe('no_eligible_samples')
    expect(slots[1].attributes('data-state')).toBe('empty')
    await slots[0].trigger('click')
    expect(card.get('[role="tooltip"]').text()).toContain('channelMonitorV2.cards.states.no_eligible_samples')
    expect(card.text()).not.toContain('100.0%')
    page.unmount()
  })

  it('loads a single role-scoped feed and cancels old range results and timers', async () => {
    api.admin = true
    let finish!: (response: MonitorCardsResponse) => void
    api.getCards.mockImplementationOnce(() => new Promise<MonitorCardsResponse>(resolve => { finish = resolve }))
    const page = mountPage()
    expect(api.getCards.mock.calls[0][1]).toBe(true)
    expect(page.get('router-link-stub').exists()).toBe(true)
    await page.get('[role="group"] button:nth-child(2)').trigger('click')
    await flushPromises()
    expect(api.getCards.mock.calls[0][2].aborted).toBe(true)
    expect(api.getCards.mock.calls[1][0]).toBe('24h')
    finish(fixture('expired'))
    await flushPromises()
    expect(page.text()).not.toContain('expired')
    expect(page.text()).toContain('Codex Plus')
    await vi.advanceTimersByTimeAsync(60000)
    expect(api.getCards).toHaveBeenCalledTimes(3)
    page.unmount()
    await vi.advanceTimersByTimeAsync(120000)
    expect(api.getCards).toHaveBeenCalledTimes(3)
  })

  it('skips polling when the page is hidden and resumes once when visible', async () => {
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    const page = mountPage()
    await flushPromises()
    hidden.mockReturnValue(true)
    await vi.advanceTimersByTimeAsync(125000)
    expect(api.getCards).toHaveBeenCalledTimes(1)
    hidden.mockReturnValue(false)
    document.dispatchEvent(new Event('visibilitychange'))
    document.dispatchEvent(new Event('visibilitychange'))
    await flushPromises()
    expect(api.getCards).toHaveBeenCalledTimes(2)
    page.unmount()
    await vi.advanceTimersByTimeAsync(125000)
    document.dispatchEvent(new Event('visibilitychange'))
    expect(api.getCards).toHaveBeenCalledTimes(2)
  })

  it('preserves the previous valid snapshot only on a same-range refresh failure and allows retry', async () => {
    const page = mountPage()
    await flushPromises()
    api.getCards.mockRejectedValueOnce(new Error('unavailable'))
    await vi.advanceTimersByTimeAsync(60000)
    expect(page.get('[role=alert]').text()).toContain('cards.stale')
    expect(page.text()).toContain('Codex Plus')
    api.getCards.mockResolvedValueOnce({ ...fixture(), items: [] })
    await page.get('[role=alert] button').trigger('click')
    await flushPromises()
    expect(page.find('[role=alert]').exists()).toBe(false)
    expect(page.text()).toContain('cards.noGroups')
    expect(page.text()).not.toContain('Codex Plus')
    page.unmount()
  })

  it('uses the actual data watermark and never renders future, uncovered or invalid slots', () => {
    const { coverage, items } = fixture()
    const slots = coveredIntervals(coverage)
    expect(cardTime(slots[0].start, '90m')).toBe('14:45')
    expect(cardTime(slots.at(-1)!.end, '90m')).toBe('16:08')
    expect(cardHistory(slots, items[0]).filter(s => s.point)).toHaveLength(2)
    expect(coveredIntervals({ ...coverage, bucket_seconds: 0 })).toEqual([])
    expect(coveredIntervals({ ...coverage, data_through: coverage.requested_start })).toEqual([])
    expect(cardMultiplier(0)).toBe('0×')
    expect(cardMultiplier(null)).toBe('—')
    expect(cardPercent(null)).toBe('—')
    expect(cardPercent(0.99999)).toBe('>99.9%')
    expect(cardPercent(1)).toBe('100.0%')
  })
})
