import { flushPromises, mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { defineComponent, h, nextTick, ref } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import ChatCard from './ChatCard.vue'
import { setChatLayout } from '@/test/setup'
import { chooseFromMessageMenu } from '@/test/messageMenu'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import type { Message } from '@/features/chat/types'

vi.mock('@/features/chat/composables/useModelManagement', () => ({
  useModelManagement: () => ({ models: ref([]), getModelById: () => undefined }),
}))
vi.mock('@/features/agent', () => ({
  useAgentManagement: () => ({ agents: ref([]) }),
}))
vi.mock('@/shared/composables/useTheme', () => ({
  useTheme: () => ({ isDark: ref(false) }),
}))
// jsdom has no Web Animations; stub followLayout so live message entrance completes cleanly.
vi.mock('@/shared/motion/followLayout', () => ({
  followLayout: vi.fn(),
  holdFollow: () => undefined,
}))

const message = (index: number, extra: Partial<Message> = {}): Message => ({
  id: `m${index}`,
  conversationId: 'c',
  role: index % 2 ? 'assistant' : 'user',
  content: `message ${index}`,
  timestamp: 1,
  status: 'sent',
  ...extra,
})
const history = (count: number) => Array.from({ length: count }, (_, i) => message(i))

// Reports a render state like a real bubble: a 'typing' message is still pending.
const BubbleStub = defineComponent({
  props: { message: { type: Object, required: true } },
  emits: ['render-state'],
  setup(props, { emit }) {
    emit('render-state', {
      units: ['body'],
      pending: (props.message as Message).content === 'typing',
    })
    return () =>
      h(
        'div',
        { 'data-message-surface': (props.message as Message).role },
        (props.message as Message).content
      )
  },
})

const mountedWrappers: Array<ReturnType<typeof mount>> = []
const trackMount = <T extends ReturnType<typeof mount>>(wrapper: T): T => {
  mountedWrappers.push(wrapper)
  return wrapper
}

const mountList = (messages: Message[], bubble: unknown = BubbleStub, realInput = false) =>
  trackMount(
    mount(ChatCard, {
      props: { messages, isStreaming: false, conversationId: 'c' },
      attachTo: document.body,
      global: {
        plugins: [createPinia()],
        stubs: {
          ChatInput: !realInput,
          ModelAvatar: true,
          MdPreview: true,
          ...(bubble ? { MessageBubble: bubble } : {}),
        },
      },
    })
  )

afterEach(() => {
  while (mountedWrappers.length > 0) {
    mountedWrappers.pop()?.unmount()
  }
  vi.useRealTimers()
})

const mountedIds = (wrapper: ReturnType<typeof mountList>) =>
  wrapper.findAll('[data-message-id]').map((row) => row.attributes('data-message-id'))

const scrollTo = async (wrapper: ReturnType<typeof mountList>, top: number) => {
  const scroller = wrapper.get('[data-keyboard-scroll]').element as HTMLElement
  scroller.scrollTop = top
  scroller.dispatchEvent(new Event('scroll'))
  await flushPromises()
  await nextTick()
}

// The first frame has painted; the rows around the viewport mount after it.
const afterFirstFrame = async () => {
  await new Promise((resolve) => requestAnimationFrame(() => setTimeout(resolve)))
  await flushPromises()
}

describe('virtualized message list', () => {
  it('mounts only the rows near the viewport of a long conversation, opening on the latest', async () => {
    setChatLayout({ viewport: 800, row: 100 })
    const wrapper = mountList(history(200))
    await flushPromises()
    const ids = mountedIds(wrapper)
    // One viewport plus 1.5 viewports of overscan on each side, of 100px rows.
    expect(ids.length).toBeLessThanOrEqual(40)
    expect(ids).toContain('m199')
    expect(ids).not.toContain('m0')
    wrapper.unmount()
  })

  it('opens on the rows on screen, then mounts the rows around them as history, after the first frame', async () => {
    setChatLayout({ viewport: 800, row: 100 })
    const wrapper = mountList(history(200))
    await flushPromises()
    // The first frame: one viewport of 100px rows, opening on the latest.
    const first = mountedIds(wrapper)
    expect(first.length).toBeLessThanOrEqual(10)
    expect(first).toContain('m199')

    await afterFirstFrame()
    const ids = mountedIds(wrapper)
    expect(ids.length).toBeGreaterThan(first.length)
    expect(ids.length).toBeLessThanOrEqual(40)
    expect(ids).toEqual(expect.arrayContaining(first))
    // They join as history: no row enters like a new message.
    for (const row of wrapper.findAll('[data-message-id]'))
      expect(row.attributes('data-flow-enter')).toBe('false')
    wrapper.unmount()
  })

  it('keeps an active image editor mounted while scrolling, and closes it on conversation change', async () => {
    setChatLayout({ viewport: 800, row: 100 })
    const wrapper = mountList(history(200), BubbleStub, true)
    Object.defineProperty(wrapper.get('[data-keyboard-scroll]').element, 'scrollTop', {
      value: 0,
      writable: true,
      configurable: true,
    })
    await flushPromises()
    await scrollTo(wrapper, 0)
    await chooseFromMessageMenu(wrapper, 'm0', 'edit')
    await wrapper.get('[aria-label="编辑消息内容"]').setValue('keep edited draft')
    wrapper
      .get('[data-keyboard-scroll]')
      .element.dispatchEvent(new WheelEvent('wheel', { deltaY: 100 }))
    await scrollTo(wrapper, 19000)
    expect(mountedIds(wrapper)).toContain('m0')
    expect(wrapper.get<HTMLTextAreaElement>('[aria-label="编辑消息内容"]').element.value).toBe(
      'keep edited draft'
    )
    await wrapper.setProps({ conversationId: 'different' })
    expect(wrapper.find('[aria-label="编辑消息内容"]').exists()).toBe(false)
    expect(wrapper.emitted('edit-message')).toBeUndefined()
    wrapper.unmount()
  })

  it('keeps an open question mounted wherever the reader scrolls', async () => {
    setChatLayout({ viewport: 800, row: 100 })
    const messages = history(200)
    messages[150] = message(150, {
      role: 'assistant',
      tool_calls: [
        {
          id: 'ask',
          name: 'AskUserQuestion',
          args: { questions: [] },
          status: 'running',
          meta: { askUser: { status: 'pending' } },
        },
      ],
    })
    const wrapper = mountList(messages)
    await flushPromises()
    await scrollTo(wrapper, 0)
    const ids = mountedIds(wrapper)
    expect(ids).toContain('m0')
    expect(ids).toContain('m150')
    expect(ids).not.toContain('m120')
    wrapper.unmount()
  })

  it('keeps a row that is still typing out mounted until it settles', async () => {
    setChatLayout({ viewport: 800, row: 100 })
    const messages = history(200)
    messages[190] = message(190, { content: 'typing' })
    const wrapper = mountList(messages)
    await afterFirstFrame()
    await scrollTo(wrapper, 0)
    expect(mountedIds(wrapper)).toContain('m190')
    // Settled, it unmounts like any other row of history.
    await wrapper.setProps({
      messages: messages.map((m, i) => (i === 190 ? { ...m, content: 'done' } : m)),
    })
    await scrollTo(wrapper, 1)
    await scrollTo(wrapper, 0)
    expect(mountedIds(wrapper)).not.toContain('m190')
    wrapper.unmount()
  })

  it('renders every row of a conversation shorter than the viewport, which never scrolls', async () => {
    setChatLayout({ viewport: 800, row: 100 })
    const wrapper = mountList(history(5))
    await flushPromises()
    expect(mountedIds(wrapper)).toEqual(['m0', 'm1', 'm2', 'm3', 'm4'])
    wrapper.unmount()
  })

  // Before virtualization the setting re-derived every settled reasoning fold at once,
  // over the reader's choice; a row that is unmounted when it changes must come back so.
  it('re-derives a reasoning fold the reader set when the setting changes while its row is away', async () => {
    setChatLayout({ viewport: 800, row: 100 })
    const messages = history(200)
    messages[0] = message(0, { role: 'assistant', reasoning_content: 'Thinking it over.' })
    const wrapper = mountList(messages, null)
    // jsdom has no layout and keeps scrollTop at 0; let this scroller move.
    Object.defineProperty(wrapper.get('[data-keyboard-scroll]').element, 'scrollTop', {
      value: 0,
      writable: true,
      configurable: true,
    })
    await flushPromises()
    await scrollTo(wrapper, 0)
    const row = () => wrapper.get('[data-message-id="m0"]')
    const folded = () =>
      row().get('.reasoning-collapse-wrapper').classes().includes('grid-rows-[0fr]')
    expect(folded()).toBe(true)
    await row().get('.grid .cursor-pointer').trigger('click')
    expect(folded()).toBe(false)
    // The reader scrolls away (an input-less write would be re-pinned to the bottom).
    wrapper
      .get('[data-keyboard-scroll]')
      .element.dispatchEvent(new WheelEvent('wheel', { deltaY: 100 }))
    await scrollTo(wrapper, 19000)
    expect(mountedIds(wrapper)).not.toContain('m0')
    const preferences = usePreferenceStore()
    preferences.secondaryLongContentAutoCollapse = false
    await nextTick()
    preferences.secondaryLongContentAutoCollapse = true
    await nextTick()
    await scrollTo(wrapper, 0)
    expect(folded()).toBe(true)
    wrapper.unmount()
  })

  const bindVirtualScroller = (scroller: HTMLElement, { viewport = 800, paddingTop = 0 } = {}) => {
    if (paddingTop) scroller.style.paddingTop = `${paddingTop}px`
    let scrollTop = 0
    const scrollHeight = () => {
      const content = scroller.querySelector<HTMLElement>('[data-keyboard-content]')
      if (!content) return 0
      const list = content.querySelector<HTMLElement>('div[style]')
      const gaps = [
        ...content.querySelectorAll<HTMLElement>('[aria-hidden="true"][data-flow-enter="false"]'),
      ].reduce((sum, gap) => sum + (parseFloat(gap.style.height) || 0), 0)
      const rows = [...content.querySelectorAll<HTMLElement>('[data-message-id]')].reduce(
        (sum, row) => sum + (parseFloat(getComputedStyle(row).height) || row.offsetHeight),
        0
      )
      const minHeight = parseFloat(list?.style.minHeight ?? '') || 0
      return (
        (parseFloat(getComputedStyle(scroller).paddingTop) || 0) + Math.max(minHeight, gaps + rows)
      )
    }
    Object.defineProperty(scroller, 'clientHeight', { value: viewport, configurable: true })
    Object.defineProperty(scroller, 'scrollHeight', { get: scrollHeight, configurable: true })
    Object.defineProperty(scroller, 'scrollTop', {
      get: () => scrollTop,
      set: (value: number) => {
        scrollTop = Math.max(0, Math.min(value, Math.max(0, scrollHeight() - viewport)))
      },
      configurable: true,
    })
    return { scrollHeight }
  }

  it('mounts the rows above a viewport-filling last message when history hydrates after mount', async () => {
    setChatLayout({ viewport: 800, row: 900 })
    const wrapper = trackMount(
      mount(ChatCard, {
        props: { messages: [], historyLoading: true, isStreaming: false, conversationId: 'c' },
        attachTo: document.body,
        global: {
          plugins: [createPinia()],
          stubs: { ChatInput: true, ModelAvatar: true, MdPreview: true, MessageBubble: BubbleStub },
        },
      })
    )
    const scroller = wrapper.get('[data-keyboard-scroll]').element as HTMLElement
    bindVirtualScroller(scroller, { viewport: 800 })
    // Empty mount on a laid-out scroller zeroes scrollOffset (as native overflow clamp does).
    scroller.dispatchEvent(new Event('scroll'))
    await flushPromises()

    // Each row exceeds the 800px viewport so (startIndex, endIndex) stays (29, 29) at the bottom.
    await wrapper.setProps({
      messages: [
        ...history(29),
        message(29, { content: Array.from({ length: 40 }, () => 'tall final reply').join('\n') }),
      ],
      historyLoading: false,
    })
    await afterFirstFrame()
    await flushPromises()

    const ids = mountedIds(wrapper)
    expect(ids).toContain('m29')
    expect(ids).toContain('m28')
    expect(ids).toContain('m27')
    expect(ids).not.toContain('m0')
    wrapper.unmount()
  })

  it('keeps preceding rows mounted when a new message pins to the bottom during a spacer hand-over', async () => {
    vi.useFakeTimers()
    try {
      setChatLayout({ viewport: 800, row: 400 })
      const wrapper = mountList(history(30))
      const scroller = wrapper.get('[data-keyboard-scroll]').element as HTMLElement
      const { scrollHeight } = bindVirtualScroller(scroller, { viewport: 800 })

      await flushPromises()
      // Enable overscanViewports (rAF -> 0ms timeout).
      vi.advanceTimersByTime(50)
      await flushPromises()

      // Detach upward through taller-than-estimate history so held offset accumulates, then return to bottom.
      scroller.dispatchEvent(new WheelEvent('wheel', { deltaY: -400 }))
      scroller.scrollTop = 2000
      scroller.dispatchEvent(new Event('scroll'))
      await flushPromises()
      scroller.dispatchEvent(new WheelEvent('wheel', { deltaY: 1200 }))
      scroller.scrollTop = scrollHeight() - 800
      scroller.dispatchEvent(new Event('scroll'))
      await flushPromises()

      // Queue the new message patch and trigger the 150ms hand-over before the patch flushes.
      const patch = wrapper.setProps({
        messages: [...history(30), message(30, { role: 'user', content: 'new bubble at bottom' })],
      })
      vi.advanceTimersByTime(150)
      await patch
      await flushPromises()

      const ids = mountedIds(wrapper)
      expect(ids).toContain('m30')
      expect(ids).toContain('m29')
      expect(ids).toContain('m28')
      expect(scroller.scrollTop).toBe(scrollHeight() - 800)
      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })

  it('ignores active follow transforms on the content wrapper when measuring contentOffset', async () => {
    setChatLayout({ viewport: 800, row: 200 })
    const wrapper = trackMount(
      mount(ChatCard, {
        props: {
          messages: history(30),
          fullBleed: false,
          historyLoading: false,
          isStreaming: false,
          conversationId: 'c',
        },
        attachTo: document.body,
        global: {
          plugins: [createPinia()],
          stubs: { ChatInput: true, ModelAvatar: true, MdPreview: true, MessageBubble: BubbleStub },
        },
      })
    )
    const scroller = wrapper.get('[data-keyboard-scroll]').element as HTMLElement
    const content = wrapper.get('[data-keyboard-content]').element as HTMLElement
    const { scrollHeight } = bindVirtualScroller(scroller, { viewport: 800, paddingTop: 72 })
    scroller.getBoundingClientRect = () => DOMRect.fromRect({ x: 0, y: 0, width: 400, height: 800 })
    content.style.transform = 'matrix(1, 0, 0, 1, 0, 1800)'
    content.getBoundingClientRect = () =>
      DOMRect.fromRect({
        x: 0,
        y: 72 - scroller.scrollTop + 1800,
        width: 400,
        height: scrollHeight(),
      })
    await flushPromises()

    await wrapper.setProps({
      fullBleed: true,
      messages: [...history(30), message(30, { role: 'user', content: 'new bubble' })],
    })
    await afterFirstFrame()
    await flushPromises()

    const ids = mountedIds(wrapper)
    expect(ids).toContain('m30')
    expect(ids).toContain('m29')
    expect(ids).toContain('m28')
    wrapper.unmount()
  })
})
