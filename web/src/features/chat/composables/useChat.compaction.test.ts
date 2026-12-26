import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { profile2 } from '@/features/chat/__tests__/profile2'
import { createPinia, setActivePinia } from 'pinia'
import { useChat } from '@/features/chat/composables/useChat'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { readLastConversationMessages } from '@/features/chat/lastConversationCache'
import type { StreamChatCallbacks } from '@/features/chat/api/chatApi'
import type { WireEvent } from '@/shared/types'
import type { NativeMessageRow } from '@/features/chat/wire'
import { nativeRow, nativeToolResultRow } from '@/features/chat/__tests__/nativeRowFixture'

vi.mock('@/features/chat/api/chatApi', () => ({
  streamChatMessage: vi.fn(),
  streamSessionEvents: vi.fn(),
  fetchSessions: vi.fn(async () => ({ sessions: [] })),
  fetchSessionMessages: vi.fn(),
  queueMessage: vi.fn(),
  withdrawQueuedMessage: vi.fn(),
}))

const api = await import('@/features/chat/api/chatApi')
const streamChat = vi.mocked(api.streamChatMessage)
const streamEvents = vi.mocked(api.streamSessionEvents)
const fetchMessages = vi.mocked(api.fetchSessionMessages)

const THREAD = 'session_compaction'
const SESSION = 'sess_compaction'

// user, assistant with a tool call (split into text + tool fragments), tool result, answer.
const HISTORY: NativeMessageRow[] = [
  nativeRow({ no: 1, branch_id: SESSION, role: 'user', text: 'q1' }),
  nativeRow({
    no: 2,
    branch_id: SESSION,
    id: 'msg_read',
    role: 'assistant',
    parts: [
      { t: 'text', text: 'reading' },
      { t: 'tool_call', call: 'tc1', name: 'Read', args: '{}' },
    ],
  }),
  nativeToolResultRow('tc1', 'log', { no: 3, branch_id: SESSION }),
  nativeRow({ no: 4, branch_id: SESSION, id: 'msg_a1', role: 'assistant', text: 'a1' }),
  nativeRow({ no: 5, branch_id: SESSION, role: 'user', text: 'q2' }),
  nativeRow({ no: 6, branch_id: SESSION, id: 'msg_a2', role: 'assistant', text: 'a2' }),
]

const setup = () => {
  const chat = useChat()
  chat.conversations.value.unshift({
    id: THREAD,
    sessionId: SESSION,
    title: 'Compaction',
    updatedAt: Date.now(),
    unreadCount: 0,
  })
  chat.messages.value[THREAD] = []
  chat.activeConversationId.value = THREAD
  return chat
}

const dividers = (chat: ReturnType<typeof setup>) =>
  chat.messages.value[THREAD]!.filter((m) => m.compactedAbove).map((m) => m.id)

describe('上下文压缩：历史分隔线', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    fetchMessages.mockReset()
  })
  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
  })

  it('未压缩的会话没有分隔线', async () => {
    const chat = setup()
    fetchMessages.mockResolvedValueOnce({ messages: HISTORY })
    await chat.loadSessionMessages(THREAD, { force: true })
    expect(dividers(chat)).toEqual([])
  })

  it('分隔线在起点消息拆出的第一段上方；刷新后随起点移动，只保留一条', async () => {
    const chat = setup()
    fetchMessages.mockResolvedValueOnce({
      messages: HISTORY,
      context_start: { no: 2, uid: 'msg_read' },
    })
    await chat.loadSessionMessages(THREAD, { force: true })
    expect(dividers(chat)).toEqual(['msg_read'])

    // A later compaction moves the boundary; the reused message objects drop the old flag.
    fetchMessages.mockResolvedValueOnce({
      messages: HISTORY,
      context_start: { no: 6, uid: 'msg_a2' },
    })
    await chat.loadSessionMessages(THREAD, { force: true })
    expect(dividers(chat)).toEqual(['msg_a2'])
  })

  it('没有公开 ID 的旧消息按 DB id 定位', async () => {
    const chat = setup()
    fetchMessages.mockResolvedValueOnce({
      messages: HISTORY,
      context_start: { no: 5 },
    })
    await chat.loadSessionMessages(THREAD, { force: true })
    expect(chat.messages.value[THREAD]!.find((m) => m.compactedAbove)?.dbId).toBe(5)
  })

  it('历史加载保存压缩摘要，未压缩或无摘要时清空；按 after_no 插入 skill_update 通知（跨拆分工具行保持顺序）', async () => {
    const chat = setup()
    fetchMessages.mockResolvedValueOnce({
      messages: HISTORY,
      context_start: { no: 4, uid: 'msg_a1', summary: 'Earlier turns summary' },
      context_notices: [
        {
          id: 'ctx:s:1',
          kind: 'skill_update',
          after_no: 0,
          skills: { added: ['boot'] },
          text: '<system-reminder>boot</system-reminder>',
        },
        {
          id: 'ctx:s:2',
          kind: 'skill_update',
          after_no: 2,
          skills: { updated: ['pdf'] },
          text: '<system-reminder>pdf</system-reminder>',
        },
        {
          id: 'ctx:s:3',
          kind: 'skill_update',
          after_no: 2,
          skills: { removed: ['old'] },
          text: '<system-reminder>old</system-reminder>',
        },
      ],
    })
    await chat.loadSessionMessages(THREAD, { force: true })
    expect(chat.messages.value[THREAD]!.find((m) => m.compactedAbove)?.compactionSummary).toBe(
      'Earlier turns summary'
    )
    const ids = chat.messages.value[THREAD]!.map((m) => m.id)
    // after_no=0 lands before first message; after_no=2 lands after msg_read AND its split tool row, in log order.
    expect(ids[0]).toBe('ctx:s:1')
    const toolIdx = ids.findIndex((id) => id.includes('tc1'))
    expect(ids[toolIdx + 1]).toBe('ctx:s:2')
    expect(ids[toolIdx + 2]).toBe('ctx:s:3')

    // Cold-start cache retains compactionSummary on the boundary message across JSON round-trip.
    const cached = readLastConversationMessages(THREAD, SESSION)?.find((m) => m.compactedAbove)
    expect(cached?.compactionSummary).toBe('Earlier turns summary')

    fetchMessages.mockResolvedValueOnce({ messages: HISTORY, context_start: null })
    await chat.loadSessionMessages(THREAD, { force: true })
    expect(chat.messages.value[THREAD]!.every((m) => m.compactionSummary === undefined)).toBe(true)
  })

  it('重新生成跳过续轮 skill_update 通知', async () => {
    const chat = setup()
    fetchMessages.mockResolvedValueOnce({
      messages: HISTORY,
      context_notices: [
        {
          id: 'ctx:s:9',
          kind: 'skill_update',
          after_no: 5,
          skills: { updated: ['deploy'] },
          text: '<system-reminder>deploy updated</system-reminder>',
        },
      ],
    })
    await chat.loadSessionMessages(THREAD, { force: true })
    streamChat.mockResolvedValueOnce(undefined)
    await chat.regenerateMessage(THREAD, 'msg_a2')
    expect(streamChat).toHaveBeenCalledOnce()
    const req = streamChat.mock.calls[0]![0]
    expect(req.branchParentMessageId).toBe(5)
    expect(req.messages[0]?.content).toEqual([{ type: 'text', text: 'q2' }])
  })

  it('重新生成仍锚定空闲到达并起轮的通知消息', async () => {
    const chat = setup()
    fetchMessages.mockResolvedValueOnce({
      messages: [
        ...HISTORY,
        nativeRow({
          no: 7,
          branch_id: SESSION,
          role: 'user',
          text: '<system-reminder>monitor fired</system-reminder>',
          display: {
            system_reminder: {
              type: 'monitor',
              monitor_id: 'm1',
              description: 'watch',
              status: 'fired',
              output: 'ok',
            },
          },
        }),
        nativeRow({ no: 8, branch_id: SESSION, id: 'msg_a3', role: 'assistant', text: 'a3' }),
      ],
    })
    await chat.loadSessionMessages(THREAD, { force: true })
    streamChat.mockResolvedValueOnce(undefined)
    await chat.regenerateMessage(THREAD, 'msg_a3')
    expect(streamChat).toHaveBeenCalledOnce()
    expect(streamChat.mock.calls[0]![0].branchParentMessageId).toBe(7)
  })
})

describe('上下文压缩：实时', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    streamChat.mockReset()
    fetchMessages.mockReset()
    fetchMessages.mockRejectedValue(new Error('db down'))
    vi.spyOn(console, 'error').mockImplementation(() => {})
  })
  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
  })

  const STARTED: WireEvent = { type: 'RUN_STARTED', threadId: THREAD, runId: 'run_1' }
  const step = (type: 'STEP_STARTED' | 'STEP_FINISHED'): WireEvent => ({
    type,
    stepName: 'context_compaction',
  })
  const marker = (uid: string): WireEvent => ({
    type: 'ACTIVITY_SNAPSHOT',
    messageId: 'context_compaction',
    activityType: 'context_compaction',
    content: { message_id: 0, message_uid: uid },
    replace: true,
  })

  it('压缩期间工作条进入压缩态；完成后分隔线落在保留的回复上，阶段退出', async () => {
    const chat = setup()
    const phases: (string | undefined)[] = []
    let divided: string[] = []
    streamChat.mockImplementationOnce(async (_req, cbs: StreamChatCallbacks) => {
      const phase = () => phases.push(useChatStore().runTiming(THREAD)?.phase)
      profile2(cbs)(STARTED)
      profile2(cbs)({ type: 'TEXT_MESSAGE_START', messageId: 'msg_keep', role: 'assistant' })
      profile2(cbs)({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'msg_keep', delta: '先读日志' })
      profile2(cbs)({ type: 'TEXT_MESSAGE_END', messageId: 'msg_keep' })
      phase()
      profile2(cbs)(step('STEP_STARTED'))
      phase()
      profile2(cbs)(marker('msg_keep'))
      profile2(cbs)(step('STEP_FINISHED'))
      phase()
      divided = dividers(chat)
      profile2(cbs)({ type: 'TEXT_MESSAGE_START', messageId: 'msg_next', role: 'assistant' })
      profile2(cbs)({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'msg_next', delta: '继续' })
      profile2(cbs)({ type: 'RUN_FINISHED', threadId: THREAD, runId: 'run_1' })
      cbs.onDone?.()
    })
    await chat.sendMessage({ text: 'q' })
    expect(phases).toEqual([undefined, 'compacting', undefined])
    expect(divided).toHaveLength(1)
    expect(chat.messages.value[THREAD]!.find((m) => m.compactedAbove)?.content).toBe('先读日志')
  })

  it('压缩失败（只有开始和结束）不留分隔线；运行中断时运行随之结束（压缩态只在运行中显示）', async () => {
    const chat = setup()
    streamChat.mockImplementationOnce(async (_req, cbs: StreamChatCallbacks) => {
      profile2(cbs)(STARTED)
      profile2(cbs)(step('STEP_STARTED'))
      profile2(cbs)({ type: 'RUN_ERROR', message: 'compact context: summary is empty' })
      cbs.onDone?.()
    })
    await chat.sendMessage({ text: 'q' })
    expect(dividers(chat)).toEqual([])
    expect(useChatStore().runTiming(THREAD)?.finishedAt).toBeDefined()
  })

  it('其它步骤不触发压缩态，也不会清除进行中的压缩态与预期位置', async () => {
    const chat = setup()
    const store = useChatStore()
    let phaseBefore: string | undefined = 'unset'
    let phaseDuring: string | undefined
    let targetDuring: unknown
    streamChat.mockImplementationOnce(async (_req, cbs: StreamChatCallbacks) => {
      profile2(cbs)(STARTED)
      profile2(cbs)({ type: 'STEP_STARTED', stepName: 'planning' })
      phaseBefore = store.runTiming(THREAD)?.phase
      profile2(cbs)(step('STEP_STARTED'))
      profile2(cbs)({
        type: 'CUSTOM',
        name: 'compaction_started',
        value: { message_id: 2, message_uid: 'msg_keep' },
      })
      // Unrelated step events must not clobber active compaction state.
      profile2(cbs)({ type: 'STEP_STARTED', stepName: 'planning' })
      profile2(cbs)({ type: 'STEP_FINISHED', stepName: 'planning' })
      phaseDuring = store.runTiming(THREAD)?.phase
      targetDuring = store.runTiming(THREAD)?.compactingTarget
      profile2(cbs)({ type: 'RUN_FINISHED', threadId: THREAD, runId: 'run_1' })
      cbs.onDone?.()
    })
    await chat.sendMessage({ text: 'q' })
    expect(phaseBefore).toBeUndefined()
    expect(phaseDuring).toBe('compacting')
    expect(targetDuring).toEqual({ no: 2, uid: 'msg_keep' })
  })

  it('compaction_started 设置预期位置并保留旧分隔线，提交后写入摘要并清除预期位置，失败时回退', async () => {
    const chat = setup()
    const store = useChatStore()
    chat.messages.value[THREAD] = [
      {
        id: 'a-old',
        sourceMessageId: 'a-old',
        dbId: 2,
        conversationId: THREAD,
        role: 'assistant',
        content: 'old',
        timestamp: 1,
        status: 'sent',
        compactedAbove: true,
      },
      {
        id: 'a-new',
        sourceMessageId: 'a-new',
        dbId: 4,
        conversationId: THREAD,
        role: 'assistant',
        content: 'new',
        timestamp: 2,
        status: 'sent',
      },
    ]
    let duringTarget: unknown
    let duringDividers: string[] = []
    streamChat.mockImplementationOnce(async (_req, cbs: StreamChatCallbacks) => {
      profile2(cbs)({ ...STARTED, runKind: 'compact' })
      profile2(cbs)(step('STEP_STARTED'))
      profile2(cbs)({
        type: 'CUSTOM',
        name: 'compaction_started',
        value: { message_id: 4, message_uid: 'a-new' },
      })
      duringTarget = store.runTiming(THREAD)?.compactingTarget
      duringDividers = dividers(chat)
      // Fail without ACTIVITY_SNAPSHOT: old divider stays, pending target clears.
      profile2(cbs)(step('STEP_FINISHED'))
      profile2(cbs)({ type: 'RUN_FINISHED', threadId: THREAD, runId: 'run_1' })
      cbs.onDone?.()
    })
    await chat.compactRun(THREAD)
    expect(duringTarget).toEqual({ no: 4, uid: 'a-new' })
    expect(duringDividers).toEqual(['a-old'])
    expect(dividers(chat)).toEqual(['a-old'])
    expect(store.runTiming(THREAD)?.compactingTarget).toBeUndefined()
    // Manual compact never appended an empty streaming assistant bubble.
    expect(chat.messages.value[THREAD]).toHaveLength(2)

    streamChat.mockImplementationOnce(async (_req, cbs: StreamChatCallbacks) => {
      profile2(cbs)({ ...STARTED, runKind: 'compact' })
      profile2(cbs)(step('STEP_STARTED'))
      profile2(cbs)({
        type: 'CUSTOM',
        name: 'compaction_started',
        value: { message_id: 4, message_uid: 'a-new' },
      })
      profile2(cbs)({
        type: 'ACTIVITY_SNAPSHOT',
        messageId: 'context_compaction',
        activityType: 'context_compaction',
        content: { message_id: 4, message_uid: 'a-new', summary: 'Fresh summary' },
        replace: true,
      })
      profile2(cbs)(step('STEP_FINISHED'))
      profile2(cbs)({ type: 'RUN_FINISHED', threadId: THREAD, runId: 'run_1' })
      cbs.onDone?.()
    })
    await chat.compactRun(THREAD)
    expect(dividers(chat)).toEqual(['a-new'])
    expect(chat.messages.value[THREAD]!.find((m) => m.id === 'a-new')?.compactionSummary).toBe(
      'Fresh summary'
    )
  })

  it('断线后游标过期重建流时清除过期的压缩态，不再遮挡已落库的压缩摘要', async () => {
    const chat = setup()
    const store = useChatStore()
    streamEvents.mockReset()
    fetchMessages.mockResolvedValueOnce({
      messages: HISTORY,
      context_start: { no: 4, uid: 'msg_a1', summary: 'Committed before reconnect' },
    })
    let phaseAfterResync: string | undefined = 'unset'
    let targetAfterResync: unknown = 'unset'
    let summaryAfterResync: string | undefined
    streamChat.mockImplementationOnce(async (_req, cbs: StreamChatCallbacks) => {
      profile2(cbs)(STARTED, '0.1')
      profile2(cbs)(step('STEP_STARTED'), '0.2')
      profile2(cbs)(
        {
          type: 'CUSTOM',
          name: 'compaction_started',
          value: { message_id: 4, message_uid: 'msg_a1' },
        },
        '0.3'
      )
      throw new TypeError('network drop')
    })
    // First reconnect sees cursor gap (no liveCursor); second replays the current round after compaction ended.
    streamEvents
      .mockImplementationOnce(async (_id, cbs, _signal, from) => {
        cbs.onOpen?.()
        profile2(cbs)({ ...STARTED, resumeCursor: from ?? '0.3' })
        cbs.onDone?.()
      })
      .mockImplementationOnce(async (_id, cbs) => {
        cbs.onOpen?.()
        profile2(cbs)({ ...STARTED, resumeCursor: '0.9', liveCursor: '0.10' })
        phaseAfterResync = store.runTiming(THREAD)?.phase
        targetAfterResync = store.runTiming(THREAD)?.compactingTarget
        summaryAfterResync = chat.messages.value[THREAD]!.find(
          (m) => m.compactedAbove
        )?.compactionSummary
        profile2(cbs)({ type: 'RUN_FINISHED', threadId: THREAD, runId: 'run_1' })
        cbs.onDone?.()
      })

    await chat.sendMessage({ text: 'q' })
    expect(phaseAfterResync).toBeUndefined()
    expect(targetAfterResync).toBeUndefined()
    expect(summaryAfterResync).toBe('Committed before reconnect')
  })

  it('clears superseded unadmittedSends entry when continueRun/compactRun overwrites held.pending', async () => {
    const chat = setup()
    const store = useChatStore()
    store.showView({
      sourceId: THREAD,
      session: THREAD,
      anchor: 2,
      path: [
        {
          id: 'u1',
          conversationId: THREAD,
          role: 'user',
          content: 'hi',
          timestamp: 1,
          status: 'sent',
        },
      ],
      messages: [],
    })

    let releaseFirst!: () => void
    streamChat
      .mockImplementationOnce(async () => {
        await new Promise<void>((resolve) => {
          releaseFirst = resolve
        })
      })
      .mockImplementationOnce(async (_req, cbs) => {
        profile2(cbs)({ ...STARTED, runKind: 'compact' })
        profile2(cbs)({ type: 'RUN_FINISHED', threadId: THREAD, runId: 'run_2' })
        cbs.onDone?.()
      })

    const first = chat.continueRun(THREAD)
    expect(store.unadmittedSends.size).toBe(1)

    const second = chat.compactRun(THREAD)
    await second
    expect(store.unadmittedSends.size).toBe(0)
    expect(store.isStreaming).toBe(false)

    releaseFirst()
    await first
    expect(store.unadmittedSends.size).toBe(0)
    expect(store.isStreaming).toBe(false)
  })
})
