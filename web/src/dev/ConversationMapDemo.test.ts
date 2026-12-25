import { mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { defineComponent, nextTick } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import Demo from './ConversationMapDemo.vue'
import type { ConversationMapNode } from '@/features/chat/utils/conversationMapLayout'
import type { Message } from '@/features/chat/types'

const Chat = defineComponent({
  name: 'ChatCard',
  props: ['messages', 'isStreaming'],
  emits: ['send', 'regenerate'],
  setup(_, { expose }) {
    expose({ setComposerText: vi.fn() })
  },
  template: '<div><slot name="header-actions"/><slot name="overlay"/></div>',
})
const Map = defineComponent({
  name: 'ConversationMap',
  props: ['nodes', 'activeId'],
  emits: ['prepare', 'closed'],
  template: '<div/>',
})
const mountDemo = () =>
  mount(Demo, {
    global: { plugins: [createPinia()], stubs: { ChatCard: Chat, ConversationMap: Map } },
  })
afterEach(() => vi.useRealTimers())

describe('conversation map interactive demo', () => {
  it('keeps history visible while independent runs complete and fail', async () => {
    vi.useFakeTimers()
    const page = mountDemo()
    try {
      await page.get('[data-demo-parallel]').trigger('click')
      const map = page.findComponent(Map)
      const before = map.props('nodes') as ConversationMapNode[]
      expect(before.filter((n) => n.live?.status === 'running')).toHaveLength(2)
      map.vm.$emit('prepare', 'conversation-map-demo-5')
      await nextTick()
      const chat = page.findComponent(Chat)
      const history = chat.props('messages') as Message[]
      expect(history.at(-1)?.dbId).toBe(5)
      const stable = map.props('nodes')
      await vi.advanceTimersByTimeAsync(1000)
      expect(map.props('nodes')).toBe(stable)
      await page.get('[data-demo-success="a"]').trigger('click')
      await page.get('[data-demo-fail="b"]').trigger('click')
      expect((chat.props('messages') as Message[]).map((m) => m.dbId)).toEqual(
        history.map((m) => m.dbId)
      )
      const nodes = map.props('nodes') as ConversationMapNode[]
      expect(nodes.some((n) => n.live?.status === 'succeeded' && !n.id.startsWith('live:'))).toBe(
        true
      )
      expect(nodes.some((n) => n.live?.status === 'failed' && n.id.startsWith('live:'))).toBe(true)
      await page.get('.demo-branch-title').trigger('click')
      expect((chat.props('messages') as Message[]).at(-1)?.content).toContain('最小可用')
    } finally {
      page.unmount()
    }
  })

  it('forks the root and retries a live prefix without stopping existing runs', async () => {
    vi.useFakeTimers()
    const page = mountDemo()
    try {
      await page.get('[data-demo-start]').trigger('click')
      const map = page.findComponent(Map)
      const live = (map.props('nodes') as ConversationMapNode[]).find(
        (n) => n.live?.status === 'running'
      )!
      const users = (map.props('nodes') as ConversationMapNode[]).filter(
        (n) => n.message.role === 'user'
      ).length
      map.vm.$emit('prepare', live.parentId, {
        type: 'retry',
        nodeId: live.id,
        parentId: live.parentId,
      })
      await nextTick()
      map.vm.$emit('closed')
      await nextTick()
      expect(
        (map.props('nodes') as ConversationMapNode[]).filter((n) => n.live?.status === 'running')
      ).toHaveLength(2)
      const retried = map.props('nodes') as ConversationMapNode[]
      expect(retried.filter((n) => n.message.role === 'user')).toHaveLength(users)
      expect(retried.filter((n) => n.live?.status === 'running').map((n) => n.parentId)).toEqual([
        live.parentId,
        live.parentId,
      ])
      map.vm.$emit('prepare', '', {
        type: 'fork',
        nodeId: 'conversation-map-demo-1',
        parentId: null,
        text: '设计一个写作工作台',
      })
      await nextTick()
      map.vm.$emit('closed')
      await nextTick()
      page.findComponent(Chat).vm.$emit('send', { text: '另一个起点' })
      await nextTick()
      const nodes = map.props('nodes') as ConversationMapNode[]
      expect(nodes.find((n) => n.message.content === '另一个起点')?.parentId).toBeNull()
      expect(nodes.filter((n) => n.live?.status === 'running')).toHaveLength(3)
    } finally {
      page.unmount()
    }
  })
})
