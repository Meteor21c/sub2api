import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const app = vi.hoisted(() => ({
  siteName: 'Meteor',
  backendModeEnabled: false,
  publicSettingsLoaded: false,
  cachedPublicSettings: null as null | Record<string, boolean>,
  fetchPublicSettings: vi.fn(),
}))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ checkAuth: vi.fn(), isAuthenticated: true, isAdmin: false, isSimpleMode: false }) }))
vi.mock('@/stores/app', () => ({ useAppStore: () => app }))
vi.mock('@/stores/adminSettings', () => ({ useAdminSettingsStore: () => ({ customMenuItems: [] }) }))
vi.mock('@/stores/adminCompliance', () => ({ useAdminComplianceStore: () => ({}) }))
vi.mock('@/composables/useNavigationLoading', () => ({
  useNavigationLoadingState: () => ({ startNavigation: vi.fn(), endNavigation: vi.fn() }),
}))
vi.mock('@/composables/useRoutePrefetch', () => ({ useRoutePrefetch: () => ({ triggerPrefetch: vi.fn() }) }))
vi.mock('@/i18n', () => ({ i18n: { global: { t: (key: string) => key === 'nav.recharge' ? '余额充值' : key } } }))
vi.mock('@/views/user/ChannelStatusView.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/views/user/ModelTestsView.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/views/user/PaymentView.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/views/user/DashboardView.vue', () => ({ default: { template: '<div />' } }))

function settings(monitor: boolean) {
  app.cachedPublicSettings = { channel_monitor_enabled: monitor, subscription_enabled: false, payment_enabled: true }
  app.publicSettingsLoaded = true
}

beforeEach(async () => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  const { default: router } = await import('@/router')
  await router.replace('/dashboard')
  app.cachedPublicSettings = null
  app.publicSettingsLoaded = false
  app.fetchPublicSettings.mockReset().mockImplementation(async () => settings(true))
})
afterEach(() => { vi.restoreAllMocks() })

describe('monitor and recharge navigation', () => {
  it.each([
    ['/model-tests', '/monitor?view=tests'],
    ['/model-tests?tab=mine', '/monitor?view=tests&tab=mine'],
    ['/model-tests?tab=manage', '/monitor?view=tests'],
  ])('keeps the old link %s usable without forwarding management tabs', async (path, expected) => {
    const { default: router } = await import('@/router')
    await router.push(path)
    expect(router.currentRoute.value.fullPath).toBe(expected)
    expect(app.fetchPublicSettings).toHaveBeenCalledTimes(1)
  })

  it('resolves a cold start with monitoring disabled to standalone personal tests', async () => {
    app.fetchPublicSettings.mockImplementation(async () => settings(false))
    const { default: router } = await import('@/router')
    await router.push('/monitor?view=tests&tab=mine')
    expect(router.currentRoute.value.fullPath).toBe('/model-tests?tab=mine')
    expect(app.fetchPublicSettings).toHaveBeenCalledTimes(1)
  })

  it('uses the recharge title at first entry and keeps direct subscription links closed', async () => {
    const { default: router } = await import('@/router')
    await router.push('/purchase?tab=subscription')
    expect(document.title).toBe('余额充值 - Meteor')
    await router.push('/subscriptions')
    expect(router.currentRoute.value.path).toBe('/dashboard')
    expect(app.fetchPublicSettings).toHaveBeenCalledTimes(1)
  })
})
