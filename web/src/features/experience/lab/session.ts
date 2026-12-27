import { computed, shallowRef, triggerRef } from 'vue'
import type { RecordingPage, RecordingQuery } from '@/features/experience/api/experienceApi'
import {
  SCHEMA_VERSION,
  type RecordingBundle,
  type RecordingEvent,
  type RecordingSummary,
} from '@/shared/experience/types'
import { locale, t } from '@/shared/i18n'
import { appendEvents, createTimelineBuilder, type Lane, type Source } from './timeline'

export interface RecordingFilters {
  source?: '' | Source
  user?: string
  thread?: string
  run?: string
  model?: string
  /** datetime-local values; sent as ISO instants. */
  from?: string
  to?: string
  regression?: '' | 'true' | 'false'
  errorsOnly?: boolean
}

/** Query for GET /experience/recordings: only set filters are sent. */
export function recordingQuery(filters: RecordingFilters, cursor?: string, limit = 100) {
  const iso = (value?: string) => (value ? new Date(value).toISOString() : undefined)
  return {
    source: filters.source || undefined,
    user: filters.user || undefined,
    thread: filters.thread || undefined,
    run: filters.run || undefined,
    model: filters.model || undefined,
    regression: filters.regression || undefined,
    errors_only: filters.errorsOnly || undefined,
    from: iso(filters.from),
    to: iso(filters.to),
    limit,
    cursor: cursor || undefined,
  } satisfies RecordingQuery
}

export interface LabApi {
  list(query: RecordingQuery): Promise<RecordingPage>
  bundle(id: string): Promise<RecordingBundle>
}

export interface LaneState extends Lane {
  /** The stored recording the lane is (absent for imports, scenarios and the merged server calls). */
  summary?: RecordingSummary
}

const byAt = (a: RecordingEvent, b: RecordingEvent) => Date.parse(a.at) - Date.parse(b.at)

const LEGACY_API_PREFIX = '/api/v1/'
const NATIVE_CLIENT_PATH =
  /^\/api\/(?:branches\/[^/]+\/(?:events|messages|history|send-now|continue|regenerate)|trees(?:\/[^/]+\/fork)?)$/

function eventPathname(event: RecordingEvent): string {
  const url = event.meta?.url
  if (typeof url !== 'string' || !url) return ''
  try {
    return new URL(url, 'http://recording.local').pathname
  } catch {
    return url
  }
}

/**
 * Whether a client recording was captured against pre-cutover `/api/v1/*`
 * routes and contains no native client stream or admission events. Such
 * bundles remain inspectable on the timeline and raw-data pane while
 * interactive playback in the native frame is disabled.
 */
export function isLegacyClientBundle(events: readonly RecordingEvent[]): boolean {
  let hasLegacy = false
  for (const event of events) {
    if (event.source !== 'client') continue
    if (event.kind !== 'stream_open' && event.kind !== 'api_request') continue
    const path = eventPathname(event)
    if (!path) continue
    if (NATIVE_CLIENT_PATH.test(path)) return false
    if (path.startsWith(LEGACY_API_PREFIX)) hasLegacy = true
  }
  return hasLegacy
}

/**
 * The server model calls of one run as one lane. Each call keeps offsets from
 * its own start, so they are placed by their server wall time instead: offset =
 * at − the earliest at. All of them share the one server clock.
 */
export function serverLane(run: string, bundles: RecordingBundle[]): LaneState {
  const events = bundles.flatMap((bundle) => bundle.events).sort(byAt)
  const start = events[0] ? Date.parse(events[0].at) : 0
  return {
    id: `server:${run}`,
    source: 'server',
    runId: run,
    events: events.map((event) => ({ ...event, offset_ms: Date.parse(event.at) - start })),
  }
}

/**
 * One analysis session: a client turn played in the frame, and the server
 * model calls of its run merged into one lane beside it.
 */
export function createLabSession(api: LabApi, onError: (message: string) => void) {
  const lanes = shallowRef<LaneState[]>([])
  const primary = shallowRef('')
  // Parse caches follow lane contents; a new session gets a fresh builder.
  let build = createTimelineBuilder()
  const timeline = computed(() => {
    void locale.value
    return build(lanes.value, primary.value)
  })
  const primaryLane = computed(() => lanes.value.find((lane) => lane.id === primary.value))
  let generation = 0

  function reset() {
    generation++
    build = createTimelineBuilder()
    lanes.value = []
    primary.value = ''
  }

  /** Every server call of the run (all pages), each bundle read whole. */
  async function serverCalls(row: RecordingSummary) {
    const current = generation
    try {
      const rows: RecordingSummary[] = []
      let cursor: string | undefined
      do {
        const page = await api.list({
          source: 'server',
          run: row.run_id,
          user: row.user_id,
          cursor,
        })
        rows.push(...page.items)
        cursor = page.next_cursor
      } while (cursor)
      if (!rows.length) return
      const bundles = await Promise.all(rows.map((item) => api.bundle(item.id)))
      if (current !== generation) return
      lanes.value = [...lanes.value, serverLane(row.run_id, bundles)]
    } catch (error) {
      if (current === generation)
        onError(t('lab.session.serverCallsLoadFailed', { reason: String(error) }))
    }
  }

  /**
   * Open a stored recording as the primary lane. Resolves once its own bundle
   * is in; a client turn's server calls follow into their own lane.
   */
  async function openRemote(row: RecordingSummary) {
    reset()
    const current = generation
    let bundle: RecordingBundle
    try {
      bundle = await api.bundle(row.id)
    } catch (error) {
      if (current === generation)
        onError(t('lab.session.recordingLoadFailed', { reason: String(error) }))
      throw error
    }
    if (current !== generation) return
    const lane: LaneState = {
      id: row.id,
      source: row.source,
      runId: row.run_id || undefined,
      events: [],
      summary: row,
    }
    appendEvents(lane, bundle.events)
    lanes.value = [lane]
    primary.value = lane.id
    if (row.source === 'client' && row.run_id) void serverCalls(row)
  }

  /** Open an in-memory bundle (import or constructed scenario); one lane per recording. */
  function openLocal(bundle: RecordingBundle, prefer?: Source) {
    reset()
    const groups = new Map<string, LaneState>()
    for (const event of bundle.events) {
      const id = event.recording_id || event.source
      let lane = groups.get(id)
      if (!lane)
        groups.set(
          id,
          (lane = {
            id,
            source: event.source,
            runId: event.source === 'server' ? event.run_id : undefined,
            events: [],
          })
        )
      lane.events.push(event)
    }
    for (const lane of groups.values()) appendEvents(lane, lane.events.splice(0))
    lanes.value = [...groups.values()]
    primary.value =
      lanes.value.find((lane) => lane.source === prefer)?.id ?? lanes.value[0]?.id ?? ''
  }

  /** Append events to the primary local lane (constructed scenarios report as they build). */
  function pushLocal(events: RecordingEvent[]) {
    const lane = primaryLane.value
    if (!lane) {
      openLocal({ schema_version: SCHEMA_VERSION, events })
      return
    }
    appendEvents(lane, events)
    triggerRef(lanes)
  }

  function setPrimary(id: string) {
    if (lanes.value.some((lane) => lane.id === id)) primary.value = id
  }

  return {
    lanes,
    primary,
    primaryLane,
    timeline,
    openRemote,
    openLocal,
    pushLocal,
    setPrimary,
    reset,
  }
}
