import { describe, expect, it, vi } from 'vitest'
import type { RecordingPage, RecordingQuery } from '@/features/experience/api/experienceApi'
import type { RecordingBundle, RecordingEvent, RecordingSummary } from '@/shared/experience/types'
import {
  createLabSession,
  isLegacyClientBundle,
  recordingQuery,
  serverLane,
  type LabApi,
} from './session'
import { clientEvents, event, serverEvents } from './fixtures'

// Requirements under test (§6 playback, §5 reads):
// - list filters are sent as the backend query, only when set, with the cursor
// - opening a client turn reads its bundle, then every server call of its run
//   (source=server, run, user; all pages) and each call's bundle
// - the server calls form one lane ordered by server wall time, offset = at − min(at),
//   monotonic across calls, and aligned with the client by stream_identity
// - a failed server read is reported and leaves the client turn playable
// - opening another recording drops what the previous one still loads

const row = (id: string, extra: Partial<RecordingSummary> = {}): RecordingSummary => ({
  id,
  source: 'client',
  user_id: 'u1',
  thread_id: 't1',
  run_id: 'r1',
  started_at: '2026-10-07T10:00:00Z',
  duration_ms: 1000,
  title: '',
  preview: '',
  model: '',
  has_error: false,
  incomplete: [],
  event_count: 0,
  bytes: 0,
  name: '',
  notes: '',
  regression: false,
  ...extra,
})
const bundleOf = (events: RecordingEvent[]): RecordingBundle => ({ schema_version: 1, events })
/** One server call: its own offsets start at 0, its wall time at `startMs` past 11:00. */
const call = (id: string, startMs: number, size = 2): RecordingEvent[] =>
  Array.from({ length: size }, (_, index) =>
    event({
      id: `${id}-${index}`,
      recording_id: id,
      source: 'server',
      run_id: 'r1',
      call_id: id,
      kind: index ? 'llm_response' : 'llm_request',
      sequence: index + 1,
      offset_ms: index * 10,
      at: new Date(Date.UTC(2026, 9, 7, 11, 0, 0, startMs + index * 10)).toISOString(),
    })
  )

function fakeApi(bundles: Record<string, RecordingEvent[]>, pages: RecordingPage[]) {
  const api = {
    list: vi.fn(async (query: RecordingQuery) => {
      const index = query.cursor ? Number(query.cursor) : 0
      return pages[index] ?? { items: [] }
    }),
    bundle: vi.fn(async (id: string) => {
      const events = bundles[id]
      if (!events) throw new Error(`no ${id}`)
      return bundleOf(events)
    }),
  } satisfies LabApi
  return api
}
const settle = () => new Promise((resolve) => setTimeout(resolve, 0))

describe('recording list filters', () => {
  it('sends every set filter as the backend query, with the cursor', () => {
    expect(
      recordingQuery(
        {
          source: 'client',
          user: 'u1',
          thread: 't1',
          run: 'r1',
          model: 'glm-5',
          from: '2026-10-07T10:00',
          to: '2026-10-07T11:00',
          regression: 'true',
          errorsOnly: true,
        },
        'c1',
        50
      )
    ).toEqual({
      source: 'client',
      user: 'u1',
      thread: 't1',
      run: 'r1',
      model: 'glm-5',
      regression: 'true',
      errors_only: true,
      from: new Date('2026-10-07T10:00').toISOString(),
      to: new Date('2026-10-07T11:00').toISOString(),
      limit: 50,
      cursor: 'c1',
    })
  })

  it('omits unset filters, so "any" stays any', () => {
    const query = recordingQuery({ source: '', regression: '', errorsOnly: false })
    expect(Object.entries(query).filter(([, value]) => value !== undefined)).toEqual([
      ['limit', 100],
    ])
    expect(recordingQuery({ regression: 'false' }).regression).toBe('false')
  })
})

describe('the server lane of a turn', () => {
  it('orders calls by server wall time from 0, monotonic, whatever order they arrive in', () => {
    const lane = serverLane('r1', [bundleOf(call('b', 500)), bundleOf(call('a', 100))])
    expect(lane).toMatchObject({ id: 'server:r1', source: 'server', runId: 'r1' })
    expect(lane.events.map((e) => [e.id, e.offset_ms])).toEqual([
      ['a-0', 0],
      ['a-1', 10],
      ['b-0', 400],
      ['b-1', 410],
    ])
    // Each event keeps its own recording and wall time.
    expect(lane.events[2]).toMatchObject({ recording_id: 'b', at: '2026-10-07T11:00:00.500Z' })
  })
})

describe('opening a client turn', () => {
  it('reads its bundle, then every page of its run’s server calls and each call’s bundle', async () => {
    const api = fakeApi({ turn: clientEvents(), a: call('a', 100), b: call('b', 300) }, [
      { items: [row('a', { source: 'server' })], next_cursor: '1' },
      { items: [row('b', { source: 'server' })] },
    ])
    const session = createLabSession(api, vi.fn())
    await session.openRemote(row('turn'))
    // The client turn is playable as soon as its own bundle is in.
    expect(session.primary.value).toBe('turn')
    expect(session.primaryLane.value?.events.map((e) => e.id)).toEqual(
      clientEvents().map((e) => e.id)
    )
    await settle()
    expect(api.list.mock.calls.map(([query]) => query)).toEqual([
      { source: 'server', run: 'r1', user: 'u1', cursor: undefined },
      { source: 'server', run: 'r1', user: 'u1', cursor: '1' },
    ])
    expect(api.bundle.mock.calls.map(([id]) => id)).toEqual(['turn', 'a', 'b'])
    expect(session.lanes.value.map((lane) => [lane.id, lane.events.length])).toEqual([
      ['turn', clientEvents().length],
      ['server:r1', 4],
    ])
  })

  it('places the server calls where the client learned the run', async () => {
    const api = fakeApi({ turn: clientEvents(), r1: serverEvents() }, [
      { items: [row('r1', { source: 'server' })] },
    ])
    const session = createLabSession(api, vi.fn())
    await session.openRemote(row('turn'))
    await settle()
    const { rows, unaligned } = session.timeline.value
    expect(unaligned).toEqual([])
    const at = new Map(rows.map((item) => [item.event.id, item.at]))
    // The server's first event meets the client's stream_identity (c3).
    expect(at.get('s1')).toBe(at.get('c3'))
    expect(new Set(rows.map((item) => item.event.source))).toEqual(new Set(['client', 'server']))
  })

  it('a failed server read is reported; the client turn stays', async () => {
    const onError = vi.fn()
    const api = fakeApi({ turn: clientEvents() }, [{ items: [row('gone', { source: 'server' })] }])
    const session = createLabSession(api, onError)
    await session.openRemote(row('turn'))
    await settle()
    expect(onError).toHaveBeenCalledWith(expect.stringContaining('服务端调用加载失败'))
    expect(session.lanes.value.map((lane) => lane.id)).toEqual(['turn'])
  })

  it('a turn without a run, or with no server calls, has only its own lane', async () => {
    const api = fakeApi({ turn: clientEvents() }, [{ items: [] }])
    const session = createLabSession(api, vi.fn())
    await session.openRemote(row('turn', { run_id: '' }))
    await settle()
    expect(api.list).not.toHaveBeenCalled()
    await session.openRemote(row('turn'))
    await settle()
    expect(api.list).toHaveBeenCalledTimes(1)
    expect(session.lanes.value.map((lane) => lane.id)).toEqual(['turn'])
  })

  it('a server call opens alone, without looking for anything else', async () => {
    const api = fakeApi({ a: call('a', 0) }, [])
    const session = createLabSession(api, vi.fn())
    await session.openRemote(row('a', { source: 'server' }))
    await settle()
    expect(api.list).not.toHaveBeenCalled()
    expect(session.primaryLane.value).toMatchObject({ id: 'a', source: 'server', runId: 'r1' })
  })

  it('a failed bundle read is reported and rejects', async () => {
    const onError = vi.fn()
    const session = createLabSession(fakeApi({}, []), onError)
    await expect(session.openRemote(row('gone'))).rejects.toThrow('no gone')
    expect(onError).toHaveBeenCalledWith(expect.stringContaining('录制加载失败'))
    expect(session.lanes.value).toEqual([])
  })

  it('opening another recording drops what the previous one still loads', async () => {
    let release: () => void = () => {}
    const api = fakeApi({ first: clientEvents(), second: clientEvents(), a: call('a', 0) }, [
      { items: [row('a', { source: 'server' })] },
    ])
    const list = api.list.getMockImplementation()!
    api.list.mockImplementationOnce(async (query) => {
      await new Promise<void>((resolve) => (release = resolve))
      return list(query)
    })
    const session = createLabSession(api, vi.fn())
    await session.openRemote(row('first'))
    await session.openRemote(row('second', { run_id: '' }))
    release()
    await settle()
    expect(session.lanes.value.map((lane) => lane.id)).toEqual(['second'])
  })
})

describe('an imported file', () => {
  it('opens one lane per recording, the preferred end as primary', () => {
    const session = createLabSession(fakeApi({}, []), vi.fn())
    session.openLocal(bundleOf([...serverEvents(), ...clientEvents()]), 'client')
    expect(session.lanes.value.map((lane) => [lane.id, lane.source])).toEqual([
      ['r1', 'server'],
      ['page-1', 'client'],
    ])
    expect(session.primary.value).toBe('page-1')
  })
})

describe('isLegacyClientBundle', () => {
  it('flags pre-cutover /api/v1/* client bundles without native stream/admission events', () => {
    expect(
      isLegacyClientBundle([
        event({
          id: 'e1',
          kind: 'stream_open',
          meta: { method: 'POST', url: '/api/v1/chat' },
        }),
      ])
    ).toBe(true)
    expect(
      isLegacyClientBundle([
        event({
          id: 'e2',
          kind: 'api_request',
          meta: { method: 'GET', url: '/api/v1/sessions/s1' },
        }),
      ])
    ).toBe(true)
  })

  it('allows native client bundles and ignores server-only events', () => {
    expect(isLegacyClientBundle(clientEvents())).toBe(false)
    expect(
      isLegacyClientBundle([
        event({
          id: 'e3',
          kind: 'api_request',
          meta: { method: 'POST', url: '/api/trees' },
        }),
      ])
    ).toBe(false)
    expect(
      isLegacyClientBundle([
        event({
          id: 'e4',
          kind: 'api_request',
          meta: { method: 'GET', url: '/api/v1/sessions/s1' },
        }),
        event({
          id: 'e5',
          kind: 'stream_open',
          meta: { method: 'GET', url: '/api/branches/b1/events?run=r1' },
        }),
      ])
    ).toBe(false)
    expect(isLegacyClientBundle(serverEvents())).toBe(false)
  })
})
