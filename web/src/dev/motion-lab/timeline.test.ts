import { describe, expect, it } from 'vitest'
import {
  alignLanes,
  appendEvents,
  createTimelineBuilder,
  focusOf,
  inFocus,
  rowAt,
  rowForCall,
  rowForMessage,
  type Lane,
} from './timeline'
import { clientEvents, event, serverEvents } from './fixtures'

const buildTimeline = (lanes: Lane[], primary: string) => createTimelineBuilder()(lanes, primary)

// Requirements under test (dual-end merge):
// - a client recording and the server recording of the same run merge into one timeline
// - each end is ordered and played by its own monotonic clock; wall clocks of the
//   two ends are never subtracted (the server clock here runs an hour ahead)
// - each event keeps its own end's real time for display
// - a timeline event leads to its model call and chat message, and back

const lanes = (): Lane[] => [
  { id: 'page-1', source: 'client', events: clientEvents() },
  { id: 'r1', source: 'server', runId: 'r1', events: serverEvents() },
]
const order = (primary = 'page-1', input = lanes()) =>
  buildTimeline(input, primary).rows.map((row) => row.event.id)

describe('merging both ends of a run', () => {
  it('places the server run at the moment the client learned the run, by monotonic offsets', () => {
    const shifts = alignLanes(lanes(), 'page-1')
    // Client axis starts at its first event; server's first event of r1 meets stream_identity.
    expect(shifts.get('page-1')).toBe(-1000)
    expect(serverEvents()[0]!.offset_ms + shifts.get('r1')!).toBe(1500 - 1000)
  })

  it('orders across ends by the aligned axis, never by wall clock', () => {
    expect(order()).toEqual([
      'c1',
      'c2',
      'c3',
      'c4',
      's1',
      's2',
      's3',
      's4',
      'c5',
      's5',
      's6',
      'c6',
    ])
    // Sorting by wall clock would put every server event after every client event.
    const byWall = [...clientEvents(), ...serverEvents()].sort((a, b) => a.at.localeCompare(b.at))
    expect(byWall.map((e) => e.source).join()).toMatch(/^(client,)+server/)
  })

  it('keeps each end in its own order: same offset falls back to sequence, ties go to the primary', () => {
    const rows = buildTimeline(lanes(), 'page-1').rows
    const at500 = rows.filter((row) => row.at === 500).map((row) => row.event.id)
    expect(at500).toEqual(['c3', 'c4', 's1'])
    // Each lane's subsequence is exactly its own (offset, sequence) order.
    for (const lane of lanes()) {
      const own = rows.filter((row) => row.lane === lane.id).map((row) => row.event.id)
      expect(own).toEqual(lane.events.map((e) => e.id))
    }
  })

  it('plays on the primary end: switching the primary moves the other end, not the order', () => {
    const rows = buildTimeline(lanes(), 'r1').rows
    // Server axis starts at its first event (offset 50); the client page began 500ms earlier.
    expect(rows[0]!.at).toBe(-500)
    expect(rows.find((row) => row.event.id === 's1')!.at).toBe(0)
    // Only the tie at the anchor changes hands: the primary goes first.
    const expected = order().filter((id) => id !== 's1')
    expected.splice(2, 0, 's1')
    expect(rows.map((row) => row.event.id)).toEqual(expected)
  })

  it('shows each event at its own end’s real time', () => {
    const rows = buildTimeline(lanes(), 'page-1').rows
    const byId = new Map(rows.map((row) => [row.event.id, row]))
    expect(byId.get('c3')!.event.at).toBe('2026-10-07T10:00:01.500Z')
    expect(byId.get('s1')!.event.at).toBe('2026-10-07T11:00:00.050Z')
    // Same axis position, different real times: neither was converted to the other.
    expect(byId.get('c3')!.at).toBe(byId.get('s1')!.at)
  })

  it('lists a lane without a shared run as unaligned instead of guessing its position', () => {
    const extra: Lane = {
      id: 'r9',
      source: 'server',
      runId: 'r9',
      events: [event({ id: 'x1', recording_id: 'r9', source: 'server', run_id: 'r9' })],
    }
    const timeline = buildTimeline([...lanes(), extra], 'page-1')
    expect(timeline.unaligned).toEqual(['r9'])
    expect(timeline.rows.some((row) => row.lane === 'r9')).toBe(false)
  })

  it('aligns a client page that has no stream_identity yet through its first event of the run', () => {
    const client = clientEvents().filter((e) => e.kind !== 'stream_identity')
    client[2] = { ...client[2]!, run_id: 'r1' }
    const timeline = buildTimeline(
      [{ id: 'page-1', source: 'client', events: client }, lanes()[1]!],
      'page-1'
    )
    expect(timeline.unaligned).toEqual([])
  })
})

describe('raw stream text', () => {
  it('decodes SSE fragments per connection, across chunk boundaries', () => {
    const rows = buildTimeline(lanes(), 'page-1').rows
    const byId = new Map(rows.map((row) => [row.event.id, row]))
    expect(byId.get('c4')!.label).toBe('TEXT_MESSAGE_START')
    expect(byId.get('c5')!.label).toBe('TEXT_MESSAGE_CONTENT')
    expect(byId.get('c6')!.label).toBe('TOOL_CALL_START')
    expect(byId.get('c6')!.toolCallIds).toEqual(['tc1'])
    expect(byId.get('c6')!.messageIds).toEqual(['m1'])
  })

  it('a builder decodes each fragment once when pages arrive one by one', () => {
    const build = createTimelineBuilder()
    const lane: Lane = { id: 'page-1', source: 'client', events: [] }
    const all = clientEvents()
    appendEvents(lane, all.slice(0, 5))
    build([lane], 'page-1')
    appendEvents(lane, all.slice(5))
    const rows = build([lane], 'page-1').rows
    expect(rows.find((row) => row.event.id === 'c6')!.label).toBe('TOOL_CALL_START')
  })

  it('appending a page drops duplicates and keeps the lane’s own order', () => {
    const lane: Lane = { id: 'page-1', source: 'client', events: [] }
    const all = clientEvents()
    appendEvents(lane, all.slice(2, 5))
    appendEvents(lane, [...all.slice(0, 3), all[3]!])
    expect(lane.events.map((e) => e.id)).toEqual(['c1', 'c2', 'c3', 'c4', 'c5'])
  })

  it('summarizes model calls from the server end', () => {
    const { calls } = buildTimeline(lanes(), 'page-1')
    expect(calls).toEqual([
      expect.objectContaining({ id: 'llm1', name: 'glm-5', status: 'HTTP 200' }),
    ])
  })
})

describe('locating both ways', () => {
  const timeline = () => buildTimeline(lanes(), 'page-1')

  it('a client chunk leads to its chat message and the model call that produced it', () => {
    const t = timeline()
    const row = t.rows.find((r) => r.event.id === 'c5')!
    expect(focusOf(row, t)).toEqual({ callId: 'llm1', messageIds: ['m1'], toolCallIds: [] })
  })

  it('a model call event leads to every message and tool call it produced', () => {
    const t = timeline()
    const row = t.rows.find((r) => r.event.id === 's2')!
    const focus = focusOf(row, t)
    expect(focus.callId).toBe('llm1')
    expect(focus.messageIds).toEqual(['m1'])
    expect(focus.toolCallIds).toEqual(['tc1'])
    // Related rows of both ends are highlighted together.
    const related = t.rows.filter((r) => inFocus(r, focus)).map((r) => r.event.id)
    expect(related).toEqual(expect.arrayContaining(['c4', 'c5', 'c6', 's2', 's3', 's5', 's6']))
    expect(related).not.toContain('c1')
  })

  it('a rendered message or tool row leads back to its first timeline event', () => {
    const rows = timeline().rows
    expect(rows[rowForMessage(rows, 'm1')]!.event.id).toBe('c4')
    expect(rows[rowForMessage(rows, 'm1:tc:tc1')]!.event.id).toBe('c6')
    expect(rows[rowForMessage(rows, 'tc-tc1')]!.event.id).toBe('c6')
    expect(rowForMessage(rows, 'unknown')).toBe(-1)
    expect(rows[rowForCall(rows, 'llm1')]!.event.id).toBe('s2')
  })

  it('finds the row at a playback position', () => {
    const rows = timeline().rows
    expect(rowAt(rows, -1)).toBe(-1)
    expect(rows[rowAt(rows, 505)]!.event.id).toBe('s1')
    expect(rowAt(rows, 1e9)).toBe(rows.length - 1)
  })
})
