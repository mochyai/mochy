import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { effectScope, watch } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { useChat } from './useChat'
import { fetchSessionMessages, streamSessionEvents } from '../api/chatApi'
import {
  readLastConversationMessages,
  writeLastConversationMessages,
} from '../lastConversationCache'
import { ApiClientError, createHttpStatusError } from '@/shared/api/errors'
import type { NativeMessageRow } from '@/features/chat/wire'
import type { Message } from '../types'
import { nativeRow, nativeToolResultRow, type NativeRowInput } from '../__tests__/nativeRowFixture'

vi.mock('../api/activityApi', () => ({
  fetchActivityPage: vi.fn(async () => ({ activities: {} })),
  fetchActivityTree: vi.fn(async () => ({})),
  setConversationRead: vi.fn(),
}))
vi.mock('../api/chatApi', () => ({
  fetchSessionMessages: vi.fn(),
  fetchPendingQuestions: vi.fn(async () => []),
  fetchSessionInbox: vi.fn(async () => ({ items: [] })),
  streamChatMessage: vi.fn(),
  streamSessionEvents: vi.fn(async () => {}),
}))

const ID = 'session_a'
const history: NativeMessageRow[] = [
  nativeRow({
    no: 1,
    branch_id: ID,
    role: 'user',
    text: '问题',
    created_at: '2026-10-01T00:00:00Z',
  }),
  nativeRow({
    no: 2,
    branch_id: ID,
    role: 'assistant',
    text: '回答',
    created_at: '2026-10-01T00:00:01Z',
  }),
]
const cachedMessage = (content: string): Message => ({
  id: 'cached',
  conversationId: ID,
  role: 'assistant',
  content,
  timestamp: 1,
})

// The list as a cold start seeds it from cache: one entry, no activity yet.
const setup = (...ids: string[]) => {
  const chat = effectScope().run(() => useChat())
  if (!chat) throw new Error('chat scope was not initialized')
  for (const id of ids)
    chat.conversations.value.unshift({
      id,
      sessionId: id,
      title: id,
      updatedAt: 0,
      unreadCount: 0,
    })
  return chat
}

beforeEach(() => {
  setActivePinia(createPinia())
  localStorage.clear()
  vi.mocked(fetchSessionMessages).mockReset()
  vi.mocked(streamSessionEvents).mockClear()
})
afterEach(() => vi.restoreAllMocks())

describe('last conversation cache', () => {
  it('shows the cached history at once, then the loaded one, and resumes its run', async () => {
    writeLastConversationMessages(ID, ID, [cachedMessage('上次的回答')])
    let respond!: (value: { messages: NativeMessageRow[] }) => void
    vi.mocked(fetchSessionMessages).mockReturnValueOnce(new Promise((r) => (respond = r)))
    const chat = setup(ID)

    const opening = chat.selectConversation(ID)
    // Synchronously, before the history request returns.
    expect(chat.messages.value[ID]?.map((m) => m.content)).toEqual(['上次的回答'])
    expect(fetchSessionMessages).toHaveBeenCalledWith(ID, { limit: 50 })

    respond({ messages: history })
    await opening
    expect(chat.messages.value[ID]?.map((m) => m.content)).toEqual(['问题', '回答'])
    expect(streamSessionEvents).toHaveBeenCalled()
    // The cache now holds what was loaded.
    expect(readLastConversationMessages(ID, ID)?.map((m) => m.content)).toEqual(['问题', '回答'])
  })

  it('caches an already loaded conversation when it is reopened from the list', async () => {
    vi.mocked(fetchSessionMessages).mockResolvedValue({ messages: history })
    const chat = setup(ID)
    await chat.selectConversation(ID)

    // Returning to the list keeps the snapshot and the messages in memory.
    chat.activeConversationId.value = null
    await chat.selectConversation(ID)

    expect(fetchSessionMessages).toHaveBeenCalledTimes(1)
    expect(readLastConversationMessages(ID, ID)?.map((m) => m.content)).toEqual(['问题', '回答'])
  })

  it('caches the selected conversation when switching back to one already in memory', async () => {
    vi.mocked(fetchSessionMessages).mockResolvedValue({ messages: history })
    const chat = setup(ID, 'session_other')
    await chat.selectConversation(ID)
    await chat.selectConversation('session_other')
    await chat.selectConversation(ID)

    expect(readLastConversationMessages(ID, ID)?.map((m) => m.content)).toEqual(['问题', '回答'])
  })

  it('does not seed from another conversation', () => {
    writeLastConversationMessages('session_other', 'session_other', [cachedMessage('别的')])
    vi.mocked(fetchSessionMessages).mockReturnValueOnce(new Promise(() => {}))
    const chat = setup(ID, 'session_other')

    void chat.selectConversation(ID)
    expect(chat.messages.value[ID]).toBeUndefined()
  })

  it('does not seed from another branch of the conversation', () => {
    writeLastConversationMessages(ID, 'session_old_branch', [cachedMessage('旧分支')])
    vi.mocked(fetchSessionMessages).mockReturnValueOnce(new Promise(() => {}))
    const chat = setup(ID)

    void chat.selectConversation(ID)
    expect(chat.messages.value[ID]).toBeUndefined()
  })

  it('caches only the open conversation', async () => {
    vi.mocked(fetchSessionMessages).mockResolvedValue({ messages: history })
    const chat = setup(ID, 'session_background')

    await chat.loadSessionMessages('session_background', { force: true })
    expect(readLastConversationMessages('session_background', 'session_background')).toBeNull()

    await chat.selectConversation(ID)
    expect(readLastConversationMessages(ID, ID)).not.toBeNull()
  })

  it('keeps the cached history on screen when the network fails', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    writeLastConversationMessages(ID, ID, [cachedMessage('上次的回答')])
    vi.mocked(fetchSessionMessages).mockRejectedValueOnce(
      new ApiClientError({ kind: 'network', message: 'offline', retryable: true })
    )
    const chat = setup(ID)

    await chat.selectConversation(ID)
    expect(chat.messages.value[ID]?.map((m) => m.content)).toEqual(['上次的回答'])
    expect(readLastConversationMessages(ID, ID)).not.toBeNull()
  })

  it('drops an open conversation deleted elsewhere, back to the list', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    writeLastConversationMessages(ID, ID, [cachedMessage('上次的回答')])
    vi.mocked(fetchSessionMessages).mockRejectedValueOnce(
      createHttpStatusError(404, 'Not Found', { error: 'session not found' })
    )
    const chat = setup(ID)

    await chat.selectConversation(ID)
    expect(chat.activeConversationId.value).toBeNull()
    expect(chat.conversations.value.some((c) => c.id === ID)).toBe(false)
    expect(chat.messages.value[ID]).toBeUndefined()
    expect(streamSessionEvents).not.toHaveBeenCalled()
  })

  it('shows the loaded history at once when nothing was cached', async () => {
    vi.mocked(fetchSessionMessages).mockResolvedValueOnce({ messages: history })
    const chat = setup(ID)

    const opening = chat.selectConversation(ID)
    expect(chat.messages.value[ID]).toBeUndefined()
    await opening
    expect(chat.messages.value[ID]?.map((m) => m.content)).toEqual(['问题', '回答'])
  })

  it('keeps the entry when only a historical branch it shows is gone', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.mocked(fetchSessionMessages).mockRejectedValueOnce(
      createHttpStatusError(404, 'Not Found', { error: 'session not found' })
    )
    const chat = setup(ID)
    chat.activeConversationId.value = ID

    await chat.loadSessionMessages(ID, { force: true, sessionId: 'session_old_branch' })
    expect(chat.activeConversationId.value).toBe(ID)
    expect(chat.conversations.value.some((c) => c.id === ID)).toBe(true)
  })
})

// The reload behind a cold start mostly returns what the cache showed. Anything it
// writes into the displayed messages re-renders every bubble on screen.
describe('history reload over the cached history', () => {
  const ask = (id: number, extra: Partial<NativeRowInput> = {}): NativeMessageRow =>
    nativeRow({
      no: id,
      branch_id: ID,
      role: 'user',
      text: `问题 ${id}`,
      created_at: '2026-10-01T00:00:00Z',
      ...extra,
    })
  const reply = (id: number, extra: Partial<NativeRowInput> = {}): NativeMessageRow =>
    nativeRow({
      no: id,
      branch_id: ID,
      role: 'assistant',
      text: `## 第 ${id} 段\n\n回答`,
      origin: { model: 'mock-model' },
      created_at: '2026-10-01T00:00:01Z',
      usage: { input: 10, output: 5 },
      ...extra,
    })
  const toolRound = (result: string): NativeMessageRow[] => [
    reply(3, {
      parts: [{ t: 'tool_call', call: 'call-1', name: 'Bash', args: '{"cmd":"ls"}' }],
    }),
    nativeToolResultRow('call-1', result, { no: 4, branch_id: ID }),
  ]

  // Counts writes into the displayed messages: values, nested parts, added or removed keys.
  const countWrites = (messages: Message[]) => {
    let writes = 0
    const scope = effectScope()
    scope.run(() => {
      for (const message of messages) watch(message, () => writes++, { deep: true, flush: 'sync' })
    })
    return { writes: () => writes, stop: () => scope.stop() }
  }

  // Loads `before` once (which caches it), then cold-starts: a fresh store seeded from
  // that cache, with the reload answering `after`.
  const coldStart = async (before: NativeMessageRow[], after: NativeMessageRow[]) => {
    vi.mocked(fetchSessionMessages).mockResolvedValueOnce({ messages: before })
    await setup(ID).selectConversation(ID)
    setActivePinia(createPinia())
    let respond!: (value: { messages: NativeMessageRow[] }) => void
    vi.mocked(fetchSessionMessages).mockReturnValueOnce(new Promise((r) => (respond = r)))
    const chat = setup(ID)
    // The cached list carries the avatars the last load set.
    chat.conversations.value[0]!.avatars = [{ type: 'model', id: 'mock-model' }]
    const opening = chat.selectConversation(ID)
    const shown = [...(chat.messages.value[ID] ?? [])]
    const avatars = chat.conversations.value[0]!.avatars
    const counter = countWrites(chat.messages.value[ID] ?? [])
    respond({ messages: after })
    await opening
    counter.stop()
    return { chat, shown, avatars, writes: counter.writes() }
  }

  it('writes nothing when the reload returns the history the cache showed', async () => {
    const same = [ask(1), reply(2), ...toolRound('a.txt')]
    const { chat, shown, avatars, writes } = await coldStart(same, same)

    expect(writes).toBe(0)
    expect(chat.messages.value[ID]).toHaveLength(shown.length)
    chat.messages.value[ID]!.forEach((message, i) => expect(message).toBe(shown[i]))
    // The sidebar row keeps its avatars too.
    expect(chat.conversations.value[0]!.avatars).toBe(avatars)
  })

  it('stays a no-op for a long cached history', async () => {
    const long = Array.from({ length: 400 }, (_, i) => (i % 2 ? reply(i + 1) : ask(i + 1)))
    const { chat, shown, writes } = await coldStart(long, long)

    expect(writes).toBe(0)
    expect(chat.messages.value[ID]).toHaveLength(400)
    expect(chat.messages.value[ID]!.at(-1)).toBe(shown.at(-1))
  })

  it('updates a changed reply in place, on the object already shown', async () => {
    const { chat, shown, writes } = await coldStart(
      [ask(1), reply(2)],
      [ask(1), reply(2, { text: '改过的回答' })]
    )

    expect(writes).toBeGreaterThan(0)
    expect(chat.messages.value[ID]![1]).toBe(shown[1])
    expect(shown[1]!.content).toBe('改过的回答')
    expect(chat.messages.value[ID]![0]).toBe(shown[0])
  })

  it('updates a tool call in place when its result changes', async () => {
    const { chat, shown } = await coldStart(
      [ask(1), reply(2), ...toolRound('a.txt')],
      [ask(1), reply(2), ...toolRound('b.txt')]
    )

    const call = shown.at(-1)!.tool_calls![0]!
    expect(chat.messages.value[ID]!.at(-1)!.tool_calls![0]).toBe(call)
    expect(call.result).toBe('b.txt')
  })

  it('appends what the reload adds after the cached history', async () => {
    const { chat, shown } = await coldStart([ask(1), reply(2)], [ask(1), reply(2), ask(3)])

    expect(chat.messages.value[ID]!.map((m) => m.content)).toEqual([
      '问题 1',
      shown[1]!.content,
      '问题 3',
    ])
    expect(chat.messages.value[ID]![1]).toBe(shown[1])
  })

  it('clears a field the reload no longer has', async () => {
    const { chat, shown } = await coldStart([ask(1), reply(2)], [ask(1), reply(2)])
    // A stale local hint on the shown reply (set after the cache was read).
    shown[1]!.retryInfo = { reason: 'request_failed' }
    vi.mocked(fetchSessionMessages).mockResolvedValueOnce({ messages: [ask(1), reply(2)] })
    await chat.loadSessionMessages(ID, { force: true })

    expect(chat.messages.value[ID]![1]).toBe(shown[1])
    expect(shown[1]!.retryInfo).toBeUndefined()
  })
})
