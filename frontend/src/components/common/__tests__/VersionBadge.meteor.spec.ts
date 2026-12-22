import { enableAutoUnmount, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import VersionBadge from '../VersionBadge.vue'

const { store } = vi.hoisted(() => ({
  store: {
    currentVersion: '0.2.30',
    latestVersion: '',
    hasUpdate: false,
    buildType: 'release',
    releaseInfo: undefined as { html_url: string } | undefined,
    releaseChannel: {
      distribution: 'meteor',
      meteor_release_status: 'unpublished',
      upstream_latest_version: '0.2.32'
    },
    fetchVersion: vi.fn()
  }
}))

vi.mock('@/stores', () => ({
  useAuthStore: () => ({ isAdmin: true }),
  useAppStore: () => store
}))
vi.mock('vue-i18n', async (importOriginal) => ({
  ...await importOriginal<typeof import('vue-i18n')>(),
  useI18n: () => ({ t: (key: string) => key })
}))
vi.mock('@/api/admin/system', () => ({
  performUpdate: vi.fn(),
  restartService: vi.fn(),
  getRollbackVersions: vi.fn(),
  rollback: vi.fn()
}))
vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({ copied: false, copyToClipboard: vi.fn() })
}))

enableAutoUnmount(afterEach)

describe('Meteor version badge', () => {
  beforeEach(() => {
    store.currentVersion = '0.2.30'
    store.latestVersion = ''
    store.hasUpdate = false
    store.releaseInfo = undefined
    store.releaseChannel.meteor_release_status = 'unpublished'
  })

  it('lists the upstream version without presenting it as a Meteor update', async () => {
    const wrapper = mount(VersionBadge)
    await wrapper.get('button').trigger('click')
    expect(wrapper.get('dl').text()).toContain('version.meteorInstalled')
    expect(wrapper.get('dl').text()).toContain('v0.2.30')
    expect(wrapper.get('dl').text()).toContain('version.meteorUnpublished')
    expect(wrapper.get('dl').text()).toContain('version.upstreamLatest')
    expect(wrapper.get('dl').text()).toContain('v0.2.32')
    expect(wrapper.get('a').attributes('href')).toBe('https://github.com/Meteor21c/sub2api/releases')
    expect(wrapper.text()).not.toContain('version.updateNow')
    expect(wrapper.text()).not.toContain('version.rollback')
  })

  it('links the published Meteor release while keeping image-managed updates', async () => {
    store.latestVersion = '0.2.31'
    store.hasUpdate = true
    store.releaseInfo = { html_url: 'https://github.com/Meteor21c/sub2api/releases/tag/meteor-v0.2.31' }
    store.releaseChannel.meteor_release_status = 'published'
    const wrapper = mount(VersionBadge)
    await wrapper.get('button').trigger('click')
    expect(wrapper.get('dl').text()).toContain('v0.2.31')
    expect(wrapper.get('dl').text()).toContain('v0.2.32')
    expect(wrapper.get('a').attributes('href')).toBe(store.releaseInfo.html_url)
    expect(wrapper.text()).toContain('version.meteorImageManaged')
    expect(wrapper.text()).not.toContain('version.updateNow')
    expect(wrapper.text()).not.toContain('version.rollback')
  })

  it('offers installed release notes when the fork has no published release', async () => {
    store.currentVersion = '0.2.31'
    const wrapper = mount(VersionBadge)
    await wrapper.get('button').trigger('click')
    const notes = wrapper.get('details')
    expect(notes.get('summary').text()).toBe('version.meteorInstalledNotes')
    expect(notes.get('ul').text()).toContain('version.meteor031Availability')
  })
})
