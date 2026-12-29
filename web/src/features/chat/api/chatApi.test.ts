import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it, vi } from 'vitest'

const { mockStreamSse } = vi.hoisted(() => ({
  mockStreamSse: vi.fn(async () => {}),
}))

vi.mock('@/shared/api/base', () => ({
  chatApiClient: { get: vi.fn(), post: vi.fn(), delete: vi.fn(), patch: vi.fn() },
  getRuntimeApiUrl: (path: string) => `http://test-api${path}`,
  isAuthEnabled: false,
  notifyUnauthorized: vi.fn(),
}))

vi.mock('@/shared/api/errors', () => ({
  isApiClientError: vi.fn((e: unknown) => typeof e === 'object' && e !== null && 'status' in e),
  normalizeApiError: vi.fn((e: unknown) => e),
}))

vi.mock('@/shared/api/request', () => ({
  requestWithPolicy: vi.fn(async (op: (signal: AbortSignal) => Promise<unknown>) =>
    op(new AbortController().signal)
  ),
}))

vi.mock('@/shared/api/sse', () => ({
  createAgUiStreamAdapter: vi.fn(() => ({
    handleMessage: vi.fn(),
    ensureCompleted: vi.fn(),
  })),
  streamSse: mockStreamSse,
  CHAT_STREAM_INTERRUPTED_MESSAGE: 'interrupted',
}))

import {
  answerQuestion,
  cancelRun,
  deleteSession,
  fetchBranchLeaf,
  fetchConversationMap,
  fetchConversationTree,
  fetchPendingQuestions,
  fetchSessionInbox,
  fetchSessionMessages,
  queueMessage,
  reportQuestionPresence,
  setQueuedDelivery,
  setSessionPinned,
  streamChatMessage,
  streamSessionEvents,
  switchChannel,
  withdrawQueuedMessage,
} from '@/features/chat/api/chatApi'
import { requestWithPolicy } from '@/shared/api/request'
import { chatApiClient } from '@/shared/api/base'
import type { TurnInputMessage } from '@/features/chat/wire'

describe('streamSessionEvents', () => {
  it('sends opaque cursor via Last-Event-ID header', async () => {
    mockStreamSse.mockClear()
    await streamSessionEvents('branch-abc', {}, undefined, '1.42')

    expect(mockStreamSse).toHaveBeenCalledWith(
      'http://test-api/api/branches/branch-abc/events?profile=3&remnant=1',
      expect.objectContaining({
        method: 'GET',
        headers: { 'Last-Event-ID': '1.42' },
      }),
      expect.anything()
    )
  })

  it('opens without Last-Event-ID when no cursor is provided', async () => {
    mockStreamSse.mockClear()
    await streamSessionEvents('branch-xyz', {})

    expect(mockStreamSse).toHaveBeenCalledWith(
      'http://test-api/api/branches/branch-xyz/events?profile=3&remnant=1',
      { method: 'GET' },
      expect.anything()
    )
  })

  it('uses from=round when resuming from the in-progress round', async () => {
    mockStreamSse.mockClear()
    await streamSessionEvents('branch-abc', {}, undefined, 'round')

    expect(mockStreamSse).toHaveBeenCalledWith(
      'http://test-api/api/branches/branch-abc/events?profile=3&remnant=1&from=round',
      { method: 'GET' },
      expect.anything()
    )
  })

  it('encodes branchId in URL path', async () => {
    mockStreamSse.mockClear()
    await streamSessionEvents('branch/with spaces', {})

    expect(mockStreamSse).toHaveBeenCalledWith(
      'http://test-api/api/branches/branch%2Fwith%20spaces/events?profile=3&remnant=1',
      { method: 'GET' },
      expect.anything()
    )
  })

  it('appends ?run={runId} when pinning reconnects to a server run id', async () => {
    mockStreamSse.mockClear()
    await streamSessionEvents('branch-abc', {}, undefined, '1.42', 'run_srv_1')

    expect(mockStreamSse).toHaveBeenCalledWith(
      'http://test-api/api/branches/branch-abc/events?profile=3&remnant=1&run=run_srv_1',
      expect.objectContaining({
        method: 'GET',
        headers: { 'Last-Event-ID': '1.42' },
      }),
      expect.anything()
    )
  })
})

describe('streamChatMessage', () => {
  it('admits a new tree via POST /api/trees then streams GET /api/branches/{branch}/events?run={run}', async () => {
    mockStreamSse.mockClear()
    vi.mocked(chatApiClient.post).mockResolvedValueOnce({
      data: { tree: 't1', branch: 'b1', run: 'r1', queued: false, replayed: false },
    })
    // The 202 names the tree and branch before the run's events are asked for.
    const onAccepted = vi.fn(() => expect(mockStreamSse).not.toHaveBeenCalled())

    await streamChatMessage(
      {
        runId: 'run-1',
        messages: [{ id: 'm1', role: 'user', content: 'hello' }],
        agent: { kind: 'temporary', chat: true, model: 'gpt-4o', thinking: 'high' },
      },
      { onAccepted }
    )
    expect(onAccepted).toHaveBeenCalledExactlyOnceWith({
      tree: 't1',
      branch: 'b1',
      queued: false,
      run: 'r1',
    })

    expect(chatApiClient.post).toHaveBeenCalledWith(
      '/api/trees',
      {
        key: 'run-1',
        message: { content: 'hello' },
        client_id: 'm1',
        agent: { preset_id: 'builtin:chat', model: 'gpt-4o', thinking: 'high' },
      },
      expect.anything()
    )
    expect(mockStreamSse).toHaveBeenCalledWith(
      'http://test-api/api/branches/b1/events?profile=3&remnant=1&run=r1',
      { method: 'GET' },
      expect.anything()
    )
  })

  it('encodes preset sparse overrides without inline or system_prompt', async () => {
    mockStreamSse.mockClear()
    vi.mocked(chatApiClient.post).mockResolvedValueOnce({
      data: { tree: 't1', branch: 'b1', run: 'r1', queued: false, replayed: false },
    })
    await streamChatMessage(
      {
        runId: 'run-preset-sparse',
        messages: [{ id: 'm1', role: 'user', content: 'hi' }],
        agent: {
          kind: 'preset',
          presetId: 'preset-1',
          chat: false,
          overrides: {
            model: 'gpt-4o',
            thinking: 'high',
            tools: [],
            image_model: '',
          },
          imageParams: { aspect_ratio: '16:9' },
        },
      },
      {}
    )
    expect(chatApiClient.post).toHaveBeenLastCalledWith(
      '/api/trees',
      {
        key: 'run-preset-sparse',
        message: { content: 'hi' },
        client_id: 'm1',
        agent: {
          preset_id: 'preset-1',
          model: 'gpt-4o',
          thinking: 'high',
          tools: [],
          image_model: '',
          image_params: { aspect_ratio: '16:9' },
        },
      },
      expect.anything()
    )
  })

  it('encodes preset chat mode with chat: true and omits inline or system_prompt', async () => {
    mockStreamSse.mockClear()
    vi.mocked(chatApiClient.post).mockResolvedValueOnce({
      data: { tree: 't1', branch: 'b1', run: 'r1', queued: false, replayed: false },
    })
    await streamChatMessage(
      {
        runId: 'run-preset-chat',
        messages: [{ id: 'm1', role: 'user', content: 'hi' }],
        agent: {
          kind: 'preset',
          presetId: 'preset-1',
          chat: true,
          overrides: {
            model: 'gpt-4o',
            thinking: 'low',
          },
        },
      },
      {}
    )
    expect(chatApiClient.post).toHaveBeenLastCalledWith(
      '/api/trees',
      {
        key: 'run-preset-chat',
        message: { content: 'hi' },
        client_id: 'm1',
        agent: {
          preset_id: 'preset-1',
          chat: true,
          model: 'gpt-4o',
          thinking: 'low',
        },
      },
      expect.anything()
    )
  })

  it('omits agent on continue when no selection is provided', async () => {
    mockStreamSse.mockClear()
    vi.mocked(chatApiClient.post).mockResolvedValueOnce({
      data: { tree: 't1', branch: 'b1', run: 'r1', queued: false, replayed: false },
    })
    await streamChatMessage(
      {
        runId: 'run-continue',
        threadId: 't1',
        sessionId: 'b1',
        continue: true,
        messages: [],
      },
      {}
    )
    expect(chatApiClient.post).toHaveBeenLastCalledWith(
      '/api/branches/b1/continue',
      { key: 'run-continue' },
      expect.anything()
    )
  })

  it.each([
    [
      'RUN_ACTIVE',
      {
        type: 'RUN_ERROR',
        code: 'RUN_ACTIVE',
        message: '该会话正在运行，请等待完成或停止后再发送',
      },
    ],
    [
      'not_continuable',
      { type: 'RUN_ERROR', code: 'nothing_to_continue', message: '没有可继续的内容' },
    ],
    [
      'run_cancelled',
      { type: 'RUN_FINISHED', threadId: 't1', runId: '', outcome: { type: 'cancelled' } },
    ],
  ] as const)(
    'ends a turn refused with 409 %s as its stream would, then onDone',
    async (serverCode, expected) => {
      mockStreamSse.mockClear()
      const conflict = Object.assign(new Error('Conflict'), {
        status: 409,
        cause: { error: 'Conflict', code: serverCode },
      })
      vi.mocked(chatApiClient.post).mockRejectedValueOnce(conflict)
      const onEvent = vi.fn()
      const onDone = vi.fn()
      const onAccepted = vi.fn()

      await streamChatMessage(
        {
          runId: `run-${serverCode}`,
          threadId: 't1',
          sessionId: 'b1',
          messages: [{ id: 'm2', role: 'user', content: 'hi' }],
        },
        { onEvent, onDone, onAccepted }
      )

      expect(chatApiClient.post).toHaveBeenCalledWith(
        '/api/branches/b1/messages',
        expect.objectContaining({ key: `run-${serverCode}`, reject_busy: true }),
        expect.anything()
      )
      expect(onEvent).toHaveBeenCalledWith(expected)
      expect(onDone).toHaveBeenCalledOnce()
      // A refused turn was never taken: nothing names a branch for it.
      expect(onAccepted).not.toHaveBeenCalled()
      expect(mockStreamSse).not.toHaveBeenCalled()
    }
  )

  // The server's own test admits each of these messages; both sides read the one file.
  const webMessages = JSON.parse(
    readFileSync(join(process.cwd(), '../internal/run/httpapi/testdata/web-messages.json'), 'utf8')
  ) as Array<{ name: string; input: TurnInputMessage['content']; message: unknown }>
  const postedMessage = () =>
    (vi.mocked(chatApiClient.post).mock.lastCall?.[1] as { message?: unknown }).message

  it.each(webMessages)('sends $name as the server admits it', async ({ input, message }) => {
    mockStreamSse.mockClear()
    vi.mocked(chatApiClient.post).mockResolvedValueOnce({
      data: { tree: 't1', branch: 'b1', run: 'r1', queued: false, replayed: false },
    })
    await streamChatMessage({ runId: 'run-msg', messages: [{ role: 'user', content: input }] }, {})
    expect(postedMessage()).toEqual(message)

    vi.mocked(chatApiClient.post).mockResolvedValueOnce({
      data: { tree: 't1', branch: 'b1', item: 'item-1', queued: true, seq: 1, key: 'sub-1' },
    })
    await queueMessage('b1', { role: 'user', content: input, submission_id: 'sub-1' })
    expect(postedMessage()).toEqual(message)
  })
})

describe('native branch ops', () => {
  it('calls native routes for leaf, messages, tree, cancel, switch-channel, pin and delete', async () => {
    vi.mocked(chatApiClient.get).mockResolvedValueOnce({ data: { branch_id: 'leaf-1' } })
    await expect(fetchBranchLeaf('b/1')).resolves.toBe('leaf-1')
    expect(chatApiClient.get).toHaveBeenLastCalledWith(
      '/api/branches/b%2F1/leaf',
      expect.anything()
    )

    vi.mocked(chatApiClient.get).mockResolvedValueOnce({ data: { branch_id: 'b1', messages: [] } })
    await fetchSessionMessages('b/1')
    expect(chatApiClient.get).toHaveBeenLastCalledWith(
      '/api/branches/b%2F1/messages',
      expect.anything()
    )

    vi.mocked(chatApiClient.get).mockResolvedValueOnce({
      data: {
        tree_id: 't1',
        branches: [
          {
            branch_id: 'b1',
            messages: [{ no: 1, parent_no: 0, branch_id: 'b1', node: { role: 'user' } }],
          },
          {
            branch_id: 'b2',
            messages: [
              { no: 1, parent_no: 0, branch_id: 'b1', node: { role: 'user' } },
              { no: 2, parent_no: 1, branch_id: 'b2', node: { role: 'assistant' } },
            ],
          },
        ],
      },
    })
    const tree = await fetchConversationTree('t/1')
    expect(chatApiClient.get).toHaveBeenLastCalledWith(
      '/api/trees/t%2F1/messages',
      expect.anything()
    )
    expect(tree.messages).toHaveLength(2)

    vi.mocked(chatApiClient.post).mockResolvedValueOnce({ data: undefined })
    await cancelRun('b/1')
    expect(chatApiClient.post).toHaveBeenLastCalledWith(
      '/api/branches/b%2F1/cancel',
      undefined,
      expect.anything()
    )

    vi.mocked(chatApiClient.post).mockResolvedValueOnce({ data: { channel: 'p2' } })
    await switchChannel('b/1', { to: 'p2', from: 'p1' })
    expect(chatApiClient.post).toHaveBeenLastCalledWith('/api/branches/b%2F1/switch-channel', {
      to: 'p2',
      from: 'p1',
    })

    vi.mocked(chatApiClient.patch).mockResolvedValueOnce({ data: undefined })
    await setSessionPinned('b/1', true)
    expect(chatApiClient.patch).toHaveBeenLastCalledWith(
      '/api/branches/b%2F1',
      { pinned: true },
      expect.anything()
    )

    vi.mocked(chatApiClient.delete).mockResolvedValueOnce({ data: undefined })
    await deleteSession('b/1')
    expect(chatApiClient.delete).toHaveBeenLastCalledWith('/api/branches/b%2F1', expect.anything())
  })

  it('passes limit and before query params on fetchSessionMessages and returns more flag', async () => {
    vi.mocked(chatApiClient.get).mockResolvedValueOnce({
      data: { branch_id: 'b1', messages: [], more: true },
    })
    const tail = await fetchSessionMessages('b/1', { limit: 50 })
    expect(chatApiClient.get).toHaveBeenLastCalledWith('/api/branches/b%2F1/messages', {
      signal: expect.any(AbortSignal),
      params: { limit: 50 },
    })
    expect(tail.more).toBe(true)

    vi.mocked(chatApiClient.get).mockResolvedValueOnce({
      data: { branch_id: 'b1', messages: [], more: false },
    })
    const older = await fetchSessionMessages('b/1', { limit: 50, before: 42 })
    expect(chatApiClient.get).toHaveBeenLastCalledWith('/api/branches/b%2F1/messages', {
      signal: expect.any(AbortSignal),
      params: { limit: 50, before: 42 },
    })
    expect(older.more).toBe(false)
  })

  it('fetches compact /map?view=nodes and falls back to /messages only during rolling deploys', async () => {
    const mapNode = {
      no: 1,
      parent_no: 0,
      anchor_no: 1,
      branch_id: 'b1',
      created_at: '2026-10-21T00:00:00Z',
      role: 'user' as const,
      preview: 'hello',
      has_text: true,
    }
    vi.mocked(chatApiClient.get).mockResolvedValueOnce({
      data: { tree: 't1', branches: [], nodes: [mapNode] },
    })
    await expect(fetchConversationMap('t/1')).resolves.toEqual({
      kind: 'map',
      treeId: 't1',
      nodes: [mapNode],
    })
    expect(chatApiClient.get).toHaveBeenLastCalledWith('/api/trees/t%2F1/map', {
      signal: expect.any(AbortSignal),
      params: { view: 'nodes' },
    })

    // Empty nodes array is valid (empty tree) and must not fall back.
    vi.mocked(chatApiClient.get).mockResolvedValueOnce({
      data: { tree: 't1', branches: [], nodes: [] },
    })
    await expect(fetchConversationMap('t1')).resolves.toEqual({
      kind: 'map',
      treeId: 't1',
      nodes: [],
    })

    // Rolling deploy: older server ignores ?view=nodes and omits `nodes`.
    vi.mocked(chatApiClient.get)
      .mockResolvedValueOnce({ data: { tree: 't1', branches: [] } })
      .mockResolvedValueOnce({
        data: {
          tree_id: 't1',
          branches: [
            {
              branch_id: 'b1',
              messages: [{ no: 1, parent_no: 0, branch_id: 'b1', node: { role: 'user' } }],
            },
          ],
        },
      })
    await expect(fetchConversationMap('t1')).resolves.toMatchObject({
      kind: 'rows',
      treeId: 't1',
      messages: [expect.objectContaining({ no: 1 })],
    })

    // Rolling deploy: older server returns 404 when passed a branch ID on /map,
    // forwarding the caller's AbortSignal to both requests.
    const sharedCtrl = new AbortController()
    vi.mocked(requestWithPolicy).mockClear()
    vi.mocked(chatApiClient.get)
      .mockRejectedValueOnce(Object.assign(new Error('Not Found'), { status: 404 }))
      .mockResolvedValueOnce({
        data: { tree_id: 't1', branches: [] },
      })
    await expect(fetchConversationMap('b1', sharedCtrl.signal)).resolves.toEqual({
      kind: 'rows',
      treeId: 't1',
      messages: [],
    })
    expect(requestWithPolicy).toHaveBeenNthCalledWith(
      1,
      expect.any(Function),
      expect.anything(),
      sharedCtrl.signal
    )
    expect(requestWithPolicy).toHaveBeenNthCalledWith(
      2,
      expect.any(Function),
      expect.anything(),
      sharedCtrl.signal
    )

    // Non-404 errors (401/403/500/AbortError) must propagate instead of falling back.
    for (const err of [
      Object.assign(new Error('Unauthorized'), { status: 401 }),
      Object.assign(new Error('Forbidden'), { status: 403 }),
      Object.assign(new Error('Server Error'), { status: 500 }),
      new DOMException('Aborted', 'AbortError'),
    ]) {
      vi.mocked(chatApiClient.get).mockReset()
      vi.mocked(chatApiClient.get).mockRejectedValue(err)
      await expect(fetchConversationMap('t1')).rejects.toThrow(err.message)
      expect(chatApiClient.get).toHaveBeenCalledTimes(1)
    }
    vi.mocked(chatApiClient.get).mockReset()
  })
})

describe('session inbox', () => {
  const runOperation = () => {
    const request = vi.mocked(requestWithPolicy)
    request.mockReset()
    request.mockImplementation(async (op) => op(new AbortController().signal))
    return request
  }

  it('queries native branch inbox with key param and normalizes canonical message.images', async () => {
    runOperation()
    vi.mocked(chatApiClient.get).mockResolvedValueOnce({
      data: {
        items: [
          {
            item: 'item-3',
            branch: 'branch/1',
            seq: 3,
            deliver: 'next_call',
            status: 'queued',
            key: 'submission-1',
            message: {
              text: 'hi',
              images: [
                { key: 'k1', url: 'https://signed', mime_type: 'image/png' },
                { data: 'QUJD', mime_type: 'image/jpeg' },
              ],
            },
            queued_at: '2026-11-22T00:00:00Z',
          },
        ],
      },
    })
    await expect(fetchSessionInbox('branch/1', 'submission-1')).resolves.toEqual({
      items: [
        {
          id: 3,
          item: 'item-3',
          deliver: 'next_call',
          status: 'pending',
          submission_id: 'submission-1',
          message: {
            role: 'user',
            content: '',
            user_input_multi_content: [
              { type: 'text', text: 'hi' },
              {
                type: 'image_url',
                image: { url: 'https://signed', mime_type: 'image/png', extra: { s3_key: 'k1' } },
              },
              {
                type: 'image_url',
                image: { base64data: 'QUJD', mime_type: 'image/jpeg' },
              },
            ],
          },
        },
      ],
    })
    expect(chatApiClient.get).toHaveBeenCalledWith(
      '/api/branches/branch%2F1/inbox',
      expect.objectContaining({ params: { key: 'submission-1' } })
    )
  })

  it('normalizes mixed images and files in exact part_order from native inbox snapshot', async () => {
    runOperation()
    vi.mocked(chatApiClient.get).mockResolvedValueOnce({
      data: {
        items: [
          {
            item: 'item-4',
            branch: 'b1',
            seq: 4,
            deliver: 'next_call',
            status: 'queued',
            key: 'sub-mixed',
            message: {
              text: 'check order',
              images: [
                {
                  key: 'u/img-1.png',
                  url: 'https://signed/img-1',
                  mime_type: 'image/png',
                  file_id: 'f-img-1',
                  size: 2048,
                },
                {
                  key: 'u/img-2.jpg',
                  url: 'https://signed/img-2',
                  mime_type: 'image/jpeg',
                  quoted_ref: 'attachment:/n1/0',
                },
              ],
              files: [
                {
                  key: 'u/spec.pdf',
                  file_id: 'f-spec',
                  name: 'spec.pdf',
                  mime_type: 'application/pdf',
                  size: 8192,
                },
                {
                  file_id: 'f-readme',
                  name: 'README.md',
                  mime_type: 'text/markdown',
                  size: 512,
                },
              ],
              part_order: ['file', 'image', 'file', 'image'],
            },
          },
          {
            item: 'item-5',
            branch: 'b1',
            seq: 5,
            deliver: 'run_end',
            status: 'queued',
            message: {
              text: '',
              files: [
                {
                  key: 'u/only.csv',
                  name: 'only.csv',
                  mime_type: 'text/csv',
                  size: 64,
                },
              ],
            },
          },
        ],
      },
    })

    await expect(fetchSessionInbox('b1')).resolves.toEqual({
      items: [
        {
          id: 4,
          item: 'item-4',
          deliver: 'next_call',
          status: 'pending',
          submission_id: 'sub-mixed',
          message: {
            role: 'user',
            content: '',
            user_input_multi_content: [
              { type: 'text', text: 'check order' },
              {
                type: 'file_url',
                file: {
                  name: 'spec.pdf',
                  mime_type: 'application/pdf',
                  size: 8192,
                  extra: { s3_key: 'u/spec.pdf', file_id: 'f-spec' },
                },
              },
              {
                type: 'image_url',
                image: {
                  url: 'https://signed/img-1',
                  mime_type: 'image/png',
                  extra: { s3_key: 'u/img-1.png', file_id: 'f-img-1', size: 2048 },
                },
              },
              {
                type: 'file_url',
                file: {
                  name: 'README.md',
                  mime_type: 'text/markdown',
                  size: 512,
                  extra: { file_id: 'f-readme' },
                },
              },
              {
                type: 'image_url',
                image: {
                  url: 'https://signed/img-2',
                  mime_type: 'image/jpeg',
                  extra: { s3_key: 'u/img-2.jpg', quoted_ref: 'attachment:/n1/0' },
                },
              },
            ],
          },
        },
        {
          id: 5,
          item: 'item-5',
          deliver: 'run_end',
          status: 'pending',
          message: {
            role: 'user',
            content: '',
            user_input_multi_content: [
              {
                type: 'file_url',
                file: {
                  name: 'only.csv',
                  mime_type: 'text/csv',
                  size: 64,
                  extra: { s3_key: 'u/only.csv' },
                },
              },
            ],
          },
        },
      ],
    })
  })

  it("carries the server's isolation of a queued turn", async () => {
    runOperation()
    const item = { branch: 'b1', status: 'queued', message: { text: 'x' } }
    vi.mocked(chatApiClient.get).mockResolvedValueOnce({
      data: {
        items: [
          { ...item, item: 'i1', seq: 1, deliver: 'run_end', isolated: true },
          { ...item, item: 'i2', seq: 2, deliver: 'next_call' },
        ],
      },
    })
    const { items } = await fetchSessionInbox('b1')
    expect(items.map(({ id, isolated }) => ({ id, isolated }))).toEqual([
      { id: 1, isolated: true },
      { id: 2, isolated: undefined },
    ])
  })

  it('queues a turn via POST /api/branches/{id}/messages with queue: true without retrying', async () => {
    const request = runOperation()
    vi.mocked(chatApiClient.post).mockResolvedValueOnce({
      data: {
        tree: 't1',
        branch: 'branch/1',
        item: 'item-3',
        queued: true,
        seq: 3,
        deliver: 'next_call',
        status: 'queued',
        key: 'sub-1',
        message: { text: 'hi' },
      },
    })
    const message = {
      role: 'user' as const,
      content: [{ type: 'text' as const, text: 'hi' }],
      submission_id: 'sub-1',
    }
    await expect(queueMessage('branch/1', message)).resolves.toEqual({
      id: 3,
      item: 'item-3',
      deliver: 'next_call',
      status: 'pending',
      submission_id: 'sub-1',
      message: { role: 'user', content: 'hi' },
    })
    expect(chatApiClient.post).toHaveBeenCalledWith(
      '/api/branches/branch%2F1/messages',
      {
        key: 'sub-1',
        queue: true,
        deliver: 'next_call',
        message: { content: 'hi' },
      },
      expect.anything()
    )
    expect(request.mock.calls[0]?.[1]).toMatchObject({ retryCount: 0 })
  })

  it('withdraws by opaque item id (204)', async () => {
    runOperation()
    vi.mocked(chatApiClient.delete).mockResolvedValueOnce({ data: undefined })
    await expect(withdrawQueuedMessage('item/3')).resolves.toBeUndefined()
    expect(chatApiClient.delete).toHaveBeenCalledWith('/api/inbox/item%2F3', expect.anything())
  })

  it('changes delivery by opaque item id without retrying', async () => {
    const request = runOperation()
    vi.mocked(chatApiClient.patch).mockResolvedValueOnce({
      data: {
        item: 'item/3',
        branch: 'b1',
        seq: 3,
        deliver: 'next_call',
        status: 'queued',
        message: { text: 'hi' },
      },
    })
    await expect(setQueuedDelivery('item/3', 'now')).resolves.toEqual({
      id: 3,
      item: 'item/3',
      deliver: 'next_call',
      status: 'pending',
      message: { role: 'user', content: 'hi' },
    })
    expect(chatApiClient.patch).toHaveBeenCalledWith(
      '/api/inbox/item%2F3/delivery',
      { deliver: 'now' },
      expect.anything()
    )
    expect(request.mock.calls[0]?.[1]).toMatchObject({ retryCount: 0 })
  })
})

describe('AskUserQuestion', () => {
  const runOperation = () => {
    const request = vi.mocked(requestWithPolicy)
    request.mockReset()
    request.mockImplementation(async (op) => op(new AbortController().signal))
    return request
  }
  const answers = [{ selected: ['MySQL'] }, { selected: [], other: 'SQLite' }]
  const httpError = (status: number) => Object.assign(new Error(`HTTP ${status}`), { status })

  describe('answerQuestion', () => {
    it('posts native selections on /api/questions/{id}/answer with durable-answer retries', async () => {
      const request = runOperation()
      vi.mocked(chatApiClient.post).mockResolvedValueOnce({ data: {} })
      await expect(answerQuestion('q/1', answers)).resolves.toBe('accepted')
      expect(chatApiClient.post).toHaveBeenCalledWith(
        '/api/questions/q%2F1/answer',
        { selections: [{ labels: ['MySQL'] }, { labels: [], other: 'SQLite' }] },
        expect.anything()
      )
      expect(request).toHaveBeenCalledWith(
        expect.any(Function),
        expect.objectContaining({ retryCount: Infinity, retryMaxDelayMs: 5000 }),
        expect.any(AbortSignal)
      )
    })

    it('posts verdict only when kind is explicitly approval, never by option count', async () => {
      runOperation()
      const prompt = { options: [{ label: '允许' }, { label: '拒绝' }] }
      vi.mocked(chatApiClient.post).mockResolvedValue({ data: {} })
      await answerQuestion('q-approve', [{ selected: ['允许'] }], { kind: 'approval', prompt })
      expect(chatApiClient.post).toHaveBeenLastCalledWith(
        '/api/questions/q-approve/answer',
        { verdict: { approve: true, scope: 'session' } },
        expect.anything()
      )
      await answerQuestion('q-deny', [{ selected: ['拒绝'] }], { kind: 'approval', prompt })
      expect(chatApiClient.post).toHaveBeenLastCalledWith(
        '/api/questions/q-deny/answer',
        { verdict: { approve: false } },
        expect.anything()
      )
      // A two-option question with kind !== 'approval' still submits selections.
      await answerQuestion('q-regular', [{ selected: ['允许'] }], { kind: 'question', prompt })
      expect(chatApiClient.post).toHaveBeenLastCalledWith(
        '/api/questions/q-regular/answer',
        { selections: [{ labels: ['允许'] }] },
        expect.anything()
      )
    })

    it.each([404, 409])(
      'reports settled when the question is no longer pending (%i)',
      async (code) => {
        runOperation()
        vi.mocked(chatApiClient.post).mockRejectedValueOnce(httpError(code))
        await expect(answerQuestion('q-1', answers)).resolves.toBe('settled')
      }
    )

    it.each([400, 403, 500])('surfaces a %i to the caller', async (status) => {
      runOperation()
      vi.mocked(chatApiClient.post).mockRejectedValueOnce(httpError(status))
      await expect(answerQuestion('q-1', answers)).rejects.toThrow(`HTTP ${status}`)
    })

    it('surfaces a network failure to the caller', async () => {
      runOperation()
      vi.mocked(chatApiClient.post).mockRejectedValueOnce(new Error('network'))
      await expect(answerQuestion('q-1', answers)).rejects.toThrow('network')
    })
  })

  describe('reportQuestionPresence', () => {
    it('posts client, seq and state on /api/questions/{id}/presence without retrying', async () => {
      const request = runOperation()
      const presence = { client: 'tab', seq: 7, watching: true, engaged: false }
      vi.mocked(chatApiClient.post).mockResolvedValueOnce({ data: {} })
      await expect(reportQuestionPresence('q/1', presence)).resolves.toBeUndefined()
      expect(chatApiClient.post).toHaveBeenCalledWith(
        '/api/questions/q%2F1/presence',
        presence,
        expect.anything()
      )
      expect(request).toHaveBeenCalledWith(
        expect.any(Function),
        expect.objectContaining({ retryCount: 0 })
      )
    })
  })

  describe('fetchPendingQuestions', () => {
    const question = {
      id: 'q-1',
      tool_call_id: 'call_1',
      status: 'pending',
      expires_in_ms: 5000,
    }

    it('returns the pending questions of the encoded branch', async () => {
      runOperation()
      vi.mocked(chatApiClient.get).mockResolvedValueOnce({ data: { questions: [question] } })
      await expect(fetchPendingQuestions('branch/1')).resolves.toEqual([question])
      expect(chatApiClient.get).toHaveBeenCalledWith(
        '/api/branches/branch%2F1/questions',
        expect.anything()
      )
    })

    it.each([
      ['an empty list', { questions: [] }],
      ['a missing list', {}],
      ['a non-array list', { questions: 'nope' }],
      ['no body', undefined],
    ])('treats %s as none pending', async (_, data) => {
      runOperation()
      vi.mocked(chatApiClient.get).mockResolvedValueOnce({ data })
      await expect(fetchPendingQuestions('branch')).resolves.toEqual([])
    })

    it.each([404, 405, 503])(
      'treats %i (missing, older or unsupported) as none pending',
      async (status) => {
        runOperation()
        vi.mocked(chatApiClient.get).mockRejectedValueOnce(httpError(status))
        await expect(fetchPendingQuestions('branch')).resolves.toEqual([])
      }
    )

    it('surfaces other failures', async () => {
      runOperation()
      vi.mocked(chatApiClient.get).mockRejectedValueOnce(httpError(500))
      await expect(fetchPendingQuestions('branch')).rejects.toThrow('HTTP 500')
      vi.mocked(chatApiClient.get).mockRejectedValueOnce(httpError(403))
      await expect(fetchPendingQuestions('branch')).rejects.toThrow('HTTP 403')
    })
  })
})
