import { afterEach, describe, expect, it, vi } from 'vitest'
import { apiClient } from '../client'
import { getCards, getMatrix, repeatedArrayParamsSerializer } from '../channelMonitorV2'

afterEach(() => vi.restoreAllMocks())

describe('channel monitor V2 query serialization', () => {
  it('uses repeated keys without bracket suffixes for array filters', () => {
    const query = repeatedArrayParamsSerializer({
      range: '90m',
      platform: ['openai', 'grok'],
      group_id: [1, 2],
      model: undefined,
      group_by: 'platform_group_model',
    })

    expect(query).toBe('range=90m&platform=openai&platform=grok&group_id=1&group_id=2&group_by=platform_group_model')
    expect(query).not.toContain('%5B%5D')
  })

  it.each([false, true])('requests only the selected window with the correct role route (admin=%s)', async admin => {
    const result = { coverage: {}, items: [], refresh_interval_seconds: 60 }
    const get = vi.spyOn(apiClient, 'get').mockResolvedValue({ data: result })
    const controller = new AbortController()
    expect(await getCards('7d', admin, controller.signal)).toBe(result)
    expect(get).toHaveBeenCalledTimes(1)
    expect(get).toHaveBeenCalledWith(admin ? '/admin/channel-monitor-v2/cards' : '/channel-monitor-v2/cards', {
      params: { range: '7d' }, signal: controller.signal,
    })
  })

  it('sends the matrix grouping with the shared filters', async () => {
    const get = vi.spyOn(apiClient, 'get').mockResolvedValue({
      data: { coverage: {}, group_by: 'platform_group', items: [] },
    })

    await getMatrix({ range: '24h', platforms: ['openai'], groupIds: [7], models: [] }, 'platform_group', true)

    expect(get).toHaveBeenCalledWith('/admin/channel-monitor-v2/matrix', expect.objectContaining({
      params: {
        range: '24h',
        platform: ['openai'],
        group_id: [7],
        model: undefined,
        group_by: 'platform_group',
      },
    }))
  })
})
