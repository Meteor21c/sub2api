import { flushPromises, mount } from '@vue/test-utils'
import { reactive } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import TodoAuthorizeView from '../TodoAuthorizeView.vue'
import { sanitizeRedirectPath } from '@/router/redirect'

const { post, assign, route } = vi.hoisted(() => ({
  post: vi.fn(), assign: vi.fn(), route: { current: {} as { fullPath: string; query: Record<string, string> } }
}))
vi.mock('vue-router', () => ({ useRoute: () => route.current }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ user: { id: 5, email: 'tester@example.org' } }) }))
vi.mock('@/api/client', () => ({ apiClient: { post } }))
const request = {
  client_id: 'meteor-todo', response_type: 'code', state: 'a'.repeat(43), code_challenge: 'b'.repeat(43),
  code_challenge_method: 'S256', scope: 'todo.chat', redirect_uri: 'https://todo.example.org/api/meteor/connection/callback'
}
const destination = request.redirect_uri + '?state=' + request.state + '&code=' + 'c'.repeat(43)
const original = window.location
let mounted: ReturnType<typeof mount> | undefined
const groups = { data: { groups: [{ id: 7, name: '常用' }, { id: 9, name: '学习' }] } }
const choices = { data: { models: ['text-1', 'deepseek-v4.1-flash'], keys: [{ id: 23, name: '个人额度' }] } }

async function render() {
  mounted = mount(TodoAuthorizeView)
  await flushPromises()
  return mounted
}
beforeEach(() => {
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
    expect(assign).not.toHaveBeenCalled()
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(post).toHaveBeenLastCalledWith('/user/todo/decision', { ...request, approved: true, group_id: 7, model: 'deepseek-v4.1-flash', key_id: 23, create_key: false })
    expect(assign).toHaveBeenCalledWith(destination)
  })
  it('asks before creating a key and clears old choices on group changes', async () => {
    post.mockResolvedValueOnce(groups).mockResolvedValueOnce(choices)
      .mockResolvedValueOnce({ data: { models: ['study'], keys: [] } })
      .mockResolvedValueOnce({ data: { redirect_uri: destination } })
    const w = await render()
    await w.get('select').setValue('9')
    await flushPromises()
    expect(w.text()).not.toContain('个人额度')
    expect(w.get('button[type="submit"]').attributes('disabled')).toBeDefined()
    await w.get('input').setValue(true)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(post).toHaveBeenLastCalledWith('/user/todo/decision', { ...request, approved: true, group_id: 9, model: 'study', key_id: 0, create_key: true })
    expect(assign).toHaveBeenCalledWith(destination)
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
