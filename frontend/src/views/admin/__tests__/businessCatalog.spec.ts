import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import BusinessMonitorView from '../BusinessMonitorView.vue'
import BusinessCatalogPanel from '../BusinessCatalogPanel.vue'

const api = vi.hoisted(() => ({ getCatalog: vi.fn(), syncCatalog: vi.fn(), probeCatalog: vi.fn(), getReport: vi.fn(), getBalances: vi.fn() }))
vi.mock('@/api/admin/businessMonitor', () => ({ businessMonitorAPI: api }))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<main><slot /></main>' } }))
vi.mock('@/components/common/BaseDialog.vue', () => ({ default: { template: '<aside><slot /><slot name="footer" /></aside>' } }))

const first = {
  id: 11, platform: 'anthropic', name: 'Claude Plus', checked_at: '2026-12-21T09:00:00Z', status: 'ok',
  added: ['claude-fable-5-2'], removed: ['claude-fable-5'], count: 10,
  changes: [{ at: '2026-12-21T08:00:00Z', added: ['claude-haiku-5-5'] }]
}
const second = { id: 12, platform: 'openai', name: 'Codex', checked_at: first.checked_at, status: 'incomplete', count: 2 }
const other = { ...first, id: 13, name: 'Claude Max', changes: [], added: ['claude-opus-5'], removed: [] }
beforeEach(() => {
  vi.resetAllMocks()
  api.getCatalog.mockResolvedValue([first, second, other])
})
afterEach(() => window.history.replaceState({}, '', '/'))

describe('经营监测 · 模型变动', () => {
  it('opens from the direct link without starting a financial refresh', async () => {
    window.history.replaceState({}, '', '/admin/business-monitor#models')
    const wrapper = mount(BusinessMonitorView)
    await flushPromises()
    expect(wrapper.text()).toContain('Claude Plus')
    expect(wrapper.text()).not.toContain('claude-haiku-5-5')
    expect(api.getReport).not.toHaveBeenCalled()
    expect(api.getBalances).not.toHaveBeenCalled()
    const history = wrapper.findAll('button').find(b => b.text().includes('近 7 天变动'))!
    await history.trigger('click')
    expect(wrapper.text()).toContain('上游新增')
    expect(wrapper.text()).toContain('claude-haiku-5-5')
    expect(wrapper.text()).not.toContain('一键同步')
    wrapper.unmount()
  })
  it('confirms exactly one account and clears only the applied diff', async () => {
    api.syncCatalog.mockResolvedValue({ ...first, added: [], removed: [] })
    const wrapper = mount(BusinessCatalogPanel)
    await flushPromises()
    await wrapper.get('[data-account="11"] button').trigger('click')
    expect(wrapper.get('aside').text()).toContain('claude-fable-5-2')
    expect(wrapper.get('aside').text()).toContain('claude-fable-5')
    expect(api.syncCatalog).not.toHaveBeenCalled()
    await wrapper.get('aside button').trigger('click')
    expect(api.syncCatalog).not.toHaveBeenCalled()
    await wrapper.get('[data-account="11"] button').trigger('click')
    await wrapper.get('aside .btn-primary').trigger('click')
    await flushPromises()
    expect(api.syncCatalog).toHaveBeenCalledTimes(1)
    expect(api.syncCatalog).toHaveBeenCalledWith(first)
    expect(wrapper.find('[data-account="11"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('Claude Max')
    wrapper.unmount()
  })
  it('supports search, re-probe and safe handling of incomplete lists', async () => {
    api.probeCatalog.mockResolvedValue({ ...second, status: 'ok' })
    const wrapper = mount(BusinessCatalogPanel)
    await flushPromises()
    await wrapper.get('input').setValue('fable')
    expect(wrapper.text()).not.toContain('Claude Max')
    await wrapper.get('input').setValue('')
    await wrapper.findAll('button').find(b => b.text().includes('探测异常'))!.trigger('click')
    expect(wrapper.text()).toContain('列表不完整')
    expect(wrapper.text()).not.toContain('一键同步')
    await wrapper.get('[data-account="12"] button').trigger('click')
    await flushPromises()
    expect(api.probeCatalog).toHaveBeenCalledWith(12)
    expect(wrapper.text()).toContain('暂无探测异常')
    wrapper.unmount()
  })
  it('reloads rather than retrying when the preview has changed', async () => {
    api.syncCatalog.mockRejectedValue({ message: '模型列表已变化' })
    const wrapper = mount(BusinessCatalogPanel)
    await flushPromises()
    await wrapper.get('[data-account="11"] button').trigger('click')
    await wrapper.get('aside .btn-primary').trigger('click')
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toContain('模型列表已变化')
    expect(api.getCatalog).toHaveBeenCalledTimes(2)
    expect(api.syncCatalog).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })
})
