import { encodeBytes, type RecordingEvent } from './types'

// Test fixtures for the analysis timeline: one client page that streamed run
// r1 and the server recording of r1. The server's wall clock runs an hour
// ahead of the client's and its monotonic clock has a different origin, so any
// ordering that used wall clocks, or one end's offsets against the other's,
// would come out wrong.

export const text = (value: string) => encodeBytes(new TextEncoder().encode(value))
export const sse = (...events: Array<Record<string, unknown>>) =>
  events.map((event) => `data: ${JSON.stringify(event)}\n\n`).join('')

export function event(partial: Partial<RecordingEvent> & Pick<RecordingEvent, 'id'>) {
  return {
    recording_id: 'page-1',
    source: 'client',
    kind: 'ui_action',
    sequence: 0,
    at: '2026-10-07T10:00:00.000Z',
    offset_ms: 0,
    ...partial,
  } as RecordingEvent
}

const clientAt = (ms: number) => new Date(Date.UTC(2026, 9, 7, 10, 0, 0, ms)).toISOString()
// An hour ahead: the two ends' wall clocks are not comparable.
const serverAt = (ms: number) => new Date(Date.UTC(2026, 9, 7, 11, 0, 0, ms)).toISOString()

const client = (id: string, sequence: number, offset: number, extra: Partial<RecordingEvent>) =>
  event({ id, sequence, offset_ms: offset, at: clientAt(offset), ...extra })
const server = (id: string, sequence: number, offset: number, extra: Partial<RecordingEvent>) =>
  event({
    id,
    recording_id: 'r1',
    source: 'server',
    run_id: 'r1',
    thread_id: 't1',
    sequence,
    offset_ms: offset,
    at: serverAt(offset),
    ...extra,
  })

// The second TEXT/TOOL fragment is split mid-JSON: decoding needs the stream's parser.
const toolEvent = sse({ type: 'TOOL_CALL_START', toolCallId: 'tc1', parentMessageId: 'm1' })
const contentEvent = sse({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: 'hi' })
const split = 20

export const clientEvents = (): RecordingEvent[] => [
  client('c1', 1, 1000, { kind: 'client_snapshot' }),
  client('c2', 2, 1200, {
    kind: 'stream_open',
    connection_id: 'k1',
    meta: { method: 'GET', url: '/api/branches/b1/events?run=r1' },
  }),
  client('c3', 3, 1500, { kind: 'stream_identity', run_id: 'r1', thread_id: 't1' }),
  client('c4', 4, 1500, {
    kind: 'stream_chunk',
    connection_id: 'k1',
    body: text(sse({ type: 'TEXT_MESSAGE_START', messageId: 'm1' })),
  }),
  client('c5', 5, 1800, {
    kind: 'stream_chunk',
    connection_id: 'k1',
    body: text(contentEvent + toolEvent.slice(0, split)),
  }),
  client('c6', 6, 1900, {
    kind: 'stream_chunk',
    connection_id: 'k1',
    body: text(toolEvent.slice(split)),
  }),
]

export const serverEvents = (): RecordingEvent[] => [
  server('s1', 1, 50, { kind: 'provider_config' }),
  server('s2', 2, 60, { kind: 'llm_request', call_id: 'llm1', meta: { url: 'https://llm/v1' } }),
  server('s3', 3, 61, {
    kind: 'llm_request_body',
    call_id: 'llm1',
    body: text('{"model":"glm-5"}'),
  }),
  server('s4', 4, 200, { kind: 'llm_response', call_id: 'llm1', meta: { status: 200 } }),
  server('s5', 5, 380, { kind: 'llm_response_body', call_id: 'llm1', body: text('data: {}') }),
  server('s6', 6, 390, { kind: 'llm_response_body_end', call_id: 'llm1', meta: { reason: 'EOF' } }),
]
