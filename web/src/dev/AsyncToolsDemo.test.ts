import { flushPromises, mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { defineComponent, ref } from 'vue'
import { describe, expect, it, vi } from 'vitest'
import Demo from './AsyncToolsDemo.vue'
import type { Message } from '@/features/chat/types'
import type { StreamChatCallbacks } from '@/features/chat/api/chatApi'

const sends = vi.hoisted(() => [] as StreamChatCallbacks[])
vi.mock('@/features/chat/api/chatApi', () => ({
  // The send stays out: the server has not admitted it yet.
  streamChatMessage: vi.fn((_request: unknown, callbacks: StreamChatCallbacks) => {
    sends.push(callbacks)
    return new Promise<void>(() => {})
  }),
  fetchSessionMessages: vi.fn(async () => ({ messages: [] })),
  fetchSessionInbox: vi.fn(async () => ({ items: [] })),
  fetchPendingQuestions: vi.fn(async () => []),
}))
vi.mock('@/features/chat/api/activityApi', () => ({
  fetchActivityPage: vi.fn(async () => ({ activities: {} })),
  fetchActivityTree: vi.fn(async () => ({})),
  setConversationRead: vi.fn(async () => {}),
}))
vi.mock('@/features/chat/composables/useConversationActivity', () => ({
  MAX_RECONNECT_DELAY_MS: 4000,
  useConversationActivity: () => ({ snapshots: ref(0) }),
}))
vi.mock('@/features/chat/composables/useConversationSync', () => ({
  useConversationSync: vi.fn(),
}))
vi.mock('@/features/chat/composables/backgroundTasks', () => ({
  useBackgroundTasks: () => ({ tasks: ref([]) }),
}))

const Chat = defineComponent({
  name: 'ChatCard',
  props: {
    messages: Array,
    conversationId: String,
    draftKey: String,
    isRunning: Boolean,
    isStreaming: Boolean,
  },
  template: '<div />',
})

// Requirement: a new chat is a draft until its 202, and the page shows it as it is then:
// the sent bubble, and the send running, under the draft's key.
describe('the async tools demo page', () => {
  it('shows a new chat’s first message and its running send before the 202', async () => {
    const page = mount(Demo, {
      global: { plugins: [createPinia()], stubs: { ChatCard: Chat, BackgroundToolStatus: true } },
    })
    await flushPromises()
    const chat = page.getComponent(Chat)
    expect(chat.props('draftKey')).toEqual(expect.any(String))
    await page
      .findAll('button')
      .find((button) => button.text() === '继续对话')
      ?.trigger('click')
    await flushPromises()
    expect(sends).toHaveLength(1)
    expect((chat.props('messages') as Message[]).map((m) => m.role)).toEqual(['user'])
    expect(chat.props('isRunning')).toBe(true)
    expect(chat.props('isStreaming')).toBe(true)
    page.unmount()
  })
})
