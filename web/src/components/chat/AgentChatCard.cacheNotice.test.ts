import { defineComponent, reactive } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import AgentChatCard from './AgentChatCard.vue'
import ChatCard from './ChatCard.vue'
import ChatNotice from './ChatNotice.vue'
import ChatHeaderNotice, { type HeaderNotice } from './notice/ChatHeaderNotice.vue'
import ComposerResponder from './agent/ComposerResponder.vue'
import { useAgentStore } from '@/features/agent/stores/agentStore'
import { injectImageReference } from '@/features/chat/composables/useImageReference'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { sha256Hex } from '@/shared/lib/sha256'
import type { Message } from '@/features/chat/types'
import type { MessageImageItem } from '@/shared/models/imageCapabilities'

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

vi.mock('@/features/agent/api/branchSelectionApi', () => ({
  getBranchAgentSelection: vi.fn(async () => ({ from: 'legacy', version: 0 })),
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

const mockModels = vi.hoisted(() => ({
  value: [{ id: 'first-model', name: 'First Model' }] as Array<Record<string, unknown>>,
}))

vi.mock('@/features/chat', async (original) => {
  const actual = await original<Record<string, unknown>>()
  const { ref } = await import('vue')
  return {
    ...actual,
    useModelManagement: () => ({
      models: ref(mockModels.value),
    }),
  }
})

const HISTORY_MESSAGE: Message = {
  id: 'a1',
  conversationId: 'branch_1',
  role: 'assistant',
  content: 'previous answer',
  mode: 'agent',
  model: 'first-model',
  timestamp: 1,
}

const ChatInputStub = defineComponent({
  props: {
    sendDisabled: Boolean,
  },
  setup(_props, { expose }) {
    const imageRef = injectImageReference()
    expose({
      addReferenceImage: () => ({ ok: true }),
      focus: () => {},
      quote: (item: MessageImageItem) => imageRef?.insertReference(item),
    })
    return {}
  },
  template:
    '<div data-testid="chat-input" :data-send-disabled="String(!!sendDisabled)"><slot name="toolbar" /></div>',
})

function mountCard(conversationId = 'branch_1', messages: Message[] = [HISTORY_MESSAGE]) {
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
        SessionCapsule: true,
        ChatInput: ChatInputStub,
      },
    },
  })
}

const headerNotice = (w: ReturnType<typeof mountCard>) =>
  w.getComponent(ChatHeaderNotice).findComponent(ChatNotice)

const headerNotices = (w: ReturnType<typeof mountCard>) =>
  w.getComponent(ChatHeaderNotice).findAllComponents(ChatNotice)

describe('AgentChatCard instructions cache-rebuild notice', () => {
  beforeEach(() => {
    mockModels.value = [{ id: 'first-model', name: 'First Model' }]
    localStorage.clear()
    HTMLDialogElement.prototype.close = vi.fn()
    HTMLDialogElement.prototype.showModal = vi.fn()
    HTMLElement.prototype.setPointerCapture = vi.fn()

    agentApiMocks.fetchAgents.mockResolvedValue({
      agents: [
        {
          id: 'reviewer',
          version: 1,
          mode: 'agent',
          name: 'Reviewer',
          system_prompt: 'You are a strict reviewer.',
          model: 'first-model',
          created_at: '',
          updated_at: '',
        },
        {
          id: 'spaced',
          version: 1,
          mode: 'agent',
          name: 'Spaced',
          system_prompt: '  be concise  ',
          model: 'first-model',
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
    })
    agentApiMocks.fetchRegistryTools.mockResolvedValue({ tools: ['web'] })
    agentApiMocks.fetchRegistrySkills.mockResolvedValue({ skills: [] })
  })

  it('stays hidden on a new conversation with no history even when switching presets or editing instructions', async () => {
    const store = useChatStore()
    store.setContextState('branch_empty', {
      instructionsHash: sha256Hex(''),
      epochHasMemory: false,
    })

    const w = mountCard('branch_empty', [])
    await flushPromises()

    w.findComponent(ComposerResponder).vm.$emit('select', 'reviewer')
    await flushPromises()
    expect(headerNotice(w).exists()).toBe(false)
    w.unmount()
  })

  it('stays hidden when the branch has no recorded instructions_hash', async () => {
    const w = mountCard('branch_legacy', [HISTORY_MESSAGE])
    await flushPromises()

    w.findComponent(ComposerResponder).vm.$emit('select', 'reviewer')
    await flushPromises()
    expect(headerNotice(w).exists()).toBe(false)
    w.unmount()
  })

  it('shows a non-blocking top warning pill on preset switch and draft edits, clears when matching, and never blocks send', async () => {
    const store = useChatStore()
    store.setContextState('branch_1', { instructionsHash: sha256Hex(''), epochHasMemory: false })

    const w = mountCard('branch_1', [HISTORY_MESSAGE])
    await flushPromises()

    // Initial temporary draft instruction ('') matches recorded sha256('').
    expect(headerNotice(w).exists()).toBe(false)
    expect(w.get('[data-testid="chat-input"]').attributes('data-send-disabled')).toBe('false')

    // Switching to saved preset with different system_prompt triggers the top warning capsule.
    w.findComponent(ComposerResponder).vm.$emit('select', 'reviewer')
    await flushPromises()
    const notice = w.getComponent(ChatHeaderNotice).getComponent(ChatNotice)
    expect(notice.props('kind')).toBe('warning')
    expect(notice.attributes('role')).toBe('status')
    expect(notice.text()).toContain('重建上下文缓存')
    // Rendered in the top header capsule slot, not inside the bottom composer dock.
    expect(w.findAllComponents(ChatNotice)).toHaveLength(1)
    expect(w.get('[data-keyboard-dock]').element.contains(notice.element)).toBe(false)
    // Sending stays completely unblocked.
    expect(w.get('[data-testid="chat-input"]').attributes('data-send-disabled')).toBe('false')
    w.findComponent(ChatCard).vm.$emit('send', { text: 'continue with reviewer' })
    expect(w.emitted('send')?.length).toBe(1)

    // Live context_state update matching the new preset clears the banner immediately.
    store.setContextState('branch_1', {
      instructionsHash: sha256Hex('You are a strict reviewer.'),
      epochHasMemory: false,
    })
    await vi.waitFor(() => expect(headerNotice(w).exists()).toBe(false))

    // Live preset update in store (e.g. from SSE refresh) updates the banner immediately.
    const agentStore = useAgentStore()
    agentStore.upsertAgent({
      ...agentStore.agents[0]!,
      version: 2,
      system_prompt: 'Updated reviewer prompt',
    })
    await flushPromises()
    expect(headerNotice(w).exists()).toBe(true)

    // Matching the updated prompt clears the banner again.
    store.setContextState('branch_1', {
      instructionsHash: sha256Hex('Updated reviewer prompt'),
      epochHasMemory: false,
    })
    await vi.waitFor(() => expect(headerNotice(w).exists()).toBe(false))

    w.unmount()
  })

  it('ignores saved preset system_prompt in Chat mode and always hashes the trimmed default prompt', async () => {
    const store = useChatStore()
    const untrimmed = '  be concise  '
    store.setContextState('branch_1', {
      instructionsHash: sha256Hex(untrimmed),
      epochHasMemory: false,
    })
    agentApiMocks.fetchAgents.mockResolvedValueOnce({
      agents: [
        {
          id: 'reviewer',
          version: 1,
          mode: 'agent',
          name: 'Reviewer',
          system_prompt: 'You are a strict reviewer.',
          model: 'first-model',
          created_at: '',
          updated_at: '',
        },
      ],
      default_config: {
        model: 'first-model',
        thinking: null,
        system_prompt: untrimmed,
        tools: ['web'],
        skills: [],
      },
    })

    const w = mountCard('branch_1', [HISTORY_MESSAGE])
    await flushPromises()

    // Temporary Agent: untrimmed default prompt matches Agent mode, differs from trimmed Chat mode.
    expect(headerNotice(w).exists()).toBe(false)
    w.findComponent(ComposerResponder).vm.$emit('mode-change', 'chat')
    await flushPromises()
    expect(headerNotice(w).exists()).toBe(true)

    // Matching the trimmed default prompt clears the notice in Chat mode even with a saved preset selected.
    w.findComponent(ComposerResponder).vm.$emit('mode-change', 'agent')
    w.findComponent(ComposerResponder).vm.$emit('select', 'reviewer')
    await flushPromises()
    store.setContextState('branch_1', {
      instructionsHash: sha256Hex('be concise'),
      epochHasMemory: false,
    })
    await flushPromises()
    expect(headerNotice(w).exists()).toBe(true)

    w.findComponent(ComposerResponder).vm.$emit('mode-change', 'chat')
    await vi.waitFor(() => expect(headerNotice(w).exists()).toBe(false))

    // Returning to Agent restores reviewer's prompt, which diverges from trimmed default again.
    w.findComponent(ComposerResponder).vm.$emit('mode-change', 'agent')
    await vi.waitFor(() => expect(headerNotice(w).exists()).toBe(true))
    w.unmount()

    // Empty default prompt: Chat matches builtin:chat empty hash sha256('') even when a saved preset is remembered.
    store.setContextState('branch_2', { instructionsHash: sha256Hex(''), epochHasMemory: false })
    const wEmpty = mountCard('branch_2', [{ ...HISTORY_MESSAGE, conversationId: 'branch_2' }])
    await flushPromises()
    wEmpty.findComponent(ComposerResponder).vm.$emit('select', 'reviewer')
    await flushPromises()
    expect(headerNotice(wEmpty).exists()).toBe(true)
    wEmpty.findComponent(ComposerResponder).vm.$emit('mode-change', 'chat')
    await vi.waitFor(() => expect(headerNotice(wEmpty).exists()).toBe(false))
    wEmpty.findComponent(ComposerResponder).vm.$emit('mode-change', 'agent')
    await vi.waitFor(() => expect(headerNotice(wEmpty).exists()).toBe(true))
    wEmpty.unmount()
  })

  // A view over the branch (a map node, an edit, a retry): its send writes a new branch.
  it('hides the notice while a view (a historical map node) shows over the branch, and restores it when it goes', async () => {
    const store = useChatStore()
    store.setContextState('branch_1', { instructionsHash: sha256Hex(''), epochHasMemory: false })

    const w = mountCard('branch_1', [HISTORY_MESSAGE])
    await flushPromises()

    w.findComponent(ComposerResponder).vm.$emit('select', 'reviewer')
    await flushPromises()
    expect(headerNotice(w).exists()).toBe(true)

    store.showView({ sourceId: 'branch_1', anchor: 101, path: [], messages: [] })
    await vi.waitFor(() => expect(headerNotice(w).exists()).toBe(false))

    store.leaveView()
    await flushPromises()
    expect(headerNotice(w).exists()).toBe(true)

    w.unmount()
  })

  it('yields the top capsule slot to the offline banner and returns once back online', async () => {
    const online = vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(true)
    const store = useChatStore()
    store.setContextState('branch_1', { instructionsHash: sha256Hex(''), epochHasMemory: false })

    const w = mountCard('branch_1', [HISTORY_MESSAGE])
    try {
      await flushPromises()
      w.findComponent(ComposerResponder).vm.$emit('select', 'reviewer')
      await flushPromises()
      expect(headerNotice(w).props('kind')).toBe('warning')

      online.mockReturnValue(false)
      window.dispatchEvent(new Event('offline'))
      await vi.waitFor(() => {
        const notices = headerNotices(w)
        expect(notices).toHaveLength(1)
        expect(notices[0]!.props()).toMatchObject({
          kind: 'connection',
          message: '网络已断开，请检查网络连接',
        })
      })

      online.mockReturnValue(true)
      window.dispatchEvent(new Event('online'))
      await vi.waitFor(() => {
        const notices = headerNotices(w)
        expect(notices).toHaveLength(1)
        expect(notices[0]!.props()).toMatchObject({
          kind: 'warning',
          message: '提示词已变更，下次发送将重建上下文缓存',
        })
      })
    } finally {
      online.mockRestore()
      w.unmount()
    }
  })

  it('routes 2s transient notices to the top header capsule above the cache warning and restores it after', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    mockModels.value = [
      { id: 'first-model', name: 'First Model' },
      {
        id: 'img-only',
        name: 'Img Only',
        modalities: { in: ['text'], out: ['image'] },
        supportsTools: false,
      },
    ]
    agentApiMocks.fetchAgents.mockResolvedValueOnce({
      agents: [
        {
          id: 'reviewer',
          version: 1,
          mode: 'agent',
          name: 'Reviewer',
          system_prompt: 'You are a strict reviewer.',
          model: 'first-model',
          created_at: '',
          updated_at: '',
        },
      ],
      default_config: {
        model: 'first-model',
        thinking: null,
        system_prompt: 'Default agent prompt',
        tools: ['web'],
        skills: [],
      },
    })
    const store = useChatStore()
    store.setContextState('branch_1', { instructionsHash: sha256Hex(''), epochHasMemory: false })

    const w = mountCard('branch_1', [HISTORY_MESSAGE])
    try {
      await flushPromises()
      expect(w.getComponent(ChatHeaderNotice).props('notice')).toEqual({
        kind: 'warning',
        message: '提示词已变更，下次发送将重建上下文缓存',
      })

      // Temporary Agent: choosing a non-tool model in Chat auto-switches back on returning to Agent.
      w.findComponent(ComposerResponder).vm.$emit('mode-change', 'chat')
      w.findComponent(ComposerResponder).vm.$emit('update:model', 'img-only')
      await flushPromises()
      w.findComponent(ComposerResponder).vm.$emit('mode-change', 'agent')
      await flushPromises()

      expect(w.getComponent(ChatHeaderNotice).props('notice')).toEqual({
        kind: 'success',
        message: '已切换至 First Model 进入 Agent 模式',
      })
      expect(w.get('[data-keyboard-dock]').text()).not.toContain('已切换至')
      expect(w.get('[data-keyboard-dock]').text()).not.toContain('重建上下文缓存')

      await vi.advanceTimersByTimeAsync(2000)
      await flushPromises()
      expect(w.getComponent(ChatHeaderNotice).props('notice')).toEqual({
        kind: 'warning',
        message: '提示词已变更，下次发送将重建上下文缓存',
      })

      // Saved preset with tool-capable model: choosing img-only in Chat does not auto-switch on return.
      w.findComponent(ComposerResponder).vm.$emit('select', 'reviewer')
      w.findComponent(ComposerResponder).vm.$emit('mode-change', 'chat')
      w.findComponent(ComposerResponder).vm.$emit('update:model', 'img-only')
      await flushPromises()
      w.findComponent(ComposerResponder).vm.$emit('mode-change', 'agent')
      await flushPromises()

      expect(w.getComponent(ChatHeaderNotice).props('notice')).toEqual({
        kind: 'warning',
        message: '提示词已变更，下次发送将重建上下文缓存',
      })
      expect(w.findComponent(ComposerResponder).props('model')).toBe('first-model')
    } finally {
      vi.useRealTimers()
      w.unmount()
    }
  })

  it('shows transient notices from image quoting above the offline banner and restores offline after timeout', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    const online = vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(false)

    const w = mountCard('branch_1', [HISTORY_MESSAGE])
    try {
      await flushPromises()
      expect(w.getComponent(ChatHeaderNotice).props('notice')).toEqual({
        key: 'connection',
        kind: 'connection',
        message: '网络已断开，请检查网络连接',
      })

      const composer = w.getComponent(ChatInputStub).vm as unknown as {
        quote: (item: MessageImageItem) => void
      }
      composer.quote({ src: 'https://x/a.png', ref: 'attachment:/m1/0' })
      await flushPromises()
      expect(w.getComponent(ChatHeaderNotice).props('notice')).toEqual({
        kind: 'success',
        message: '已引作参考图',
      })

      await vi.advanceTimersByTimeAsync(2000)
      await flushPromises()
      expect(w.getComponent(ChatHeaderNotice).props('notice')).toEqual({
        key: 'connection',
        kind: 'connection',
        message: '网络已断开，请检查网络连接',
      })

      composer.quote({ src: 'https://x/no-ref.png' })
      await flushPromises()
      expect(w.getComponent(ChatHeaderNotice).props('notice')).toEqual({
        kind: 'error',
        message: '这张图片没有保存在对话里，无法引用',
      })

      await vi.advanceTimersByTimeAsync(2000)
      await flushPromises()
      expect(w.getComponent(ChatHeaderNotice).props('notice')).toEqual({
        key: 'connection',
        kind: 'connection',
        message: '网络已断开，请检查网络连接',
      })
    } finally {
      online.mockRestore()
      vi.useRealTimers()
      w.unmount()
    }
  })

  it('hides the persistent cache warning during share preview while keeping transient notices visible', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    const store = useChatStore()
    store.setContextState('branch_1', { instructionsHash: sha256Hex(''), epochHasMemory: false })

    const w = mountCard('branch_1', [HISTORY_MESSAGE])
    try {
      await flushPromises()
      w.findComponent(ComposerResponder).vm.$emit('select', 'reviewer')
      await flushPromises()
      expect(w.getComponent(ChatHeaderNotice).props('notice')).toEqual({
        kind: 'warning',
        message: '提示词已变更，下次发送将重建上下文缓存',
      })

      const cardVm = w.getComponent(ChatCard).vm as unknown as {
        startShare: () => void
        showNotice: (notice: HeaderNotice, durationMs?: number) => void
      }
      cardVm.startShare()
      await flushPromises()
      expect(w.getComponent(ChatHeaderNotice).props('notice')).toBeNull()

      cardVm.showNotice({ kind: 'success', message: '已复制' }, 1500)
      await flushPromises()
      expect(w.getComponent(ChatHeaderNotice).props('notice')).toEqual({
        kind: 'success',
        message: '已复制',
      })

      await vi.advanceTimersByTimeAsync(1500)
      await flushPromises()
      expect(w.getComponent(ChatHeaderNotice).props('notice')).toBeNull()
    } finally {
      vi.useRealTimers()
      w.unmount()
    }
  })

  it('warns on Agent <-> Chat mode switch with matching empty instructions only when the active epoch carries memory', async () => {
    const store = useChatStore()
    const agentReply: Message = {
      id: 'm_asst_agent',
      conversationId: 'branch_mem',
      role: 'assistant',
      mode: 'agent',
      content: 'ready',
      timestamp: 2,
    }
    const chatReply: Message = {
      id: 'm_asst_chat',
      conversationId: 'branch_mem',
      role: 'assistant',
      mode: 'chat',
      content: 'chat reply',
      timestamp: 3,
    }

    // 1. Without epoch memory, switching Agent -> Chat with identical empty instructions stays hidden.
    store.setContextState('branch_mem', {
      instructionsHash: sha256Hex(''),
      epochHasMemory: false,
    })
    const w = mountCard('branch_mem', [
      { ...HISTORY_MESSAGE, conversationId: 'branch_mem' },
      agentReply,
    ])
    await flushPromises()
    w.findComponent(ComposerResponder).vm.$emit('mode-change', 'chat')
    await flushPromises()
    expect(headerNotice(w).exists()).toBe(false)

    // 2. With epoch memory active, Agent -> Chat triggers the mode-switch cache warning.
    store.setContextState('branch_mem', {
      instructionsHash: sha256Hex(''),
      epochHasMemory: true,
    })
    await flushPromises()
    expect(w.getComponent(ChatHeaderNotice).props('notice')).toEqual({
      kind: 'warning',
      message: '模式切换将变更记忆上下文，下次发送将重建上下文缓存',
    })

    // Switching back to Agent (matching lastRunMode) clears the warning immediately.
    w.findComponent(ComposerResponder).vm.$emit('mode-change', 'agent')
    await flushPromises()
    expect(headerNotice(w).exists()).toBe(false)

    // 3. After a Chat reply runs on the same memory-bearing epoch, staying in Chat hides the warning
    //    and switching draft back to Agent shows it again.
    await w.setProps({
      messages: [{ ...HISTORY_MESSAGE, conversationId: 'branch_mem' }, agentReply, chatReply],
    })
    await flushPromises()
    expect(w.getComponent(ChatHeaderNotice).props('notice')).toEqual({
      kind: 'warning',
      message: '模式切换将变更记忆上下文，下次发送将重建上下文缓存',
    })
    w.findComponent(ComposerResponder).vm.$emit('mode-change', 'chat')
    await flushPromises()
    expect(headerNotice(w).exists()).toBe(false)

    w.unmount()
  })
})
