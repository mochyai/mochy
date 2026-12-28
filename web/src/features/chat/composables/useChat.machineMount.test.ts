import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { profile2 } from '@/features/chat/__tests__/profile2'
import { createPinia, setActivePinia } from 'pinia'
import type { TurnInput } from '@/features/chat/wire'
import type { StreamChatCallbacks } from '@/features/chat/api/chatApi'

// Each run resolves at once after its 202 (which names session_1) and its events, so
// the test can inspect exactly which machineId every run carried.
const runs: TurnInput[] = []
vi.mock('@/features/chat/api/chatApi', () => ({
  streamChatMessage: vi.fn(async (request: TurnInput, callbacks: StreamChatCallbacks) => {
    runs.push(request)
    callbacks.onAccepted?.({ tree: 'tree_1', branch: 'session_1', queued: false })
    profile2(callbacks)({
      type: 'RUN_STARTED',
      threadId: 'tree_1',
      sessionId: 'session_1',
      runId: 'r',
    })
    profile2(callbacks)({ type: 'RUN_FINISHED', threadId: 'session_1', runId: 'r' })
    callbacks.onDone?.()
  }),
  streamSessionEvents: vi.fn(async () => {}),
  fetchSessions: vi.fn(async () => ({ sessions: [] })),
  fetchSessionMessages: vi.fn(async () => ({ messages: [] })),
  fetchPendingQuestions: vi.fn(async () => []),
}))

const fetchSessionMachine = vi.hoisted(() => vi.fn())
const fetchDefaultMachine = vi.hoisted(() => vi.fn())
const putDefaultMachine = vi.hoisted(() => vi.fn())
const putSessionMachine = vi.hoisted(() => vi.fn())
vi.mock('@/features/machines/api/machineApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/features/machines/api/machineApi')>()),
  fetchSessionMachine,
  fetchDefaultMachine,
  putDefaultMachine,
  putSessionMachine,
}))

import { useChat } from './useChat'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { useDraftStore } from '@/features/chat/stores/draftStore'
import type { Message } from '@/features/chat/types'
import { registerMachineMountHooks } from './machineMountHooks'
import { DEMO_CONVERSATION_ID } from '@/shared/utils/conversationId'
import { createMachineMountHooks, useMachineStore } from '@/features/machines/stores/machineStore'

const hasMachineId = (run: TurnInput | undefined) => !!run && 'machineId' in run
// A choice of a saved conversation's mount whose PUT is still out: a run sent meanwhile
// carries it.
const chooseWhilePut = (conversationId: string, machineId: string) => {
  putSessionMachine.mockReturnValueOnce(new Promise(() => {}))
  void useMachineStore().commitMount(conversationId, machineId)
}
// The next run is refused before any 202.
const refuseNextRun = async () => {
  const { streamChatMessage } = await import('@/features/chat/api/chatApi')
  vi.mocked(streamChatMessage).mockImplementationOnce(async (request, callbacks) => {
    runs.push(request)
    callbacks.onError?.('offline')
    throw new Error('offline')
  })
}
// A new conversation: the empty draft, on screen. Returns its key.
const openNewDraft = () => {
  const drafts = useDraftStore()
  const { key } = drafts.ensureEmptyDraft()
  drafts.open(key)
  return key
}

describe('useChat machine mount', () => {
  let unregister = () => {}
  beforeEach(() => {
    runs.length = 0
    setActivePinia(createPinia())
    fetchDefaultMachine.mockResolvedValue({ machineId: '', hostId: '', sandbox: true })
    putDefaultMachine.mockImplementation(async (machineId: string) => machineId)
    // The app shell wires these in main.ts; chat itself never imports machines.
    unregister = registerMachineMountHooks(createMachineMountHooks())
    vi.spyOn(console, 'error').mockImplementation(() => {})
  })
  afterEach(() => {
    unregister()
    vi.restoreAllMocks()
    localStorage.clear()
  })

  it('omits machineId for a new conversation while the owner has no default machine', async () => {
    const { sendMessage } = useChat()
    openNewDraft()
    await sendMessage({ text: 'hi' })
    expect(hasMachineId(runs[0])).toBe(false)
  })

  it('sends the owner’s default machine via initialEnvironment for a new conversation, then omits it once unchanged', async () => {
    const { sendMessage, activeConversationId } = useChat()
    const machines = useMachineStore()
    openNewDraft()
    await machines.chooseDefault('m-1')

    await sendMessage({ text: 'first' })
    expect(runs[0]?.initialEnvironment).toEqual({
      machine_ids: ['m-1'],
      focus: { kind: 'machine', machine_id: 'm-1' },
    })
    // The draft became session_1 at the 202, which took the mount.
    expect(activeConversationId.value).toBe('session_1')
    expect(machines.mountOf('session_1')).toBe('m-1')

    await sendMessage({ text: 'second' })
    expect(hasMachineId(runs[1])).toBe(false)
    expect(runs[1]?.initialEnvironment).toBeUndefined()
  })

  it('sends multi-mounted computers and single focus staged on a new draft without changing defaultMachineId', async () => {
    const { sendMessage, activeConversationId } = useChat()
    const machines = useMachineStore()
    const key = openNewDraft()
    await machines.chooseDefault('m-1')
    machines.mountDraftMachine(key, 'm-2', false)

    await sendMessage({ text: 'multi' })
    expect(runs[0]?.initialEnvironment).toEqual({
      machine_ids: ['m-1', 'm-2'],
      focus: { kind: 'machine', machine_id: 'm-1' },
    })
    expect(activeConversationId.value).toBe('session_1')
    expect(machines.mountedMachineIdsOf('session_1')).toEqual(['m-1', 'm-2'])
    expect(machines.branchEnvOf('session_1').focusMachineId).toBe('m-1')
    expect(machines.defaultMachineId).toBe('m-1')
  })

  it('sends nothing for a new conversation once the default is cleared', async () => {
    const { sendMessage } = useChat()
    const machines = useMachineStore()
    await machines.chooseDefault('m-1')
    await machines.chooseDefault('')
    openNewDraft()
    await sendMessage({ text: 'no machine' })
    expect(hasMachineId(runs[0])).toBe(false)
  })

  it('waits for an in-flight default machine read before the first send on a new conversation', async () => {
    let resolveDefault!: (v: { machineId: string; hostId: string; sandbox: boolean }) => void
    fetchDefaultMachine.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveDefault = resolve
        })
    )
    const { sendMessage } = useChat()
    const machines = useMachineStore()
    openNewDraft()
    void machines.loadDefault()

    const sending = sendMessage({ text: 'hi fast' })
    expect(runs).toHaveLength(0)
    resolveDefault({ machineId: 'm-default', hostId: '', sandbox: true })
    await sending
    expect(runs[0]?.initialEnvironment).toEqual({
      machine_ids: ['m-default'],
      focus: { kind: 'machine', machine_id: 'm-default' },
    })
  })

  // The send is running from the moment it is made: the wait for the default
  // machine shows the stop button and keeps the running-entry rules.
  const holdDefaultRead = () => {
    let resolve!: (v: { machineId: string; hostId: string; sandbox: boolean }) => void
    fetchDefaultMachine.mockImplementationOnce(() => new Promise((r) => (resolve = r)))
    const read = useMachineStore().loadDefault()
    return () => {
      resolve({ machineId: 'm-default', hostId: '', sandbox: true })
      return read
    }
  }

  it('can stop a first send waiting on the default machine read, taking back its bubble and restoring the composer', async () => {
    const chat = useChat()
    const store = useChatStore()
    const drafts = useDraftStore()
    const key = openNewDraft()
    const release = holdDefaultRead()
    const image = { mimeType: 'image/png', data: 'AA==' }

    const sending = chat.sendMessage({ text: 'hi', attachments: [image] })
    expect(drafts.get(key)?.pending).toBeDefined()
    chat.stopStreaming()
    await sending
    await release()

    expect(runs).toHaveLength(0)
    expect(drafts.get(key)?.pending).toBeUndefined()
    expect(drafts.get(key)?.messages).toEqual([])
    expect(chat.conversations.value.some((c) => c.id === key)).toBe(false)
    expect(store.composerRestores[key]).toEqual([{ text: 'hi', attachments: [image] }])
  })

  it('a send from the demo stopped before it goes out gives the screen back to the demo, its text in the demo’s composer', async () => {
    const chat = useChat()
    const store = useChatStore()
    await chat.selectConversation(DEMO_CONVERSATION_ID)
    const release = holdDefaultRead()

    const sending = chat.sendMessage({ text: 'hi' })
    expect(store.viewOf(DEMO_CONVERSATION_ID)?.pending).toBeDefined()
    chat.stopStreaming()
    await sending
    await release()

    expect(runs).toHaveLength(0)
    expect(chat.activeConversationId.value).toBe(DEMO_CONVERSATION_ID)
    expect(store.viewOf(DEMO_CONVERSATION_ID)).toBeUndefined()
    expect(store.composerRestores[DEMO_CONVERSATION_ID]).toEqual([{ text: 'hi' }])
  })

  it('removes the abort listener once the default machine read settles before streaming finishes', async () => {
    const removeSpy = vi.spyOn(AbortSignal.prototype, 'removeEventListener')
    const { streamChatMessage } = await import('@/features/chat/api/chatApi')
    let finishStream!: () => void
    vi.mocked(streamChatMessage).mockImplementationOnce(async (request) => {
      runs.push(request)
      await new Promise<void>((resolve) => {
        finishStream = resolve
      })
    })
    const chat = useChat()
    openNewDraft()
    const release = holdDefaultRead()

    const sending = chat.sendMessage({ text: 'hi' })
    await release()
    await vi.waitFor(() => expect(runs).toHaveLength(1))
    expect(removeSpy).toHaveBeenCalledWith('abort', expect.any(Function))

    finishStream()
    await sending
  })

  it('returns a second send to the composer while the first waits on the default machine read', async () => {
    const chat = useChat()
    const store = useChatStore()
    const key = openNewDraft()
    const release = holdDefaultRead()

    const first = chat.sendMessage({ text: 'first' })
    await chat.sendMessage({ text: 'second' })
    expect(store.composerRestores[key]?.map((r) => r.text)).toEqual(['second'])

    await release()
    await first
    expect(runs).toHaveLength(1)
    expect(runs[0]?.messages[0]?.content).toEqual([{ type: 'text', text: 'first' }])
    expect(runs[0]?.initialEnvironment).toEqual({
      machine_ids: ['m-default'],
      focus: { kind: 'machine', machine_id: 'm-default' },
    })
  })

  it('omits machineId for a loaded conversation until the user changes it', async () => {
    fetchSessionMachine.mockResolvedValue('m-1')
    const { sendMessage, activeConversationId, conversations } = useChat()
    const machines = useMachineStore()
    conversations.value.push({ id: 'session_1', title: 't', updatedAt: 0, unreadCount: 0 })
    activeConversationId.value = 'session_1'
    await machines.loadMount('session_1')

    await sendMessage({ text: 'keep' })
    expect(hasMachineId(runs[0])).toBe(false)

    chooseWhilePut('session_1', '')
    await sendMessage({ text: 'unmount' })
    expect(runs[1]?.machineId).toBe('')

    await sendMessage({ text: 'still unmounted' })
    expect(hasMachineId(runs[2])).toBe(false)

    chooseWhilePut('session_1', 'm-2')
    await sendMessage({ text: 'switch' })
    expect(runs[3]?.machineId).toBe('m-2')
  })

  it('shows a mount the agent got approved during the run, and sends nothing for it', async () => {
    const { streamChatMessage } = await import('@/features/chat/api/chatApi')
    vi.mocked(streamChatMessage).mockImplementationOnce(async (request, callbacks) => {
      runs.push(request)
      profile2(callbacks)({
        type: 'RUN_STARTED',
        threadId: 'tree_1',
        sessionId: 'session_1',
        runId: 'r',
      })
      profile2(callbacks)({ type: 'CUSTOM', name: 'machine_mount', value: { machine_id: 'm-1' } })
      profile2(callbacks)({ type: 'RUN_FINISHED', threadId: 'session_1', runId: 'r' })
      callbacks.onDone?.()
    })
    const { sendMessage, activeConversationId, conversations } = useChat()
    const machines = useMachineStore()
    conversations.value.push({ id: 'session_1', title: 't', updatedAt: 0, unreadCount: 0 })
    activeConversationId.value = 'session_1'

    await sendMessage({ text: 'use my mac' })
    expect(machines.mountOf('session_1')).toBe('m-1')
    await sendMessage({ text: 'next' })
    expect(hasMachineId(runs[1])).toBe(false)
  })

  it('keeps a change pending when the run never starts', async () => {
    await refuseNextRun()
    const { sendMessage, activeConversationId, conversations } = useChat()
    const machines = useMachineStore()
    conversations.value.push({ id: 'session_1', title: 't', updatedAt: 0, unreadCount: 0 })
    activeConversationId.value = 'session_1'
    chooseWhilePut('session_1', 'm-1')

    await sendMessage({ text: 'fails' }).catch(() => {})
    expect(runs[0]?.machineId).toBe('m-1')
    expect(machines.pendingMount('session_1')).toBe('m-1')
  })

  // A fork (an edit, a retry, a send from a node) shows over its conversation, which stays
  // the open one: a choice made meanwhile is that conversation's, as without the fork.
  it('sends a fork with its conversation’s machine choice as it stands when sent', async () => {
    fetchSessionMachine.mockResolvedValue('m-1')
    const chat = useChat()
    const machines = useMachineStore()
    chat.conversations.value.push({
      id: 'c1',
      treeId: 'tree_c',
      sessionId: 'c1',
      title: 't',
      updatedAt: 0,
      unreadCount: 0,
    })
    const asked: Message = {
      id: 'q',
      dbId: 3,
      conversationId: 'c1',
      role: 'user',
      content: 'asked',
      timestamp: 1,
    }
    chat.messages.value.c1 = [asked]
    chat.activeConversationId.value = 'c1'
    await machines.loadMount('c1')
    await machines.chooseDefault('m-default')

    await refuseNextRun()
    await chat.editMessage('c1', 'q', 'asked again').catch(() => {})
    expect(runs[0]?.sessionId).toBe('c1')
    expect(hasMachineId(runs[0])).toBe(false)
    expect(useChatStore().viewOf('c1')).toBeDefined()

    chooseWhilePut('c1', 'm-2')
    expect(machines.mountOf('c1')).toBe('m-2')
    await chat.sendMessage({ text: 'asked again' })
    expect(runs[1]).toMatchObject({ sessionId: 'c1', machineId: 'm-2' })
    expect(machines.defaultMachineId).toBe('m-default')
  })

  it('never attaches machineId when starting an isolated conversation even with a default machine', async () => {
    const { sendMessage } = useChat()
    const machines = useMachineStore()
    await machines.chooseDefault('m-default')
    openNewDraft()

    await sendMessage({ text: 'inspect untrusted repo', envPolicy: 'isolated' })
    expect(runs[0]?.envPolicy).toBe('isolated')
    expect(hasMachineId(runs[0])).toBe(false)
    expect(machines.isIsolatedBranch('session_1')).toBe(true)
  })
})
