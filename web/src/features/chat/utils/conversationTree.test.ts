import { describe, expect, it, vi } from 'vitest'
import {
  addLiveRunPlaceholders,
  buildConversationTree,
  buildConversationTreeFromMap,
  loadConversationTree,
} from './conversationTree'
import type { LiveRunStatus } from './conversationMapLayout'
import { conversationWorkGroups } from './conversationWorkGroups'
import type { BranchActivity, NativeMessageRow, NativeTreeMapNode } from '@/features/chat/wire'
import { nativeRow, nativeToolResultRow } from '../__tests__/nativeRowFixture'

const row = (
  no: number,
  parentNo = 0,
  role: 'user' | 'assistant' | 'tool' = 'assistant',
  branchId = 'b1'
): NativeMessageRow =>
  nativeRow({
    no,
    parent_no: parentNo,
    branch_id: branchId,
    role,
    text: String(no),
    created_at: `2026-09-24T00:00:${String(no).padStart(2, '0')}Z`,
  })

const options = { mergeTools: false }

describe('persisted conversation tree', () => {
  it('discovers siblings recursively, deduplicates shared ancestors and preserves chronology', async () => {
    const root = row(1, 0, 'user', 'left')
    const left: NativeMessageRow = {
      ...row(2, 1, 'assistant', 'left'),
      siblings: {
        current: 1,
        total: 2,
        options: [
          { no: 2, branch_id: 'left' },
          { no: 3, branch_id: 'right' },
        ],
      },
    }
    const fetch = vi.fn(async () => ({
      messages: [root, left, row(3, 1, 'assistant', 'right'), row(4, 2, 'user', 'left')],
    }))
    const tree = await loadConversationTree('tree', 'left', fetch, options)
    expect(fetch).toHaveBeenCalledTimes(1)
    expect(fetch).toHaveBeenCalledWith('tree')
    expect(tree.nodes.map((n) => [n.id, n.parentId])).toEqual([
      ['tree-1', null],
      ['tree-2', 'tree-1'],
      ['tree-3', 'tree-1'],
      ['tree-4', 'tree-2'],
    ])
    expect(tree.targets['tree-2']).toMatchObject({ anchor: 2, branch: true })
    expect(tree.targets['tree-3']).toMatchObject({ sessionId: 'right', anchor: 3, branch: false })
    expect(tree.targets['tree-2']!.messages.map((m) => m.dbId)).toEqual([1, 2])
  })

  it('folds tool bubbles into the answer without losing tool results or its persisted anchor', async () => {
    const raw: NativeMessageRow[] = [
      row(1, 0, 'user', 's'),
      nativeRow({
        no: 2,
        parent_no: 1,
        branch_id: 's',
        role: 'assistant',
        parts: [{ t: 'tool_call', call: 'call', name: 'Read', args: '{}' }],
        created_at: '2026-09-24T00:00:02Z',
      }),
      nativeToolResultRow('call', '3', {
        no: 3,
        parent_no: 2,
        branch_id: 's',
        created_at: '2026-09-24T00:00:03Z',
      }),
      row(4, 3, 'assistant', 's'),
    ]
    const tree = await loadConversationTree('tree', 's', async () => ({ messages: raw }), options)
    expect(tree.nodes.map((n) => n.id)).toEqual(['tree-1', 'tree-4'])
    expect(tree.nodes[1]?.sourceIds).toEqual(['tree-2-tool-call', 'tree-4'])
    expect(tree.targets['tree-4']).toMatchObject({ anchor: 4, branch: false })
    expect(tree.targets['tree-4']?.messages).toHaveLength(3)
    expect(tree.targets['tree-2-tool-call']).toMatchObject({ anchor: 3, branch: true })
    const merged = await loadConversationTree('tree', 's', async () => ({ messages: raw }), {
      ...options,
      mergeTools: true,
    })
    expect(merged.nodes).toHaveLength(2)
    expect(merged.targets['tree-2-tool-call']).toMatchObject({ anchor: 4, branch: false })
  })

  it('rejects incomplete trees instead of silently dropping a failed branch', async () => {
    await expect(
      loadConversationTree(
        'tree',
        's',
        async () => {
          throw new Error('offline')
        },
        options
      )
    ).rejects.toThrow('offline')
  })
})

it('discovers cross-role siblings in a single flat snapshot', async () => {
  const raw = [
    row(1, 0, 'user', 'original'),
    row(2, 1, 'assistant', 'original'),
    row(3, 2, 'assistant', 'original'),
    row(4, 2, 'user', 'fork'),
    row(5, 4, 'assistant', 'fork'),
  ]
  const tree = await loadConversationTree('tree', 'fork', async () => ({ messages: raw }), options)
  expect(tree.nodes.map((n) => n.id)).toEqual(['tree-1', 'tree-2', 'tree-3', 'tree-4', 'tree-5'])
  expect(tree.targets['tree-3']!.messages.map((m) => m.dbId)).toEqual([1, 2, 3])
  expect(tree.targets['tree-5']!.messages.map((m) => m.dbId)).toEqual([1, 2, 4, 5])
})

describe('live run placeholders', () => {
  const activity = (
    session: string,
    run: string,
    status: LiveRunStatus = 'running',
    finalMessageId = 0
  ) =>
    ({
      session_id: session,
      tree_id: 'tree',
      title: 'Task',
      last_message: '',
      pinned: false,
      updated_at: '2026-10-20T00:00:00Z',
      running: status === 'running',
      has_unread: false,
      unread_runs: [],
      active_run:
        status === 'running'
          ? { run_id: run, session_id: session, status, final_message_id: 0 }
          : undefined,
      latest_run: { run_id: run, session_id: session, status, final_message_id: finalMessageId },
    }) as BranchActivity
  // main: 1 (user) → 2; retry: a sibling reply to 1; fork: 1 → 4 (user).
  const rows = [
    row(1, 0, 'user', 'main'),
    row(2, 1, 'assistant', 'main'),
    row(3, 1, 'assistant', 'retry'),
    row(4, 1, 'user', 'fork'),
  ]
  const tree = () => buildConversationTree('tree', 'main', rows, options)

  it('adds a stable placeholder under the running branch tail, targeting its persisted prefix', () => {
    // A branch's own messages place it; its path end only stands in for none.
    const main = { ...activity('main', 'r1'), path_end: 1 }
    const live = addLiveRunPlaceholders(tree(), [main], 'tree')
    expect(live.nodes.at(-1)).toMatchObject({
      id: 'live:main:r1',
      parentId: 'tree-2',
      summary: '生成中',
      message: { role: 'assistant', status: 'streaming' },
      live: { sessionId: 'main', runId: 'r1', status: 'running' },
    })
    const target = live.targets['live:main:r1']!
    expect(target).toMatchObject({ sessionId: 'main', anchor: 2, branch: false })
    expect(target.messages.map((message) => message.dbId)).toEqual([1, 2])
  })

  it('projects the same placeholder on every refresh and leaves persisted nodes as they were', () => {
    const persisted = tree()
    const first = addLiveRunPlaceholders(persisted, [activity('main', 'r1')], 'tree')
    const second = addLiveRunPlaceholders(tree(), [activity('main', 'r1')], 'tree')
    expect(second.nodes.map((node) => [node.id, node.parentId])).toEqual(
      first.nodes.map((node) => [node.id, node.parentId])
    )
    expect(first.nodes.slice(0, -1)).toEqual(persisted.nodes)
    expect(persisted.nodes.some((node) => node.id.startsWith('live:'))).toBe(false)
  })

  it('gives each running branch its own placeholder', () => {
    const live = addLiveRunPlaceholders(
      tree(),
      [activity('main', 'r1'), activity('fork', 'r2')],
      'tree'
    )
    expect(live.nodes.filter((node) => node.live).map((node) => [node.id, node.parentId])).toEqual([
      ['live:main:r1', 'tree-2'],
      ['live:fork:r2', 'tree-4'],
    ])
  })

  it('marks the persisted reply instead once the run names it', () => {
    const live = addLiveRunPlaceholders(tree(), [activity('main', 'r1', 'succeeded', 2)], 'tree')
    expect(live.nodes.some((node) => node.id === 'live:main:r1')).toBe(false)
    expect(live.nodes.find((node) => node.id === 'tree-2')?.live).toEqual({
      sessionId: 'main',
      runId: 'r1',
      status: 'succeeded',
    })
  })

  it.each(['succeeded', 'failed', 'cancelled', 'interrupted'] as const)(
    'keeps end state %s on a placeholder whose run saved no reply',
    (status) => {
      const node = addLiveRunPlaceholders(
        tree(),
        [activity('main', 'r1', status)],
        'tree'
      ).nodes.at(-1)!
      expect(node).toMatchObject({ id: 'live:main:r1', summary: '没有新的回复' })
      expect(node.live?.status).toBe(status)
      expect(node.message.status).toBe(status === 'failed' ? 'error' : 'sent')
    }
  )

  it('places a branch with no persisted message at the end of its path', () => {
    const persisted = buildConversationTree('tree', 'main', rows.slice(0, 2), options)
    expect(addLiveRunPlaceholders(persisted, [activity('retry', 'r1')], 'tree').nodes).toEqual(
      persisted.nodes
    )
    const retry = { ...activity('retry', 'r1'), path_end: 1 }
    const live = addLiveRunPlaceholders(persisted, [retry], 'tree')
    expect(live.nodes.at(-1)).toMatchObject({ id: 'live:retry:r1', parentId: 'tree-1' })
    // Opening it enters the retry branch; its prefix is the user turn it answers.
    expect(live.targets['live:retry:r1']).toMatchObject({ sessionId: 'retry', anchor: 1 })
    expect(live.targets['live:retry:r1']!.messages.map((message) => message.dbId)).toEqual([1])
  })

  it('stays its own map node, never folded into the replies before it', () => {
    // 2 → 5 are consecutive replies of one turn: the map folds them into one card.
    const turn = [...rows.slice(0, 2), row(5, 2, 'assistant', 'main')]
    const persisted = buildConversationTree('tree', 'main', turn, options)
    const live = addLiveRunPlaceholders(persisted, [activity('main', 'r1')], 'tree')
    const grouped = conversationWorkGroups(live.nodes, 'live:main:r1')
    const work = grouped.find((node) => node.work)!
    expect(work.work!.nodes.map((node) => node.id)).toEqual(['tree-2', 'tree-5'])
    expect(grouped.find((node) => node.id === 'live:main:r1')?.parentId).toBe(work.id)
  })
})

describe('compact map tree (buildConversationTreeFromMap)', () => {
  const mapNode = (
    overrides: Partial<NativeTreeMapNode> & { no: number; role: NativeTreeMapNode['role'] }
  ): NativeTreeMapNode => ({
    parent_no: 0,
    anchor_no: overrides.no,
    branch_id: 's',
    created_at: `2026-09-24T00:00:${String(overrides.no).padStart(2, '0')}Z`,
    ...overrides,
  })

  it('reconstructs tool folds, anchor_no, and lazy hydration boundaries identically to full rows', () => {
    const raw: NativeMessageRow[] = [
      nativeRow({
        no: 1,
        parent_no: 0,
        branch_id: 's',
        role: 'user',
        text: 'hello',
        created_at: '2026-09-24T00:00:01Z',
      }),
      nativeRow({
        no: 2,
        parent_no: 1,
        branch_id: 's',
        role: 'assistant',
        parts: [{ t: 'tool_call', call: 'call', name: 'Read', args: '{}' }],
        created_at: '2026-09-24T00:00:02Z',
      }),
      nativeToolResultRow('call', 'ok', {
        no: 3,
        parent_no: 2,
        branch_id: 's',
        created_at: '2026-09-24T00:00:03Z',
      }),
      nativeRow({
        no: 4,
        parent_no: 3,
        branch_id: 's',
        role: 'assistant',
        text: 'answer',
        created_at: '2026-09-24T00:00:04Z',
      }),
    ]
    const compact: NativeTreeMapNode[] = [
      mapNode({ no: 1, parent_no: 0, role: 'user', preview: 'hello', has_text: true }),
      mapNode({
        no: 2,
        parent_no: 1,
        anchor_no: 3,
        role: 'assistant',
        tools: [{ id: 'call', name: 'Read', status: 'done' }],
      }),
      mapNode({
        no: 4,
        parent_no: 2,
        anchor_no: 4,
        role: 'assistant',
        preview: 'answer',
        has_text: true,
      }),
    ]
    for (const mergeTools of [false, true]) {
      const fromRows = buildConversationTree('tree', 's', raw, { mergeTools })
      const fromMap = buildConversationTreeFromMap('tree', 's', compact, { mergeTools })
      expect(fromMap.nodes.map((n) => [n.id, n.parentId, n.sourceIds])).toEqual(
        fromRows.nodes.map((n) => [n.id, n.parentId, n.sourceIds])
      )
      for (const id of Object.keys(fromRows.targets)) {
        expect(fromMap.targets[id]).toMatchObject({
          sessionId: fromRows.targets[id]!.sessionId,
          anchor: fromRows.targets[id]!.anchor,
          branch: fromRows.targets[id]!.branch,
          lazy: true,
        })
      }
    }
  })

  it('keeps non-final display parts of a final multi-tool assistant marked branch=true and avoids CallID collisions', () => {
    const raw: NativeMessageRow[] = [
      nativeRow({
        no: 1,
        parent_no: 0,
        branch_id: 's',
        role: 'user',
        text: 'go',
        created_at: '2026-09-24T00:00:01Z',
      }),
      nativeRow({
        no: 2,
        parent_no: 1,
        id: 'a1',
        branch_id: 's',
        role: 'assistant',
        parts: [
          { t: 'text', text: 'step 1' },
          { t: 'tool_call', call: 'dup', name: 'Read', args: '{}' },
        ],
        created_at: '2026-09-24T00:00:02Z',
      }),
      nativeToolResultRow('dup', 'ok1', {
        no: 3,
        parent_no: 2,
        branch_id: 's',
        created_at: '2026-09-24T00:00:03Z',
      }),
      nativeRow({
        no: 4,
        parent_no: 3,
        id: 'a2',
        branch_id: 's',
        role: 'assistant',
        parts: [
          { t: 'text', text: 'step 2' },
          { t: 'tool_call', call: 'dup', name: 'Read', args: '{}' },
          { t: 'tool_call', call: 'c2', name: 'Bash', args: '{}' },
        ],
        created_at: '2026-09-24T00:00:04Z',
      }),
      nativeToolResultRow('dup', 'ok2', {
        no: 5,
        parent_no: 4,
        branch_id: 's',
        created_at: '2026-09-24T00:00:05Z',
      }),
      nativeToolResultRow('c2', 'ok3', {
        no: 6,
        parent_no: 5,
        branch_id: 's',
        created_at: '2026-09-24T00:00:06Z',
      }),
    ]
    const compact: NativeTreeMapNode[] = [
      mapNode({ no: 1, parent_no: 0, role: 'user', preview: 'go', has_text: true }),
      mapNode({
        no: 2,
        parent_no: 1,
        anchor_no: 3,
        uid: 'a1',
        role: 'assistant',
        preview: 'step 1',
        has_text: true,
        tools: [{ id: 'dup', name: 'Read', status: 'done' }],
      }),
      mapNode({
        no: 4,
        parent_no: 2,
        anchor_no: 6,
        uid: 'a2',
        role: 'assistant',
        preview: 'step 2',
        has_text: true,
        tools: [
          { id: 'dup', name: 'Read', status: 'done' },
          { id: 'c2', name: 'Bash', status: 'done' },
        ],
      }),
    ]

    const fromRows = buildConversationTree('tree', 's', raw, { mergeTools: false })
    const fromMap = buildConversationTreeFromMap('tree', 's', compact, { mergeTools: false })
    expect(fromMap.nodes.map((n) => [n.id, n.parentId, n.sourceIds])).toEqual(
      fromRows.nodes.map((n) => [n.id, n.parentId, n.sourceIds])
    )
    // Duplicate CallID 'dup' on a1 vs a2 resolves to distinct raw anchors (3 vs 6).
    expect(fromMap.targets['a1:tc:dup']).toMatchObject({ anchor: 3, branch: true })
    expect(fromMap.targets['a2:tc:dup']).toMatchObject({ anchor: 6, branch: true })
    // Clicking text or first tool on the final multi-tool assistant stays branch=true;
    // only the last tool (final display message of the branch) is branch=false.
    expect(fromMap.targets['a2']).toMatchObject({ anchor: 6, branch: true, endMessageId: 'a2' })
    expect(fromMap.targets['a2:tc:c2']).toMatchObject({
      anchor: 6,
      branch: false,
      endMessageId: 'a2:tc:c2',
    })
  })

  it('scopes fallback tool IDs by row number when uid is absent on assistants reusing CallID', () => {
    const raw: NativeMessageRow[] = [
      nativeRow({
        no: 1,
        parent_no: 0,
        branch_id: 's',
        role: 'user',
        text: 'go',
        created_at: '2026-09-24T00:00:01Z',
      }),
      nativeRow({
        no: 2,
        parent_no: 1,
        branch_id: 's',
        role: 'assistant',
        parts: [{ t: 'tool_call', call: 'dup', name: 'Read', args: '{}' }],
        created_at: '2026-09-24T00:00:02Z',
      }),
      nativeToolResultRow('dup', 'ok1', {
        no: 3,
        parent_no: 2,
        branch_id: 's',
        created_at: '2026-09-24T00:00:03Z',
      }),
      nativeRow({
        no: 4,
        parent_no: 3,
        branch_id: 's',
        role: 'assistant',
        parts: [{ t: 'tool_call', call: 'dup', name: 'Bash', args: '{}' }],
        created_at: '2026-09-24T00:00:04Z',
      }),
      nativeToolResultRow('dup', 'ok2', {
        no: 5,
        parent_no: 4,
        branch_id: 's',
        created_at: '2026-09-24T00:00:05Z',
      }),
    ]
    const compact: NativeTreeMapNode[] = [
      mapNode({ no: 1, parent_no: 0, role: 'user', preview: 'go', has_text: true }),
      mapNode({
        no: 2,
        parent_no: 1,
        anchor_no: 3,
        role: 'assistant',
        tools: [{ id: 'dup', name: 'Read', status: 'done' }],
      }),
      mapNode({
        no: 4,
        parent_no: 2,
        anchor_no: 5,
        role: 'assistant',
        tools: [{ id: 'dup', name: 'Bash', status: 'done' }],
      }),
    ]
    const fromRows = buildConversationTree('tree', 's', raw, { mergeTools: false })
    const fromMap = buildConversationTreeFromMap('tree', 's', compact, { mergeTools: false })
    expect(fromMap.nodes.map((n) => [n.id, n.parentId, n.sourceIds])).toEqual(
      fromRows.nodes.map((n) => [n.id, n.parentId, n.sourceIds])
    )
    expect(fromMap.targets['tree-2-tool-dup']).toMatchObject({ anchor: 3, branch: true })
    expect(fromMap.targets['tree-4-tool-dup']).toMatchObject({ anchor: 5, branch: false })
  })

  it('honors compact has_text and has_images flags even when preview is whitespace-only or empty', () => {
    const compact: NativeTreeMapNode[] = [
      mapNode({ no: 1, parent_no: 0, role: 'user', preview: 'go', has_text: true }),
      mapNode({
        no: 2,
        parent_no: 1,
        anchor_no: 3,
        role: 'assistant',
        preview: '   ',
        truncated: true,
        has_text: true,
        tools: [{ id: 'c1', name: 'Read', status: 'done', has_images: true }],
      }),
      mapNode({
        no: 4,
        parent_no: 2,
        anchor_no: 4,
        role: 'assistant',
        preview: 'done',
        has_text: true,
      }),
    ]
    const tree = buildConversationTreeFromMap('tree', 's', compact, { mergeTools: false })
    // Node 2 has text body + tool with image; neither should be silently treated as textless.
    expect(tree.nodes.find((n) => n.id === 'tree-2')?.hasText).toBe(true)
    expect(tree.nodes.find((n) => n.id === 'tree-2-tool-c1')?.hasToolImages).toBe(true)
  })

  it('propagates lazy hydration boundaries onto live run placeholders', () => {
    const compact: NativeTreeMapNode[] = [
      mapNode({
        no: 1,
        parent_no: 0,
        role: 'user',
        preview: 'hello',
        has_text: true,
        branch_id: 'main',
      }),
      mapNode({
        no: 2,
        parent_no: 1,
        role: 'assistant',
        preview: 'hi',
        has_text: true,
        branch_id: 'main',
      }),
    ]
    const base = buildConversationTreeFromMap('tree', 'main', compact, options)
    const live = addLiveRunPlaceholders(
      base,
      [
        {
          session_id: 'main',
          tree_id: 'tree',
          title: 'Task',
          last_message: '',
          pinned: false,
          updated_at: '2026-10-20T00:00:00Z',
          running: true,
          has_unread: false,
          unread_runs: [],
          active_run: { run_id: 'r1', session_id: 'main', status: 'running', final_message_id: 0 },
          latest_run: { run_id: 'r1', session_id: 'main', status: 'running', final_message_id: 0 },
        },
      ],
      'tree'
    )
    expect(live.targets['live:main:r1']).toMatchObject({
      sessionId: 'main',
      anchor: 2,
      endMessageId: 'tree-2',
      endCount: 2,
      lazy: true,
      branch: false,
    })
  })
})
