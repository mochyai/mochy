import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { profile2 } from '@/features/chat/__tests__/profile2'
import { createPinia, setActivePinia } from 'pinia'
import { toRaw, watch } from 'vue'
import { useChat } from '@/features/chat/composables/useChat'
import { extractConversationAvatars } from '@/features/chat/utils/responders'
import { ApiClientError } from '@/shared/api/errors'
import type { WireEvent } from '@/shared/types'
import type { SessionMessagesResponse } from '@/features/chat/wire'
import type { StreamChatCallbacks } from '@/features/chat/api/chatApi'
import type { Message } from '@/features/chat/types'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { nativeRow, nativeToolResultRow } from '@/features/chat/__tests__/nativeRowFixture'

vi.mock('@/features/chat/api/chatApi', () => ({
  streamChatMessage: vi.fn(),
  streamSessionEvents: vi.fn(),
  cancelRunAdmission: vi.fn(async () => {}),
  fetchSessions: vi.fn(async () => ({ sessions: [] })),
  fetchSessionMessages: vi.fn(),
  queueMessage: vi.fn(),
  withdrawQueuedMessage: vi.fn(),
}))

const api = await import('@/features/chat/api/chatApi')
const streamChat = vi.mocked(api.streamChatMessage)
const streamSession = vi.mocked(api.streamSessionEvents)
const fetchMessages = vi.mocked(api.fetchSessionMessages)

const THREAD = 'session_reconnect'

// One server run: every event carries its native opaque cursor ("gen.seq").
// Round 1 = seqs 1..8 (text, tool call streamed over two arg events, END);
// round 2 starts at 9 (tool result, then the final text).
type Tagged = [WireEvent, string]
const LOG: Tagged[] = [
  [{ type: 'TEXT_MESSAGE_START', messageId: 'msg_a', role: 'assistant' }, '1.1'],
  [{ type: 'TEXT_MESSAGE_CONTENT', messageId: 'msg_a', delta: 'Hel' }, '1.2'],
  [{ type: 'TEXT_MESSAGE_CONTENT', messageId: 'msg_a', delta: 'lo' }, '1.3'],
  [{ type: 'TEXT_MESSAGE_END', messageId: 'msg_a' }, '1.4'],
  [{ type: 'TOOL_CALL_START', toolCallId: 'tc1', toolCallName: 'search' }, '1.5'],
  [{ type: 'TOOL_CALL_ARGS', toolCallId: 'tc1', delta: '{"q":' }, '1.6'],
  [{ type: 'TOOL_CALL_ARGS', toolCallId: 'tc1', delta: '"x"}' }, '1.7'],
  [{ type: 'TOOL_CALL_END', toolCallId: 'tc1' }, '1.8'],
  [{ type: 'TOOL_CALL_RESULT', toolCallId: 'tc1', content: 'found' }, '1.9'],
  [{ type: 'TEXT_MESSAGE_START', messageId: 'msg_b', role: 'assistant' }, '1.10'],
  [{ type: 'TEXT_MESSAGE_CONTENT', messageId: 'msg_b', delta: 'Done' }, '1.11'],
]
const ROUND2_START = 9
const cursorOf = (seq: number) => (seq > 0 ? `1.${seq}` : '0.0')
const seqOf = (cursor: string) => Number(cursor.split('.')[1] ?? 0)
const RUN_STARTED: WireEvent = { type: 'RUN_STARTED', threadId: THREAD, runId: 'run_1' }
const RUN_FINISHED: WireEvent = { type: 'RUN_FINISHED', threadId: THREAD, runId: 'run_1' }

const netDown = () => new ApiClientError({ kind: 'network', message: 'net down', retryable: true })
const aborted = () => new ApiClientError({ kind: 'abort', message: 'aborted', retryable: false })
// The run finished during the outage and left the server's registry.
const runGone = () =>
  new ApiClientError({ kind: 'http', status: 404, message: 'run not found', retryable: false })

/** POST /branches/:id/messages delivers RUN_STARTED + the first `cut` log events, then drops. */
const postDropsAfter = (cut: number, onDrop?: () => void) =>
  streamChat.mockImplementationOnce(async (_req, cbs: StreamChatCallbacks) => {
    profile2(cbs)(RUN_STARTED)
    for (const [e, id] of LOG.slice(0, cut)) profile2(cbs)(e, id)
    cbs.onError?.('net down')
    onDrop?.()
    throw netDown()
  })

interface ServerOpts {
  base?: number // oldest retained seq (earlier chunks were evicted; cursor before base -> lost)
  live?: number // last buffered seq when the resume began (inclusive, RUN_STARTED.liveCursor)
  omitLive?: boolean // omit liveCursor even without eviction (fresh/no-backlog edge)
  dropAfter?: number // drop the connection after this many content events
  idle?: boolean // nothing live follows the backlog: the run stays open until aborted
  onOpen?: () => void
  onEvent?: (id: string) => void // after each content event is applied
  onReplayEnd?: () => void // after the replay_end marker is applied
}

const REPLAY_END: WireEvent = { type: 'CUSTOM', name: 'replay_end' }

/** GET /branches/:id/events following the native run/sse resume contract. */
const serverResume = (opts: ServerOpts = {}) =>
  streamSession.mockImplementationOnce(async (_id, cbs, signal, from) => {
    const base = opts.base ?? 1
    const isRound = from === 'round'
    const reqSeq = isRound ? ROUND2_START - 1 : from ? seqOf(from) : 0
    const showFrom = isRound ? ROUND2_START : reqSeq + 1
    const lost = !isRound && !!from && showFrom < base
    const resumeCursor = isRound ? cursorOf(ROUND2_START - 1) : (from ?? '0.0')
    cbs.onOpen?.()
    opts.onOpen?.()
    if (lost) {
      // Native run/sse signals an evicted/lost cursor by omitting liveCursor and aborting.
      profile2(cbs)({ ...RUN_STARTED, resumeCursor })
      cbs.onDone?.()
      return
    }
    const liveSeq = opts.live ?? Math.max(showFrom - 1, 0)
    const liveCursor = opts.omitLive ? undefined : cursorOf(liveSeq)
    profile2(cbs)({
      ...RUN_STARTED,
      resumeCursor,
      ...(liveCursor !== undefined ? { liveCursor } : {}),
    })
    if (signal?.aborted) throw aborted()
    // Sent once every chunk up to liveSeq has been written (no id: it is no chunk).
    let backlog = liveCursor !== undefined && liveCursor !== resumeCursor
    const endBacklog = (appliedSeq: number) => {
      if (!backlog || appliedSeq < liveSeq) return
      backlog = false
      profile2(cbs)(REPLAY_END)
      opts.onReplayEnd?.()
    }
    endBacklog(showFrom - 1)
    let sent = 0
    for (const [e, id] of LOG) {
      const seq = seqOf(id)
      if (seq < showFrom) continue
      if (opts.idle && seq > liveSeq) break
      if (sent++ === opts.dropAfter) throw netDown()
      profile2(cbs)(e, id)
      opts.onEvent?.(id)
      endBacklog(seq)
    }
    endBacklog(seqOf(LOG.at(-1)![1]))
    if (opts.idle) {
      await new Promise((_, reject) => signal?.addEventListener('abort', () => reject(aborted())))
    }
    profile2(cbs)(RUN_FINISHED)
    cbs.onDone?.()
  })

/** What the user sees, minus volatile ids/timestamps. */
const view = (list: Message[]) =>
  list.map((m) => ({
    role: m.role,
    content: m.content,
    status: m.status,
    retryInfo: m.retryInfo,
    tools: m.tool_calls?.map((tc) => ({ id: tc.id, args: tc.args, result: tc.result })),
  }))

const setup = () => {
  const chat = useChat()
  chat.conversations.value.unshift({
    id: THREAD,
    sessionId: 'sess_reconnect',
    title: 'Reconnect',
    updatedAt: Date.now(),
    unreadCount: 0,
  })
  chat.messages.value[THREAD] = []
  chat.activeConversationId.value = THREAD
  return chat
}

// The authoritative end-of-run DB refresh is out of scope here; failing it keeps the
// streamed list on screen (and exercises the "failed refresh never blanks" rule).
const dbUnavailable = () => fetchMessages.mockRejectedValue(new Error('db down'))

describe('useChat 断线重连：从游标精确续接', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    streamChat.mockReset()
    streamSession.mockReset()
    vi.mocked(api.cancelRunAdmission).mockReset().mockResolvedValue(undefined)
    fetchMessages.mockReset()
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.useRealTimers()
    localStorage.clear()
  })

  const runUninterrupted = async () => {
    streamChat.mockImplementationOnce(async (_req, cbs: StreamChatCallbacks) => {
      profile2(cbs)(RUN_STARTED)
      for (const [e, id] of LOG) profile2(cbs)(e, id)
      profile2(cbs)(RUN_FINISHED)
      cbs.onDone?.()
    })
    dbUnavailable()
    const chat = setup()
    await chat.sendMessage({ text: 'q' })
    return view(chat.messages.value[THREAD]!)
  }

  it('continue admission waits visibly and clears waiting on RUN_STARTED', async () => {
    const chat = setup()
    const store = useChatStore()
    streamChat.mockImplementationOnce(async (_request, callbacks) => {
      callbacks.onRetry?.()
      expect(store.runTiming(THREAD)?.reconnecting).toBe(true)
      profile2(callbacks)(RUN_STARTED)
      expect(store.runTiming(THREAD)?.reconnecting).toBeFalsy()
      profile2(callbacks)(RUN_FINISHED)
      callbacks.onDone?.()
    })
    dbUnavailable()
    await chat.continueRun(THREAD, { kind: 'temporary', chat: false, model: 'model-1' })
    expect(chat.isStreaming.value).toBe(false)
  })

  it('stopping an unconfirmed continue waits for the exact run cancellation receipt', async () => {
    const chat = setup()
    let confirm = () => {}
    let retry = () => {}
    vi.mocked(api.cancelRunAdmission).mockImplementationOnce(
      (_runId, onRetry) =>
        new Promise<void>((resolve) => {
          confirm = resolve
          retry = () => onRetry?.()
        })
    )
    let signal: AbortSignal | undefined
    streamChat.mockImplementationOnce(async (_request, callbacks, abortSignal) => {
      signal = abortSignal
      callbacks.onRetry?.()
      await new Promise<void>((_resolve, reject) => {
        abortSignal?.addEventListener('abort', () => reject(aborted()), { once: true })
      })
    })
    dbUnavailable()
    const store = useChatStore()
    const waiting = chat.continueRun(THREAD, { kind: 'temporary', chat: false, model: 'model-1' })
    expect(store.runTiming(THREAD)?.reconnecting).toBe(true)
    chat.stopStreaming(THREAD)
    expect(signal?.aborted).toBe(true)
    expect(api.cancelRunAdmission).toHaveBeenCalledWith(
      streamChat.mock.calls[0]![0].runId,
      expect.any(Function)
    )
    expect(chat.isStreaming.value).toBe(true)
    // Stopping at once; held up by an outage only once the receipt is retried.
    expect(store.runTiming(THREAD)).toMatchObject({ stopping: true })
    expect(store.runTiming(THREAD)?.reconnecting).toBeFalsy()
    retry()
    expect(store.runTiming(THREAD)?.reconnecting).toBe(true)
    chat.stopStreaming(THREAD)
    expect(api.cancelRunAdmission).toHaveBeenCalledTimes(1)
    confirm()
    await waiting
    expect(chat.isStreaming.value).toBe(false)
    // The receipt arrived: nothing waits for the stop any more (the banner leaves).
    expect(store.runTiming(THREAD)?.stopping).toBeUndefined()
    expect(streamSession).not.toHaveBeenCalled()
  })

  it('a delayed cancellation receipt never closes the newer stream on the entry', async () => {
    const chat = setup()
    let confirm = () => {}
    let finish = () => {}
    vi.mocked(api.cancelRunAdmission).mockImplementationOnce(
      () =>
        new Promise<void>((resolve) => {
          confirm = resolve
        })
    )
    streamChat
      .mockImplementationOnce(async (_request, _callbacks, signal) => {
        await new Promise<void>((_resolve, reject) => {
          signal?.addEventListener('abort', () => reject(aborted()), { once: true })
        })
      })
      .mockImplementationOnce(async (_request, callbacks) => {
        profile2(callbacks)(RUN_STARTED)
        await new Promise<void>((resolve) => {
          finish = resolve
        })
        profile2(callbacks)(RUN_FINISHED)
        callbacks.onDone?.()
      })
    dbUnavailable()
    const original = chat.continueRun(THREAD, { kind: 'temporary', chat: false, model: 'model-1' })
    chat.stopStreaming(THREAD)
    const replacement = chat.continueRun(THREAD, {
      kind: 'temporary',
      chat: false,
      model: 'model-1',
    })
    confirm()
    await original
    expect(chat.isStreaming.value).toBe(true)
    expect(useChatStore().runTiming(THREAD)?.finishedAt).toBeUndefined()
    finish()
    await replacement
  })

  it('a rejected cancellation reports uncertainty instead of claiming stopped', async () => {
    const chat = setup()
    vi.mocked(api.cancelRunAdmission).mockRejectedValueOnce(
      new ApiClientError({ kind: 'http', status: 409, message: 'conflict' })
    )
    streamChat.mockImplementationOnce(async (_request, _callbacks, signal) => {
      await new Promise<void>((_resolve, reject) => {
        signal?.addEventListener('abort', () => reject(aborted()), { once: true })
      })
    })
    const waiting = chat.continueRun(THREAD, { kind: 'temporary', chat: false, model: 'model-1' })
    chat.stopStreaming(THREAD)
    await waiting
    expect(chat.messages.value[THREAD]!.at(-1)?.errorText).toContain('停止尚未确认')
    expect(streamSession).not.toHaveBeenCalled()
  })

  it('页面重开续流保留默认 agent 的模型图标，等待和后续回复使用同一模型', async () => {
    const chat = setup()
    delete chat.messages.value[THREAD]
    fetchMessages
      .mockResolvedValueOnce({
        messages: [
          nativeRow({ no: 1, branch_id: THREAD, role: 'user', text: 'q' }),
          nativeRow({
            no: 2,
            branch_id: THREAD,
            role: 'assistant',
            text: '上一轮回复',
            origin: { mode: 'agent', model: 'old-model' },
          }),
        ],
      })
      .mockRejectedValue(new Error('db down'))
    let finish = () => {}
    streamSession.mockImplementationOnce(async (_id, cbs) => {
      cbs.onOpen?.()
      profile2(cbs)({ ...RUN_STARTED, mode: 'agent', model: 'gpt-4o' })
      await new Promise<void>((resolve) => (finish = resolve))
      profile2(cbs)({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm2', delta: '任务完成' })
      profile2(cbs)(RUN_FINISHED)
      cbs.onDone?.()
    })

    await chat.selectConversation(THREAD)
    await vi.waitFor(() => expect(chat.isStreaming.value).toBe(true))
    const list = chat.messages.value[THREAD]!
    expect(list.at(-1)).toMatchObject({ mode: 'agent', model: 'gpt-4o', status: 'streaming' })
    expect(extractConversationAvatars(list)).toEqual([
      { type: 'agent', id: 'mode:agent:old-model', modelId: 'old-model' },
      { type: 'agent', id: 'mode:agent:gpt-4o', modelId: 'gpt-4o' },
    ])
    finish()
    await vi.waitFor(() => expect(chat.isStreaming.value).toBe(false))
    expect(list.at(-1)).toMatchObject({ content: '任务完成', mode: 'agent', model: 'gpt-4o' })
  })

  it('新发送采用服务端开始时间，断线重连后保持不变', async () => {
    const startedAt = new Date(Date.now() - 75000).toISOString()
    const chat = setup()
    const store = useChatStore()
    streamChat.mockImplementationOnce(async (_req, cbs) => {
      profile2(cbs)({ ...RUN_STARTED, startedAt })
      expect(store.runTiming(THREAD)?.startedAt).toBe(Date.parse(startedAt))
      throw netDown()
    })
    serverResume()
    dbUnavailable()

    await chat.sendMessage({ text: 'q' })

    expect(streamSession).toHaveBeenCalledTimes(1)
    expect(store.runTiming(THREAD)?.startedAt).toBe(Date.parse(startedAt))
  })

  it.each(Array.from({ length: LOG.length + 1 }, (_, cut) => cut))(
    '在第 %i 个事件后断线：续接结果与未断线完全一致，已显示的消息不被清空或重建',
    async (cut) => {
      const expected = await runUninterrupted()
      setActivePinia(createPinia())

      let atDrop: Message[] = []
      let listAtReopen: Message[] = []
      const chat = setup()
      postDropsAfter(cut, () => {
        atDrop = [...chat.messages.value[THREAD]!]
      })
      serverResume({
        onOpen: () => {
          listAtReopen = [...chat.messages.value[THREAD]!]
        },
      })
      dbUnavailable()

      await chat.sendMessage({ text: 'q' })

      // Requested the last applied opaque cursor (undefined when nothing was applied yet).
      const lastId = cut > 0 ? LOG[cut - 1]![1] : undefined
      expect(streamSession).toHaveBeenCalledTimes(1)
      expect(streamSession.mock.calls[0]![3]).toBe(lastId)

      // Nothing cleared on reconnect: every bubble present at the drop is the same object.
      expect(listAtReopen).toHaveLength(atDrop.length)
      atDrop.forEach((m, i) => expect(listAtReopen[i]).toBe(m))
      expect(chat.messages.value[THREAD]!.some((m) => m.id.startsWith('replay-'))).toBe(false)

      // Nothing replayed, nothing lost.
      expect(view(chat.messages.value[THREAD]!)).toEqual(expected)
    }
  )

  // A branch runs one run after another (an inbox wake follows the run that ended).
  // A reconnect that reaches another run means the followed one ended during the
  // outage: the screen settles from the DB and shows nothing of the other run's stream.
  it('续接到同一条枝上的下一个 run：视为原 run 已结束，从 DB 收敛，不串流', async () => {
    const chat = setup()
    postDropsAfter(2)
    streamSession.mockImplementationOnce(async (_id, cbs) => {
      cbs.onOpen?.()
      profile2(cbs)({
        ...RUN_STARTED,
        runId: 'run_next',
        resumeCursor: '1.0',
        liveCursor: '1.0',
      })
      profile2(cbs)({ type: 'TEXT_MESSAGE_START', messageId: 'msg_next', role: 'assistant' }, '1.1')
      profile2(cbs)({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'msg_next', delta: 'other' }, '1.2')
      profile2(cbs)({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'msg_next', delta: 'other' }, '1.3')
      cbs.onDone?.()
    })
    fetchMessages.mockResolvedValue({
      messages: [
        nativeRow({
          no: 1,
          branch_id: THREAD,
          role: 'user',
          text: 'q',
          created_at: '2025-01-01T00:00:00Z',
        }),
        nativeRow({
          no: 2,
          branch_id: THREAD,
          role: 'assistant',
          text: 'Hello, settled',
          created_at: '2025-01-01T00:00:01Z',
        }),
      ],
    })

    // Never on screen, not even before the DB settles the list.
    let leaked = false
    const stop = watch(
      () => chat.messages.value[THREAD]?.some((m) => m.content.includes('other')),
      (seen) => (leaked ||= !!seen),
      { flush: 'sync', deep: true }
    )

    await chat.sendMessage({ text: 'q' })
    stop()

    const shown = chat.messages.value[THREAD]!
    expect(leaked).toBe(false)
    expect(shown.map((m) => m.content)).toEqual(['q', 'Hello, settled'])
    expect(chat.isConversationStreaming(THREAD)).toBe(false)
  })

  it('正常结束和断网期间结束的 DB 同步均保留正文、工具对象与稳定 ID', async () => {
    for (const disconnected of [false, true]) {
      setActivePinia(createPinia())
      const chat = setup()
      let rows: Message[] = []
      let tool: Message['tool_calls']
      fetchMessages.mockResolvedValue({
        messages: [
          nativeRow({
            no: 2,
            branch_id: THREAD,
            id: 'msg_a',
            role: 'assistant',
            parts: [
              { t: 'text', text: 'Hello' },
              { t: 'tool_call', call: 'tc1', name: 'search', args: '{"q":"x"}' },
            ],
          }),
          nativeToolResultRow('tc1', 'found', { no: 3, branch_id: THREAD }),
          nativeRow({ no: 4, branch_id: THREAD, id: 'msg_b', role: 'assistant', text: 'Done' }),
        ],
      })
      streamChat.mockImplementationOnce(async (_req, cbs) => {
        profile2(cbs)(RUN_STARTED)
        for (const [original, id] of LOG) {
          const event =
            original.type === 'TOOL_CALL_START'
              ? { ...original, parentMessageId: 'msg_a' }
              : original
          profile2(cbs)(event, id)
        }
        rows = chat.messages.value[THREAD]!.filter((m) => m.role === 'assistant')
        tool = rows.find((m) => m.tool_calls)?.tool_calls
        if (disconnected) {
          cbs.onError?.('net down')
          throw netDown()
        }
        profile2(cbs)(RUN_FINISHED)
      })
      if (disconnected) streamSession.mockRejectedValueOnce(runGone())
      await chat.sendMessage({ text: 'q' })
      const loaded = chat.messages.value[THREAD]!.filter((m) => m.role === 'assistant')
      expect(loaded).toHaveLength(rows.length)
      rows.forEach((row, i) => expect(loaded[i]).toBe(row))
      expect(loaded.find((m) => m.tool_calls)?.tool_calls?.[0]).toBe(tool?.[0])
      expect(loaded.every((m) => !m.retryInfo)).toBe(true)
      expect(loaded[0]?.dbId).toBe(2)
    }
  })

  it('重试撤回前后断线，刷新仍保留同一份半截输出和工具对象', async () => {
    for (const preservedBeforeDisconnect of [false, true]) {
      setActivePinia(createPinia())
      const chat = setup()
      let rows: Message[] = []
      let oldTool: Message['tool_calls']
      const preserved: WireEvent = {
        type: 'CUSTOM',
        name: 'round_discard',
        value: { message_id: 'old', preserved: true },
      }
      fetchMessages.mockResolvedValue({
        messages: [
          nativeRow({
            no: 2,
            branch_id: THREAD,
            id: 'old',
            role: 'assistant',
            incomplete: true,
            superseded: true,
            parts: [
              { t: 'text', text: 'half' },
              { t: 'tool_call', call: 'call', name: 'Read', args: '{"pa' },
            ],
          }),
          nativeRow({ no: 3, branch_id: THREAD, id: 'new', role: 'assistant', text: 'fresh' }),
        ],
      })
      streamChat.mockImplementationOnce(async (_req, cbs) => {
        profile2(cbs)(RUN_STARTED)
        profile2(cbs)({ type: 'TEXT_MESSAGE_START', messageId: 'old', role: 'assistant' }, '1.1')
        profile2(cbs)({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'old', delta: 'half' }, '1.2')
        profile2(cbs)(
          {
            type: 'TOOL_CALL_START',
            toolCallId: 'call',
            toolCallName: 'Read',
            parentMessageId: 'old',
          },
          '1.3'
        )
        profile2(cbs)({ type: 'TOOL_CALL_ARGS', toolCallId: 'call', delta: '{"pa' }, '1.4')
        if (preservedBeforeDisconnect) profile2(cbs)(preserved, '1.5')
        rows = chat.messages.value[THREAD]!.filter((m) => m.sourceMessageId === 'old')
        oldTool = rows.find((m) => m.tool_calls)?.tool_calls
        throw netDown()
      })
      streamSession.mockImplementationOnce(async (_id, cbs) => {
        const cur = preservedBeforeDisconnect ? '1.5' : '1.4'
        profile2(cbs)({ ...RUN_STARTED, resumeCursor: cur, liveCursor: cur })
        if (!preservedBeforeDisconnect) profile2(cbs)(preserved, '1.5')
        profile2(cbs)({ type: 'TEXT_MESSAGE_START', messageId: 'new', role: 'assistant' }, '1.6')
        profile2(cbs)({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'new', delta: 'fresh' }, '1.7')
        profile2(cbs)(RUN_FINISHED)
      })
      await chat.sendMessage({ text: 'q' })
      const loaded = chat.messages.value[THREAD]!
      expect(loaded.filter((m) => m.sourceMessageId === 'old')).toHaveLength(2)
      rows.forEach((row, i) => expect(loaded[i]).toBe(row))
      expect(rows.every((m) => m.superseded && m.incomplete)).toBe(true)
      expect(rows.find((m) => m.tool_calls)?.tool_calls?.[0]).toBe(oldTool?.[0])
      expect(oldTool?.[0]).toMatchObject({ notExecuted: true, args: '{"pa', status: 'done' })
      expect(loaded.at(-1)?.content).toBe('fresh')
    }
  })

  // Reconnecting is the run's state: the drop can come while no message is being
  // written (here: right after a tool call ended, the tool running on the server).
  it.each([
    ['正在出字时断线', 3, true],
    ['工具在服务端运行、没有消息在写时断线', 8, false],
  ])('%s：运行显示为重连中，重连建立后即清除，不写进任何消息', async (_name, cut, writing) => {
    const chat = setup()
    const store = useChatStore()
    const assistant = () => chat.messages.value[THREAD]!.find((m) => m.role === 'assistant')
    const reconnecting = () => !!store.runTiming(THREAD)?.reconnecting
    let duringRetry: boolean | undefined
    let atReopen: boolean | undefined
    let connectedAtReopen: boolean | undefined
    postDropsAfter(cut)
    streamSession.mockImplementationOnce(async () => {
      duringRetry = reconnecting()
      throw netDown()
    })
    serverResume({
      onOpen: () => {
        atReopen = reconnecting()
        connectedAtReopen = assistant()?.streamConnected
      },
    })
    dbUnavailable()

    await chat.sendMessage({ text: 'q' })

    expect(duringRetry).toBe(true)
    expect(atReopen).toBe(false)
    // The message being written shows as connected again as soon as the stream reopens.
    if (writing) expect(connectedAtReopen).toBe(true)
    expect(reconnecting()).toBe(false)
    expect(chat.messages.value[THREAD]!.every((m) => m.retryInfo === undefined)).toBe(true)
    expect(chat.messages.value[THREAD]!.some((m) => m.content.includes('连接中断'))).toBe(false)
  })

  it('发现游标缺口后丢弃同批次已读到的事件和结束回调，先补 DB 再续接', async () => {
    const chat = setup()
    let duringResync: { leaked: boolean; streaming: boolean } | undefined
    postDropsAfter(2)
    streamSession.mockImplementationOnce(async (_id, cbs) => {
      cbs.onOpen?.()
      // resumeCursor without liveCursor signals an evicted/lost cursor -> gap.
      profile2(cbs)({ ...RUN_STARTED, resumeCursor: '1.2' })
      // Aborting fetch cannot retract callbacks already queued from its last read.
      profile2(cbs)(
        { type: 'TEXT_MESSAGE_START', messageId: 'msg_future', role: 'assistant' },
        '1.12'
      )
      profile2(cbs)(
        {
          type: 'TEXT_MESSAGE_CONTENT',
          messageId: 'msg_future',
          delta: 'must not appear before DB resync',
        },
        '1.13'
      )
      cbs.onDone?.()
    })
    serverResume()
    fetchMessages
      .mockImplementationOnce(async () => {
        duringResync = {
          leaked: !!chat.messages.value[THREAD]?.some((m) => m.id === 'msg_future'),
          streaming: chat.isStreaming.value,
        }
        return {
          messages: [
            nativeRow({ no: 2, branch_id: THREAD, id: 'msg_a', role: 'assistant', text: 'Hello' }),
          ],
        }
      })
      .mockRejectedValue(new Error('end refresh unavailable'))
    await chat.sendMessage({ text: 'q' })
    expect(chat.messages.value[THREAD]?.some((m) => m.content.includes('must not appear'))).toBe(
      false
    )
    expect(chat.messages.value[THREAD]?.find((m) => m.id === 'msg_b')?.content).toBe('Done')
    expect(streamSession.mock.calls[1]?.[3]).toBe('round')
    expect(duringResync).toEqual({ leaked: false, streaming: true })
  })

  it('服务端已不再保留游标所在 chunk（gap）：先以 DB 就地收敛已落库轮次，再从进行中轮次起点续接', async () => {
    postDropsAfter(2) // cursor at 1.2, but the server only retains from 1.9 on
    const chat = setup()
    serverResume({ base: ROUND2_START }) // lost cursor -> gap
    serverResume() // from=round
    // The resync is the run catching up, not a history load: its new rows enter as
    // the run's (with the replay batch), so the view never treats them as hydration.
    let loadingDuringResync: boolean | undefined
    const gapHistory: SessionMessagesResponse = {
      messages: [
        nativeRow({
          no: 1,
          branch_id: THREAD,
          role: 'user',
          text: 'q',
          created_at: '2025-01-01T00:00:00Z',
        }),
        nativeRow({
          no: 2,
          branch_id: THREAD,
          role: 'assistant',
          created_at: '2025-01-01T00:00:01Z',
          parts: [
            { t: 'text', text: 'Hello' },
            { t: 'tool_call', call: 'tc1', name: 'search', args: '{"q":"x"}' },
          ],
        }),
        nativeToolResultRow('tc1', 'found', {
          no: 3,
          branch_id: THREAD,
          created_at: '2025-01-01T00:00:02Z',
        }),
      ],
    }
    fetchMessages
      .mockImplementationOnce(async () => {
        loadingDuringResync = chat.isLoadingMessages.value
        return gapHistory
      })
      .mockRejectedValue(new Error('db down'))

    await chat.sendMessage({ text: 'q' })

    expect(loadingDuringResync).toBe(false)
    expect(streamSession.mock.calls.map((c) => c[3])).toEqual(['1.2', 'round'])
    expect(view(chat.messages.value[THREAD]!)).toEqual([
      expect.objectContaining({ role: 'user', content: 'q' }),
      expect.objectContaining({ role: 'assistant', content: 'Hello' }),
      expect.objectContaining({
        tools: [{ id: 'tc1', args: '{"q":"x"}', result: 'found' }],
      }),
      expect.objectContaining({ role: 'assistant', content: 'Done', status: 'sent' }),
    ])
  })

  it('续接中途再次断线：从新游标继续，有进展后退避重新计时', async () => {
    vi.useFakeTimers()
    postDropsAfter(1)
    const chat = setup()
    streamSession
      .mockRejectedValueOnce(netDown()) // failure 1
      .mockRejectedValueOnce(netDown()) // failure 2
    serverResume({ dropAfter: 2 }) // progress (1.2, 1.3), then drop → backoff restarts
    streamSession.mockRejectedValueOnce(netDown()) // failure 1 of the new outage
    serverResume() // succeeds
    dbUnavailable()

    const sending = chat.sendMessage({ text: 'q' })
    await vi.advanceTimersByTimeAsync(5000)
    await sending

    const froms = streamSession.mock.calls.map((c) => c[3])
    // The third attempt applied "Hel" (1.2) and "lo" (1.3) before dropping.
    expect(froms).toEqual(['1.1', '1.1', '1.1', '1.3', '1.3'])
    expect(view(chat.messages.value[THREAD]!)).toEqual(
      await (async () => {
        vi.useRealTimers()
        setActivePinia(createPinia())
        return runUninterrupted()
      })()
    )
  })

  it('网络持续中断：一直重连（退避封顶 4s），提示与已显示内容保持，恢复后精确续接', async () => {
    const expected = await runUninterrupted()
    setActivePinia(createPinia())
    vi.useFakeTimers()
    postDropsAfter(3)
    const chat = setup()
    streamSession.mockRejectedValue(netDown())
    dbUnavailable()

    const sending = chat.sendMessage({ text: 'q' })
    await vi.advanceTimersByTimeAsync(30_000)
    const before = streamSession.mock.calls.length
    await vi.advanceTimersByTimeAsync(20_000)
    // Never gives up on a live run; the capped backoff retries every 4s.
    expect(streamSession.mock.calls.length - before).toBe(5)
    const shown = chat.messages.value[THREAD]!
    expect(shown.find((m) => m.role === 'assistant')?.content).toBe('Hello')
    expect(useChatStore().runTiming(THREAD)?.reconnecting).toBe(true)
    expect(shown.find((m) => m.role === 'assistant')?.streamConnected).toBe(false)

    serverResume() // network back
    await vi.advanceTimersByTimeAsync(5_000)
    await sending

    expect(streamSession.mock.calls.at(-1)![3]).toBe('1.3')
    expect(view(chat.messages.value[THREAD]!)).toEqual(expected)
  })

  it('重连上之后又断：再次显示为重连中，直到再次接上', async () => {
    const chat = setup()
    const reconnecting = () => !!useChatStore().runTiming(THREAD)?.reconnecting
    let duringSecondOutage: boolean | undefined
    let atSecondReopen: boolean | undefined
    postDropsAfter(3)
    serverResume({ dropAfter: 1 }) // reopens, then drops again
    streamSession.mockImplementationOnce(async () => {
      duringSecondOutage = reconnecting()
      throw netDown()
    })
    serverResume({ onOpen: () => (atSecondReopen = reconnecting()) })
    dbUnavailable()

    await chat.sendMessage({ text: 'q' })

    expect(duringSecondOutage).toBe(true)
    expect(atSecondReopen).toBe(false)
    expect(reconnecting()).toBe(false)
  })

  it('网络恢复（online）时立即重连，不等退避走完', async () => {
    vi.useFakeTimers()
    postDropsAfter(3)
    const chat = setup()
    streamSession.mockRejectedValue(netDown())
    dbUnavailable()

    const sending = chat.sendMessage({ text: 'q' })
    // Into the capped 4s wait.
    await vi.advanceTimersByTimeAsync(8_000)
    const before = streamSession.mock.calls.length
    serverResume()
    window.dispatchEvent(new Event('online'))
    await vi.advanceTimersByTimeAsync(50)
    expect(streamSession.mock.calls.length).toBe(before + 1)
    await vi.advanceTimersByTimeAsync(1_000)
    await sending
    expect(useChatStore().runTiming(THREAD)?.reconnecting).toBeFalsy()
  })

  it('断线期间 run 已结束（404）：立即以 DB 收敛，不做无谓的退避重试', async () => {
    vi.useFakeTimers()
    postDropsAfter(3)
    const chat = setup()
    streamSession.mockRejectedValueOnce(runGone())
    fetchMessages.mockResolvedValueOnce({
      messages: [
        nativeRow({ no: 1, branch_id: THREAD, role: 'user', text: 'q' }),
        nativeRow({ no: 2, branch_id: THREAD, role: 'assistant', text: 'Hello, full answer' }),
      ],
    })

    await chat.sendMessage({ text: 'q' }) // no timers advanced: settles without any backoff wait

    expect(streamSession).toHaveBeenCalledTimes(1)
    const list = chat.messages.value[THREAD]!
    expect(list.map((m) => [m.role, m.content])).toEqual([
      ['user', 'q'],
      ['assistant', 'Hello, full answer'],
    ])
  })

  // A drop while it retried, the run gone when the stream reconnects: the line
  // never keeps retrying on a run that ended.
  const dropsWhileRetrying = (extra: Partial<Message> = {}) =>
    streamChat.mockImplementationOnce(async (_req, cbs: StreamChatCallbacks) => {
      profile2(cbs)(RUN_STARTED)
      for (const [e, id] of LOG.slice(0, 4)) profile2(cbs)(e, id)
      profile2(cbs)({
        type: 'CUSTOM',
        name: 'run_retry',
        value: {
          reason: 'request_failed',
          attempt: 1,
          max_retries: 10,
          switchable: true,
          channel: 'A',
          provider_id: 'pa',
          error: '上游 503',
          delay_ms: 2000,
          ...extra,
        },
      })
      cbs.onError?.('net down')
      throw netDown()
    })
  const lineOf = (chat: ReturnType<typeof setup>) =>
    chat.messages.value[THREAD]!.find((m) => m.trouble)?.trouble

  it.each([
    ['finished', 'succeeded', 'recovered'],
    ['failed', 'failed', 'stopped'],
  ] as const)(
    '断线时正在重试、run 已结束（%s）：读回 DB 后不再显示重试中',
    async (_, status, state) => {
      dropsWhileRetrying()
      const chat = setup()
      useChatStore().activities[THREAD] = {
        version: 2,
        running: false,
        has_unread: false,
        unread_runs: [],
        latest_run: { run_id: 'run_1', session_id: 'sess_reconnect', status, final_message_id: 2 },
      }
      streamSession.mockRejectedValueOnce(runGone())
      fetchMessages.mockResolvedValue({
        messages: [
          nativeRow({ no: 1, branch_id: THREAD, role: 'user', text: 'q' }),
          nativeRow({ no: 2, branch_id: THREAD, id: 'msg_a', role: 'assistant', text: 'Hello' }),
        ],
      })

      await chat.sendMessage({ text: 'q' })

      expect(lineOf(chat)?.state).toBe(state)
      expect(lineOf(chat)?.nextAt).toBeUndefined()
    }
  )

  it('断线时正在重试、run 已结束且 DB 也不可用：重试行停在那里', async () => {
    dropsWhileRetrying()
    const chat = setup()
    streamSession.mockRejectedValueOnce(runGone())
    dbUnavailable()

    await chat.sendMessage({ text: 'q' })

    expect(lineOf(chat)?.state).toBe('stopped')
  })

  it('断线期间 run 已结束且 DB 也不可用：不清空已显示的会话', async () => {
    postDropsAfter(3)
    const chat = setup()
    streamSession.mockRejectedValueOnce(runGone())
    dbUnavailable()

    await chat.sendMessage({ text: 'q' })

    const list = chat.messages.value[THREAD]!
    expect(list.find((m) => m.role === 'user')?.content).toBe('q')
    expect(list.some((m) => m.role === 'assistant')).toBe(true)
  })

  it('页面加载续接在收到任何内容前断线：仍从进行中轮次起点续接，不重播 DB 已有轮次', async () => {
    const chat = setup()
    delete chat.messages.value[THREAD]
    fetchMessages
      .mockResolvedValueOnce({
        messages: [nativeRow({ no: 1, branch_id: THREAD, role: 'user', text: 'q' })],
      })
      .mockRejectedValue(new Error('db down'))
    serverResume({ dropAfter: 0 }) // RUN_STARTED only, then drop
    serverResume()

    await chat.selectConversation(THREAD)
    await vi.waitFor(() => expect(streamSession).toHaveBeenCalledTimes(2))
    await vi.waitFor(() => expect(chat.isStreaming.value).toBe(false))

    expect(streamSession.mock.calls.map((c) => c[3])).toEqual(['round', 'round'])
    const assistants = chat.messages.value[THREAD]!.filter((m) => m.role === 'assistant')
    expect(assistants.map((m) => m.content)).toEqual(['Done'])
  })

  it.each([
    ['已知空闲：不探测（探测只会得到 404）', false, 0],
    ['已知运行中：探测进行中轮次', true, 1],
    ['活动未知：照常探测', undefined, 1],
  ] as const)('页面加载打开会话，%s', async (_, running, probes) => {
    const chat = setup()
    delete chat.messages.value[THREAD]
    if (running !== undefined)
      useChatStore().activities[THREAD] = {
        version: 1,
        running,
        has_unread: false,
        unread_runs: [],
      }
    fetchMessages.mockResolvedValue({
      messages: [nativeRow({ no: 1, branch_id: THREAD, role: 'user', text: 'q' })],
    })
    streamSession.mockRejectedValue(runGone())

    await chat.selectConversation(THREAD)
    // The probe, when made, starts right after the history load: a macrotask covers it.
    await new Promise((resolve) => setTimeout(resolve, 0))

    expect(streamSession).toHaveBeenCalledTimes(probes)
    expect(chat.messages.value[THREAD]?.map((m) => m.content)).toEqual(['q'])
  })

  it('页面加载续接的流中途断线：同样从游标续接，不丢不重、不中止跟随', async () => {
    const chat = setup()
    delete chat.messages.value[THREAD]
    fetchMessages
      .mockResolvedValueOnce({
        messages: [nativeRow({ no: 1, branch_id: THREAD, role: 'user', text: 'q' })],
      })
      .mockRejectedValue(new Error('db down')) // end-of-run refresh keeps the stream view
    serverResume({ dropAfter: 2 }) // 'round' → 1.9 (result) and 1.10 (start), then drop
    serverResume()

    await chat.selectConversation(THREAD)
    await vi.waitFor(() => expect(streamSession).toHaveBeenCalledTimes(2))
    await vi.waitFor(() => expect(chat.isStreaming.value).toBe(false))

    expect(streamSession.mock.calls.map((c) => c[3])).toEqual(['round', '1.10'])
    const assistants = chat.messages.value[THREAD]!.filter((m) => m.role === 'assistant')
    expect(assistants.map((m) => [m.content, m.status, m.retryInfo])).toEqual([
      ['Done', 'sent', undefined],
    ])
  })
})

describe('loadSessionMessages 强制刷新失败', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.spyOn(console, 'error').mockImplementation(() => {})
    fetchMessages.mockReset()
  })

  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
  })

  it('保留当前列表并返回 unreachable；成功时返回 loaded', async () => {
    const chat = setup()
    const shown: Message = {
      id: 'x',
      conversationId: THREAD,
      role: 'user',
      content: '已显示',
      timestamp: 1,
      status: 'sent',
    }
    chat.messages.value[THREAD] = [shown]

    fetchMessages.mockRejectedValueOnce(new Error('db down'))
    await expect(chat.loadSessionMessages(THREAD, { force: true })).resolves.toBe('unreachable')
    expect(chat.messages.value[THREAD]!.map((m) => m.content)).toEqual(['已显示'])

    fetchMessages.mockResolvedValueOnce({ messages: [] })
    await expect(chat.loadSessionMessages(THREAD, { force: true })).resolves.toBe('loaded')
  })
})

// A resume first re-sends content that was already produced; the display holds it
// (docs/design/stream-display-sequencing.md) until the backlog is in, then shows it
// as one batch. The server marks the backlog's end with a replay_end event.
describe('useChat 本轮补发保持', () => {
  const held = () => (useChatStore().isReplayHeld(THREAD) ? THREAD : null)
  const DB_ROUND1: SessionMessagesResponse = {
    messages: [
      nativeRow({
        no: 1,
        branch_id: THREAD,
        role: 'user',
        text: 'q',
        created_at: '2025-01-01T00:00:00Z',
      }),
      nativeRow({
        no: 2,
        branch_id: THREAD,
        role: 'assistant',
        created_at: '2025-01-01T00:00:01Z',
        parts: [
          { t: 'text', text: 'Hello' },
          { t: 'tool_call', call: 'tc1', name: 'search', args: '{"q":"x"}' },
        ],
      }),
    ],
  }
  const RUNNING = {
    version: 1,
    running: true,
    has_unread: false,
    unread_runs: [],
  }

  beforeEach(() => {
    setActivePinia(createPinia())
    vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    streamChat.mockReset()
    streamSession.mockReset()
    fetchMessages.mockReset()
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.useRealTimers()
    localStorage.clear()
  })

  /** Each event id applied, paired with whether the hold was still on right after. */
  const trackHold = () => {
    const seen: { id: string; held: string | null }[] = []
    return {
      seen,
      onEvent: (id: string) => seen.push({ id, held: held() }),
    }
  }

  /** Page-load resume: history from the DB, then the in-progress round from its start. */
  const pageLoad = async (chat: ReturnType<typeof setup>) => {
    delete chat.messages.value[THREAD]
    await chat.selectConversation(THREAD)
  }

  it('新发送不保持；按游标续接同样保持补发，补发结束标记即撤销', async () => {
    const sending: (string | null)[] = []
    const chat = setup()
    const track = trackHold()
    postDropsAfter(3, () => sending.push(held()))
    // The cursor sits at 1.3; chunks 1.4..1.7 were produced during the outage.
    serverResume({ live: 7, onEvent: track.onEvent })
    dbUnavailable()

    await chat.sendMessage({ text: 'q' })

    expect(streamSession.mock.calls.map((c) => c[3])).toEqual(['1.3'])
    expect(sending).toEqual([null])
    expect(track.seen.filter((s) => seqOf(s.id) <= 7).every((s) => s.held === THREAD)).toBe(true)
    expect(track.seen.filter((s) => seqOf(s.id) > 7).every((s) => s.held === null)).toBe(true)
    expect(held()).toBeNull()
  })

  it('页面加载续接：补发期间保持，第一个实时块到达前撤销', async () => {
    const chat = setup()
    fetchMessages.mockResolvedValueOnce(DB_ROUND1).mockRejectedValue(new Error('db down'))
    const track = trackHold()
    // Backlog = 1.9 (tool result); 1.10 onwards is produced live.
    serverResume({ live: 9, onEvent: track.onEvent })

    await pageLoad(chat)
    await vi.waitFor(() => expect(streamSession).toHaveBeenCalledTimes(1))
    await vi.waitFor(() => expect(track.seen.length).toBe(3))

    expect(streamSession.mock.calls[0]?.[3]).toBe('round')
    // The backlog applies held …
    expect(track.seen[0]).toEqual({ id: '1.9', held: THREAD })
    // … and the hold is gone by the time the first live chunk has applied.
    expect(track.seen.slice(1).every((s) => s.held === null)).toBe(true)
    expect(held()).toBeNull()
  })

  it('撤销恰在补发全部应用之后、首个实时事件应用之前', async () => {
    const chat = setup()
    fetchMessages.mockResolvedValueOnce(DB_ROUND1).mockRejectedValue(new Error('db down'))
    let atRelease: Message[] | undefined
    const store = useChatStore()
    serverResume({ live: 9 })
    const stop = watch(
      () => store.isReplayHeld(THREAD),
      (hold, previous) => {
        if (previous && !hold) atRelease = structuredClone(toRaw(chat.messages.value[THREAD]!))
      },
      { flush: 'sync' }
    )

    await pageLoad(chat)
    await vi.waitFor(() => expect(atRelease).toBeDefined())
    stop()

    const tools = atRelease!.flatMap((m) => m.tool_calls ?? [])
    expect(tools.some((tc) => tc.result === 'found')).toBe(true)
    expect(atRelease!.some((m) => m.content === 'Done')).toBe(false)
  })

  it('补发之后运行空闲（长工具、等待作答）：补发结束即撤销，不等实时内容', async () => {
    const chat = setup()
    fetchMessages.mockResolvedValueOnce(DB_ROUND1).mockRejectedValue(new Error('db down'))
    const track = trackHold()
    let afterMarker: string | null | undefined
    serverResume({
      live: 11,
      idle: true,
      onEvent: track.onEvent,
      onReplayEnd: () => (afterMarker = held()),
    })

    await pageLoad(chat)
    await vi.waitFor(() => expect(afterMarker).toBeNull())
    expect(track.seen.length).toBe(3)
    expect(track.seen.every((s) => s.held === THREAD)).toBe(true)
    // The run is still open: nothing else ended the hold.
    expect(useChatStore().isStreaming).toBe(true)
    useChatStore().abortStreamingRequest(THREAD)
  })

  it.each([
    ['不带 liveCursor', { omitLive: true }],
    ['没有补发 (liveCursor == resumeCursor)', { live: ROUND2_START - 1 }],
  ] as const)('%s：RUN_STARTED 后即撤销', async (_name, opts) => {
    const chat = setup()
    fetchMessages.mockResolvedValueOnce(DB_ROUND1).mockRejectedValue(new Error('db down'))
    const track = trackHold()
    serverResume({ ...opts, onEvent: track.onEvent })

    await pageLoad(chat)
    await vi.waitFor(() => expect(track.seen.length).toBe(3))
    expect(track.seen.every((s) => s.held === null)).toBe(true)
  })

  it('游标缺口：从 DB 重同步起保持，补发到达后撤销', async () => {
    const atResync: (string | null)[] = []
    postDropsAfter(2)
    const chat = setup()
    const track = trackHold()
    serverResume({ base: ROUND2_START }) // gap
    serverResume({ live: 9, onEvent: track.onEvent }) // from=round
    fetchMessages
      .mockImplementationOnce(async () => {
        atResync.push(held())
        return DB_ROUND1
      })
      .mockRejectedValue(new Error('db down'))

    await chat.sendMessage({ text: 'q' })

    expect(streamSession.mock.calls.map((c) => c[3])).toEqual(['1.2', 'round'])
    expect(atResync).toEqual([THREAD])
    expect(track.seen[0]).toEqual({ id: '1.9', held: THREAD })
    expect(track.seen.slice(1).every((s) => s.held === null)).toBe(true)
    expect(held()).toBeNull()
  })

  it('游标缺口：从缺口到补发结束保持不中断', async () => {
    const store = useChatStore()
    const drops: number[] = []
    const stop = watch(
      () => store.isReplayHeld(THREAD),
      (hold, previous) => {
        if (previous && !hold) drops.push(streamSession.mock.calls.length)
      },
      { flush: 'sync' }
    )
    postDropsAfter(2)
    const chat = setup()
    serverResume({ base: ROUND2_START }) // gap
    serverResume({ live: 9 }) // from=round
    fetchMessages.mockResolvedValueOnce(DB_ROUND1).mockRejectedValue(new Error('db down'))

    await chat.sendMessage({ text: 'q' })
    stop()

    // Released once, during the round replay (its replay_end); never between attempts.
    expect(drops).toEqual([2])
  })

  it('缺口后 DB 重同步途中中止：撤销保持', async () => {
    const chat = setup()
    postDropsAfter(2)
    serverResume({ base: ROUND2_START }) // gap
    let answer: ((value: SessionMessagesResponse) => void) | undefined
    fetchMessages.mockImplementation(() => new Promise((resolve) => (answer = resolve)))

    const sending = chat.sendMessage({ text: 'q' })
    await vi.waitFor(() => expect(answer).toBeDefined())
    expect(held()).toBe(THREAD)
    useChatStore().abortStreamingRequest(THREAD)
    answer!(DB_ROUND1)
    await sending
    expect(held()).toBeNull()
  })

  it('缺口后 DB 重同步失败：立即撤销，退避期间不保持', async () => {
    vi.useFakeTimers()
    const chat = setup()
    postDropsAfter(2)
    serverResume({ base: ROUND2_START }) // gap
    fetchMessages.mockRejectedValue(new Error('db down'))
    streamSession.mockRejectedValue(netDown())

    const sending = chat.sendMessage({ text: 'q' })
    await vi.advanceTimersByTimeAsync(10)
    expect(fetchMessages).toHaveBeenCalled()
    expect(held()).toBeNull()

    useChatStore().abortStreamingRequest(THREAD)
    await vi.advanceTimersByTimeAsync(10_000)
    await sending
  })

  it('页面加载探测到无活跃运行：探测期间保持，失败即撤销', async () => {
    const chat = setup()
    fetchMessages.mockResolvedValueOnce(DB_ROUND1)
    let duringProbe: string | null = null
    streamSession.mockImplementationOnce(async () => {
      duringProbe = held()
      throw runGone()
    })

    await pageLoad(chat)
    await vi.waitFor(() => expect(streamSession).toHaveBeenCalledTimes(1))
    await vi.waitFor(() => expect(duringProbe).toBe(THREAD))
    await vi.waitFor(() => expect(held()).toBeNull())
  })

  it('补发中途断线：撤销保持，退避期间不保持；按游标续接重新保持剩余补发', async () => {
    vi.useFakeTimers()
    const chat = setup()
    fetchMessages.mockResolvedValueOnce(DB_ROUND1).mockRejectedValue(new Error('db down'))
    const track = trackHold()
    const atRetry: (string | null)[] = []
    // Backlog = 1.9..1.11; drop after the first backlog event (1.9), then resume at 1.9.
    serverResume({ live: 11, dropAfter: 1 })
    streamSession.mockImplementationOnce(async () => {
      atRetry.push(held())
      throw netDown()
    })
    serverResume({ live: 11, onEvent: track.onEvent })

    await pageLoad(chat)
    await vi.advanceTimersByTimeAsync(2000)

    expect(streamSession.mock.calls.map((c) => c[3])).toEqual(['round', '1.9', '1.9'])
    expect(held()).toBeNull()
    // Backoff between attempts holds nothing (only an attempt in flight does).
    expect(atRetry).toEqual([THREAD])
    expect(track.seen.map((s) => s.held)).toEqual([THREAD, THREAD])
  })

  it('旧续接的收尾不撤销同一会话新续接的保持', async () => {
    const chat = setup()
    fetchMessages.mockResolvedValue(DB_ROUND1)
    let releaseFirst!: () => void
    // The first resume hangs until aborted by the reopen.
    streamSession.mockImplementationOnce(
      (_id, _cbs, signal) =>
        new Promise((_, reject) => {
          releaseFirst = () => reject(aborted())
          signal?.addEventListener('abort', () => releaseFirst())
        })
    )
    let secondHeld: string | null = null
    let finishSecond!: () => void
    streamSession.mockImplementationOnce(async (_id, cbs) => {
      cbs.onOpen?.()
      profile2(cbs)({
        ...RUN_STARTED,
        resumeCursor: cursorOf(ROUND2_START - 1),
        liveCursor: '1.100',
      })
      await new Promise<void>((resolve) => (finishSecond = resolve))
      secondHeld = held()
      cbs.onDone?.()
    })

    await pageLoad(chat)
    await vi.waitFor(() => expect(streamSession).toHaveBeenCalledTimes(1))
    await pageLoad(chat) // reopened: aborts the first, starts a second round replay
    await vi.waitFor(() => expect(streamSession).toHaveBeenCalledTimes(2))
    await vi.waitFor(() => expect(finishSecond).toBeDefined())
    await Promise.resolve()
    expect(held()).toBe(THREAD)
    finishSecond()
    await vi.waitFor(() => expect(secondHeld).toBe(THREAD))
    await vi.waitFor(() => expect(held()).toBeNull())
  })

  describe('等待指示', () => {
    it.each([true, false])('重开前端恢复已有运行的开始时间（探测计时：%s）', async (probing) => {
      const startedAt = new Date(Date.now() - 75000).toISOString()
      const chat = setup()
      const store = useChatStore()
      if (probing) store.activities[THREAD] = { ...RUNNING }
      fetchMessages.mockResolvedValueOnce(DB_ROUND1).mockRejectedValue(new Error('db down'))
      let restored: number | undefined
      streamSession.mockImplementationOnce(async (_id, cbs) => {
        cbs.onOpen?.()
        profile2(cbs)({
          ...RUN_STARTED,
          startedAt,
          resumeCursor: cursorOf(ROUND2_START - 1),
          liveCursor: cursorOf(ROUND2_START - 1),
        })
        restored = store.runTiming(THREAD)?.startedAt
        profile2(cbs)(RUN_FINISHED)
        cbs.onDone?.()
      })

      await pageLoad(chat)

      await vi.waitFor(() => expect(restored).toBe(Date.parse(startedAt)))
      expect(store.runTiming(THREAD)?.startedAt).toBe(Date.parse(startedAt))
    })

    it('运行中会话探测期间即显示运行中；接管流沿用同一计时', async () => {
      const chat = setup()
      const store = useChatStore()
      store.activities[THREAD] = { ...RUNNING }
      fetchMessages.mockResolvedValueOnce(DB_ROUND1).mockRejectedValue(new Error('db down'))
      let probing: unknown
      let probingFinished: number | undefined
      let atOpen: unknown
      let adopted = false
      streamSession.mockImplementationOnce(async (_id, cbs) => {
        probing = store.runTiming(THREAD) ?? null
        probingFinished = store.runTiming(THREAD)?.finishedAt
        cbs.onOpen?.()
        atOpen = store.runTiming(THREAD)
        adopted = store.isConversationStreaming(THREAD)
        profile2(cbs)({
          ...RUN_STARTED,
          resumeCursor: cursorOf(ROUND2_START - 1),
          liveCursor: cursorOf(ROUND2_START - 1),
        })
        profile2(cbs)(REPLAY_END)
        profile2(cbs)(RUN_FINISHED)
        cbs.onDone?.()
      })

      await pageLoad(chat)
      await vi.waitFor(() => expect(atOpen).toBeDefined())

      expect(probing).toMatchObject({ conversationId: THREAD })
      expect(probingFinished).toBeUndefined()
      // Adopting the stream keeps the timing: same object, same request id.
      expect(atOpen).toBe(probing)
      expect(adopted).toBe(true)
    })

    it('探测失败：撤回探测计时，恢复之前的显示', async () => {
      const chat = setup()
      const store = useChatStore()
      store.activities[THREAD] = { ...RUNNING }
      fetchMessages.mockResolvedValueOnce(DB_ROUND1)
      let probing: unknown
      streamSession.mockImplementationOnce(async () => {
        probing = store.runTiming(THREAD) ?? null
        throw runGone()
      })

      await pageLoad(chat)
      await vi.waitFor(() => expect(probing).toBeTruthy())
      await vi.waitFor(() => expect(store.runTiming(THREAD)).toBeUndefined())
    })

    it('未在运行的会话不显示探测计时', async () => {
      const chat = setup()
      const store = useChatStore()
      fetchMessages.mockResolvedValueOnce(DB_ROUND1)
      let probing: unknown = 'unset'
      streamSession.mockImplementationOnce(async () => {
        probing = store.runTiming(THREAD) ?? null
        throw runGone()
      })

      await pageLoad(chat)
      await vi.waitFor(() => expect(probing).not.toBe('unset'))
      expect(probing).toBeNull()
    })
  })

  describe('原生不透明游标（gen.offset）续接与游标丢失回退', () => {
    it('按 Last-Event-ID 游标续接并在 resumeCursor 无 liveCursor 时回退 DB + from=round', async () => {
      const chat = setup()
      streamChat.mockImplementationOnce(async (_req, cbs: StreamChatCallbacks) => {
        profile2(cbs)({ ...RUN_STARTED, protocolVersion: '2.0', execId: 'ex-1' })
        profile2(cbs)({ type: 'TEXT_MESSAGE_START', messageId: 'm_nat', role: 'assistant' }, '1.0')
        profile2(cbs)({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm_nat', delta: 'Hel' }, '1.1')
        throw netDown()
      })
      // 1st resume with '1.1': cursor lost (resumeCursor set, liveCursor absent) -> gap
      streamSession
        .mockImplementationOnce(async (_id, cbs, _signal, from) => {
          expect(from).toBe('1.1')
          cbs.onOpen?.()
          profile2(cbs)({
            ...RUN_STARTED,
            protocolVersion: '2.0',
            resumeCursor: '1.5',
          })
          cbs.onDone?.()
        })
        // 2nd resume after DB resync: from='round', delivers backlog then replay_end then finishes
        .mockImplementationOnce(async (_id, cbs, _signal, from) => {
          expect(from).toBe('round')
          cbs.onOpen?.()
          profile2(cbs)({
            ...RUN_STARTED,
            protocolVersion: '2.0',
            resumeCursor: '1.5',
            liveCursor: '1.6',
          })
          profile2(cbs)({ type: 'TEXT_MESSAGE_START', messageId: 'm_r2', role: 'assistant' }, '1.5')
          profile2(cbs)({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm_r2', delta: 'World' }, '1.6')
          profile2(cbs)(REPLAY_END)
          profile2(cbs)(RUN_FINISHED)
          cbs.onDone?.()
        })
      fetchMessages
        .mockResolvedValueOnce({
          messages: [
            nativeRow({ no: 1, branch_id: THREAD, role: 'user', text: 'q' }),
            nativeRow({ no: 2, branch_id: THREAD, id: 'm_nat', role: 'assistant', text: 'Hello' }),
          ],
        })
        .mockRejectedValue(new Error('end refresh unavailable'))

      await chat.sendMessage({ text: 'q' })

      expect(streamSession.mock.calls.map((c) => c[3])).toEqual(['1.1', 'round'])
      expect(chat.messages.value[THREAD]!.map((m) => m.content)).toEqual(['q', 'Hello', 'World'])
    })
  })
})
