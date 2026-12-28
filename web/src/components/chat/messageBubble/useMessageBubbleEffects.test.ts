import { mount } from '@vue/test-utils'
import { computed, defineComponent, h, nextTick, ref } from 'vue'
import { describe, expect, it, vi } from 'vitest'
import type { Message } from '@/features/chat'
import { useMessageBubbleEffects } from './useMessageBubbleEffects'
import { captureBottomAnchorKey } from './useStickToBottom'

describe('text bubble entrance', () => {
  it('keeps the first-token entrance and does not replay after remount', async () => {
    const message = ref<Message>({
      id: 'entrance-stream',
      conversationId: 'c',
      role: 'assistant',
      content: '',
      status: 'streaming',
      timestamp: 0,
    })
    const payload = ref(false)
    let effects: ReturnType<typeof useMessageBubbleEffects> | undefined
    const component = defineComponent({
      setup() {
        effects = useMessageBubbleEffects({
          message,
          isStreaming: computed(() => message.value.status === 'streaming'),
          hasDisplayablePayload: computed(() => payload.value),
          isNew: ref(true),
        })
        return () => null
      },
    })
    const wrapper = mount(component)
    payload.value = true
    await nextTick()
    expect(effects?.shouldAnimateAI.value).toBe(true)
    message.value = { ...message.value, content: 'First token' }
    await nextTick()
    expect(effects?.shouldAnimateAI.value).toBe(true)
    wrapper.unmount()
    const revisited = mount(component)
    expect(effects?.shouldAnimateAI.value).toBe(false)
    revisited.unmount()
  })
})

describe('streaming line growth', () => {
  it('does not restart a delayed height observer after a fast reply finishes', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    const message = ref<Message>({
      id: 'fast-completed-reply',
      conversationId: 'c',
      role: 'assistant',
      content: 'Already received in the first batch',
      status: 'streaming',
      timestamp: 0,
    })
    const wrapper = mount(
      defineComponent({
        setup() {
          const effects = useMessageBubbleEffects({
            message,
            isStreaming: computed(() => message.value.status === 'streaming'),
            hasDisplayablePayload: computed(() => true),
            isNew: ref(true),
          })
          return () =>
            h(
              'div',
              { ref: effects.bubbleRef },
              h('div', { ref: effects.markdownContentRef }, message.value.content)
            )
        },
      })
    )
    try {
      await nextTick()
      await vi.advanceTimersByTimeAsync(100)
      message.value.status = 'sent'
      await nextTick()
      const observerCount = vi.mocked(ResizeObserver).mock.calls.length
      await vi.advanceTimersByTimeAsync(1000)
      expect(vi.mocked(ResizeObserver).mock.calls).toHaveLength(observerCount)
      expect((wrapper.element as HTMLElement).style.height).toBe('')
    } finally {
      wrapper.unmount()
      vi.useRealTimers()
    }
  })

  it('keeps resizing buffered text after transport finishes', async () => {
    const message = ref({
      id: 'buffered-width',
      role: 'assistant',
      content: 'hello',
      status: 'streaming',
    } as Message)
    const pending = ref(true)
    const wrapper = mount(
      defineComponent({
        setup() {
          const effects = useMessageBubbleEffects({
            message,
            isStreaming: computed(() => message.value.status === 'streaming' || pending.value),
            hasDisplayablePayload: computed(() => true),
            isNew: ref(false),
          })
          return () =>
            h(
              'div',
              { ref: effects.bubbleRef },
              h('div', { ref: effects.markdownContentRef }, 'hello')
            )
        },
      })
    )
    try {
      await nextTick()
      const shell = wrapper.element as HTMLElement
      shell.style.height = '40px'
      message.value.status = 'sent'
      await nextTick()
      expect(shell.style.height).toBe('40px')
      pending.value = false
      await nextTick()
      expect(shell.style.height).toBe('')
      expect(shell.style.transition).toBe('')
    } finally {
      wrapper.unmount()
    }
  })

  it('holds the settled shell and retargets from inner content without measuring auto height', async () => {
    let resize: () => void = () => {}
    let innerHeight = 22.4
    let changedMotion: () => void = () => {}
    const media = {
      matches: false,
      addEventListener: (_: string, fn: () => void) => {
        changedMotion = fn
      },
      removeEventListener: vi.fn(),
    }
    vi.spyOn(window, 'matchMedia').mockReturnValue(media as unknown as MediaQueryList)
    vi.stubGlobal(
      'ResizeObserver',
      class {
        constructor(callback: () => void) {
          resize = callback
        }
        observe() {}
        disconnect() {}
      }
    )
    const nativeStyle = getComputedStyle
    vi.spyOn(globalThis, 'getComputedStyle').mockImplementation((element) => {
      const style = nativeStyle(element)
      if (element.className === 'test-content')
        return { ...style, height: `${innerHeight}px` } as CSSStyleDeclaration
      return {
        ...style,
        height: '40.4px',
        paddingTop: '8px',
        paddingBottom: '8px',
        borderTopWidth: '1px',
        borderBottomWidth: '1px',
      } as CSSStyleDeclaration
    })
    const handoff = ref(true)
    const component = defineComponent({
      setup() {
        const effects = useMessageBubbleEffects({
          message: ref({
            id: 'line-growth',
            role: 'assistant',
            content: 'one line',
            status: 'streaming',
          } as Message),
          isStreaming: computed(() => true),
          hasDisplayablePayload: computed(() => true),
          isNew: ref(false),
          layoutTransitioning: handoff,
        })
        return () =>
          h(
            'div',
            { ref: effects.bubbleRef },
            h('div', { ref: effects.markdownContentRef, class: 'test-content' }, 'one line')
          )
      },
    })
    const wrapper = mount(component)
    try {
      await nextTick()
      handoff.value = false
      await nextTick()
      const shell = wrapper.element as HTMLElement
      expect(shell.style.height).toBe('40.4px')
      // A new line changes the inner height, not the already constrained shell.
      Object.defineProperty(shell, 'offsetHeight', {
        get() {
          throw new Error('Must not clear shell height to measure it')
        },
      })
      innerHeight = 44.8
      resize()
      expect(parseFloat(shell.style.height)).toBeCloseTo(62.8)
      innerHeight = 67.2
      resize()
      expect(parseFloat(shell.style.height)).toBeCloseTo(85.2)
      expect(shell.style.width).toBe('')
      media.matches = true
      changedMotion()
      expect(shell.style.height).toBe('')
      expect(shell.style.transition).toBe('none')
    } finally {
      wrapper.unmount()
      vi.restoreAllMocks()
      vi.unstubAllGlobals()
    }
  })
})

describe('tool bubble height while following the conversation bottom', () => {
  it('keeps the bottom pin across measuring the natural height', async () => {
    let resize: () => void = () => {}
    const streaming = ref(true)
    const pending = new Set<FrameRequestCallback>()
    const frame = (time: number) => {
      const callbacks = [...pending]
      pending.clear()
      callbacks.forEach((callback) => callback(time))
    }
    let naturalHeight = 96
    const disconnected = vi.fn()
    vi.stubGlobal(
      'ResizeObserver',
      class {
        constructor(callback: () => void) {
          resize = callback
        }
        observe() {}
        disconnect = disconnected
      }
    )
    vi.stubGlobal('requestAnimationFrame', (callback: FrameRequestCallback) => {
      pending.add(callback)
      return pending.size
    })
    const events: string[] = []
    let shell: HTMLElement | undefined
    const capture = () => {
      events.push(`capture:${shell?.style.height}`)
      return () => events.push(`restore:${shell?.style.height}`)
    }
    const component = defineComponent({
      setup() {
        const effects = useMessageBubbleEffects({
          message: ref({
            id: 'tool-height-anchor',
            conversationId: 'c',
            role: 'assistant',
            content: '',
            status: 'streaming',
            timestamp: 0,
            tool_calls: [{ id: 't' }],
          } as Message),
          isStreaming: computed(() => streaming.value),
          hasDisplayablePayload: computed(() => true),
          isNew: ref(false),
        })
        return () =>
          h('div', { ref: effects.bubbleRef }, h('div', { ref: effects.markdownContentRef }))
      },
    })
    const wrapper = mount(component, {
      global: { provide: { [captureBottomAnchorKey as symbol]: capture } },
    })
    try {
      await nextTick()
      await nextTick()
      shell = wrapper.element as HTMLElement
      shell.style.height = '120px'
      Object.defineProperty(shell, 'offsetHeight', {
        get: () => {
          events.push(`measure:${shell?.style.height}`)
          return naturalHeight
        },
      })
      resize()
      frame(0)
      // Measured at its natural height, then back where it is on screen before the
      // pin is restored; the height spring moves it from there.
      expect(shell.style.height).toBe('120px')
      expect(events[0]).toBe('capture:120px')
      expect(events).toContain('measure:')
      expect(events.at(-1)).toBe('restore:120px')
      frame(1000 / 60)
      frame(2000 / 60)
      expect(parseFloat(shell.style.height)).toBeLessThan(120)
      expect(parseFloat(shell.style.height)).toBeGreaterThan(96)

      // The argument stream stops mid-motion. A picture continues opening and
      // the resize it reports must win even on the old spring's last frame.
      disconnected.mockClear()
      streaming.value = false
      await nextTick()
      expect(disconnected).not.toHaveBeenCalled()
      naturalHeight = 246
      resize()
      frame(1000)
      expect(shell.style.height).not.toBe('')
      expect(events.at(-2)).toBe('measure:')
      frame(1016)
      frame(2000)
      expect(shell.style.height).toBe('')
      expect(disconnected).toHaveBeenCalledOnce()
      expect(pending.size).toBe(0)
    } finally {
      wrapper.unmount()
      vi.unstubAllGlobals()
    }
  })
})
