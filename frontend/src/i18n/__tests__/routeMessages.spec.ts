import { describe, expect, it } from 'vitest'
import { i18n, loadLocaleMessages } from '@/i18n'

describe.each(['zh', 'en'] as const)('route messages in %s', locale => {
  it('loads the public pages independently and keeps all messages after login', async () => {
    for (const path of ['/', '/home', '/login', '/register', '/forgot-password', '/reset-password']) {
      await loadLocaleMessages(locale, path)
      expect(i18n.global.te('home.login', locale)).toBe(true)
      expect(i18n.global.te('auth.createAccount', locale)).toBe(true)
      expect(i18n.global.te('admin.dashboard.title', locale)).toBe(false)
    }

    // Even the regular dashboard uses shared admin.* labels.
    await loadLocaleMessages(locale, '/dashboard')
    expect(i18n.global.te('admin.users.roles.user', locale)).toBe(true)
    expect(i18n.global.te('admin.dashboard.title', locale)).toBe(true)
    await loadLocaleMessages(locale, '/home')
    expect(i18n.global.te('admin.dashboard.title', locale)).toBe(true)
    expect(i18n.global.te('home.login', locale)).toBe(true)
  })
})
