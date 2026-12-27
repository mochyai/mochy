import { enableAutoUnmount, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, h, nextTick, ref } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import AgentChatCard from './AgentChatCard.vue'
import type { Conversation, Message } from '@/features/chat/types'
import type { SessionMessagesResponse, TreeActivity } from '@/features/chat/wire'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { fetchActivityTree } from '@/features/chat/api/activityApi'
import {
  fetchConversationMap,
  fetchSessionMessages,
  type ConversationMapFetchResult,
} from '@/features/chat/api/chatApi'
import { nativeRow } from '@/features/chat/__tests__/nativeRowFixture'
import { mapSessionMessages } from '@/features/chat/mappers/sessionMappers'
import { useModelCatalogStore } from '@/features/provider/stores/modelCatalogStore'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'

vi.mock('vue-router', () => ({ useRouter: () => ({ push: vi.fn() }) }))
// The map's code loads on its first opening; with `fails` set, that load rejects as a chunk
// that cannot be fetched does.
const mapCode = vi.hoisted(() => ({ fails: false }))
vi.mock('./ConversationMap.vue', async (importOriginal) => {
  if (mapCode.fails) throw new Error('Failed to fetch dynamically imported module')
  return importOriginal()
})
vi.mock('@/features/chat', () => ({
  useModelManagement: () => ({ models: ref([{ id: 'test-model', name: 'Test' }]) }),
}))
vi.mock('@/features/chat/api/activityApi', () => ({ fetchActivityTree: vi.fn() }))
vi.mock('@/features/chat/api/chatApi', () => ({
  fetchConversationMap: vi.fn(),
  fetchSessionMessages: vi.fn(),
}))
vi.mock('@/features/agent/composables/useAgentSession', () => ({
  useAgentSession: () => ({
    ready: ref(true),
    loading: ref(false),
    loadError: ref(''),
    mode: ref('agent'),
    draft: ref({ model: 'test-model', tools: [], skills: [], thinking: 'high', imageModel: '' }),
    activeId: ref(''),
    activeSaved: ref(undefined),
    activeInstruction: ref(''),
    effectiveInstruction: ref(''),
    currentName: ref(''),
    modified: ref(false),
    instances: ref([]),
    tools: ref([]),
    skills: ref([]),
    setField: vi.fn(),
    captureSaveSnapshot: vi.fn(),
    select: vi.fn(),
    save: vi.fn(),
    resetCurrent: vi.fn(),
    newSession: vi.fn(),
    resume: vi.fn(),
    bindBranch: vi.fn(),
    beginCommit: vi.fn(),
    settings: () => ({ kind: 'temporary', chat: false }),
    load: vi.fn(),
  }),
}))

enableAutoUnmount(afterEach)
const checkActivity = vi.mocked(fetchActivityTree)
const fetchTree = vi.mocked(fetchConversationMap)
const fetchBranch = vi.mocked(fetchSessionMessages)
const conversation: Conversation = { id: 'child', title: 'Explore', updatedAt: 1, unreadCount: 0 }
const persisted = (count: number): ConversationMapFetchResult => ({
  kind: 'rows',
  messages: Array.from({ length: count }, (_, i) =>
    nativeRow({
      no: i + 1,
      parent_no: i,
      role: i % 2 ? 'assistant' : 'user',
      text: `消息 ${i + 1}`,
      branch_id: 'child',
      created_at: `2026-10-21T00:00:0${i}Z`,
    })
  ),
})
const persistedRows = (rows: SessionMessagesResponse['messages']): ConversationMapFetchResult => ({
  kind: 'rows',
  messages: rows,
})
const activity = (version: number, running: boolean): TreeActivity => {
  const run = {
    run_id: 'run-1',
    session_id: 'child',
    status: running ? ('running' as const) : ('succeeded' as const),
    final_message_id: running ? 0 : 2,
  }
  return {
    version,
    branches: [
      {
        session_id: 'child',
        tree_id: 'child',
        title: 'Explore',
        last_message: '',
        pinned: false,
        updated_at: '2026-10-21T00:00:00Z',
        running,
        has_unread: false,
        unread_runs: [],
        active_run: running ? run : undefined,
        latest_run: run,
      },
    ],
  }
}
const deferred = () => {
  let resolve!: (value: ConversationMapFetchResult) => void
  const promise = new Promise<ConversationMapFetchResult>((done) => (resolve = done))
  return { promise, resolve }
}

const open = vi.fn()
const MapStub = defineComponent({
  props: {
    nodes: { type: Array, default: () => [] },
    activeMessageId: { type: String, default: '' },
    liveText: { type: Function, default: undefined },
    beforeClose: { type: Function, default: undefined },
  },
  emits: ['visibility', 'closed', 'error'],
  setup(_, { emit, expose }) {
    expose({
      open: async () => {
        open()
        emit('visibility', true)
      },
      toggle: () => emit('visibility', false),
      close: vi.fn(),
    })
    return () => h('div')
  },
})

// Switching conversations closes the save dialog through its exposed API.
const SaveDialogStub = defineComponent({
  setup(_, { expose }) {
    expose({ open: vi.fn(), close: vi.fn() })
    return () => null
  },
})

const showNotice = vi.fn()
const clearNotice = vi.fn()
const setComposerText = vi.fn()
const ChatCardStub = defineComponent({
  props: { headerNotice: { type: Object, default: null } },
  setup(_, { slots, expose }) {
    expose({
      canShare: () => false,
      startShare: () => {},
      showNotice,
      clearNotice,
      setComposerText,
    })
    return () => h('div', [slots['header-actions']?.(), slots.overlay?.()])
  },
})

function setup(props: Record<string, unknown> = {}) {
  return mount(AgentChatCard, {
    props: {
      messages: [
        {
          id: 'm-1',
          conversationId: 'child',
          role: 'user',
          content: '继续',
          timestamp: 1,
          status: 'sent',
        },
      ],
      conversationId: 'child',
      conversation,
      ...props,
    },
    global: {
      stubs: {
        ChatCard: ChatCardStub,
        ConversationMap: MapStub,
        SaveAgentDialog: SaveDialogStub,
      },
    },
  })
}
const toggle = (w: VueWrapper) => w.get('[data-map-toggle]')
const cardHeaderNotice = (w: VueWrapper) => w.getComponent(ChatCardStub).props('headerNotice')
const nodeIds = (w: VueWrapper) =>
  (w.findComponent(MapStub).props('nodes') as Array<{ id: string }>).map((node) => node.id)
// The map's code loads on the first opening.
const flush = async (ms = 0) => {
  await vi.dynamicImportSettled()
  await vi.advanceTimersByTimeAsync(ms)
  await nextTick()
}

describe('AgentChatCard conversation map sync', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    setActivePinia(createPinia())
    fetchTree.mockReset()
    fetchBranch.mockReset()
    open.mockClear()
    showNotice.mockClear()
    clearNotice.mockClear()
    setComposerText.mockClear()
  })
  afterEach(() => vi.useRealTimers())

  // First: nothing has loaded the map's code yet.
  it('offers a click to retry when the map cannot load, and opens on that click', async () => {
    fetchTree.mockResolvedValue(persisted(1))
    const w = setup()
    expect(w.findComponent(MapStub).exists()).toBe(false)
    mapCode.fails = true
    try {
      await toggle(w).trigger('click')
      await flush()
    } finally {
      mapCode.fails = false
    }
    expect(open).not.toHaveBeenCalled()
    expect(w.findComponent(MapStub).exists()).toBe(false)
    expect(toggle(w).text()).toBe('')
    expect(toggle(w).attributes('title')).toBe('地图加载失败，点击重试')
    expect(showNotice).toHaveBeenCalledWith({ kind: 'error', message: '地图加载失败，点击重试' })
    expect(cardHeaderNotice(w)).toBeNull()
    expect(toggle(w).attributes('disabled')).toBeUndefined()

    clearNotice.mockClear()
    await toggle(w).trigger('click')
    expect(clearNotice).toHaveBeenCalledTimes(1)
    await flush()
    expect(open).toHaveBeenCalledTimes(1)
    expect(toggle(w).attributes('title')).toBe('会话地图')
    expect(cardHeaderNotice(w)).toBeNull()
  })

  it('opens the map only once both its code and its tree are here', async () => {
    const tree = deferred()
    fetchTree.mockReturnValueOnce(tree.promise)
    const w = setup()
    await toggle(w).trigger('click')
    await flush()
    expect(w.findComponent(MapStub).exists()).toBe(true)
    expect(open).not.toHaveBeenCalled()
    tree.resolve(persisted(1))
    await flush()
    expect(open).toHaveBeenCalledTimes(1)
    expect(nodeIds(w)).toEqual(['child-1'])
  })

  it('keeps the map button available while the branch is running', () => {
    const button = toggle(setup({ isRunning: true }))
    expect(button.attributes('disabled')).toBeUndefined()
    expect(button.attributes('title')).toBe('会话地图')
  })

  it('opens while running and shows the run on the map', async () => {
    useChatStore().applyActivities({ child: activity(1, true) })
    fetchTree.mockResolvedValue(persisted(1))
    const w = setup({ isRunning: true })
    await toggle(w).trigger('click')
    await flush()
    expect(open).toHaveBeenCalledTimes(1)
    expect(nodeIds(w)).toEqual(['child-1', 'live:child:run-1'])
  })

  it('refreshes an open map on an activity update, and does not poll an idle one', async () => {
    fetchTree.mockResolvedValue(persisted(1))
    const w = setup()
    await toggle(w).trigger('click')
    await flush(5000)
    expect(fetchTree).toHaveBeenCalledTimes(1)
    fetchTree.mockResolvedValue(persisted(2))
    useChatStore().applyActivities({ child: activity(2, false) })
    await flush(100)
    expect(fetchTree).toHaveBeenCalledTimes(2)
    expect(nodeIds(w)).toEqual(['child-1', 'child-2'])
  })

  it('checks running activity without rereading an unchanged tree and stops on close', async () => {
    useChatStore().applyActivities({ child: activity(1, true) })
    checkActivity.mockResolvedValue({ child: activity(1, true) })
    fetchTree.mockResolvedValue(persisted(1))
    const w = setup({ isRunning: true })
    await flush(5000)
    expect(fetchTree).not.toHaveBeenCalled()
    expect(checkActivity).not.toHaveBeenCalled()
    await toggle(w).trigger('click')
    await flush(15000)
    expect(checkActivity).toHaveBeenCalledTimes(3)
    expect(fetchTree).toHaveBeenCalledTimes(1)
    await toggle(w).trigger('click')
    await flush(10000)
    expect(checkActivity).toHaveBeenCalledTimes(3)
    expect(fetchTree).toHaveBeenCalledTimes(1)
  })

  it('recovers a missed end on a running sibling using the tree id', async () => {
    const store = useChatStore()
    const sibling = (version: number, running: boolean) => {
      const branch = activity(version, running).branches[0]!
      return {
        version,
        branches: [
          { ...activity(1, false).branches[0]!, tree_id: 'root', latest_run: undefined },
          {
            ...branch,
            tree_id: 'root',
            session_id: 'other',
            path_end: 1,
            active_run: running ? { ...branch.active_run!, session_id: 'other' } : undefined,
            latest_run: {
              ...branch.latest_run!,
              session_id: 'other',
              final_message_id: running ? 0 : 3,
            },
          },
        ],
      }
    }
    store.applyActivities({ root: sibling(1, true) })
    checkActivity.mockResolvedValue({ root: sibling(2, false) })
    fetchTree
      .mockResolvedValueOnce(persisted(2))
      .mockResolvedValue(
        persistedRows([
          ...(persisted(2) as { kind: 'rows'; messages: SessionMessagesResponse['messages'] })
            .messages,
          nativeRow({ no: 3, parent_no: 1, role: 'assistant', text: '分叉', branch_id: 'other' }),
        ])
      )
    const w = setup({ conversation: { ...conversation, treeId: 'root' } })
    await toggle(w).trigger('click')
    await flush()
    expect(nodeIds(w)).toContain('live:other:run-1')
    await flush(5000)
    expect(checkActivity.mock.calls[0]?.[0]).toBe('root')
    expect(nodeIds(w)).toContain('child-3')
    expect(nodeIds(w)).not.toContain('live:other:run-1')
    await flush(10000)
    expect(checkActivity).toHaveBeenCalledTimes(1)
    expect(fetchTree).toHaveBeenCalledTimes(2)
  })

  it('coalesces a local end and pushes and catches up on changes during a read', async () => {
    const store = useChatStore()
    store.applyActivities({ child: activity(1, true) })
    const pending = deferred()
    fetchTree
      .mockResolvedValueOnce(persisted(1))
      .mockReturnValueOnce(pending.promise)
      .mockResolvedValue(persisted(3))
    const w = setup({ isRunning: true })
    await toggle(w).trigger('click')
    await flush()
    await w.setProps({ isRunning: false })
    await flush(40)
    store.applyActivities({ child: activity(2, false) })
    await flush(100)
    expect(fetchTree).toHaveBeenCalledTimes(2)
    expect(checkActivity).not.toHaveBeenCalled()
    store.applyActivities({ child: activity(3, true) })
    await flush(10)
    store.applyActivities({ child: activity(4, false) })
    await flush(10)
    expect(fetchTree).toHaveBeenCalledTimes(2)
    pending.resolve(persisted(2))
    await flush(100)
    expect(nodeIds(w)).toContain('child-3')
    await flush(10000)
    expect(fetchTree).toHaveBeenCalledTimes(3)
  })

  it('suspends hidden reads and immediately checks on return, offline fallback and reconnect', async () => {
    const visibility = vi.spyOn(document, 'visibilityState', 'get')
    try {
      const store = useChatStore()
      store.applyActivities({ child: activity(1, true) })
      checkActivity.mockResolvedValue({ child: activity(3, false) })
      fetchTree.mockResolvedValueOnce(persisted(1)).mockResolvedValue(persisted(2))
      const w = setup()
      await toggle(w).trigger('click')
      await flush()
      visibility.mockReturnValue('hidden')
      document.dispatchEvent(new Event('visibilitychange'))
      store.applyActivities({ child: activity(2, true) })
      await flush(30000)
      expect(checkActivity).not.toHaveBeenCalled()
      expect(fetchTree).toHaveBeenCalledTimes(1)
      visibility.mockReturnValue('visible')
      document.dispatchEvent(new Event('visibilitychange'))
      window.dispatchEvent(new Event('online'))
      await flush()
      expect(checkActivity).toHaveBeenCalledTimes(1)
      expect(fetchTree).toHaveBeenCalledTimes(2)
      expect(nodeIds(w)).toEqual(['child-1', 'child-2'])
      await w.setProps({ connected: false })
      await flush(5000)
      expect(checkActivity).toHaveBeenCalledTimes(2)
      await w.setProps({ connected: true })
      await flush()
      expect(checkActivity).toHaveBeenCalledTimes(3)
      await flush(10000)
      expect(fetchTree).toHaveBeenCalledTimes(2)
      expect(checkActivity).toHaveBeenCalledTimes(3)
    } finally {
      visibility.mockRestore()
    }
  })

  it('retries a failed foreground check even with a pending message update', async () => {
    const store = useChatStore()
    store.applyActivities({ child: activity(1, true) })
    fetchTree.mockResolvedValue(persisted(1))
    checkActivity
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValue({ child: activity(3, true) })
    const w = setup()
    await toggle(w).trigger('click')
    await flush()
    store.applyActivities({ child: activity(2, false) })
    window.dispatchEvent(new Event('online'))
    await flush()
    expect(cardHeaderNotice(w)).not.toBeNull()
    await flush(1000)
    expect(checkActivity).toHaveBeenCalledTimes(2)
    expect(store.treeActivities.child?.version).toBe(3)
    expect(fetchTree).toHaveBeenCalledTimes(2)
    expect(cardHeaderNotice(w)).toBeNull()
  })

  it('backs off failed reads despite pushes, caps the delay and resets it on success', async () => {
    const store = useChatStore()
    fetchTree.mockResolvedValueOnce(persisted(1)).mockRejectedValue(new Error('offline'))
    const w = setup()
    await toggle(w).trigger('click')
    await flush()
    let version = 1
    store.applyActivities({ child: activity(version, true) })
    await flush(80)
    let calls = 2
    for (const delay of [1000, 2000, 4000, 8000, 16000, 30000, 30000]) {
      store.applyActivities({ child: activity(++version, true) })
      await flush(delay - 1)
      expect(fetchTree).toHaveBeenCalledTimes(calls)
      await flush(1)
      expect(fetchTree).toHaveBeenCalledTimes(++calls)
    }
    checkActivity.mockResolvedValue({ child: activity(version, true) })
    fetchTree.mockResolvedValue(persisted(2))
    window.dispatchEvent(new Event('online'))
    await flush()
    expect(nodeIds(w)).toContain('child-2')
    expect(cardHeaderNotice(w)).toBeNull()
    fetchTree.mockRejectedValueOnce(new Error('offline'))
    store.applyActivities({ child: activity(++version, false) })
    await flush(80)
    expect(cardHeaderNotice(w)).not.toBeNull()
    await flush(1000)
    expect(cardHeaderNotice(w)).toBeNull()
    expect(fetchTree).toHaveBeenCalledTimes(calls + 3)
  })

  it('retries a failed activity check and aborts the next one when closing', async () => {
    useChatStore().applyActivities({ child: activity(1, true) })
    checkActivity.mockRejectedValueOnce(new Error('offline')).mockReturnValue(new Promise(() => {}))
    fetchTree.mockResolvedValue(persisted(1))
    const w = setup()
    await toggle(w).trigger('click')
    await flush(5000)
    expect(cardHeaderNotice(w)).not.toBeNull()
    await flush(1000)
    expect(checkActivity).toHaveBeenCalledTimes(2)
    await toggle(w).trigger('click')
    expect(checkActivity.mock.calls[1]?.[1]?.aborted).toBe(true)
    expect(fetchTree).toHaveBeenCalledTimes(1)
  })

  it('lets a finished run go from the map once its hold ends, with no request for it', async () => {
    const store = useChatStore()
    store.applyActivities({ child: activity(1, true) })
    fetchTree.mockResolvedValue(persisted(1))
    const w = setup()
    await toggle(w).trigger('click')
    await flush()
    expect(nodeIds(w)).toEqual(['child-1', 'live:child:run-1'])
    store.applyActivities({ child: activity(2, false) })
    await flush(2900)
    expect(fetchTree).toHaveBeenCalledTimes(2)
    expect(nodeIds(w)).toEqual(['child-1', 'live:child:run-1'])
    await flush(200)
    expect(nodeIds(w)).toEqual(['child-1'])
    expect(fetchTree).toHaveBeenCalledTimes(2)
  })

  it('shows the runs of an update that came between loading the tree and opening the map', async () => {
    const store = useChatStore()
    store.applyActivities({ child: activity(1, true) })
    fetchTree.mockResolvedValueOnce(persisted(1)).mockRejectedValue(new Error('offline'))
    const w = setup()
    await toggle(w).trigger('click')
    // The tree is here; the map's code is not yet.
    store.applyActivities({ child: activity(2, false) })
    await flush()
    expect(open).toHaveBeenCalledTimes(1)
    expect(nodeIds(w)).toEqual(['child-1', 'live:child:run-1'])
    await flush(3100)
    expect(nodeIds(w)).toEqual(['child-1'])
  })

  it('catches up once on an update that came while the map was loading', async () => {
    const store = useChatStore()
    store.applyActivities({ child: activity(1, false) })
    const first = deferred()
    fetchTree.mockReturnValueOnce(first.promise).mockResolvedValue(persisted(2))
    const w = setup()
    await toggle(w).trigger('click')
    await flush()
    store.applyActivities({ child: activity(2, false) })
    await flush(100)
    expect(fetchTree).toHaveBeenCalledTimes(1)
    first.resolve(persisted(1))
    await flush()
    expect(open).toHaveBeenCalledTimes(1)
    await flush(100)
    expect(fetchTree).toHaveBeenCalledTimes(2)
    expect(nodeIds(w)).toEqual(['child-1', 'child-2'])
    await flush(10000)
    expect(fetchTree).toHaveBeenCalledTimes(2)
  })

  it('keeps the shown map when a refresh fails, and retries', async () => {
    fetchTree.mockResolvedValue(persisted(1))
    const w = setup()
    await toggle(w).trigger('click')
    await flush()
    fetchTree.mockRejectedValueOnce(new Error('offline'))
    useChatStore().applyActivities({ child: activity(2, false) })
    await flush(100)
    expect(nodeIds(w)).toEqual(['child-1'])
    expect(toggle(w).text()).toBe('')
    expect(toggle(w).attributes('title')).toBe('地图同步失败，将自动重试')
    expect(cardHeaderNotice(w)).toEqual({ kind: 'error', message: '地图同步失败，将自动重试' })
    fetchTree.mockResolvedValue(persisted(2))
    await flush(1000)
    expect(nodeIds(w)).toEqual(['child-1', 'child-2'])
    expect(toggle(w).attributes('title')).toBe('会话地图')
    expect(cardHeaderNotice(w)).toBeNull()
  })

  it('clears a map sync error when closing the open map', async () => {
    fetchTree.mockResolvedValue(persisted(1))
    const w = setup()
    await toggle(w).trigger('click')
    await flush()
    fetchTree.mockRejectedValueOnce(new Error('offline'))
    useChatStore().applyActivities({ child: activity(2, false) })
    await flush(100)
    expect(cardHeaderNotice(w)).toEqual({ kind: 'error', message: '地图同步失败，将自动重试' })

    w.findComponent(MapStub).vm.$emit('visibility', false)
    await flush()
    expect(cardHeaderNotice(w)).toBeNull()
    expect(toggle(w).attributes('title')).toBe('会话地图')
  })

  it('offers a click to retry when the first load fails, without retrying on its own', async () => {
    fetchTree.mockRejectedValue(new Error('offline'))
    const w = setup()
    await toggle(w).trigger('click')
    await flush(5000)
    expect(open).not.toHaveBeenCalled()
    expect(fetchTree).toHaveBeenCalledTimes(1)
    expect(toggle(w).attributes('title')).toBe('地图加载失败，点击重试')
    expect(showNotice).toHaveBeenCalledWith({ kind: 'error', message: '地图加载失败，点击重试' })
    expect(cardHeaderNotice(w)).toBeNull()
  })

  it('drops a response for a conversation that is no longer shown', async () => {
    const stale = deferred()
    fetchTree.mockReturnValueOnce(stale.promise)
    const w = setup()
    await toggle(w).trigger('click')
    await w.setProps({ conversationId: 'other', conversation: { ...conversation, id: 'other' } })
    stale.resolve(persisted(2))
    await flush()
    expect(open).not.toHaveBeenCalled()
    expect(nodeIds(w)).toEqual([])
  })

  it('hands the map the reply this client streams, and points at its placeholder', async () => {
    const store = useChatStore()
    store.applyActivities({ child: activity(1, true) })
    store.setConversations([{ ...conversation, sessionId: 'child' }])
    const streaming = {
      id: 'local-reply',
      conversationId: 'child',
      role: 'assistant' as const,
      content: '正在写的回复',
      timestamp: 2,
      status: 'streaming' as const,
    }
    const user = {
      id: 'child-1',
      conversationId: 'child',
      role: 'user' as const,
      content: '继续',
      timestamp: 1,
      status: 'sent' as const,
    }
    store.messages.child = [user, streaming]
    fetchTree.mockResolvedValue(persisted(1))
    const w = setup({ isRunning: true, messages: [user, streaming] })
    await toggle(w).trigger('click')
    await flush()
    const map = w.findComponent(MapStub)
    const liveText = map.props('liveText') as (session: string) => string | undefined
    expect(liveText('child')).toBe('正在写的回复')
    expect(liveText('elsewhere')).toBeUndefined()
    // The streaming bubble has no map node yet: its live placeholder stands in.
    expect(map.props('activeMessageId')).toBe('live:child:run-1')
    store.messages.child = [user, { ...streaming, status: 'sent' }]
    expect(liveText('child')).toBeUndefined()
  })

  it('points at the placeholder while a reply streams after a reload, in one bubble with history', async () => {
    const store = useChatStore()
    store.applyActivities({ child: activity(1, true) })
    store.setConversations([{ ...conversation, sessionId: 'child' }])
    useModelCatalogStore().models = [
      {
        id: 'sonnet',
        catalogId: 'mdl_1',
        name: 'Sonnet',
        description: '',
        providerPriorityEnabled: false,
        thinkingLevels: null,
        officialThinkingLevels: null,
        position: 0,
        createdAt: '2026-10-21T00:00:00Z',
        updatedAt: '2026-10-21T00:00:00Z',
      },
    ]
    usePreferenceStore().mergeToolCalls = true
    // History names the run's model by catalog id; the reply streamed since the reload, by key.
    const rows = [
      nativeRow({
        no: 1,
        role: 'user',
        text: '继续',
        branch_id: 'child',
        created_at: '2026-10-21T00:00:00Z',
      }),
      nativeRow({
        no: 2,
        parent_no: 1,
        id: 'reply-1',
        role: 'assistant',
        branch_id: 'child',
        created_at: '2026-10-21T00:00:01Z',
        origin: { model: 'mdl_1', run: 'run-1' },
        parts: [{ t: 'tool_call', call: 'c1', name: 'Bash', args: '{}' }],
      }),
    ]
    const history = mapSessionMessages(rows, 'child')
    const streaming: Message = {
      id: 'stream-1',
      conversationId: 'child',
      role: 'assistant',
      content: '正在写的回复',
      timestamp: Date.parse('2026-10-21T00:00:02Z'),
      status: 'streaming',
      model: 'sonnet',
      speakerModel: 'sonnet',
      replyRun: 'run-1',
    }
    fetchTree.mockResolvedValue(persistedRows(rows))
    const w = setup({ isRunning: true, messages: [...history, streaming] })
    await toggle(w).trigger('click')
    await flush()
    expect(w.findComponent(MapStub).props('activeMessageId')).toBe('live:child:run-1')
  })

  it('points at the placeholder when a merged tool and streaming reply share the same speaker model form', async () => {
    const store = useChatStore()
    store.applyActivities({ child: activity(1, true) })
    store.setConversations([{ ...conversation, sessionId: 'child' }])
    usePreferenceStore().mergeToolCalls = true
    const rows = [
      nativeRow({
        no: 1,
        role: 'user',
        text: '继续',
        branch_id: 'child',
        created_at: '2026-10-21T00:00:00Z',
      }),
      nativeRow({
        no: 2,
        parent_no: 1,
        id: 'reply-1',
        role: 'assistant',
        branch_id: 'child',
        created_at: '2026-10-21T00:00:01Z',
        origin: { model: 'sonnet', run: 'run-1' },
        parts: [{ t: 'tool_call', call: 'c1', name: 'Bash', args: '{}' }],
      }),
    ]
    const history = mapSessionMessages(rows, 'child')
    const streaming: Message = {
      id: 'stream-1',
      conversationId: 'child',
      role: 'assistant',
      content: '正在写的回复',
      timestamp: Date.parse('2026-10-21T00:00:02Z'),
      status: 'streaming',
      model: 'sonnet',
      speakerModel: 'sonnet',
      replyRun: 'run-1',
    }
    fetchTree.mockResolvedValue(persistedRows(rows))
    const w = setup({ isRunning: true, messages: [...history, streaming] })
    await toggle(w).trigger('click')
    await flush()
    expect(w.findComponent(MapStub).props('activeMessageId')).toBe('live:child:run-1')
  })

  it('resolves the merged map node immediately after a post-reload run finishes before history reconciliation', async () => {
    const store = useChatStore()
    store.applyActivities({ child: activity(1, true) })
    store.setConversations([{ ...conversation, sessionId: 'child' }])
    useModelCatalogStore().models = [
      {
        id: 'sonnet',
        catalogId: 'mdl_1',
        name: 'Sonnet',
        description: '',
        providerPriorityEnabled: false,
        thinkingLevels: null,
        officialThinkingLevels: null,
        position: 0,
        createdAt: '2026-10-21T00:00:00Z',
        updatedAt: '2026-10-21T00:00:00Z',
      },
    ]
    usePreferenceStore().mergeToolCalls = true
    const rowsRunning = [
      nativeRow({
        no: 1,
        role: 'user',
        text: '继续',
        branch_id: 'child',
        created_at: '2026-10-21T00:00:00Z',
      }),
      nativeRow({
        no: 2,
        parent_no: 1,
        id: 'reply-1',
        role: 'assistant',
        branch_id: 'child',
        created_at: '2026-10-21T00:00:01Z',
        origin: { model: 'mdl_1', run: 'run-1' },
        parts: [{ t: 'tool_call', call: 'c1', name: 'Bash', args: '{}' }],
      }),
    ]
    const history = mapSessionMessages(rowsRunning, 'child')
    const streaming: Message = {
      id: 'stream-1',
      conversationId: 'child',
      role: 'assistant',
      content: '最终回答',
      timestamp: Date.parse('2026-10-21T00:00:02Z'),
      status: 'streaming',
      model: 'sonnet',
      speakerModel: 'sonnet',
      replyRun: 'run-1',
    }
    fetchTree.mockResolvedValue(persistedRows(rowsRunning))
    const w = setup({ isRunning: true, messages: [...history, streaming] })
    await toggle(w).trigger('click')
    await flush()
    expect(w.findComponent(MapStub).props('activeMessageId')).toBe('live:child:run-1')

    const rowsFinished = [
      ...rowsRunning,
      nativeRow({
        no: 3,
        parent_no: 2,
        id: 'reply-2',
        role: 'assistant',
        text: '最终回答',
        branch_id: 'child',
        created_at: '2026-10-21T00:00:02Z',
        origin: { model: 'mdl_1', run: 'run-1' },
      }),
    ]
    fetchTree.mockResolvedValue(persistedRows(rowsFinished))
    const doneRun = {
      run_id: 'run-1',
      session_id: 'child',
      status: 'succeeded' as const,
      final_message_id: 3,
    }
    store.applyActivities({
      child: {
        version: 2,
        branches: [
          {
            session_id: 'child',
            tree_id: 'child',
            title: 'Explore',
            last_message: '',
            pinned: false,
            updated_at: '2026-10-21T00:00:02Z',
            running: false,
            has_unread: false,
            unread_runs: [],
            latest_run: doneRun,
          },
        ],
      },
    })
    await w.setProps({
      isRunning: false,
      messages: [...history, { ...streaming, status: 'sent' }],
    })
    await flush(100)
    expect(w.findComponent(MapStub).props('activeMessageId')).toBe('reply-1:tc:c1')
  })

  it('hydrates compact map targets lazily: zero fetch on leaf click, full branch hydration on mid-branch, fork, and retry', async () => {
    const fullPrompt = '完整用户输入内容'.repeat(80)
    fetchTree.mockResolvedValue({
      kind: 'map',
      treeId: 'child',
      nodes: [
        {
          no: 1,
          parent_no: 0,
          anchor_no: 1,
          branch_id: 'child',
          created_at: '2026-10-21T00:00:00Z',
          role: 'user',
          preview: fullPrompt.slice(0, 400),
          truncated: true,
          has_text: true,
          has_images: true,
        },
        {
          no: 2,
          parent_no: 1,
          anchor_no: 2,
          branch_id: 'child',
          created_at: '2026-10-21T00:00:01Z',
          role: 'assistant',
          preview: '回复',
          has_text: true,
        },
      ],
    })
    const branchRows: SessionMessagesResponse = {
      messages: [
        nativeRow({
          no: 1,
          parent_no: 0,
          role: 'user',
          branch_id: 'child',
          created_at: '2026-10-21T00:00:00Z',
          parts: [
            { t: 'text', text: fullPrompt },
            { t: 'image', key: 'img-1', mime: 'image/png', url: 'https://img/1' },
          ],
        }),
        nativeRow({
          no: 2,
          parent_no: 1,
          role: 'assistant',
          text: '回复',
          branch_id: 'child',
          created_at: '2026-10-21T00:00:01Z',
        }),
      ],
    }
    fetchBranch.mockResolvedValue(branchRows)

    const w = setup()
    await toggle(w).trigger('click')
    await flush()
    expect(nodeIds(w)).toEqual(['child-1', 'child-2'])

    const beforeClose = w.findComponent(MapStub).props('beforeClose') as (
      id: string,
      action: { type: 'fork' | 'retry'; nodeId: string; text?: string } | undefined,
      signal: AbortSignal
    ) => Promise<boolean>

    // Leaf click switches branch directly without fetching branch messages.
    await expect(beforeClose('child-2', undefined, new AbortController().signal)).resolves.toBe(
      true
    )
    expect(fetchBranch).not.toHaveBeenCalled()
    expect(w.emitted('switch-branch')?.at(-1)).toEqual(['child'])

    // Mid-branch click hydrates single branch and slices to anchor 1.
    await expect(beforeClose('child-1', undefined, new AbortController().signal)).resolves.toBe(
      true
    )
    expect(fetchBranch).toHaveBeenCalledTimes(1)
    const midTarget = w.emitted('map-target')?.at(-1)?.[0] as {
      messages: Message[]
      anchor?: number
      branch: boolean
    }
    expect(midTarget.anchor).toBe(1)
    expect(midTarget.branch).toBe(true)
    expect(midTarget.messages.map((m) => m.dbId)).toEqual([1])

    // Fork hydrates original user message and fills composer with full prompt + attachments.
    await expect(
      beforeClose(
        'child-1',
        { type: 'fork', nodeId: 'child-1', text: fullPrompt.slice(0, 400) },
        new AbortController().signal
      )
    ).resolves.toBe(true)
    expect(setComposerText).toHaveBeenCalledWith(
      fullPrompt,
      expect.arrayContaining([expect.objectContaining({ url: 'https://img/1' })])
    )

    // Retry hydrates once in beforeClose and emits regenerate on map close.
    await expect(
      beforeClose('child-1', { type: 'retry', nodeId: 'child-2' }, new AbortController().signal)
    ).resolves.toBe(true)
    w.findComponent(MapStub).vm.$emit('closed')
    await flush()
    expect(w.emitted('regenerate')?.at(-1)?.[0]).toMatchObject({ messageId: 'child-2' })

    // Hydration failure shows notice and returns false so the map stays open.
    fetchBranch.mockRejectedValueOnce(new Error('network'))
    await expect(beforeClose('child-1', undefined, new AbortController().signal)).resolves.toBe(
      false
    )
    expect(showNotice).toHaveBeenCalledWith({
      kind: 'error',
      message: '加载目标分支失败，请重试',
    })
  })

  it('single-fetches cross-branch retry, rejects missing endMessageId, and ignores aborted hydration', async () => {
    fetchTree.mockResolvedValue({
      kind: 'map',
      treeId: 'root',
      nodes: [
        {
          no: 1,
          parent_no: 0,
          anchor_no: 1,
          branch_id: 'child',
          created_at: '2026-10-21T00:00:00Z',
          role: 'user',
          preview: '问题',
          has_text: true,
        },
        {
          no: 2,
          parent_no: 1,
          anchor_no: 2,
          branch_id: 'child',
          created_at: '2026-10-21T00:00:01Z',
          role: 'assistant',
          preview: '主分支回复',
          has_text: true,
        },
        {
          no: 3,
          parent_no: 1,
          anchor_no: 3,
          branch_id: 'fork-branch',
          created_at: '2026-10-21T00:00:02Z',
          role: 'assistant',
          preview: '分叉回复',
          has_text: true,
        },
      ],
    })
    fetchBranch.mockResolvedValue({
      messages: [
        nativeRow({
          no: 1,
          parent_no: 0,
          role: 'user',
          text: '问题',
          branch_id: 'child',
          created_at: '2026-10-21T00:00:00Z',
        }),
        nativeRow({
          no: 3,
          parent_no: 1,
          role: 'assistant',
          text: '分叉回复',
          branch_id: 'fork-branch',
          created_at: '2026-10-21T00:00:02Z',
        }),
      ],
    })

    const w = setup()
    await toggle(w).trigger('click')
    await flush()

    const beforeClose = w.findComponent(MapStub).props('beforeClose') as (
      id: string,
      action: { type: 'fork' | 'retry'; nodeId: string; text?: string } | undefined,
      signal: AbortSignal
    ) => Promise<boolean>

    // Cross-branch retry: source lives on 'fork-branch', parent lives on 'child'.
    // Must fetch ONLY 'fork-branch' once and slice both snapshots from it.
    await expect(
      beforeClose('child-1', { type: 'retry', nodeId: 'child-3' }, new AbortController().signal)
    ).resolves.toBe(true)
    expect(fetchBranch).toHaveBeenCalledTimes(1)
    expect(fetchBranch).toHaveBeenCalledWith('fork-branch', { signal: expect.any(AbortSignal) })
    const parentTarget = w.emitted('map-target')?.at(-1)?.[0] as { messages: Message[] }
    expect(parentTarget.messages.map((m) => m.dbId)).toEqual([1])

    w.findComponent(MapStub).vm.$emit('closed')
    await flush()
    const retryTarget = w.emitted('map-target')?.at(-1)?.[0] as {
      sessionId: string
      messages: Message[]
    }
    expect(retryTarget.sessionId).toBe('fork-branch')
    expect(retryTarget.messages.map((m) => m.dbId)).toEqual([1, 3])
    expect(w.emitted('regenerate')?.at(-1)?.[0]).toMatchObject({ messageId: 'child-3' })

    // Missing endMessageId in fetched branch history must abort cleanly with error notice.
    showNotice.mockClear()
    const prevTargets = w.emitted('map-target')?.length ?? 0
    fetchBranch.mockResolvedValueOnce({ messages: [] })
    await expect(beforeClose('child-1', undefined, new AbortController().signal)).resolves.toBe(
      false
    )
    expect(w.emitted('map-target')?.length ?? 0).toBe(prevTargets)
    expect(showNotice).toHaveBeenCalledWith({
      kind: 'error',
      message: '加载目标分支失败，请重试',
    })

    // Cancelled/replaced preparation (aborted signal) returns false silently without side effects.
    showNotice.mockClear()
    let resolveInFlight!: (v: SessionMessagesResponse) => void
    fetchBranch.mockReturnValueOnce(
      new Promise<SessionMessagesResponse>((resolve) => {
        resolveInFlight = resolve
      })
    )
    const ctrl = new AbortController()
    const pending = beforeClose('child-1', undefined, ctrl.signal)
    ctrl.abort()
    resolveInFlight({ messages: [] })
    await expect(pending).resolves.toBe(false)
    expect(w.emitted('map-target')?.length ?? 0).toBe(prevTargets)
    expect(showNotice).not.toHaveBeenCalled()

    // Cancelling a prepared retry before close animation completes must NOT emit regenerate.
    const prevRegen = w.emitted('regenerate')?.length ?? 0
    const retryCtrl = new AbortController()
    await expect(
      beforeClose('child-1', { type: 'retry', nodeId: 'child-3' }, retryCtrl.signal)
    ).resolves.toBe(true)
    retryCtrl.abort()
    w.findComponent(MapStub).vm.$emit('closed')
    await flush()
    expect(w.emitted('regenerate')?.length ?? 0).toBe(prevRegen)

    // Unexpected map error event surfaces a user-facing error notice.
    showNotice.mockClear()
    w.findComponent(MapStub).vm.$emit('error', '加载目标分支失败，请重试')
    expect(showNotice).toHaveBeenCalledWith({
      kind: 'error',
      message: '加载目标分支失败，请重试',
    })
  })

  it('forks the original user turn accurately when a hidden notice follows it', async () => {
    const userPrompt = '原始提问全文'
    fetchTree.mockResolvedValue({
      kind: 'map',
      treeId: 'child',
      nodes: [
        {
          no: 1,
          parent_no: 0,
          anchor_no: 1,
          branch_id: 'child',
          created_at: '2026-10-21T00:00:00Z',
          role: 'user',
          preview: userPrompt,
          has_text: true,
        },
        {
          no: 2,
          parent_no: 1,
          anchor_no: 2,
          branch_id: 'child',
          created_at: '2026-10-21T00:00:01Z',
          role: 'user',
          notice: true,
          preview: 'task finished',
          has_text: true,
        },
        {
          no: 3,
          parent_no: 2,
          anchor_no: 3,
          branch_id: 'child',
          created_at: '2026-10-21T00:00:02Z',
          role: 'assistant',
          preview: '答复',
          has_text: true,
        },
      ],
    })
    fetchBranch.mockResolvedValue({
      messages: [
        nativeRow({
          no: 1,
          parent_no: 0,
          role: 'user',
          text: userPrompt,
          branch_id: 'child',
          created_at: '2026-10-21T00:00:00Z',
        }),
        nativeRow({
          no: 2,
          parent_no: 1,
          role: 'user',
          text: 'task finished',
          branch_id: 'child',
          created_at: '2026-10-21T00:00:01Z',
          view: { notice: true },
        }),
        nativeRow({
          no: 3,
          parent_no: 2,
          role: 'assistant',
          text: '答复',
          branch_id: 'child',
          created_at: '2026-10-21T00:00:02Z',
        }),
      ],
    })

    const w = setup()
    await toggle(w).trigger('click')
    await flush()

    const beforeClose = w.findComponent(MapStub).props('beforeClose') as (
      id: string,
      action: { type: 'fork' | 'retry'; nodeId: string; text?: string } | undefined,
      signal: AbortSignal
    ) => Promise<boolean>

    await expect(
      beforeClose(
        '',
        { type: 'fork', nodeId: 'child-1', text: userPrompt },
        new AbortController().signal
      )
    ).resolves.toBe(true)
    const forkTarget = w.emitted('map-target')?.at(-1)?.[0] as {
      messages: Message[]
      anchor?: number
      branch: boolean
    }
    expect(forkTarget.messages).toEqual([])
    expect(forkTarget.anchor).toBeUndefined()
    expect(forkTarget.branch).toBe(true)
    expect(setComposerText).toHaveBeenCalledWith(userPrompt, [])
  })
})
