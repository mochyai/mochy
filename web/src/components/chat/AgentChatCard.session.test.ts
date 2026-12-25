import { reactive } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import AgentChatCard from './AgentChatCard.vue'
import ComposerResponder from './agent/ComposerResponder.vue'
import SessionCapsule from './sessionPanel/SessionCapsule.vue'
import SessionPanel from './sessionPanel/SessionPanel.vue'
import SaveAgentDialog from './agent/SaveAgentDialog.vue'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { useDraftStore } from '@/features/chat/stores/draftStore'
import type { Conversation, HeldSend, Message } from '@/features/chat/types'
import { DEMO_CONVERSATION_ID } from '@/shared/utils/conversationId'

// Requirements under test: the card's agent session (the selector as chosen, whether the user
// has chosen, an open save dialog) belongs to what the card shows.
// - a held send (a draft's, a view's over its entry, a send from the demo) going on as the
//   branch its 202 named is the same screen: the session goes on, and the branch's later
//   reply does not set the selector over the user's choice
// - opening another conversation starts a new session: the dialog closes and the selector
//   follows that conversation's last run

const agentApiMocks = vi.hoisted(() => ({
  fetchAgents: vi.fn(),
  fetchRegistryTools: vi.fn(),
  fetchRegistrySkills: vi.fn(),
  createAgent: vi.fn(),
  updateAgent: vi.fn(),
  patchAgentOverrides: vi.fn(),
  reorderAgents: vi.fn(),
}))

vi.mock('@/features/agent/api/agentApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/features/agent/api/agentApi')>()),
  ...agentApiMocks,
}))

vi.mock('@/features/settings/models/useModelWorld', async () => {
  const { ref } = await import('vue')
  return {
    useModelWorld: () =>
      ref({
        entries: [],
        catalog: [{ id: 'first-model', name: 'First Model' }],
        machines: [],
        machinesLoaded: false,
      }),
  }
})

vi.mock('@/features/chat', async (original) => {
  const actual = await original<Record<string, unknown>>()
  const { ref } = await import('vue')
  return {
    ...actual,
    useModelManagement: () => ({
      models: ref([{ id: 'first-model', name: 'First Model' }]),
    }),
  }
})

const message = (id: string, role: Message['role'], mode?: Message['mode']): Message => ({
  id,
  conversationId: 'c',
  role,
  content: `${role} ${id}`,
  timestamp: 1,
  status: 'sent',
  ...(mode ? { mode, model: 'first-model' } : {}),
})
const conversation = (id: string): Conversation =>
  reactive({ id, title: id, updatedAt: 0, unreadCount: 0 })

type Card = ReturnType<typeof mount<typeof AgentChatCard>>
function mountCard(props: {
  messages: Message[]
  conversationId?: string | null
  draftKey?: string | null
  fullBleed?: boolean
}) {
  return mount(AgentChatCard, {
    props: {
      ...props,
      conversation: props.conversationId ? conversation(props.conversationId) : undefined,
    },
    global: {
      stubs: {
        MessageBubble: true,
        ModelAvatar: true,
        AgentAvatar: true,
        SessionCapsule: true,
        ChatInput: { template: '<div><slot name="toolbar" /></div>' },
      },
    },
  })
}
const responder = (w: Card) => w.getComponent(ComposerResponder)
const dialogOpen = (w: Card) => w.getComponent(SaveAgentDialog).element.hasAttribute('open')
/** The user switches the selector to Chat and opens the save dialog. */
async function chooseChatAndOpenSave(w: Card) {
  responder(w).vm.$emit('mode-change', 'chat')
  responder(w).vm.$emit('save')
  await flushPromises()
  expect(responder(w).props('mode')).toBe('chat')
  expect(dialogOpen(w)).toBe(true)
}

beforeEach(() => {
  localStorage.clear()
  HTMLDialogElement.prototype.showModal = function (this: HTMLDialogElement) {
    this.setAttribute('open', '')
  }
  HTMLDialogElement.prototype.close = function (this: HTMLDialogElement) {
    this.removeAttribute('open')
  }
  HTMLElement.prototype.setPointerCapture = vi.fn()
  agentApiMocks.fetchAgents.mockResolvedValue({
    agents: [],
    default_config: {
      model: 'first-model',
      thinking: null,
      system_prompt: '',
      tools: [],
      skills: [],
    },
  })
  agentApiMocks.fetchRegistryTools.mockResolvedValue({ tools: [] })
  agentApiMocks.fetchRegistrySkills.mockResolvedValue({ skills: [] })
})

describe('AgentChatCard: the agent session follows what the card shows', () => {
  it.each(['a draft', 'a view over its entry', 'a send from the demo'] as const)(
    '%s going on as its branch at the 202 keeps the session',
    async (kind) => {
      const store = useChatStore()
      const drafts = useDraftStore()
      const turn = message('u1', 'user')
      const pending = { controller: new AbortController() }
      const timing = store.newRunTiming()
      let held: HeldSend
      let w: Card
      if (kind === 'a draft') {
        held = drafts.create('key')
        held.messages.push(turn)
        Object.assign(held, { pending, timing })
        w = mountCard({ messages: held.messages, draftKey: 'key', conversationId: null })
      } else {
        const source = kind === 'a send from the demo' ? DEMO_CONVERSATION_ID : 'c'
        store.messages[source] = [message('u0', 'user'), message('a0', 'assistant')]
        const view = store.showView({
          sourceId: source,
          session: source === 'c' ? 'c' : undefined,
          anchor: source === 'c' ? 1 : undefined,
          path: (store.messages[source] ?? []).map((m) => ({ ...m })),
          messages: [turn],
          pending,
          timing,
        })
        held = view
        w = mountCard({ messages: [...view.path, ...view.messages], conversationId: source })
      }
      const shown = () => w.props('messages')
      await flushPromises()
      await chooseChatAndOpenSave(w)

      // The 202, as the run adopts it: the branch is open, the held send no longer shown.
      held.branch = 'branch_1'
      held.pending = undefined
      if (kind === 'a draft') drafts.adopt('key', 'branch_1')
      store.setActiveConversation('branch_1')
      await w.setProps({
        draftKey: null,
        conversationId: 'branch_1',
        conversation: conversation('branch_1'),
        messages: shown(),
      })
      await flushPromises()
      expect(dialogOpen(w)).toBe(true)
      expect(responder(w).props('mode')).toBe('chat')

      // The reply of the run sent in Agent mode does not set the selector over the choice.
      await w.setProps({ messages: [...shown(), message('a1', 'assistant', 'agent')] })
      await flushPromises()
      expect(responder(w).props('mode')).toBe('chat')
      w.unmount()
    }
  )

  it('another conversation opened starts its own session', async () => {
    const w = mountCard({ messages: [message('u0', 'user')], conversationId: 'c' })
    await flushPromises()
    await chooseChatAndOpenSave(w)
    await w.setProps({
      conversationId: 'd',
      conversation: conversation('d'),
      messages: [message('u1', 'user'), message('a1', 'assistant', 'agent')],
    })
    await flushPromises()
    expect(dialogOpen(w)).toBe(false)
    expect(responder(w).props('mode')).toBe('agent')
    w.unmount()
  })
})

it('leaves compaction to the server when the loaded page may hide older turns', async () => {
  const store = useChatStore()
  const w = mountCard({ conversationId: 'c', messages: [message('u1', 'user')] })
  const panel = w.getComponent(SessionPanel)
  expect(panel.props('canCompact')).toBe(false)
  store.hasMoreMessages.c = true
  await flushPromises()
  expect(panel.props('canCompact')).toBe(true)
  w.unmount()

  const history = mountCard({
    conversationId: 'c',
    messages: [{ ...message('u1', 'user'), compactedAbove: true }],
  })
  expect(history.getComponent(SessionPanel).props('canCompact')).toBe(false)
  history.unmount()
})

it('clears the floating header buttons in both mobile immersive and card/desktop modes when opening session tiles', async () => {
  const w = mountCard({ conversationId: 'c', messages: [message('u1', 'user')], fullBleed: true })
  await w.getComponent(SessionCapsule).trigger('click')
  const host = () => w.get('[role="dialog"]').element.parentElement as HTMLElement
  expect(host().style.getPropertyValue('--header-clear')).toBe(
    'calc(env(safe-area-inset-top) + 3.25rem)'
  )

  await w.setProps({ fullBleed: false })
  expect(host().style.getPropertyValue('--header-clear')).toBe('3.75rem')
  w.unmount()
})
