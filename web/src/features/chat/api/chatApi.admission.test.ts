import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { upcast } from '@/shared/api/sse/mochyProfile'
import type { TurnInput } from '@/features/chat/wire'
import { chatApiClient } from '@/shared/api/base'
import { ApiClientError } from '@/shared/api/errors'
import { notifyAccountReset } from '@/shared/lib/accountReset'
import { answerQuestion, cancelRunAdmission, streamChatMessage } from '@/features/chat/api/chatApi'

vi.mock('@/shared/api/base', () => ({
  chatApiClient: { post: vi.fn() },
  getRuntimeApiUrl: (path: string) => 'http://test-api' + path,
  isAuthEnabled: false,
  notifyUnauthorized: vi.fn(),
}))

const sseResponse = (...events: object[]) =>
  new Response(events.map((event) => 'data: ' + JSON.stringify(event) + '\n\n').join(''), {
    headers: { 'content-type': 'text/event-stream' },
  })
const admitted = {
  data: { tree: 'tree-1', branch: 'branch-1', run: 'run-1', queued: false, replayed: false },
}
const started = {
  type: 'RUN_STARTED' as const,
  threadId: 'tree-1',
  runId: 'run-1',
  sessionId: 'branch-1',
}
const finished = { type: 'RUN_FINISHED', threadId: 'tree-1', runId: 'run-1' }
const operation = (): TurnInput => ({
  runId: 'run-1',
  threadId: 'tree-1',
  sessionId: 'session-1',
  continue: true,
  messages: [],
  agent: { kind: 'temporary', chat: false, model: 'model-1' },
})
const httpStatus = (status: number) =>
  new ApiClientError({
    kind: 'http',
    status,
    message: `HTTP ${status}`,
    retryable: status === 429 || status >= 500,
  })

describe('run admission retries', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.mocked(chatApiClient.post).mockReset()
  })
  afterEach(() => {
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  it.each([
    ['ordinary turn', {}, '/api/branches/session-1/messages'],
    ['continue', { continue: true }, '/api/branches/session-1/continue'],
    ['compact', { compact: true }, '/api/branches/session-1/compact'],
    ['regenerate', { regenerate: true }, '/api/branches/session-1/regenerate'],
    ['branch', { branchParentMessageId: 9 }, '/api/trees/tree-1/fork'],
    ['root branch', { branchFromRoot: true }, '/api/trees/tree-1/fork'],
  ])('retries %s with the same frozen payload and run identity', async (_, mode, expectedUrl) => {
    const input: TurnInput = {
      ...operation(),
      continue: undefined,
      messages: [{ role: 'user', content: 'hi' }],
      ...mode,
    }
    const post = vi
      .mocked(chatApiClient.post)
      .mockRejectedValueOnce(httpStatus(503))
      .mockRejectedValueOnce(new TypeError('connection reset'))
      .mockResolvedValueOnce(admitted)
    const fetch = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(sseResponse(started, finished))
    const onRetry = vi.fn()
    const done = streamChatMessage(input, { onRetry })
    if (input.agent?.kind === 'temporary') input.agent.model = 'changed-after-click'
    await vi.advanceTimersByTimeAsync(3000)
    await done
    expect(post).toHaveBeenCalledTimes(3)
    expect(post.mock.calls.every(([url]) => url === expectedUrl)).toBe(true)
    const bodies = post.mock.calls.map(([, body]) => JSON.stringify(body))
    expect(new Set(bodies).size).toBe(1)
    expect(post.mock.calls[0]?.[1]).toMatchObject({
      key: 'run-1',
      agent: expect.objectContaining({ model: 'model-1' }),
    })
    expect(fetch).toHaveBeenCalledTimes(1)
    expect(fetch.mock.calls[0]?.[0]).toBe(
      'http://test-api/api/branches/branch-1/events?profile=3&remnant=1&run=run-1'
    )
    expect(onRetry).toHaveBeenCalledTimes(2)
  })

  it.each([502, 503, 504])('waits through HTTP %i before acceptance', async (status) => {
    const post = vi
      .mocked(chatApiClient.post)
      .mockRejectedValueOnce(httpStatus(status))
      .mockResolvedValueOnce(admitted)
    vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(sseResponse(started, finished))
    const done = streamChatMessage(operation(), {})
    await vi.advanceTimersByTimeAsync(1000)
    await done
    expect(post).toHaveBeenCalledTimes(2)
  })

  it.each([400, 401, 403, 409, 429, 500])('does not retry HTTP %i', async (status) => {
    const post = vi.mocked(chatApiClient.post).mockRejectedValueOnce(httpStatus(status))
    await expect(streamChatMessage(operation(), {})).rejects.toMatchObject({ status })
    expect(post).toHaveBeenCalledTimes(1)
    expect(vi.getTimerCount()).toBe(0)
  })

  it('retries Step-2 SSE before RUN_STARTED without re-POSTing Step 1, never after RUN_STARTED', async () => {
    const post = vi.mocked(chatApiClient.post).mockResolvedValueOnce(admitted)
    const fetch = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(sseResponse())
      .mockResolvedValueOnce(sseResponse(started))
    const onEvent = vi.fn()
    const done = streamChatMessage(operation(), { onEvent })
    const rejection = expect(done).rejects.toThrow('流式连接中断')
    await vi.advanceTimersByTimeAsync(1000)
    await rejection
    expect(post).toHaveBeenCalledTimes(1)
    expect(fetch).toHaveBeenCalledTimes(2)
    expect(onEvent).toHaveBeenCalledExactlyOnceWith(upcast(started), undefined)
    expect(vi.getTimerCount()).toBe(0)
  })

  it.each([false, true])(
    'keeps an open stream pending across a pause and delivers each delta once (keepalive=%s)',
    async (keepalive) => {
      vi.mocked(chatApiClient.post).mockResolvedValueOnce(admitted)
      let stream!: ReadableStreamDefaultController<Uint8Array>
      const body = new ReadableStream<Uint8Array>({
        start(controller) {
          stream = controller
        },
      })
      const response = new Response(body, { headers: { 'content-type': 'text/event-stream' } })
      const fetch = vi.spyOn(globalThis, 'fetch').mockResolvedValue(response)
      const write = (frame: string) => stream.enqueue(new TextEncoder().encode(frame))
      const send = (event: object) => write(`data: ${JSON.stringify(event)}\n\n`)
      const deltas: string[] = []
      const onDone = vi.fn()
      const onError = vi.fn()
      const done = streamChatMessage(operation(), {
        onEvent(event) {
          if (event.type === 'TEXT_MESSAGE_CONTENT') deltas.push(event.delta)
        },
        onDone,
        onError,
      })
      send(started)
      send({ type: 'TEXT_MESSAGE_START', messageId: 'm', role: 'assistant' })
      send({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm', delta: 'first' })
      await vi.advanceTimersByTimeAsync(0)
      expect(deltas).toEqual(['first'])

      // Same open reader, either receiving the server's comment frames or no bytes at all.
      for (let i = 0; i < 6; i++) {
        await vi.advanceTimersByTimeAsync(2000)
        if (keepalive) write(': keepalive\n\n')
      }
      expect(onDone).not.toHaveBeenCalled()
      expect(onError).not.toHaveBeenCalled()
      expect(deltas).toEqual(['first'])
      send({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm', delta: 'second' })
      send({ type: 'TEXT_MESSAGE_END', messageId: 'm' })
      send(finished)
      stream.close()
      await done
      expect(fetch).toHaveBeenCalledTimes(1)
      expect(deltas).toEqual(['first', 'second'])
      expect(onDone).toHaveBeenCalledTimes(1)
      expect(onError).not.toHaveBeenCalled()
    }
  )

  it('bounds repeated empty HTTP 200 EOFs before RUN_STARTED instead of retrying forever', async () => {
    const post = vi.mocked(chatApiClient.post).mockResolvedValueOnce(admitted)
    const fetch = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => sseResponse())
    const done = streamChatMessage(operation(), {})
    const rejection = expect(done).rejects.toThrow('流式连接中断')
    await vi.advanceTimersByTimeAsync(15_000)
    await rejection
    expect(post).toHaveBeenCalledTimes(1)
    expect(fetch).toHaveBeenCalledTimes(3)
  })

  it('recovers a lost ordinary-send response as the original queued receipt', async () => {
    const nativeQueued = {
      tree: 'tree-queued',
      branch: 'session-queued',
      item: 'item-42',
      queued: true,
      replayed: false,
      seq: 42,
      key: 'run-1',
      status: 'queued',
      deliver: 'next_call',
      message: { text: 'hello' },
    }
    const post = vi
      .mocked(chatApiClient.post)
      .mockRejectedValueOnce(new TypeError('response lost'))
      .mockResolvedValueOnce({ data: nativeQueued })
    const onQueued = vi.fn(),
      onEvent = vi.fn(),
      onDone = vi.fn(),
      onError = vi.fn()
    // The retried POST is taken once: one acceptance, before the queued receipt.
    const onAccepted = vi.fn(() => expect(onQueued).not.toHaveBeenCalled())
    const done = streamChatMessage(
      { ...operation(), continue: undefined, messages: [{ role: 'user', content: 'hello' }] },
      { onQueued, onEvent, onDone, onError, onAccepted }
    )
    await vi.advanceTimersByTimeAsync(1000)
    await done
    expect(post).toHaveBeenCalledTimes(2)
    expect(onAccepted).toHaveBeenCalledExactlyOnceWith({
      tree: 'tree-queued',
      branch: 'session-queued',
      queued: true,
    })
    expect(JSON.stringify(post.mock.calls[0]?.[1])).toBe(JSON.stringify(post.mock.calls[1]?.[1]))
    expect(onQueued).toHaveBeenCalledExactlyOnceWith({
      threadId: 'tree-queued',
      sessionId: 'session-queued',
      id: 42,
      item: 'item-42',
      submission_id: 'run-1',
      status: 'pending',
      deliver: 'next_call',
      message: { role: 'user', content: 'hello' },
    })
    expect(onEvent).not.toHaveBeenCalled()
    expect(onDone).not.toHaveBeenCalled()
    expect(onError).not.toHaveBeenCalled()
    expect(vi.getTimerCount()).toBe(0)
  })

  it('does not retry a terminal business RUN_ERROR', async () => {
    vi.mocked(chatApiClient.post).mockResolvedValueOnce(admitted)
    const fetch = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      sseResponse({
        type: 'RUN_ERROR',
        message: 'operation rejected',
        code: 'CONFLICT',
      })
    )
    const onDone = vi.fn()
    await streamChatMessage(operation(), { onDone })
    expect(fetch).toHaveBeenCalledTimes(1)
    expect(onDone).toHaveBeenCalledOnce()
  })

  it('does not retry when the transport breaks after a terminal event', async () => {
    vi.mocked(chatApiClient.post).mockResolvedValueOnce(admitted)
    let reads = 0
    const fetch = vi.spyOn(globalThis, 'fetch').mockResolvedValue({
      ok: true,
      body: {
        getReader: () => ({
          read: async () => {
            if (reads++ === 0)
              return {
                done: false,
                value: new TextEncoder().encode(
                  'data: ' + JSON.stringify({ type: 'RUN_ERROR', message: 'rejected' }) + '\n\n'
                ),
              }
            throw new TypeError('connection reset')
          },
        }),
      },
    } as unknown as Response)
    const onDone = vi.fn()
    await expect(streamChatMessage(operation(), { onDone })).rejects.toMatchObject({
      kind: 'network',
    })
    expect(fetch).toHaveBeenCalledTimes(1)
    expect(onDone).toHaveBeenCalledOnce()
  })

  it('cancels immediately while waiting and never resubmits', async () => {
    const post = vi.mocked(chatApiClient.post).mockRejectedValue(httpStatus(503))
    const abort = new AbortController()
    const done = streamChatMessage(operation(), {}, abort.signal)
    const rejection = expect(done).rejects.toMatchObject({ kind: 'abort' })
    await vi.advanceTimersByTimeAsync(0)
    abort.abort()
    await rejection
    await vi.advanceTimersByTimeAsync(6000)
    expect(post).toHaveBeenCalledTimes(1)
    expect(vi.getTimerCount()).toBe(0)
  })

  it('retries exact cancellation through an outage until its durable receipt', async () => {
    const post = vi
      .mocked(chatApiClient.post)
      .mockReset()
      .mockRejectedValueOnce(httpStatus(503))
      .mockRejectedValueOnce(new TypeError('offline'))
      .mockResolvedValueOnce({ data: undefined })
    const cancellation = cancelRunAdmission('run/id-1')
    await vi.advanceTimersByTimeAsync(3000)
    await cancellation
    expect(post).toHaveBeenCalledTimes(3)
    for (const [url, body] of post.mock.calls) {
      expect(url).toBe('/api/runs/stop')
      expect(body).toEqual({ key: 'run/id-1' })
    }
  })

  it('does not retry a conflicting cancellation identity', async () => {
    const post = vi.mocked(chatApiClient.post).mockReset().mockRejectedValue(httpStatus(409))
    await expect(cancelRunAdmission('run-1')).rejects.toMatchObject({ status: 409 })
    expect(post).toHaveBeenCalledTimes(1)
  })

  it('requires stable run identity for admission retries', async () => {
    const post = vi.mocked(chatApiClient.post).mockRejectedValue(new TypeError('offline'))
    await expect(streamChatMessage({ ...operation(), runId: undefined }, {})).rejects.toMatchObject(
      { kind: 'network' }
    )
    expect(post).toHaveBeenCalledTimes(1)
  })

  it('aborts unbounded retryCount: Infinity loops immediately on account reset', async () => {
    const post = vi.mocked(chatApiClient.post).mockRejectedValue(httpStatus(503))

    const cancelTask = cancelRunAdmission('run-logout-1')
    const answerTask = answerQuestion('q-logout-1', [{ selected: ['Yes'] }])
    const streamTask = streamChatMessage(operation(), {})

    const cancelRej = expect(cancelTask).rejects.toMatchObject({ kind: 'abort' })
    const answerRej = expect(answerTask).rejects.toMatchObject({ kind: 'abort' })
    const streamRej = expect(streamTask).rejects.toMatchObject({ kind: 'abort' })

    await vi.advanceTimersByTimeAsync(0)
    const callsBeforeReset = post.mock.calls.length
    notifyAccountReset()

    await Promise.all([cancelRej, answerRej, streamRej])
    await vi.advanceTimersByTimeAsync(10_000)
    expect(post.mock.calls.length).toBe(callsBeforeReset)
    expect(vi.getTimerCount()).toBe(0)
  })
})
