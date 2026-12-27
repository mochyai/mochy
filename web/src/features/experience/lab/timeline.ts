import { SseParser } from '@/shared/api/sse/parser'
import { decodeBytes, type RecordingEvent, type RecordingKind } from '@/shared/experience/types'
import { locale, t, type PlainMessageKey } from '@/shared/i18n'

// A merged analysis timeline over several recordings ("lanes"): one client turn
// and the server model calls of its run. Each lane keeps its own monotonic clock (offset_ms). Wall clocks of the two
// ends are never subtracted: a secondary lane is placed on the primary's axis by
// one causal anchor per run, the server's first event of run R against the
// moment the client learned R (stream_identity). The shift is the difference of
// two monotonic offsets taken from that pair, so network latency stays visible
// as a gap rather than being inferred from skewed clocks.

export type Source = 'client' | 'server'

export interface Lane {
  /** recording_id; also the lane key. */
  id: string
  source: Source
  /** The run the lane records. */
  runId?: string
  events: RecordingEvent[]
}

export interface TimelineRow {
  key: string
  lane: string
  event: RecordingEvent
  /** Position on the primary lane's clock (ms since its first event). */
  at: number
  label: string
  callId?: string
  messageIds: string[]
  toolCallIds: string[]
}

/** A point on the axis that is no recorded event: a run not replayed, a stall. */
export interface TimelineMark {
  key: string
  /** Same clock as TimelineRow.at. */
  at: number
  label: string
  title?: string
  tone: 'skipped' | 'difference'
}

export interface CallSummary {
  id: string
  lane: string
  runId?: string
  name: string
  status: string
  at: number
}

export interface Timeline {
  rows: TimelineRow[]
  calls: CallSummary[]
  /** Lanes that have no anchor on the primary's axis yet (not shown in rows). */
  unaligned: string[]
  /** Owning LLM call for each AG-UI message / tool call id. */
  owner: Map<string, string>
}

interface Parsed {
  label?: string
  messageIds: string[]
  toolCallIds: string[]
}

const byClock = (a: RecordingEvent, b: RecordingEvent) =>
  a.offset_ms - b.offset_ms || a.sequence - b.sequence

/** Insert events into a lane keeping its own clock order. Duplicates (same id) are dropped. */
export function appendEvents(lane: Lane, page: RecordingEvent[]) {
  const seen = new Set(lane.events.map((event) => event.id))
  const fresh = page.filter((event) => !seen.has(event.id))
  if (!fresh.length) return
  const last = lane.events.at(-1)
  fresh.sort(byClock)
  const head = fresh[0]
  if (!last || !head || byClock(last, head) <= 0) lane.events.push(...fresh)
  else lane.events = [...lane.events, ...fresh].sort(byClock)
}

const kindLabelKey: Partial<Record<RecordingKind, PlainMessageKey>> = {
  llm_request: 'lab.kind.llmRequest',
  llm_request_body: 'lab.kind.llmRequestBody',
  llm_request_body_end: 'lab.kind.llmRequestBodyEnd',
  llm_response: 'lab.kind.llmResponse',
  llm_response_body: 'lab.kind.llmResponseBody',
  llm_response_body_end: 'lab.kind.llmResponseBodyEnd',
  llm_error: 'lab.kind.llmError',
  provider_config: 'lab.kind.providerConfig',
  stream_open: 'lab.kind.streamOpen',
  stream_response: 'lab.kind.streamResponse',
  stream_identity: 'lab.kind.streamIdentity',
  stream_end: 'lab.kind.streamEnd',
  api_request: 'lab.kind.apiRequest',
  api_response: 'lab.kind.apiResponse',
  client_snapshot: 'lab.kind.clientSnapshot',
  recording_paused: 'lab.kind.recordingPaused',
  recording_error: 'lab.kind.recordingError',
}

/** Decode one SSE fragment through a per-connection parser; returns AG-UI ids and types. */
function parseChunk(
  event: RecordingEvent,
  parsers: Map<string, { parser: SseParser; decoder: TextDecoder }>
): Parsed {
  const key = event.recording_id + '\u0000' + (event.connection_id ?? '')
  let state = parsers.get(key)
  if (!state) parsers.set(key, (state = { parser: new SseParser(), decoder: new TextDecoder() }))
  const messageIds: string[] = []
  const toolCallIds: string[] = []
  const types: string[] = []
  const text = state.decoder.decode(decodeBytes(event.body), { stream: true })
  for (const message of state.parser.push(text)) {
    try {
      const data = JSON.parse(message.data) as Record<string, unknown>
      if (typeof data.type === 'string') types.push(data.type)
      if (typeof data.messageId === 'string') messageIds.push(data.messageId)
      if (typeof data.parentMessageId === 'string') messageIds.push(data.parentMessageId)
      if (typeof data.toolCallId === 'string') toolCallIds.push(data.toolCallId)
    } catch {
      if (message.event) types.push(message.event)
    }
  }
  const counts = new Map<string, number>()
  for (const type of types) counts.set(type, (counts.get(type) ?? 0) + 1)
  const label = counts.size
    ? [...counts].map(([type, n]) => (n > 1 ? `${type}×${n}` : type)).join(' ')
    : undefined
  return { label, messageIds: [...new Set(messageIds)], toolCallIds: [...new Set(toolCallIds)] }
}

const MODEL = /"model"\s*:\s*"([^"]{1,120})"/
function modelOf(event: RecordingEvent): string | undefined {
  if (!event.body) return undefined
  return MODEL.exec(new TextDecoder().decode(decodeBytes(event.body).subarray(0, 4096)))?.[1]
}

function describe(
  event: RecordingEvent,
  parsers: Map<string, { parser: SseParser; decoder: TextDecoder }>
): Described {
  const key = kindLabelKey[event.kind]
  const base = key ? t(key) : event.kind
  if (event.kind === 'stream_chunk') {
    const parsed = parseChunk(event, parsers)
    return { ...parsed, label: parsed.label ?? t('lab.kind.streamChunk') }
  }
  const meta = event.meta ?? {}
  let detail = ''
  if (event.kind === 'llm_request' && typeof meta.url === 'string') detail = meta.url
  if (event.kind === 'llm_response' && meta.status !== undefined) detail = String(meta.status)
  if (event.kind === 'llm_error') detail = String(meta.error ?? '')
  if (event.kind === 'api_request' && typeof meta.url === 'string')
    detail = `${String(meta.method ?? 'GET').toUpperCase()} ${meta.url}`
  if (event.kind === 'ui_action') detail = String(meta.action ?? '')
  return { label: detail ? `${base} · ${detail}` : base, messageIds: [], toolCallIds: [] }
}

/** Offset of the event that anchors run `run` in `lane`, or undefined while not loaded. */
function anchorOf(lane: Lane, run: string): number | undefined {
  if (lane.source === 'server')
    return lane.runId === run
      ? lane.events[0]?.offset_ms
      : lane.events.find((e) => e.run_id === run)?.offset_ms
  const identity = lane.events.find((e) => e.kind === 'stream_identity' && e.run_id === run)
  return (identity ?? lane.events.find((e) => e.run_id === run))?.offset_ms
}

/** Runs a lane can be anchored by. */
function runsOf(lane: Lane): string[] {
  if (lane.source === 'server') return lane.runId ? [lane.runId] : []
  const runs = new Set<string>()
  if (lane.runId) runs.add(lane.runId)
  for (const event of lane.events) if (event.run_id) runs.add(event.run_id)
  return [...runs]
}

/**
 * Shift (ms) that maps each lane's own offset_ms onto the primary's axis:
 * axis = offset_ms + shift. Lanes are aligned transitively through runs they
 * share with an already-aligned lane of the other source.
 */
export function alignLanes(lanes: Lane[], primary: string): Map<string, number> {
  const shifts = new Map<string, number>()
  const first = lanes.find((lane) => lane.id === primary)
  if (!first) return shifts
  shifts.set(first.id, -(first.events[0]?.offset_ms ?? 0))
  for (let changed = true; changed; ) {
    changed = false
    for (const lane of lanes) {
      if (shifts.has(lane.id)) continue
      for (const other of lanes) {
        const shift = shifts.get(other.id)
        if (shift === undefined || other.source === lane.source) continue
        const run = runsOf(lane).find((id) => runsOf(other).includes(id))
        if (!run) continue
        const mine = anchorOf(lane, run)
        const theirs = anchorOf(other, run)
        if (mine === undefined || theirs === undefined) continue
        shifts.set(lane.id, theirs + shift - mine)
        changed = true
        break
      }
    }
  }
  return shifts
}

type Described = Parsed & { label: string }

/**
 * A timeline builder keeps per-event parse results: SSE fragments are decoded
 * once, in lane order, through one parser per connection, so rebuilding after
 * each loaded page costs the new events plus a sort.
 */
export function createTimelineBuilder() {
  let parsers = new Map<string, { parser: SseParser; decoder: TextDecoder }>()
  let cache = new WeakMap<RecordingEvent, Described>()
  let cachedLocale = locale.value
  return (lanes: Lane[], primary: string): Timeline => {
    if (cachedLocale !== locale.value) {
      cachedLocale = locale.value
      parsers = new Map()
      cache = new WeakMap()
    }
    const shifts = alignLanes(lanes, primary)
    const rows: TimelineRow[] = []
    const unaligned: string[] = []
    const calls = new Map<string, CallSummary>()
    for (const lane of lanes) {
      const shift = shifts.get(lane.id)
      // Parse even unaligned lanes, so fragments are fed to parsers in order.
      const described = lane.events.map((event) => {
        let info = cache.get(event)
        if (!info) cache.set(event, (info = describe(event, parsers)))
        return [event, info] as const
      })
      if (shift === undefined) {
        unaligned.push(lane.id)
        continue
      }
      for (const [event, info] of described) {
        const at = event.offset_ms + shift
        rows.push({
          key: lane.id + '\u0000' + event.id,
          lane: lane.id,
          event,
          at,
          label: info.label,
          callId: event.call_id || undefined,
          messageIds: info.messageIds,
          toolCallIds: info.toolCallIds,
        })
        summarize(calls, lane, event, at)
      }
    }
    // Within a lane its own order is kept (offset, then sequence); across lanes
    // the axis decides, and the primary wins ties.
    const order = new Map(lanes.map((lane, index) => [lane.id, lane.id === primary ? -1 : index]))
    rows.sort(
      (a, b) =>
        a.at - b.at ||
        (a.lane === b.lane
          ? a.event.sequence - b.event.sequence
          : (order.get(a.lane) ?? 0) - (order.get(b.lane) ?? 0))
    )
    return {
      rows,
      calls: [...calls.values()].sort((a, b) => a.at - b.at),
      unaligned,
      owner: owners(rows),
    }
  }
}

function summarize(calls: Map<string, CallSummary>, lane: Lane, event: RecordingEvent, at: number) {
  if (!event.call_id || lane.source !== 'server' || !event.kind.startsWith('llm_')) return
  const inProgress = t('lab.status.inProgress')
  let call = calls.get(event.call_id)
  if (!call) {
    call = {
      id: event.call_id,
      lane: lane.id,
      runId: event.run_id,
      name: '',
      status: inProgress,
      at,
    }
    calls.set(event.call_id, call)
  }
  const meta = event.meta ?? {}
  if (event.kind === 'llm_request_body' && !call.name) call.name = modelOf(event) ?? ''
  if (event.kind === 'llm_response') call.status = `HTTP ${String(meta.status ?? '')}`
  if (event.kind === 'llm_error') call.status = t('lab.status.error')
  if (event.kind === 'llm_response_body_end')
    call.status =
      meta.reason && meta.reason !== 'EOF'
        ? t('lab.status.interrupted')
        : call.status.replace(inProgress, t('lab.status.completed'))
}

// The model call that produced a message: AG-UI ids never appear in provider
// payloads, so a message belongs to the latest LLM call of its run that started
// before the message first appears on the axis. Tool calls also match the tool
// row's own call_id directly (the provider's tool call id is the AG-UI one).
function owners(rows: TimelineRow[]): Map<string, string> {
  const latest = new Map<string, string>()
  const owner = new Map<string, string>()
  let any: string | undefined
  for (const row of rows) {
    if (row.event.kind === 'llm_request' && row.callId) {
      if (row.event.run_id) latest.set(row.event.run_id, row.callId)
      any = row.callId
    }
    const current = (row.event.run_id && latest.get(row.event.run_id)) || any
    if (!current) continue
    for (const id of [...row.messageIds, ...row.toolCallIds])
      if (!owner.has(id)) owner.set(id, current)
  }
  return owner
}

/** Everything a selected row points at: its model call and chat messages. */
export interface Focus {
  callId?: string
  messageIds: string[]
  toolCallIds: string[]
}

export function focusOf(row: TimelineRow, timeline: Timeline): Focus {
  const messageIds = [...row.messageIds]
  const toolCallIds = [...row.toolCallIds]
  let callId = row.event.kind.startsWith('llm_') ? row.callId : undefined
  for (const id of [...toolCallIds, ...messageIds]) callId ??= timeline.owner.get(id)
  if (callId && !messageIds.length && !toolCallIds.length)
    for (const [id, owner] of timeline.owner)
      if (owner === callId)
        (timeline.rows.some((r) => r.toolCallIds.includes(id)) ? toolCallIds : messageIds).push(id)
  return { callId, messageIds: [...new Set(messageIds)], toolCallIds: [...new Set(toolCallIds)] }
}

/** Whether a row belongs to a focus (highlighted together with the selection). */
export function inFocus(row: TimelineRow, focus: Focus): boolean {
  if (focus.callId && row.callId === focus.callId) return true
  return (
    row.messageIds.some((id) => focus.messageIds.includes(id)) ||
    row.toolCallIds.some((id) => focus.toolCallIds.includes(id))
  )
}

/** First row for a chat message (`messageId`, `messageId:tc:toolCallId` or `tc-toolCallId`). */
export function rowForMessage(rows: TimelineRow[], domId: string): number {
  const { messageId, toolCallId } = parseMessageDomId(domId)
  // A tool row is located by its tool call; its parent message is the fallback.
  const byTool = toolCallId ? rows.findIndex((row) => row.toolCallIds.includes(toolCallId)) : -1
  if (byTool >= 0 || !messageId) return byTool
  return rows.findIndex((row) => row.messageIds.includes(messageId))
}

export function rowForCall(rows: TimelineRow[], callId: string): number {
  return rows.findIndex((row) => row.callId === callId)
}

/** Split a rendered message id into its AG-UI message id and tool call id. */
function parseMessageDomId(domId: string): { messageId?: string; toolCallId?: string } {
  const tool = domId.indexOf(':tc:')
  if (tool >= 0) return { messageId: domId.slice(0, tool), toolCallId: domId.slice(tool + 4) }
  if (domId.startsWith('tc-')) return { toolCallId: domId.slice(3) }
  return { messageId: domId }
}

/** Index of the last row at or before `at` (binary search; rows are axis-sorted). */
export function rowAt(rows: TimelineRow[], at: number): number {
  let low = 0
  let high = rows.length - 1
  let found = -1
  while (low <= high) {
    const middle = (low + high) >> 1
    if ((rows[middle]?.at ?? Infinity) <= at) {
      found = middle
      low = middle + 1
    } else high = middle - 1
  }
  return found
}
