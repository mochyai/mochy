import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { profile2 } from '@/features/chat/__tests__/profile2'
import { nativeRow } from '@/features/chat/__tests__/nativeRowFixture'
import { useChat } from '@/features/chat/composables/useChat'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { t } from '@/shared/i18n'
import { ApiClientError } from '@/shared/api/errors'
import { CHAT_STREAM_INCOMPLETE_CODE, CHAT_STREAM_RESET_CODE } from '@/shared/api/sse/agUiAdapter'
import type { StreamChatCallbacks } from '@/features/chat/api/chatApi'
import type { WireEvent } from '@/shared/types'

vi.mock('@/features/chat/api/chatApi', () => ({
  streamChatMessage: vi.fn(),
  streamSessionEvents: vi.fn(),
  cancelRunAdmission: vi.fn(async () => {}),
  fetchSessions: vi.fn(async () => ({ sessions: [] })),
  fetchSessionMessages: vi.fn(),
  queueMessage: vi.fn(),
  withdrawQueuedMessage: vi.fn(),
}))

vi.mock('@/features/chat/api/activityApi', () => ({
  fetchActivityPage: vi.fn(async () => ({ activities: {} })),
  fetchActivityTree: vi.fn(async () => ({})),
  setConversationRead: vi.fn(),
}))

const api = await import('@/features/chat/api/chatApi')
const activityApi = await import('@/features/chat/api/activityApi')
const streamChat = vi.mocked(api.streamChatMessage)
const streamSession = vi.mocked(api.streamSessionEvents)
const fetchMessages = vi.mocked(api.fetchSessionMessages)
const fetchActivityTree = vi.mocked(activityApi.fetchActivityTree)

const THREAD = 'session_stream_reset'
const RUN_STARTED: WireEvent = { type: 'RUN_STARTED', threadId: THREAD, runId: 'run_1' }
const RUN_FINISHED: WireEvent = { type: 'RUN_FINISHED', threadId: THREAD, runId: 'run_1' }
const REPLAY_END: WireEvent = { type: 'CUSTOM', name: 'replay_end' }

const streamResetErr = () =>
  new ApiClientError({
    kind: 'network',
    code: CHAT_STREAM_RESET_CODE,
    message: t('chat.error.streamInterrupted'),
    retryable: true,
  })

const streamIncompleteErr = () =>
  new ApiClientError({
    kind: 'network',
    code: CHAT_STREAM_INCOMPLETE_CODE,
    message: t('chat.error.streamInterrupted'),
    retryable: true,
  })

const setup = () => {
  const chat = useChat()
  chat.conversations.value.unshift({
    id: THREAD,
    treeId: 'tree_1',
    sessionId: 'sess_reset',
    title: 'Reset',
    updatedAt: Date.now(),
    unreadCount: 0,
  })
  chat.messages.value[THREAD] = []
  chat.activeConversationId.value = THREAD
  return chat
}

describe('SSE stream_reset and clean-EOF recovery', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
    vi.useFakeTimers()
    vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    streamChat.mockReset()
    streamSession.mockReset()
    fetchMessages.mockReset()
    fetchMessages.mockRejectedValue(new Error('end refresh unavailable'))
    fetchActivityTree.mockReset()
    fetchActivityTree.mockResolvedValue({})
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  it('silently reconnects with cursor on mochy.stream_reset without flashing reconnecting', async () => {
    const chat = setup()
    const store = useChatStore()
    const reconnectingSeen: boolean[] = []

    streamChat.mockImplementationOnce(async (_req, cbs: StreamChatCallbacks) => {
      profile2(cbs)(RUN_STARTED)
      profile2(cbs)({ type: 'TEXT_MESSAGE_START', messageId: 'm1', role: 'assistant' }, '1.1')
      profile2(cbs)({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: 'Part1' }, '1.2')
      throw streamResetErr()
    })

    streamSession.mockImplementationOnce(async (_id, cbs, _signal, from) => {
      expect(from).toBe('1.2')
      reconnectingSeen.push(!!store.runTiming(THREAD)?.reconnecting)
      cbs.onOpen?.()
      profile2(cbs)({ ...RUN_STARTED, resumeCursor: '1.2', liveCursor: '1.2' })
      profile2(cbs)(REPLAY_END)
      profile2(cbs)({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: 'Part2' }, '1.3')
      profile2(cbs)({ type: 'TEXT_MESSAGE_END', messageId: 'm1' }, '1.4')
      profile2(cbs)(RUN_FINISHED)
      cbs.onDone?.()
    })

    await chat.sendMessage({ text: 'hi' })

    expect(streamSession).toHaveBeenCalledTimes(1)
    expect(reconnectingSeen).toEqual([false])
    const assistant = chat.messages.value[THREAD]!.find((m) => m.role === 'assistant')
    expect(assistant?.content).toBe('Part1Part2')
    expect(assistant?.status).toBe('sent')
  })

  it('recovers from an unexpected clean EOF by resuming with cursor', async () => {
    const chat = setup()

    streamChat.mockImplementationOnce(async (_req, cbs: StreamChatCallbacks) => {
      profile2(cbs)(RUN_STARTED)
      profile2(cbs)({ type: 'TEXT_MESSAGE_START', messageId: 'm1', role: 'assistant' }, '1.1')
      profile2(cbs)({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: 'Hel' }, '1.2')
      throw streamIncompleteErr()
    })

    streamSession.mockImplementationOnce(async (_id, cbs, _signal, from) => {
      expect(from).toBe('1.2')
      cbs.onOpen?.()
      profile2(cbs)({ ...RUN_STARTED, resumeCursor: '1.2', liveCursor: '1.2' })
      profile2(cbs)(REPLAY_END)
      profile2(cbs)({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: 'lo' }, '1.3')
      profile2(cbs)({ type: 'TEXT_MESSAGE_END', messageId: 'm1' }, '1.4')
      profile2(cbs)(RUN_FINISHED)
      cbs.onDone?.()
    })

    await chat.sendMessage({ text: 'hi' })

    expect(streamSession).toHaveBeenCalledTimes(1)
    const assistant = chat.messages.value[THREAD]!.find((m) => m.role === 'assistant')
    expect(assistant?.content).toBe('Hello')
    expect(assistant?.status).toBe('sent')
  })

  it('bounds repeated instant clean EOFs without progress and surfaces error instead of looping forever', async () => {
    const chat = setup()

    streamChat.mockImplementationOnce(async (_req, cbs: StreamChatCallbacks) => {
      profile2(cbs)(RUN_STARTED)
      profile2(cbs)({ type: 'TEXT_MESSAGE_START', messageId: 'm1', role: 'assistant' }, '1.1')
      throw streamIncompleteErr()
    })

    streamSession.mockImplementation(async (_id, cbs) => {
      cbs.onOpen?.()
      throw streamIncompleteErr()
    })

    const done = chat.sendMessage({ text: 'hi' })
    await vi.advanceTimersByTimeAsync(10_000)
    await done

    expect(streamSession).toHaveBeenCalledTimes(3)
    const assistant = chat.messages.value[THREAD]!.find((m) => m.role === 'assistant')
    expect(assistant?.status).toBe('error')
    expect(assistant?.errorText).toContain('流式连接中断')
  })

  it('keeps reconnecting across multiple long-lived stream_reset cycles even when cursor is idle', async () => {
    const chat = setup()

    streamChat.mockImplementationOnce(async (_req, cbs: StreamChatCallbacks) => {
      profile2(cbs)(RUN_STARTED)
      profile2(cbs)({ type: 'TOOL_CALL_START', toolCallId: 'tc1', toolCallName: 'Glob' }, '1.1')
      throw streamResetErr()
    })

    // 4 consecutive idle 15-minute resets (more than MAX_STALE_STREAM_EOF=3) before finishing.
    for (let i = 0; i < 4; i++) {
      streamSession.mockImplementationOnce(async (_id, cbs) => {
        cbs.onOpen?.()
        profile2(cbs)({ ...RUN_STARTED, resumeCursor: '1.1', liveCursor: '1.1' })
        profile2(cbs)(REPLAY_END)
        vi.advanceTimersByTime(15 * 60 * 1000)
        throw streamResetErr()
      })
    }
    streamSession.mockImplementationOnce(async (_id, cbs) => {
      cbs.onOpen?.()
      profile2(cbs)({ ...RUN_STARTED, resumeCursor: '1.1', liveCursor: '1.1' })
      profile2(cbs)(REPLAY_END)
      profile2(cbs)({ type: 'TOOL_CALL_RESULT', toolCallId: 'tc1', content: 'ok' }, '1.2')
      profile2(cbs)(RUN_FINISHED)
      cbs.onDone?.()
    })

    await chat.sendMessage({ text: 'search' })

    expect(streamSession).toHaveBeenCalledTimes(5)
    const assistant = chat.messages.value[THREAD]!.find((m) => m.role === 'assistant')
    expect(assistant?.status).toBe('sent')
  })

  it('reloads persisted reply when stale EOF exhaustion discovers the run already finished on server', async () => {
    const chat = setup()

    streamChat.mockImplementationOnce(async (_req, cbs: StreamChatCallbacks) => {
      profile2(cbs)(RUN_STARTED)
      profile2(cbs)({ type: 'TEXT_MESSAGE_START', messageId: 'm1', role: 'assistant' }, '1.1')
      throw streamIncompleteErr()
    })

    // Simulate slow proxy taking >5s BEFORE onOpen (no onOpen called) then empty EOF.
    streamSession.mockImplementation(async () => {
      vi.advanceTimersByTime(6000)
      throw streamIncompleteErr()
    })

    fetchActivityTree.mockResolvedValueOnce({
      tree_1: {
        version: 1,
        branches: [
          {
            session_id: THREAD,
            branch_id: THREAD,
            tree_id: 'tree_1',
            title: 'Reset',
            last_message: 'Final',
            pinned: false,
            updated_at: new Date().toISOString(),
            running: false,
            has_unread: false,
            latest_run: { run_id: 'run_1', status: 'succeeded', final_message_id: 2 },
          },
        ],
      },
    } as never)

    fetchMessages.mockResolvedValueOnce({
      messages: [
        nativeRow({ no: 1, branch_id: THREAD, role: 'user', text: 'hi' }),
        nativeRow({ no: 2, branch_id: THREAD, role: 'assistant', text: 'Final answer' }),
      ],
    })

    const done = chat.sendMessage({ text: 'hi' })
    await vi.advanceTimersByTimeAsync(10_000)
    await done

    expect(streamSession).toHaveBeenCalledTimes(3)
    expect(fetchActivityTree).toHaveBeenCalledTimes(1)
    expect(fetchActivityTree).toHaveBeenCalledWith('tree_1')
    const assistant = chat.messages.value[THREAD]!.find((m) => m.role === 'assistant')
    expect(assistant?.content).toBe('Final answer')
    expect(assistant?.status).toBe('sent')
  })

  it('does not treat a non-404 non-retryable reconnect error as finished even without activity cache', async () => {
    const chat = setup()

    streamChat.mockImplementationOnce(async (_req, cbs: StreamChatCallbacks) => {
      profile2(cbs)(RUN_STARTED)
      profile2(cbs)({ type: 'TEXT_MESSAGE_START', messageId: 'm1', role: 'assistant' }, '1.1')
      throw streamIncompleteErr()
    })

    streamSession.mockRejectedValueOnce(
      new ApiClientError({
        kind: 'unauthorized',
        status: 401,
        message: 'Unauthorized',
        retryable: false,
      })
    )
    fetchMessages.mockResolvedValueOnce({ messages: [] })

    await chat.sendMessage({ text: 'hi' })

    expect(fetchMessages).not.toHaveBeenCalled()
    const assistant = chat.messages.value[THREAD]!.find((m) => m.role === 'assistant')
    expect(assistant?.status).toBe('error')
  })

  it('bounds repeated 6-second empty EOFs without cursor progress and keeps non-error state when backend reports still running', async () => {
    const chat = setup()
    const store = useChatStore()
    const applySpy = vi.spyOn(store, 'applyActivities')

    streamChat.mockImplementationOnce(async (_req, cbs: StreamChatCallbacks) => {
      profile2(cbs)(RUN_STARTED)
      profile2(cbs)({ type: 'TEXT_MESSAGE_START', messageId: 'm1', role: 'assistant' }, '1.1')
      profile2(cbs)({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: 'Working...' }, '1.2')
      throw streamIncompleteErr()
    })

    // Each attempt opens and stays alive for 6s (> PROGRESS_STREAM_MS) without advancing cursor.
    streamSession.mockImplementation(async (_id, cbs) => {
      cbs.onOpen?.()
      vi.advanceTimersByTime(6000)
      throw streamIncompleteErr()
    })

    // Simulate a concurrent new tree arriving while fetchActivityTree is in flight.
    fetchActivityTree.mockImplementationOnce(async () => {
      store.applyActivities({
        tree_concurrent: {
          version: 1,
          branches: [
            {
              session_id: 'branch_concurrent',
              branch_id: 'branch_concurrent',
              tree_id: 'tree_concurrent',
              title: 'New',
              last_message: '',
              pinned: false,
              updated_at: new Date().toISOString(),
              running: false,
              has_unread: false,
            },
          ],
        } as never,
      })
      return {
        tree_1: {
          version: 1,
          branches: [
            {
              session_id: THREAD,
              branch_id: THREAD,
              tree_id: 'tree_1',
              title: 'Reset',
              last_message: 'Working...',
              pinned: false,
              updated_at: new Date().toISOString(),
              running: true,
              has_unread: false,
              latest_run: { run_id: 'run_1', status: 'running' },
            },
          ],
        },
      } as never
    })

    const done = chat.sendMessage({ text: 'hi' })
    await vi.advanceTimersByTimeAsync(30_000)
    await done

    expect(streamSession).toHaveBeenCalledTimes(3)
    expect(fetchActivityTree).toHaveBeenCalledTimes(1)
    expect(fetchActivityTree).toHaveBeenCalledWith('tree_1')
    // Single-tree delta leaves unrelated concurrent trees untouched.
    expect(applySpy).toHaveBeenCalled()
    expect(store.treeVersions().get('tree_concurrent')).toBe(1)
    expect(store.activities.branch_concurrent).toBeDefined()
    // Assistant message is detached cleanly (not marked error / "请求失败，本轮已停止").
    const assistant = chat.messages.value[THREAD]!.find((m) => m.role === 'assistant')
    expect(assistant?.content).toBe('Working...')
    expect(assistant?.status).toBe('sent')
    expect(assistant?.errorText).toBeUndefined()
  })
})
