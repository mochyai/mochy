import { reactive } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import AgentChatCard from './AgentChatCard.vue'
import AgentSymbol from '@/shared/ui/AgentSymbol.vue'
import ComposerResponder from './agent/ComposerResponder.vue'
import EmptyGreeting from './emptyScreen/EmptyGreeting.vue'
import EmptyWatermark from './emptyScreen/EmptyWatermark.vue'
import type { Message } from '@/features/chat/types'

const agentApiMocks = vi.hoisted(() => ({
  fetchAgents: vi.fn(),
  fetchRegistryTools: vi.fn(),
  fetchRegistrySkills: vi.fn(),
}))

vi.mock('vue-router', () => ({ useRouter: () => ({ push: vi.fn() }) }))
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
    useModelManagement: () => ({ models: ref([{ id: 'first-model', name: 'First Model' }]) }),
  }
})

const reply: Message = {
  id: 'a1',
  conversationId: 'branch_1',
  role: 'assistant',
  content: 'an answer',
  mode: 'agent',
  model: 'first-model',
  timestamp: 1,
}

let wrapper: ReturnType<typeof mount> | undefined
afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
})

async function mountCard(props: { messages?: Message[]; historyLoading?: boolean } = {}) {
  wrapper = mount(AgentChatCard, {
    props: {
      messages: [],
      conversationId: 'branch_1',
      conversation: reactive({ id: 'branch_1', title: 'Test', updatedAt: 0, unreadCount: 0 }),
      ...props,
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
  await flushPromises()
  return wrapper
}
async function setMode(w: ReturnType<typeof mount>, mode: 'agent' | 'chat') {
  w.getComponent(ComposerResponder).vm.$emit('mode-change', mode)
  await flushPromises()
}
const paragraphs = (w: ReturnType<typeof mount>) =>
  w
    .getComponent(EmptyGreeting)
    .findAll('p')
    .map((p) => p.text())

describe('AgentChatCard: the empty screen', () => {
  beforeEach(() => {
    localStorage.clear()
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

  it('in Agent mode: the title and its subtitle, and the agent symbol as the watermark', async () => {
    const w = await mountCard()
    await setMode(w, 'agent')

    expect(paragraphs(w)).toEqual(['有什么想完成的？', '直接开始，需要时再调整能力。'])
    const mark = w.getComponent(EmptyWatermark)
    expect(mark.findComponent(AgentSymbol).exists()).toBe(true)
    expect(mark.find('[data-icon="message-square"]').exists()).toBe(false)
  })

  it('in Chat mode: its own title and subtitle, and the chat icon as the watermark', async () => {
    const w = await mountCard()
    await setMode(w, 'chat')

    expect(paragraphs(w)).toEqual(['和当前模型聊聊', '只对话，不调用工具。'])
    const mark = w.getComponent(EmptyWatermark)
    expect(mark.find('[data-icon="message-square"]').exists()).toBe(true)
    expect(mark.findComponent(AgentSymbol).exists()).toBe(false)
  })

  it('the watermark replaces the icon above the title, and screen readers skip it', async () => {
    const w = await mountCard()

    expect(w.getComponent(EmptyGreeting).find('svg').exists()).toBe(false)
    expect(w.getComponent(EmptyWatermark).attributes('aria-hidden')).toBe('true')
  })

  it('the watermark sits outside the scroll area, so the composer covers its lower edge', async () => {
    const w = await mountCard()

    const scroll = w.get('[data-keyboard-scroll]').element
    expect(scroll.contains(w.getComponent(EmptyWatermark).element)).toBe(false)
    expect(scroll.contains(w.getComponent(EmptyGreeting).element)).toBe(true)
  })

  it('the title and the watermark leave together once a message exists', async () => {
    const w = await mountCard()
    const greeting = w.getComponent(EmptyGreeting).element
    const mark = w.getComponent(EmptyWatermark).element

    await w.setProps({ messages: [reply] })

    // One fade, started in the same tick for both.
    expect(greeting.classList.contains('chat-empty-leave-active')).toBe(true)
    expect(mark.classList.contains('chat-empty-leave-active')).toBe(true)
    expect(w.findComponent(EmptyGreeting).exists()).toBe(false)
    expect(w.findComponent(EmptyWatermark).exists()).toBe(false)
  })

  it('while the history loads: neither the title nor the watermark', async () => {
    const w = await mountCard({ historyLoading: true })

    expect(w.find('[data-testid="conversation-history-loading"]').exists()).toBe(true)
    expect(w.findComponent(EmptyGreeting).exists()).toBe(false)
    expect(w.findComponent(EmptyWatermark).exists()).toBe(false)
  })
})
