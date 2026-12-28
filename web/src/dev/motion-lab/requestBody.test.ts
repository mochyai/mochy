import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { chatApiClient } from '@/shared/api/base'
import { nativeTransport, setTransport, transportFetch } from '@/shared/api/transport'
import {
  encodeBytes,
  REDACTED,
  requestKey,
  type RecordingBundle,
  type RecordingEvent,
} from './types'
import { createReplayTransport, type ReplayTransport } from './replayTransport'
import { bodyMismatch } from './requestBody'

// Requirements under test (client replay, request bodies):
// - every non-GET request, axios and fetch, is compared with the recorded body
// - only values the replayed page cannot reproduce are ignored (admission key,
//   client_id, presence client/seq, masked credentials)
// - the same request passes; a changed message, agent parameter, fork/regenerate
//   target, mount, channel switch or queue option stops playback at the first
//   difference, through the existing report
// - standing entries and recordings without a body are not compared

type NativeAdmitBody = Record<string, unknown>

const admit = (over: NativeAdmitBody = {}): NativeAdmitBody => ({
  key: 'admit_recorded',
  client_id: 'client_recorded',
  message: { content: '你好' },
  agent: { model: 'deepseek-v4.1-flash', thinking: 'off' },
  reject_busy: true,
  ...over,
})

// The same run as a replayed page posts it: fresh admission key and client_id.
const replayed = (over: NativeAdmitBody = {}): NativeAdmitBody =>
  admit({
    key: 'admit_replayed',
    client_id: 'client_replayed',
    ...over,
  })

const text = (value: unknown) => JSON.stringify(value)

describe('bodyMismatch', () => {
  const SEND = '/api/branches/b_1/messages'
  const NEW_TREE = '/api/trees'
  const FORK = '/api/trees/tree_1/fork'
  const SEND_NOW = '/api/branches/b_1/send-now'
  const CONTINUE = '/api/branches/b_1/continue'
  const REGENERATE = '/api/branches/b_1/regenerate'

  it.each([NEW_TREE, FORK, SEND, SEND_NOW, CONTINUE, REGENERATE])(
    'treats fresh key and client_id as the recorded run on %s',
    (path) => {
      expect(bodyMismatch(path, text(replayed()), text(admit()))).toBeUndefined()
    }
  )

  it('stops at a changed message content or parts', () => {
    const edited = replayed({ message: { content: '您好' } })
    expect(bodyMismatch(SEND, text(edited), text(admit()))).toBe(
      '.message.content：发送 "您好"，录制 "你好"'
    )
    const recordedParts = admit({
      message: { parts: [{ t: 'text', text: '你好' }] },
    })
    const moreParts = replayed({
      message: {
        parts: [
          { t: 'text', text: '你好' },
          { t: 'image', key: 'u/o/images/a.png', mime: 'image/png' },
        ],
      },
    })
    expect(bodyMismatch(SEND, text(moreParts), text(recordedParts))).toBe(
      '.message.parts.length：发送 2，录制 1'
    )
    // A recording made before parts keeps its images in a retired field: a replay
    // that drops them still differs.
    const recordedRetired = admit({
      message: {
        content: '',
        user_input_multi_content: [{ type: 'image_url', image: { base64data: 'QUJD' } }],
      },
    })
    expect(
      bodyMismatch(SEND, text(replayed({ message: { content: '' } })), text(recordedRetired))
    ).toBeDefined()
    // Parts that are not a list are refused by the server, so they are no empty parts.
    const notAList = replayed({ message: { content: '', parts: { t: 'image', key: 'k' } } })
    expect(
      bodyMismatch(SEND, text(notAList), text(admit({ message: { content: '' } })))
    ).toBeDefined()
    // An empty list is what the server reads as none.
    const emptyList = replayed({ message: { content: '你好', parts: [] } })
    expect(bodyMismatch(SEND, text(emptyList), text(admit()))).toBeUndefined()
  })

  it('stops at changed agent parameters', () => {
    const model = replayed({
      agent: { model: 'gpt-4o-mini', thinking: 'off' },
    })
    expect(bodyMismatch(SEND, text(model), text(admit()))).toBe(
      '.agent.model：发送 "gpt-4o-mini"，录制 "deepseek-v4.1-flash"'
    )
    const thinking = replayed({
      agent: { model: 'deepseek-v4.1-flash', thinking: 'high' },
    })
    expect(bodyMismatch(SEND, text(thinking), text(admit()))).toBe(
      '.agent.thinking：发送 "high"，录制 "off"'
    )
  })

  it('reads a recorded thinking switch as the level it meant', () => {
    for (const [sent, recordedSwitch] of [
      ['off', false],
      ['high', true],
    ] as const) {
      const replay = replayed({
        agent: { model: 'deepseek-v4.1-flash', thinking: sent },
      })
      const recording = admit({
        agent: { model: 'deepseek-v4.1-flash', thinking: recordedSwitch },
      })
      expect(bodyMismatch(SEND, text(replay), text(recording))).toBeUndefined()
    }
  })

  it('stops at a changed fork, regenerate, mount, or queue option', () => {
    const forkRecorded = text(admit({ from_no: 13 }))
    expect(bodyMismatch(FORK, text(replayed({ from_no: 12 })), forkRecorded)).toBe(
      '.from_no：发送 12，录制 13'
    )
    expect(bodyMismatch(FORK, text(replayed({ from_root: true })), text(admit()))).toBe(
      '.from_root：发送 true，录制 无'
    )
    expect(
      bodyMismatch(FORK, text(replayed({ from: 'node_2' })), text(admit({ from: 'node_1' })))
    ).toBe('.from：发送 "node_2"，录制 "node_1"')
    expect(
      bodyMismatch(
        REGENERATE,
        text(replayed({ tree: 'tree_1', at_no: 5 })),
        text(admit({ tree: 'tree_1', at_no: 4 }))
      )
    ).toBe('.at_no：发送 5，录制 4')
    // Explicit "" unmounts, whereas omitted keeps the current mount.
    expect(bodyMismatch(SEND, text(replayed({ mount: '' })), text(admit()))).toBe(
      '.mount：发送 ""，录制 无'
    )
    expect(
      bodyMismatch(
        SEND,
        text(replayed({ key: 'sub-1', queue: true, deliver: 'run_end', reject_busy: false })),
        text(admit({ key: 'sub-1', queue: true, deliver: 'next_call', reject_busy: false }))
      )
    ).toBe('.deliver：发送 "run_end"，录制 "next_call"')
    // Queued turns keep `key` (submission id) because replay scripts it via client_value.
    expect(
      bodyMismatch(
        SEND,
        text(replayed({ key: 'sub-other', queue: true, deliver: 'next_call', reject_busy: false })),
        text(admit({ key: 'sub-1', queue: true, deliver: 'next_call', reject_busy: false }))
      )
    ).toBe('.key：发送 "sub-other"，录制 "sub-1"')
    expect(bodyMismatch(SEND, text(replayed({ reject_busy: false })), text(admit()))).toBe(
      '.reject_busy：发送 无，录制 true'
    )
  })

  it('stops at a continue that switches channels or picks a different channel', () => {
    const base = { key: 'k1', agent: { model: 'deepseek-v4.1-flash' } }
    expect(
      bodyMismatch(CONTINUE, text({ ...base, key: 'k2', switch_channel: true }), text(base))
    ).toBe('.switch_channel：发送 true，录制 无')
    expect(
      bodyMismatch(
        CONTINUE,
        text({ ...base, key: 'k2', switch_channel: true, channel: 'p2' }),
        text({ ...base, switch_channel: true, channel: 'p3' })
      )
    ).toBe('.channel：发送 "p2"，录制 "p3"')
  })

  it("ignores AskUserQuestion presence's per-tab client id and counter, not its state", () => {
    const path = '/api/questions/q_1/presence'
    const recorded = text({ client: 'tab-a', seq: 7, watching: true, engaged: false })
    expect(
      bodyMismatch(
        path,
        text({ client: 'tab-b', seq: 1, watching: true, engaged: false }),
        recorded
      )
    ).toBeUndefined()
    expect(
      bodyMismatch(
        path,
        text({ client: 'tab-b', seq: 1, watching: false, engaged: false }),
        recorded
      )
    ).toBe('.watching：发送 false，录制 true')
  })

  it('compares credentials as the recording masked them, everything else as sent', () => {
    const path = '/api/channels'
    const recorded = text({ name: 'ark', api_key: REDACTED })
    expect(bodyMismatch(path, text({ name: 'ark', api_key: 'sk-live' }), recorded)).toBeUndefined()
    expect(bodyMismatch(path, text({ name: 'qianfan', api_key: 'sk-live' }), recorded)).toBe(
      '.name：发送 "qianfan"，录制 "ark"'
    )
  })

  it('compares a body that is not JSON as text, and an empty body as null', () => {
    expect(bodyMismatch('/api/x', 'raw', 'raw')).toBeUndefined()
    expect(bodyMismatch('/api/x', 'raw', 'other')).toBe('.：发送 "raw"，录制 "other"')
    expect(bodyMismatch('/api/x', 'null', 'null')).toBeUndefined()
  })
})

describe('client replay compares non-GET request bodies', () => {
  let transport: ReplayTransport | undefined
  let errors: string[]
  let native: ReturnType<typeof vi.fn>
  let sequence = 0

  beforeEach(() => {
    vi.useFakeTimers({ now: 0 })
    errors = []
    native = vi.fn(() => Promise.reject(new Error('native request')))
    nativeTransport.adapter = native
    nativeTransport.fetch = native
  })
  afterEach(() => {
    transport?.dispose()
    transport = undefined
    setTransport()
    vi.useRealTimers()
    expect(native).not.toHaveBeenCalled()
  })

  const event = (
    kind: RecordingEvent['kind'],
    at: number,
    connection: string | undefined,
    meta: Record<string, unknown>,
    body?: string
  ): RecordingEvent => ({
    id: `e${++sequence}`,
    recording_id: 'r',
    source: 'client',
    kind,
    connection_id: connection,
    sequence,
    at: new Date(at).toISOString(),
    offset_ms: at,
    ...(body === undefined ? {} : { body: encodeBytes(new TextEncoder().encode(body)) }),
    meta,
  })
  const exchange = (method: string, url: string, body?: string, repeat = false) => {
    const id = `api-${++sequence}`
    const key = requestKey(method, url)
    return [
      event('api_request', 100, id, { url, method, key, ...(repeat ? { repeat } : {}) }, body),
      event('api_response', 150, id, { url, status: 200 }, '{"ok":true}'),
    ]
  }
  const fetchPost = (url: string, body?: string) => [
    event('stream_open', 100, 'post', { url, method: 'POST' }, body),
    event('stream_response', 120, 'post', { status: 202, content_type: 'application/json' }),
    event('stream_chunk', 130, 'post', {}, '{"run":"r1","tree":"tree_1","branch":"b_1"}'),
    event('stream_end', 140, 'post', { error: '' }),
  ]
  const SEND = '/api/branches/b_1/messages'
  const FORK = '/api/trees/tree_1/fork'
  const ANSWER = '/api/questions/q_1/answer'
  const MODEL_SETTINGS = '/api/model/settings'
  function start(...events: RecordingEvent[][]) {
    const bundle: RecordingBundle = {
      schema_version: 1,
      events: [event('client_snapshot', 0, undefined, { state: {} }), ...events.flat()],
    }
    transport = createReplayTransport(
      bundle,
      () => Date.now(),
      (error) => errors.push(error)
    )
    transport.install()
    return transport
  }
  async function outcome<T>(request: Promise<T>, by = 1000) {
    const result = request.then(
      (value) => ({ value }),
      (error: unknown) => ({ error: String(error) })
    )
    await vi.advanceTimersByTimeAsync(by)
    return result
  }
  const sendFetch = (url: string, input: NativeAdmitBody) =>
    transportFetch(`http://localhost${url}`, { method: 'POST', body: text(input) })

  it('axios: the recorded admission runs; a changed message stops there, once', async () => {
    start(exchange('POST', SEND, text(admit())))
    const same = await outcome(chatApiClient.post(SEND, replayed()))
    expect(same).toMatchObject({ value: { status: 200, data: { ok: true } } })
    expect(errors).toEqual([])

    transport!.dispose()
    start(exchange('POST', SEND, text(admit())))
    const edited = replayed({ message: { content: '您好' } })
    const changed = await outcome(chatApiClient.post(SEND, edited))
    const message = `回放与录制不一致：POST ${SEND} 请求体 .message.content：发送 "您好"，录制 "你好"`
    expect(changed).toEqual({ error: `Error: ${message}` })
    expect(errors).toEqual([message])
    expect(transport!.halted).toBe(true)
  })

  it('fetch: a changed fork target stops playback', async () => {
    start(fetchPost(FORK, text(admit({ from_no: 13 }))))
    await outcome(sendFetch(FORK, replayed({ from_no: 12 })))
    expect(errors).toEqual([`回放与录制不一致：POST ${FORK} 请求体 .from_no：发送 12，录制 13`])
  })

  it('axios: the recorded body answers; changed model settings stop', async () => {
    start(exchange('PUT', MODEL_SETTINGS, text({ manual_channel_switch: false })))
    const changed = await outcome(
      chatApiClient.put(MODEL_SETTINGS, { manual_channel_switch: true })
    )
    expect('error' in changed).toBe(true)
    expect(errors).toEqual([
      `回放与录制不一致：PUT ${MODEL_SETTINGS} 请求体 .manual_channel_switch：发送 true，录制 false`,
    ])

    transport!.dispose()
    errors = []
    start(exchange('POST', ANSWER, text({ selections: [{ labels: ['MySQL'] }] })))
    const same = await outcome(chatApiClient.post(ANSWER, { selections: [{ labels: ['MySQL'] }] }))
    expect(same).toMatchObject({ value: { status: 200, data: { ok: true } } })
    expect(errors).toEqual([])
  })

  it('axios: a mutation without a body is compared as null', async () => {
    start(exchange('POST', '/api/branches/b_1/cancel', 'null'))
    const same = await outcome(chatApiClient.post('/api/branches/b_1/cancel'))
    expect('value' in same).toBe(true)
    expect(errors).toEqual([])
  })

  it('does not compare standing entries or recordings that kept no body', async () => {
    start(
      exchange('POST', '/api/activity/trees/tree_1/ack', text({ runs: ['r1'] }), true),
      exchange('POST', ANSWER),
      fetchPost(FORK)
    )
    const ack = await outcome(
      chatApiClient.post('/api/activity/trees/tree_1/ack', { runs: ['r9'] })
    )
    const answer = await outcome(chatApiClient.post(ANSWER, { selections: [] }))
    const fork = await outcome(sendFetch(FORK, replayed({ from_root: true })))
    expect(['value' in ack, 'value' in answer, 'value' in fork]).toEqual([true, true, true])
    expect(errors).toEqual([])
  })
})
