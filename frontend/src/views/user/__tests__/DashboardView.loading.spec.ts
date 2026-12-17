import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { reactive } from 'vue'
import { i18n, initI18n } from '@/i18n'
import DashboardView from '../DashboardView.vue'

const api = vi.hoisted(() => ({
  getDashboardStats: vi.fn(), getDashboardTrend: vi.fn(), getDashboardModels: vi.fn(), query: vi.fn()
}))
const auth = reactive({ user: { balance: 10 }, refreshUser: vi.fn(), isSimpleMode: false })

vi.mock('@/stores/auth', () => ({ useAuthStore: () => auth }))
vi.mock('@/api/usage', () => ({ usageAPI: api }))
vi.mock('@/api/user', () => ({ getMyPlatformQuotas: async () => ({ platform_quotas: [] }) }))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<main><slot /></main>' } }))
vi.mock('@/components/common/MeteorAgentPromo.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/components/user/dashboard/UserDashboardStats.vue', () => ({
  default: { props: ['balance'], template: '<div data-testid="balance">{{ balance }}</div>' }
}))
vi.mock('@/components/user/dashboard/UserDashboardCharts.vue', () => ({
  default: { emits: ['refresh'], template: '<button @click="$emit(\'refresh\')" />' }
}))
vi.mock('@/components/user/dashboard/UserDashboardRecentUsage.vue', () => ({
  default: { props: ['data'], template: '<div data-testid="recent">{{ data.length }}</div>' }
}))
vi.mock('@/components/user/dashboard/UserDashboardQuickActions.vue', () => ({ default: { template: '<div />' } }))

beforeEach(() => {
  vi.resetAllMocks()
  auth.user.balance = 10
  api.getDashboardStats.mockResolvedValue({ total_requests: 100 })
  api.getDashboardTrend.mockResolvedValue({ trend: [] })
  api.getDashboardModels.mockResolvedValue({ models: [] })
  api.query.mockResolvedValue({ items: Array.from({ length: 8 }, (_, id) => ({ id })) })
})

describe('user dashboard first load', () => {
  it('renders statistics while the profile loads, requests five rows and refreshes on demand', async () => {
    let finish!: () => void
    auth.refreshUser.mockReturnValueOnce(new Promise<void>(resolve => {
      finish = () => { auth.user.balance = 33; resolve() }
    })).mockResolvedValueOnce(undefined)
    await initI18n('/dashboard')
    const wrapper = mount(DashboardView, { global: { plugins: [i18n] } })
    await flushPromises()
    expect(auth.refreshUser).toHaveBeenCalledWith({ reuseStartup: true })
    expect(api.getDashboardStats).toHaveBeenCalledTimes(1)
    expect(api.getDashboardTrend).toHaveBeenCalledTimes(1)
    expect(api.getDashboardModels).toHaveBeenCalledTimes(1)
    expect(api.query).toHaveBeenCalledWith(expect.objectContaining({ page: 1, page_size: 5 }))
    expect(wrapper.get('[data-testid="recent"]').text()).toBe('5')
    expect(wrapper.get('[data-testid="balance"]').text()).toBe('10')
    finish()
    await flushPromises()
    expect(wrapper.get('[data-testid="balance"]').text()).toBe('33')
    await wrapper.get('button').trigger('click')
    expect(auth.refreshUser).toHaveBeenLastCalledWith({ reuseStartup: false })
    expect(api.getDashboardStats).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })
})
