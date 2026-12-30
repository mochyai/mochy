import { watch } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { sessionTimeKey } from '@/features/chat/stores/activityWindow'
import type { BranchActivity, RunState, TreeActivity } from '@/features/chat/wire'

// Requirements under test:
// - list entries are branches: each tree's activity carries its entries, which
//   replace the tree's entries wholesale; versions are monotonic per tree
// - an entry that stops being listed (another branch grew from its tail) leaves
//   the list, unless it is open or streams here
// - a deleted tree removes all its entries and stops their streams
// - an agent-started entry carries its origin
// - any number of entries stream at once: each owns its stream, timing, probe and
//   replay hold; a new stream of one entry replaces only that entry's previous one
// - an entry's avatars come from the server's responders for its own path, so an
//   entry never opened here shows them; a reply not yet on the server keeps the
//   avatar this tab drew
// - a fork (a branch run before its 202) shows over the open entry until anything is
//   opened, that entry again included, or the entry is deleted; the indicator of a send
//   no entry held carries on as its branch's run, and an account reset aborts the send

const idle: RunState = { running: false, has_unread: false, unread_runs: [] }
const branch = (session: string, partial: Partial<BranchActivity> = {}): BranchActivity => ({
  ...idle,
  session_id: session,
  tree_id: 'tree',
  title: 'Task',
  last_message: `${session} preview`,
  pinned: false,
  updated_at: '2026-10-11T00:00:01Z',
  ...partial,
})
const tree = (version: number, branches: BranchActivity[]) => ({
  tree: { version, branches } satisfies TreeActivity,
})

describe('entries from tree activity', () => {
  beforeEach(() => setActivePinia(createPinia()))

  it('lists one entry per branch with its own run state', () => {
    const store = useChatStore()
    const running = {
      run_id: 'r',
      session_id: 'b',
      status: 'running' as const,
      final_message_id: 0,
    }
    store.applyActivities(
      tree(1, [branch('a'), branch('b', { running: true, active_run: running })])
    )
    expect(store.conversations.map((c) => [c.id, c.treeId, c.lastMessage?.content])).toEqual([
      ['a', 'tree', 'a preview'],
      ['b', 'tree', 'b preview'],
    ])
    expect(store.isConversationRunning('a')).toBe(false)
    expect(store.isConversationRunning('b')).toBe(true)
    // Cloud running is independent of a local stream.
    expect(store.isConversationStreaming('b')).toBe(false)
    expect(store.activities.b?.version).toBe(1)
  })

  // An agent-started entry is marked by its own origin; a fork is one branch
  // of a user tree, so its siblings stay unmarked.
  it('marks the entries an agent started', () => {
    const store = useChatStore()
    const origin = { kind: 'agent', parent_tree_id: 'tree', parent_session_id: 'a' }
    store.applyActivities(tree(1, [branch('a'), branch('fork', { origin })]))
    expect(store.conversations.map((c) => [c.id, c.origin])).toEqual([
      ['a', undefined],
      ['fork', origin],
    ])
  })

  it('applies newer tree versions only, keeping a selected historical node', () => {
    const store = useChatStore()
    store.applyActivities(tree(2, [branch('a', { title: 'Old' })]))
    store.conversations[0]!.sessionId = 'historical'
    store.applyActivities(tree(1, [branch('a', { title: 'Stale' })]))
    expect(store.conversations[0]?.title).toBe('Old')
    store.applyActivities(tree(3, [branch('a', { title: 'New', has_unread: true })]))
    expect(store.conversations[0]?.title).toBe('New')
    expect(store.conversations[0]?.sessionId).toBe('historical')
    expect(store.activities.a?.has_unread).toBe(true)
  })

  it("draws each entry's avatars from its own responders, opened or not", () => {
    const store = useChatStore()
    store.applyActivities(
      tree(1, [
        branch('a', { responders: [{ mode: 'chat', model: 'model-a' }] }),
        branch('b', { responders: [{ mode: 'agent', model: 'model-b', agent_id: 'writer' }] }),
        branch('older-server'),
      ])
    )
    const avatars = Object.fromEntries(store.conversations.map((c) => [c.id, c.avatars]))
    expect(avatars).toEqual({
      a: [{ type: 'model', id: 'model-a' }],
      b: [{ type: 'agent', id: 'writer', modelId: 'model-b' }],
      'older-server': undefined,
    })
  })

  it('keeps the avatar a streaming reply drew until the server lists a responder', () => {
    const store = useChatStore()
    store.applyActivities(tree(1, [branch('a')]))
    const drawn = [{ type: 'model' as const, id: 'model-new' }]
    store.conversations[0]!.avatars = drawn
    store.applyActivities(tree(2, [branch('a', { responders: [] })]))
    expect(store.conversations[0]?.avatars).toEqual(drawn)
    store.applyActivities(
      tree(3, [branch('a', { responders: [{ mode: 'chat', model: 'model-new' }] })])
    )
    expect(store.conversations[0]?.avatars).toEqual(drawn)
  })

  it('drops an entry that is no longer a leaf, unless it is open or streams', () => {
    const store = useChatStore()
    store.applyActivities(tree(1, [branch('a'), branch('b'), branch('c')]))
    store.activeConversationId = 'b'
    store.beginStreamingRequest('c')
    store.applyActivities(tree(2, [branch('grown')]))
    expect(store.conversations.map((c) => c.id).sort()).toEqual(['b', 'c', 'grown'])
    expect(store.isConversationRunning('b')).toBe(false)
    // Left and no longer listed: the next update removes it.
    store.activeConversationId = 'grown'
    store.applyActivities(tree(3, [branch('grown')]))
    expect(store.conversations.map((c) => c.id).sort()).toEqual(['c', 'grown'])
  })

  it('a deleted tree removes its entries, stops their streams, and rejects older deltas', () => {
    const store = useChatStore()
    store.applyActivities(tree(2, [branch('a'), branch('b')]))
    store.messages.a = []
    store.activeConversationId = 'a'
    const { controller } = store.beginStreamingRequest('b')
    store.applyActivities({ tree: { version: 3, deleted: true, branches: [] } })
    store.applyActivities(tree(2, [branch('a')]))
    expect(store.treeActivities.tree?.deleted).toBe(true)
    expect(store.conversations).toHaveLength(0)
    expect(store.messages.a).toBeUndefined()
    expect(store.activeConversationId).toBeNull()
    expect(controller.signal.aborted).toBe(true)
    expect(store.isConversationStreaming('b')).toBe(false)
  })

  it('another server starts from its own versions', () => {
    const store = useChatStore()
    store.applyActivities(tree(5, [branch('a')]))
    store.forgetActivity()
    store.applyActivities(tree(1, [branch('a', { title: 'From the other server' })]))
    expect(store.conversations.find((c) => c.id === 'a')?.title).toBe('From the other server')
  })

  it('reconciles absence only for authoritative reconnect snapshots', () => {
    const store = useChatStore()
    store.applyActivities(tree(2, [branch('a')]))
    store.applyActivities({})
    expect(store.conversations).toHaveLength(1)
    store.applySnapshot({})
    expect(store.conversations).toHaveLength(0)
  })
})

describe('anchored window ledger and projection', () => {
  beforeEach(() => setActivePinia(createPinia()))

  const makeTree = (
    treeId: string,
    version: number,
    updatedAt: string,
    extra: Partial<BranchActivity> = {}
  ): Record<string, TreeActivity> => ({
    [treeId]: {
      version,
      branches: [
        branch(`b_${treeId}`, {
          tree_id: treeId,
          updated_at: updatedAt,
          ...extra,
        }),
      ],
    },
  })

  it('keeps out-of-window SSE deltas in the ledger without leaking them into conversations', () => {
    const store = useChatStore()
    store.applyActivityPage(
      {
        ...makeTree('t2', 1, '2026-10-12T00:00:00Z'),
        ...makeTree('t1', 1, '2026-10-11T00:00:00Z'),
      },
      { nextCursor: 'cursor-1', isHead: true }
    )
    expect(store.hasMoreActivities).toBe(true)
    expect(store.activityNextCursor).toBe('cursor-1')
    expect(store.conversations.map((c) => c.id).sort()).toEqual(['b_t1', 'b_t2'])

    // Older tree below windowTail arrives via SSE: updates ledger only.
    store.applyActivities(makeTree('t0', 2, '2026-10-10T00:00:00Z'))
    expect(store.treeActivities.t0?.version).toBe(2)
    expect(store.conversations.map((c) => c.id).sort()).toEqual(['b_t1', 'b_t2'])

    // When that older tree receives new activity above windowTail, it enters projection.
    store.applyActivities(makeTree('t0', 3, '2026-10-13T00:00:00Z'))
    expect(store.conversations.map((c) => c.id).sort()).toEqual(['b_t0', 'b_t1', 'b_t2'])
  })

  it('projects an out-of-window tree while open or streaming, prunes it when left, and re-projects it when reopened', () => {
    const store = useChatStore()
    store.applyActivityPage(
      { ...makeTree('t2', 1, '2026-10-12T00:00:00Z') },
      { nextCursor: 'cursor-1', isHead: true }
    )
    store.setActiveConversation('b_t0')
    store.applyActivities(makeTree('t0', 1, '2026-10-01T00:00:00Z'))
    expect(store.conversations.map((c) => c.id).sort()).toEqual(['b_t0', 'b_t2'])

    // Leaving the out-of-window entry removes it from projection while keeping it in the ledger.
    store.setActiveConversation('b_t2')
    expect(store.conversations.map((c) => c.id)).toEqual(['b_t2'])
    expect(store.treeActivities.t0?.version).toBe(1)

    // Reopening the out-of-window entry projects it back into conversations synchronously.
    store.setActiveConversation('b_t0')
    expect(store.conversations.map((c) => c.id).sort()).toEqual(['b_t0', 'b_t2'])
  })

  it('removes an unpinned tree from conversations when its rank drops past windowTail', () => {
    const store = useChatStore()
    store.applyActivityPage(
      {
        ...makeTree('t_pin', 1, '2026-10-01T00:00:00Z', { pinned: true }),
        ...makeTree('t_new', 1, '2026-10-12T00:00:00Z'),
      },
      { nextCursor: 'cursor-1', isHead: true }
    )
    expect(store.conversations.map((c) => c.id).sort()).toEqual(['b_t_new', 'b_t_pin'])

    store.applyActivities(makeTree('t_pin', 2, '2026-10-01T00:00:00Z', { pinned: false }))
    expect(store.treeActivities.t_pin?.version).toBe(2)
    expect(store.conversations.map((c) => c.id)).toEqual(['b_t_new'])
  })

  it('projects a mixed frame and a full snapshot with one list write each', () => {
    const store = useChatStore()
    const stamp = '2026-10-12T00:00:00Z'
    store.applySnapshot({ ...makeTree('a', 1, stamp), ...makeTree('b', 1, stamp) })
    const writes = vi.fn()
    const stop = watch(() => store.conversations, writes, { flush: 'sync' })
    store.applyActivities({
      a: { deleted: true, version: 2, branches: [] },
      ...makeTree('c', 1, stamp),
      ...makeTree('d', 1, stamp),
    })
    expect(store.conversations.map((c) => c.id)).toEqual(['b_b', 'b_c', 'b_d'])
    expect(writes).toHaveBeenCalledOnce()
    writes.mockClear()
    store.applySnapshot(makeTree('e', 1, stamp))
    expect(store.conversations.map((c) => c.id)).toEqual(['b_e'])
    expect(store.activities.b_c).toBeUndefined()
    expect(writes).toHaveBeenCalledOnce()
    stop()
  })

  it('tells an entry that left the window from one whose data went', () => {
    const store = useChatStore()
    store.applyActivityPage(
      {
        ...makeTree('t_pin', 1, '2026-10-01T00:00:00Z', { pinned: true }),
        ...makeTree('t_new', 1, '2026-10-12T00:00:00Z'),
      },
      { nextCursor: 'cursor-1', isHead: true }
    )
    const entry = (id: string) => store.conversations.find((c) => c.id === id)!
    const pinned = entry('b_t_pin')
    const fresh = entry('b_t_new')
    // Unpinned past the window's tail: gone from the list, still in its tree.
    store.applyActivities(makeTree('t_pin', 2, '2026-10-01T00:00:00Z', { pinned: false }))
    expect(store.conversations.some((c) => c.id === pinned.id)).toBe(false)
    expect(store.leftData(pinned)).toBe(false)
    // No longer a leaf: another branch grew from its tail.
    store.applyActivities({
      t_new: { version: 2, branches: [branch('grown', { tree_id: 't_new' })] },
    })
    expect(store.leftData(fresh)).toBe(true)
    // Deleted here.
    store.removeConversation('grown')
    expect(
      store.leftData({ id: 'grown', treeId: 't_new', title: '', updatedAt: 0, unreadCount: 0 })
    ).toBe(true)
  })

  it('keeps unchanged trees intact and forgets absent trees only inside the returned range', () => {
    const store = useChatStore()
    store.applyActivityPage(
      {
        ...makeTree('t3', 5, '2026-10-13T00:00:00Z', { title: 'Keep me' }),
        ...makeTree('t2', 2, '2026-10-12T00:00:00Z', { title: 'Deleted in range' }),
        ...makeTree('t1', 1, '2026-10-11T00:00:00Z', { title: 'Tail' }),
      },
      { nextCursor: 'cursor-1', isHead: true }
    )
    // Out-of-window tree sitting in ledger below t1.
    store.applyActivities(makeTree('t0', 1, '2026-10-10T00:00:00Z', { title: 'Below window' }))

    // Reconnect head snapshot: t3 is unchanged, t2 is absent (forgotten), t1 is present, t0 is below range (kept in ledger).
    store.applyActivityPage(
      {
        t3: { version: 5, unchanged: true, branches: [] },
        ...makeTree('t1', 1, '2026-10-11T00:00:00Z', { title: 'Tail' }),
      },
      { nextCursor: 'cursor-2', isHead: true }
    )
    expect(store.treeActivities.t3?.branches[0]?.title).toBe('Keep me')
    expect(store.treeActivities.t2).toBeUndefined()
    expect(store.treeActivities.t0?.version).toBe(1)
    expect(store.conversations.map((c) => c.id).sort()).toEqual(['b_t1', 'b_t3'])

    // Paging down with no nextCursor completes the window and projects t0.
    store.applyActivityPage(
      { ...makeTree('t0', 1, '2026-10-10T00:00:00Z', { title: 'Below window' }) },
      { isHead: false }
    )
    expect(store.hasMoreActivities).toBe(false)
    expect(store.activityWindowTail).toBeNull()
    expect(store.conversations.map((c) => c.id).sort()).toEqual(['b_t0', 'b_t1', 'b_t3'])
  })

  it('builds activityStreamParams with limit clamped to [50, 200] and known versions in window', () => {
    const store = useChatStore()
    expect(store.activityStreamParams()).toEqual({ limit: 50, known: {} })

    const page: Record<string, TreeActivity> = {}
    for (let i = 1; i <= 65; i++) {
      const ts = new Date(Date.UTC(2026, 9, 1, 0, i)).toISOString()
      Object.assign(page, makeTree(`t${String(i).padStart(3, '0')}`, i, ts))
    }
    store.applyActivityPage(page, { nextCursor: 'c-65', isHead: true })
    // Add an out-of-window tree and a deleted tree: neither belongs in `known`.
    store.applyActivities(makeTree('t_old', 99, '2025-01-01T00:00:00Z'))
    store.applyActivities({ t_gone: { version: 7, deleted: true, branches: [] } })

    const params = store.activityStreamParams()
    expect(params.limit).toBe(65)
    expect(Object.keys(params.known)).toHaveLength(65)
    expect(params.known.t001).toBe(1)
    expect(params.known.t065).toBe(65)
    expect(params.known.t_old).toBeUndefined()
    expect(params.known.t_gone).toBeUndefined()
  })

  it('projects branches per row against activityWindowTail so old branches on active trees do not create holes', () => {
    const store = useChatStore()
    store.applyActivityPage(
      {
        t_mixed: {
          version: 1,
          branches: [
            branch('b_recent', { tree_id: 't_mixed', updated_at: '2026-10-12T00:00:00Z' }),
            branch('b_ancient', { tree_id: 't_mixed', updated_at: '2026-07-01T00:00:00Z' }),
            branch('b_pinned_old', {
              tree_id: 't_mixed',
              updated_at: '2026-06-01T00:00:00Z',
              pinned: true,
            }),
          ],
        },
        ...makeTree('t_tail', 1, '2026-10-11T00:00:00Z'),
      },
      { nextCursor: 'cursor-1', isHead: true }
    )
    // Recent and pinned branches render; 3-month-old unpinned sibling stays in ledger only.
    expect(store.conversations.map((c) => c.id).sort()).toEqual([
      'b_pinned_old',
      'b_recent',
      'b_t_tail',
    ])
    expect(store.activities.b_ancient?.version).toBe(1)

    // Opening the old branch via search/deep-link projects it while open, and leaving prunes it back out.
    store.setActiveConversation('b_ancient')
    expect(store.conversations.map((c) => c.id).sort()).toEqual([
      'b_ancient',
      'b_pinned_old',
      'b_recent',
      'b_t_tail',
    ])
    store.setActiveConversation('b_recent')
    expect(store.conversations.map((c) => c.id).sort()).toEqual([
      'b_pinned_old',
      'b_recent',
      'b_t_tail',
    ])

    // Once pagination finishes (windowTail clears), the old branch projects naturally.
    store.applyActivityPage({}, { isHead: false })
    expect(store.conversations.map((c) => c.id).sort()).toEqual([
      'b_ancient',
      'b_pinned_old',
      'b_recent',
      'b_t_tail',
    ])
  })

  it('computes pageTail from pageTrees directly (not SSE-bumped ledger) and falls back only on unchanged trees', () => {
    const store = useChatStore()
    // Live SSE bumps t1 ahead of the in-flight page snapshot.
    store.applyActivities(makeTree('t1', 5, '2026-10-15T00:00:00Z', { title: 'Bumped live' }))
    store.applyActivities(makeTree('t3', 2, '2026-10-13T00:00:00Z', { title: 'Cached v2' }))

    // Page arrives with t3 unchanged (v2), t2 (10-12), and stale t1 (v1, 10-10) matching nextCursor.
    store.applyActivityPage(
      {
        t3: { version: 2, unchanged: true, branches: [] },
        ...makeTree('t2', 1, '2026-10-12T00:00:00Z'),
        ...makeTree('t1', 1, '2026-10-10T00:00:00Z', { title: 'Older page snapshot' }),
      },
      { nextCursor: 'cursor-1', isHead: true }
    )
    // Ledger keeps newer v5 for t1, while activityWindowTail uses pageTrees.t1 (10-10), not 10-15!
    expect(store.treeActivities.t1?.version).toBe(5)
    expect(store.activityWindowTail).toEqual({
      pinned: false,
      maxUpdatedAt: sessionTimeKey('2026-10-10T00:00:00Z'),
      treeId: 't1',
    })
    // A tree at 10-11 falls inside [top .. 10-10] and projects cleanly without a hole.
    store.applyActivities(makeTree('t_mid', 1, '2026-10-11T00:00:00Z'))
    expect(store.conversations.map((c) => c.id).sort()).toEqual(['b_t1', 'b_t2', 'b_t3', 'b_t_mid'])

    // When the tail tree itself is unchanged, pageTail falls back to its ledger entry.
    store.applyActivityPage(
      {
        t3: { version: 2, unchanged: true, branches: [] },
      },
      { nextCursor: 'cursor-2', isHead: true }
    )
    expect(store.activityWindowTail).toEqual({
      pinned: false,
      maxUpdatedAt: sessionTimeKey('2026-10-13T00:00:00Z'),
      treeId: 't3',
    })
  })

  it('compares activity timestamps at nanosecond precision and normalizes timezone offsets', () => {
    expect(sessionTimeKey('2026-10-11T08:00:00.123456789+08:00')).toBe(
      '2026-10-11T00:00:00123456789'
    )
    expect(sessionTimeKey('2026-10-11T00:00:00.123456789Z')).toBe('2026-10-11T00:00:00123456789')
    expect(sessionTimeKey('2026-10-11T00:00:00.123456788Z')).toBe('2026-10-11T00:00:00123456788')

    const store = useChatStore()
    store.applyActivityPage(
      {
        ...makeTree('t_tail', 1, '2026-10-11T00:00:00.123456789Z'),
      },
      { nextCursor: 'cursor-1', isHead: true }
    )
    // 1 nanosecond older than tail (same millisecond!) must stay outside the window.
    store.applyActivities(makeTree('t_1ns_older', 1, '2026-10-11T00:00:00.123456788Z'))
    expect(store.conversations.map((c) => c.id)).toEqual(['b_t_tail'])

    // 1 nanosecond newer (via +08:00 offset) enters the window.
    store.applyActivities(makeTree('t_1ns_newer', 1, '2026-10-11T08:00:00.123456790+08:00'))
    expect(store.conversations.map((c) => c.id).sort()).toEqual(['b_t_1ns_newer', 'b_t_tail'])
  })
})

describe('streams per entry', () => {
  beforeEach(() => setActivePinia(createPinia()))

  it('entries stream at once; a new stream of one entry replaces only its own', () => {
    const store = useChatStore()
    expect(store.isStreaming).toBe(false)
    const a = store.beginStreamingRequest('a')
    const b = store.beginStreamingRequest('b')
    expect(a.controller.signal.aborted).toBe(false)
    expect(store.isConversationStreaming('a')).toBe(true)
    expect(store.isConversationStreaming('b')).toBe(true)
    expect(store.isConversationStreaming(null)).toBe(false)
    expect(store.streamSignal('a')).toBe(a.controller.signal)

    const again = store.beginStreamingRequest('a')
    expect(a.controller.signal.aborted).toBe(true)
    expect(b.controller.signal.aborted).toBe(false)
    // The replaced request's completion leaves the new stream in place.
    store.completeStreamingRequest(a.requestId)
    expect(store.streamSignal('a')).toBe(again.controller.signal)

    store.completeStreamingRequest(again.requestId)
    expect(store.isConversationStreaming('a')).toBe(false)
    expect(store.isStreaming).toBe(true)
    store.abortStreamingRequest('b')
    expect(b.controller.signal.aborted).toBe(true)
    expect(store.isStreaming).toBe(false)
  })

  it('adopting an external controller (a resume) streams that entry', () => {
    const store = useChatStore()
    const other = store.beginStreamingRequest('other')
    const external = new AbortController()
    const { requestId } = store.adoptStreamingRequest(external, 'resumed')
    expect(store.streamSignal('resumed')).toBe(external.signal)
    expect(other.controller.signal.aborted).toBe(false)
    store.completeStreamingRequest(requestId)
    expect(store.isConversationStreaming('resumed')).toBe(false)
  })

  it('removing an entry drops its whole run record', () => {
    const store = useChatStore()
    const { controller } = store.beginStreamingRequest('a')
    store.holdReplay('a')
    store.removeConversation('a')
    expect(controller.signal.aborted).toBe(true)
    expect(store.runTiming('a')).toBeUndefined()
    expect(store.isReplayHeld('a')).toBe(false)
    expect(store.getConversationStreamVersion('a')).toBe(0)
  })

  // A draft's composer becomes its branch's: what it holds moves, and the draft's key keeps
  // nothing.
  it('a composer handed to another key moves what it holds', () => {
    const store = useChatStore()
    const image = { id: 'i', size: 1, mimeType: 'image/png', data: 'AA==' }
    store.setDraft('draft-1', 'typed meanwhile')
    store.composerImageDrafts.set('draft-1', [image])
    store.restoreToComposer('draft-1', 'taken back')
    store.moveComposer('draft-1', 'session_1')
    expect(store.drafts).toEqual({ session_1: 'typed meanwhile' })
    expect(store.composerImageDrafts.get('session_1')).toEqual([image])
    expect(store.composerImageDrafts.has('draft-1')).toBe(false)
    expect(store.composerRestores).toEqual({ session_1: [{ text: 'taken back' }] })
  })

  it('replay holds belong to one entry and only their own token releases them', () => {
    const store = useChatStore()
    const a = store.holdReplay('a')
    store.holdReplay('b')
    store.releaseReplay(Symbol('stale'))
    expect(store.isReplayHeld('a')).toBe(true)
    store.releaseReplay(a)
    expect(store.isReplayHeld('a')).toBe(false)
    expect(store.isReplayHeld('b')).toBe(true)
  })

  it('hydrate initializes once', () => {
    const store = useChatStore()
    store.hydrate([{ id: 'c-1', title: 'Chat 1', updatedAt: 1, unreadCount: 0 }], { 'c-1': [] })
    store.hydrate([], {})
    expect(store.conversations).toHaveLength(1)
    expect(store.messages['c-1']).toEqual([])
  })
})

describe('local run timing per entry', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.useFakeTimers()
    vi.setSystemTime(10000)
  })
  afterEach(() => vi.useRealTimers())

  it('each entry keeps its own timing through switches; completion is idempotent', () => {
    const store = useChatStore()
    const a = store.beginStreamingRequest('a')
    vi.setSystemTime(12000)
    const b = store.beginStreamingRequest('b')
    store.setActiveConversation('c')
    vi.setSystemTime(15000)
    store.completeStreamingRequest(a.requestId)
    vi.setSystemTime(20000)
    store.completeStreamingRequest(a.requestId)
    expect(store.runTiming('a')).toMatchObject({
      requestId: a.requestId,
      startedAt: 10000,
      finishedAt: 15000,
    })
    expect(store.runTiming('b')).toMatchObject({ requestId: b.requestId, startedAt: 12000 })
    expect(store.runTiming('b')?.finishedAt).toBeUndefined()
    store.reset()
    expect(store.runTiming('a')).toBeUndefined()
    expect(store.runTiming('b')).toBeUndefined()
  })

  it('server start time updates only its live request and keeps the timing object', () => {
    const store = useChatStore()
    const a = store.beginStreamingRequest('a')
    const b = store.beginStreamingRequest('b')
    const timing = store.runTiming('a')
    store.setRunStartedAt(a.requestId, 1000)
    expect(store.runTiming('a')).toBe(timing)
    expect(timing?.startedAt).toBe(1000)
    expect(store.runTiming('b')?.startedAt).toBe(10000)
    store.setRunStartedAt(a.requestId, NaN)
    expect(timing?.startedAt).toBe(1000)
    store.beginStreamingRequest('a')
    store.setRunStartedAt(a.requestId, 2000)
    expect(store.runTiming('a')?.startedAt).toBe(10000)
    store.completeStreamingRequest(b.requestId)
    store.setRunStartedAt(b.requestId, 2000)
    expect(store.runTiming('b')?.startedAt).toBe(10000)
  })

  it('actor name and phase reach only their live request', () => {
    const store = useChatStore()
    const a = store.beginStreamingRequest('a', '代码助手')
    const b = store.beginStreamingRequest('b', 'Claude')
    store.setRunActorName(a.requestId, 'Agent A')
    store.setRunPhase(b.requestId, 'compacting')
    expect(store.runTiming('a')).toMatchObject({ actorName: 'Agent A' })
    expect(store.runTiming('a')?.phase).toBeUndefined()
    expect(store.runTiming('b')).toMatchObject({ actorName: 'Claude', phase: 'compacting' })
    const replaced = store.beginStreamingRequest('a')
    store.setRunActorName(a.requestId, '旧任务')
    expect(store.runTiming('a')?.actorName).toBeUndefined()
    store.completeStreamingRequest(replaced.requestId)
    store.setRunPhase(replaced.requestId, 'compacting')
    expect(store.runTiming('a')?.phase).toBeUndefined()
  })

  it('an abort freezes the timing and settles pending tool state', () => {
    const store = useChatStore()
    store.beginStreamingRequest('b')
    store.setConversationMessages('b', [
      {
        id: 'm',
        conversationId: 'b',
        role: 'assistant',
        content: '',
        timestamp: 10000,
        retryInfo: { reason: 'request_failed' },
        streamConnected: true,
        tool_calls: [{ id: 't', name: 'exec_command', status: 'running', awaitingResult: true }],
      },
    ])
    vi.setSystemTime(16000)
    store.abortStreamingRequest('b')
    expect(store.runTiming('b')?.finishedAt).toBe(16000)
    const message = store.messages.b![0]!
    expect(message.tool_calls![0]).toMatchObject({ awaitingResult: false, status: 'done' })
    expect(message.retryInfo).toBeUndefined()
    expect(message.streamConnected).toBe(false)
  })
})

describe('run probe handoff per entry', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.useFakeTimers()
    vi.setSystemTime(10000)
  })
  afterEach(() => vi.useRealTimers())

  it('adopting the stream the probe found keeps its timing object and gives it the real id', () => {
    const store = useChatStore()
    const probe = store.beginRunProbe('a', 'Agent')
    expect(probe.requestId).toBe(0)
    vi.setSystemTime(13000)
    const { requestId } = store.adoptStreamingRequest(new AbortController(), 'a', 'Agent 2', {
      probe,
    })
    expect(store.runTiming('a')).toBe(probe)
    expect(probe).toMatchObject({ requestId, startedAt: 10000, actorName: 'Agent 2' })
    store.endRunProbe(probe)
    expect(store.runTiming('a')).toBe(probe)
  })

  it('a probe that found nothing gives back what that entry showed before', () => {
    const store = useChatStore()
    const run = store.beginStreamingRequest('a')
    store.completeStreamingRequest(run.requestId)
    const finished = store.runTiming('a')
    const probe = store.beginRunProbe('a')
    const other = store.beginRunProbe('b')
    expect(store.runTiming('a')).toBe(probe)
    store.endRunProbe(probe)
    expect(store.runTiming('a')).toBe(finished)
    store.endRunProbe(other)
    expect(store.runTiming('b')).toBeUndefined()
  })

  it('a probe replacing an earlier one of the same entry gives back what that one replaced', () => {
    const store = useChatStore()
    const first = store.beginRunProbe('a')
    const second = store.beginRunProbe('a')
    store.endRunProbe(first)
    expect(store.runTiming('a')).toBe(second)
    store.endRunProbe(second)
    expect(store.runTiming('a')).toBeUndefined()
  })

  it('a probe the indicator moved past is not carried on: adopting starts fresh', () => {
    const store = useChatStore()
    const stale = store.beginRunProbe('a')
    store.beginRunProbe('a')
    vi.setSystemTime(12000)
    const fresh = store.adoptStreamingRequest(new AbortController(), 'a', undefined, {
      probe: stale,
    })
    expect(store.runTiming('a')).not.toBe(stale)
    expect(store.runTiming('a')).toMatchObject({ requestId: fresh.requestId, startedAt: 12000 })
  })

  it('adopting a stream no entry held until its 202 carries on the indicator it showed', () => {
    const store = useChatStore()
    const held = store.newRunTiming('Agent')
    held.stopping = true
    vi.setSystemTime(12000)
    const { requestId } = store.adoptStreamingRequest(new AbortController(), 'b', 'Agent', { held })
    expect(store.runTiming('b')).toBe(held)
    expect(held).toMatchObject({ requestId, conversationId: 'b', startedAt: 10000, stopping: true })
  })

  it('adopting without a probe starts fresh even while a probe is shown', () => {
    const store = useChatStore()
    const probe = store.beginRunProbe('a')
    vi.setSystemTime(11000)
    store.adoptStreamingRequest(new AbortController(), 'a')
    expect(store.runTiming('a')).not.toBe(probe)
    expect(store.runTiming('a')).toMatchObject({ startedAt: 11000 })
  })
})

// A queued turn delivered while its real turn is held back with a replay stays
// shown until the replay shows that turn: never a frame with neither on screen.
describe('queued turns across a replay hold', () => {
  beforeEach(() => setActivePinia(createPinia()))
  const turn = (localId: string, inboxId: number) => ({
    localId,
    inboxId,
    text: localId,
    status: 'queued' as const,
    deliver: 'next_call' as const,
  })
  const shown = (store: ReturnType<typeof useChatStore>) =>
    store.shownQueuedInputs('c').map((item) => item.localId)

  it('keeps a delivered turn shown while held and lets it go with the release', () => {
    const store = useChatStore()
    store.addQueuedInput('c', turn('a', 1))
    store.addQueuedInput('c', turn('b', 2))
    const hold = store.holdReplay('c')
    store.handOffQueuedInput('c', 'a')
    expect(store.queuedInputs.c?.map((item) => item.localId)).toEqual(['b'])
    expect(shown(store)).toEqual(['a', 'b'])
    store.releaseReplay(hold)
    expect(shown(store)).toEqual(['b'])
  })

  it('without a hold a delivered turn leaves at once', () => {
    const store = useChatStore()
    store.addQueuedInput('c', turn('a', 1))
    store.handOffQueuedInput('c', 'a')
    expect(shown(store)).toEqual([])
  })

  it('anything other than a delivery leaves at once, hold or not', () => {
    const store = useChatStore()
    store.addQueuedInput('c', turn('a', 1))
    store.holdReplay('c')
    store.removeQueuedInput('c', 'a')
    expect(shown(store)).toEqual([])
  })

  it('another conversation’s release does not let it go; removing the conversation does', () => {
    const store = useChatStore()
    store.addQueuedInput('c', turn('a', 1))
    store.holdReplay('c')
    const other = store.holdReplay('d')
    store.handOffQueuedInput('c', 'a')
    store.releaseReplay(other)
    expect(shown(store)).toEqual(['a'])
    store.removeConversation('c')
    expect(shown(store)).toEqual([])
  })
})

describe('the view over the open entry', () => {
  beforeEach(() => setActivePinia(createPinia()))
  const layer = (sourceId: string) => ({ sourceId, path: [], messages: [] })
  const asked = { conversationId: 'source', role: 'user' as const, timestamp: 1 }
  const listSource = (store: ReturnType<typeof useChatStore>) => {
    store.conversations = [{ id: 'source', title: 'Source', updatedAt: 1, unreadCount: 0 }]
    store.setActiveConversation('source')
  }
  // A view whose send ended without its 202: its user turn is its only copy.
  const ended = (store: ReturnType<typeof useChatStore>) => {
    const image = { mimeType: 'image/png', data: 'AA==' }
    const view = store.showView(layer('source'))
    view.messages.push({ ...asked, id: 'q', content: 'asked again', attachments: [image] })
    return { view, image }
  }

  it('shows until anything is opened, the entry itself again included', () => {
    const store = useChatStore()
    store.setActiveConversation('source')
    const view = store.showView(layer('source'))
    expect(store.viewOf('source')).toBe(view)
    expect(store.showsView('source')).toBe(true)
    expect(store.viewOf('other')).toBeUndefined()
    store.setActiveConversation('other')
    expect(store.viewOf('source')).toBeUndefined()
    store.setActiveConversation('source')
    store.showView(layer('source'))
    store.setActiveConversation('source')
    expect(store.viewOf('source')).toBeUndefined()
  })

  it('left at a map node, its entry reads its history again when next shown, unless it streams here', () => {
    const store = useChatStore()
    store.setActiveConversation('source')
    store.showView(layer('source'))
    store.setActiveConversation('other')
    expect(store.needsHistoryReload.has('source')).toBe(true)
    store.needsHistoryReload.clear()
    store.setActiveConversation('source')
    store.beginStreamingRequest('source')
    store.showView(layer('source'))
    store.setActiveConversation('other')
    expect(store.needsHistoryReload.has('source')).toBe(false)
  })

  it('left once a send went from it, its entry reads nothing again', () => {
    const store = useChatStore()
    store.setActiveConversation('source')
    store.showView({ ...layer('source'), timing: store.newRunTiming() })
    store.setActiveConversation('other')
    expect(store.needsHistoryReload.has('source')).toBe(false)
  })

  it('holds a run of its own only once a send went from it', () => {
    const store = useChatStore()
    const view = store.showView(layer('source'))
    expect(store.heldView('source')).toBeUndefined()
    view.timing = store.newRunTiming()
    expect(store.heldView('source')).toBe(view)
  })

  it('shows the path, then its own exchange, in place of the entry’s messages', () => {
    const store = useChatStore()
    const view = store.showView({
      ...layer('source'),
      path: [{ ...asked, id: 'q1', content: 'kept' }],
    })
    view.messages.push({ ...asked, id: 'q2', content: 'edited' })
    expect(store.viewMessages('source')?.map((m) => m.content)).toEqual(['kept', 'edited'])
    expect(store.viewMessages('other')).toBeUndefined()
  })

  it.each([
    [
      'another entry is opened',
      (store: ReturnType<typeof useChatStore>) => store.setActiveConversation('other'),
    ],
    [
      'the entry is opened again',
      (store: ReturnType<typeof useChatStore>) => store.setActiveConversation('source'),
    ],
    [
      'another view replaces it',
      (store: ReturnType<typeof useChatStore>) => void store.showView(layer('source')),
    ],
  ])('ended without its 202, gives its user turn back to the composer once %s', (_, leave) => {
    const store = useChatStore()
    listSource(store)
    const { image } = ended(store)
    leave(store)
    expect(store.composerRestores.source).toEqual([{ text: 'asked again', attachments: [image] }])
    // Once only: it is gone.
    store.setActiveConversation('other')
    expect(store.composerRestores.source).toHaveLength(1)
  })

  it('still sending, or gone with its deleted entry or the account, gives nothing back', () => {
    const store = useChatStore()
    listSource(store)
    const { view } = ended(store)
    view.pending = { controller: new AbortController() }
    store.setActiveConversation('other')
    expect(store.composerRestores.source).toBeUndefined()

    store.setActiveConversation('source')
    ended(store)
    store.removeConversation('source')
    expect(store.composerRestores.source).toBeUndefined()

    listSource(store)
    ended(store)
    store.reset()
    expect(store.composerRestores).toEqual({})
  })

  it('gives nothing back for a retry, which has no user turn', () => {
    const store = useChatStore()
    listSource(store)
    const view = store.showView(layer('source'))
    view.messages.push({ ...asked, id: 'a', role: 'assistant', content: '', status: 'error' })
    store.setActiveConversation('other')
    expect(store.composerRestores.source).toBeUndefined()
  })

  it('goes with its entry when that is deleted', () => {
    const store = useChatStore()
    listSource(store)
    store.showView(layer('source'))
    store.removeConversation('source')
    expect(store.viewOf('source')).toBeUndefined()
    expect(store.activeConversationId).toBeNull()
  })

  it('an account reset aborts every send not admitted yet, shown or not', () => {
    const store = useChatStore()
    const unseen = new AbortController()
    const shown = new AbortController()
    store.unadmittedSends.add(unseen)
    store.showView({ ...layer('source'), pending: { controller: shown } })
    store.unadmittedSends.add(shown)
    store.reset()
    expect([unseen.signal.aborted, shown.signal.aborted]).toEqual([true, true])
    expect(store.viewOf('source')).toBeUndefined()
  })

  // An update reloads the page once nothing streams: a send no entry holds yet streams too.
  it('a send not admitted yet counts as streaming', () => {
    const store = useChatStore()
    const send = new AbortController()
    store.unadmittedSends.add(send)
    expect(store.isStreaming).toBe(true)
    store.unadmittedSends.delete(send)
    expect(store.isStreaming).toBe(false)
  })
})
