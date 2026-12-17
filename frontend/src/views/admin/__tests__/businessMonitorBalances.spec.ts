import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import BusinessMonitorView from '../BusinessMonitorView.vue'

const mocks = vi.hoisted(() => ({ getReport: vi.fn(), getBalances: vi.fn(), setCreditOverride: vi.fn() }))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<main><slot /></main>' } }))
vi.mock('@/api/admin/businessMonitor', () => ({ businessMonitorAPI: mocks }))

const report = {
  period: 'day', date: '2026-10-28', start: '2026-10-28T00:00:00+08:00', end: '2026-10-29T00:00:00+08:00',
  as_of: '2026-10-28T01:00:00+08:00', finalized: false, coverage_start: null,
  summary: { estimate: { revenue: 0, cost: null, gross_profit: null, covered_requests: 0, uncovered_revenue: 0, uncovered_requests: 0 }, partial: false, revenue: 0, subscription_usage: 0, excluded_media_revenue: 0, excluded_media_requests: 0, expected_cost: 0, gross_profit: 0, balance_cost: null, observed_profit: null, deviation: null, anomaly_count: 0 },
  wallets: [], daily: [], rate_changes: [], credits: []
}

beforeEach(() => {
  mocks.getReport.mockReset().mockResolvedValue(report)
  mocks.getBalances.mockReset()
  mocks.setCreditOverride.mockReset().mockResolvedValue(undefined)
})

describe('owner balance panel', () => {
  it('shows original currencies and keeps true zero distinct from unavailable balance', async () => {
    mocks.getBalances.mockResolvedValue({ generatedAt: '2026-10-28T01:00:00+08:00', accounts: [
      { id: 'zero', name: 'Zero supplier', baseUrl: 'https://zero.example.test', balance: 0, status: 'low', currency: '$', planName: 'wallet', threshold: 10 },
      { id: 'waiting', name: 'Waiting supplier', baseUrl: 'https://waiting.example.test', balance: null, status: 'waiting', currency: '¥', planName: '', threshold: 10 }
    ] })
    const wrapper = mount(BusinessMonitorView)
    await flushPromises()
    expect(wrapper.text()).toContain('仅站点所有者可见')
    expect(wrapper.text()).toContain('Zero supplier')
    expect(wrapper.text()).toContain('$0.00')
    expect(wrapper.text()).toContain('预警线 $10.00')
    expect(wrapper.text()).toContain('等待凭据')
    expect(wrapper.findAll('article').some(card => card.text().includes('Waiting supplier') && card.text().includes('—'))).toBe(true)
    wrapper.unmount()
  })

  it('keeps the historical report usable when fresh balance access fails', async () => {
    mocks.getBalances.mockRejectedValue(new Error('上游余额暂时不可用'))
    const wrapper = mount(BusinessMonitorView)
    await flushPromises()
    expect(wrapper.text()).toContain('上游余额暂时不可用')
    expect(wrapper.text()).toContain('每日经营汇总')
    expect(wrapper.text()).toContain('客户消费额')
    wrapper.unmount()
  })
})


describe('经营概览', () => {
  it('缺少一个小额渠道时仍显示已有成本和毛利，详细核对默认折叠', async () => {
    mocks.getBalances.mockRejectedValue(new Error('余额不可用'))
    mocks.getReport.mockResolvedValue({ ...report, summary: { ...report.summary, revenue: 111.07, expected_cost: null, gross_profit: null, partial: true,
      estimate: { revenue: 111, cost: 78, gross_profit: 33, covered_requests: 100, uncovered_revenue: .07, uncovered_requests: 10 }
    } })
    const wrapper = mount(BusinessMonitorView)
    await flushPromises()
    const cards = wrapper.findAll('section article')
    expect(cards.map(card => card.text()).join(' ')).toContain('¥78.00')
    expect(cards.map(card => card.text()).join(' ')).toContain('¥33.00')
    expect(wrapper.get('[data-testid="estimate-coverage"]').text()).toContain('¥0.07 / 10 次')
    expect(wrapper.get('[data-testid="reconciliation-details"]').attributes('open')).toBeUndefined()
    expect(wrapper.text()).not.toContain('当前区间含余额缺失')
    wrapper.unmount()
  })

  it('刷新今日数据直接读取本站用量，不依赖上游余额采样', async () => {
    mocks.getBalances.mockRejectedValue(new Error('余额不可用'))
    const wrapper = mount(BusinessMonitorView)
    await flushPromises()
    const before = mocks.getBalances.mock.calls.length
    await wrapper.findAll('button').find(button => button.text() === '刷新今日数据')!.trigger('click')
    await flushPromises()
    expect(mocks.getReport).toHaveBeenCalledTimes(2)
    expect(mocks.getBalances).toHaveBeenCalledTimes(before)
    wrapper.unmount()
  })
})


describe('跨日经营报表', () => {
  const yesterday = '2026-10-28'
  const today = '2026-10-29'
  const estimate = { ...report.summary.estimate, revenue: 25, covered_requests: 3, cost: 20, gross_profit: 5 }
  const wallet = { key: 'https://supplier.example.test', base_url: 'https://supplier.example.test', name: '测试渠道', credits: 19.95001234, credit_override: null,
    account_ids: [4], revenue: 25, estimate, balance_cost: 21.23, tolerance: 0.6, deviation: 1.23,
    start_sample_at: '2026-10-28T00:00:48+08:00', last_sample_at: '2026-10-28T23:58:22+08:00', status: 'overspend' }
  const pending = { ...report, pending_day: yesterday, as_of: '2026-10-29T00:00:28+08:00',
    summary: { ...report.summary, revenue: 25, estimate }, daily: [{ date: yesterday, revenue: 25, estimate }], wallets: [wallet] }
  const finalized = { ...pending, finalized: true, pending_day: undefined, as_of: '2026-10-29T00:02:21+08:00' }
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['setTimeout','clearTimeout','Date'] })
    vi.setSystemTime(new Date('2026-10-28T23:59:58+08:00'))
    mocks.getBalances.mockResolvedValue({ generatedAt: report.as_of, accounts: [] })
    mocks.getReport.mockResolvedValue(pending)
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  it('区分后台实测与用户消费，未核价时不显示为零成本', async () => {
    const testCosts = { runs: 3, manual_runs: 1, priced_runs: 2, estimated_cost: 0.125 }
    mocks.getReport.mockResolvedValueOnce({ ...finalized,
      summary: { ...finalized.summary, test_costs: testCosts },
      wallets: [{ ...wallet, test_costs: testCosts }],
      daily: [{ ...finalized.daily[0], test_costs: testCosts }]
    })
    const wrapper = mount(BusinessMonitorView)
    await flushPromises()
    const text = wrapper.get('[data-testid=test-costs]').text()
    expect(text).toContain('后台实测 3 次')
    expect(text).toContain('定时 2 次 · 手动 1 次')
    expect(text).toContain('已计入成本 ¥0.125')
    expect(text).toContain('1 次未核价')
    expect(wrapper.text().match(/含实测 ¥0.125/g)).toHaveLength(2)
    expect(wrapper.findAll('article')[0].text()).toContain('¥25.00')
    expect(wrapper.findAll('article')[1].text()).toContain('¥20.00')
    wrapper.unmount()
    const unpriced = { ...testCosts, priced_runs: 0, estimated_cost: 0 }
    mocks.getReport.mockResolvedValueOnce({ ...finalized, summary: { ...finalized.summary, test_costs: unpriced } })
    const again = mount(BusinessMonitorView)
    await flushPromises()
    expect(again.get('[data-testid=test-costs]').text()).toContain('3 次未核价')
    expect(again.get('[data-testid=test-costs]').text()).not.toContain('¥0')
    again.unmount()
  })

  it('跨零点固定修正日期，日结后自动替换暂估，不重复读取上游余额', async () => {
    mocks.getReport.mockResolvedValueOnce({ ...pending, pending_day: undefined, as_of: '2026-10-28T23:59:58+08:00' })
    const wrapper = mount(BusinessMonitorView)
    await flushPromises()
    await wrapper.findAll('button').find(b => b.text() === '修正金额')!.trigger('click')
    await vi.advanceTimersByTimeAsync(2500)
    await flushPromises()
    expect(wrapper.get('input[type=date]').attributes('max')).toBe(today)
    expect(wrapper.get('[role=dialog]').text()).toContain(yesterday)
    await wrapper.get('input[type=number]').setValue('150')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(mocks.setCreditOverride).toHaveBeenCalledWith(wallet.key, yesterday, 150, '')
    expect(wrapper.get('[data-testid=pending-day]').text()).toContain('日结中')
    expect(wrapper.text()).toContain('¥25.00')
    expect(wrapper.text()).toContain('+¥1.23')
    expect(wrapper.text()).toContain('提醒阈值 ¥0.60')
    expect(wrapper.text()).toContain('23:58')
    mocks.getReport.mockResolvedValue(finalized)
    await vi.advanceTimersByTimeAsync(30000)
    await flushPromises()
    expect(mocks.getReport).toHaveBeenLastCalledWith('day', yesterday)
    expect(wrapper.find('[data-testid=pending-day]').exists()).toBe(false)
    expect(wrapper.text()).toContain('已保存日终结果')
    const n = mocks.getReport.mock.calls.length
    await vi.advanceTimersByTimeAsync(120000)
    expect(mocks.getReport).toHaveBeenCalledTimes(n)
    expect(mocks.getBalances).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('切换日期时忽略旧日结响应，读取失败后不允许修正旧钱包', async () => {
    const wrapper = mount(BusinessMonitorView)
    await flushPromises()
    let finish!: (value: unknown) => void
    mocks.getReport.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    await vi.advanceTimersByTimeAsync(30000)
    mocks.getReport.mockRejectedValueOnce(new Error('报表暂不可用'))
    await wrapper.get('input[type=date]').setValue('2026-10-27')
    await flushPromises()
    finish(finalized)
    await flushPromises()
    expect(wrapper.text()).toContain('报表暂不可用')
    expect(wrapper.text()).not.toContain('修正金额')
    expect(wrapper.text()).not.toContain('测试渠道')
    await vi.advanceTimersByTimeAsync(90000)
    expect(mocks.getReport).toHaveBeenCalledTimes(3)
    wrapper.unmount()
  })

  it('日结刷新次数有限，离开页面后取消计时', async () => {
    const wrapper = mount(BusinessMonitorView)
    await flushPromises()
    await vi.advanceTimersByTimeAsync(360000)
    expect(mocks.getReport).toHaveBeenCalledTimes(11)
    expect(wrapper.get('[data-testid=pending-day]').text()).toContain('请稍后点击')
    await wrapper.findAll('button').find(b => b.text() === '查看报表')!.trigger('click')
    await flushPromises()
    wrapper.unmount()
    await vi.advanceTimersByTimeAsync(60000)
    expect(mocks.getReport).toHaveBeenCalledTimes(12)
  })

  it('没有历史报表时不把缺失数据写成零消费', async () => {
    mocks.getReport.mockResolvedValue({ ...report, as_of: pending.as_of })
    const wrapper = mount(BusinessMonitorView)
    await flushPromises()
    expect(wrapper.text()).toContain('所选日期暂无日报')
    expect(wrapper.get('section article').text()).not.toContain('¥0.00')
    wrapper.unmount()
  })
})
