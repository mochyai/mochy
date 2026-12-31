import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { StreamSseOptions } from '@/shared/api/sse'

const mocks = vi.hoisted(() => ({
  get: vi.fn(),
  post: vi.fn(),
  streamSse: vi.fn(),
}))

vi.mock('@/shared/api/base', () => ({
  chatApiClient: { get: mocks.get, post: mocks.post },
  getRuntimeApiUrl: (path: string) => `http://test-api${path}`,
  isAuthEnabled: false,
  notifyUnauthorized: vi.fn(),
}))
vi.mock('@/shared/api/sse', () => ({ streamSse: mocks.streamSse }))

import {
  fetchActivityPage,
  fetchActivityTree,
  markRunsRead,
  searchActivity,
  setConversationRead,
  streamActivity,
} from '@/features/chat/api/activityApi'

describe('activityApi (native)', () => {
  beforeEach(() => {
    mocks.get.mockReset()
    mocks.post.mockReset()
    mocks.streamSse.mockReset()
  })

  it('fetches /api/activity/list and preserves raw responder model ids without reading Pinia', async () => {
    mocks.get.mockResolvedValueOnce({
      data: {
        trees: {
          tree_1: {
            version: 5,
            branches: [
              {
                branch_id: 'b_1',
                tree_id: 'tree_1',
                title: 'Delegated',
                last_message: 'done',
                pinned: true,
                created_at: '2026-11-22T00:00:00Z',
                updated_at: '2026-11-22T01:00:00Z',
                running: false,
                has_unread: true,
                read_up_to: 4,
                responders: [
                  { mode: 'chat', model: 'm-1', agent_id: 'builtin:chat' },
                  { mode: 'agent', model: 'm-1', upstream: 'Claude Upstream', agent_id: 'ag-1' },
                ],
                origin: {
                  kind: 'delegation',
                  parent_tree_id: 'tree_0',
                  parent_branch_id: 'b_0',
                },
                latest_run: { run_id: 'r-1', status: 'succeeded', final_message_id: 12 },
                unread_runs: [{ run_id: 'r-1', status: 'succeeded', final_message_id: 12 }],
              },
            ],
          },
        },
      },
    })

    const page = await fetchActivityPage()
    expect(mocks.get).toHaveBeenCalledWith('/api/activity/list', {
      signal: expect.any(AbortSignal),
      params: { limit: 50 },
    })
    const branch = page.activities.tree_1?.branches[0]
    expect(branch).toMatchObject({
      session_id: 'b_1',
      tree_id: 'tree_1',
      read_up_to: 4,
      created_at: '2026-11-22T00:00:00Z',
      origin: { kind: 'agent', parent_tree_id: 'tree_0', parent_session_id: 'b_0' },
      latest_run: { run_id: 'r-1', session_id: 'b_1', status: 'succeeded', final_message_id: 12 },
      unread_runs: [
        { run_id: 'r-1', session_id: 'b_1', status: 'succeeded', final_message_id: 12 },
      ],
      responders: [
        { mode: 'chat', model: 'm-1' },
        { mode: 'agent', model: 'Claude Upstream', upstream: 'Claude Upstream', agent_id: 'ag-1' },
      ],
    })
    expect(branch?.responders?.[0]?.agent_id).toBeUndefined()
  })

  it('acknowledges runs on /api/activity/trees/{tree}/ack and skips empty lists', async () => {
    await markRunsRead('tree/1', [])
    expect(mocks.post).not.toHaveBeenCalled()

    mocks.post.mockResolvedValueOnce({ data: undefined })
    await markRunsRead('tree/1', ['r1', 'r2'])
    expect(mocks.post).toHaveBeenCalledWith('/api/activity/trees/tree%2F1/ack', {
      runs: ['r1', 'r2'],
    })
  })

  it('splits read and unread across native /read and /unread routes', async () => {
    mocks.post.mockResolvedValue({ data: undefined })
    await setConversationRead('branch/1', true, 7)
    expect(mocks.post).toHaveBeenLastCalledWith('/api/activity/branches/branch%2F1/read', {
      up_to: 7,
    })

    await setConversationRead('branch/1', false)
    expect(mocks.post).toHaveBeenLastCalledWith('/api/activity/branches/branch%2F1/unread')
  })

  it('streams POST /api/activity/stream for snapshot, trees, and valid pref-changed topics', async () => {
    const onTopicChanged = vi.fn()
    const updates: unknown[] = []
    mocks.streamSse.mockImplementationOnce(
      async (url: string, init: RequestInit, options: StreamSseOptions) => {
        expect(url).toBe('http://test-api/api/activity/stream')
        expect(init).toMatchObject({
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ limit: 50 }),
        })
        options.onMessage?.({ event: 'snapshot', data: JSON.stringify({ trees: {} }), id: '' })
        options.onMessage?.({
          event: 'trees',
          data: JSON.stringify({ trees: { t1: { version: 2, branches: [] } } }),
          id: '',
        })
        options.onMessage?.({
          event: 'pref-changed',
          data: JSON.stringify({ topic: 'memory' }),
          id: '',
        })
        options.onMessage?.({
          event: 'pref-changed',
          data: JSON.stringify({ topic: 'model' }),
          id: '',
        })
        options.onMessage?.({
          event: 'pref-changed',
          data: JSON.stringify({ topic: 'agent.presets' }),
          id: '',
        })
        options.onMessage?.({
          event: 'pref-changed',
          data: JSON.stringify({ topic: 'machines' }),
          id: '',
        })
        options.onMessage?.({
          event: 'pref-changed',
          data: JSON.stringify({ topic: 'space' }),
          id: '',
        })
        options.onMessage?.({
          event: 'pref-changed',
          data: JSON.stringify({ topic: 'space', paths: ['docs', '.agents/memories'] }),
          id: '',
        })
        options.onMessage?.({
          event: 'pref-changed',
          data: JSON.stringify({ topic: '*' }),
          id: '',
        })
        options.onMessage?.({
          event: 'pref-changed',
          data: JSON.stringify({ topic: 'unknown' }),
          id: '',
        })
      }
    )

    await streamActivity(
      new AbortController().signal,
      (u) => updates.push(u),
      undefined,
      onTopicChanged
    )
    expect(updates).toEqual([
      { activities: {}, snapshot: true },
      { activities: { t1: { version: 2, branches: [] } } },
    ])
    expect(onTopicChanged.mock.calls).toEqual([
      ['memory'],
      ['model'],
      ['agent.presets'],
      ['machines'],
      ['space'],
      ['space', ['docs', '.agents/memories']],
      ['*'],
    ])
  })

  it('sends limit and known versions on POST /api/activity/stream and maps unchanged trees and next_cursor', async () => {
    const updates: unknown[] = []
    mocks.streamSse.mockImplementationOnce(
      async (url: string, init: RequestInit, options: StreamSseOptions) => {
        expect(url).toBe('http://test-api/api/activity/stream')
        expect(init).toMatchObject({
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ limit: 80, known: { t1: 3, t2: 7 } }),
        })
        options.onMessage?.({
          event: 'snapshot',
          data: JSON.stringify({
            trees: {
              t1: { version: 3, unchanged: true },
              t2: {
                version: 8,
                branches: [
                  {
                    branch_id: 'b2',
                    tree_id: 't2',
                    title: 'Updated',
                    last_message: 'hi',
                    pinned: false,
                    updated_at: '2026-11-22T01:00:00Z',
                    running: false,
                    has_unread: false,
                  },
                ],
              },
            },
            next_cursor: 'cur-1',
          }),
          id: '',
        })
      }
    )

    await streamActivity(
      new AbortController().signal,
      (u) => updates.push(u),
      undefined,
      undefined,
      {
        limit: 80,
        known: { t1: 3, t2: 7 },
      }
    )
    expect(updates).toEqual([
      {
        activities: {
          t1: { unchanged: true, version: 3, branches: [] },
          t2: {
            version: 8,
            branches: [
              {
                session_id: 'b2',
                tree_id: 't2',
                title: 'Updated',
                last_message: 'hi',
                pinned: false,
                updated_at: '2026-11-22T01:00:00Z',
                running: false,
                has_unread: false,
                active_run: undefined,
                latest_run: undefined,
                unread_runs: [],
              },
            ],
          },
        },
        snapshot: true,
        nextCursor: 'cur-1',
      },
    ])
  })

  it('fetches paginated activity via GET /api/activity/list?limit=&after=', async () => {
    mocks.get.mockResolvedValueOnce({
      data: {
        trees: {
          t3: { version: 1, branches: [] },
        },
        next_cursor: 'cur-2',
      },
    })

    const page = await fetchActivityPage({ limit: 50, after: 'cur-1' })
    expect(mocks.get).toHaveBeenCalledWith('/api/activity/list', {
      signal: expect.any(AbortSignal),
      params: { limit: 50, after: 'cur-1' },
    })
    expect(page).toEqual({
      activities: { t3: { version: 1, branches: [] } },
      nextCursor: 'cur-2',
    })

    mocks.get.mockResolvedValueOnce({ data: { trees: {} } })
    const lastPage = await fetchActivityPage()
    expect(mocks.get).toHaveBeenLastCalledWith('/api/activity/list', {
      signal: expect.any(AbortSignal),
      params: { limit: 50 },
    })
    expect(lastPage).toEqual({ activities: {} })
  })

  it('fetches a single tree via GET /api/activity/list?tree=', async () => {
    mocks.get.mockResolvedValueOnce({
      data: {
        trees: {
          tree_9: { version: 4, branches: [] },
        },
      },
    })

    const snap = await fetchActivityTree('tree_9')
    expect(mocks.get).toHaveBeenCalledWith('/api/activity/list', {
      signal: expect.any(AbortSignal),
      params: { tree: 'tree_9' },
    })
    expect(snap).toEqual({ tree_9: { version: 4, branches: [] } })
  })

  it('searches activity via GET /api/activity/search and maps branches', async () => {
    expect(await searchActivity('   ')).toEqual([])
    expect(mocks.get).not.toHaveBeenCalled()

    const controller = new AbortController()
    mocks.get.mockResolvedValueOnce({
      data: {
        branches: [
          {
            branch_id: 'b_9',
            tree_id: 'tree_9',
            title: 'Deploy notes',
            last_message: 'ready',
            pinned: false,
            updated_at: '2026-11-22T02:00:00Z',
            running: false,
            has_unread: false,
            origin: { kind: 'delegation', parent_branch_id: 'b_0' },
          },
        ],
      },
    })

    const results = await searchActivity('  deploy ', 30, controller.signal)
    expect(mocks.get).toHaveBeenCalledWith('/api/activity/search', {
      signal: expect.any(AbortSignal),
      params: { q: 'deploy', limit: 30 },
    })
    expect(results).toEqual([
      expect.objectContaining({
        session_id: 'b_9',
        tree_id: 'tree_9',
        title: 'Deploy notes',
        origin: { kind: 'agent', parent_session_id: 'b_0' },
      }),
    ])
  })
})
