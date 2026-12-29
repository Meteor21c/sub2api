import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import ChannelTestView from '../ChannelTestView.vue'
import { IMAGE_QUICK_TEST_PROMPTS, QUICK_TEST_PROMPTS } from '@/utils/availabilityQuickTests'

const { getAll, getCatalog, createConversation, listConversations, getConversation, streamTurn, update, setSchedulable, showError, showSuccess } = vi.hoisted(() => ({
  getAll: vi.fn(),
  getCatalog: vi.fn(),
  createConversation: vi.fn(),
  listConversations: vi.fn(),
  getConversation: vi.fn(),
  streamTurn: vi.fn(),
  update: vi.fn(),
  setSchedulable: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    groups: { getAll },
    accounts: { update, setSchedulable },
    availability: {
      getCatalog,
      createConversation,
      listConversations,
      getConversation,
      streamTurn
    }
  }
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({ showError, showSuccess })
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

const group = {
  id: 12,
  name: 'main pool',
  platform: 'openai',
  status: 'active'
}

const catalog = {
  accounts: [
    {
      id: 7,
      name: 'first account',
      platform: 'openai',
      status: 'active',
      schedulable: true,
      priority: 10,
      group_priority: 1,
      load_factor: 3,
      load_rate: 25,
      concurrency: 4,
      current_concurrency: 1,
      queue_depth: 0,
      eligible: true,
      rank: 1
    },
    {
      id: 8,
      name: 'second account',
      platform: 'openai',
      status: 'active',
      schedulable: false,
      priority: 20,
      group_priority: 2,
      load_factor: null,
      load_rate: 100,
      concurrency: 2,
      current_concurrency: 2,
      queue_depth: 1,
      eligible: false,
      reason: 'rate limited',
      rank: 2
    }
  ],
  models: [
    {
      id: 'gpt-test',
      upstream_model: 'gpt-test-upstream',
      upstream_support: 'declared',
      downstream_allowed: true,
      source: 'group allowlist',
      account_ids: [7],
      mapping_effective: true,
      last_test: null
    },
    {
      id: 'closed-model',
      upstream_support: 'unknown',
      downstream_allowed: false,
      source: 'downstream policy',
      account_ids: [],
      mapping_effective: false,
      last_test: null
    }
  ],
  scheduling_note: 'server scheduler order'
}

const conversation = {
  id: 99,
  group_id: 12,
  account_id: null,
  model: 'gpt-test',
  title: 'hello',
  created_at: '2026-09-11T02:00:00Z',
  updated_at: '2026-09-11T02:00:00Z'
}

const tinyPng = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aKM8AAAAASUVORK5CYII='
const pngDataURL = `data:image/png;base64,${tinyPng}`
const screenshot = () => new File([Uint8Array.from(atob(tinyPng), character => character.charCodeAt(0))], 'screenshot.png', { type: 'image/png' })

const reportedUsage = {
  prompt_tokens: 1568, completion_tokens: 15570, total_tokens: 17138,
  cached_tokens: 1024, cache_creation_tokens: 48, reasoning_tokens: 112, usage_source: 'upstream'
}

function makeTurn(status: 'running' | 'succeeded' | 'failed' | 'cancelled' = 'succeeded') {
  return {
    id: 101,
    conversation_id: 99,
    prompt: 'hello',
    content: status === 'succeeded' ? 'hello back' : '',
    status,
    created_at: '2026-09-11T02:00:00Z',
    completed_at: status === 'running' ? null : '2026-09-11T02:00:00.300Z',
    first_response_ms: status === 'succeeded' ? 120 : null,
    total_ms: status === 'succeeded' ? 300 : null,
    attempts: [
      {
        id: 'attempt-1',
        index: 1,
        account_id: 8,
        account_name: 'second account',
        requested_model: 'gpt-test',
        model: 'gpt-test-upstream',
        endpoint: '/v1/responses',
        status: 'failed',
        started_at: '2026-09-11T02:00:00Z',
        completed_at: '2026-09-11T02:00:00.040Z',
        first_response_ms: null,
        total_ms: 40,
        reason: 'rate limited'
      },
      {
        id: 'attempt-2',
        index: 2,
        account_id: 7,
        account_name: 'first account',
        requested_model: 'gpt-test',
        model: 'gpt-test-upstream',
        endpoint: '/v1/responses',
        status: status === 'running' ? 'running' : 'succeeded',
        started_at: '2026-09-11T02:00:00.050Z',
        completed_at: status === 'running' ? null : '2026-09-11T02:00:00.300Z',
        first_response_ms: status === 'running' ? null : 120,
        total_ms: status === 'running' ? null : 250
      }
    ]
  }
}

describe('Availability V2 administrator page', () => {
  beforeEach(() => {
    localStorage.clear()
    getAll.mockReset().mockResolvedValue([group])
    getCatalog.mockReset().mockResolvedValue(catalog)
    createConversation.mockReset().mockResolvedValue(conversation)
    listConversations.mockReset().mockResolvedValue({ items: [], total: 0 })
    getConversation.mockReset().mockResolvedValue({ conversation, turns: [makeTurn()], total: 1, page: 1, page_size: 50 })
    update.mockReset().mockResolvedValue({ id: 7, priority: 10, load_factor: 3 })
    setSchedulable.mockReset().mockResolvedValue({ id: 7, schedulable: false })
    streamTurn.mockReset().mockImplementation(async (_id, _payload, options) => {
      const runningTurn = makeTurn('running')
      const completedTurn = { ...makeTurn(), usage: reportedUsage }
      options.onEvent({ type: 'turn_started', conversation_id: 99, turn_id: 101, seq: 1, at: '2026-09-11T02:00:00Z', turn: runningTurn })
      options.onEvent({ type: 'attempt_started', conversation_id: 99, turn_id: 101, seq: 2, at: '2026-09-11T02:00:00Z', attempt: runningTurn.attempts[1] })
      options.onEvent({ type: 'attempt_failed', conversation_id: 99, turn_id: 101, seq: 3, at: '2026-09-11T02:00:00Z', attempt: completedTurn.attempts[0], error: 'rate limited' })
      options.onEvent({ type: 'attempt_started', conversation_id: 99, turn_id: 101, seq: 4, at: '2026-09-11T02:00:00Z', attempt: completedTurn.attempts[1] })
      options.onEvent({ type: 'content_delta', conversation_id: 99, turn_id: 101, seq: 5, at: '2026-09-11T02:00:00Z', delta: 'hello back' })
      options.onEvent({ type: 'turn_completed', conversation_id: 99, turn_id: 101, seq: 6, at: '2026-09-11T02:00:00Z', turn: completedTurn })
      return { receivedTerminalEvent: true, lastSeq: 6 }
    })
    showError.mockReset()
    showSuccess.mockReset()
  })

  function mountPage() {
    return mount(ChannelTestView, {
      global: {
        stubs: {
          AppLayout: { template: '<main><slot /></main>' },
          Icon: true
        }
      }
    })
  }

  async function selectImage(wrapper: ReturnType<typeof mountPage>, file: File) {
    const input = wrapper.get('[data-testid="availability-image-input"]')
    Object.defineProperty(input.element, 'files', { value: [file], configurable: true })
    await input.trigger('change')
  }

  it('loads only the selected group catalog and shows server scheduler fields', async () => {
    const wrapper = mountPage()
    await flushPromises()

    expect(getCatalog).toHaveBeenCalledWith(12, null, { signal: expect.any(AbortSignal) })
    expect(wrapper.text()).toContain('first account')
    expect(wrapper.text()).toContain('second account')
    expect(wrapper.text()).toContain('server scheduler order')
    expect(wrapper.text()).toContain('admin.channelTest.groupPriority 1')
    expect((wrapper.get('[data-testid="availability-account-7-priority"]').element as HTMLInputElement).value).toBe('10')
    expect((wrapper.get('[data-testid="availability-account-7-load-factor"]').element as HTMLInputElement).value).toBe('3')
    expect(wrapper.find('[data-testid="availability-account-7"]').exists()).toBe(true)
    expect((wrapper.get('[data-testid="availability-prompt"]').element as HTMLTextAreaElement).value).toBe('Hello')
    expect(localStorage.getItem('sub2api.admin.channel-test.history')).toBeNull()
    wrapper.unmount()
  })

  it('toggles account scheduling from the account card', async () => {
    const wrapper = mountPage()
    await flushPromises()

    await wrapper.get('[data-testid="availability-account-7-schedulable"]').trigger('click')
    await flushPromises()

    expect(setSchedulable).toHaveBeenCalledWith(7, false)
    expect(showSuccess).toHaveBeenCalledWith('admin.channelTest.schedulingDisabledSuccess')
    expect(getCatalog).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  it('creates an automatic durable conversation and renders every routed attempt', async () => {
    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="availability-model-gpt-test"]').trigger('click')
    await wrapper.get('[data-testid="availability-prompt"]').setValue('hello')
    await wrapper.get('[data-testid="availability-send"]').trigger('submit')
    await flushPromises()

    expect(createConversation).toHaveBeenCalledWith({ group_id: 12, model: 'gpt-test', title: 'hello' })
    expect(streamTurn).toHaveBeenCalledWith(
      99,
      { prompt: 'hello', client_request_id: expect.any(String) },
      { signal: expect.any(AbortSignal), onEvent: expect.any(Function) }
    )
    expect(wrapper.text()).toContain('hello back')
    expect(wrapper.text()).toContain('second account')
    expect(wrapper.text()).toContain('first account')
    expect(wrapper.text()).toContain('attemptFailedEvent')
    const usage = wrapper.get('[data-testid="availability-token-usage"]').text()
    expect(usage).toContain('first account')
    expect(usage).not.toContain('second account')
    expect(usage).toContain('admin.channelTest.tokenReported')
    for (const tokens of [1568, 15570, 17138, 1024, 48, 112]) expect(usage).toContain(tokens.toLocaleString())
    const conversationPanel = wrapper.get('[data-testid="availability-conversation-panel"]')
    expect(conversationPanel.find('[data-testid="availability-events"]').exists()).toBe(false)
    expect(conversationPanel.find('[data-testid="availability-attempts-panel"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="availability-events-panel"]').find('[data-testid="availability-events"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="availability-attempts-panel"]').findAll('details')).toHaveLength(1)
    expect(showSuccess).toHaveBeenCalled()
    expect((wrapper.get('[data-testid="availability-prompt"]').element as HTMLTextAreaElement).value).toBe('Hello')
    wrapper.unmount()
  })

  it('pins a selected account and rolls an edit back when the existing update API fails', async () => {
    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="availability-account-7"]').trigger('click')
    await flushPromises()
    expect(getCatalog).toHaveBeenLastCalledWith(12, 7, { signal: expect.any(AbortSignal) })

    update.mockRejectedValueOnce(new Error('validation failed'))
    const input = wrapper.get('[data-testid="availability-account-7-priority"]')
    await input.setValue('42')
    await input.trigger('blur')
    await flushPromises()

    expect(update).toHaveBeenCalledWith(7, { priority: 42 })
    expect((input.element as HTMLInputElement).value).toBe('10')
    expect(wrapper.text()).toContain('validation failed')
    wrapper.unmount()
  })

  it('fills a quick-test prompt without sending or changing the selected route', async () => {
    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="availability-model-gpt-test"]').trigger('click')
    await wrapper.get('[data-testid="availability-preset-candy"]').trigger('click')

    const textarea = wrapper.get('[data-testid="availability-prompt"]')
    expect((textarea.element as HTMLTextAreaElement).value).toBe(QUICK_TEST_PROMPTS.candy)
    expect(wrapper.get('[data-testid="availability-preset-candy"]').attributes('aria-pressed')).toBe('true')
    expect(createConversation).not.toHaveBeenCalled()
    expect(streamTurn).not.toHaveBeenCalled()

    await textarea.setValue('my custom question')
    expect(wrapper.get('[data-testid="availability-preset-candy"]').attributes('aria-pressed')).toBe('false')
    await wrapper.get('[data-testid="availability-preset-hello"]').trigger('click')
    expect((textarea.element as HTMLTextAreaElement).value).toBe('Hello')
    wrapper.unmount()
  })

  it('previews a selected picture and sends it with the selected account and prompt', async () => {
    streamTurn.mockImplementationOnce(async (id, payload, options) => {
      const turn = { ...makeTurn(), prompt: payload.prompt, has_image: true, content: 'The picture is white.' }
      options.onEvent({ type: 'turn_completed', conversation_id: id, turn_id: turn.id, seq: 1, at: turn.completed_at, turn })
      return { receivedTerminalEvent: true, lastSeq: 1 }
    })
    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="availability-account-7"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="availability-model-gpt-test"]').trigger('click')
    await selectImage(wrapper, screenshot())
    await vi.waitFor(() => {
      expect(wrapper.get('[data-testid="availability-image-preview"]').attributes('src')).toBe(pngDataURL)
    })
    const textarea = wrapper.get('[data-testid="availability-prompt"]')
    expect((textarea.element as HTMLTextAreaElement).value).toBe('admin.channelTest.imageDefaultPrompt')
    await textarea.setValue('What color is in this picture?')
    await wrapper.get('[data-testid="availability-send"]').trigger('submit')
    await flushPromises()

    expect(createConversation).toHaveBeenCalledWith({ group_id: 12, account_id: 7, model: 'gpt-test', title: 'What color is in this picture?' })
    expect(streamTurn.mock.calls[0][1]).toEqual({ prompt: 'What color is in this picture?', client_request_id: expect.any(String), image_data_url: pngDataURL })
    expect(wrapper.get('[data-testid="availability-turn-image"]').text()).toBe('admin.channelTest.imageAttached')
    expect(wrapper.text()).toContain('The picture is white.')
    expect(wrapper.find('[data-testid="availability-image-preview"]').exists()).toBe(false)
    expect((textarea.element as HTMLTextAreaElement).value).toBe('Hello')
    wrapper.unmount()
  })

  it('supports pasted screenshots and removing them before a normal text test', async () => {
    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="availability-model-gpt-test"]').trigger('click')
    const textarea = wrapper.get('[data-testid="availability-prompt"]')
    await textarea.trigger('paste', { clipboardData: { files: [screenshot()] } })
    await vi.waitFor(() => expect(wrapper.find('[data-testid="availability-image-preview"]').exists()).toBe(true))
    await wrapper.get('[data-testid="availability-image-remove"]').trigger('click')
    expect(wrapper.find('[data-testid="availability-image-preview"]').exists()).toBe(false)
    await wrapper.get('[data-testid="availability-send"]').trigger('submit')
    await flushPromises()
    expect(streamTurn.mock.calls[0][1]).toEqual({ prompt: 'Hello', client_request_id: expect.any(String) })
    wrapper.unmount()
  })

  it('rejects unsupported and oversized files, and keeps presets text-only', async () => {
    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="availability-model-gpt-test"]').trigger('click')
    await selectImage(wrapper, new File(['<svg/>'], 'test.svg', { type: 'image/svg+xml' }))
    expect(wrapper.get('[role="alert"]').text()).toBe('admin.channelTest.imageFormatError')
    await selectImage(wrapper, new File([new Uint8Array(5 * 1024 * 1024 + 1)], 'big.jpg', { type: 'image/jpeg' }))
    expect(wrapper.get('[role="alert"]').text()).toBe('admin.channelTest.imageSizeError')
    expect(wrapper.find('[data-testid="availability-image-preview"]').exists()).toBe(false)
    await selectImage(wrapper, screenshot())
    await vi.waitFor(() => expect(wrapper.find('[data-testid="availability-image-preview"]').exists()).toBe(true))
    await wrapper.get('[data-testid="availability-preset-candy"]').trigger('click')
    expect(wrapper.find('[data-testid="availability-image-preview"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="availability-image-picker"]').attributes('disabled')).toBeDefined()
    await wrapper.get('[data-testid="availability-send"]').trigger('submit')
    await flushPromises()
    expect(streamTurn.mock.calls[0][1]).toEqual({ prompt: QUICK_TEST_PROMPTS.candy, client_request_id: expect.any(String) })
    wrapper.unmount()
  })

  it('sends the pelican preset through the selected account and displays the returned SVG', async () => {
    streamTurn.mockImplementationOnce(async (id, payload, options) => {
      const turn = { ...makeTurn(), conversation_id: id, prompt: payload.prompt, content: '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 800 400"><circle cx="40" cy="40" r="20" /></svg>' }
      options.onEvent({ type: 'turn_completed', conversation_id: id, turn_id: turn.id, seq: 1, at: turn.completed_at, turn })
      return { receivedTerminalEvent: true, lastSeq: 1 }
    })
    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="availability-account-7"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="availability-model-gpt-test"]').trigger('click')
    await wrapper.get('[data-testid="availability-preset-pelican"]').trigger('click')
    await wrapper.get('[data-testid="availability-send"]').trigger('submit')
    await flushPromises()

    expect(createConversation).toHaveBeenCalledWith({ group_id: 12, account_id: 7, model: 'gpt-test', title: QUICK_TEST_PROMPTS.pelican.slice(0, 80) })
    expect(streamTurn.mock.calls[0][1]).toEqual({ prompt: QUICK_TEST_PROMPTS.pelican, client_request_id: expect.any(String) })
    expect(wrapper.get('[data-testid="availability-svg-preview"]').attributes('src')).toMatch(/^data:image\/svg\+xml/)
    expect((wrapper.get('[data-testid="availability-prompt"]').element as HTMLTextAreaElement).value).toBe(QUICK_TEST_PROMPTS.pelican)
    wrapper.unmount()
  })

  it('starts a fresh durable conversation for each candy test to exclude previous answers', async () => {
    createConversation.mockResolvedValueOnce(conversation).mockResolvedValueOnce({ ...conversation, id: 100 })
    streamTurn.mockImplementation(async (id, payload, options) => {
      const turn = { ...makeTurn(), conversation_id: id, prompt: payload.prompt, content: '9 round and 12 stars.\nFINAL_ANSWER: 21' }
      options.onEvent({ type: 'turn_completed', conversation_id: id, turn_id: turn.id, seq: 1, at: turn.completed_at, turn })
      return { receivedTerminalEvent: true, lastSeq: 1 }
    })
    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="availability-model-gpt-test"]').trigger('click')
    await wrapper.get('[data-testid="availability-preset-candy"]').trigger('click')
    await wrapper.get('[data-testid="availability-send"]').trigger('submit')
    await flushPromises()
    expect(wrapper.get('[data-testid="availability-candy-verdict"]').text()).toBe('admin.channelTest.candyCorrect')

    await wrapper.get('[data-testid="availability-send"]').trigger('submit')
    await flushPromises()
    expect(createConversation).toHaveBeenCalledTimes(2)
    expect(streamTurn.mock.calls.map(call => call[0])).toEqual([99, 100])
    expect(streamTurn.mock.calls.every(call => call[1].prompt === QUICK_TEST_PROMPTS.candy)).toBe(true)
    expect(wrapper.get('[data-testid="availability-preset-candy"]').attributes('aria-pressed')).toBe('true')
    wrapper.unmount()
  })

  it('restores a saved candy result and keeps its verdict when the next preset changes', async () => {
    listConversations.mockResolvedValue({ items: [conversation], total: 1 })
    getConversation.mockResolvedValue({ conversation, turns: [{ ...makeTurn(), prompt: QUICK_TEST_PROMPTS.candy, content: 'FINAL_ANSWER: 29' }], total: 1, page: 1, page_size: 50 })
    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="availability-history-restore-99"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="availability-candy-verdict"]').text()).toBe('admin.channelTest.candyIncorrect')
    await wrapper.get('[data-testid="availability-preset-pelican"]').trigger('click')
    expect(wrapper.get('[data-testid="availability-candy-verdict"]').text()).toBe('admin.channelTest.candyIncorrect')
    expect(streamTurn).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('sends an explicit account id only after the operator pins that account', async () => {
    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="availability-account-7"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="availability-model-gpt-test"]').trigger('click')
    await wrapper.get('[data-testid="availability-prompt"]').setValue('pinned probe')
    await wrapper.get('[data-testid="availability-send"]').trigger('submit')
    await flushPromises()

    expect(createConversation).toHaveBeenCalledWith({
      group_id: 12,
      account_id: 7,
      model: 'gpt-test',
      title: 'pinned probe'
    })
    expect(streamTurn).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('retains usage sources in history and distinguishes missing data from zero', async () => {
    listConversations.mockResolvedValue({ items: [conversation], total: 1 })
    getConversation.mockResolvedValue({
      conversation, total: 4, turns: [
        { ...makeTurn(), id: 101, usage: reportedUsage },
        { ...makeTurn(), id: 102, usage: { ...reportedUsage, usage_source: 'mixed' } },
        { ...makeTurn(), id: 103, usage: { prompt_tokens: 3, completion_tokens: 2, total_tokens: 5, usage_source: 'estimated' } },
        { ...makeTurn(), id: 104 }
      ]
    })
    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="availability-history-restore-99"]').trigger('click')
    await flushPromises()
    const rows = wrapper.findAll('[data-testid="availability-token-usage"]')
    expect(rows).toHaveLength(4)
    expect(rows[0]!.text()).toContain('tokenReported')
    expect(rows[1]!.text()).toContain('tokenMixed')
    expect(rows[2]!.text()).toContain('tokenEstimated')
    expect(rows[2]!.text()).not.toContain('tokenCached')
    expect(rows[3]!.text()).toBe('admin.channelTest.tokenMissing')
    expect(streamTurn).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('compares only an isolated, measured preset with a matching model', async () => {
    const session = { ...conversation, model: 'gpt-6.3-astra' }
    const probe = {
      ...makeTurn(), attempts: [], prompt: QUICK_TEST_PROMPTS.pelican,
      usage: { ...reportedUsage, prompt_tokens: 4761, total_tokens: 20331 }
    }
    listConversations.mockResolvedValue({ items: [session], total: 1 })
    const wrapper = mountPage()
    await flushPromises()
    for (const [turn, expected] of [
      [probe, 1], [{ ...probe, has_image: true }, 0], [{ ...probe, prompt: 'hello' }, 0],
      [{ ...probe, usage: { ...probe.usage, usage_source: 'mixed' } }, 0],
      [{ ...probe, attempts: makeTurn().attempts }, 0]
    ] as const) {
      getConversation.mockResolvedValueOnce({ conversation: session, total: 2, turns: [turn, { ...probe, id: 102 }] })
      await wrapper.get('[data-testid="availability-history-restore-99"]').trigger('click')
      await flushPromises()
      // The saved model is no longer offered in the test catalog.
      expect(wrapper.findAll('[data-testid="availability-token-usage"]')).toHaveLength(2)
      expect(wrapper.get('[data-testid="availability-send"]').attributes('disabled')).toBeDefined()
      expect(wrapper.findAll('[data-testid="availability-token-alert"]')).toHaveLength(expected)
    }
    wrapper.unmount()
  })

  it('shows the latest model usage and marks partial estimates', async () => {
    getCatalog.mockResolvedValue({
      ...catalog, models: [{
        ...catalog.models[0], last_test: {
          at: conversation.created_at, success: true, account_name: 'first account', model: 'gpt-test',
          usage: { ...reportedUsage, usage_source: 'mixed' }
        }
      }]
    })
    const wrapper = mountPage()
    await flushPromises()
    const latest = wrapper.get('[data-testid="availability-last-usage"]').text()
    expect(latest).toContain(reportedUsage.prompt_tokens.toLocaleString())
    expect(latest).toContain(reportedUsage.completion_tokens.toLocaleString())
    expect(latest).toContain('tokenMixed')
    wrapper.unmount()
  })

  it('refreshes persisted conversation state after a stream ends without a terminal event', async () => {
    streamTurn.mockResolvedValueOnce({ receivedTerminalEvent: false, lastSeq: 2 })
    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="availability-model-gpt-test"]').trigger('click')
    await wrapper.get('[data-testid="availability-prompt"]').setValue('hello')
    await wrapper.get('[data-testid="availability-send"]').trigger('submit')
    await flushPromises()

    expect(getConversation).toHaveBeenCalledWith(99, { page: 1, page_size: 50 })
    expect(wrapper.text()).toContain('disconnected')
    const firstRequest = streamTurn.mock.calls[0][1] as { prompt: string; client_request_id: string }
    await wrapper.get('[data-testid="availability-reconnect"]').trigger('click')
    await flushPromises()

    expect(streamTurn).toHaveBeenCalledTimes(2)
    expect(streamTurn.mock.calls[1][1]).toEqual({ prompt: 'hello', client_request_id: firstRequest.client_request_id })
    expect(wrapper.get('[data-testid="availability-token-usage"]').text()).toContain(reportedUsage.total_tokens.toLocaleString())
    expect(showSuccess).toHaveBeenCalled()
    wrapper.unmount()
  })

  it('reconnects an image test with the same attachment and request id', async () => {
    streamTurn.mockResolvedValueOnce({ receivedTerminalEvent: false, lastSeq: null })
    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="availability-model-gpt-test"]').trigger('click')
    await selectImage(wrapper, screenshot())
    await vi.waitFor(() => expect(wrapper.find('[data-testid="availability-image-preview"]').exists()).toBe(true))
    await wrapper.get('[data-testid="availability-send"]').trigger('submit')
    await flushPromises()
    await wrapper.get('[data-testid="availability-reconnect"]').trigger('click')
    await flushPromises()
    expect(streamTurn).toHaveBeenCalledTimes(2)
    expect(streamTurn.mock.calls[0][1].image_data_url).toBe(pngDataURL)
    expect(streamTurn.mock.calls[1][1]).toEqual(streamTurn.mock.calls[0][1])
    wrapper.unmount()
  })

  it('filters content_delta token chunks out of the live route events timeline', async () => {
    streamTurn.mockImplementationOnce(async (id, _payload, options) => {
      const runningTurn = makeTurn('running')
      const completedTurn = { ...makeTurn(), content: 'Hello world from stream' }
      options.onEvent({ type: 'turn_started', conversation_id: id, turn_id: 101, seq: 1, at: '2026-09-11T02:00:00Z', turn: runningTurn })
      options.onEvent({ type: 'routing', conversation_id: id, turn_id: 101, seq: 2, at: '2026-09-11T02:00:00Z' })
      options.onEvent({ type: 'attempt_started', conversation_id: id, turn_id: 101, seq: 3, at: '2026-09-11T02:00:00Z', attempt: runningTurn.attempts[1] })
      options.onEvent({ type: 'content_delta', conversation_id: id, turn_id: 101, seq: 4, at: '2026-09-11T02:00:00Z', delta: 'Hello ' })
      options.onEvent({ type: 'content_delta', conversation_id: id, turn_id: 101, seq: 5, at: '2026-09-11T02:00:00Z', delta: 'world ' })
      options.onEvent({ type: 'content_delta', conversation_id: id, turn_id: 101, seq: 6, at: '2026-09-11T02:00:00Z', delta: 'from ' })
      options.onEvent({ type: 'content_delta', conversation_id: id, turn_id: 101, seq: 7, at: '2026-09-11T02:00:00Z', delta: 'stream' })
      options.onEvent({ type: 'turn_completed', conversation_id: id, turn_id: 101, seq: 8, at: '2026-09-11T02:00:00Z', turn: completedTurn })
      return { receivedTerminalEvent: true, lastSeq: 8 }
    })

    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="availability-model-gpt-test"]').trigger('click')
    await wrapper.get('[data-testid="availability-send"]').trigger('submit')
    await flushPromises()

    expect(wrapper.text()).toContain('Hello world from stream')
    const eventsList = wrapper.get('[data-testid="availability-events"]')
    expect(eventsList.findAll('li')).toHaveLength(4)
    expect(eventsList.text()).not.toContain('contentDelta')
    expect(eventsList.text()).toContain('turnStarted')
    expect(eventsList.text()).toContain('attemptStarted')
    expect(eventsList.text()).toContain('turnCompleted')
    wrapper.unmount()
  })

  it('adapts presets, disables vision upload, and renders generated images for image-generation models', async () => {
    getCatalog.mockResolvedValue({
      ...catalog,
      models: [
        ...catalog.models,
        {
          id: 'gpt-image-2.6-sunburst',
          upstream_model: 'gpt-image-2.6-sunburst',
          modality: 'image',
          upstream_support: 'declared',
          downstream_allowed: true,
          source: 'account_mapping',
          account_ids: [7],
          mapping_effective: true,
          last_test: null
        }
      ]
    })
    createConversation.mockResolvedValueOnce({ ...conversation, id: 120, model: 'gpt-image-2.6-sunburst' })
    streamTurn.mockImplementationOnce(async (id, payload, options) => {
      const turn = {
        ...makeTurn(),
        conversation_id: id,
        prompt: payload.prompt,
        content: 'Revised astronaut cat prompt',
        images: [{ url: pngDataURL, mime_type: 'image/png' }]
      }
      options.onEvent({ type: 'turn_started', conversation_id: id, turn_id: turn.id, seq: 1, at: '2026-09-11T02:00:00Z' })
      options.onEvent({ type: 'attempt_started', conversation_id: id, turn_id: turn.id, seq: 2, at: '2026-09-11T02:00:00Z', attempt: turn.attempts[1] })
      options.onEvent({ type: 'image', conversation_id: id, turn_id: turn.id, seq: 3, at: '2026-09-11T02:00:00Z', image: { url: pngDataURL, mime_type: 'image/png' } })
      options.onEvent({ type: 'turn_completed', conversation_id: id, turn_id: turn.id, seq: 4, at: '2026-09-11T02:00:00Z', turn })
      return { receivedTerminalEvent: true, lastSeq: 4 }
    })

    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="availability-model-gpt-image-2.6-sunburst"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="availability-image-mode-badge"]').exists()).toBe(true)
    expect((wrapper.get('[data-testid="availability-prompt"]').element as HTMLTextAreaElement).value).toBe(IMAGE_QUICK_TEST_PROMPTS.astronautCat)
    expect(wrapper.get('[data-testid="availability-image-picker"]').attributes('disabled')).toBeDefined()

    await wrapper.get('[data-testid="availability-send"]').trigger('submit')
    await flushPromises()

    expect(wrapper.get('[data-testid="availability-generated-image"]').attributes('src')).toBe(pngDataURL)
    expect(wrapper.get('[data-testid="availability-events"]').findAll('li')).toHaveLength(3)
    expect(wrapper.text()).toContain('Revised astronaut cat prompt')
    wrapper.unmount()
  })
})
