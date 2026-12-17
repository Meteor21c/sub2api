import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import UnpricedModelsWarning from '../UnpricedModelsWarning.vue'
import channelsAPI from '@/api/admin/channels'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params ? `${key}:${JSON.stringify(params)}` : key
  })
}))

vi.mock('@/api/admin/channels', () => ({
  default: {
    checkModelsPricing: vi.fn()
  }
}))

describe('UnpricedModelsWarning', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.mocked(channelsAPI.checkModelsPricing).mockReset()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('shows warning banner for unpriced whitelist models and emits unpriced list', async () => {
    vi.mocked(channelsAPI.checkModelsPricing).mockResolvedValue({
      results: [
        { model: 'minimax-m4', priced: true, source: 'channel', billing_mode: 'token' },
        { model: 'minimax-m9-new', priced: false, missing_group_ids: [64], missing_groups: ['Minimax'] }
      ],
      unpriced_models: ['minimax-m9-new']
    })

    const wrapper = mount(UnpricedModelsWarning, {
      props: {
        models: ['minimax-m4', 'minimax-m9-new'],
        groupIds: [64],
        platform: 'minimax'
      }
    })

    vi.advanceTimersByTime(300)
    await flushPromises()

    expect(channelsAPI.checkModelsPricing).toHaveBeenCalledWith({
      models: ['minimax-m4', 'minimax-m9-new'],
      group_ids: [64],
      platform: 'minimax'
    })
    const alert = wrapper.find('[data-testid="unpriced-models-warning"]')
    expect(alert.exists()).toBe(true)
    expect(alert.text()).toContain('minimax-m9-new')
    expect(alert.text()).toContain('Minimax')
    expect(alert.text()).not.toContain('minimax-m4')
    expect(wrapper.emitted('update:unpricedModels')?.at(-1)).toEqual([['minimax-m9-new']])
  })

  it('does not warn on model mapping when either alias or target is priced', async () => {
    vi.mocked(channelsAPI.checkModelsPricing).mockResolvedValue({
      results: [
        { model: 'my-alias', priced: false },
        { model: 'gpt-5.4', priced: true, source: 'litellm' },
        { model: 'unpriced-a', priced: false },
        { model: 'unpriced-b', priced: false }
      ],
      unpriced_models: ['my-alias', 'unpriced-a', 'unpriced-b']
    })

    const wrapper = mount(UnpricedModelsWarning, {
      props: {
        modelMappings: [
          { from: 'my-alias', to: 'gpt-5.4' },
          { from: 'unpriced-a', to: 'unpriced-b' }
        ],
        platform: 'openai'
      }
    })

    vi.advanceTimersByTime(300)
    await flushPromises()

    const tags = wrapper.findAll('[data-testid="unpriced-model-tag"]').map((el) => el.text())
    expect(tags).toEqual(['unpriced-a → unpriced-b'])
  })

  it('suppresses warnings for models covered by locallyPricedModels', async () => {
    const wrapper = mount(UnpricedModelsWarning, {
      props: {
        models: ['minimax-m9-new'],
        locallyPricedModels: ['minimax-m9-new'],
        platform: 'minimax'
      }
    })

    vi.advanceTimersByTime(300)
    await flushPromises()

    expect(channelsAPI.checkModelsPricing).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="unpriced-models-warning"]').exists()).toBe(false)
  })
})
