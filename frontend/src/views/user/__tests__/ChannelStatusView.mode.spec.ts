import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import ChannelStatusView from '../ChannelStatusView.vue'

const state = vi.hoisted(() => ({
  v1: false,
  admin: false,
  query: {} as Record<string, string>,
}))
vi.mock('@/utils/featureFlags', () => ({ isChannelMonitorV1Mode: () => state.v1 }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ isAdmin: state.admin, user: { id: 42 } }) }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('vue-router', () => ({
  useRoute: () => ({ query: state.query }),
  RouterLink: {
    props: ['to', 'custom'],
    template: '<slot :href="to.path" :navigate="() => {}" />',
  },
}))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<main><slot /></main>' } }))
vi.mock('../ModelTestsView.vue', () => ({
  __esModule: true,
  default: { props: { embedded: Boolean }, template: '<div v-if="embedded" data-testid="tests" />' },
}))
vi.mock('../ChannelStatusV1View.vue', () => ({ __esModule: true, default: { template: '<div data-testid="v1" />' } }))
vi.mock('../ChannelStatusV2View.vue', () => ({ __esModule: true, default: { template: '<div data-testid="details" />' } }))
vi.mock('../ChannelStatusCardsView.vue', () => ({ default: { template: '<div data-testid="cards" />' } }))

describe('ChannelStatusView mode switch', () => {
  beforeEach(() => {
    state.v1 = false
    state.admin = false
    state.query = {}
  })

  it('uses cards by default for both roles', () => {
    for (const admin of [false, true]) {
      state.admin = admin
      const wrapper = mount(ChannelStatusView)
      expect(wrapper.get('[data-testid]').attributes('data-testid')).toBe('cards')
      wrapper.unmount()
    }
  })

  it('never mounts diagnostics for an ordinary viewer even with an old or hand-crafted URL', async () => {
    state.query = { view: 'details', tab: 'users', admin: 'true' }
    const wrapper = mount(ChannelStatusView)
    await flushPromises()
    expect(wrapper.get('[data-testid]').attributes('data-testid')).toBe('cards')
    expect(wrapper.find('[data-testid="details"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it.each([false, true])('shares a single three-way switch for scheduled and personal tests in both modes (v1=%s)', async v1 => {
    state.v1 = v1
    for (const tab of ['automatic', 'mine']) {
      state.query = { view: 'tests', tab, range: '24h' }
      const wrapper = mount(ChannelStatusView)
      await vi.dynamicImportSettled()
      await flushPromises()
      expect(wrapper.findAll('main')).toHaveLength(1)
      expect(wrapper.get('[data-testid]').attributes('data-testid')).toBe('tests')
      expect(wrapper.findAll('nav a')).toHaveLength(3)
      expect(wrapper.get('nav a[aria-current=page]').text()).toBe(tab === 'mine' ? 'modelTests.mine' : 'modelTests.title')
      expect(wrapper.find('[data-testid="details"]').exists()).toBe(false)
      wrapper.unmount()
    }
  })

  it('preserves detailed analysis for administrators', async () => {
    state.admin = true
    state.query = { view: 'details', tab: 'errors' }
    const wrapper = mount(ChannelStatusView)
    await vi.dynamicImportSettled()
    await flushPromises()
    expect(wrapper.get('[data-testid]').attributes('data-testid')).toBe('details')
    wrapper.unmount()
  })

  it('continues to render the independent V1 monitor when selected', async () => {
    state.admin = true
    state.v1 = true
    state.query = { view: 'details' }
    const wrapper = mount(ChannelStatusView)
    await vi.dynamicImportSettled()
    await flushPromises()
    expect(wrapper.get('[data-testid]').attributes('data-testid')).toBe('v1')
    wrapper.unmount()
  })
})
