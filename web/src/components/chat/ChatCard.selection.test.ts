import { reactive } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import AgentChatCard from './AgentChatCard.vue'
import SessionPanel from './sessionPanel/SessionPanel.vue'
import ComposerResponder from './agent/ComposerResponder.vue'
import ThinkingControl from './agent/ThinkingControl.vue'
import ChatCard from './ChatCard.vue'
import { readAppStorage, writeAppStorage } from '@/shared/lib/storage/appStorage'
import { fetchAgents } from '@/features/agent/api/agentApi'
import type { Message } from '@/features/chat/types'
import { useDraftStore } from '@/features/chat/stores/draftStore'
import { useChatStore } from '@/features/chat/stores/chatStore'

vi.mock('@/features/agent/api/agentApi', () => ({
  fetchAgents: vi.fn(async () => ({
    agents: [
      {
        id: 'reviewer',
        version: 1,
        mode: 'agent',
        name: 'Reviewer',
        system_prompt: 'review',
        model: 'first-model',
        tools: ['web'],
        skills: [],
        created_at: '',
        updated_at: '',
      },
    ],
    default_config: {
      model: 'first-model',
      thinking: null,
      system_prompt: '',
      tools: ['web'],
      skills: [],
    },
  })),
  fetchRegistryTools: vi.fn(async () => ({ tools: ['web'] })),
  fetchRegistrySkills: vi.fn(async () => ({ skills: [] })),
  createAgent: vi.fn(),
  updateAgent: vi.fn(),
  patchAgentOverrides: vi.fn(),
  reorderAgents: vi.fn(),
}))
vi.mock('@/features/agent/api/branchSelectionApi', () => ({
  getBranchAgentSelection: vi.fn(async () => ({ from: 'legacy', version: 0 })),
}))
// The model list as the rules read it: the same models, no channels, so the first is used.
vi.mock('@/features/settings/models/useModelWorld', async () => {
  const { ref } = await import('vue')
  return {
    useModelWorld: () =>
      ref({
        entries: [],
        catalog: [
          { id: 'first-model', name: 'First Model' },
          { id: 'second-model', name: 'Second Model' },
        ],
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
      models: ref([
        { id: 'first-model', name: 'First Model' },
        { id: 'second-model', name: 'Second Model' },
      ]),
    }),
  }
})
function reply(fields: Partial<Message>): Message {
  return {
    id: 'a1',
    conversationId: 'tree_1',
    role: 'assistant',
    content: 'ok',
    timestamp: 0,
    ...fields,
  }
}
function mountCard(conversationId = 'tree_0', messages: Message[] = []) {
  return mount(AgentChatCard, {
    props: {
      messages,
      conversationId,
      conversation: reactive({ id: conversationId, title: 'Test', updatedAt: 0, unreadCount: 0 }),
      conversationTitle: 'Test',
    },
    global: {
      stubs: {
        MessageBubble: true,
        ModelAvatar: true,
        AgentAvatar: true,
        ChatInput: { template: '<div><slot name="toolbar" /></div>' },
      },
    },
  })
}
describe('Agent chat configuration ownership', () => {
  beforeEach(() => {
    localStorage.clear()
    vi.clearAllMocks()
    HTMLDialogElement.prototype.close = vi.fn()
    HTMLDialogElement.prototype.showModal = vi.fn()
  })
  it('uses and remembers the last explicitly selected model on new drafts, with one Agent load', async () => {
    writeAppStorage(
      'lastManualChatSelection',
      JSON.stringify({ type: 'model', modelId: 'second-model', modelName: 'Second Model' })
    )
    const w = mount(AgentChatCard, {
      props: {
        messages: [],
        conversationId: null,
        draftKey: 'draft-new',
        conversationTitle: 'Test',
      },
      global: {
        stubs: {
          MessageBubble: true,
          ModelAvatar: true,
          AgentAvatar: true,
          ChatInput: { template: '<div><slot name="toolbar" /></div>' },
        },
      },
    })
    await flushPromises()
    expect(w.get('[data-testid="responder-label"]').text()).toBe('Second Model')
    expect(fetchAgents).toHaveBeenCalledTimes(1)
    await w.get('[data-testid="responder"]').trigger('click')
    await vi.dynamicImportSettled()
    await w.get('[data-testid="agent-model-entry"]').trigger('click')
    await w.get('[data-model="first-model"]').trigger('click')
    expect(JSON.parse(readAppStorage('lastManualChatSelection')!)).toMatchObject({
      modelId: 'first-model',
    })
    w.unmount()
  })
  it('passes the live branch to read receipts before streamed messages have session IDs', async () => {
    const w = mountCard('tree_1')
    await w.setProps({
      conversation: {
        id: 'tree_1',
        sessionId: 'live-branch',
        title: 'Test',
        updatedAt: 0,
        unreadCount: 0,
      },
    })
    expect(w.findComponent(ChatCard).props('sessionId')).toBe('live-branch')
    w.unmount()
  })
  it('starts with the last chosen preset, or temporary once it is gone', async () => {
    writeAppStorage(
      'lastManualChatSelection',
      JSON.stringify({ mode: 'agent', agentId: 'reviewer' })
    )
    const w = mountCard()
    await flushPromises()
    expect(w.findComponent(ComposerResponder).props('activeId')).toBe('reviewer')
    w.unmount()
    writeAppStorage('lastManualChatSelection', JSON.stringify({ mode: 'agent', agentId: 'old' }))
    const again = mountCard()
    await flushPromises()
    expect(again.findComponent(ComposerResponder).props('activeId')).toBe('temporary')
    again.unmount()
  })
  it('retains list round trips and a draft becoming its branch; keeps bound-branch edits scoped to the branch', async () => {
    const w = mount(AgentChatCard, {
      props: { messages: [], conversationId: null, draftKey: 'draft-1' },
      global: {
        stubs: {
          MessageBubble: true,
          ModelAvatar: true,
          AgentAvatar: true,
          ChatInput: { template: '<div><slot name="toolbar" /></div>' },
        },
      },
    })
    await flushPromises()
    const controls = w.findComponent(SessionPanel)
    const thinking = () => w.findComponent(ThinkingControl)
    thinking().vm.$emit('update:modelValue', 'low')
    controls.vm.$emit('update-tools', [])
    await flushPromises()
    w.findComponent(ChatCard).vm.$emit('back')
    await w.setProps({ draftKey: 'draft-1' })
    // The 202 names the draft's branch: the same session goes on there.
    useDraftStore().adopt('draft-1', 'tree_1')
    await w.setProps({
      conversationId: 'tree_1',
      draftKey: null,
      conversation: { id: 'tree_1', title: 'New Chat', updatedAt: 0, unreadCount: 0 },
    })
    expect(controls.props('draft').thinking).toBe('low')
    await w.setProps({
      conversationId: 'tree_2',
      conversation: { id: 'tree_2', title: 'Other', updatedAt: 0, unreadCount: 0 },
    })
    await flushPromises()
    expect(controls.props('draft')).toMatchObject({ thinking: 'low', tools: [] })
    expect(w.findComponent(ComposerResponder).props('modified')).toBe(true)
    thinking().vm.$emit('update:modelValue', 'off')
    await flushPromises()
    // Bound-branch edits stay local to the branch and do not overwrite the global new-conversation default.
    await w.setProps({ configurationActive: false })
    expect(controls.props('draft').thinking).toBe('low')
    w.unmount()
  })
  it("an existing conversation continues with its last reply, keeping a new draft's preset edits", async () => {
    const w = mount(AgentChatCard, {
      props: { messages: [], conversationId: null, draftKey: 'draft-0', conversationTitle: 'Test' },
      global: {
        stubs: {
          MessageBubble: true,
          ModelAvatar: true,
          AgentAvatar: true,
          ChatInput: { template: '<div><slot name="toolbar" /></div>' },
        },
      },
    })
    await flushPromises()
    const responder = w.findComponent(ComposerResponder)
    responder.vm.$emit('select', 'reviewer')
    await flushPromises()
    const controls = w.findComponent(SessionPanel)
    w.findComponent(ThinkingControl).vm.$emit('update:modelValue', 'low')
    await flushPromises()
    await w.setProps({
      draftKey: null,
      conversationId: 'tree_existing',
      conversation: { id: 'tree_existing', title: 'Existing', updatedAt: 0, unreadCount: 0 },
      messages: [reply({ conversationId: 'tree_existing', mode: 'chat', model: 'first-model' })],
    })
    await flushPromises()
    expect(responder.props()).toMatchObject({ mode: 'chat', activeId: 'temporary' })
    responder.vm.$emit('mode-change', 'agent')
    responder.vm.$emit('select', 'reviewer')
    await flushPromises()
    expect(controls.props('draft').thinking).toBe('low')
    w.unmount()
  })
  it('a mode change closes the thinking slider, which stays in both modes', async () => {
    const w = mountCard()
    await flushPromises()
    const thinking = () => w.findComponent(ThinkingControl)
    thinking().vm.$emit('update:open', true)
    await flushPromises()
    expect(thinking().props('open')).toBe(true)
    w.findComponent(ComposerResponder).vm.$emit('mode-change', 'chat')
    await flushPromises()
    expect(thinking().exists()).toBe(true)
    expect(thinking().props('open')).toBe(false)
    w.unmount()
  })
  it('adds the same selection to send, retry and edit; Chat pauses capabilities without changing the draft', async () => {
    const w = mountCard()
    await flushPromises()
    const controls = w.findComponent(SessionPanel)
    w.findComponent(ThinkingControl).vm.$emit('update:modelValue', 'off')
    await flushPromises()
    const card = w.findComponent(ChatCard)
    card.vm.$emit('send', { text: 'hello' })
    card.vm.$emit('regenerate', { messageId: 'm' })
    card.vm.$emit('edit-message', { messageId: 'm', text: 'edit' })
    for (const event of ['send', 'regenerate', 'edit-message'])
      expect(w.emitted(event)?.[0]?.[0]).toMatchObject({
        selection: {
          kind: 'temporary',
          chat: false,
          thinking: 'off',
          inline: { tools: ['web'], instructions: '', skills: [] },
        },
      })
    w.findComponent(ComposerResponder).vm.$emit('mode-change', 'chat')
    await flushPromises()
    card.vm.$emit('send', { text: 'chat' })
    const sent = w.emitted('send')?.[1]?.[0] as { selection?: Record<string, unknown> }
    expect(sent?.selection).toEqual({
      kind: 'temporary',
      chat: true,
      model: 'first-model',
      thinking: 'off',
    })
    expect(controls.props('draft').tools).toEqual(['web'])
    w.unmount()
  })
  it('reopening a conversation continues with the mode, preset and model of its last reply', async () => {
    const w = mountCard('tree_1', [
      reply({ id: 'a0', mode: 'chat', model: 'first-model' }),
      reply({ mode: 'agent', agent: 'reviewer', model: 'second-model' }),
      reply({ id: 'notice', mode: 'chat', model: 'first-model', hidden: true }),
    ])
    await flushPromises()
    const responder = w.findComponent(ComposerResponder)
    expect(responder.props()).toMatchObject({ mode: 'agent', activeId: 'reviewer' })
    expect(responder.props('model')).toBe('second-model')
    expect(w.get('[data-testid="responder-label"]').text()).toBe('Reviewer')
    w.unmount()
  })
  it('restores a temporary Chat run, ignoring a model that is no longer available', async () => {
    const w = mountCard('tree_1', [reply({ mode: 'chat', model: 'gone-model' })])
    await flushPromises()
    const responder = w.findComponent(ComposerResponder)
    expect(responder.props()).toMatchObject({ mode: 'chat', activeId: 'temporary' })
    expect(responder.props('model')).toBe('first-model')
    w.unmount()
  })
  it('history arriving late never overrides a choice the user already made', async () => {
    const w = mountCard('tree_1')
    await flushPromises()
    w.findComponent(ComposerResponder).vm.$emit('mode-change', 'chat')
    await flushPromises()
    await w.setProps({ messages: [reply({ mode: 'agent', agent: 'reviewer' })] })
    expect(w.findComponent(ComposerResponder).props()).toMatchObject({
      mode: 'chat',
      activeId: 'temporary',
    })
    w.unmount()
  })
  it('restores only once per conversation, and again after switching to another one', async () => {
    const w = mountCard('tree_1', [reply({ mode: 'chat' })])
    await flushPromises()
    const responder = w.findComponent(ComposerResponder)
    responder.vm.$emit('mode-change', 'agent')
    await flushPromises()
    await w.setProps({ messages: [reply({ mode: 'chat' }), reply({ id: 'a2', mode: 'chat' })] })
    expect(responder.props('mode')).toBe('agent')
    await w.setProps({
      conversationId: 'tree_2',
      conversation: { id: 'tree_2', title: 'Other', updatedAt: 0, unreadCount: 0 },
      messages: [reply({ conversationId: 'tree_2', mode: 'agent', agent: 'reviewer' })],
    })
    await flushPromises()
    expect(responder.props('activeId')).toBe('reviewer')
    w.unmount()
  })
  // At the 202 a held send goes on as its branch: a choice made meanwhile is kept, and the
  // branch's history does not restore over it.
  it.each([
    ['a view over the conversation', 'tree_0', null],
    ['a new conversation’s draft', null, 'draft-1'],
  ])('keeps the session when %s becomes its branch at the 202', async (_, from, draftKey) => {
    const store = useChatStore()
    const drafts = useDraftStore()
    const w = mountCard()
    await w.setProps({
      conversationId: from,
      draftKey,
      ...(draftKey && { conversation: undefined }),
    })
    const held = draftKey
      ? drafts.create(draftKey)
      : store.showView({ sourceId: 'tree_0', path: [], messages: [] })
    await flushPromises()
    const responder = w.findComponent(ComposerResponder)
    responder.vm.$emit('mode-change', 'chat')
    await flushPromises()
    held.branch = 'branch_1'
    if (draftKey) drafts.adopt(draftKey, 'branch_1')
    else store.leaveView()
    await w.setProps({
      conversationId: 'branch_1',
      draftKey: null,
      conversation: { id: 'branch_1', title: 'Test', updatedAt: 0, unreadCount: 0 },
      messages: [reply({ conversationId: 'branch_1', mode: 'agent', agent: 'reviewer' })],
    })
    await flushPromises()
    expect(responder.props()).toMatchObject({ mode: 'chat', activeId: 'temporary' })
    w.unmount()
  })
  it('a send settles the session before any history can restore it', async () => {
    const w = mountCard('tree_1')
    await flushPromises()
    w.findComponent(ChatCard).vm.$emit('send', { text: 'hi' })
    await w.setProps({ messages: [reply({ mode: 'chat' })] })
    expect(w.findComponent(ComposerResponder).props('mode')).toBe('agent')
    w.unmount()
  })
  it('does not restore while configuration is inactive', async () => {
    const w = mount(AgentChatCard, {
      props: {
        messages: [reply({ mode: 'chat' })],
        conversationId: 'tree_1',
        conversationTitle: 'Test',
        configurationActive: false,
      },
      global: { stubs: { MessageBubble: true, ModelAvatar: true, AgentAvatar: true } },
    })
    await flushPromises()
    expect(w.findComponent(ComposerResponder).props('mode')).toBe('agent')
    await w.setProps({ configurationActive: true })
    await flushPromises()
    expect(w.findComponent(ComposerResponder).props('mode')).toBe('chat')
    w.unmount()
  })
  it('the title shows an Agent placeholder before the first reply, nothing in Chat, history after', async () => {
    const w = mountCard()
    await flushPromises()
    const card = w.findComponent(ChatCard)
    expect(card.props('pendingAvatars')).toEqual([{ type: 'agent', id: 'agent' }])
    w.findComponent(ComposerResponder).vm.$emit('mode-change', 'chat')
    await flushPromises()
    expect(card.props('pendingAvatars')).toEqual([])
    expect(card.props('conversationTitle')).toBe('Test')
    w.unmount()
  })
})
