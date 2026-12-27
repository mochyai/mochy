import axios, { type AxiosAdapter, type InternalAxiosRequestConfig } from 'axios'
import { setTransport } from '@/shared/api/transport'
import { setRecordedValueSource } from '@/shared/experience/recorder'
import {
  bodyText,
  CLIENT_VALUE,
  decodeBytes,
  requestKey,
  type RecordingBundle,
  type RecordingEvent,
  type SnapshotExchange,
} from '@/shared/experience/types'
import { locale, t } from '@/shared/i18n'
import { bodyMismatch } from './requestBody'

// Replay serves what a bundle recorded: api_* exchanges, streams and the
// exchanges a client_snapshot carries. A write (non-GET) with no recording
// reports the difference once and stops playback at that point.
//
// Reads. The page replayed is today's build and the recording may be from an
// older one, so it reads what the recording never saw (an endpoint added since,
// a panel opened earlier). A read changes nothing recorded, so it never stops
// playback. A request read again after its recorded ones are used gets the
// latest recorded answer (server state did not change unrecorded); a stream
// opened again stays open and silent (its recorded parts already played). A
// read of a path the recording never saw is reported (`unrecorded`, once per
// key) and answered as a server without that route: 404, or a silent stream.
//
// Matching. A recorded request is consumed once, in order, and answered no
// earlier than its recorded response. A standing entry (meta.repeat, or an
// exchange carried by client_snapshot) is server state over time: it answers
// every matching request with the latest value recorded at or before now. Exact
// keys (method, path, sorted query) win; a GET or stream whose query differs
// (random submission ids, resume cursors) falls back to its path. Mutations
// never fall back.
//
// Bodies. A non-GET request is the recorded one only if its body is too: the
// body is normalized (requestBody.ts) and compared with the recorded request
// body, and the first difference stops playback. Standing entries are server
// state rather than one request, and a recording without a body (a scenario
// that does not script it) has nothing to compare, so neither is checked.
//
// Lenient (a real recorded turn, played to watch it): writes do not change what
// is shown, so none stops playback. A stream matches by path, each recorded one
// used once; a body that differs, a write never recorded (answered 200 {}) and a
// read never recorded (404, as above) are reported as `unrecorded`. A request the
// recording holds no answer for fails as a network error when the recording ends.
//
// Inputs. ui_action events run through the host at their recorded time. A
// client-drawn value (ui_action client_value) is not an input to run: it is
// handed back, in order, when the client draws that value again.

interface Entry {
  key: string
  path: string
  at: number
  repeat: boolean
  used: boolean
  /** The recorded request body, when the recording kept one. */
  body?: string
}
interface Exchange extends Entry {
  response?: { at: number; status: number; body: string }
}
interface Stream extends Entry {
  status: number
  contentType: string
  respondAt: number
  responded: boolean
  parts: Array<{ at: number; event: RecordingEvent }>
  ended: boolean
}
export interface ReplayFocus {
  focused?: boolean
  visibility?: DocumentVisibilityState
}
/** Client inputs the host applies through the real app (the chat action slot). */
export interface ReplayInputs {
  action: (name: string, args: unknown[]) => unknown
}
/** `unrecorded` hears each request the recording does not answer as sent, once per key. */
export interface ReplayOptions {
  lenient?: boolean
  unrecorded?: (key: string) => void
}
interface InitialState {
  path?: string
  chat?: {
    conversations?: Array<Record<string, unknown>>
    messages?: Record<string, Array<Record<string, unknown>>>
  }
  preferences?: Record<string, unknown>
}

// Every request after playback stopped at a difference.
const stoppedError = () => t('lab.replay.stopped')
const pathOf = (key: string) => key.split('?')[0] ?? key
const latest = <T extends Entry>(entries: T[], now: number) =>
  entries.filter((entry) => entry.at <= now).at(-1) ?? entries[0]
// A recorded stream failure is String(error): a network failure ("TypeError:
// Load failed") fails again as a TypeError, which the client retries.
const streamError = (text: string) =>
  text.startsWith('TypeError: ') ? new TypeError(text.slice(11)) : new Error(text)
const byClock = (a: RecordingEvent, b: RecordingEvent) =>
  a.offset_ms - b.offset_ms || a.sequence - b.sequence
export function createReplayTransport(
  bundle: RecordingBundle,
  now: () => number,
  onError: (error: string) => void,
  options: ReplayOptions = {}
) {
  const lenient = options.lenient === true
  const events = [...bundle.events].sort(byClock)
  // The axis starts at the first client event.
  const base = events.find((event) => event.source === 'client')?.offset_ms ?? 0
  const at = (event: RecordingEvent) => event.offset_ms - base
  // When the recording ends: what it never answered fails then.
  const end = events.reduce((last, event) => Math.max(last, at(event)), 0)
  let snapshot: RecordingEvent | undefined

  const exchanges: Exchange[] = []
  const streams: Stream[] = []
  const exchangeOf = new Map<string, Exchange>()
  const streamOf = new Map<string, Stream>()
  let handlers: ReplayInputs | undefined
  // Values the client drew while recording, per name, handed back in order.
  const values = new Map<string, string[]>()
  const nextValue = (name: string) => values.get(name)?.shift()

  let halted = false
  const timers = new Set<ReturnType<typeof setTimeout>>()
  const report = (message: string) => {
    if (halted) return
    halted = true
    for (const timer of timers) clearTimeout(timer)
    timers.clear()
    onError(message)
  }
  const fail = (message: string): never => {
    report(message)
    throw new Error(message)
  }
  // Callbacks are dropped once playback stopped at a difference.
  const schedule = (time: number, callback: () => void) => {
    if (halted) return
    const timer = setTimeout(
      () => {
        timers.delete(timer)
        callback()
      },
      Math.max(0, time - now())
    )
    timers.add(timer)
  }
  const wait = (time: number, signal?: AbortSignal | null) =>
    new Promise<void>((resolve, reject) => {
      if (signal?.aborted) return reject(new axios.CanceledError())
      signal?.addEventListener('abort', () => reject(new axios.CanceledError()), { once: true })
      schedule(time, resolve)
    })

  const scheduleInput = (event: RecordingEvent) => {
    if (!handlers) return
    const run = (task: () => unknown) => {
      try {
        void Promise.resolve(task()).catch((error: unknown) => report(String(error)))
      } catch (error) {
        report(String(error))
      }
    }
    const meta = event.meta ?? {}
    const inputs = handlers
    if (event.kind !== 'ui_action' || meta.action === CLIENT_VALUE) return
    const name = String(meta.action)
    const args = (meta.args as unknown[] | undefined) ?? []
    schedule(at(event), () =>
      run(() => {
        if (name === 'page_focus') return applyFocus(args[0] as ReplayFocus)
        if (name === 'dom_click') return click(args[0] as { selector?: string; value?: string })
        return inputs.action(name, args)
      })
    )
  }

  function ingest(event: RecordingEvent) {
    const connection = event.connection_id ?? ''
    const repeat = event.meta?.repeat === true
    if (event.kind === 'client_snapshot' && !snapshot) {
      snapshot = event
      // What the client already held when the recording began is standing state.
      for (const item of (event.meta?.api as SnapshotExchange[] | undefined) ?? [])
        exchanges.push({
          key: item.key,
          path: pathOf(item.key),
          at: at(event),
          repeat: true,
          used: false,
          response: {
            at: at(event),
            status: item.status,
            body: new TextDecoder().decode(decodeBytes(item.body)),
          },
        })
    }
    if (event.kind === 'api_request') {
      const meta = event.meta ?? {}
      const key =
        typeof meta.key === 'string'
          ? meta.key
          : requestKey(String(meta.method ?? 'GET'), String(meta.url ?? ''), meta.params)
      const exchange: Exchange = {
        key,
        path: pathOf(key),
        at: at(event),
        repeat,
        used: false,
        ...(event.body !== undefined ? { body: bodyText(event) } : {}),
      }
      exchanges.push(exchange)
      if (connection) exchangeOf.set(connection, exchange)
    }
    const exchange = exchangeOf.get(connection)
    if (exchange && event.kind === 'api_response' && !exchange.response)
      exchange.response = {
        at: at(event),
        status: Number(event.meta?.status ?? 200),
        body: bodyText(event),
      }
    // A connection opened again continues the same stream.
    if (event.kind === 'stream_open' && !(connection && streamOf.has(connection))) {
      const key = requestKey(String(event.meta?.method ?? 'GET'), String(event.meta?.url ?? ''))
      const stream: Stream = {
        key,
        path: pathOf(key),
        at: at(event),
        repeat,
        used: false,
        ...(event.body !== undefined ? { body: bodyText(event) } : {}),
        status: 200,
        contentType: 'text/event-stream',
        respondAt: at(event),
        responded: false,
        parts: [],
        ended: false,
      }
      streams.push(stream)
      if (connection) streamOf.set(connection, stream)
    }
    const stream = streamOf.get(connection)
    if (stream && event.kind === 'stream_response' && !stream.responded) {
      stream.responded = true
      stream.status = Number(event.meta?.status ?? 200)
      stream.contentType = String(event.meta?.content_type ?? 'text/event-stream')
      stream.respondAt = at(event)
    }
    if (stream && (event.kind === 'stream_chunk' || event.kind === 'stream_end') && !stream.ended) {
      stream.parts.push({ at: at(event), event })
      if (event.kind === 'stream_end') stream.ended = true
    }
    if (event.kind === 'ui_action' && event.meta?.action === CLIENT_VALUE) {
      const [name, value] = (event.meta.args as unknown[] | undefined) ?? []
      if (typeof name === 'string' && typeof value === 'string')
        values.set(name, [...(values.get(name) ?? []), value])
    }
  }
  for (const event of events) ingest(event)
  exchanges.sort((a, b) => a.at - b.at)

  const pick = <T extends Entry>(list: T[], key: string, fallback: boolean): T | undefined => {
    const path = pathOf(key)
    const strict = (match: (entry: T) => boolean) =>
      list.find((entry) => !entry.repeat && !entry.used && match(entry))
    const standing = (match: (entry: T) => boolean) => {
      const entries = list.filter((entry) => entry.repeat && match(entry))
      return entries.length ? latest(entries, now()) : undefined
    }
    const sameKey = (entry: T) => entry.key === key
    const samePath = (entry: T) => entry.path === path
    const found =
      strict(sameKey) ??
      standing(sameKey) ??
      (fallback ? (strict(samePath) ?? standing(samePath)) : undefined)
    if (found && !found.repeat) found.used = true
    return found
  }
  // Lenient streams: the next recorded one of the same path, each used once.
  const pickStream = (key: string) => {
    if (!lenient) return pick(streams, key, true)
    const found = streams.find((entry) => !entry.used && entry.path === pathOf(key))
    if (found) found.used = true
    return found
  }
  const missing = (list: Entry[], key: string) => {
    const path = pathOf(key)
    const same = list.filter((entry) => entry.key === key)
    const nearby = [...new Set(list.filter((e) => e.path === path).map((e) => e.key))]
    const sep = locale.value === 'zh-CN' ? '，' : ', '
    const detail = same.length
      ? t('lab.replay.exhausted', { count: same.length })
      : nearby.length
        ? t('lab.replay.onlyNearby', { items: nearby.slice(0, 3).join(sep) })
        : t('lab.replay.missingRequest')
    return t('lab.replay.mismatch', { key, detail })
  }
  /** The latest recorded answer of a read already used up: same key, else same path. */
  const answered = <T extends Entry>(list: T[], key: string) => {
    const same = list.filter((entry) => entry.key === key)
    const entries = same.length ? same : list.filter((entry) => entry.path === pathOf(key))
    return entries.length ? latest(entries, now()) : undefined
  }
  const unrecorded = new Set<string>()
  const noteUnrecorded = (key: string) => {
    if (unrecorded.has(key)) return
    unrecorded.add(key)
    options.unrecorded?.(key)
  }
  // What a server without the route answers.
  const notFound = (config: InternalAxiosRequestConfig) =>
    new axios.AxiosError(
      'Request failed with status code 404',
      'ERR_BAD_REQUEST',
      config,
      undefined,
      {
        data: { error: 'not in recording' },
        status: 404,
        statusText: 'Replay',
        headers: {},
        config,
      }
    )
  // An open stream that sends nothing until the page closes it.
  const silentStream = (signal?: AbortSignal | null) =>
    new Response(
      new ReadableStream<Uint8Array>({
        start(controller) {
          const abort = () =>
            controller.error(new DOMException('The operation was aborted.', 'AbortError'))
          if (signal?.aborted) return abort()
          signal?.addEventListener('abort', abort, { once: true })
        },
      }),
      { status: 200, headers: { 'Content-Type': 'text/event-stream' } }
    )
  // A non-GET request whose body departs from the recorded one is a different request.
  const sameBody = (entry: Entry, method: string, sent: string) => {
    if (method === 'GET' || entry.repeat || entry.body === undefined) return
    const found = bodyMismatch(entry.path.slice(entry.path.indexOf(' ') + 1), sent, entry.body)
    if (!found) return
    if (lenient) noteUnrecorded(t('lab.replay.bodyDiffNote', { key: entry.key, diff: found }))
    else fail(t('lab.replay.bodyMismatch', { key: entry.key, diff: found }))
  }
  // Serialized as the recorder serializes it (axios has already run transformRequest).
  const sentData = (data: unknown) =>
    typeof data === 'string' ? data : JSON.stringify(data ?? null)

  const adapter: AxiosAdapter = async (config: InternalAxiosRequestConfig) => {
    if (halted) throw new Error(stoppedError())
    const method = config.method?.toUpperCase() ?? 'GET'
    const key = requestKey(method, config.url ?? '', config.params)
    const exchange =
      method === 'GET'
        ? (pick(exchanges, key, true) ?? answered(exchanges, key))
        : (pick(exchanges, key, false) ?? (lenient ? undefined : fail(missing(exchanges, key))))
    if (!exchange) {
      noteUnrecorded(key)
      if (method === 'GET') throw notFound(config)
      return { data: {}, status: 200, statusText: 'Replay', headers: {}, config }
    }
    sameBody(exchange, method, sentData(config.data))
    if (exchange.response) {
      const { status, body } = exchange.response
      await wait(exchange.repeat ? now() : exchange.response.at, config.signal as AbortSignal)
      let data: unknown = body
      try {
        data = JSON.parse(body) as unknown
      } catch {
        /* Raw non-JSON response. */
      }
      const result = { data, status, statusText: 'Replay', headers: {}, config }
      if (status >= 400)
        throw new axios.AxiosError(
          `Request failed with status code ${status}`,
          status >= 500 ? 'ERR_BAD_RESPONSE' : 'ERR_BAD_REQUEST',
          config,
          undefined,
          result
        )
      return result
    }
    // The recording ended with this request in flight.
    if (lenient) {
      await wait(end, config.signal as AbortSignal)
      throw new axios.AxiosError('Network Error', 'ERR_NETWORK', config)
    }
    // Strict: a read stays in flight, as it was; a write the run waits on cannot go on.
    if (method === 'GET')
      return new Promise<never>((_, reject) => {
        const signal = config.signal as AbortSignal | undefined
        const cancel = () => reject(new axios.CanceledError())
        if (signal?.aborted) return cancel()
        signal?.addEventListener('abort', cancel, { once: true })
      })
    return fail(t('lab.replay.missingResponse', { key }))
  }

  const fetchReplay: typeof fetch = async (input, init) => {
    if (halted) throw new Error(stoppedError())
    const url = input instanceof Request ? input.url : String(input)
    const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase()
    const key = requestKey(method, url)
    const stream =
      pickStream(key) ?? (method === 'GET' || lenient ? undefined : fail(missing(streams, key)))
    if (!stream) {
      if (method !== 'GET') {
        noteUnrecorded(key)
        return new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } })
      }
      if (!answered(streams, key)) noteUnrecorded(key)
      return silentStream(init?.signal)
    }
    sameBody(stream, method, typeof init?.body === 'string' ? init.body : '')
    // Never answered while recording: the request fails when the recording ends.
    if (lenient && !stream.responded && !stream.parts.length) {
      await wait(end, init?.signal)
      throw new TypeError('Failed to fetch')
    }
    // Status and headers come from stream_response; a recording that never
    // got one answers at open time.
    if (!stream.repeat) await wait(stream.respondAt, init?.signal)
    const signal = init?.signal
    let closed = false
    const body = new ReadableStream<Uint8Array>({
      start(controller) {
        const abort = () => {
          if (closed) return
          closed = true
          controller.error(new DOMException('The operation was aborted.', 'AbortError'))
        }
        if (signal?.aborted) return abort()
        signal?.addEventListener('abort', abort, { once: true })
        for (const { at: time, event } of stream.parts)
          schedule(time, () => {
            if (closed) return
            if (event.kind === 'stream_chunk') return controller.enqueue(decodeBytes(event.body))
            closed = true
            signal?.removeEventListener('abort', abort)
            if (event.meta?.error && stream.status < 400)
              controller.error(streamError(String(event.meta.error)))
            else controller.close()
          })
      },
      cancel() {
        closed = true
      },
    })
    return new Response(body, {
      status: stream.status,
      headers: { 'Content-Type': stream.contentType },
    })
  }

  // Focus and visibility are recorded inputs (AskUserQuestion presence and the
  // activity feed read them), so replay owns them instead of the host window.
  const focus: Required<ReplayFocus> = { focused: true, visibility: 'visible' }
  const ownHasFocus = Object.getOwnPropertyDescriptor(document, 'hasFocus')
  const ownVisibility = Object.getOwnPropertyDescriptor(document, 'visibilityState')
  function applyFocus(next: ReplayFocus = {}) {
    const before = { ...focus }
    focus.focused = next.focused ?? focus.focused
    focus.visibility = next.visibility ?? focus.visibility
    if (before.visibility !== focus.visibility)
      document.dispatchEvent(new Event('visibilitychange'))
    if (before.focused !== focus.focused)
      window.dispatchEvent(new Event(focus.focused ? 'focus' : 'blur'))
  }
  // A constructed scenario drives the real UI the way a person would.
  function click(target: { selector?: string; value?: string } = {}) {
    const element = [...document.querySelectorAll<HTMLElement>(target.selector ?? '')].find(
      (item) => target.value === undefined || (item as HTMLInputElement).value === target.value
    )
    if (!element)
      return report(
        target.value === undefined
          ? t('lab.replay.elementNotFound', { selector: String(target.selector) })
          : t('lab.replay.elementValueNotFound', {
              selector: String(target.selector),
              value: target.value,
            })
      )
    element.click()
  }

  return {
    get tree() {
      const named =
        events.find((event) => event.kind === 'stream_identity') ??
        events.find((event) => event.thread_id)
      return (
        named?.thread_id ||
        ((snapshot?.meta?.state as InitialState | undefined)?.chat?.conversations?.[0]?.id as
          | string
          | undefined) ||
        'tree_motion_lab'
      )
    },
    get initial() {
      return snapshot?.meta?.state as InitialState | undefined
    },
    fetch: fetchReplay,
    adapter,
    install() {
      Object.defineProperty(document, 'hasFocus', {
        configurable: true,
        value: () => focus.focused,
      })
      Object.defineProperty(document, 'visibilityState', {
        configurable: true,
        get: () => focus.visibility,
      })
      applyFocus(snapshot?.meta?.focus as ReplayFocus | undefined)
      setTransport({ fetch: fetchReplay, adapter })
      setRecordedValueSource(nextValue)
    },
    /** Schedule every recorded client input at its recorded time. */
    inputs(next: ReplayInputs) {
      handlers = next
      for (const event of events) scheduleInput(event)
    },
    get halted() {
      return halted
    },
    dispose() {
      for (const timer of timers) clearTimeout(timer)
      timers.clear()
      setTransport()
      setRecordedValueSource()
      const restore = (name: string, descriptor?: PropertyDescriptor) => {
        if (descriptor) Object.defineProperty(document, name, descriptor)
        else Reflect.deleteProperty(document, name)
      }
      restore('hasFocus', ownHasFocus)
      restore('visibilityState', ownVisibility)
    },
  }
}
export type ReplayTransport = ReturnType<typeof createReplayTransport>
