import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { profile2 } from '@/features/chat/__tests__/profile2'
import { effectScope, nextTick, ref } from 'vue'
import { flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { useChat } from '@/features/chat/composables/useChat'
import { useConversationSync } from '@/features/chat/composables/useConversationSync'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { useDraftStore } from '@/features/chat/stores/draftStore'
import { ApiClientError } from '@/shared/api/errors'
import type { TemporaryAgentSelection } from '@/shared/types'
import type { NativeMessageRow } from '@/features/chat/wire'
import { nativeRow, nativeToolResultRow } from '@/features/chat/__tests__/nativeRowFixture'
import {
  abortError as createAbortError,
  accept,
  admission,
  emitEvent,
  getPendingStream,
  pendingStreams,
  resetPendingStreams,
} from '@/features/chat/__tests__/manualChatStream'

const tempSel = (
  model: string,
  extra?: Partial<TemporaryAgentSelection>
): TemporaryAgentSelection => ({ kind: 'temporary', chat: false, model, ...extra })

const HIST_TS = '2026-10-02T00:00:00Z'
const histRow = (
  no: number,
  role: 'user' | 'assistant',
  text: string,
  id?: string,
  branch_id?: string
) =>
  nativeRow({
    no,
    role,
    text,
    ...(branch_id ? { branch_id } : {}),
    ...(id ? (role === 'user' ? { client_id: id } : { id }) : {}),
    created_at: HIST_TS,
  })

// A new conversation: the empty draft, on screen.
const openNewDraft = () => {
  const drafts = useDraftStore()
  drafts.open(drafts.ensureEmptyDraft().key)
}

vi.mock('@/features/chat/api/chatApi', async () => {
  const { manualStreamChatMessage } = await import('@/features/chat/__tests__/manualChatStream')
  return {
    streamChatMessage: vi.fn(manualStreamChatMessage),
    streamSessionEvents: vi.fn(async () => {}),
    fetchSessionMessages: vi.fn(async () => ({ messages: [] })),
    fetchBranchLeaf: vi.fn(async (id: string) => id),
    cancelRun: vi.fn(async () => ({ status: 'cancelled' })),
    cancelRunAdmission: vi.fn(async () => {}),
    queueMessage: vi.fn(async () => ({ id: 1, message: { role: 'user', content: '' } })),
    fetchSessionInbox: vi.fn(async () => ({ items: [] })),
    withdrawQueuedMessage: vi.fn(async () => undefined),
  }
})

vi.mock('@/features/chat/api/activityApi', () => ({
  fetchActivityPage: vi.fn(async () => ({ activities: {} })),
  fetchActivityTree: vi.fn(async () => ({})),
  setConversationRead: vi.fn(async () => {}),
}))

// One tree's activity: its version and its entries (one per leaf branch).
const treeActivity = (
  version: number,
  ...branches: Array<{
    session: string
    tree?: string
    title?: string
    preview?: string
    at?: number
  }>
) => ({
  version,
  running: false,
  has_unread: false,
  unread_runs: [],
  branches: branches.map((b) => ({
    session_id: b.session,
    tree_id: b.tree ?? 'tree',
    title: b.title ?? 'Task',
    last_message: b.preview ?? '',
    pinned: false,
    created_at: new Date(1000).toISOString(),
    updated_at: new Date(b.at ?? 2000).toISOString(),
    running: false,
    has_unread: false,
    unread_runs: [],
  })),
})

describe('useChat', () => {
  let consoleErrorSpy: ReturnType<typeof vi.spyOn>

  beforeEach(() => {
    resetPendingStreams()
    setActivePinia(createPinia())
    consoleErrorSpy = vi.spyOn(console, 'error').mockImplementation(() => {})
  })

  afterEach(() => {
    vi.useRealTimers()
    consoleErrorSpy.mockRestore()
    localStorage.clear()
  })

  it('sends an image-only message without adding display or model input text', async () => {
    const chat = useChat()
    openNewDraft()
    const attachments = [{ mimeType: 'image/png', data: '', s3Key: 'images/photo.png' }]
    const sending = chat.sendMessage({
      text: '',
      attachments,
      selection: tempSel('model-a', { thinking: 'off' }),
    })
    const user = chat.messages.value[chat.activeConversationId.value ?? '']?.find(
      (message) => message.role === 'user'
    )
    expect(user).toMatchObject({ content: '', inputText: '', attachments })
    const stream = getPendingStream(0)
    expect(stream.request.messages[0]?.content).toEqual([
      { type: 's3_key', mimeType: 'image/png', s3Key: 'images/photo.png' },
    ])
    stream.resolve()
    await sending
  })

  it('sends runtime Agent config only for Agent runs', async () => {
    const { sendMessage } = useChat()
    openNewDraft()
    const inline = { instructions: 'short', tools: ['web'], skills: [] }
    const first = sendMessage({ text: 'agent', selection: tempSel('model-a', { inline }) })
    expect(getPendingStream(0).request.agent).toEqual(tempSel('model-a', { inline }))
    getPendingStream(0).callbacks.onDone?.()
    getPendingStream(0).resolve()
    await first
    const second = sendMessage({ text: 'chat', selection: tempSel('model-a', { chat: true }) })
    expect(getPendingStream(1).request.agent).toEqual(tempSel('model-a', { chat: true }))
    getPendingStream(1).resolve()
    await second
  })

  it('默认演示会话合并为一个，并同时覆盖思考、Markdown 和已有 tool call', () => {
    const { conversations, messages } = useChat()

    const ids = conversations.value.map((conversation) => conversation.id)
    expect(ids).toContain('capability-demo')
    expect(ids).not.toContain('reasoning-demo')
    expect(ids).not.toContain('markdown-demo')

    const demoMessages = messages.value['capability-demo'] || []
    const toolMessages = demoMessages.filter((message) => message.tool_calls?.length)
    const markdownMessage = demoMessages.find((message) =>
      message.content.includes('# 前端展示能力综合演示')
    )

    expect(toolMessages[0]?.reasoning_content).toContain('需求拆解')
    expect(markdownMessage?.tool_calls).toBeUndefined()
    expect(markdownMessage?.content).toContain('# 前端展示能力综合演示')
    expect(
      toolMessages.flatMap((message) => message.tool_calls?.map((toolCall) => toolCall.name) ?? [])
    ).toEqual([
      'update_plan',
      'exec_command',
      'Read',
      'Write',
      'Edit',
      'MultiEdit',
      'Grep',
      'Glob',
      'LS',
      'WebFetch',
      'WebSearch',
    ])
  })

  it('会话切换后，流式增量仍写回原会话', async () => {
    const { sendMessage, selectConversation, activeConversationId, messages } = useChat()

    openNewDraft()
    const sendPromise = sendMessage({ text: 'hello' })
    const streamConversationId = activeConversationId.value as string
    expect(pendingStreams).toHaveLength(1)
    const stream = getPendingStream(0)

    await selectConversation('capability-demo')
    emitEvent(stream, {
      type: 'TEXT_MESSAGE_CONTENT',
      messageId: 'assistant-1',
      delta: 'hello stream',
    })

    const streamMessages = messages.value[streamConversationId] || []
    const assistantMessage = streamMessages.find((message) => message.role === 'assistant')
    expect(assistantMessage?.content).toContain('hello stream')
    expect(
      (messages.value['capability-demo'] || []).some((message) =>
        message.content.includes('hello stream')
      )
    ).toBe(false)

    emitEvent(stream, {
      type: 'RUN_FINISHED',
      threadId: 'thread-1',
      runId: 'run-1',
    })
    stream.resolve()
    await sendPromise
  })

  it('另一会话的新请求与旧请求并行，各自收尾只结束自己的流', async () => {
    const { sendMessage, activeConversationId, conversations, messages } = useChat()
    const chatStore = useChatStore()

    openNewDraft()
    const firstSendPromise = sendMessage({ text: 'first' })
    const first = activeConversationId.value as string
    expect(pendingStreams).toHaveLength(1)
    const firstStream = getPendingStream(0)

    // Same conversation would queue; a different one streams alongside.
    conversations.value.unshift({
      id: 'session_other',
      title: 'New Chat',
      updatedAt: 0,
      unreadCount: 0,
    })
    messages.value['session_other'] = []
    activeConversationId.value = 'session_other'
    const secondSendPromise = sendMessage({ text: 'second' })
    expect(pendingStreams).toHaveLength(2)
    const secondStream = getPendingStream(1)

    expect(firstStream.signal?.aborted).toBe(false)
    expect(chatStore.isConversationStreaming(first)).toBe(true)
    expect(chatStore.isConversationStreaming('session_other')).toBe(true)

    firstStream.callbacks.onDone?.()
    firstStream.resolve()
    await firstSendPromise
    expect(chatStore.isConversationStreaming(first)).toBe(false)
    expect(chatStore.isConversationStreaming('session_other')).toBe(true)

    secondStream.callbacks.onDone?.()
    secondStream.resolve()
    await secondSendPromise
    expect(chatStore.isStreaming).toBe(false)
  })

  it('reasoning 事件正常写入思考内容', async () => {
    const { sendMessage, activeConversationId, messages } = useChat()

    openNewDraft()
    const sendPromise = sendMessage({ text: 'think' })
    const conversationId = activeConversationId.value as string
    const stream = getPendingStream(0)

    emitEvent(stream, { type: 'REASONING_START', messageId: 'msg1' })
    emitEvent(stream, {
      type: 'REASONING_MESSAGE_START',
      messageId: 'reasoning1',
      role: 'reasoning',
    })
    emitEvent(stream, {
      type: 'REASONING_MESSAGE_CONTENT',
      messageId: 'reasoning1',
      delta: 'thinking...',
    })

    const msg = (messages.value[conversationId] || []).find((m) => m.role === 'assistant')
    expect(msg?.reasoning_content).toContain('thinking...')
    expect(msg?.reasoningStatus).toBe('thinking')

    emitEvent(stream, { type: 'REASONING_MESSAGE_END', messageId: 'reasoning1' })
    emitEvent(stream, { type: 'REASONING_END', messageId: 'msg1' })
    expect(msg?.reasoningStatus).toBe('done')

    emitEvent(stream, { type: 'RUN_FINISHED', threadId: 'thread-1', runId: 'run-1' })
    stream.resolve()
    await sendPromise
  })

  it('TOOL_CALL_ARGS 将 delta 写入 tool call', async () => {
    const { sendMessage, activeConversationId, messages } = useChat()

    openNewDraft()
    const sendPromise = sendMessage({ text: 'tool test' })
    const conversationId = activeConversationId.value as string
    const stream = getPendingStream(0)

    emitEvent(stream, {
      type: 'TOOL_CALL_START',
      toolCallId: 'tc1',
      toolCallName: 'search',
      parentMessageId: 'msg1',
    })
    // New format: delta field
    emitEvent(stream, {
      type: 'TOOL_CALL_ARGS',
      toolCallId: 'tc1',
      delta: '{"query":"test"}',
    })

    const msg = (messages.value[conversationId] || []).find((m) => m.role === 'assistant')
    const toolCall = msg?.tool_calls?.find((tc) => tc.id === 'tc1')
    expect(toolCall?.args).toBe('{"query":"test"}')

    emitEvent(stream, { type: 'TOOL_CALL_END', toolCallId: 'tc1' })
    emitEvent(stream, { type: 'RUN_FINISHED', threadId: 'thread-1', runId: 'run-1' })
    stream.resolve()
    await sendPromise
  })

  it('主动停止且尚无产出时，不留占位气泡也不报错', async () => {
    const { sendMessage, stopStreaming, activeConversationId, messages } = useChat()

    openNewDraft()
    const sendPromise = sendMessage({ text: 'stop stream' })
    const conversationId = activeConversationId.value as string
    expect(pendingStreams).toHaveLength(1)

    stopStreaming()
    await sendPromise

    const list = messages.value[conversationId] || []
    expect(list.filter((message) => message.role === 'assistant')).toEqual([])
    expect(list.some((message) => message.status === 'error' || message.errorText)).toBe(false)
  })

  it('客户端中止兜底与服务端停止同样保留只产出了推理的回复', async () => {
    // A local entry has no server run yet, so Stop aborts the request client-side.
    const { sendMessage, stopStreaming, activeConversationId, messages } = useChat()

    openNewDraft()
    const sendPromise = sendMessage({ text: 'stop stream' })
    const conversationId = activeConversationId.value as string
    const stream = getPendingStream(0)
    emitEvent(stream, { type: 'REASONING_START', messageId: 'r1' })
    emitEvent(stream, { type: 'REASONING_MESSAGE_CONTENT', messageId: 'r1', delta: 'thinking' })

    stopStreaming()
    await sendPromise

    const assistants = (messages.value[conversationId] || []).filter((m) => m.role === 'assistant')
    expect(assistants).toHaveLength(1)
    expect(assistants[0]).toMatchObject({ status: 'sent', reasoning_content: 'thinking' })
    expect(assistants[0]!.errorText).toBeUndefined()
  })

  it('主动停止时保留已产出内容，不追加文案也不报错', async () => {
    const { sendMessage, stopStreaming, activeConversationId, messages } = useChat()

    openNewDraft()
    const sendPromise = sendMessage({ text: 'stop stream' })
    const conversationId = activeConversationId.value as string
    const stream = getPendingStream(0)
    emitEvent(stream, { type: 'TEXT_MESSAGE_START', messageId: 'm1', role: 'assistant' })
    emitEvent(stream, { type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: 'half an' })

    stopStreaming()
    await sendPromise

    const assistants = (messages.value[conversationId] || []).filter((m) => m.role === 'assistant')
    expect(assistants).toHaveLength(1)
    expect(assistants[0]).toMatchObject({ status: 'sent', content: 'half an' })
    expect(assistants[0]!.errorText).toBeUndefined()
  })

  it('TOOL_CALL_ARGS 多次 delta 应追加而非覆盖', async () => {
    const { sendMessage, activeConversationId, messages } = useChat()

    openNewDraft()
    const sendPromise = sendMessage({ text: 'multi delta tool' })
    const conversationId = activeConversationId.value as string
    const stream = getPendingStream(0)

    emitEvent(stream, {
      type: 'TOOL_CALL_START',
      toolCallId: 'tc-multi',
      toolCallName: 'search',
      parentMessageId: 'msg1',
    })
    emitEvent(stream, {
      type: 'TOOL_CALL_ARGS',
      toolCallId: 'tc-multi',
      delta: '{"query"',
    })
    emitEvent(stream, {
      type: 'TOOL_CALL_ARGS',
      toolCallId: 'tc-multi',
      delta: ':"test"}',
    })

    const msg = (messages.value[conversationId] || []).find((m) => m.role === 'assistant')
    const toolCall = msg?.tool_calls?.find((tc) => tc.id === 'tc-multi')
    expect(toolCall?.args).toBe('{"query":"test"}')

    emitEvent(stream, { type: 'TOOL_CALL_END', toolCallId: 'tc-multi' })
    emitEvent(stream, { type: 'RUN_FINISHED', threadId: 'thread-1', runId: 'run-1' })
    stream.resolve()
    await sendPromise
  })

  it('selectConversation 先加载 DB 消息再尝试 SSE 续接', async () => {
    const { fetchSessionMessages, streamSessionEvents } =
      await import('@/features/chat/api/chatApi')
    const mockedFetchSessionMessages = vi.mocked(fetchSessionMessages)
    const mockedStreamSessionEvents = vi.mocked(streamSessionEvents)

    mockedFetchSessionMessages.mockResolvedValueOnce({
      messages: [
        nativeRow({ no: 1, role: 'user', text: '你好', created_at: '2025-01-01T00:00:00Z' }),
        nativeRow({
          no: 2,
          role: 'assistant',
          text: '你好！有什么可以帮助你的？',
          origin: { model: 'gpt-4' },
          created_at: '2025-01-01T00:00:01Z',
        }),
      ],
    })
    mockedStreamSessionEvents.mockResolvedValueOnce()

    const { selectConversation, conversations, messages } = useChat()

    // Push a non-local, non-demo conversation so selectConversation triggers DB + SSE
    const remoteId = 'session_remote_001'
    conversations.value.unshift({
      id: remoteId,
      sessionId: 'session_remote_001',
      title: 'Remote Chat',
      updatedAt: Date.now(),
      unreadCount: 0,
    })

    await selectConversation(remoteId)

    // DB messages should be loaded
    const loaded = messages.value[remoteId] || []
    expect(loaded.length).toBeGreaterThanOrEqual(2)
    expect(loaded.some((m) => m.role === 'user' && m.content === '你好')).toBe(true)
    expect(
      loaded.some((m) => m.role === 'assistant' && m.content === '你好！有什么可以帮助你的？')
    ).toBe(true)

    // DB 已含之前各轮 → SSE 只续接进行中的轮次
    expect(mockedStreamSessionEvents).toHaveBeenCalledWith(
      remoteId,
      expect.objectContaining({ onEvent: expect.any(Function) }),
      expect.anything(),
      'round'
    )
  })

  it('流式错误时如果可重连：不写错误、不动正文，留给重连（提示属于运行，见 reconnect 测试）', async () => {
    const { conversations, messages, sendMessage, activeConversationId } = useChat()

    // Create a conversation the server backs (a real session ID, not the demo)
    const sessionConvId = 'session_session_123'
    conversations.value.unshift({
      id: sessionConvId,
      sessionId: 'session_123',
      title: 'Session Chat',
      updatedAt: Date.now(),
      unreadCount: 0,
    })
    messages.value[sessionConvId] = []
    activeConversationId.value = sessionConvId

    const sendPromise = sendMessage({ text: 'hello reconnect' })
    expect(pendingStreams).toHaveLength(1)
    const stream = getPendingStream(0)

    // RUN_STARTED sets reconnectThreadId for non-ephemeral conversations
    emitEvent(stream, {
      type: 'RUN_STARTED',
      threadId: sessionConvId,
      runId: 'run-reconnect-1',
    })

    // When onError fires with reconnectThreadId set and runClosed=false,
    // it takes the reconnect branch: nothing goes into the message.

    stream.callbacks.onError?.('network error')

    const msgList = messages.value[sessionConvId] || []
    const assistantMsg = msgList.find((m) => m.role === 'assistant')
    expect(assistantMsg).toBeDefined()
    expect(assistantMsg?.retryHint).toBeUndefined()
    expect(assistantMsg?.content).toBe('')
    // The message should NOT be marked as error (reconnect path skips error marking)
    expect(assistantMsg?.status).not.toBe('error')

    // Clean up: finish the stream so the test doesn't hang
    emitEvent(stream, { type: 'RUN_FINISHED', threadId: sessionConvId, runId: 'run-reconnect-1' })
    stream.resolve()
    await sendPromise
  })

  it('断线期间 run 已结束（404）且 DB 已有完整回答时，重载回答而不追加 error 气泡', async () => {
    vi.useFakeTimers()
    const { streamChatMessage, streamSessionEvents, fetchSessionMessages } =
      await import('@/features/chat/api/chatApi')

    // 流在跑到一半时以「可重试」网络错误中断（runClosed 仍为 false → 走重连分支）
    vi.mocked(streamChatMessage).mockImplementationOnce(async (_req, cbs) => {
      profile2(cbs)({ type: 'RUN_STARTED', threadId: 'session_netfail', runId: 'run-netfail' })
      profile2(cbs)({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: '部分' })
      cbs.onError?.('net down')
      throw new ApiClientError({ kind: 'network', message: 'net down', retryable: true })
    })

    // 仍断网两次，恢复时 run 已结束并离开注册表（404，不可重试）
    const netErr = new ApiClientError({ kind: 'network', message: 'still down', retryable: true })
    vi.mocked(streamSessionEvents)
      .mockRejectedValueOnce(netErr)
      .mockRejectedValueOnce(netErr)
      .mockRejectedValueOnce(
        new ApiClientError({
          kind: 'http',
          status: 404,
          message: 'run not found',
          retryable: false,
        })
      )

    // DB 里已落库完整回答
    vi.mocked(fetchSessionMessages).mockResolvedValueOnce({
      messages: [
        nativeRow({ no: 1, role: 'user', text: '问题', created_at: '2025-01-01T00:00:00Z' }),
        nativeRow({
          no: 2,
          role: 'assistant',
          text: '这是完整回答',
          origin: { model: 'gpt-4' },
          created_at: '2025-01-01T00:00:01Z',
        }),
      ],
    })

    const { sendMessage, conversations, messages, activeConversationId } = useChat()
    const id = 'session_netfail'
    conversations.value.unshift({
      id,
      sessionId: 'sess_netfail',
      title: 'NetFail',
      updatedAt: Date.now(),
      unreadCount: 0,
    })
    messages.value[id] = []
    activeConversationId.value = id

    const p = sendMessage({ text: '问题' })
    // 冲刷退避定时器（500 + 1000ms）与其间的微任务
    await vi.advanceTimersByTimeAsync(2000)
    await p
    vi.useRealTimers()

    const list = messages.value[id] || []
    const assistant = list.filter((m) => m.role === 'assistant')
    expect(assistant.length).toBe(1)
    expect(assistant[0]?.content).toBe('这是完整回答')
    expect(assistant[0]?.status).not.toBe('error')
    // 关键：不应在恢复的回答之上再追加 error 气泡
    expect(list.some((m) => m.content.includes('抱歉'))).toBe(false)
  })

  // An entry is its branch: a branch whose own messages are still empty shows its
  // ancestors' path, and stays the branch it is.
  it('加载条目消息后显示的分支就是这个条目自己，路径全来自祖先也一样', async () => {
    const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
    vi.mocked(fetchSessionMessages).mockResolvedValueOnce({
      messages: [
        nativeRow({
          no: 42,
          branch_id: 'session_parent',
          role: 'assistant',
          text: '完成',
          created_at: '2026-09-28T00:00:00Z',
        }),
      ],
    })
    const chat = useChat()
    chat.conversations.value.unshift({
      id: 'session_retry',
      title: 'Remote',
      updatedAt: Date.now(),
      unreadCount: 0,
    })
    await chat.loadSessionMessages('session_retry', { force: true })
    expect(fetchSessionMessages).toHaveBeenLastCalledWith('session_retry', { limit: 50 })
    expect(chat.conversations.value.find((c) => c.id === 'session_retry')?.sessionId).toBe(
      'session_retry'
    )
  })

  it('强制刷新相同 DB 消息时复用消息对象（避免整列表重挂载闪动）', async () => {
    const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
    vi.mocked(fetchSessionMessages).mockResolvedValue({
      messages: [
        nativeRow({ no: 1, role: 'user', text: '问题', created_at: '2025-01-01T00:00:00Z' }),
        nativeRow({
          no: 2,
          role: 'assistant',
          text: '回答',
          origin: { model: 'gpt-4' },
          created_at: '2025-01-01T00:00:01Z',
        }),
      ],
    })

    const { loadSessionMessages, conversations, messages } = useChat()
    const id = 'session_reload'
    conversations.value.unshift({
      id,
      sessionId: 'sess_reload',
      title: 'Reload',
      updatedAt: Date.now(),
      unreadCount: 0,
    })

    await loadSessionMessages(id, { force: true })
    const firstUser = messages.value[id]!.find((m) => m.role === 'user')!
    const firstAssistant = messages.value[id]!.find((m) => m.role === 'assistant')!

    // 老状态拉取「相同」最新消息：应就地 patch，保留原对象引用（keyed diff 不重挂载）
    await loadSessionMessages(id, { force: true })
    expect(messages.value[id]!.find((m) => m.role === 'user')).toBe(firstUser)
    expect(messages.value[id]!.find((m) => m.role === 'assistant')).toBe(firstAssistant)

    vi.mocked(fetchSessionMessages).mockResolvedValue({ messages: [] })
  })

  it('搜索后的 RUN_ERROR 在历史刷新后仍保留，直到历史出现新的回复', async () => {
    const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
    const history: NativeMessageRow[] = [
      nativeRow({
        no: 1,
        branch_id: 'session_search_error',
        id: 'search_message',
        role: 'assistant',
        created_at: '2026-10-02T00:00:00Z',
        parts: [{ t: 'tool_call', call: 'search_call', name: 'WebSearch', args: '{}' }],
      }),
      nativeToolResultRow('search_call', '搜索结果', {
        no: 2,
        branch_id: 'session_search_error',
        created_at: '2026-10-02T00:00:01Z',
      }),
    ]
    vi.mocked(fetchSessionMessages).mockResolvedValue({ messages: history })
    const chat = useChat()
    openNewDraft()
    admission.next = 'session_search_error'
    const sending = chat.sendMessage({ text: '搜索一下' })
    const stream = getPendingStream(0)
    emitEvent(stream, {
      type: 'RUN_STARTED',
      threadId: 'session_search_error',
      sessionId: 'session_search_error',
    })
    emitEvent(stream, {
      type: 'TOOL_CALL_START',
      parentMessageId: 'search_message',
      toolCallId: 'search_call',
      toolCallName: 'WebSearch',
    })
    emitEvent(stream, { type: 'TOOL_CALL_END', toolCallId: 'search_call' })
    emitEvent(stream, {
      type: 'TOOL_CALL_RESULT',
      toolCallId: 'search_call',
      content: '搜索结果',
    })
    emitEvent(stream, { type: 'RUN_ERROR', message: '模型服务暂时不可用' })
    stream.callbacks.onDone?.()
    stream.resolve()
    await sending

    const list = () => chat.messages.value.session_search_error || []
    expect(fetchSessionMessages).toHaveBeenCalled()
    expect(list().at(-1)).toMatchObject({ status: 'error' })
    expect(list().at(-1)?.errorText).toContain('模型服务暂时不可用')
    expect(list()[0]?.tool_calls?.[0]?.result).toBe('搜索结果')
    expect(list()[0]?.dbId).toBe(1)
    expect(chat.isStreaming.value).toBe(false)

    // Activity updates can reload the same history again; keep exactly one error.
    await chat.loadSessionMessages('session_search_error', { force: true })
    expect(list().filter((m) => m.status === 'error')).toHaveLength(1)

    vi.mocked(fetchSessionMessages).mockResolvedValue({
      messages: [
        ...history,
        nativeRow({
          no: 3,
          role: 'assistant',
          text: '新的完整回答',
          created_at: '2026-10-02T00:00:02Z',
        }),
      ],
    })
    await chat.loadSessionMessages('session_search_error', { force: true })
    expect(list().at(-1)?.content).toBe('新的完整回答')
    expect(list().some((m) => m.status === 'error')).toBe(false)
  })

  it('发布期间首发受理为排队消息，保留会话标识且不生成空回答', async () => {
    const chat = useChat()
    const store = useChatStore()
    openNewDraft()
    admission.held = true
    const sending = chat.sendMessage({ text: '稍后处理' })
    const stream = getPendingStream(0)
    stream.callbacks.onAccepted?.({ tree: 'tree-queued', branch: 'session-queued', queued: true })
    stream.callbacks.onQueued?.({
      threadId: 'tree-queued',
      sessionId: 'session-queued',
      id: 42,
      submission_id: stream.request.runId,
      status: 'pending',
      deliver: 'next_call',
      message: { role: 'user', content: '稍后处理' },
    })
    stream.resolve()
    await sending
    expect(chat.activeConversationId.value).toBe('session-queued')
    expect(store.queuedInputs['session-queued']).toMatchObject([
      { inboxId: 42, text: '稍后处理', status: 'queued' },
    ])
    expect(chat.messages.value['session-queued'] ?? []).toHaveLength(0)
    expect(store.streamSignal('session-queued')).toBeUndefined()
  })

  // The run's own outcome, before anything is read back from the branch.
  it('RUN_ERROR 不覆盖已产出的回答和工具，报错原因单独保留', async () => {
    const chat = useChat()
    openNewDraft()
    admission.held = true
    const sending = chat.sendMessage({ text: '查一下' })
    const stream = getPendingStream(0)
    emitEvent(stream, { type: 'TOOL_CALL_START', toolCallId: 'tc', toolCallName: 'WebSearch' })
    emitEvent(stream, { type: 'TOOL_CALL_END', toolCallId: 'tc' })
    emitEvent(stream, { type: 'TOOL_CALL_RESULT', toolCallId: 'tc', content: '结果' })
    emitEvent(stream, { type: 'TEXT_MESSAGE_CONTENT', messageId: 'a1', delta: '写到一半' })
    emitEvent(stream, { type: 'RUN_ERROR', message: '上游超时' })
    // A transport failure after the run reported its own error keeps the first reason.
    stream.callbacks.onError?.('Load failed')
    stream.resolve()
    await sending

    const list = useDraftStore().get(useDraftStore().openKey)?.messages ?? []
    expect(list.flatMap((m) => m.tool_calls ?? []).map((tc) => tc.result)).toEqual(['结果'])
    const errored = list.filter((m) => m.status === 'error')
    expect(errored).toHaveLength(1)
    expect(errored[0]).toMatchObject({ content: '写到一半' })
    expect(errored[0]?.errorText).toContain('上游超时')
  })

  it('连接中断不覆盖已产出的回答', async () => {
    const chat = useChat()
    openNewDraft()
    admission.held = true
    const sending = chat.sendMessage({ text: '写一段' })
    const stream = getPendingStream(0)
    emitEvent(stream, { type: 'TEXT_MESSAGE_CONTENT', messageId: 'a1', delta: '第一段' })
    stream.callbacks.onError?.('Load failed')
    stream.resolve()
    await sending

    const tail = useDraftStore().get(useDraftStore().openKey)?.messages.at(-1)
    expect(tail).toMatchObject({ role: 'assistant', status: 'error', content: '第一段' })
    expect(tail?.errorText).toContain('Load failed')
  })

  it('新会话首发在渠道切换后报错，刷新历史仍保留错误，直到历史出现新的回复', async () => {
    const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
    const chat = useChat()
    openNewDraft()
    admission.next = 'session_first_send'
    const sending = chat.sendMessage({ text: '你好' })
    const stream = getPendingStream(0)
    const userId = stream.request.messages[0]?.id
    // The run failed before any reply, so only the user turn is persisted, under
    // the id the client sent.
    const userTurn = nativeRow({
      no: 21,
      branch_id: 'session_first_send',
      client_id: userId,
      role: 'user',
      text: '你好',
      created_at: '2026-10-08T00:00:00Z',
    })
    vi.mocked(fetchSessionMessages).mockResolvedValue({ messages: [userTurn] })
    emitEvent(stream, {
      type: 'RUN_STARTED',
      threadId: 'session_first_send',
      sessionId: 'session_first_send',
      runId: 'run_first_send',
    })
    emitEvent(stream, {
      type: 'CUSTOM',
      name: 'provider_fallback',
      value: {
        from_provider_name: 'e2e-ds-cc',
        to_provider_name: '默认渠道',
        reason: 'all_candidates_failed_to_config',
      },
    })
    emitEvent(stream, { type: 'RUN_ERROR', message: 'status code: 400' })
    stream.callbacks.onDone?.()
    stream.resolve()
    await sending

    const list = () => chat.messages.value.session_first_send || []
    expect(chat.activeConversationId.value).toBe('session_first_send')
    expect(fetchSessionMessages).toHaveBeenCalledWith('session_first_send', { limit: 50 })
    expect(list().map((m) => m.role)).toEqual(['user', 'assistant'])
    expect(list().at(-1)).toMatchObject({
      status: 'error',
      runError: { sessionId: 'session_first_send', settled: true },
    })
    expect(list().at(-1)?.errorText).toContain('status code: 400')

    await chat.loadSessionMessages('session_first_send', { force: true })
    expect(list().at(-1)).toMatchObject({ status: 'error' })

    vi.mocked(fetchSessionMessages).mockResolvedValue({
      messages: [
        userTurn,
        nativeRow({
          no: 22,
          role: 'assistant',
          text: '新的回答',
          created_at: '2026-10-08T00:00:01Z',
        }),
      ],
    })
    await chat.loadSessionMessages('session_first_send', { force: true })
    expect(list().at(-1)).toMatchObject({ status: 'sent', content: '新的回答' })
    expect(list().some((m) => m.status === 'error')).toBe(false)
  })

  it('历史刷新保留同一条半截回答的错误状态，但不带入其他分支', async () => {
    const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
    const chat = useChat()
    chat.conversations.value.push({
      id: 'session_partial_error',
      sessionId: 'session_partial_error',
      title: 'Partial error',
      updatedAt: 0,
      unreadCount: 0,
    })
    chat.messages.value.session_partial_error = [
      {
        id: 'partial_message',
        conversationId: 'session_partial_error',
        role: 'assistant',
        content: '半截回答',
        status: 'error',
        runError: { sessionId: 'session_partial_error', settled: true },
        timestamp: 0,
      },
    ]
    vi.mocked(fetchSessionMessages).mockResolvedValue({
      messages: [histRow(4, 'assistant', '半截回答', 'partial_message')],
    })
    await chat.loadSessionMessages('session_partial_error', { force: true })
    expect(chat.messages.value.session_partial_error).toHaveLength(1)
    expect(chat.messages.value.session_partial_error?.[0]).toMatchObject({
      status: 'error',
      content: '半截回答',
      dbId: 4,
    })

    vi.mocked(fetchSessionMessages).mockResolvedValue({
      messages: [histRow(5, 'assistant', '其他分支')],
    })
    await chat.loadSessionMessages('session_partial_error', {
      force: true,
      sessionId: 'session_other',
    })
    expect(chat.messages.value.session_partial_error).toHaveLength(1)
    expect(chat.messages.value.session_partial_error?.[0]).toMatchObject({
      status: 'sent',
      content: '其他分支',
    })
  })

  it('断线错误后历史已有完整回答时，刷新以历史为准', async () => {
    const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
    const chat = useChat()
    chat.conversations.value.push({
      id: 'session_recovered',
      sessionId: 'session_recovered',
      title: 'Recovered',
      updatedAt: 0,
      unreadCount: 0,
    })
    chat.messages.value.session_recovered = [
      {
        id: 'answer_message',
        conversationId: 'session_recovered',
        role: 'assistant',
        content: '',
        errorText: '抱歉，发送消息时出现错误: net down',
        status: 'error',
        runError: { sessionId: 'session_recovered', settled: false },
        timestamp: 0,
      },
    ]
    vi.mocked(fetchSessionMessages).mockResolvedValue({
      messages: [histRow(8, 'assistant', '完整回答', 'answer_message')],
    })
    await chat.loadSessionMessages('session_recovered', { force: true })
    expect(chat.messages.value.session_recovered).toHaveLength(1)
    expect(chat.messages.value.session_recovered?.[0]).toMatchObject({
      status: 'sent',
      content: '完整回答',
    })
  })

  // Switching to a sibling opens the sibling's entry; each entry keeps its own error.
  it('切到共享前缀的兄弟分支时打开兄弟条目，不带走当前分支的错误', async () => {
    const { fetchSessionMessages, fetchBranchLeaf } = await import('@/features/chat/api/chatApi')
    vi.mocked(fetchBranchLeaf).mockResolvedValueOnce('session_b')
    const chat = useChat()
    chat.activeConversationId.value = 'session_sibling'
    chat.conversations.value.push({
      id: 'session_sibling',
      sessionId: 'session_a',
      title: 'Sibling',
      updatedAt: 0,
      unreadCount: 0,
    })
    chat.messages.value.session_sibling = [
      {
        id: 'shared_user',
        conversationId: 'session_sibling',
        role: 'user',
        content: '问题',
        status: 'sent',
        timestamp: 0,
      },
      {
        id: 'stream-error',
        conversationId: 'session_sibling',
        role: 'assistant',
        content: '',
        errorText: 'Error: 断开',
        status: 'error',
        runError: { sessionId: 'session_a', settled: true },
        timestamp: 1,
      },
    ]
    vi.mocked(fetchSessionMessages).mockResolvedValue({
      messages: [histRow(9, 'user', '问题', 'shared_user')],
    })
    await chat.switchMessageBranch('session_sibling', 'session_b')
    expect(fetchBranchLeaf).toHaveBeenCalledWith('session_b')
    expect(chat.activeConversationId.value).toBe('session_b')
    expect(chat.conversations.value.find((c) => c.id === 'session_b')?.title).toBe('Sibling')
    expect((chat.messages.value.session_b || []).map((m) => m.id)).toEqual(['shared_user'])
    expect((chat.messages.value.session_sibling || []).map((m) => m.id)).toEqual([
      'shared_user',
      'stream-error',
    ])
  })

  it('只有思考内容的出错回答刷新后仍显示错误原因', async () => {
    const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
    const chat = useChat()
    chat.conversations.value.push({
      id: 'session_thinking_error',
      sessionId: 'session_thinking_error',
      title: 'Thinking error',
      updatedAt: 0,
      unreadCount: 0,
    })
    chat.messages.value.session_thinking_error = [
      {
        id: 'thinking_message',
        conversationId: 'session_thinking_error',
        role: 'assistant',
        content: '',
        errorText: 'Error: 上游超时',
        reasoning_content: '先想一想',
        status: 'error',
        runError: { sessionId: 'session_thinking_error', settled: true },
        timestamp: 0,
      },
    ]
    vi.mocked(fetchSessionMessages).mockResolvedValue({
      messages: [
        nativeRow({
          no: 6,
          id: 'thinking_message',
          role: 'assistant',
          reasoning: '先想一想',
          created_at: '2026-10-02T00:00:00Z',
        }),
      ],
    })
    await chat.loadSessionMessages('session_thinking_error', { force: true })
    expect(chat.messages.value.session_thinking_error).toHaveLength(1)
    expect(chat.messages.value.session_thinking_error?.[0]).toMatchObject({
      status: 'error',
      content: '',
      errorText: 'Error: 上游超时',
      dbId: 6,
    })
  })

  it('错误前的消息尚未落库时，历史停在更早的已显示消息也保留错误', async () => {
    const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
    const chat = useChat()
    chat.conversations.value.push({
      id: 'session_unpersisted_error',
      sessionId: 'session_unpersisted_error',
      title: 'Unpersisted error',
      updatedAt: 0,
      unreadCount: 0,
    })
    chat.messages.value.session_unpersisted_error = [
      {
        id: 'user_message',
        conversationId: 'session_unpersisted_error',
        role: 'user',
        content: '查一下',
        status: 'sent',
        timestamp: 0,
      },
      {
        id: 'tool_message',
        conversationId: 'session_unpersisted_error',
        role: 'assistant',
        content: '',
        status: 'sent',
        timestamp: 1,
      },
      {
        id: 'stream-error',
        conversationId: 'session_unpersisted_error',
        role: 'assistant',
        content: '',
        errorText: 'Error: 断开',
        status: 'error',
        runError: { sessionId: 'session_unpersisted_error', settled: true },
        timestamp: 2,
      },
    ]
    vi.mocked(fetchSessionMessages).mockResolvedValue({
      messages: [histRow(7, 'user', '查一下', 'user_message')],
    })
    await chat.loadSessionMessages('session_unpersisted_error', { force: true })
    const list = chat.messages.value.session_unpersisted_error || []
    expect(list.map((m) => m.id)).toEqual(['user_message', 'stream-error'])
    expect(list.at(-1)).toMatchObject({ status: 'error', errorText: 'Error: 断开' })
  })

  it('运行报错的半截回答与落库内容有细微差异时仍保留错误', async () => {
    const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
    const chat = useChat()
    chat.conversations.value.push({
      id: 'session_settled_drift',
      sessionId: 'session_settled_drift',
      title: 'Settled drift',
      updatedAt: 0,
      unreadCount: 0,
    })
    chat.messages.value.session_settled_drift = [
      {
        id: 'drift_message',
        conversationId: 'session_settled_drift',
        role: 'assistant',
        content: '半截回答',
        status: 'error',
        runError: { sessionId: 'session_settled_drift', settled: true },
        timestamp: 0,
      },
    ]
    vi.mocked(fetchSessionMessages).mockResolvedValue({
      messages: [histRow(10, 'assistant', '半截回答\n', 'drift_message')],
    })
    await chat.loadSessionMessages('session_settled_drift', { force: true })
    // The error is kept; the answer itself is the persisted one.
    expect(chat.messages.value.session_settled_drift?.[0]).toMatchObject({
      status: 'error',
      content: '半截回答\n',
      dbId: 10,
    })
  })

  it('切换分支加载失败时保留当前显示的出错消息', async () => {
    const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
    const chat = useChat()
    chat.conversations.value.push({
      id: 'session_switch_fail',
      sessionId: 'session_a',
      title: 'Switch fail',
      updatedAt: 0,
      unreadCount: 0,
    })
    const shown = [
      {
        id: 'failed_answer',
        conversationId: 'session_switch_fail',
        role: 'assistant' as const,
        content: '半截回答',
        status: 'error' as const,
        runError: { sessionId: 'session_a', settled: true },
        timestamp: 0,
      },
    ]
    chat.messages.value.session_switch_fail = [...shown]
    vi.mocked(fetchSessionMessages).mockRejectedValueOnce(new Error('network unavailable'))
    await chat.switchMessageBranch('session_switch_fail', 'session_b')
    expect(chat.messages.value.session_switch_fail).toEqual(shown)
  })

  // Requirement: a turn that fails ends everything it had open. Its row shows the error,
  // and nothing on it keeps reading as live: thinking is done, tools stop running, a
  // pending question can no longer be answered.
  it('流中途因不可重连的错误失败：消息为错误，思考、工具与待答提问都收尾', async () => {
    const { streamChatMessage } = await import('@/features/chat/api/chatApi')
    const chat = useChat()
    chat.conversations.value.push({
      id: 'session_cut',
      sessionId: 'session_cut',
      title: 'Cut',
      updatedAt: 0,
      unreadCount: 0,
    })
    chat.messages.value.session_cut = []
    chat.activeConversationId.value = 'session_cut'
    vi.mocked(streamChatMessage).mockImplementationOnce(async (_request, callbacks) => {
      profile2(callbacks)({ type: 'RUN_STARTED', threadId: 'session_cut', runId: 'run-cut' })
      profile2(callbacks)({ type: 'REASONING_START', messageId: 'm1' })
      profile2(callbacks)({ type: 'REASONING_MESSAGE_START', messageId: 'r1', role: 'reasoning' })
      profile2(callbacks)({ type: 'REASONING_MESSAGE_CONTENT', messageId: 'r1', delta: '想一下' })
      profile2(callbacks)({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-ask',
        toolCallName: 'AskUserQuestion',
        parentMessageId: 'm1',
      })
      throw new ApiClientError({
        kind: 'http',
        message: 'bad gateway',
        status: 502,
        retryable: false,
      })
    })
    await chat.sendMessage({ text: '你好' })
    const assistant = (chat.messages.value.session_cut || []).filter((m) => m.role === 'assistant')
    expect(assistant.length).toBeGreaterThan(0)
    expect(assistant.some((m) => m.status === 'error')).toBe(true)
    for (const m of assistant) {
      expect(m.status).not.toBe('streaming')
      expect(m.reasoningStatus).not.toBe('thinking')
      for (const tc of m.tool_calls ?? []) {
        expect(tc.status).not.toBe('running')
        expect(tc.awaitingResult).not.toBe(true)
      }
    }
    expect(chat.isConversationStreaming('session_cut')).toBe(false)
  })

  it('发送请求被拒后刷新历史仍显示错误，历史出现回答后以历史为准', async () => {
    const { fetchSessionMessages, streamChatMessage } = await import('@/features/chat/api/chatApi')
    const chat = useChat()
    chat.conversations.value.push({
      id: 'session_rejected',
      sessionId: 'session_rejected',
      title: 'Rejected',
      updatedAt: 0,
      unreadCount: 0,
    })
    chat.messages.value.session_rejected = []
    chat.activeConversationId.value = 'session_rejected'
    vi.mocked(streamChatMessage).mockRejectedValueOnce(
      new ApiClientError({ kind: 'http', message: 'bad gateway', status: 502, retryable: false })
    )
    await chat.sendMessage({ text: '你好' })
    const list = () => chat.messages.value.session_rejected || []
    const userId = list()[0]?.id
    expect(list().at(-1)).toMatchObject({
      status: 'error',
      runError: { sessionId: 'session_rejected', settled: false },
    })

    vi.mocked(fetchSessionMessages).mockResolvedValue({
      messages: [histRow(11, 'user', '你好', userId)],
    })
    await chat.loadSessionMessages('session_rejected', { force: true })
    expect(list()).toHaveLength(2)
    expect(list().at(-1)?.errorText).toContain('bad gateway')

    const errorId = list().at(-1)?.id
    vi.mocked(fetchSessionMessages).mockResolvedValue({
      messages: [
        histRow(11, 'user', '你好', userId),
        histRow(12, 'assistant', '你好，有什么可以帮你', errorId),
      ],
    })
    await chat.loadSessionMessages('session_rejected', { force: true })
    expect(list().at(-1)).toMatchObject({ status: 'sent', content: '你好，有什么可以帮你' })
    expect(list().at(-1)?.runError).toBeUndefined()
    expect(list().at(-1)?.errorText).toBeUndefined()
  })

  it('新分支一条都没落库就出错时，按回退后的分支刷新仍保留错误', async () => {
    const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
    const chat = useChat()
    chat.conversations.value.push({
      id: 'session_unsaved_child',
      sessionId: 'session_child',
      title: 'Unsaved child',
      updatedAt: 0,
      unreadCount: 0,
    })
    chat.messages.value.session_unsaved_child = [
      {
        id: 'parent_user',
        conversationId: 'session_unsaved_child',
        role: 'user',
        content: '问题',
        status: 'sent',
        timestamp: 0,
      },
      {
        id: 'stream-error',
        conversationId: 'session_unsaved_child',
        role: 'assistant',
        content: '',
        errorText: 'Error: 断开',
        status: 'error',
        runError: { sessionId: 'session_child', settled: true },
        timestamp: 1,
      },
    ]
    // Only the parent's prefix is persisted; the entry is still its own branch.
    vi.mocked(fetchSessionMessages).mockResolvedValue({
      messages: [histRow(13, 'user', '问题', 'parent_user', 'session_parent')],
    })
    await chat.loadSessionMessages('session_unsaved_child', { force: true })
    const conv = chat.conversations.value.find((c) => c.id === 'session_unsaved_child')
    expect(conv?.sessionId).toBe('session_child')
    await chat.loadSessionMessages('session_unsaved_child', { force: true })
    const list = chat.messages.value.session_unsaved_child || []
    expect(list.map((m) => m.id)).toEqual(['parent_user', 'stream-error'])
    expect(list.at(-1)).toMatchObject({ status: 'error', errorText: 'Error: 断开' })
  })

  it('远端历史请求失败后结束消息加载状态', async () => {
    const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
    let rejectFetch!: (error: Error) => void
    vi.mocked(fetchSessionMessages).mockImplementationOnce(
      () =>
        new Promise((_, reject) => {
          rejectFetch = reject
        })
    )

    const {
      loadSessionMessages,
      conversations,
      isLoadingMessages,
      messages,
      activeConversationId,
    } = useChat()
    const id = 'session_load_failure'
    conversations.value.unshift({
      id,
      sessionId: 'session_load_failure',
      title: 'Load failure',
      updatedAt: Date.now(),
      unreadCount: 0,
    })
    activeConversationId.value = id

    const loadPromise = loadSessionMessages(id)
    expect(isLoadingMessages.value).toBe(true)

    rejectFetch(new Error('network unavailable'))
    await loadPromise

    expect(isLoadingMessages.value).toBe(false)
    expect(messages.value[id]).toEqual([])
  })

  it.each([
    ['被取代的请求先返回', [0, 1]],
    ['新请求先返回', [1, 0]],
  ])('重叠的历史加载全部结束前保持加载状态：%s', async (_, order) => {
    const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
    const resolvers: Array<(value: { messages: unknown[] }) => void> = []
    vi.mocked(fetchSessionMessages).mockImplementation(
      () => new Promise((resolve) => resolvers.push(resolve as never))
    )

    const {
      loadSessionMessages,
      conversations,
      isLoadingMessages,
      messages,
      activeConversationId,
    } = useChat()
    const id = 'session_overlapping_loads'
    conversations.value.unshift({
      id,
      sessionId: 'session_overlapping_loads',
      title: 'Overlapping loads',
      updatedAt: Date.now(),
      unreadCount: 0,
    })
    activeConversationId.value = id

    // Opening a conversation and syncing its latest run both load its history.
    const loads = [
      loadSessionMessages(id, { force: true }),
      loadSessionMessages(id, { force: true }),
    ]
    const history = { messages: [nativeRow({ no: 1, role: 'user', text: '历史问题' })] }

    resolvers[order[0]!]!(history)
    await loads[order[0]!]
    expect(isLoadingMessages.value).toBe(true)

    resolvers[order[1]!]!(history)
    await loads[order[1]!]
    expect(isLoadingMessages.value).toBe(false)
    expect(messages.value[id]?.map((m) => m.content)).toEqual(['历史问题'])
  })

  it.each([
    ['快照说空闲：不探测', false, 0],
    ['快照说运行中：探测', true, 1],
  ] as const)(
    '冷启动先打开会话、按 treeId 拉取活动后再决定是否探测，%s',
    async (_, running, probes) => {
      const { fetchActivityTree } = await import('@/features/chat/api/activityApi')
      const { fetchSessionMessages, streamSessionEvents } =
        await import('@/features/chat/api/chatApi')
      vi.mocked(fetchSessionMessages).mockResolvedValue({ tree_id: 'tree', messages: [] })
      vi.mocked(streamSessionEvents).mockClear()
      let resolve!: (value: Awaited<ReturnType<typeof fetchActivityTree>>) => void
      vi.mocked(fetchActivityTree).mockImplementationOnce(
        () =>
          new Promise((done) => {
            resolve = done
          })
      )
      const { selectConversation } = useChat()

      const opened = selectConversation('cold')
      await new Promise((r) => setTimeout(r, 0))
      expect(streamSessionEvents).not.toHaveBeenCalled()
      const tree = treeActivity(1, { session: 'cold' })
      // A running branch names its run, as the server sends it.
      const active_run = running
        ? {
            run_id: 'run-cold',
            session_id: 'cold',
            status: 'running' as const,
            final_message_id: 0,
          }
        : undefined
      resolve({ tree: { ...tree, branches: [{ ...tree.branches[0]!, running, active_run }] } })
      await opened
      await new Promise((r) => setTimeout(r, 0))

      expect(streamSessionEvents).toHaveBeenCalledTimes(probes)
    }
  )

  it('resume 无活跃流时 isStreaming 始终为 false（不闪烁）', async () => {
    const { fetchSessionMessages, streamSessionEvents } =
      await import('@/features/chat/api/chatApi')
    vi.mocked(fetchSessionMessages).mockResolvedValue({ messages: [] })
    // 模拟后端返回错误（无活跃流）
    vi.mocked(streamSessionEvents).mockRejectedValueOnce(new Error('run not found'))

    const chatStore = useChatStore()
    const { selectConversation, conversations, isStreaming } = useChat()

    conversations.value.unshift({
      id: 'remote-no-stream',
      title: 'No Stream',
      updatedAt: Date.now(),
      unreadCount: 0,
    })

    expect(isStreaming.value).toBe(false)
    await selectConversation('remote-no-stream')
    // 等待 resume 的异步 catch/finally 完成
    await new Promise((r) => setTimeout(r, 0))
    expect(isStreaming.value).toBe(false)
    expect(chatStore.isConversationStreaming('remote-no-stream')).toBe(false)
  })

  // Each entry follows its own run: opening another leaves the first one's live.
  it('切换会话时之前条目的 resume SSE 流继续跟随', async () => {
    const { fetchSessionMessages, streamSessionEvents } =
      await import('@/features/chat/api/chatApi')
    const mockedFetchSessionMessages = vi.mocked(fetchSessionMessages)
    const mockedStreamSessionEvents = vi.mocked(streamSessionEvents)

    mockedFetchSessionMessages.mockResolvedValue({ messages: [] })

    // 让 streamSessionEvents 挂起直到 signal 被 abort
    const aborted = new Set<string>()
    mockedStreamSessionEvents.mockImplementation(
      async (id, _cbs, signal) =>
        new Promise<void>((_, reject) => {
          signal?.addEventListener('abort', () => {
            aborted.add(id)
            reject(new DOMException('aborted', 'AbortError'))
          })
        })
    )

    const { selectConversation, conversations } = useChat()

    conversations.value.unshift(
      { id: 'remote-A', title: 'A', updatedAt: Date.now(), unreadCount: 0 },
      { id: 'remote-B', title: 'B', updatedAt: Date.now(), unreadCount: 0 }
    )

    // 选择 A → 触发 resume
    await selectConversation('remote-A')
    expect(mockedStreamSessionEvents).toHaveBeenCalledWith(
      'remote-A',
      expect.anything(),
      expect.anything(),
      'round'
    )

    // 选择 B → B 也续接，A 不被取消
    await selectConversation('remote-B')
    await new Promise((r) => setTimeout(r, 0))
    expect(mockedStreamSessionEvents).toHaveBeenCalledWith(
      'remote-B',
      expect.anything(),
      expect.anything(),
      'round'
    )
    expect(aborted.has('remote-A')).toBe(false)
    // Back to A: its follow is still the one in place, nothing starts over.
    const calls = mockedStreamSessionEvents.mock.calls.length
    await selectConversation('remote-A')
    await new Promise((r) => setTimeout(r, 0))
    expect(mockedStreamSessionEvents.mock.calls.length).toBe(calls)
  })

  it('resume 续接进行中轮次的新内容，完成后以 DB 版本就地收敛（不重复）', async () => {
    const { fetchSessionMessages, streamSessionEvents } =
      await import('@/features/chat/api/chatApi')
    const user = nativeRow({
      no: 1,
      role: 'user',
      text: '新问题',
      created_at: '2025-01-01T00:00:00Z',
    })
    // 首次加载：只有 user（assistant 仍在流式中，未落库）；完成后重载：assistant 已落库
    vi.mocked(fetchSessionMessages)
      .mockResolvedValueOnce({ messages: [user] })
      .mockResolvedValueOnce({
        messages: [
          user,
          nativeRow({
            no: 2,
            role: 'assistant',
            text: '这是新的回复',
            origin: { model: 'gpt-4' },
            created_at: '2025-01-01T00:00:01Z',
          }),
        ],
      })

    const { selectConversation, conversations, messages } = useChat()
    const remoteId = 'session_active_001'
    let streamedDuringRun: string | undefined
    vi.mocked(streamSessionEvents).mockImplementationOnce(async (_id, cbs) => {
      cbs.onOpen?.()
      profile2(cbs)({ type: 'RUN_STARTED', threadId: remoteId, runId: 'run-active-1' })
      profile2(cbs)({ type: 'TEXT_MESSAGE_START', messageId: 'msg-new', role: 'assistant' })
      profile2(cbs)({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'msg-new', delta: '这是新的回复' })
      streamedDuringRun = messages.value[remoteId]?.find((m) => m.role === 'assistant')?.content
      profile2(cbs)({ type: 'RUN_FINISHED', threadId: remoteId, runId: 'run-active-1' })
      cbs.onDone?.()
    })

    conversations.value.unshift({
      id: remoteId,
      sessionId: 'session_active_001',
      title: 'Active Stream Chat',
      updatedAt: Date.now(),
      unreadCount: 0,
    })

    await selectConversation(remoteId)
    await new Promise((r) => setTimeout(r, 10))

    expect(streamedDuringRun).toBe('这是新的回复')
    const assistantMsgs = (messages.value[remoteId] || []).filter((m) => m.role === 'assistant')
    expect(assistantMsgs).toHaveLength(1)
    expect(assistantMsgs[0]?.content).toBe('这是新的回复')
    // 收敛为持久化版本：带 DB id，编辑/分支等操作可用
    expect(assistantMsgs[0]?.dbId).toBe(2)
  })

  it('sendMessage 取消正在进行的 resume 流，且首个 SSE 前不创建 assistant 占位', async () => {
    const { fetchSessionMessages, streamSessionEvents } =
      await import('@/features/chat/api/chatApi')
    const mockedFetchSessionMessages = vi.mocked(fetchSessionMessages)
    const mockedStreamSessionEvents = vi.mocked(streamSessionEvents)

    mockedFetchSessionMessages.mockResolvedValue({ messages: [] })

    let resumeAborted = false
    mockedStreamSessionEvents.mockImplementation(
      async (_id, _cbs, signal) =>
        new Promise<void>((_, reject) => {
          signal?.addEventListener('abort', () => {
            resumeAborted = true
            // 使用 ApiClientError 匹配真实 streamSessionEvents 的 normalizeApiError 行为
            reject(createAbortError())
          })
        })
    )

    const { selectConversation, sendMessage, conversations, messages } = useChat()

    const remoteId = 'remote-resume-send'
    conversations.value.unshift({
      id: remoteId,
      title: 'Remote',
      updatedAt: Date.now(),
      unreadCount: 0,
    })

    // 选择远程会话 → 触发 resume（挂起中）
    await selectConversation(remoteId)
    expect(mockedStreamSessionEvents).toHaveBeenCalled()
    expect(resumeAborted).toBe(false)

    // 发送消息 → 应取消 resume
    const sendPromise = sendMessage({ text: 'hello after resume' })
    await new Promise((r) => setTimeout(r, 0))
    expect(resumeAborted).toBe(true)

    // Phase A 只显示 user 送达中；assistant 三点等待态必须等真实 SSE 开始后再出现。
    const msgList = messages.value[remoteId] || []
    expect(msgList.find((m) => m.role === 'user')?.status).toBe('sending')
    expect(msgList.some((m) => m.role === 'assistant')).toBe(false)

    const stream = getPendingStream(pendingStreams.length - 1)
    emitEvent(stream, { type: 'RUN_STARTED', threadId: remoteId, runId: 'run-1' })
    expect(msgList.find((m) => m.role === 'user')?.status).toBe('sent')
    expect(msgList.some((m) => m.role === 'assistant' && m.status === 'streaming')).toBe(true)

    // 清理
    emitEvent(stream, { type: 'RUN_FINISHED', threadId: remoteId, runId: 'run-1' })
    stream.resolve()
    await sendPromise
  })

  it('运行中发送改为入队：不中断当前流，送达后插入用户气泡并出队', async () => {
    const { queueMessage } = await import('@/features/chat/api/chatApi')
    const mockedQueue = vi.mocked(queueMessage)
    const { sendMessage, messages, activeConversationId } = useChat()
    openNewDraft()
    admission.next = 'session_queue'
    const first = sendMessage({ text: 'first' })
    const stream = getPendingStream(0)
    const threadId = 'session_queue'
    emitEvent(stream, {
      type: 'RUN_STARTED',
      threadId: 'tree_queue',
      sessionId: threadId,
      runId: 'run-1',
    })
    const convId = activeConversationId.value!
    expect(convId).toBe(threadId)
    const store = useChatStore()

    mockedQueue.mockResolvedValueOnce({ id: 42, message: { role: 'user', content: 'also B' } })
    await sendMessage({ text: 'also B' })
    expect(pendingStreams).toHaveLength(1)
    expect(stream.signal?.aborted).toBe(false)
    expect(mockedQueue).toHaveBeenCalledWith(threadId, {
      role: 'user',
      content: [{ type: 'text', text: 'also B' }],
      submission_id: expect.any(String),
      deliver: 'next_call',
    })
    expect(store.queuedInputs[convId]).toMatchObject([{ inboxId: 42, status: 'queued' }])

    emitEvent(stream, {
      type: 'CUSTOM',
      name: 'inbox_delivered',
      value: {
        seq: 42,
        kind: 'user_message',
        message_id: 'msg_q',
        message: { role: 'user', content: 'also B' },
      },
    })
    expect(store.queuedInputs[convId]).toBeUndefined()
    const users = (messages.value[convId] || []).filter((m) => m.role === 'user')
    expect(users.map((m) => m.content)).toEqual(['first', 'also B'])

    emitEvent(stream, { type: 'RUN_FINISHED', threadId, runId: 'run-1' })
    stream.resolve()
    await first
  })

  // The feed reports a run's end a moment after its stream did.
  const runningTree = (version: number, session: string, runId: string) => {
    const tree = treeActivity(version, { session })
    const run = { run_id: runId, session_id: session, status: 'running', final_message_id: 0 }
    tree.branches = tree.branches.map((b) => ({
      ...b,
      running: true,
      active_run: run,
      latest_run: run,
    }))
    return tree
  }

  it('回复刚结束立即发送：仍走新的运行，不因 feed 尚未报告结束而排队', async () => {
    const { queueMessage } = await import('@/features/chat/api/chatApi')
    const { sendMessage, activeConversationId } = useChat()
    const store = useChatStore()
    openNewDraft()
    admission.next = 'session_after'
    const first = sendMessage({ text: 'first' })
    const stream = getPendingStream(0)
    emitEvent(stream, {
      type: 'RUN_STARTED',
      threadId: 'tree',
      sessionId: 'session_after',
      runId: 'run-1',
    })
    store.applyActivities({ tree: runningTree(1, 'session_after', 'run-1') })
    emitEvent(stream, { type: 'RUN_FINISHED', threadId: 'tree', runId: 'run-1' })
    stream.resolve()
    await first
    const id = activeConversationId.value!
    expect(store.isConversationRunning(id)).toBe(false)

    void sendMessage({ text: 'second' })
    expect(queueMessage).not.toHaveBeenCalled()
    expect(pendingStreams).toHaveLength(2)
    // A late update still naming the ended run keeps the entry idle; a new run shows.
    store.applyActivities({ tree: runningTree(2, 'session_after', 'run-1') })
    expect(store.activities[id]?.running).toBe(false)
    store.applyActivities({ tree: runningTree(3, 'session_after', 'run-2') })
    expect(store.activities[id]?.running).toBe(true)
  })

  it('服务端因该枝正在运行拒绝发送（RUN_ACTIVE）：消息转入排队，不丢失也不报错', async () => {
    const { queueMessage } = await import('@/features/chat/api/chatApi')
    const mockedQueue = vi.mocked(queueMessage)
    const { sendMessage, messages, activeConversationId } = useChat()
    const store = useChatStore()
    openNewDraft()
    admission.next = 'session_busy'
    const first = sendMessage({ text: 'first' })
    const stream = getPendingStream(0)
    emitEvent(stream, {
      type: 'RUN_STARTED',
      threadId: 'tree',
      sessionId: 'session_busy',
      runId: 'run-1',
    })
    emitEvent(stream, { type: 'RUN_FINISHED', threadId: 'tree', runId: 'run-1' })
    stream.resolve()
    await first
    const id = activeConversationId.value!

    // Another tab (or a wake) started a run this tab has not heard of.
    mockedQueue.mockResolvedValueOnce({ id: 7, message: { role: 'user', content: 'second' } })
    const second = sendMessage({ text: 'second' })
    const refused = getPendingStream(1)
    emitEvent(refused, {
      type: 'RUN_ERROR',
      code: 'RUN_ACTIVE',
      message: '该会话正在运行，请等待完成或停止后再发送',
    })
    refused.callbacks.onDone?.()
    refused.resolve()
    await second
    expect(mockedQueue).toHaveBeenCalledWith(id, {
      role: 'user',
      content: [{ type: 'text', text: 'second' }],
      submission_id: expect.any(String),
      deliver: 'next_call',
    })
    expect(store.queuedInputs[id]).toMatchObject([{ inboxId: 7, text: 'second', status: 'queued' }])
    // The turn is the queued item now, not a bubble that the next history load drops.
    const list = messages.value[id] ?? []
    expect(list.some((m) => m.role === 'user' && m.content === 'second')).toBe(false)
    expect(list.some((m) => m.status === 'error')).toBe(false)
    expect(store.isConversationStreaming(id)).toBe(false)
  })

  it('入队网络结果不确定时保留队列并提示确认', async () => {
    const { queueMessage } = await import('@/features/chat/api/chatApi')
    vi.mocked(queueMessage).mockRejectedValueOnce(new Error('offline'))
    const { sendMessage, activeConversationId } = useChat()
    openNewDraft()
    admission.next = 'session_fail'
    const first = sendMessage({ text: 'first' })
    const stream = getPendingStream(0)
    emitEvent(stream, {
      type: 'RUN_STARTED',
      threadId: 'tree_fail',
      sessionId: 'session_fail',
      runId: 'run-1',
    })
    await sendMessage({ text: 'lost?' })
    const store = useChatStore()
    const convId = activeConversationId.value!
    expect(store.queuedInputs[convId]).toMatchObject([{ text: 'lost?', status: 'uncertain' }])
    expect(store.takeComposerRestores(convId)).toEqual([])
    emitEvent(stream, { type: 'RUN_FINISHED', threadId: 'session_fail', runId: 'run-1' })
    stream.resolve()
    await first
  })

  it('迟到的列表快照不能覆盖较新的增量摘要，状态同步不再拉全量列表', async () => {
    const { fetchActivityPage } = await import('@/features/chat/api/activityApi')
    const { conversations, syncActiveActivity } = useChat()
    const store = useChatStore()
    const base = store.treeVersions()
    store.applyActivities({
      tree: treeActivity(5, { session: 'incremental', title: 'New title', preview: 'new preview' }),
    })
    store.applySnapshot(
      {
        tree: treeActivity(4, {
          session: 'incremental',
          title: 'Old title',
          preview: 'old preview',
        }),
      },
      base
    )
    expect(conversations.value.find((c) => c.id === 'incremental')?.title).toBe('New title')
    expect(conversations.value.find((c) => c.id === 'incremental')?.lastMessage?.content).toBe(
      'new preview'
    )
    const calls = vi.mocked(fetchActivityPage).mock.calls.length
    await syncActiveActivity()
    expect(fetchActivityPage).toHaveBeenCalledTimes(calls)
  })

  it('列表请求期间新增的远端会话不会丢失，后续权威列表缺失时可以移除', () => {
    const { conversations } = useChat()
    const store = useChatStore()
    const base = store.treeVersions()
    store.applyActivities({ tree: treeActivity(1, { session: 'remote', title: 'New' }) })
    store.applySnapshot({}, base)
    expect(conversations.value.some((c) => c.id === 'remote')).toBe(true)
    store.applySnapshot({})
    expect(conversations.value.some((c) => c.id === 'remote')).toBe(false)
  })

  // The feed can list the new branch, already named, before this tab's 202 names it;
  // the entry the draft becomes is that row, showing the server's title as it streams.
  it('新会话的列表行先于 202 到达：只有一个条目，回复过程中就显示服务端标题', async () => {
    const { sendMessage, conversations, activeConversationId } = useChat()
    const store = useChatStore()
    openNewDraft()
    admission.held = true
    const sending = sendMessage({ text: '帮我看看部署脚本' })
    const stream = getPendingStream(0)
    store.applyActivities({
      tree: treeActivity(1, { session: 'session_named', title: '帮我看看部署脚本' }),
    })
    accept(stream, 'session_named', 'tree')
    emitEvent(stream, { type: 'RUN_STARTED', threadId: 'tree', runId: 'run-1' })
    expect(activeConversationId.value).toBe('session_named')
    const rows = conversations.value.filter((c) => c.id === 'session_named')
    expect(rows).toHaveLength(1)
    expect(rows[0]?.title).toBe('帮我看看部署脚本')
    emitEvent(stream, { type: 'RUN_FINISHED', threadId: 'tree', runId: 'run-1' })
    stream.resolve()
    await sending
  })

  it('合并时置顶和分组也按服务端的列表行', async () => {
    const { sendMessage, conversations } = useChat()
    const store = useChatStore()
    openNewDraft()
    admission.held = true
    const sending = sendMessage({ text: 'hello' })
    const stream = getPendingStream(0)
    const tree = treeActivity(1, { session: 'session_grouped', title: 'hello' })
    tree.branches = tree.branches.map((b) => ({
      ...b,
      pinned: true,
      group: 'line-1',
      primary: true,
    }))
    store.applyActivities({ tree })
    accept(stream, 'session_grouped', 'tree')
    expect(conversations.value.find((c) => c.id === 'session_grouped')).toMatchObject({
      pinned: true,
      group: 'line-1',
      primary: true,
    })
    emitEvent(stream, { type: 'RUN_FINISHED', threadId: 'tree', runId: 'run-1' })
    stream.resolve()
    await sending
  })

  // Entries are branches: a tree lists one entry per leaf branch, and a branch
  // grown from another's tail replaces it in the list.
  it('一棵树的每条叶子枝各是一个条目；从末尾长出新枝后原条目退出列表', () => {
    const { conversations } = useChat()
    const store = useChatStore()
    store.applySnapshot({
      tree: treeActivity(1, { session: 'main', at: 3000 }, { session: 'edit', at: 2000 }),
    })
    const entries = () => conversations.value.filter((c) => c.treeId === 'tree').map((c) => c.id)
    expect(entries()).toEqual(['main', 'edit'])
    store.applyActivities({
      tree: treeActivity(2, { session: 'grown', at: 4000 }, { session: 'edit', at: 2000 }),
    })
    expect(entries().sort()).toEqual(['edit', 'grown'])
  })

  describe('会话列表 stale-while-revalidate 缓存', () => {
    const CACHE_KEY = 'eino_flow_ui:v1:conversation_list'
    const seedCache = (sessions: Array<{ id: string; title: string }>, version = 4) => {
      const conversations = sessions.map((s) => ({
        id: s.id,
        treeId: `tree_${s.id}`,
        title: s.title,
        updatedAt: 1000,
        unreadCount: 0,
      }))
      localStorage.setItem(
        CACHE_KEY,
        JSON.stringify({ v: version, data: { conversations, trees: {}, windowTail: null } })
      )
    }

    it('冷启动时从缓存同步 seed 会话列表（不闪空白）', () => {
      seedCache([{ id: 'sess-a', title: '缓存会话 A' }])

      const { conversations } = useChat()

      // 构造时（loadSessions 之前）就已含缓存会话
      expect(conversations.value.some((c) => c.id === 'sess-a')).toBe(true)
    })

    it('revalidate 后，后端不再返回的缓存会话被移除（已删除场景）', () => {
      seedCache([
        { id: 'sess-a', title: '缓存会话 A' },
        { id: 'sess-deleted', title: '已删除会话' },
      ])

      const { conversations } = useChat()
      useChatStore().applySnapshot({
        'tree_sess-a': treeActivity(1, { session: 'sess-a', tree: 'tree_sess-a' }),
      })

      expect(conversations.value.some((c) => c.id === 'sess-a')).toBe(true)
      expect(conversations.value.some((c) => c.id === 'sess-deleted')).toBe(false)
    })

    it('revalidate 不动还没发出的草稿：它不是条目，照样列出', () => {
      const { conversations } = useChat()
      const drafts = useDraftStore()
      const draft = drafts.ensureEmptyDraft()
      const store = useChatStore()
      store.setDraft(draft.key, '还没发')
      store.applySnapshot({})
      expect(conversations.value.some((c) => c.id === draft.key)).toBe(false)
      expect(drafts.rows.map((row) => row.id)).toEqual([draft.key])
    })

    it('会话列表变化后写回缓存（真实后端会话，跳过演示）', async () => {
      vi.useFakeTimers()
      try {
        useChat()
        useChatStore().applySnapshot({
          tree_real: treeActivity(1, {
            session: 'sess-real',
            tree: 'tree_real',
            title: '真实会话',
          }),
        })
        await nextTick()
        // 推进超过 debounce(300) 写回窗口
        vi.advanceTimersByTime(350)

        const raw = localStorage.getItem(CACHE_KEY)
        expect(raw).not.toBeNull()
        const parsed = JSON.parse(raw as string)
        const ids = parsed.data.conversations.map((c: { id: string }) => c.id)
        expect(ids).toContain('sess-real')
        expect(ids).not.toContain('capability-demo')
        expect(parsed.data.trees.tree_real?.version).toBe(1)
      } finally {
        vi.useRealTimers()
      }
    })

    it('版本不匹配的缓存被忽略（不 seed 过时结构）', () => {
      seedCache([{ id: 'sess-old', title: '旧版本' }], 999)

      const { conversations } = useChat()

      expect(conversations.value.some((c) => c.id === 'sess-old')).toBe(false)
    })

    it('损坏的缓存不会导致 bootstrap 崩溃', () => {
      localStorage.setItem(CACHE_KEY, '{ not valid json')

      expect(() => useChat()).not.toThrow()
    })

    it('scope 销毁后，挂起的 debounce 写回被取消（logout 清缓存不会被重新种回）', async () => {
      vi.useFakeTimers()
      try {
        const scope = effectScope()
        let api!: ReturnType<typeof useChat>
        scope.run(() => {
          api = useChat()
        })

        // 制造一次会话变更，排入 debounce 写回队列（300ms 内尚未 flush）
        api.conversations.value.push({
          id: 'sess-pending',
          title: '待写回',
          updatedAt: 2000,
          unreadCount: 0,
        })
        await nextTick()

        // 模拟 logout：先清掉缓存，再销毁 scope（onScopeDispose 取消挂起写回）
        localStorage.removeItem(CACHE_KEY)
        scope.stop()

        // 即使推进超过 debounce 窗口，缓存也不应被重新写回
        vi.advanceTimersByTime(350)
        expect(localStorage.getItem(CACHE_KEY)).toBeNull()
      } finally {
        vi.useRealTimers()
      }
    })
  })

  describe('regenerateMessage 重新生成', () => {
    it.each(['edit', 'regenerate'] as const)(
      '历史带图消息加载后 %s：编辑引用原图，重新生成引用原消息',
      async (action) => {
        const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
        vi.mocked(fetchSessionMessages).mockResolvedValueOnce({
          messages: [
            nativeRow({
              no: 101,
              branch_id: 'session_old',
              role: 'user',
              parts: [
                { t: 'text', text: '原始问题' },
                {
                  t: 'image',
                  mime: 'image/jpeg',
                  url: 'https://s3.example.com/photo.jpg?expired=1',
                  key: 'u/user/images/photo.jpg',
                },
              ],
            }),
          ],
        })
        const chat = useChat()
        const id = seedFailedBackendConversation(
          chat.conversations,
          chat.messages,
          chat.activeConversationId
        )
        await chat.loadSessionMessages(id, { force: true })
        const loadedMessages = chat.messages.value[id]
        const user = loadedMessages?.[0]
        if (!loadedMessages || !user) throw new Error('expected loaded image message')
        loadedMessages.push({
          id: 'failed',
          conversationId: id,
          role: 'assistant',
          content: 'upstream error',
          timestamp: 2,
          status: 'error',
        })
        const sel = { kind: 'temporary' as const, chat: false, model: 'grok-test' }
        const promise =
          action === 'edit'
            ? chat.editMessage(id, user.id, '编辑后的问题', sel)
            : chat.regenerateMessage(id, 'failed', sel)
        const stream = getPendingStream(0)
        // Settle even on assertion failure so this test cannot leak a pending run.
        stream.resolve()
        await promise
        if (action === 'edit') {
          expect(stream.request.messages[0]?.content).toEqual([
            { type: 'text', text: '编辑后的问题' },
            { type: 's3_key', mimeType: 'image/jpeg', s3Key: 'u/user/images/photo.jpg' },
          ])
        } else {
          expect(stream.request.regenerate).toBe(true)
          expect(stream.request.branchParentMessageId).toBe(101)
          expect(stream.request.messages[0]?.content).toEqual([{ type: 'text', text: '原始问题' }])
        }
      }
    )

    // 在后端会话里放入一条 user + 一条失败的 assistant error 消息
    const seedFailedBackendConversation = (
      conversations: ReturnType<typeof useChat>['conversations'],
      messages: ReturnType<typeof useChat>['messages'],
      activeConversationId: ReturnType<typeof useChat>['activeConversationId'],
      conversationId = 'session_backend_1'
    ) => {
      conversations.value.unshift({
        id: conversationId,
        treeId: 'tree_backend',
        sessionId: conversationId,
        title: 'Backend',
        updatedAt: 1,
        unreadCount: 0,
      })
      messages.value[conversationId] = [
        {
          id: 'user-1',
          dbId: 101,
          sessionId: conversationId,
          conversationId,
          role: 'user',
          content: '原始问题',
          timestamp: 1,
          status: 'sent',
        },
        {
          id: 'assistant-err',
          dbId: 102,
          parentDbId: 101,
          sessionId: conversationId,
          conversationId,
          role: 'assistant',
          content: '抱歉，发送消息时出现错误: Load failed',
          timestamp: 2,
          status: 'error',
        },
      ]
      activeConversationId.value = conversationId
      return conversationId
    }

    it.each([101, null])(
      'map continuation sends the selected persisted anchor %s',
      async (anchor) => {
        const chat = useChat()
        const id = seedFailedBackendConversation(
          chat.conversations,
          chat.messages,
          chat.activeConversationId
        )
        const original = [...chat.messages.value[id]!]
        chat.selectMapTarget(id, {
          sessionId: 'session_old',
          messages: anchor ? original.slice(0, 1) : [],
          anchor: anchor ?? undefined,
          branch: true,
        })
        const promise = chat.sendMessage({
          text: '新的方向',
          selection: { kind: 'temporary', chat: false, model: 'model-a', thinking: 'off' },
          attachments: [{ mimeType: 'image/png', data: '', s3Key: 'fork/image.png' }],
        })
        const stream = getPendingStream(0)
        expect(stream.request.branchParentMessageId).toBe(anchor ?? undefined)
        expect(stream.request.branchFromRoot).toBe(anchor === null)
        expect(stream.request.sessionId).toBe('session_old')
        expect(stream.request.messages[0]?.content).toContainEqual({
          type: 's3_key',
          mimeType: 'image/png',
          s3Key: 'fork/image.png',
        })
        expect(original).toHaveLength(2)
        stream.resolve()
        await promise
      }
    )
    it('keeps a historical map view separate while the original branch is running', () => {
      const chat = useChat()
      const id = seedFailedBackendConversation(
        chat.conversations,
        chat.messages,
        chat.activeConversationId
      )
      const store = useChatStore()
      store.applyActivities({
        tree_backend: {
          version: 1,
          branches: [
            {
              session_id: id,
              tree_id: 'tree_backend',
              title: 'Backend',
              last_message: '',
              pinned: false,
              updated_at: new Date(1).toISOString(),
              running: true,
              has_unread: false,
              unread_runs: [],
              active_run: {
                run_id: 'run-live',
                session_id: id,
                status: 'running',
                final_message_id: 0,
              },
            },
          ],
        },
      })
      chat.selectMapTarget(id, {
        sessionId: id,
        messages: chat.messages.value[id]!.slice(0, 1),
        anchor: 101,
        branch: true,
      })
      expect(chat.displayMessages(id)).toHaveLength(1)
      chat.messages.value[id]!.push({
        id: 'live-answer',
        conversationId: id,
        role: 'assistant',
        content: '后台回复',
        timestamp: 3,
        status: 'streaming',
      })
      expect(chat.messages.value[id]).toHaveLength(3)
      expect(chat.displayMessages(id)?.map((message) => message.content)).toEqual(['原始问题'])
    })
    it('retains the selected branch after a rejected request before RUN_STARTED', async () => {
      const chat = useChat()
      const id = seedFailedBackendConversation(
        chat.conversations,
        chat.messages,
        chat.activeConversationId
      )
      chat.selectMapTarget(id, {
        sessionId: 'session_old',
        messages: chat.messages.value[id]!.slice(0, 1),
        anchor: 101,
        branch: true,
      })
      const { streamChatMessage } = await import('@/features/chat/api/chatApi')
      vi.mocked(streamChatMessage).mockRejectedValueOnce(
        new ApiClientError({
          kind: 'http',
          message: 'invalid model',
          status: 400,
          retryable: false,
        })
      )
      await chat.sendMessage({ text: '新的方向', selection: tempSel('invalid-model') })
      const retry = chat.sendMessage({ text: '新的方向', selection: tempSel('valid-model') })
      const request = getPendingStream(0).request
      getPendingStream(0).resolve()
      await retry
      expect(request.branchParentMessageId).toBe(101)
    })
    // A fork is no conversation: rejected, it shows over its source with no row, and
    // once left it goes, the entry it came from showing its own branch again.
    it('a rejected fork, once left, is gone and its entry shows its own branch', async () => {
      const chat = useChat()
      const store = useChatStore()
      const id = seedFailedBackendConversation(
        chat.conversations,
        chat.messages,
        chat.activeConversationId
      )
      chat.selectMapTarget(id, {
        sessionId: 'session_old',
        messages: chat.messages.value[id]!.slice(0, 1),
        anchor: 101,
        branch: true,
      })
      const { streamChatMessage } = await import('@/features/chat/api/chatApi')
      vi.mocked(streamChatMessage).mockRejectedValueOnce(
        new ApiClientError({ kind: 'http', message: 'rejected', status: 400, retryable: false })
      )
      await chat.sendMessage({ text: '新的方向', selection: tempSel('invalid-model') })
      expect(chat.activeConversationId.value).toBe(id)
      expect(store.viewOf(id)).toBeDefined()
      expect(useDraftStore().rows).toEqual([])
      // The entry opened again (its row) shows itself.
      await chat.selectConversation(id)
      expect(store.viewOf(id)).toBeUndefined()
      expect(chat.conversations.value.find((c) => c.id === id)?.sessionId).toBe(id)
    })
    // Stopping before the 202 has nothing stored to read back: the fork keeps its path
    // and still branches at its node.
    it('a fork stopped before its 202 still branches at its node', async () => {
      const chat = useChat()
      const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
      const id = seedFailedBackendConversation(
        chat.conversations,
        chat.messages,
        chat.activeConversationId
      )
      chat.selectMapTarget(id, {
        sessionId: 'session_old',
        messages: chat.messages.value[id]!.slice(0, 1),
        anchor: 101,
        branch: true,
      })
      admission.held = true
      const sending = chat.sendMessage({ text: '新的方向' })
      vi.mocked(fetchSessionMessages).mockClear()
      chat.stopStreaming()
      await sending
      expect(fetchSessionMessages).not.toHaveBeenCalled()
      expect(useChatStore().viewOf(id)?.pending).toBeUndefined()
      expect(chat.displayMessages(id)?.map((m) => m.content)).toEqual(['原始问题', '新的方向'])
      const retry = chat.sendMessage({ text: '新的方向' })
      const request = getPendingStream(1).request
      getPendingStream(1).resolve()
      await retry
      expect(request).toMatchObject({ sessionId: 'session_old', branchParentMessageId: 101 })
    })
    it('a retry opens its entry with the avatars of the entry it came from, listed only then', async () => {
      const chat = useChat()
      const drafts = useDraftStore()
      const id = seedFailedBackendConversation(
        chat.conversations,
        chat.messages,
        chat.activeConversationId
      )
      const avatars = [{ type: 'model' as const, id: 'model-a' }]
      chat.conversations.value.find((c) => c.id === id)!.avatars = avatars
      admission.held = true
      const retry = chat.regenerateMessage(id, 'assistant-err', tempSel('model-a'))
      expect(drafts.rows).toEqual([])
      accept(getPendingStream(0), 'session_retry')
      const opened = chat.conversations.value.find((c) => c.id === 'session_retry')
      expect(opened?.avatars).toEqual(avatars)
      getPendingStream(0).resolve()
      await retry
    })
    it('keeps a historical map view independent when canonical session history reloads', async () => {
      const chat = useChat()
      const id = seedFailedBackendConversation(
        chat.conversations,
        chat.messages,
        chat.activeConversationId
      )
      chat.selectMapTarget(id, {
        sessionId: 'session_old',
        messages: chat.messages.value[id]!.slice(0, 1),
        anchor: 101,
        branch: true,
      })
      const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
      vi.mocked(fetchSessionMessages).mockResolvedValueOnce({
        messages: [
          nativeRow({ no: 101, role: 'user', text: 'original question' }),
          nativeRow({ no: 102, parent_no: 101, role: 'assistant', text: 'later answer' }),
        ],
      })
      await chat.loadSessionMessages(id, { force: true })
      expect(chat.messages.value[id]!.at(-1)!.dbId).toBe(102)
      expect(chat.displayMessages(id)!.map((m) => m.dbId)).toEqual([101])
      const send = chat.sendMessage({ text: 'branch from selected node' })
      const request = getPendingStream(0).request
      getPendingStream(0).resolve()
      await send
      expect(request).toMatchObject({ sessionId: 'session_old', branchParentMessageId: 101 })
    })
    // A send from a node goes from a fork standing at that node; the 202 makes it the new
    // branch's entry, which then continues that branch normally.
    it('a send from a node becomes the new branch only once the server names it', async () => {
      const chat = useChat()
      const id = seedFailedBackendConversation(
        chat.conversations,
        chat.messages,
        chat.activeConversationId
      )
      chat.selectMapTarget(id, {
        sessionId: 'session_old',
        messages: chat.messages.value[id]!.slice(0, 1),
        anchor: 101,
        branch: true,
      })
      admission.held = true
      const sending = chat.sendMessage({ text: 'new branch' })
      expect(chat.activeConversationId.value).toBe(id)
      expect(chat.displayMessages(id)?.map((m) => m.content)).toEqual(['原始问题', 'new branch'])
      // The node's view carries the send: the entry keeps its own branch underneath.
      const view = useChatStore().viewOf(id)
      expect(view?.messages.map((m) => m.content)).toEqual(['new branch'])
      expect(chat.messages.value[id]?.map((m) => m.dbId)).toEqual([101, 102])
      const first = getPendingStream(0)
      expect(first.request).toMatchObject({
        threadId: 'tree_backend',
        sessionId: 'session_old',
        branchParentMessageId: 101,
      })
      accept(first, 'session_new')
      expect(chat.activeConversationId.value).toBe('session_new')
      expect(chat.messages.value.session_new?.map((m) => m.content)).toEqual([
        '原始问题',
        'new branch',
      ])
      first.callbacks.onDone?.()
      first.resolve()
      await sending
      admission.held = false
      const next = chat.sendMessage({ text: 'continue new session' })
      expect(getPendingStream(1).request.sessionId).toBe('session_new')
      expect(getPendingStream(1).request.branchParentMessageId).toBeUndefined()
      getPendingStream(1).resolve()
      await next
    })
    it('keeps the historical anchor when retrying a rejected fork', async () => {
      const chat = useChat()
      const id = seedFailedBackendConversation(
        chat.conversations,
        chat.messages,
        chat.activeConversationId
      )
      chat.selectMapTarget(id, {
        sessionId: 'session_old',
        messages: chat.messages.value[id]!.slice(0, 1),
        anchor: 101,
        branch: true,
      })
      const { streamChatMessage } = await import('@/features/chat/api/chatApi')
      vi.mocked(streamChatMessage).mockRejectedValueOnce(
        new ApiClientError({ kind: 'http', message: 'rejected', status: 400, retryable: false })
      )
      await chat.sendMessage({ text: 'new branch' })
      // The rejected start stays in the fork, which still branches at 101.
      const failed = chat.displayMessages(id)?.at(-1)
      expect(failed?.role).toBe('assistant')
      const retry = chat.regenerateMessage(
        id,
        failed?.id ?? '',
        tempSel('valid-model', { chat: true })
      )
      expect(getPendingStream(0).request.branchParentMessageId).toBe(101)
      expect(getPendingStream(0).request.threadId).toBe('tree_backend')
      getPendingStream(0).resolve()
      await retry
    })
    // An entry's tail on the map opens that entry; a send there continues it.
    // A branch's tail on the map opens that entry (switch-branch); the entry left
    // shows its own branch again.
    it('map leaf selection opens the leaf entry and clears an earlier historical anchor', async () => {
      const chat = useChat()
      const id = seedFailedBackendConversation(
        chat.conversations,
        chat.messages,
        chat.activeConversationId
      )
      const original = [...chat.messages.value[id]!]
      chat.selectMapTarget(id, {
        sessionId: 'session_old',
        messages: original.slice(0, 1),
        anchor: 101,
        branch: true,
      })
      await chat.switchMessageBranch(id, 'session_leaf')
      expect(chat.activeConversationId.value).toBe('session_leaf')
      expect(useChatStore().viewOf(id)).toBeUndefined()
      expect(chat.displayMessages(id)?.map((m) => m.dbId)).toEqual([101, 102])
      const promise = chat.sendMessage({ text: '继续' })
      expect(getPendingStream(0).request.branchParentMessageId).toBeUndefined()
      expect(getPendingStream(0).request.branchFromRoot).toBeUndefined()
      expect(getPendingStream(0).request.sessionId).toBe('session_leaf')
      getPendingStream(0).resolve()
      await promise
    })
    // A node on the entry's own path shows its prefix; the entry's own tail on the map, like
    // opening the entry again however it was left, shows the whole branch again.
    it.each(['the map', 'another entry', 'the list', 'a new chat'])(
      'a node on the own path gives way to the reloaded branch (left through %s)',
      async (way) => {
        const chat = useChat()
        const store = useChatStore()
        const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
        const id = seedFailedBackendConversation(
          chat.conversations,
          chat.messages,
          chat.activeConversationId
        )
        const prefix = chat.messages.value[id]?.slice(0, 1) ?? []
        chat.selectMapTarget(id, { sessionId: id, messages: prefix, anchor: 101, branch: true })
        chat.conversations.value.push({ id: 'other', title: 'o', updatedAt: 0, unreadCount: 0 })
        if (way === 'another entry') await chat.selectConversation('other')
        if (way === 'the list') chat.activeConversationId.value = null // as its route does
        if (way === 'a new chat') openNewDraft()
        vi.mocked(fetchSessionMessages).mockResolvedValueOnce({
          instructions_hash: 'hash-own',
          messages: [
            nativeRow({ no: 101, role: 'user', text: '原始问题' }),
            nativeRow({ no: 102, parent_no: 101, role: 'assistant', text: 'answer' }),
          ],
        })
        await (way === 'the map' ? chat.switchMessageBranch(id, id) : chat.selectConversation(id))
        expect(chat.activeConversationId.value).toBe(id)
        expect(store.viewOf(id)).toBeUndefined()
        expect(chat.messages.value[id]?.map((m) => m.dbId)).toEqual([101, 102])
        expect(store.contextStates[id]?.instructionsHash).toBe('hash-own')
      }
    )

    it('后端会话：删除失败消息、压入流式占位，并以 regenerate:true 发起请求', async () => {
      const { regenerateMessage, conversations, messages, activeConversationId } = useChat()
      const conversationId = seedFailedBackendConversation(
        conversations,
        messages,
        activeConversationId
      )

      const inline = { instructions: '当前重试指令', tools: [], skills: [] }
      admission.next = 'session_retry'
      const promise = regenerateMessage(conversationId, 'assistant-err', {
        kind: 'temporary',
        chat: false,
        model: 'gpt-x',
        thinking: 'off',
        inline,
      })

      // 重新生成在新枝里进行（202 一到就是它的条目）：失败的 assistant 被一条 streaming
      // 占位替代；原条目不变
      const branch = activeConversationId.value!
      expect(branch).toBe('session_retry')
      const list = messages.value[branch] || []
      expect(list.some((m) => m.id === 'assistant-err')).toBe(false)
      const assistant = list.filter((m) => m.role === 'assistant')
      expect(assistant).toHaveLength(1)
      expect(assistant[0]?.status).toBe('streaming')
      expect(messages.value[conversationId]?.some((m) => m.id === 'assistant-err')).toBe(true)

      // 请求体带 regenerate 标志，指向当前树和被重试的分支
      expect(pendingStreams).toHaveLength(1)
      const stream = getPendingStream(0)
      expect(stream.request.regenerate).toBe(true)
      expect(stream.request.threadId).toBe('tree_backend')
      expect(stream.request.sessionId).toBe(conversationId)
      expect(stream.request.branchParentMessageId).toBe(101)
      expect(stream.request.agent).toEqual({
        kind: 'temporary',
        chat: false,
        model: 'gpt-x',
        thinking: 'off',
        inline,
      })

      emitEvent(stream, { type: 'RUN_STARTED', threadId: 'tree_backend', runId: 'run-r' })
      emitEvent(stream, { type: 'RUN_FINISHED', threadId: conversationId, runId: 'run-r' })
      stream.callbacks.onDone?.()
      stream.resolve()
      await promise
    })

    it.each([
      { keys: [], text: 'edited' },
      { keys: ['third', 'second'], text: 'edited' },
      { keys: ['only-image'], text: '' },
    ])('编辑使用选定的图片及顺序，包括删除所有图片 %j', async ({ keys, text }) => {
      const { editMessage, conversations, messages, activeConversationId } = useChat()
      const id = seedFailedBackendConversation(
        conversations,
        messages,
        activeConversationId,
        'edit-images'
      )
      const original = { mimeType: 'image/png', data: '', s3Key: 'original' }
      messages.value[id]![0]!.attachments = [original]
      const attachments = keys.map((s3Key) => ({ mimeType: 'image/png', data: '', s3Key }))
      const promise = editMessage(id, 'user-1', text, tempSel('gpt-y'), attachments)
      const stream = getPendingStream(0)
      expect(stream.request.messages[0]!.content).toEqual([
        ...(text ? [{ type: 'text', text }] : []),
        ...keys.map((s3Key) => ({ type: 's3_key', s3Key, mimeType: 'image/png' })),
      ])
      expect(messages.value[activeConversationId.value!]![0]!.attachments ?? []).toEqual(
        attachments
      )
      expect(messages.value[activeConversationId.value!]![0]!.content).toBe(text)
      expect(messages.value[id]![0]!.attachments).toEqual([original])
      emitEvent(stream, { type: 'RUN_FINISHED', threadId: id, runId: 'edit-images' })
      stream.callbacks.onDone?.()
      stream.resolve()
      await promise
    })

    it('编辑后端用户消息：用编辑内容和当前设置创建用户分支', async () => {
      const { editMessage, conversations, messages, activeConversationId } = useChat()
      const conversationId = seedFailedBackendConversation(
        conversations,
        messages,
        activeConversationId,
        'session_edit_1'
      )

      const inline = { instructions: '当前编辑指令', tools: ['web'], skills: [] }
      const promise = editMessage(conversationId, 'user-1', '编辑后的问题', {
        kind: 'temporary',
        chat: false,
        model: 'gpt-y',
        thinking: 'off',
        inline,
      })

      expect(pendingStreams).toHaveLength(1)
      const stream = getPendingStream(0)
      expect(stream.request.regenerate).toBeFalsy()
      expect(stream.request.threadId).toBe('tree_backend')
      expect(stream.request.sessionId).toBe(conversationId)
      expect(stream.request.branchFromRoot).toBe(true)
      expect(stream.request.agent).toEqual({
        kind: 'temporary',
        chat: false,
        model: 'gpt-y',
        thinking: 'off',
        inline,
      })
      expect(JSON.stringify(stream.request.messages[0]?.content)).toContain('编辑后的问题')
      // 编辑在新条目里进行，原条目保持原样
      const editingList = messages.value[activeConversationId.value!] || []
      expect(activeConversationId.value).not.toBe(conversationId)
      expect(messages.value[conversationId]?.[0]?.content).toBe('原始问题')
      const optimisticUser = editingList.find((m) => m.role === 'user' && m.status === 'sending')
      expect(optimisticUser?.branch).toMatchObject({ current: 2, total: 2 })

      emitEvent(stream, {
        type: 'RUN_STARTED',
        threadId: conversationId,
        sessionId: 'session_edit',
        runId: 'run-e',
      })
      emitEvent(stream, { type: 'RUN_FINISHED', threadId: conversationId, runId: 'run-e' })
      stream.callbacks.onDone?.()
      stream.resolve()
      await promise
    })

    it('上方没有 user 消息时不发起请求', async () => {
      const { regenerateMessage, messages, activeConversationId } = useChat()
      const conversationId = 'session_no_user'
      messages.value[conversationId] = [
        {
          id: 'assistant-err',
          conversationId,
          role: 'assistant',
          content: '错误',
          timestamp: 1,
          status: 'error',
        },
      ]
      activeConversationId.value = conversationId

      await regenerateMessage(conversationId, 'assistant-err')
      expect(pendingStreams).toHaveLength(0)
    })
  })

  describe('continueRun 继续', () => {
    const seedInterrupted = (chat: ReturnType<typeof useChat>) => {
      const conversationId = 'session_continue_1'
      chat.conversations.value.unshift({
        id: conversationId,
        treeId: 'tree_continue',
        sessionId: 'session_old',
        title: 'Backend',
        updatedAt: 1,
        unreadCount: 0,
      })
      chat.messages.value[conversationId] = [
        {
          id: 'user-1',
          dbId: 101,
          sessionId: 'session_old',
          conversationId,
          role: 'user',
          content: '原始问题',
          timestamp: 1,
          status: 'sent',
        },
        {
          id: 'assistant-1',
          dbId: 102,
          sessionId: 'session_old',
          conversationId,
          role: 'assistant',
          content: '半截',
          timestamp: 2,
          status: 'sent',
          incomplete: true,
        },
      ]
      chat.activeConversationId.value = conversationId
      return conversationId
    }

    const gptX = { kind: 'temporary' as const, chat: false, model: 'gpt-x' }
    it('以当前会话和设置发起 continue 请求，不追加用户轮，并压入流式占位', async () => {
      const chat = useChat()
      const conversationId = seedInterrupted(chat)
      const inline = { instructions: '当前指令', tools: [], skills: [] }

      const promise = chat.continueRun(conversationId, { ...gptX, thinking: 'off', inline })

      const stream = getPendingStream(0)
      expect(stream.request).toMatchObject({
        threadId: 'tree_continue',
        sessionId: 'session_old',
        continue: true,
        messages: [],
      })
      expect(stream.request.agent).toEqual({ ...gptX, thinking: 'off', inline })
      expect(stream.request.regenerate).toBeUndefined()
      expect(stream.request.branchParentMessageId).toBeUndefined()
      expect(stream.request.switchChannel).toBeUndefined()

      const list = chat.messages.value[conversationId] || []
      expect(list.map((m) => m.id).slice(0, 2)).toEqual(['user-1', 'assistant-1'])
      expect(list.filter((m) => m.role === 'user')).toHaveLength(1)
      expect(list.at(-1)).toMatchObject({ role: 'assistant', status: 'streaming', model: 'gpt-x' })

      emitEvent(stream, {
        type: 'RUN_STARTED',
        threadId: conversationId,
        sessionId: 'session_old',
        runId: 'run-c',
      })
      emitEvent(stream, { type: 'RUN_FINISHED', threadId: conversationId, runId: 'run-c' })
      stream.callbacks.onDone?.()
      stream.resolve()
      await promise
    })

    it.each([
      ['下一个渠道', { switchChannel: true }, { switchChannel: true }],
      [
        '指定的渠道',
        { switchChannel: true, channel: 'p2' },
        { switchChannel: true, channel: 'p2' },
      ],
    ])('换渠道继续（%s）：同一个 continue 请求带上它', async (_, options, expected) => {
      const chat = useChat()
      const conversationId = seedInterrupted(chat)
      const promise = chat.continueRun(conversationId, gptX, options)
      const stream = getPendingStream(0)
      expect(stream.request).toMatchObject({ continue: true, ...expected, messages: [] })
      if (!('channel' in expected)) expect(stream.request.channel).toBeUndefined()
      emitEvent(stream, { type: 'RUN_FINISHED', threadId: conversationId, runId: 'run-s' })
      stream.callbacks.onDone?.()
      stream.resolve()
      await promise
    })

    it('不换渠道时，单给 channel 不发', async () => {
      const chat = useChat()
      const conversationId = seedInterrupted(chat)
      const promise = chat.continueRun(conversationId, gptX, { channel: 'p2' })
      const stream = getPendingStream(0)
      expect(stream.request.switchChannel).toBeUndefined()
      expect(stream.request.channel).toBeUndefined()
      emitEvent(stream, { type: 'RUN_FINISHED', threadId: conversationId, runId: 'run-c' })
      stream.callbacks.onDone?.()
      stream.resolve()
      await promise
    })

    it.each([
      [undefined, '该会话正在运行，请等待完成或停止后再发送'],
      ['nothing_to_continue', '没有可继续的内容'],
    ])('后端拒绝（code %s）时，按现有 RUN_ERROR 方式把文案显示在占位上', async (code, text) => {
      const chat = useChat()
      const conversationId = seedInterrupted(chat)
      const promise = chat.continueRun(conversationId, gptX)

      const stream = getPendingStream(0)
      emitEvent(stream, { type: 'RUN_ERROR', message: text, ...(code ? { code } : {}) })

      const tail = chat.messages.value[conversationId]?.at(-1)
      expect(tail?.status).toBe('error')
      expect(tail?.errorText).toContain(text)
      expect(chat.messages.value[conversationId]?.[1]?.id).toBe('assistant-1')

      stream.callbacks.onDone?.()
      stream.resolve()
      await promise
    })
    it('停止后从库里重载分支，未完成标记只来自历史的 _incomplete', async () => {
      const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
      vi.mocked(fetchSessionMessages).mockResolvedValue({
        messages: [
          nativeRow({ no: 101, branch_id: 'session_old', role: 'user', text: '原始问题' }),
          nativeRow({
            no: 103,
            parent_no: 101,
            branch_id: 'session_old',
            role: 'assistant',
            text: '写到一半',
            incomplete: true,
          }),
        ],
      })
      const chat = useChat()
      const conversationId = seedInterrupted(chat)
      const promise = chat.continueRun(conversationId, gptX)

      const stream = getPendingStream(0)
      emitEvent(stream, {
        type: 'RUN_STARTED',
        threadId: conversationId,
        sessionId: 'session_old',
        runId: 'run-c',
      })
      emitEvent(stream, { type: 'TEXT_MESSAGE_CONTENT', messageId: 'm', delta: '写到一半' })
      emitEvent(stream, { type: 'RUN_ERROR', code: 'cancelled', message: '' })
      // Nothing is inferred live: the stopped entry is not flagged before the reload.
      expect(chat.messages.value[conversationId]?.at(-1)?.incomplete).toBeUndefined()
      stream.callbacks.onDone?.()
      stream.resolve()
      await promise

      expect(fetchSessionMessages).toHaveBeenCalledWith('session_old', { limit: 50 })
      expect(chat.messages.value[conversationId]?.at(-1)).toMatchObject({
        content: '写到一半',
        incomplete: true,
      })
      vi.mocked(fetchSessionMessages).mockReset()
      vi.mocked(fetchSessionMessages).mockResolvedValue({ messages: [] })
    })

    it('客户端兜底中止（cancel 失败/超时）后同样从库里重载，按钮不丢', async () => {
      const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
      vi.mocked(fetchSessionMessages).mockResolvedValue({
        messages: [
          nativeRow({ no: 101, branch_id: 'session_old', role: 'user', text: '原始问题' }),
          nativeRow({
            no: 103,
            parent_no: 101,
            branch_id: 'session_old',
            role: 'assistant',
            text: '写到一半',
            incomplete: true,
          }),
        ],
      })
      const chat = useChat()
      const store = useChatStore()
      const conversationId = seedInterrupted(chat)
      const promise = chat.continueRun(conversationId, gptX)

      const stream = getPendingStream(0)
      emitEvent(stream, {
        type: 'RUN_STARTED',
        threadId: conversationId,
        sessionId: 'session_old',
        runId: 'run-c',
      })
      emitEvent(stream, { type: 'TEXT_MESSAGE_CONTENT', messageId: 'm', delta: '写到一半' })
      store.abortStreamingRequest(conversationId)
      await promise

      expect(fetchSessionMessages).toHaveBeenCalledWith('session_old', { limit: 50 })
      expect(chat.messages.value[conversationId]?.at(-1)).toMatchObject({
        content: '写到一半',
        incomplete: true,
      })
      vi.mocked(fetchSessionMessages).mockReset()
      vi.mocked(fetchSessionMessages).mockResolvedValue({ messages: [] })
    })
  })

  it('preserves live streamed output when returning to the same running conversation', async () => {
    const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
    vi.mocked(fetchSessionMessages).mockResolvedValue({
      messages: [
        nativeRow({
          no: 1,
          branch_id: 'session_live',
          role: 'user',
          text: 'question',
          created_at: '2026-09-28T00:00:00Z',
        }),
      ],
    })
    const chat = useChat()
    const store = useChatStore()
    chat.conversations.value.push({
      id: 'session_live',
      sessionId: 'session_live',
      title: 'Live',
      updatedAt: 1,
      unreadCount: 0,
    })
    chat.messages.value.session_live = [
      {
        id: 'live-answer',
        conversationId: 'session_live',
        sessionId: 'session_live',
        role: 'assistant',
        content: 'Already streamed answer',
        status: 'streaming',
        timestamp: 1,
      },
    ]
    store.beginStreamingRequest('session_live')
    store.activities.session_live = {
      version: 1,
      running: true,
      has_unread: false,
      unread_runs: [],
      latest_run: {
        run_id: 'run',
        session_id: 'session_live',
        status: 'running',
        final_message_id: 0,
      },
    }
    chat.activeConversationId.value = 'elsewhere'
    await chat.selectConversation('session_live')
    expect(
      chat.messages.value.session_live.some((m) => m.content === 'Already streamed answer')
    ).toBe(true)
    store.abortStreamingRequest('session_live')
  })

  it('terminal activity arriving during history load is eventually reconciled', async () => {
    const { fetchSessionMessages, streamSessionEvents } =
      await import('@/features/chat/api/chatApi')
    let resolveHistory!: (x: Awaited<ReturnType<typeof fetchSessionMessages>>) => void
    vi.mocked(fetchSessionMessages).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveHistory = resolve
        })
    )
    vi.mocked(streamSessionEvents).mockRejectedValue(
      new ApiClientError({ kind: 'http', message: 'no active run', status: 404, retryable: false })
    )
    vi.mocked(fetchSessionMessages).mockResolvedValue({
      messages: [
        nativeRow({
          no: 2,
          branch_id: 'session_race',
          role: 'assistant',
          text: 'Final remote answer',
          created_at: '2026-09-28T00:00:00Z',
        }),
      ],
    })
    const chat = useChat()
    const store = useChatStore()
    chat.conversations.value.push({
      id: 'session_race',
      sessionId: 'session_race',
      title: 'Race',
      updatedAt: 1,
      unreadCount: 0,
    })
    chat.activeConversationId.value = 'session_race'
    const run = {
      run_id: 'run_race',
      session_id: 'session_race',
      status: 'running' as const,
      final_message_id: 0,
    }
    store.activities.session_race = {
      version: 1,
      running: true,
      has_unread: false,
      unread_runs: [],
      latest_run: run,
    }
    const running = chat.syncActiveActivity()
    const done = { ...run, status: 'succeeded' as const, final_message_id: 2 }
    store.activities.session_race = {
      version: 2,
      running: false,
      has_unread: true,
      unread_runs: [done],
      latest_run: done,
    }
    // Coalesced into the pass in flight: both callers share its result.
    const coalesced = chat.syncActiveActivity()
    resolveHistory({
      messages: [
        nativeRow({
          no: 1,
          branch_id: 'session_race',
          role: 'user',
          text: 'question',
          created_at: '2026-09-28T00:00:00Z',
        }),
      ],
    })
    await expect(running).resolves.toBe(false)
    await expect(coalesced).resolves.toBe(false)
    for (let i = 0; i < 10; i++) await Promise.resolve()
    expect(fetchSessionMessages).toHaveBeenCalledTimes(2)
    expect(chat.messages.value.session_race?.at(-1)?.content).toBe('Final remote answer')
    expect(streamSessionEvents).not.toHaveBeenCalled()
  })

  describe('syncActiveActivity reports only transport failures', () => {
    const open = (status: 'running' | 'succeeded') => {
      const chat = useChat()
      const store = useChatStore()
      chat.conversations.value.push({
        id: 'session_sync',
        sessionId: 'session_sync',
        title: 'Sync',
        updatedAt: 1,
        unreadCount: 0,
      })
      chat.activeConversationId.value = 'session_sync'
      store.activities.session_sync = {
        version: 1,
        running: status === 'running',
        has_unread: false,
        unread_runs: [],
        latest_run: {
          run_id: 'run_sync',
          session_id: 'session_sync',
          status,
          final_message_id: 0,
        },
      }
      return { chat, store }
    }

    it('a finished run already shown is nothing to do, not a failure', async () => {
      const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
      const { chat } = open('succeeded')
      await expect(chat.syncActiveActivity()).resolves.toBe(false)
      await expect(chat.syncActiveActivity()).resolves.toBe(false)
      expect(fetchSessionMessages).toHaveBeenCalledTimes(1)
    })

    it('a running run the server has no stream for waits for the activity: no failure', async () => {
      const { streamSessionEvents } = await import('@/features/chat/api/chatApi')
      vi.spyOn(console, 'warn').mockImplementation(() => {})
      vi.mocked(streamSessionEvents).mockRejectedValue(
        new ApiClientError({
          kind: 'http',
          message: 'no active run',
          status: 404,
          retryable: false,
        })
      )
      const { chat } = open('running')
      await expect(chat.syncActiveActivity()).resolves.toBe(false)
      expect(streamSessionEvents).toHaveBeenCalledTimes(1)
    })

    it('a running run whose stream probe drops before opening is a failure', async () => {
      const { streamSessionEvents } = await import('@/features/chat/api/chatApi')
      vi.spyOn(console, 'warn').mockImplementation(() => {})
      vi.mocked(streamSessionEvents).mockRejectedValue(new TypeError('Failed to fetch'))
      const { chat } = open('running')
      await expect(chat.syncActiveActivity()).resolves.toBe(true)
    })

    it('a stream that opened is no failure: its end is the next event', async () => {
      const { streamSessionEvents } = await import('@/features/chat/api/chatApi')
      vi.mocked(streamSessionEvents).mockImplementation(async (_id, cbs) => {
        cbs.onOpen?.()
      })
      const { chat } = open('running')
      await expect(chat.syncActiveActivity()).resolves.toBe(false)
    })

    it('a history load that fails is a failure', async () => {
      const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
      vi.mocked(fetchSessionMessages).mockRejectedValue(new TypeError('Failed to fetch'))
      const { chat } = open('succeeded')
      await expect(chat.syncActiveActivity()).resolves.toBe(true)
    })

    it('a history load the server refuses is no failure', async () => {
      const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
      vi.mocked(fetchSessionMessages).mockRejectedValue(
        new ApiClientError({ kind: 'forbidden', status: 403, message: 'Forbidden' })
      )
      const { chat } = open('succeeded')
      await expect(chat.syncActiveActivity()).resolves.toBe(false)
      expect(fetchSessionMessages).toHaveBeenCalledTimes(1)
    })

    it('a history load of an entry deleted elsewhere is no failure', async () => {
      const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
      vi.mocked(fetchSessionMessages).mockRejectedValue(
        new ApiClientError({ kind: 'http', status: 404, message: 'Not Found' })
      )
      const { chat } = open('succeeded')
      await expect(chat.syncActiveActivity()).resolves.toBe(false)
      expect(fetchSessionMessages).toHaveBeenCalledTimes(1)
    })

    it('a history load superseded by a newer one is no failure', async () => {
      const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
      let fail!: (error: Error) => void
      vi.mocked(fetchSessionMessages)
        .mockImplementationOnce(
          () =>
            new Promise((_, reject) => {
              fail = reject
            })
        )
        .mockResolvedValue({ messages: [] })
      const { chat } = open('succeeded')
      const syncing = chat.syncActiveActivity()
      await chat.loadSessionMessages('session_sync', { force: true })
      fail(new TypeError('Failed to fetch'))
      await expect(syncing).resolves.toBe(false)
    })

    describe('driven by the feed', () => {
      // The open entry runs; its probe neither opens nor ends until aborted.
      const follow = async () => {
        const { fetchSessionMessages, streamSessionEvents } =
          await import('@/features/chat/api/chatApi')
        vi.mocked(fetchSessionMessages).mockResolvedValue({ messages: [] })
        vi.mocked(streamSessionEvents).mockImplementation(
          (_id, _cbs, signal) =>
            new Promise((_, reject) =>
              signal?.addEventListener('abort', () => reject(createAbortError()))
            )
        )
        const { chat, store } = open('running')
        const snapshots = ref(0)
        const scope = effectScope()
        scope.run(() => useConversationSync(chat.syncActiveActivity, snapshots))
        await flushPromises()
        expect(fetchSessionMessages).toHaveBeenCalledTimes(1)
        expect(streamSessionEvents).toHaveBeenCalledTimes(1)
        return { fetchSessionMessages, streamSessionEvents, store, snapshots, scope }
      }

      it('a snapshot that changes the open entry loads its history and probes its run once', async () => {
        const { fetchSessionMessages, streamSessionEvents, store, snapshots, scope } =
          await follow()
        // As the feed applies a snapshot: the store, then the count, in one tick.
        store.activities.session_sync = { ...store.activities.session_sync!, version: 2 }
        snapshots.value++
        await flushPromises()
        expect(fetchSessionMessages).toHaveBeenCalledTimes(2)
        expect(streamSessionEvents).toHaveBeenCalledTimes(2)
        scope.stop()
      })

      it('a reconnect snapshot equal to the store still catches up once', async () => {
        const { fetchSessionMessages, streamSessionEvents, snapshots, scope } = await follow()
        snapshots.value++
        await flushPromises()
        expect(fetchSessionMessages).toHaveBeenCalledTimes(2)
        expect(streamSessionEvents).toHaveBeenCalledTimes(2)
        scope.stop()
      })
    })
  })

  it('ignores history that finishes after a new local stream takes ownership', async () => {
    const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
    let resolveHistory!: (value: Awaited<ReturnType<typeof fetchSessionMessages>>) => void
    vi.mocked(fetchSessionMessages).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveHistory = resolve
        })
    )
    const chat = useChat(),
      store = useChatStore()
    chat.conversations.value.push({
      id: 'session_owner',
      sessionId: 'session_owner',
      title: 'Owner',
      updatedAt: 1,
      unreadCount: 0,
    })
    const selecting = chat.selectConversation('session_owner')
    store.beginStreamingRequest('session_owner')
    chat.messages.value.session_owner = [
      {
        id: 'new',
        conversationId: 'session_owner',
        role: 'assistant',
        content: 'New live content',
        timestamp: 1,
        status: 'streaming',
      },
    ]
    resolveHistory({ messages: [] })
    await selecting
    expect(chat.messages.value.session_owner[0]?.content).toBe('New live content')
    store.abortStreamingRequest('session_owner')
  })
})

describe('entries streaming side by side', () => {
  beforeEach(() => {
    resetPendingStreams()
    setActivePinia(createPinia())
    sessionStorage.clear()
    vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.spyOn(console, 'warn').mockImplementation(() => {})
  })
  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
    sessionStorage.clear()
  })

  const entry = (chat: ReturnType<typeof useChat>, id: string) => {
    chat.conversations.value.unshift({
      id,
      treeId: 'tree_side',
      title: id,
      updatedAt: 1,
      unreadCount: 0,
    })
    chat.messages.value[id] = []
  }

  it('stopping one entry leaves the others streaming', async () => {
    const { cancelRunAdmission } = await import('@/features/chat/api/chatApi')
    const chat = useChat()
    const store = useChatStore()
    entry(chat, 'session_a')
    entry(chat, 'session_b')
    chat.activeConversationId.value = 'session_a'
    const a = chat.sendMessage({ text: 'a' })
    chat.activeConversationId.value = 'session_b'
    const b = chat.sendMessage({ text: 'b' })
    expect(pendingStreams).toHaveLength(2)
    vi.mocked(cancelRunAdmission).mockRejectedValueOnce(new Error('offline'))
    chat.stopStreaming('session_a')
    await vi.waitFor(() => expect(store.isConversationStreaming('session_a')).toBe(false))
    expect(getPendingStream(0).signal?.aborted).toBe(true)
    expect(cancelRunAdmission).toHaveBeenCalledWith(
      getPendingStream(0).request.runId,
      expect.any(Function)
    )
    expect(store.isConversationStreaming('session_b')).toBe(true)
    expect(getPendingStream(1).signal?.aborted).toBe(false)
    getPendingStream(1).callbacks.onDone?.()
    getPendingStream(1).resolve()
    await Promise.allSettled([a, b])
  })

  it('switching back and forth keeps both streams on screen in their own entries', async () => {
    const chat = useChat()
    entry(chat, 'session_a')
    entry(chat, 'session_b')
    chat.activeConversationId.value = 'session_a'
    const a = chat.sendMessage({ text: 'a' })
    await chat.selectConversation('session_b')
    const b = chat.sendMessage({ text: 'b' })
    emitEvent(getPendingStream(0), {
      type: 'TEXT_MESSAGE_START',
      messageId: 'ma',
      role: 'assistant',
    })
    emitEvent(getPendingStream(0), { type: 'TEXT_MESSAGE_CONTENT', messageId: 'ma', delta: 'A1' })
    await chat.selectConversation('session_a')
    emitEvent(getPendingStream(1), {
      type: 'TEXT_MESSAGE_START',
      messageId: 'mb',
      role: 'assistant',
    })
    emitEvent(getPendingStream(1), { type: 'TEXT_MESSAGE_CONTENT', messageId: 'mb', delta: 'B1' })
    emitEvent(getPendingStream(0), { type: 'TEXT_MESSAGE_CONTENT', messageId: 'ma', delta: 'A2' })
    const reply = (id: string) =>
      chat.messages.value[id]?.find((m) => m.role === 'assistant')?.content
    expect(reply('session_a')).toBe('A1A2')
    expect(reply('session_b')).toBe('B1')
    for (const stream of pendingStreams) {
      stream.callbacks.onDone?.()
      stream.resolve()
    }
    await Promise.allSettled([a, b])
  })

  it('a reload follows again the running entries this tab followed', async () => {
    const { streamSessionEvents, fetchSessionMessages } =
      await import('@/features/chat/api/chatApi')
    const run = (session: string) => ({
      run_id: `run-${session}`,
      session_id: session,
      status: 'running' as const,
      final_message_id: 0,
    })
    const branch = (session: string, running: boolean) => ({
      session_id: session,
      tree_id: 'tree_side',
      title: 'Side',
      last_message: '',
      pinned: false,
      updated_at: new Date(2000).toISOString(),
      running,
      has_unread: false,
      unread_runs: [],
      ...(running ? { active_run: run(session), latest_run: run(session) } : {}),
    })
    sessionStorage.setItem(
      'eino_flow_ui:v1:followed_entries:anonymous',
      JSON.stringify(['session_a', 'session_b', 'session_done'])
    )
    vi.mocked(fetchSessionMessages).mockResolvedValue({ messages: [] })
    const followed: string[] = []
    vi.mocked(streamSessionEvents).mockImplementation(async (id) => {
      followed.push(id)
      return new Promise<void>(() => {})
    })
    const chat = useChat()
    chat.activeConversationId.value = 'session_a'
    useChatStore().applyActivityPage(
      {
        tree_side: {
          version: 1,
          branches: [
            branch('session_a', true),
            branch('session_b', true),
            branch('session_done', false),
          ],
        },
      },
      { isHead: true }
    )
    // The open entry resumes when it is opened; the others are followed again now.
    await vi.waitFor(() => expect(followed).toEqual(['session_b']))
    // A background entry's history load does not show as loading the open one.
    expect(chat.isLoadingMessages.value).toBe(false)
  })
})

// A failed run that stopped on its channels keeps its stopped line, and the
// buttons with it, wherever the history is read again: a reload, a cold start,
// another device. The activity feed's run carries the stop.
describe('a stopped run read back from history', () => {
  const ID = 'session_stop'
  const STOP = {
    kind: 'channel_failed' as const,
    channel: 'A',
    provider_id: 'pa',
    error: '该渠道余额已用完',
    at: '2026-10-02T00:00:05Z',
  }
  const ts = '2026-10-02T00:00:00Z'
  const userRow = nativeRow({
    no: 1,
    branch_id: ID,
    client_id: 'u1',
    role: 'user',
    text: '你好',
    created_at: ts,
  })
  const toolRow = nativeRow({
    no: 2,
    branch_id: ID,
    id: 'a1',
    role: 'assistant',
    origin: { model: 'gpt-x' },
    created_at: ts,
    parts: [{ t: 'tool_call', call: 'c1', name: 'Bash', args: '{}' }],
  })
  const doneRow = nativeRow({
    no: 3,
    branch_id: ID,
    id: 'a2',
    role: 'assistant',
    text: '完整回答',
    created_at: ts,
  })

  beforeEach(() => {
    setActivePinia(createPinia())
    vi.spyOn(console, 'error').mockImplementation(() => {})
  })
  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
  })

  const load = async (
    rows: NativeMessageRow[],
    run: Record<string, unknown>,
    shown?: (chat: ReturnType<typeof useChat>) => void
  ) => {
    const { fetchSessionMessages } = await import('@/features/chat/api/chatApi')
    vi.mocked(fetchSessionMessages).mockResolvedValue({ messages: rows })
    const chat = useChat()
    chat.conversations.value.push({
      id: ID,
      sessionId: ID,
      title: 'Stop',
      updatedAt: 0,
      unreadCount: 0,
    })
    shown?.(chat)
    useChatStore().activities[ID] = {
      version: 1,
      running: false,
      has_unread: false,
      unread_runs: [],
      latest_run: {
        run_id: 'run_stop',
        session_id: ID,
        status: 'failed',
        final_message_id: 1,
        ...run,
      } as never,
    }
    await chat.loadSessionMessages(ID, { force: true })
    return { chat, list: () => chat.messages.value[ID] ?? [] }
  }

  it('nothing of the run stored: a reply row of its own holds the stopped line', async () => {
    const { list } = await load([userRow], { stop: STOP })
    expect(list().map((m) => m.role)).toEqual(['user', 'assistant'])
    expect(list()[1]).toMatchObject({
      status: 'error',
      errorText: '该渠道余额已用完',
      runError: { sessionId: ID, settled: true },
      trouble: {
        state: 'stopped',
        stop: 'channel_failed',
        channel: 'A',
        channelId: 'pa',
        attempts: [{ at: Date.parse(STOP.at), channel: 'A', error: '该渠道余额已用完' }],
      },
    })
  })

  it('the run stored a tool round: the line goes under the branch’s last reply', async () => {
    const { list } = await load([userRow, toolRow], { stop: STOP, final_message_id: 2 })
    expect(list()).toHaveLength(2)
    expect(list()[1]!.trouble).toMatchObject({ state: 'stopped', stop: 'channel_failed' })
  })

  it('kept through the next reload, once', async () => {
    const { chat, list } = await load([userRow], { stop: STOP })
    await chat.loadSessionMessages(ID, { force: true })
    expect(list().map((m) => m.role)).toEqual(['user', 'assistant'])
    expect(list().filter((m) => m.trouble)).toHaveLength(1)
  })

  it.each([
    ['the run did not fail', { status: 'succeeded', stop: STOP }],
    ['the run named no stop', { stop: undefined }],
    ['a stop of an unknown kind', { stop: { ...STOP, kind: 'other' } }],
    ['another branch’s run', { stop: STOP, session_id: 'session_other' }],
    ['the branch went on past where the run ended', { stop: STOP, final_message_id: 1 }],
  ])('no line when %s', async (_, run) => {
    const { list } = await load([userRow, toolRow], run)
    expect(list().some((m) => m.trouble)).toBe(false)
  })

  it('no line when the branch ends in a complete reply', async () => {
    const { list } = await load([userRow, doneRow], { stop: STOP, final_message_id: 3 })
    expect(list().some((m) => m.trouble)).toBe(false)
  })

  it('a stopped line the page already holds for the run stays as it is', async () => {
    const live = {
      state: 'stopped' as const,
      channel: 'A',
      attempts: [
        { at: 1, channel: 'A', error: '错误 1' },
        { at: 2, channel: 'A', error: '错误 2' },
      ],
    }
    const { list } = await load([userRow, toolRow], { stop: STOP, final_message_id: 2 }, (chat) => {
      chat.messages.value[ID] = [
        {
          id: 'u1',
          conversationId: ID,
          role: 'user',
          content: '你好',
          timestamp: 0,
          status: 'sent',
        },
        {
          id: 'a1:tc:c1',
          conversationId: ID,
          role: 'assistant',
          content: '',
          timestamp: 0,
          status: 'sent',
          tool_calls: [{ id: 'c1', name: 'Bash', status: 'done' }],
          trouble: live,
        },
      ]
    })
    expect(list()[1]!.trouble).toEqual(live)
  })

  it('a line still retrying when the run is read back becomes the stop', async () => {
    const { list } = await load([userRow, toolRow], { stop: STOP, final_message_id: 2 }, (chat) => {
      chat.messages.value[ID] = [
        {
          id: 'u1',
          conversationId: ID,
          role: 'user',
          content: '你好',
          timestamp: 0,
          status: 'sent',
        },
        {
          id: 'a1:tc:c1',
          conversationId: ID,
          role: 'assistant',
          content: '',
          timestamp: 0,
          status: 'sent',
          tool_calls: [{ id: 'c1', name: 'Bash', status: 'done' }],
          trouble: { state: 'retrying', channel: 'A', attempts: [] },
        },
      ]
    })
    expect(list()[1]!.trouble).toMatchObject({ state: 'stopped', stop: 'channel_failed' })
  })

  // A user stop during a retry wait before anything showed: the row holds only
  // the stopped line, and is never stored.
  it('a stopped line on a reply that put out nothing survives the reload after the stop', async () => {
    const { list } = await load([userRow], { status: 'cancelled' }, (chat) => {
      chat.messages.value[ID] = [
        {
          id: 'u1',
          conversationId: ID,
          role: 'user',
          content: '你好',
          timestamp: 0,
          status: 'sent',
        },
        {
          id: 'stream-1',
          conversationId: ID,
          role: 'assistant',
          content: '',
          timestamp: 0,
          status: 'sent',
          incomplete: true,
          trouble: {
            state: 'stopped',
            channel: 'A',
            attempts: [{ at: 1, channel: 'A', error: 'x' }],
          },
        },
      ]
    })
    expect(list().map((m) => m.id)).toEqual(['u1', 'stream-1'])
    expect(list()[1]!.trouble!.state).toBe('stopped')
  })

  it('a reply with nothing and no line is not kept', async () => {
    const { list } = await load([userRow], { status: 'cancelled' }, (chat) => {
      chat.messages.value[ID] = [
        {
          id: 'u1',
          conversationId: ID,
          role: 'user',
          content: '你好',
          timestamp: 0,
          status: 'sent',
        },
        {
          id: 'stream-1',
          conversationId: ID,
          role: 'assistant',
          content: '',
          timestamp: 0,
          status: 'sent',
        },
      ]
    })
    expect(list().map((m) => m.id)).toEqual(['u1'])
  })
})
