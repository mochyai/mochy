import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import axios, { type InternalAxiosRequestConfig } from 'axios'
import { createReplayTransport, type ReplayTransport } from './replayTransport'
import { event, sse, text } from './fixtures'
import type { RecordingEvent } from './types'

// Requirements under test (lenient playback of a real recorded turn):
// - a write the recording never saw answers 200 {} and is reported, never stops playback
// - a write whose body differs from the recorded one is served from the recording,
//   reported, and never stops playback
// - a read the recording never saw stays 404 and is reported
// - a stream matches by path alone, each recorded stream used once
// - a request or stream the complete recording holds no answer for fails as a
//   network error when the recording ends, never hangs
// - a stream that failed on the network fails again as a TypeError, which the client resumes
// - a turn plays from its client_snapshot: its ui_action and stream run on the recorded clock
// - lenient is off by default: the strict rules still stop playback

let transport: ReplayTransport | undefined
let errors: string[]
let unrecorded: string[]
beforeEach(() => {
  vi.useFakeTimers({ now: 0 })
  errors = []
  unrecorded = []
})
afterEach(() => {
  transport?.dispose()
  transport = undefined
  vi.useRealTimers()
})

let sequence = 0
const at = (offset: number, extra: Partial<RecordingEvent>) =>
  event({ id: `e${++sequence}`, sequence, offset_ms: offset, ...extra })
const snapshot = () => at(0, { kind: 'client_snapshot', meta: { state: {}, api: [] } })
const exchange = (offset: number, method: string, url: string, connection: string, body?: string) =>
  at(offset, {
    kind: 'api_request',
    connection_id: connection,
    meta: { method, url },
    ...(body === undefined ? {} : { body: text(body) }),
  })
const answer = (offset: number, connection: string, body: string, status = 200) =>
  at(offset, {
    kind: 'api_response',
    connection_id: connection,
    body: text(body),
    meta: { status },
  })
const run = sse({ type: 'RUN_STARTED', runId: 'r1' }) + sse({ type: 'RUN_FINISHED' })
/** A chat stream: open, response, one chunk, end. */
const stream = (offset: number, url: string, connection: string, method = 'GET') => [
  at(offset, { kind: 'stream_open', connection_id: connection, meta: { method, url } }),
  at(offset + 10, {
    kind: 'stream_response',
    connection_id: connection,
    meta: { status: 200, content_type: 'text/event-stream' },
  }),
  at(offset + 20, { kind: 'stream_chunk', connection_id: connection, body: text(run) }),
  at(offset + 30, { kind: 'stream_end', connection_id: connection, meta: { error: '' } }),
]

function open(events: RecordingEvent[], lenient = true) {
  transport = createReplayTransport(
    { schema_version: 1, events: [snapshot(), ...events] },
    () => Date.now(),
    (error) => errors.push(error),
    { lenient, unrecorded: (key) => unrecorded.push(key) }
  )
  return transport
}
const call = (method: string, url: string, data?: unknown) =>
  transport!.adapter({ method, url, data, headers: {} } as InternalAxiosRequestConfig)
/** The outcome of a request once the logical clock has run `by` ms. */
async function outcome<T>(request: Promise<T>, by = 1000) {
  const result = request.then(
    (value) => ({ value }),
    (error: unknown) => ({ error })
  )
  await vi.advanceTimersByTimeAsync(by)
  return Promise.race([result, Promise.resolve('pending' as const)])
}
async function read(response: Response) {
  const reader = response.body!.getReader()
  const decoder = new TextDecoder()
  let body = ''
  for (;;) {
    const { done, value } = await reader.read()
    if (done) return body
    body += decoder.decode(value, { stream: true })
  }
}

describe('lenient playback', () => {
  it('a write the recording never saw answers 200 {} and is reported once', async () => {
    open([exchange(100, 'GET', '/api/models', 'm'), answer(110, 'm', '[]')])
    const first = await outcome(call('post', '/api/questions/q1/presence', '{"watching":true}'))
    expect(first).toMatchObject({ value: { status: 200, data: {} } })
    await outcome(call('post', '/api/questions/q1/presence', '{"watching":false}'))
    expect(unrecorded).toEqual(['POST /api/questions/q1/presence'])
    expect(errors).toEqual([])
    expect(transport!.halted).toBe(false)
  })

  it('a write with a different body is served from the recording and reported', async () => {
    open([
      exchange(100, 'PATCH', '/api/branches/b1', 'w', '{"pinned":true}'),
      answer(120, 'w', '{"ok":true}'),
    ])
    const result = await outcome(call('patch', '/api/branches/b1', '{"pinned":false}'))
    expect(result).toMatchObject({ value: { status: 200, data: { ok: true } } })
    expect(unrecorded).toHaveLength(1)
    expect(unrecorded[0]).toContain('PATCH /api/branches/b1（请求体')
    expect(errors).toEqual([])
  })

  it('a stream that failed on the network fails again as a TypeError, so the client resumes', async () => {
    const [opened, response, chunk] = stream(100, '/api/branches/b1/events?run=r1', 'c')
    const failed = (error: string, connection: string) => [
      { ...opened!, id: `${connection}o`, connection_id: connection },
      { ...response!, id: `${connection}r`, connection_id: connection },
      { ...chunk!, id: `${connection}c`, connection_id: connection },
      at(140, { kind: 'stream_end', connection_id: connection, meta: { error } }),
    ]
    open([...failed('TypeError: Load failed', 'n'), ...failed('Error: boom', 'x')])
    const openEvents = () =>
      transport!.fetch('http://localhost/api/branches/b1/events?run=r1').then(read)
    const network = await outcome(openEvents())
    const other = await outcome(openEvents())
    expect(network).toMatchObject({ error: expect.any(TypeError) })
    expect((network as { error: Error }).error.message).toBe('Load failed')
    expect((other as { error: Error }).error).not.toBeInstanceOf(TypeError)
    expect((other as { error: Error }).error.message).toBe('Error: boom')
  })

  it('a read the recording never saw stays 404 and is reported', async () => {
    open([])
    const result = await outcome(call('get', '/api/new-panel'))
    expect(result).toMatchObject({ error: { response: { status: 404 } } })
    expect(unrecorded).toEqual(['GET /api/new-panel'])
    expect(errors).toEqual([])
  })

  it('a stream matches by path alone, each recorded one used once', async () => {
    open([
      ...stream(100, '/api/branches/b1/events?run=r1', 'a', 'GET'),
      ...stream(200, '/api/branches/b1/events?from=round', 'b', 'GET'),
    ])
    const url = 'http://localhost/api/branches/b1/events?run=r2'
    const first = await outcome(transport!.fetch(url).then(read), 1000)
    const second = await outcome(transport!.fetch(url).then(read), 1000)
    expect(first).toEqual({ value: run })
    expect(second).toEqual({ value: run })
    // Both recorded streams are used: a third gets the silent stream, unreported.
    const third = await outcome(transport!.fetch(url), 0)
    expect(third).toMatchObject({ value: { status: 200 } })
    expect(unrecorded).toEqual([])
    expect(errors).toEqual([])
  })

  it('a run admission POST whose body differs from the recorded one still returns its response', async () => {
    const recorded = { key: 'k1', message: { content: 'recorded' }, reject_busy: true }
    open([
      exchange(100, 'POST', '/api/branches/b1/messages', 'k', JSON.stringify(recorded)),
      answer(120, 'k', '{"run":"r1","tree":"t1","branch":"b1","queued":false}', 202),
    ])
    const body = JSON.stringify({ key: 'k2', message: { content: 'hi' }, reject_busy: true })
    const result = await outcome(call('post', '/api/branches/b1/messages', body))
    expect(result).toMatchObject({
      value: { status: 202, data: { run: 'r1', tree: 't1', branch: 'b1', queued: false } },
    })
    expect(unrecorded).toHaveLength(1)
    expect(errors).toEqual([])
  })

  it('a write fetch the recording never saw answers 200 {} and is reported', async () => {
    open([])
    const response = await outcome(
      transport!.fetch('http://localhost/api/trees', { method: 'POST', body: '{}' })
    )
    expect(response).toMatchObject({ value: { status: 200 } })
    expect(unrecorded).toEqual(['POST /api/trees'])
    expect(errors).toEqual([])
  })

  it('a request without a recorded answer fails as a network error when the recording ends', async () => {
    // Recorded in flight when the turn was sealed at 900.
    open([exchange(100, 'GET', '/api/branches/b1/messages', 'h'), at(900, { kind: 'ui_action' })])
    const request = call('get', '/api/branches/b1/messages')
    expect(await outcome(request, 899)).toBe('pending')
    const result = await outcome(request, 1)
    expect(result).toMatchObject({ error: { code: 'ERR_NETWORK' } })
    expect(axios.isAxiosError((result as { error: unknown }).error)).toBe(true)
    expect(errors).toEqual([])
  })

  it('a stream without a recorded answer fails as a network error when the recording ends', async () => {
    open([
      at(100, {
        kind: 'stream_open',
        connection_id: 'k',
        meta: { method: 'GET', url: '/api/branches/b1/events?run=r1' },
      }),
      at(900, { kind: 'ui_action' }),
    ])
    const request = transport!.fetch('http://localhost/api/branches/b1/events?run=r1')
    expect(await outcome(request, 899)).toBe('pending')
    const result = await outcome(request, 1)
    expect(result).toMatchObject({ error: expect.any(TypeError) })
    expect(errors).toEqual([])
  })

  it('a turn plays from its snapshot: the action, then admission and stream, on the recorded clock', async () => {
    const turn = open([
      at(50, { kind: 'ui_action', meta: { action: 'sendMessage', args: ['hi'] } }),
      exchange(
        60,
        'POST',
        '/api/branches/b1/messages',
        'a',
        '{"key":"k1","message":{"content":"hi"}}'
      ),
      answer(80, 'a', '{"run":"r1","tree":"t1","branch":"b1","queued":false}', 202),
      ...stream(100, '/api/branches/b1/events?run=r1', 'k'),
    ])
    const sent: Array<[string, number]> = []
    let reply: Promise<string> | undefined
    turn.inputs({
      action: (name) => {
        sent.push([name, Date.now()])
        reply = call('post', '/api/branches/b1/messages', '{"key":"k2","message":{"content":"hi"}}')
          .then(() => turn.fetch('http://localhost/api/branches/b1/events?run=r1'))
          .then(read)
      },
    })
    await vi.advanceTimersByTimeAsync(200)
    expect(sent).toEqual([['sendMessage', 50]])
    await expect(reply).resolves.toBe(run)
    expect(errors).toEqual([])
  })
})

describe('strict playback is the default', () => {
  it('a write the recording never saw stops playback', async () => {
    open([], false)
    const result = await outcome(call('post', '/api/questions/q1/presence', '{}'))
    expect(result).toMatchObject({ error: expect.any(Error) })
    expect(errors).toEqual([
      '回放与录制不一致：POST /api/questions/q1/presence（录制里没有这个请求）',
    ])
    expect(transport!.halted).toBe(true)
  })

  it('a write with a different body stops playback', async () => {
    open(
      [
        exchange(100, 'PATCH', '/api/branches/b1', 'w', '{"pinned":true}'),
        answer(120, 'w', '{"ok":true}'),
      ],
      false
    )
    await outcome(call('patch', '/api/branches/b1', '{"pinned":false}'))
    expect(errors).toHaveLength(1)
    expect(errors[0]).toContain('请求体')
  })

  it('a read without a recorded answer stays in flight', async () => {
    open(
      [exchange(100, 'GET', '/api/branches/b1/messages', 'h'), at(900, { kind: 'ui_action' })],
      false
    )
    expect(await outcome(call('get', '/api/branches/b1/messages'), 5000)).toBe('pending')
    expect(errors).toEqual([])
  })
})
