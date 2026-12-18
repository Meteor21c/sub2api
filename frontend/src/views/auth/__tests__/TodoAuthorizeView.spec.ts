import { flushPromises, mount } from '@vue/test-utils'
import { reactive } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import TodoAuthorizeView from '../TodoAuthorizeView.vue'
import { sanitizeRedirectPath } from '@/router/redirect'

const { get, post, assign, route } = vi.hoisted(() => ({
  get: vi.fn(), post: vi.fn(), assign: vi.fn(), route: { current: {} as { fullPath: string; query: Record<string, string> } }
}))
vi.mock('vue-router', () => ({ useRoute: () => route.current }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ user: { id: 5, email: 'tester@example.org' } }) }))
vi.mock('@/api/client', () => ({ apiClient: { get, post } }))
const request = {
  client_id: 'meteor-todo', response_type: 'code', state: 'a'.repeat(43), code_challenge: 'b'.repeat(43),
  code_challenge_method: 'S256', scope: 'todo.chat', redirect_uri: 'https://todo.example.org/api/meteor/connection/callback'
}
const destination = request.redirect_uri + '?state=' + request.state + '&code=' + 'c'.repeat(43)
const original = window.location
let mounted: ReturnType<typeof mount> | undefined
const groups = { data: { existingOnly: true, groups: [{ id: 7, name: '常用' }, { id: 9, name: '学习' }] } }
const choices = { data: { models: ['text-1', 'deepseek-v4.1-flash'], keys: [{ id: 23, name: '个人额度', limits: [] }] } }

async function render() {
  mounted = mount(TodoAuthorizeView)
  await flushPromises()
  return mounted
}
beforeEach(() => {
  get.mockReset()
  post.mockReset()
  assign.mockReset()
  route.current = reactive({ fullPath: '/oauth/todo/authorize?' + new URLSearchParams(request), query: { ...request } })
  Object.defineProperty(window, 'location', { configurable: true, value: { ...original, assign } })
})
afterEach(() => {
  mounted?.unmount()
  Object.defineProperty(window, 'location', { configurable: true, value: original })
})

describe('Calendar authorization', () => {
  it('keeps the encoded calendar destination through login and requires an explicit approval', async () => {
    const path = route.current.fullPath
    const resolve = vi.fn(() => ({ matched: [{ name: 'TodoAuthorize' }], path: '/oauth/todo/authorize' }))
    expect(sanitizeRedirectPath({ resolve } as unknown as Parameters<typeof sanitizeRedirectPath>[0], path)).toBe(path)
    expect(resolve).toHaveBeenCalled()
    post.mockResolvedValueOnce(groups).mockResolvedValueOnce(choices).mockResolvedValueOnce({ data: { redirect_uri: destination } })
    const w = await render()
    expect(w.text()).toContain('个人额度')
    expect(w.text()).toContain('tester@example.org')
    expect(post).toHaveBeenCalledTimes(2)
    expect(get).not.toHaveBeenCalled()
    expect(assign).not.toHaveBeenCalled()
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(post).toHaveBeenLastCalledWith('/user/todo/decision', { ...request, approved: true, group_id: 7, model: 'deepseek-v4.1-flash', key_id: 23 })
    expect(assign).toHaveBeenCalledWith(destination)
  })
  it('on an older gateway intersects the safe picker with allowed groups before reading models', async () => {
    post.mockResolvedValueOnce({ data: { groups: groups.data.groups } })
      .mockResolvedValueOnce({ data: { models: ['study'], keys: [{ id: 43, name: '学习专用' }] } })
      .mockResolvedValueOnce({ data: { redirect_uri: destination } })
    get.mockResolvedValueOnce({ data: [
      { id: 43, name: '学习专用', group_name: '学习' }, { id: 54, name: '隐藏', group_name: '已关闭' }
    ] })
    const w = await render()
    expect(get.mock.calls).toEqual([['/model-tests/keys']])
    expect(post).toHaveBeenCalledTimes(2)
    expect(post).toHaveBeenLastCalledWith('/user/todo/options', { ...request, group_id: 9 })
    expect(w.get('select').findAll('option').map(o => o.text())).toEqual(['学习'])
    expect(w.text()).toContain('学习专用')
    expect(w.text()).not.toMatch(/创建|免费|上限|用量/)
    expect(w.find('progress').exists()).toBe(false)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(post).toHaveBeenLastCalledWith('/user/todo/decision', { ...request, approved: true, group_id: 9, model: 'study', key_id: 43 })
    expect(assign).toHaveBeenCalledWith(destination)
  })
  it('never falls back to opening all groups or reading key material after a legacy picker failure', async () => {
    post.mockResolvedValue({ data: { groups: groups.data.groups } })
    get.mockRejectedValueOnce(new Error()).mockResolvedValueOnce({ data: [] })
    const w = await render()
    expect(w.get('[role="alert"]').text()).toContain('暂时无法读取分组')
    await w.get('button').trigger('click')
    await flushPromises()
    expect(w.text()).toContain('没有找到已绑定可用密钥的分组')
    expect(w.find('select').exists()).toBe(false)
    expect(w.get('button[type="submit"]').attributes('disabled')).toBeDefined()
    expect(post).toHaveBeenCalledTimes(2)
    expect(get.mock.calls).toEqual([['/model-tests/keys'], ['/model-tests/keys']])
    expect(assign).not.toHaveBeenCalled()
  })
  it('never offers to create a key and clears prior choices if a group loses its last key', async () => {
    post.mockResolvedValueOnce(groups).mockResolvedValueOnce(choices)
      .mockResolvedValueOnce({ data: { models: ['study'], keys: [] } })
    const w = await render()
    await w.get('select').setValue('9')
    await flushPromises()
    expect(w.text()).not.toContain('个人额度')
    expect(w.text()).toContain('没有可用密钥')
    expect(w.find('input').exists()).toBe(false)
    expect(w.get('button[type="submit"]').attributes('disabled')).toBeDefined()
    await w.get('form').trigger('submit')
    expect(post).toHaveBeenCalledTimes(3)
    expect(assign).not.toHaveBeenCalled()
  })
  it('selects an existing key automatically and only changes it on request', async () => {
    const keys = [
      { id: 41, name: '受限', restricted: true, limits: [{ period: 'total', limit: 2, used: 0.00001 }] },
      { id: 27, name: '个人', limits: [{ period: '1d', limit: 1, used: 0.125, resetAt: '2026-12-18T16:00:00Z' }] }
    ]
    post.mockResolvedValueOnce(groups).mockResolvedValueOnce({ data: { models: ['group-model'], keys } })
      .mockResolvedValueOnce({ data: { redirect_uri: destination } })
    const w = await render()
    expect(w.findAll('select')).toHaveLength(2)
    expect(w.get('.key-line').text()).toContain('个人')
    expect(w.text()).not.toContain('受限')
    expect(w.text()).toContain('12.5%')
    expect(w.text()).toContain('剩余 $0.875')
    expect(w.get('progress').attributes('aria-label')).toBe('每日上限')
    const optIn = w.get<HTMLInputElement>('input[type="checkbox"]')
    expect(optIn.element.checked).toBe(false)
    await optIn.setValue(true)
    expect(w.get('button[type="submit"]').attributes('disabled')).toBeUndefined()
    await w.get('.key-line button').trigger('click')
    await w.get('[aria-label="选择已有密钥"]').setValue('41')
    expect(optIn.element.checked).toBe(false)
    await optIn.setValue(true)
    expect(w.text()).toContain('IP 限制')
    expect(w.text()).toContain('不自动重置')
    expect(w.text()).toContain('<0.01%')
    expect(w.findAll('select')).toHaveLength(2)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(post).toHaveBeenLastCalledWith('/user/todo/decision', { ...request, approved: true, group_id: 7, model: 'group-model', key_id: 41, share_key_usage: true })
    expect(assign).toHaveBeenCalledWith(destination)
  })
  it('presents only the newest group response and uses its model and key automatically', async () => {
    let resolveOld!: (value: unknown) => void
    post.mockResolvedValueOnce(groups).mockImplementationOnce(() => new Promise(resolve => { resolveOld = resolve }))
      .mockResolvedValueOnce({ data: { models: ['study'], keys: [{ id: 77, name: '现有', limits: [] }] } })
      .mockResolvedValueOnce({ data: { redirect_uri: destination } })
    const w = await render()
    expect(w.get('button[type="submit"]').attributes('disabled')).toBeDefined()
    await w.get('select').setValue('9')
    await flushPromises()
    expect(post).toHaveBeenLastCalledWith('/user/todo/options', { ...request, group_id: 9 })
    resolveOld(choices)
    await flushPromises()
    expect(w.text()).not.toContain('个人额度')
    expect(w.text()).toContain('未设单独的消费上限')
    expect(w.text()).not.toContain('免费')
    expect(w.find('progress').exists()).toBe(false)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(post).toHaveBeenLastCalledWith('/user/todo/decision', { ...request, approved: true, group_id: 9, model: 'study', key_id: 77 })
  })
  it('clears usage consent on group change and never sends it on cancel', async () => {
    const back = request.redirect_uri + '?state=' + request.state + '&error=access_denied'
    post.mockResolvedValueOnce(groups).mockResolvedValueOnce(choices)
      .mockResolvedValueOnce({ data: { models: ['study'], keys: [{ id: 77, name: '学习', limits: [] }] } })
      .mockResolvedValueOnce({ data: { redirect_uri: back } })
    const w = await render()
    await w.get('input[type="checkbox"]').setValue(true)
    await w.get('select').setValue('9')
    await flushPromises()
    const optIn = w.get<HTMLInputElement>('input[type="checkbox"]')
    expect(optIn.element.checked).toBe(false)
    await optIn.setValue(true)
    await w.get('footer button').trigger('click')
    await flushPromises()
    expect(post).toHaveBeenLastCalledWith('/user/todo/decision', { ...request, approved: false })
    expect(assign).toHaveBeenCalledWith(back)
  })
  it('allows retry after a group lookup fails without calling it an expired login', async () => {
    post.mockRejectedValueOnce(new Error()).mockResolvedValueOnce(groups).mockResolvedValueOnce(choices)
    const w = await render()
    expect(w.get('[role="alert"]').text()).toContain('暂时无法读取分组')
    await w.get('button').trigger('click')
    await flushPromises()
    expect(w.text()).toContain('个人额度')
  })
  it('can decline without usable groups and never approves automatically', async () => {
    const back = request.redirect_uri + '?state=' + request.state + '&error=access_denied'
    post.mockResolvedValueOnce({ data: { groups: [] } }).mockResolvedValueOnce({ data: { redirect_uri: back } })
    const w = await render()
    await w.get('footer button').trigger('click')
    await flushPromises()
    expect(post).toHaveBeenLastCalledWith('/user/todo/decision', { ...request, approved: false })
    expect(assign).toHaveBeenCalledWith(back)
  })
  it('does not follow a changed callback, even after approval', async () => {
    post.mockResolvedValueOnce(groups).mockResolvedValueOnce(choices).mockResolvedValueOnce({ data: { redirect_uri: destination.replace('todo.example.org', 'other.example.org') } })
    const w = await render()
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.get('[role="alert"]').text()).toContain('未完成')
    expect(assign).not.toHaveBeenCalled()
  })
  it('rejects malformed links before requesting account choices', async () => {
    route.current.query.code_challenge_method = 'plain'
    const w = await render()
    expect(w.get('[role="alert"]').text()).toContain('无效')
    expect(post).not.toHaveBeenCalled()
  })
})
