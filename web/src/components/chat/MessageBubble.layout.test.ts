import { mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { describe, expect, it, vi } from 'vitest'
import { nextTick, ref } from 'vue'
import MessageBubble from './MessageBubble.vue'
import ToolCallEditView from './toolCall/ToolCallEditView.vue'
import ToolCallGrepView from './toolCall/ToolCallGrepView.vue'
import ToolCallGlobView from './toolCall/ToolCallGlobView.vue'
import ToolCallListView from './toolCall/ToolCallListView.vue'
import ToolCallReadFileView from './toolCall/ToolCallReadFileView.vue'
import ToolCallTodoView from './toolCall/ToolCallTodoView.vue'
import ToolCallWebSearchView from './toolCall/ToolCallWebSearchView.vue'
import ToolCallWriteFileView from './toolCall/ToolCallWriteFileView.vue'
import type { Message } from '@/features/chat'
import {
  makeEditView,
  makeEmptyEditView,
  makeGlobView,
  makeGrepFilesView,
  makeListView,
  makeWebSearchView,
} from '@/test/friendlyToolViews'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'

vi.mock('@/shared/composables/useTheme', () => ({
  useTheme: () => ({ isDark: ref(false) }),
}))

vi.mock('@/features/chat/composables/useModelManagement', () => ({
  useModelManagement: () => ({
    getModelById: () => undefined,
  }),
}))

vi.mock('@/features/agent', () => ({
  useAgentManagement: () => ({
    agents: ref([]),
  }),
}))

const mdPreviewStub = {
  props: ['modelValue'],
  template:
    '<div class="md-editor"><div class="md-editor-preview"><p>{{ modelValue }}</p></div></div>',
}

function makeMessage(overrides: Partial<Message>): Message {
  return {
    id: 'm-1',
    conversationId: 'c-1',
    role: 'user',
    content: 'hi',
    timestamp: Date.now(),
    status: 'sent',
    ...overrides,
  }
}

function classList(element: Element | null | undefined): string[] {
  return element ? Array.from(element.classList) : []
}

function toolFileListEnterDelays(element: Element): string[] {
  return Array.from(element.children).map((child) => {
    const item = child as HTMLElement
    return (
      item.dataset.toolFileStaggerDelay || item.style.getPropertyValue('--tool-file-slide-delay')
    )
  })
}

// The rows' entrance ends on the frames after they enter (no transition times in jsdom).
async function fileRowsEntered() {
  for (let i = 0; i < 3; i++) await new Promise((resolve) => requestAnimationFrame(resolve))
  await nextTick()
}

function mountBubble(
  message: Message,
  options: { isNew?: boolean; themeOverride?: 'light' | 'dark'; attachTo?: HTMLElement } = {}
) {
  const pinia = createPinia()
  setActivePinia(pinia)

  return mount(MessageBubble, {
    props: { message, isNew: options.isNew ?? false, themeOverride: options.themeOverride },
    attachTo: options.attachTo,
    global: {
      plugins: [pinia],
      stubs: { MdPreview: mdPreviewStub },
    },
  })
}

async function expectHoverPreviewTeleports(wrapper: VueWrapper, selector: string) {
  await wrapper.get(selector).trigger('mouseenter')
  await nextTick()
  await nextTick()

  const preview = document.body.querySelector('.fixed.z-50')
  if (!preview) throw new Error('Expected floating preview to render')
  expect(preview.parentElement).toBe(document.body)
  expect(wrapper.element.contains(preview)).toBe(false)
  expect(preview.classList).toContain('fixed')
  expect(preview.classList).not.toContain('absolute')
}

describe('MessageBubble layout classes', () => {
  it('uses selector-safe Markdown IDs for tool-associated messages', async () => {
    const wrapper = mountBubble(
      makeMessage({
        id: 'msg_123:tc:call_456',
        role: 'assistant',
        content: 'Done.',
        reasoning_content: 'Checking the task.',
        reasoningStatus: 'done',
      })
    )
    await nextTick()
    const previews = wrapper.findAll('.md-editor')
    expect(previews.length).toBeGreaterThan(0)
    for (const preview of previews) {
      const id = preview.attributes('editor-id')
      expect(id).toBeTruthy()
      expect(() => document.querySelector(`#${id} .md-editor-code`)).not.toThrow()
    }
    wrapper.unmount()
  })

  it('shows only the image for an image-only message, without an empty text bubble', () => {
    const wrapper = mountBubble(
      makeMessage({
        content: '',
        attachments: [{ mimeType: 'image/png', data: '', url: 'https://example.com/image.png' }],
      })
    )
    expect(wrapper.get('[data-testid="chat-image-list"] img').attributes('src')).toBe(
      'https://example.com/image.png'
    )
    expect(wrapper.find('.message-bubble-surface--user').exists()).toBe(false)
    expect(wrapper.find('.user-content').exists()).toBe(false)
    wrapper.unmount()
  })

  it('caps the user row at the prototype 80% (85% on mobile), outside the user bubble', () => {
    const wrapper = mountBubble(makeMessage({ role: 'user', content: 'hi' }))

    const content = wrapper.find('.user-content').element
    const bubble = content.parentElement
    const row = bubble?.parentElement

    expect(classList(row)).toEqual(
      expect.arrayContaining(['max-w-[85%]', 'md:max-w-[80%]', 'justify-end'])
    )
    expect(classList(bubble)).toContain('max-w-full')
    expect(classList(bubble)).not.toContain('max-w-[85%]')
  })

  it('rounds bubbles 12 with a 4 tail: user bottom-right, assistant top-left with or without tools', () => {
    const user = mountBubble(makeMessage({ role: 'user', content: 'hi' }))
    expect(classList(user.find('.user-content').element.parentElement)).toEqual(
      expect.arrayContaining(['rounded-lg', 'rounded-br-sm', 'shadow-bubble'])
    )

    const text = mountBubble(makeMessage({ role: 'assistant', content: 'Done.' }))
    const proseBubble = classList(text.get('.ai-bubble').element)
    expect(proseBubble).toEqual(
      expect.arrayContaining(['rounded-lg', 'rounded-tl-sm', 'shadow-bubble'])
    )
    expect(proseBubble.some((name) => /^rounded-(2xl|\[|bl-)/.test(name))).toBe(false)

    const withTool = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        tool_calls: [{ id: 'tc-r', name: 'Read', status: 'done', args: '{}', result: 'ok' }],
      })
    )
    const toolBubble = classList(withTool.get('.ai-bubble').element)
    expect(toolBubble).toEqual(
      expect.arrayContaining(['rounded-lg', 'rounded-tl-sm', 'shadow-bubble', 'tool-bubble'])
    )
  })

  it('keeps clock times out of user and assistant bubbles', () => {
    const timestamp = new Date('2024-01-01T19:12:00').getTime()
    const expectedTime = new Date(timestamp).toLocaleTimeString([], {
      hour: '2-digit',
      minute: '2-digit',
    })
    for (const role of ['user', 'assistant'] as const) {
      const wrapper = mountBubble(makeMessage({ role, content: 'hello', timestamp }))
      expect(wrapper.text()).not.toContain(expectedTime)
      expect(wrapper.find('[data-message-timestamp]').exists()).toBe(false)
    }
  })

  it('keeps the assistant width cap on the assistant bubble', () => {
    const wrapper = mountBubble(makeMessage({ role: 'assistant', content: 'hello' }))

    const content = wrapper.find('.assistant-content').element
    const bubble = content.parentElement

    expect(classList(bubble)).toContain('max-w-[95%]')
    expect(classList(bubble)).not.toContain('md:max-w-[90%]')
    expect(classList(bubble)).toContain('py-2')
    expect(classList(bubble)).not.toContain('py-3')
    expect(classList(bubble)).not.toContain('max-w-full')
  })

  it('keeps the same bubble open to its menu across busy states', async () => {
    const message = makeMessage({ id: 'user-surface-state' })
    const wrapper = mountBubble(message, { isNew: true })
    const surface = wrapper.get('[data-message-surface="user"]').element
    for (const status of ['sending', 'streaming', 'sent'] as const) {
      await wrapper.setProps({ message: { ...message, status } })
      expect(wrapper.get('[data-message-surface="user"]').element).toBe(surface)
    }
    wrapper.unmount()
  })

  it('marks the text a menu opens on, not the error line, and nothing in a share export', async () => {
    const message = makeMessage({
      id: 'surfaces',
      role: 'assistant',
      content: '写到一半',
      status: 'error',
      errorText: 'Error: 上游超时',
    })
    const wrapper = mountBubble(message)
    expect(wrapper.get('[data-message-surface="assistant"]').classes()).toContain('ai-bubble')
    expect(wrapper.get('[data-run-trouble]').text()).toContain('Error: 上游超时')
    expect(wrapper.findAll('[data-message-surface]')).toHaveLength(1)
    await wrapper.setProps({ hideActions: true })
    expect(wrapper.find('[data-message-surface]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('a bubble takes focus for the menu key only where there is a keyboard', () => {
    const matchMedia = window.matchMedia
    const stub = (fine: boolean) =>
      (window.matchMedia = ((query: string) => ({
        ...matchMedia(query),
        matches: query === '(pointer: fine)' ? fine : matchMedia(query).matches,
        addEventListener: () => {},
        removeEventListener: () => {},
      })) as typeof window.matchMedia)
    try {
      stub(true)
      const desktop = mountBubble(makeMessage({ id: 'fine' }))
      expect(desktop.get('[data-message-surface]').attributes('tabindex')).toBe('0')
      desktop.unmount()
      stub(false)
      const phone = mountBubble(makeMessage({ id: 'coarse' }))
      expect(phone.get('[data-message-surface]').attributes('tabindex')).toBeUndefined()
      phone.unmount()
    } finally {
      window.matchMedia = matchMedia
    }
  })

  it('a waiting reply has no menu until its first text', async () => {
    const message = makeMessage({
      id: 'waiting-surface',
      role: 'assistant',
      status: 'streaming',
      content: '',
    })
    const wrapper = mountBubble(message)
    expect(wrapper.find('[data-message-surface]').exists()).toBe(false)
    await wrapper.setProps({ message: { ...message, content: '你好' } })
    await vi.waitFor(() =>
      expect(wrapper.find('[data-message-surface="assistant"]').exists()).toBe(true)
    )
    wrapper.unmount()
  })

  it('shows a reply image with the reply, above its error, never below it', async () => {
    const wrapper = mountBubble(
      makeMessage({
        id: 'image-order',
        role: 'assistant',
        content: 'hello',
        status: 'error',
        errorText: 'x',
        images: ['data:image/png;base64,AAAA'],
      })
    )
    const order = (a: Element, b: Element) =>
      a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING
    const bubble = wrapper.get('.ai-bubble').element
    const image = wrapper.get('.images-container').element
    const error = wrapper.get('[data-run-trouble]').element
    expect(order(bubble, image)).toBeTruthy()
    expect(order(image, error)).toBeTruthy()
    // One reply: the image sits in the same surface group as the text bubble.
    expect(image.closest('.message-surface-group')).toBe(bubble.closest('.message-surface-group'))
    wrapper.unmount()
  })

  it('opens the branch bar on the layout spring as a run ends, never on mount', async () => {
    let now = 0
    let pending: FrameRequestCallback[] = []
    vi.spyOn(performance, 'now').mockImplementation(() => now)
    vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => pending.push(cb))
    vi.stubGlobal('cancelAnimationFrame', () => {})
    const observers: { callback: ResizeObserverCallback; targets: Element[] }[] = []
    vi.stubGlobal(
      'ResizeObserver',
      class {
        targets: Element[] = []
        constructor(callback: ResizeObserverCallback) {
          observers.push({ callback, targets: this.targets })
        }
        observe(target: Element) {
          this.targets.push(target)
        }
        disconnect() {}
      }
    )
    // Reports a size change to the observers watching `target`, as the browser does.
    const resized = (target: Element) => {
      for (const { callback, targets } of observers)
        if (targets.includes(target))
          callback([{ target } as ResizeObserverEntry], {} as ResizeObserver)
    }
    HTMLElement.prototype.animate = vi.fn() as unknown as HTMLElement['animate']
    const message = makeMessage({ id: 'branches-open', role: 'assistant', content: 'hello' })
    const branchInfo = {
      current: 1,
      total: 2,
      options: [
        { messageId: 1, sessionId: 's1' },
        { messageId: 2, sessionId: 's2' },
      ],
    }
    // Attached: jsdom only refreshes computed styles of elements in the document.
    const wrapper = mountBubble(message, { attachTo: document.body })
    try {
      // Mounted with it (history, a row scrolled back into view): it is just there.
      const restored = mount(MessageBubble, {
        props: { message: { ...message, id: 'restored' }, branchInfo },
        global: { plugins: [createPinia()], stubs: { MdPreview: mdPreviewStub } },
      })
      const restoredBar = restored
        .get('[aria-label="下一个分支"]')
        .element.closest('.flow-root.w-full')
      expect((restoredBar as HTMLElement).style.height).toBe('')
      restored.unmount()

      await wrapper.setProps({ branchInfo })
      const bar = wrapper
        .get('[aria-label="下一个分支"]')
        .element.closest('.flow-root.w-full') as HTMLElement
      // A run ended: the bar opens from nothing instead of pushing what follows down.
      expect(bar.style.height).toBe('0px')
      const actions = bar.firstElementChild as HTMLElement
      actions.style.height = '32px'
      resized(actions)
      const heights: number[] = []
      for (let i = 0; i < 40; i++) {
        now += 1000 / 60
        const run = pending
        pending = []
        for (const cb of run) cb(now)
        heights.push(bar.style.height ? parseFloat(bar.style.height) : 32)
      }
      const steps = heights.slice(1).map((h, i) => h - heights[i]!)
      expect(steps.find((step) => step > 0)!).toBeLessThan(32 / 6)
      expect(Math.max(...heights)).toBeLessThanOrEqual(32.25)
      expect(heights.at(-1)).toBe(32)
    } finally {
      wrapper.unmount()
      delete (HTMLElement.prototype as Partial<HTMLElement>).animate
      vi.unstubAllGlobals()
    }
  })

  it('starts the entrance on the waiting surface and keeps it through the first token', async () => {
    const initial = makeMessage({
      id: 'waiting-first-token',
      role: 'assistant',
      status: 'streaming',
      content: '',
    })
    const wrapper = mountBubble(initial, { isNew: true })
    const surface = wrapper.get('.ai-bubble').element
    expect(wrapper.find('.typing-dots').exists()).toBe(true)
    expect(surface.closest('.message-surface-enter')).not.toBeNull()
    await wrapper.setProps({ message: { ...initial, content: '你好' } })
    await vi.waitFor(() => expect(wrapper.find('.typing-dots').exists()).toBe(false))
    expect(wrapper.get('.ai-bubble').element).toBe(surface)
    expect(surface.closest('.message-surface-enter')).not.toBeNull()
    wrapper.unmount()
  })

  it('a waiting reply whose first output is a tool card keeps its surface: the dots become the card', async () => {
    HTMLElement.prototype.animate = vi.fn() as unknown as HTMLElement['animate']
    const initial = makeMessage({
      id: 'waiting-first-tool',
      role: 'assistant',
      status: 'streaming',
      content: '',
      reasoning_content: '先跑测试。',
      reasoningStatus: 'done',
    })
    const wrapper = mountBubble(initial, { isNew: true, attachTo: document.body })
    try {
      const surface = wrapper.get('.ai-bubble').element
      expect(wrapper.find('.typing-dots').exists()).toBe(true)
      await wrapper.setProps({
        message: {
          ...initial,
          tool_calls: [{ id: 'c1', name: 'exec_command', args: { cmd: 'pwd' }, status: 'running' }],
        },
      })
      await vi.waitFor(() => expect(wrapper.find('[data-tool-ids="c1"]').exists()).toBe(true))
      expect(wrapper.find('.typing-dots').exists()).toBe(false)
      // The same surface, morphing from the dots: the card does not open again inside it.
      expect(wrapper.get('.ai-bubble').element).toBe(surface)
      expect((wrapper.get('[data-tool-ids="c1"]').element as HTMLElement).style.height).toBe('')
    } finally {
      wrapper.unmount()
      delete (HTMLElement.prototype as Partial<HTMLElement>).animate
    }
  })

  it('a user turn pops from its tail corner: the bubble and its actions scale about the same point', async () => {
    const wrapper = mountBubble(makeMessage({ id: 'user-pop', role: 'user', content: 'hi' }), {
      isNew: true,
    })
    await wrapper.setProps({
      branchInfo: {
        current: 2,
        total: 2,
        options: [
          { messageId: 1, sessionId: 's1' },
          { messageId: 2, sessionId: 's2' },
        ],
      },
    })
    const bubbleLine = wrapper.get('.message-bubble-surface').element.parentElement!
    const actions = wrapper.get('[aria-label="上一个分支"]').element.parentElement!.parentElement!
    expect(bubbleLine.classList).toContain('message-surface-enter')
    expect(actions.classList).toContain('message-surface-enter')
    expect(actions.classList).toContain('message-surface-enter--below-tail')
    // The group around them no longer pops (its bottom right is under the actions).
    expect(wrapper.get('.message-surface-group').classes()).not.toContain('message-surface-enter')
    wrapper.unmount()
  })

  it('an error or images landing on a reply on screen open their space', async () => {
    HTMLElement.prototype.animate = vi.fn() as unknown as HTMLElement['animate']
    const message = makeMessage({
      id: 'late-strips',
      role: 'assistant',
      content: 'hello',
      status: 'streaming',
      images: [],
    })
    const wrapper = mountBubble(message, { attachTo: document.body })
    try {
      await wrapper.setProps({ message: { ...message, images: ['data:image/png;base64,AAAA'] } })
      const strip = wrapper.get('.images-container').element.parentElement as HTMLElement
      expect(strip.style.height).toBe('0px')
      await wrapper.setProps({
        message: {
          ...message,
          images: ['data:image/png;base64,AAAA'],
          status: 'error',
          errorText: 'x',
        },
      })
      const error = wrapper.get('.run-trouble-row').element as HTMLElement
      expect(error.style.height).toBe('0px')
    } finally {
      wrapper.unmount()
      delete (HTMLElement.prototype as Partial<HTMLElement>).animate
    }
  })

  it('renders a half-typed marker line only once the reply settles', async () => {
    const initial = makeMessage({
      id: 'partial-fence',
      role: 'assistant',
      status: 'streaming',
      content: '```go\nx\n``',
      reasoningStatus: 'thinking',
      reasoning_content: '```\ny\n`',
    })
    const wrapper = mountBubble(initial)
    const previews = () => wrapper.findAll('.md-editor-preview').map((node) => node.text())
    expect(previews()).toEqual(['```\ny', '```go\nx'])
    await wrapper.setProps({ message: { ...initial, status: 'sent', reasoningStatus: 'done' } })
    await vi.waitFor(() => expect(previews()).toEqual(['```\ny\n`', '```go\nx\n``']))
    wrapper.unmount()
  })

  it('keeps the loader visible through reasoning until the reply is ready', async () => {
    const initial = makeMessage({
      id: 'reasoning-handoff',
      role: 'assistant',
      status: 'streaming',
      content: '',
      reasoningStatus: 'thinking',
      reasoning_content: '正在检查布局。',
    })
    const wrapper = mountBubble(initial, { isNew: true })
    usePreferenceStore().secondaryLongContentAutoCollapse = true
    const surface = wrapper.get('.ai-bubble').element
    expect(wrapper.find('.typing-dots').exists()).toBe(true)
    // A new row shows the reasoning it mounts with on its first frame, opening from 0.
    await new Promise((resolve) => requestAnimationFrame(resolve))
    await nextTick()
    await wrapper.setProps({ message: { ...initial, reasoningStatus: 'done' } })
    expect(wrapper.get('.reasoning-collapse-wrapper').classes()).toContain('grid-rows-[1fr]')
    expect(wrapper.find('.typing-dots').exists()).toBe(true)
    await wrapper.setProps({
      message: { ...initial, reasoningStatus: 'done', content: '已检查。' },
    })
    await vi.waitFor(() =>
      expect(wrapper.get('.reasoning-collapse-wrapper').classes()).toContain('grid-rows-[0fr]')
    )
    expect(wrapper.get('.ai-bubble').element).toBe(surface)
    expect(wrapper.find('.typing-dots').exists()).toBe(false)
    wrapper.unmount()
  })

  it('keeps reasoning open when the reader opened it before it ended', async () => {
    const initial = makeMessage({
      id: 'reasoning-reader-open',
      role: 'assistant',
      status: 'streaming',
      content: '',
      reasoningStatus: 'thinking',
      reasoning_content: '正在检查布局。',
    })
    const wrapper = mountBubble(initial, { isNew: true })
    const prefs = usePreferenceStore()
    prefs.secondaryLongContentAutoCollapse = true
    prefs.reasoningShowHeader = true
    // A new row shows the reasoning it mounts with on its first frame, opening from 0.
    await new Promise((resolve) => requestAnimationFrame(resolve))
    await nextTick()
    const wrapperClasses = () => wrapper.get('.reasoning-collapse-wrapper').classes()
    const header = wrapper.get('.flow-root > .cursor-pointer')
    await header.trigger('click') // fold
    await header.trigger('click') // and reopen: the reader has taken over
    expect(wrapperClasses()).toContain('grid-rows-[1fr]')
    await wrapper.setProps({
      message: { ...initial, reasoningStatus: 'done', content: '已检查。' },
    })
    await vi.waitFor(() => expect(wrapper.find('.typing-dots').exists()).toBe(false))
    await new Promise((r) => setTimeout(r, 400))
    expect(wrapperClasses()).toContain('grid-rows-[1fr]')
    wrapper.unmount()
  })

  it('keeps waiting after transport completion until buffered reasoning releases the body', async () => {
    const initial = makeMessage({
      id: 'buffered-reasoning-handoff',
      role: 'assistant',
      status: 'streaming',
      content: '',
      reasoningStatus: 'thinking',
      reasoning_content: '',
    })
    const wrapper = mountBubble(initial, { isNew: true })
    const surface = wrapper.get('.ai-bubble').element
    try {
      await wrapper.setProps({
        message: {
          ...initial,
          reasoning_content: '检查布局和滚动。'.repeat(80),
        },
      })
      await wrapper.setProps({
        message: {
          ...initial,
          reasoning_content: '检查布局和滚动。'.repeat(80),
          reasoningStatus: 'done',
          status: 'sent',
          content: '检查完成。',
        },
      })
      expect(wrapper.find('.typing-dots').exists()).toBe(true)
      expect(wrapper.get('.assistant-content').text()).toBe('')
      await vi.waitFor(() => expect(wrapper.find('.typing-dots').exists()).toBe(false), {
        timeout: 5000,
      })
      expect(wrapper.get('.ai-bubble').element).toBe(surface)
      expect(wrapper.get('.assistant-content').text()).not.toBe('')
    } finally {
      wrapper.unmount()
    }
  })

  it('measures streaming height before entrance scaling and includes the border', async () => {
    const originalResizeObserver = globalThis.ResizeObserver
    const originalRequestAnimationFrame = globalThis.requestAnimationFrame
    const originalCancelAnimationFrame = globalThis.cancelAnimationFrame
    let resizeCallback: ResizeObserverCallback | null = null

    class ControllableResizeObserver implements ResizeObserver {
      observe = vi.fn()
      unobserve = vi.fn()
      disconnect = vi.fn()

      constructor(callback: ResizeObserverCallback) {
        resizeCallback = callback
      }
    }

    Object.defineProperty(globalThis, 'ResizeObserver', {
      configurable: true,
      writable: true,
      value: ControllableResizeObserver,
    })
    globalThis.requestAnimationFrame = ((callback: FrameRequestCallback) => {
      callback(0)
      return 1
    }) as typeof requestAnimationFrame
    globalThis.cancelAnimationFrame = vi.fn() as typeof cancelAnimationFrame

    try {
      const wrapper = mountBubble(
        makeMessage({
          role: 'assistant',
          status: 'streaming',
          content: '',
          tool_calls: [
            {
              id: 'tc-read',
              name: 'Read',
              status: 'running',
              args: JSON.stringify({
                file_path: '/workspace/src/components/chat/ToolCallReadView.vue',
                offset: 1,
                limit: 8,
              }),
            },
          ],
        })
      )
      await nextTick()
      await nextTick()

      const bubble = wrapper.get('.ai-bubble').element as HTMLElement
      Object.defineProperty(bubble, 'scrollHeight', { configurable: true, value: 40 })
      Object.defineProperty(bubble, 'offsetHeight', { configurable: true, value: 42 })
      bubble.getBoundingClientRect = () =>
        ({
          x: 0,
          y: 0,
          width: 200,
          height: 31.5,
          top: 0,
          right: 200,
          bottom: 31.5,
          left: 0,
          toJSON: () => ({}),
        }) as DOMRect

      expect(resizeCallback).not.toBeNull()
      const callback = resizeCallback as unknown as ResizeObserverCallback
      callback([], {} as ResizeObserver)

      expect(bubble.style.height).toBe('42px')
      wrapper.unmount()
    } finally {
      Object.defineProperty(globalThis, 'ResizeObserver', {
        configurable: true,
        writable: true,
        value: originalResizeObserver,
      })
      globalThis.requestAnimationFrame = originalRequestAnimationFrame
      globalThis.cancelAnimationFrame = originalCancelAnimationFrame
    }
  })

  it('uses the same compact vertical padding for user bubbles', () => {
    const wrapper = mountBubble(makeMessage({ role: 'user', content: 'hi' }))

    const content = wrapper.find('.user-content').element
    const bubble = content.parentElement

    expect(classList(bubble)).toContain('py-2')
    expect(classList(bubble)).not.toContain('py-3')
  })

  it('renders TodoWrite as a friendly checklist without an inline raw-view toggle', () => {
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        tool_calls: [
          {
            id: 'tc-todo',
            name: 'TodoWrite',
            status: 'done',
            args: JSON.stringify({
              todos: [
                { content: '调研当前 UI', status: 'completed' },
                { content: '实现 TodoWrite 展示', status: 'in_progress' },
                { content: '补测试', status: 'pending' },
              ],
            }),
            result: '计划已更新',
          },
        ],
      })
    )

    expect(wrapper.text()).toContain('更新计划')
    expect(wrapper.text()).toContain('调研当前 UI')
    expect(wrapper.text()).toContain('实现 TodoWrite 展示')
    expect(wrapper.text()).toContain('补测试')
    expect(wrapper.text()).not.toContain('计划已更新')
    expect(wrapper.find('button[title="查看原始数据"]').exists()).toBe(false)
  })

  it('renders the empty TodoWrite state without a boxed placeholder', () => {
    const wrapper = mount(ToolCallTodoView, {
      props: {
        todos: [],
        isStreaming: false,
      },
    })

    const emptyState = wrapper.get('.app-icon-coffee').element.parentElement
    if (!emptyState) throw new Error('Expected empty todo state row')

    expect(wrapper.text()).toContain('暂无计划项')
    expect(wrapper.find('.app-icon-coffee').exists()).toBe(true)
    expect(wrapper.find('.app-icon-square').exists()).toBe(false)
    expect(classList(emptyState)).toEqual(expect.arrayContaining(['text-meta', 'text-ink-3']))
    expect(classList(emptyState)).not.toContain('rounded-md')
    expect(classList(emptyState)).not.toContain('border')
    expect(classList(emptyState)).not.toContain('bg-muted/35')
  })

  it('falls back to the raw renderer when a final friendly payload is not usable', () => {
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        tool_calls: [
          {
            id: 'tc-todo-invalid',
            name: 'TodoWrite',
            status: 'done',
            args: 'not json',
            result: '计划已更新',
          },
        ],
      })
    )

    expect(wrapper.text()).not.toContain('更新计划')
    expect(wrapper.text()).toContain('TodoWrite')
    expect(wrapper.text()).toContain('not json')
    expect(wrapper.text()).toContain('计划已更新')
    expect(wrapper.find('button[title="查看原始数据"]').exists()).toBe(false)
  })

  it('keeps the friendly renderer after tool-call end while waiting for result', () => {
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        tool_calls: [
          {
            id: 'tc-grep-waiting-result',
            name: 'Grep',
            status: 'done',
            args: JSON.stringify({
              pattern: 'friendlyView',
              path: 'src/components/chat',
              output_mode: 'content',
            }),
          },
        ],
      })
    )

    expect(wrapper.text()).toContain('搜索关键词')
    expect(wrapper.text()).toContain('friendlyView')
    expect(wrapper.text()).toContain('src/components/chat')
    expect(wrapper.text()).not.toContain('Grep')
    expect(wrapper.find('button[title="查看原始数据"]').exists()).toBe(false)
  })

  it('renders exec_command with collapsible output and no inline raw-view toggle', async () => {
    const longStdout = [
      'collecting friendly tool tests',
      '✓ parses TodoWrite args',
      '✓ parses command args',
      '✓ keeps raw view replace-only',
      '7 tests passed',
    ].join('\n')
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        tool_calls: [
          {
            id: 'tc-exec',
            name: 'exec_command',
            status: 'done',
            args: JSON.stringify({
              cmd: 'bun run test -- src/components/chat/toolCallFriendly.test.ts',
              workdir: '/workspace/eino-flow-ui',
            }),
            result: 'Wall time: 2.4180 seconds\nProcess exited with code 0\nOutput:\n' + longStdout,
          },
        ],
      })
    )

    expect(wrapper.text()).toContain('运行命令')
    expect(wrapper.text()).toContain('bun run test -- src/components/chat/toolCallFriendly.test.ts')
    expect(wrapper.text()).toContain('# /workspace/eino-flow-ui')
    expect(wrapper.text()).toContain('7 tests passed')
    expect(wrapper.text()).not.toContain('输出')
    expect(wrapper.text()).not.toContain('退出码')
    expect(wrapper.text()).not.toContain('Wall time')
    expect(wrapper.text()).not.toContain('exec_command')
    expect(classList(wrapper.find('.assistant-content').element.parentElement)).toContain('py-2')
    const commandBlock = wrapper
      .findAll('.tool-friendly div')
      .find((node) => node.classes().includes('tool-code-well'))
    expect(commandBlock).toBeDefined()
    expect(classList(commandBlock?.element ?? null)).not.toContain('-mx-4')
    const expandOutputButton = wrapper.get('button[aria-label="展开完整输出"]')
    expect(expandOutputButton.attributes('aria-expanded')).toBe('false')
    expect(expandOutputButton.find('svg').classes()).toContain('app-icon-chevron-down')
    const collapsedOutput = expandOutputButton.element.parentElement?.firstElementChild ?? null
    expect(classList(collapsedOutput)).toEqual(
      expect.arrayContaining(['max-h-(--fold-height)', 'justify-end', 'overflow-hidden'])
    )
    expect((collapsedOutput as HTMLElement).style.maskImage).toContain('to top')
    const inputOutputDivider = wrapper.get('[data-testid="tool-well-divider"]')
    expect(inputOutputDivider.attributes('aria-hidden')).toBe('true')

    await expandOutputButton.trigger('click')

    const collapseOutputButton = wrapper.get('button[aria-label="收起命令输出"]')
    expect(collapseOutputButton.attributes('aria-expanded')).toBe('true')
    expect(collapseOutputButton.find('svg').classes()).toContain('app-icon-chevron-up')
    const expandedOutput = collapseOutputButton.element.parentElement?.firstElementChild ?? null
    expect(classList(expandedOutput)).not.toContain('max-h-(--fold-height)')
    // The height moves on the layout spring (no layout here: it is at rest at once).
    // At rest open, the output is no longer pinned to its bottom or clipped, and no
    // fade or CSS max-height transition is left on it.
    expect(classList(expandedOutput)).not.toContain('overflow-hidden')
    expect((expandedOutput as HTMLElement).style.transition).toBe('')
    expect((expandedOutput as HTMLElement).style.maxHeight).toBe('')
    expect((expandedOutput as HTMLElement).style.maskImage).toBe('')
    expect(wrapper.find('button[title="查看原始数据"]').exists()).toBe(false)
  })

  it('keeps short exec_command output expanded without an output collapse control', () => {
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        tool_calls: [
          {
            id: 'tc-exec-short',
            name: 'exec_command',
            status: 'done',
            args: JSON.stringify({ cmd: 'pwd' }),
            result:
              'Wall time: 0.0100 seconds\nProcess exited with code 0\nOutput:\n/workspace/eino-flow-ui\n',
          },
        ],
      })
    )

    expect(wrapper.text()).toContain('运行命令')
    expect(wrapper.text()).toContain('/workspace/eino-flow-ui')
    expect(wrapper.text()).not.toContain('#')
    expect(wrapper.find('button[title="展开完整输出"]').exists()).toBe(false)
  })

  it('shows a non-zero exit code and the server notes under the exec_command output', () => {
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        tool_calls: [
          {
            id: 'tc-exec-failed',
            name: 'exec_command',
            status: 'done',
            args: JSON.stringify({ cmd: 'bun run lint' }),
            result:
              'Environment auto-created: env-1 (workdir: /workspace)\n' +
              'Wall time: 3.0000 seconds\nProcess exited with code 2\nOutput:\n1 error\n',
          },
        ],
      })
    )

    const text = wrapper.get('.tool-friendly').text()
    expect(text).toContain('1 error')
    expect(text).toContain('已退出 · 退出码 2')
    expect(text).toContain('Environment auto-created: env-1 (workdir: /workspace)')
    expect(text).not.toContain('Wall time')
  })

  it('renders a tool error envelope as readable text without JSON escaping', () => {
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        tool_calls: [
          {
            id: 'tc-query-environments-error',
            name: 'query_environments',
            status: 'done',
            args: '',
            result: JSON.stringify({
              error: String.raw`Syntax error: Src:\"\", Msg:\"\"`,
            }),
          },
        ],
      })
    )

    expect(wrapper.text()).toContain('Syntax error: Src:"", Msg:""')
    expect(wrapper.text()).not.toContain('"error"')
    expect(wrapper.text()).not.toContain(String.raw`\"`)
  })

  it('collapses long exec_command input downward with expand animation', async () => {
    const command = ['echo one', 'echo two', 'echo three', 'echo four', 'echo five'].join('\n')
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        tool_calls: [
          {
            id: 'tc-exec-long-input',
            name: 'exec_command',
            status: 'done',
            args: JSON.stringify({ cmd: command, workdir: '/workspace' }),
            result: 'Wall time: 0.0100 seconds\nProcess exited with code 0\nOutput:\ndone\n',
          },
        ],
      })
    )

    expect(wrapper.text()).toContain('# /workspace')
    const expandCommandButton = wrapper.get('button[aria-label="展开完整命令"]')
    expect(expandCommandButton.attributes('aria-expanded')).toBe('false')
    expect(expandCommandButton.find('svg').classes()).toContain('app-icon-chevron-down')
    const commandFrame = expandCommandButton.element.parentElement
    expect(classList(commandFrame)).toContain('relative')
    const collapsedCommand = commandFrame?.firstElementChild
    expect(classList(collapsedCommand)).toEqual(
      expect.arrayContaining(['max-h-(--fold-height)', 'overflow-hidden'])
    )
    expect(classList(collapsedCommand)).not.toContain('justify-end')
    expect((collapsedCommand as HTMLElement).style.maskImage).toContain('to bottom')

    await expandCommandButton.trigger('click')

    const collapseCommandButton = wrapper.get('button[aria-label="收起命令"]')
    expect(collapseCommandButton.attributes('aria-expanded')).toBe('true')
    expect(collapseCommandButton.find('svg').classes()).toContain('app-icon-chevron-up')
    const expandedCommand = collapseCommandButton.element.parentElement?.firstElementChild
    expect(classList(expandedCommand)).not.toContain('max-h-(--fold-height)')
    // The height moves on the layout spring (no layout here: it is at rest at once),
    // with no CSS max-height transition and no fade left on the open block.
    expect((expandedCommand as HTMLElement).style.transition).toBe('')
    expect((expandedCommand as HTMLElement).style.maxHeight).toBe('')
    expect((expandedCommand as HTMLElement).style.maskImage).toBe('')
  })

  it('does not count the workdir comment when deciding command input collapse', () => {
    const command = ['echo one', 'echo two', 'echo three'].join('\n')
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        tool_calls: [
          {
            id: 'tc-exec-workdir-line',
            name: 'exec_command',
            status: 'done',
            args: JSON.stringify({ cmd: command, workdir: '/workspace/looks/like/a/comment' }),
            result: 'Wall time: 0.0100 seconds\nProcess exited with code 0\nOutput:\ndone\n',
          },
        ],
      })
    )

    expect(wrapper.text()).toContain('# /workspace/looks/like/a/comment')
    expect(wrapper.find('button[title="展开完整命令"]').exists()).toBe(false)
    expect(wrapper.find('button[title="展开完整输出"]').exists()).toBe(false)
  })

  it('renders the Read file preview on hover without an inline raw-view toggle', async () => {
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        tool_calls: [
          {
            id: 'tc-read',
            name: 'Read',
            status: 'done',
            args: JSON.stringify({
              file_path: '/workspace/src/components/chat/toolCallFriendly.ts',
              offset: 120,
              limit: 4,
            }),
            result: JSON.stringify({
              type: 'text',
              file_path: '/workspace/src/components/chat/toolCallFriendly.ts',
              content:
                '120\tfunction normalizeGrepMode(value: string): FriendlyGrepMode {\n' +
                '121\t  if (value === "content" || value === "count") return value\n' +
                '122\t  return "files_with_matches"\n' +
                '123\t}',
              num_lines: 4,
              start_line: 120,
              total_lines: 389,
            }),
          },
        ],
      })
    )

    expect(wrapper.text()).toContain('读取文件')
    expect(wrapper.text()).toContain('toolCallFriendly.ts')
    expect(wrapper.text()).not.toContain('/workspace/src/components/chat/toolCallFriendly.ts')
    expect(wrapper.text()).toContain('offset:120')
    expect(wrapper.text()).toContain('limit:4')
    expect(wrapper.text()).not.toContain('读取 4 行')
    expect(wrapper.text()).not.toContain('第 120-123 行')
    expect(wrapper.text()).not.toContain('L120-L123')
    expect(wrapper.text()).not.toContain('function normalizeGrepMode')
    expect(wrapper.text()).not.toContain('start_line')
    expect(wrapper.text()).not.toContain('Read')
    const previewTrigger = wrapper.get(
      '[aria-label="/workspace/src/components/chat/toolCallFriendly.ts 预览"]'
    )

    await previewTrigger.trigger('mouseenter')

    expect(wrapper.text()).toContain('function normalizeGrepMode')
    expect(wrapper.text()).toContain('return "files_with_matches"')

    await previewTrigger.trigger('mouseleave')

    await vi.waitFor(() => expect(wrapper.text()).not.toContain('function normalizeGrepMode'))
    expect(wrapper.find('button[title="查看原始数据"]').exists()).toBe(false)
  })

  it('shows no time on a Read tool header when compact tool style is disabled', async () => {
    const timestamp = new Date('2024-01-01T19:12:00').getTime()
    const expectedTime = new Date(timestamp).toLocaleTimeString([], {
      hour: '2-digit',
      minute: '2-digit',
    })
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        timestamp,
        tool_calls: [
          {
            id: 'tc-read',
            name: 'Read',
            status: 'done',
            args: JSON.stringify({
              file_path: '/workspace/src/components/chat/toolCallFriendly.ts',
            }),
            result: JSON.stringify({
              type: 'text',
              file_path: '/workspace/src/components/chat/toolCallFriendly.ts',
              content: '120\tconst value = true',
              num_lines: 1,
              start_line: 120,
            }),
          },
        ],
      })
    )

    usePreferenceStore().toolCallCompact = false
    await nextTick()

    expect(wrapper.find('.tool-friendly').text()).toContain('读取文件')
    expect(wrapper.text()).not.toContain(expectedTime)
    expect(wrapper.find('time').exists()).toBe(false)
  })

  it('shows no time on a single Edit tool header', () => {
    const timestamp = new Date('2024-01-01T14:11:00').getTime()
    const expectedTime = new Date(timestamp).toLocaleTimeString([], {
      hour: '2-digit',
      minute: '2-digit',
    })
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        timestamp,
        tool_calls: [
          {
            id: 'tc-edit',
            name: 'MultiEdit',
            status: 'done',
            args: JSON.stringify({
              file_path: '/workspace/root/tooltest/demo.py',
              edits: [
                {
                  line_number: 1,
                  old_string: 'old value',
                  new_string: 'new value',
                },
              ],
            }),
            result: 'Done',
          },
        ],
      })
    )

    const header = wrapper.get('.tool-header')
    expect(header.text()).toContain('编辑文件')
    expect(wrapper.text()).not.toContain(expectedTime)
  })

  it('merges multiple Read calls into one friendly read card', async () => {
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        tool_calls: [
          {
            id: 'tc-read-a',
            name: 'Read',
            status: 'done',
            args: JSON.stringify({
              file_path: '/workspace/src/components/chat/ToolCallReadView.vue',
              offset: 1,
              limit: 2,
            }),
            result: JSON.stringify({
              type: 'text',
              file_path: '/workspace/src/components/chat/ToolCallReadView.vue',
              content:
                '1\t<script setup lang="ts">\n' +
                "2\timport type { FriendlyReadView } from './toolCallFriendly'",
              num_lines: 2,
              start_line: 1,
              total_lines: 12,
            }),
          },
          {
            id: 'tc-read-b',
            name: 'Read',
            status: 'done',
            args: JSON.stringify({
              file_path: '/workspace/src/components/chat/toolCallFriendly.ts',
              offset: 120,
              limit: 2,
            }),
            result: JSON.stringify({
              type: 'text',
              file_path: '/workspace/src/components/chat/toolCallFriendly.ts',
              content:
                '120\tfunction normalizeGrepMode(value: string): FriendlyGrepMode {\n' +
                '121\t  if (value === "content" || value === "count") return value',
              num_lines: 2,
              start_line: 120,
              total_lines: 430,
            }),
          },
        ],
      })
    )

    expect(wrapper.text().match(/读取文件/g) ?? []).toHaveLength(1)
    expect(wrapper.text()).toContain('src/components/chat/ToolCallReadView.vue')
    expect(wrapper.text()).toContain('src/components/chat/toolCallFriendly.ts')
    expect(wrapper.text()).toContain('offset:1')
    expect(wrapper.text()).toContain('limit:2')
    expect(wrapper.text()).toContain('offset:120')
    expect(wrapper.text()).not.toContain('<script setup')
    expect(wrapper.text()).not.toContain('function normalizeGrepMode')
    expect(wrapper.find('.tool-bubble').exists()).toBe(true)
    expect(wrapper.find('.tool-friendly.tool-term').exists()).toBe(false)

    const previewTrigger = wrapper.get(
      '[aria-label="/workspace/src/components/chat/toolCallFriendly.ts 预览"]'
    )

    await previewTrigger.trigger('mouseenter')

    expect(wrapper.text()).toContain('function normalizeGrepMode')

    await previewTrigger.trigger('mouseleave')

    await vi.waitFor(() => expect(wrapper.text()).not.toContain('function normalizeGrepMode'))
    expect(wrapper.find('button[title="查看原始数据"]').exists()).toBe(false)
  })

  it('keeps grouped Read previews out of the bubble after stream-style updates', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    const pinia = createPinia()
    setActivePinia(pinia)

    const firstRead = {
      id: 'tc-read-a',
      name: 'Read',
      status: 'done' as const,
      args: JSON.stringify({
        file_path: '/workspace/src/components/chat/ToolCallReadView.vue',
        offset: 1,
        limit: 8,
      }),
      result: JSON.stringify({
        type: 'text',
        file_path: '/workspace/src/components/chat/ToolCallReadView.vue',
        content: '1\t<script setup lang="ts">',
        num_lines: 1,
        start_line: 1,
      }),
    }
    const secondRead = {
      id: 'tc-read-b',
      name: 'Read',
      status: 'done' as const,
      args: JSON.stringify({
        file_path: '/workspace/src/components/chat/toolCallFriendly.ts',
        offset: 120,
        limit: 6,
      }),
      result: JSON.stringify({
        type: 'text',
        file_path: '/workspace/src/components/chat/toolCallFriendly.ts',
        content:
          '120\tfunction normalizeGrepMode(value: string): FriendlyGrepMode {\n' +
          "121\t  if (value === 'content' || value === 'count') return value",
        num_lines: 2,
        start_line: 120,
      }),
    }

    try {
      const wrapper = mount(MessageBubble, {
        attachTo: host,
        props: {
          message: makeMessage({
            role: 'assistant',
            status: 'streaming',
            content: '',
            tool_calls: [firstRead],
          }),
          isNew: false,
        },
        global: {
          plugins: [pinia],
          stubs: { MdPreview: mdPreviewStub, Teleport: false },
        },
      })

      await wrapper.setProps({
        message: makeMessage({
          role: 'assistant',
          status: 'streaming',
          content: '',
          tool_calls: [firstRead, secondRead],
        }),
      })

      await expectHoverPreviewTeleports(
        wrapper,
        '[aria-label="/workspace/src/components/chat/toolCallFriendly.ts 预览"]'
      )

      const preview = document.body.querySelector('.fixed.z-50')
      expect(wrapper.find('.ai-bubble').element.contains(preview)).toBe(false)
      wrapper.unmount()
    } finally {
      host.remove()
      document.body.querySelectorAll('.fixed.z-50').forEach((node) => node.remove())
    }
  })

  it('renders the Write file preview on hover without an inline raw-view toggle', async () => {
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        tool_calls: [
          {
            id: 'tc-write',
            name: 'Write',
            status: 'done',
            args: JSON.stringify({
              file_path: '/workspace/src/components/chat/ToolCallWriteView.vue',
              content:
                '<script setup lang="ts">\n' +
                "import type { FriendlyWriteView } from './toolCallFriendly'\n" +
                '</script>\n',
            }),
            result: 'Created ToolCallWriteView.vue',
          },
        ],
      })
    )

    expect(wrapper.text()).toContain('写入文件')
    expect(wrapper.text()).toContain('ToolCallWriteView.vue')
    expect(wrapper.text()).toContain('+3')
    expect(wrapper.get('[data-tool-call-flip-count="added"]').attributes('data-value')).toBe('3')
    expect(wrapper.text()).not.toContain('/workspace/src/components/chat/ToolCallWriteView.vue')
    expect(wrapper.text()).not.toContain('<script setup')
    expect(wrapper.text()).not.toContain('FriendlyWriteView')
    const previewTrigger = wrapper.get(
      '[aria-label="/workspace/src/components/chat/ToolCallWriteView.vue 预览"]'
    )

    await previewTrigger.trigger('mouseenter')

    expect(wrapper.text()).toContain('<script setup')
    expect(wrapper.text()).toContain('FriendlyWriteView')

    await previewTrigger.trigger('mouseleave')
    await new Promise((resolve) => setTimeout(resolve, 150))
    await nextTick()

    await vi.waitFor(() => expect(wrapper.text()).not.toContain('<script setup'))
    expect(wrapper.find('button[title="查看原始数据"]').exists()).toBe(false)
  })

  it('merges consecutive Write calls into one friendly write card', async () => {
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        tool_calls: [
          {
            id: 'tc-write-a',
            name: 'Write',
            status: 'done',
            args: JSON.stringify({
              file_path: '/workspace/src/components/chat/ToolCallWriteView.vue',
              content:
                '<script setup lang="ts">\n' +
                "import ToolCallWriteFileView from './ToolCallWriteFileView.vue'\n" +
                '</script>',
            }),
            result: 'Created ToolCallWriteView.vue',
          },
          {
            id: 'tc-write-b',
            name: 'write_file',
            status: 'done',
            args: JSON.stringify({
              file_path: '/workspace/src/components/chat/ToolCallWriteGroupBubble.vue',
              content:
                '<script setup lang="ts">\n' +
                "import { computed, ref } from 'vue'\n" +
                '</script>',
            }),
            result: 'Created ToolCallWriteGroupBubble.vue',
          },
        ],
      })
    )

    expect(wrapper.text().match(/写入文件/g) ?? []).toHaveLength(1)
    expect(wrapper.text()).toContain('src/components/chat/ToolCallWriteView.vue')
    expect(wrapper.text()).toContain('src/components/chat/ToolCallWriteGroupBubble.vue')
    expect(wrapper.text().match(/\+3/g) ?? []).toHaveLength(2)
    expect(wrapper.findAll('[data-tool-call-flip-count="added"]')).toHaveLength(2)
    expect(wrapper.text()).not.toContain('<script setup')
    expect(wrapper.text()).not.toContain('ToolCallWriteFileView')
    expect(wrapper.find('.tool-bubble').exists()).toBe(true)
    expect(wrapper.find('.tool-friendly.tool-term').exists()).toBe(false)

    const previewTrigger = wrapper.get(
      '[aria-label="/workspace/src/components/chat/ToolCallWriteGroupBubble.vue 预览"]'
    )

    await previewTrigger.trigger('mouseenter')

    expect(wrapper.text()).toContain('<script setup')
    expect(wrapper.text()).toContain("import { computed, ref } from 'vue'")

    await previewTrigger.trigger('mouseleave')
    await new Promise((resolve) => setTimeout(resolve, 150))
    await nextTick()

    await vi.waitFor(() => expect(wrapper.text()).not.toContain('<script setup'))
    expect(wrapper.find('button[title="查看原始数据"]').exists()).toBe(false)
  })

  it('renders the MultiEdit summary and hover preview without an inline raw-view toggle', async () => {
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        tool_calls: [
          {
            id: 'tc-edit',
            name: 'MultiEdit',
            status: 'done',
            args: JSON.stringify({
              file_path: '/workspace/src/components/chat/ToolCallBubble.vue',
              edits: [
                {
                  line_number: 72,
                  old_string: 'const readView = computed(() => null)',
                  new_string:
                    'const readView = computed(() => null)\nconst editView = computed(() => null)',
                },
                {
                  line_number: 246,
                  old_string: '<Search v-else />',
                  new_string: '<PencilLine v-else-if="friendlyView.kind === \'edit\'" />',
                },
              ],
            }),
            result: 'Applied 2 edits',
          },
        ],
      })
    )

    expect(wrapper.text()).toContain('编辑文件')
    expect(wrapper.text()).toContain('src/components/chat/ToolCallBubble.vue')
    expect(wrapper.text()).toContain('+2')
    expect(wrapper.text()).toContain('-1')
    expect(wrapper.text()).not.toContain('2 处修改')
    expect(wrapper.text()).not.toContain('1 行改为 2 行')
    expect(wrapper.text()).not.toContain('1 行替换')
    expect(wrapper.text()).not.toContain('/workspace/src/components/chat/ToolCallBubble.vue')
    expect(wrapper.text()).not.toContain('72')
    expect(wrapper.text()).not.toContain('73')
    expect(wrapper.text()).not.toContain('246')
    expect(wrapper.text()).not.toContain('const readView = computed(() => null)')
    expect(wrapper.text()).not.toContain('const editView = computed(() => null)')
    expect(wrapper.text()).not.toContain('<Search v-else />')
    expect(wrapper.text()).not.toContain(
      '<PencilLine v-else-if="friendlyView.kind === \'edit\'" />'
    )
    expect(wrapper.text()).not.toContain('MultiEdit')
    const previewTrigger = wrapper.get(
      '[aria-label="src/components/chat/ToolCallBubble.vue diff 预览"]'
    )

    await previewTrigger.trigger('mouseenter')

    expect(wrapper.text()).toContain('72')
    expect(wrapper.text()).toContain('73')
    expect(wrapper.text()).toContain('246')
    expect(wrapper.text()).toContain('const readView = computed(() => null)')
    expect(wrapper.text()).toContain('const editView = computed(() => null)')
    expect(wrapper.text()).toContain('<Search v-else />')
    expect(wrapper.text()).toContain('<PencilLine v-else-if="friendlyView.kind === \'edit\'" />')

    await previewTrigger.trigger('mouseleave')
    await new Promise((resolve) => setTimeout(resolve, 150))
    await nextTick()

    await vi.waitFor(() =>
      expect(wrapper.text()).not.toContain('const readView = computed(() => null)')
    )
    await vi.waitFor(() =>
      expect(wrapper.text()).not.toContain('const editView = computed(() => null)')
    )
    expect(wrapper.find('button[title="查看原始数据"]').exists()).toBe(false)
  })

  it('renders a single streaming MultiEdit file on the header line', () => {
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        status: 'streaming',
        content: '',
        tool_calls: [
          {
            id: 'tc-edit-first',
            name: 'MultiEdit',
            status: 'running',
            args: JSON.stringify({
              file_path: '/workspace/src/components/chat/ToolCallEditView.vue',
              edits: [
                {
                  line_number: 12,
                  old_string: 'const oldValue = true',
                  new_string: 'const newValue = true',
                },
              ],
            }),
          },
        ],
      }),
      { isNew: true }
    )

    const header = wrapper.get('.tool-header')
    expect(header.text()).toContain('编辑文件')
    expect(header.get('.tool-status-tick').attributes('aria-label')).toBe('运行中')
    expect(header.text()).not.toContain('运行中')
    expect(header.text()).toContain('src/components/chat/ToolCallEditView.vue')
    expect(header.text()).toContain('+1')
    expect(header.text()).toContain('-1')
    expect(wrapper.text()).toContain('src/components/chat/ToolCallEditView.vue')
    expect(wrapper.find('[data-tool-call-file-list]').exists()).toBe(false)
  })

  it('animates the first file row when a streaming single Edit becomes an Edit group', async () => {
    const firstEdit = {
      id: 'tc-edit-first',
      name: 'MultiEdit',
      status: 'running' as const,
      args: JSON.stringify({
        file_path: '/workspace/src/components/chat/ToolCallEditView.vue',
        edits: [
          {
            line_number: 12,
            old_string: 'const oldValue = true',
            new_string: 'const newValue = true',
          },
        ],
      }),
    }
    const secondEdit = {
      id: 'tc-edit-second',
      name: 'Edit',
      status: 'running' as const,
      args: JSON.stringify({
        file_path: '/workspace/src/components/chat/toolCallFriendly.test.ts',
        line_number: 20,
        old_string: '',
        new_string: "expect(view?.kind).toBe('edit')",
      }),
    }
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        status: 'streaming',
        content: '',
        tool_calls: [firstEdit],
      })
    )

    expect(wrapper.find('[data-tool-call-file-list]').exists()).toBe(false)

    await wrapper.setProps({
      message: makeMessage({
        role: 'assistant',
        status: 'streaming',
        content: '',
        tool_calls: [{ ...firstEdit, status: 'done' as const }, secondEdit],
      }),
    })

    const list = wrapper
      .findAll('[data-tool-call-file-list]')
      .find((item) => item.element.children.length === 2)
    expect(list).toBeTruthy()
    if (!list) throw new Error('Expected the outer edit group file list')
    expect(list.attributes('data-streaming')).toBe('true')
    expect(list.attributes('data-appear')).toBe('true')
    expect(list.element.children).toHaveLength(2)
    expect(toolFileListEnterDelays(list.element)).toEqual(['0ms', '30ms'])
    expect(wrapper.text()).toContain('src/components/chat/ToolCallEditView.vue')
    expect(wrapper.text()).toContain('src/components/chat/toolCallFriendly.test.ts')
  })

  it.each(['Read', 'Write', 'Edit'])(
    'keeps the %s row mounted while completed files become a group',
    async (name) => {
      const first = {
        id: 'file-first',
        name,
        status: 'done' as const,
        args: {
          file_path: '/workspace/first.ts',
          content: 'hello',
          old_string: 'old',
          new_string: 'new',
        },
        result: 'hello',
      }
      const second = {
        ...first,
        id: 'file-second',
        args: { ...first.args, file_path: '/workspace/second.ts' },
      }
      const wrapper = mountBubble(
        makeMessage({ role: 'assistant', content: '', tool_calls: [first] })
      )
      try {
        const row = wrapper.get('[data-tool-ids="file-first"]').element
        await wrapper.setProps({
          message: makeMessage({ role: 'assistant', content: '', tool_calls: [first, second] }),
        })
        expect(wrapper.get('[data-tool-ids="file-first file-second"]').element).toBe(row)
        expect((row as HTMLElement).style.overflow).not.toBe('clip')
        const list = wrapper.get('[data-tool-call-file-list]')
        expect(list.attributes('data-streaming')).toBe('false')
        expect(list.attributes('data-animate')).toBe('true')
        expect(list.attributes('data-appear')).toBe('true')
        expect(wrapper.findAll('.tool-status-tick')).toHaveLength(1)
      } finally {
        wrapper.unmount()
      }
    }
  )

  it('keeps the edit file transition mounted before the first streaming edit row arrives', async () => {
    const wrapper = mount(ToolCallEditView, {
      props: {
        edit: makeEmptyEditView(),
        isRunning: true,
      },
    })

    const emptyList = wrapper.get('[data-tool-call-file-list]')
    expect(emptyList.attributes('data-streaming')).toBe('true')
    expect(emptyList.attributes('data-appear')).toBe('false')
    expect(wrapper.find('[aria-label*="diff 预览"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('正在解析编辑内容')

    await wrapper.setProps({
      edit: makeEditView(1, 1),
      isRunning: true,
    })

    const filledList = wrapper.get('[data-tool-call-file-list]')
    expect(filledList.attributes('data-streaming')).toBe('true')
    expect(wrapper.find('[aria-label*="diff 预览"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('src/edit.ts')
  })

  it('merges consecutive MultiEdit calls into one friendly edit card', async () => {
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        tool_calls: [
          {
            id: 'tc-edit-a',
            name: 'MultiEdit',
            status: 'done',
            args: JSON.stringify({
              file_path: '/workspace/src/components/chat/MessageBubble.layout.test.ts',
              edits: [
                {
                  line_number: 449,
                  old_string: "expect(wrapper.text()).toContain('ToolCallBubble.vue')",
                  new_string:
                    "expect(wrapper.text()).toContain('src/components/chat/ToolCallBubble.vue')",
                },
              ],
            }),
            result: 'Applied 1 edit',
          },
          {
            id: 'tc-edit-b',
            name: 'Edit',
            status: 'done',
            args: JSON.stringify({
              file_path: '/workspace/src/components/chat/toolCallFriendly.test.ts',
              line_number: 436,
              old_string: '',
              new_string:
                "expect(view?.kind).toBe('edit')\nexpect(view.edits[0].oldLines).toEqual([])",
            }),
            result: 'Applied 1 edit',
          },
        ],
      })
    )

    expect(wrapper.text().match(/编辑文件/g) ?? []).toHaveLength(1)
    expect(wrapper.text()).toContain('src/components/chat/MessageBubble.layout.test.ts')
    expect(wrapper.text()).toContain('src/components/chat/toolCallFriendly.test.ts')
    expect(wrapper.text()).toContain('+1')
    expect(wrapper.text()).toContain('-1')
    expect(wrapper.text()).toContain('+2')
    expect(wrapper.text()).toContain('-0')
    expect(wrapper.findAll('[aria-label*="diff 预览"]')).toHaveLength(2)
    expect(wrapper.find('.tool-bubble').exists()).toBe(true)
    expect(wrapper.find('.tool-friendly.tool-term').exists()).toBe(false)
    expect(wrapper.find('button[title="查看原始数据"]').exists()).toBe(false)
  })

  it('flips only the changed edit count digit while edit args stream in', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    let wrapper: VueWrapper | null = null
    try {
      wrapper = mount(ToolCallEditView, {
        props: {
          edit: makeEditView(12, 1),
          isRunning: true,
        },
      })

      await wrapper.setProps({
        edit: makeEditView(13, 1),
        isRunning: true,
      })

      const added = wrapper.get('[data-tool-call-flip-count="added"]')
      const addedDigits = added.findAll('[data-tool-call-flip-digit="added"]')
      expect(added.attributes('data-value')).toBe('13')
      expect(added.attributes('data-visible-value')).toBe('12')
      expect(addedDigits.map((digit) => digit.attributes('data-digit'))).toEqual(['1', '2'])
      expect(addedDigits.map((digit) => digit.attributes('data-target-digit'))).toEqual(['1', '3'])
      expect(addedDigits.map((digit) => digit.attributes('data-flipping'))).toEqual([
        'false',
        'true',
      ])

      const removed = wrapper.get('[data-tool-call-flip-count="removed"]')
      expect(
        removed
          .findAll('[data-tool-call-flip-digit="removed"]')
          .map((digit) => digit.attributes('data-flipping'))
      ).toEqual(['false'])

      vi.advanceTimersByTime(800)
      await nextTick()

      expect(added.attributes('data-visible-value')).toBe('13')
      expect(
        added
          .findAll('[data-tool-call-flip-digit="added"]')
          .map((digit) => digit.attributes('data-flipping'))
      ).toEqual(['false', 'false'])
    } finally {
      wrapper?.unmount()
      vi.useRealTimers()
    }
  })

  it('flips each changed edit count digit when the running count adds a new place', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    let wrapper: VueWrapper | null = null
    try {
      wrapper = mount(ToolCallEditView, {
        props: {
          edit: makeEditView(9, 0),
          isRunning: true,
        },
      })

      await wrapper.setProps({
        edit: makeEditView(10, 0),
        isRunning: true,
      })

      const addedDigits = wrapper
        .get('[data-tool-call-flip-count="added"]')
        .findAll('[data-tool-call-flip-digit="added"]')
      expect(addedDigits.map((digit) => digit.attributes('data-digit'))).toEqual([' ', '9'])
      expect(addedDigits.map((digit) => digit.attributes('data-target-digit'))).toEqual(['1', '0'])
      expect(addedDigits.map((digit) => digit.attributes('data-flipping'))).toEqual([
        'true',
        'true',
      ])
    } finally {
      wrapper?.unmount()
      vi.useRealTimers()
    }
  })

  it('drains queued edit count flips smoothly when the stream finishes mid-flip', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    let wrapper: VueWrapper | null = null
    try {
      wrapper = mount(ToolCallEditView, {
        props: {
          edit: makeEditView(1, 0),
          isRunning: true,
        },
      })

      await wrapper.setProps({
        edit: makeEditView(2, 0),
        isRunning: true,
      })

      await wrapper.setProps({
        edit: makeEditView(4, 0),
        isRunning: true,
      })

      await wrapper.setProps({
        edit: makeEditView(4, 0),
        isRunning: false,
      })

      const added = wrapper.get('[data-tool-call-flip-count="added"]')
      expect(added.attributes('data-value')).toBe('4')
      expect(added.attributes('data-visible-value')).toBe('1')
      expect(
        added
          .findAll('[data-tool-call-flip-digit="added"]')
          .map((digit) => digit.attributes('data-target-digit'))
      ).toEqual(['2'])

      vi.advanceTimersByTime(320)
      await nextTick()

      expect(added.attributes('data-visible-value')).toBe('2')
      expect(
        added
          .findAll('[data-tool-call-flip-digit="added"]')
          .map((digit) => digit.attributes('data-target-digit'))
      ).toEqual(['4'])
      expect(
        added
          .findAll('[data-tool-call-flip-digit="added"]')
          .map((digit) => digit.attributes('data-flipping'))
      ).toEqual(['true'])

      vi.advanceTimersByTime(320)
      await nextTick()

      expect(added.attributes('data-visible-value')).toBe('4')
      expect(
        added
          .findAll('[data-tool-call-flip-digit="added"]')
          .map((digit) => digit.attributes('data-flipping'))
      ).toEqual(['false'])
    } finally {
      wrapper?.unmount()
      vi.useRealTimers()
    }
  })

  it('does not flip edit count digits after the tool call stops streaming', async () => {
    const wrapper = mount(ToolCallEditView, {
      props: {
        edit: makeEditView(3, 0),
        isRunning: false,
      },
    })

    await wrapper.setProps({
      edit: makeEditView(4, 0),
      isRunning: false,
    })

    const addedDigits = wrapper
      .get('[data-tool-call-flip-count="added"]')
      .findAll('[data-tool-call-flip-digit="added"]')
    expect(addedDigits.map((digit) => digit.attributes('data-digit'))).toEqual(['4'])
    expect(addedDigits.map((digit) => digit.attributes('data-flipping'))).toEqual(['false'])
  })

  it('renders the Grep search view and hover preview without an inline raw-view toggle', async () => {
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        tool_calls: [
          {
            id: 'tc-grep',
            name: 'Grep',
            status: 'done',
            args: JSON.stringify({
              pattern: 'friendlyView',
              path: 'src/components/chat',
              glob: '*.{ts,vue}',
              output_mode: 'content',
              context: 2,
              head_limit: 20,
            }),
            result:
              'src/components/chat/ToolCallBubble.vue-52-const parsedArgs = computed(() => parseToolPayload(props.toolCall.args))\n' +
              'src/components/chat/ToolCallBubble.vue-53-const parsedResult = computed(() => parseToolPayload(props.toolCall.result))\n' +
              'src/components/chat/ToolCallBubble.vue:54:const friendlyView = computed(() =>\n' +
              'src/components/chat/ToolCallBubble.vue-55-  buildFriendlyToolView(props.toolCall.name, parsedArgs.value, parsedResult.value)\n' +
              'src/components/chat/ToolCallBubble.vue-56-)\n' +
              '--\n' +
              'src/components/chat/ToolCallBubble.vue-213-          <ToolCallCommandView\n' +
              'src/components/chat/ToolCallBubble.vue-214-          />\n' +
              'src/components/chat/ToolCallBubble.vue:215:<template v-if="friendlyView">\n' +
              'src/components/chat/ToolCallBubble.vue-216-          <ToolCallGrepView\n' +
              'src/components/chat/ToolCallBubble.vue-217-            v-else-if="grepView"\n' +
              'src/components/chat/toolCallFriendly.ts-123-  parsedArgs: unknown,\n' +
              'src/components/chat/toolCallFriendly.ts-124-  parsedResult?: unknown\n' +
              'src/components/chat/toolCallFriendly.ts:125:export function buildFriendlyToolView(\n' +
              'src/components/chat/toolCallFriendly.ts-126-): FriendlyToolView | null {\n' +
              'src/components/chat/toolCallFriendly.ts-127-  if (isTodoWriteTool(toolName)) return buildTodoWriteView(parsedArgs)',
          },
        ],
      })
    )

    expect(wrapper.text()).toContain('搜索关键词')
    expect(wrapper.text()).toContain('friendlyView')
    expect(wrapper.text()).toContain('src/components/chat')
    expect(wrapper.text()).toContain('*.{ts,vue}')
    expect(wrapper.text()).toContain('2 个文件中找到 3 处匹配项')
    expect(wrapper.text()).not.toContain('命中行')
    expect(wrapper.text()).toContain('ToolCallBubble.vue')
    expect(wrapper.text()).toContain('L54')
    expect(wrapper.text()).toContain('L215')
    expect(wrapper.text()).not.toContain('const friendlyView = computed(() =>')
    const previewTrigger = wrapper.get(
      '[aria-label="src/components/chat/ToolCallBubble.vue L54 预览"]'
    )

    await previewTrigger.trigger('mouseenter')

    expect(wrapper.text()).toContain('const friendlyView = computed(() =>')
    expect(wrapper.text()).toContain('const parsedArgs = computed')
    expect(wrapper.text()).toContain('const parsedResult = computed')
    expect(wrapper.text()).toContain('buildFriendlyToolView(props.toolCall.name')

    await previewTrigger.trigger('mouseleave')

    await vi.waitFor(() =>
      expect(wrapper.text()).not.toContain('const friendlyView = computed(() =>')
    )
    await vi.waitFor(() => expect(wrapper.text()).not.toContain('output_mode'))
    await vi.waitFor(() => expect(wrapper.text()).not.toContain('Grep'))
    expect(wrapper.find('button[title="查看原始数据"]').exists()).toBe(false)
  })

  it('renders Glob results as a friendly file list', () => {
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        tool_calls: [
          {
            id: 'tc-glob',
            name: 'Glob',
            status: 'done',
            args: JSON.stringify({
              pattern: 'src/components/chat/**/*.vue',
              path: '/workspace',
            }),
            result: JSON.stringify({
              files: [
                'src/components/chat/ToolCallBubble.vue',
                'src/components/chat/ToolCallGlobView.vue',
              ],
              numFiles: 12,
            }),
          },
        ],
      })
    )

    expect(wrapper.text()).toContain('查找文件')
    expect(wrapper.text()).toContain('src/components/chat/**/*.vue')
    expect(wrapper.text()).toContain('/workspace')
    expect(wrapper.text()).toContain('找到 12 个文件')
    expect(wrapper.text()).toContain('ToolCallBubble.vue')
    expect(wrapper.text()).toContain('ToolCallGlobView.vue')
    expect(wrapper.text()).toContain('· +10')
    expect(wrapper.text()).not.toContain('files')
    expect(wrapper.find('button[title="查看原始数据"]').exists()).toBe(false)
  })

  it('does not enable file-list slide animation for completed historical tool calls', () => {
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        tool_calls: [
          {
            id: 'tc-glob',
            name: 'Glob',
            status: 'done',
            args: JSON.stringify({
              pattern: 'src/components/chat/**/*.vue',
              path: '/workspace',
            }),
            result: JSON.stringify({
              files: [
                'src/components/chat/ToolCallBubble.vue',
                'src/components/chat/ToolCallGlobView.vue',
              ],
              numFiles: 2,
            }),
          },
        ],
      })
    )

    const list = wrapper.get('[data-tool-call-file-list]')
    expect(list.attributes('data-streaming')).toBe('false')
    expect(list.attributes('data-appear')).toBe('false')
  })

  it('enables file-list slide animation while streaming file rows are added', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    let wrapper: VueWrapper | null = null
    try {
      wrapper = mount(ToolCallGlobView, {
        props: {
          glob: makeGlobView([]),
          isRunning: true,
        },
      })

      expect(wrapper.get('[data-tool-call-file-list]').attributes('data-streaming')).toBe('true')

      await wrapper.setProps({
        glob: makeGlobView([
          'src/components/chat/ToolCallGlobView.vue',
          'src/components/chat/ToolCallListView.vue',
          'src/components/chat/ToolCallGrepView.vue',
        ]),
        isRunning: true,
      })

      expect(wrapper.text()).toContain('ToolCallGlobView.vue')
      const list = wrapper.get('[data-tool-call-file-list]')
      expect(list.attributes('data-streaming')).toBe('true')
      expect(list.attributes('data-animate')).toBe('true')
      expect(list.attributes('data-appear')).toBe('true')
      expect(toolFileListEnterDelays(list.element)).toEqual(['0ms', '30ms', '60ms'])

      await fileRowsEntered()

      await wrapper.setProps({
        isRunning: false,
      })

      expect(wrapper.get('[data-tool-call-file-list]').attributes('data-streaming')).toBe('false')
      expect(wrapper.get('[data-tool-call-file-list]').attributes('data-animate')).toBe('false')
      expect(wrapper.get('[data-tool-call-file-list]').attributes('data-appear')).toBe('false')
    } finally {
      wrapper?.unmount()
      vi.useRealTimers()
    }
  })

  it('enables Grep file-list appear when matched filenames arrive', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    let wrapper: VueWrapper | null = null
    try {
      wrapper = mount(ToolCallGrepView, {
        props: {
          grep: makeGrepFilesView([]),
          isRunning: true,
        },
      })

      await wrapper.setProps({
        grep: makeGrepFilesView([
          'src/components/chat/ToolCallGrepView.vue',
          'src/components/chat/ToolCallListView.vue',
        ]),
        isRunning: true,
      })

      const list = wrapper.get('[data-tool-call-file-list]')
      expect(wrapper.text()).toContain('ToolCallGrepView.vue')
      expect(list.attributes('data-streaming')).toBe('true')
      expect(list.attributes('data-animate')).toBe('true')
      expect(list.attributes('data-appear')).toBe('true')
      expect(toolFileListEnterDelays(list.element)).toEqual(['0ms', '30ms'])

      await fileRowsEntered()

      expect(wrapper.get('[data-tool-call-file-list]').attributes('data-streaming')).toBe('true')
      expect(wrapper.get('[data-tool-call-file-list]').attributes('data-animate')).toBe('true')
      expect(wrapper.get('[data-tool-call-file-list]').attributes('data-appear')).toBe('false')
    } finally {
      wrapper?.unmount()
      vi.useRealTimers()
    }
  })

  it('enables grouped Read file-list animation only while a read item is streaming', () => {
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        status: 'streaming',
        content: '',
        tool_calls: [
          {
            id: 'tc-read-a',
            name: 'Read',
            status: 'done',
            args: JSON.stringify({
              file_path: '/workspace/src/components/chat/ToolCallReadView.vue',
            }),
            result: JSON.stringify({
              type: 'text',
              file_path: '/workspace/src/components/chat/ToolCallReadView.vue',
              content: '1\t<script setup lang="ts">',
              num_lines: 1,
              start_line: 1,
            }),
          },
          {
            id: 'tc-read-b',
            name: 'Read',
            status: 'running',
            args: JSON.stringify({
              file_path: '/workspace/src/components/chat/toolCallFriendly.ts',
            }),
          },
        ],
      })
    )

    expect(wrapper.text()).toContain('src/components/chat/ToolCallReadView.vue')
    expect(wrapper.text()).toContain('src/components/chat/toolCallFriendly.ts')
    expect(wrapper.get('[data-tool-call-file-list]').attributes('data-streaming')).toBe('true')
    expect(wrapper.get('[data-tool-call-file-list]').attributes('data-appear')).toBe('false')
  })

  it('renders LS results as a friendly directory list', async () => {
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        tool_calls: [
          {
            id: 'tc-ls',
            name: 'LS',
            status: 'done',
            args: JSON.stringify({
              path: '/workspace/src/components/chat',
              ignore: ['node_modules', 'dist'],
            }),
            result: JSON.stringify({
              entries: [
                { name: 'messageBubble', path: 'messageBubble/', type: 'directory' },
                { name: 'ToolCallBubble.vue', path: 'ToolCallBubble.vue', type: 'file' },
              ],
              entryCount: 12,
            }),
          },
        ],
      })
    )

    expect(wrapper.text()).toContain('列出目录')
    expect(wrapper.text()).toContain('/workspace/src/components/chat')
    expect(wrapper.text()).toContain('node_modules')
    expect(wrapper.text()).toContain('dist')
    expect(wrapper.text()).toContain('messageBubble/')
    expect(wrapper.text()).toContain('ToolCallBubble.vue')
    expect(wrapper.text()).toContain('...+10，共 12 项')
    expect(wrapper.text().indexOf('...+10，共 12 项')).toBeGreaterThan(
      wrapper.text().indexOf('ToolCallBubble.vue')
    )
    expect(wrapper.text()).not.toContain('列出 12 项')
    expect(wrapper.text()).not.toContain('另有 10 项')
    expect(wrapper.text()).not.toContain('entries')
    expect(wrapper.get('[data-tool-call-file-list]').attributes('data-streaming')).toBe('false')
    expect(wrapper.get('[data-tool-call-file-list]').attributes('data-animate')).toBe('false')
    expect(wrapper.get('[data-tool-call-file-list]').attributes('data-appear')).toBe('false')
    expect(wrapper.find('button[title="查看原始数据"]').exists()).toBe(false)
  })

  it('animates LS file rows when the first directory entries arrive after completion', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    let wrapper: VueWrapper | null = null
    try {
      wrapper = mount(ToolCallListView, {
        props: {
          list: makeListView([]),
          isRunning: true,
        },
      })

      await wrapper.setProps({
        list: makeListView(['messageBubble/', 'ToolCallBubble.vue']),
        isRunning: false,
      })

      const list = wrapper.get('[data-tool-call-file-list]')
      expect(wrapper.text()).toContain('messageBubble/')
      expect(wrapper.text()).toContain('ToolCallBubble.vue')
      expect(list.attributes('data-streaming')).toBe('false')
      expect(list.attributes('data-animate')).toBe('true')
      expect(list.attributes('data-appear')).toBe('true')
      expect(toolFileListEnterDelays(list.element)).toEqual(['0ms', '30ms'])

      await fileRowsEntered()

      expect(wrapper.get('[data-tool-call-file-list]').attributes('data-streaming')).toBe('false')
      expect(wrapper.get('[data-tool-call-file-list]').attributes('data-animate')).toBe('false')
      expect(wrapper.get('[data-tool-call-file-list]').attributes('data-appear')).toBe('false')
    } finally {
      wrapper?.unmount()
      vi.useRealTimers()
    }
  })

  it('renders WebFetch results as a friendly web preview', async () => {
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        tool_calls: [
          {
            id: 'tc-webfetch',
            name: 'WebFetch',
            status: 'done',
            args: JSON.stringify({
              url: 'https://docs.example.com/friendly/tool-calls',
              prompt: '总结页面里的工具调用 UI 约定',
            }),
            result: JSON.stringify({
              title: 'Friendly tool call UI',
              code: 200,
              result:
                'Friendly tool call views should show the target, current status, and a concise result preview.',
              url: 'https://docs.example.com/friendly/tool-calls',
              bytes: 92,
            }),
          },
        ],
      })
    )

    expect(wrapper.text()).toContain('访问网页')
    expect(wrapper.text()).toContain('docs.example.com')
    expect(wrapper.text()).toContain('总结页面里的工具调用 UI 约定')
    expect(wrapper.text()).toContain('Friendly tool call UI')
    expect(wrapper.text()).toContain('Friendly tool call views should show the target')
    // Favicon candidate loading is async and covered in ToolCallWebFetchView.test.ts.
    expect(wrapper.find('img').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('HTTP 200')
    expect(wrapper.text()).not.toContain('statusCode')
    expect(wrapper.find('button[title="查看原始数据"]').exists()).toBe(false)
  })

  it('renders WebSearch results as a friendly search preview', () => {
    const wrapper = mountBubble(
      makeMessage({
        role: 'assistant',
        content: '',
        tool_calls: [
          {
            id: 'tc-websearch',
            name: 'WebSearch',
            status: 'done',
            args: JSON.stringify({
              query: 'Eino framework docs',
              allowed_domains: ['cloudwego.io'],
            }),
            result:
              'Web search results for query: "Eino framework docs"\n\n' +
              'Links: [{"title":"Eino overview","url":"https://www.cloudwego.io/docs/eino/","snippet":"Eino is a Go framework for LLM applications."}]\n\n' +
              'REMINDER: You MUST include the sources above in your response to the user using markdown hyperlinks.',
          },
        ],
      })
    )

    expect(wrapper.text()).toContain('搜索网页')
    expect(wrapper.text()).toContain('Eino framework docs')
    expect(wrapper.text()).not.toContain('query')
    expect(wrapper.text()).toContain('/cloudwego\\.io/')
    expect(wrapper.text()).not.toContain('限定')
    expect(wrapper.text()).toContain('找到 1 条结果')
    expect(wrapper.text()).toContain('Eino overview')
    expect(wrapper.text()).toContain('Eino is a Go framework for LLM applications.')
    expect(wrapper.text()).not.toContain('www.cloudwego.io')
    expect(wrapper.text()).not.toContain('REMINDER')
    expect(wrapper.text()).not.toContain('Links:')
    expect(wrapper.get('[data-tool-call-file-list]').attributes('data-streaming')).toBe('false')
    expect(wrapper.get('[data-tool-call-file-list]').attributes('data-animate')).toBe('false')
    expect(wrapper.get('[data-tool-call-file-list]').attributes('data-appear')).toBe('false')
    expect(wrapper.find('button[title="查看原始数据"]').exists()).toBe(false)
  })

  it('animates WebSearch result rows when the first results arrive after completion', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    let wrapper: VueWrapper | null = null
    try {
      wrapper = mount(ToolCallWebSearchView, {
        props: {
          webSearch: makeWebSearchView([]),
          isRunning: true,
        },
      })

      await wrapper.setProps({
        webSearch: makeWebSearchView([
          'https://www.cloudwego.io/docs/eino/',
          'https://www.cloudwego.io/docs/eino/getting_started/quick_start/',
        ]),
        isRunning: false,
      })

      const list = wrapper.get('[data-tool-call-file-list]')
      expect(wrapper.text()).toContain('Eino overview')
      expect(wrapper.text()).toContain('Eino quick start')
      expect(list.attributes('data-streaming')).toBe('false')
      expect(list.attributes('data-animate')).toBe('true')
      expect(list.attributes('data-appear')).toBe('true')
      expect(toolFileListEnterDelays(list.element)).toEqual(['0ms', '30ms'])

      await fileRowsEntered()

      expect(wrapper.get('[data-tool-call-file-list]').attributes('data-streaming')).toBe('false')
      expect(wrapper.get('[data-tool-call-file-list]').attributes('data-animate')).toBe('false')
      expect(wrapper.get('[data-tool-call-file-list]').attributes('data-appear')).toBe('false')
    } finally {
      wrapper?.unmount()
      vi.useRealTimers()
    }
  })

  it('teleports code previews outside the tool row layout tree', async () => {
    const host = document.createElement('div')
    document.body.appendChild(host)
    const mountOptions = {
      attachTo: host,
      global: {
        stubs: {
          Teleport: false,
        },
      },
    }

    try {
      const readWrapper = mount(ToolCallReadFileView, {
        ...mountOptions,
        props: {
          variant: 'row',
          read: {
            kind: 'read',
            displayName: '读取文件',
            filePath: '/workspace/src/read.ts',
            offset: '1',
            limit: '2',
            type: '',
            startLine: 1,
            numLines: 2,
            totalLines: 2,
            content: '1\tconst readValue = true',
            lines: [{ id: 'r1', lineNumber: '1', text: 'const readValue = true' }],
            unchanged: false,
          },
        },
      })
      await expectHoverPreviewTeleports(readWrapper, '[aria-label="/workspace/src/read.ts 预览"]')
      readWrapper.unmount()
      host.innerHTML = ''

      const writeWrapper = mount(ToolCallWriteFileView, {
        ...mountOptions,
        props: {
          variant: 'row',
          write: {
            kind: 'write',
            displayName: '写入文件',
            filePath: '/workspace/src/write.ts',
            fileName: 'write.ts',
            content: 'const writeValue = true',
            lineCount: 1,
            lines: [{ id: 'w1', lineNumber: '1', text: 'const writeValue = true' }],
            hasContent: true,
            resultSummary: '',
          },
        },
      })
      await expectHoverPreviewTeleports(writeWrapper, '[aria-label="/workspace/src/write.ts 预览"]')
      writeWrapper.unmount()
      host.innerHTML = ''

      const editWrapper = mount(ToolCallEditView, {
        ...mountOptions,
        props: {
          edit: {
            kind: 'edit',
            displayName: '编辑文件',
            filePath: '/workspace/src/edit.ts',
            fileName: 'edit.ts',
            editCount: 1,
            edits: [
              {
                id: 'e1',
                index: 0,
                startLine: 1,
                oldString: 'const oldValue = true',
                newString: 'const newValue = true',
                oldLines: [{ id: 'e1-old-1', lineNumber: '1', text: 'const oldValue = true' }],
                newLines: [{ id: 'e1-new-1', lineNumber: '1', text: 'const newValue = true' }],
                oldPreview: 'const oldValue = true',
                newPreview: 'const newValue = true',
                summary: '',
                replaceAll: false,
              },
            ],
            resultSummary: '',
          },
        },
      })
      await expectHoverPreviewTeleports(editWrapper, '[aria-label="src/edit.ts diff 预览"]')
      editWrapper.unmount()
      host.innerHTML = ''

      const grepWrapper = mount(ToolCallGrepView, {
        ...mountOptions,
        props: {
          grep: {
            kind: 'grep',
            displayName: '搜索关键词',
            pattern: 'grepValue',
            path: 'src',
            glob: '',
            type: '',
            mode: 'content',
            caseInsensitive: false,
            multiline: false,
            headLimit: '',
            offset: '',
            numFiles: 1,
            numMatches: 1,
            filenames: ['src/grep.ts'],
            contentMatches: [
              {
                id: 'g1',
                file: 'src/grep.ts',
                lineNumber: '12',
                text: 'const grepValue = true',
                previewLines: [
                  {
                    id: 'g1-12',
                    lineNumber: '12',
                    text: 'const grepValue = true',
                    isMatch: true,
                  },
                ],
              },
            ],
            countEntries: [],
            noMatches: false,
          },
        },
      })
      await expectHoverPreviewTeleports(grepWrapper, '[aria-label="src/grep.ts L12 预览"]')
      grepWrapper.unmount()
    } finally {
      host.remove()
      document.body.querySelectorAll('.fixed.z-50').forEach((node) => node.remove())
    }
  })
})

describe('tool detail disclosure', () => {
  const message = () =>
    makeMessage({
      role: 'assistant',
      content: '',
      tool_calls: [
        {
          id: 'tc-disclosure',
          name: 'exec_command',
          status: 'error',
          args: { cmd: 'pwd' },
          result: 'Wall time: 0.0100 seconds\nProcess exited with code 1\nOutput:\n/workspace\n',
          error: 'Command failed',
        },
      ],
    })
  it('starts collapsed with a single error strip and shows the error once when expanded', async () => {
    const wrapper = mountBubble(message(), { attachTo: document.body })
    try {
      const toggle = wrapper.get('[aria-label="展开工具详情"]')
      const details = wrapper.get('.tool-details')
      const alerts = () => wrapper.findAll('[role="alert"]')
      expect(wrapper.get('[data-status]').attributes('data-status')).toBe('error')
      expect([details.isVisible(), toggle.element.tagName]).toEqual([false, 'BUTTON'])
      expect(alerts().map((n) => [n.isVisible(), n.text()])).toEqual([[true, 'Command failed']])
      await toggle.trigger('click')
      expect([details.isVisible(), toggle.attributes('aria-expanded')]).toEqual([true, 'true'])
      expect(alerts().map((n) => [n.isVisible(), n.text()])).toEqual([[true, 'Command failed']])
      await toggle.trigger('click')
      expect(details.isVisible()).toBe(true) // Retain content during the leave transition.
      await vi.waitFor(() => expect(details.isVisible()).toBe(false))
    } finally {
      wrapper.unmount()
    }
  })
  it('keeps details expanded in the independent export theme', () => {
    const wrapper = mountBubble(message(), { themeOverride: 'light', attachTo: document.body })
    try {
      expect(wrapper.get('.tool-details').isVisible()).toBe(true)
      expect(wrapper.find('.tool-disclosure').exists()).toBe(false)
      expect(wrapper.text()).toContain('/workspace')
    } finally {
      wrapper.unmount()
    }
  })
})

describe('MessageBubble system notices', () => {
  it.each([
    [
      { type: 'background_task_input', task_id: 't', tail: 'Continue? ' } as const,
      '后台命令可能在等待输入',
    ],
    [
      { type: 'background_task', task_id: 't', status: 'failed', output: 'DONE' } as const,
      '后台任务失败',
    ],
  ])(
    'shows a recognized notice as one pill with its raw text on demand',
    (systemReminder, label) => {
      const raw = '<system-reminder>\n[SYSTEM NOTIFICATION]\nDONE\n</system-reminder>'
      const wrapper = mountBubble(
        makeMessage({ hidden: true, notice: true, content: raw, systemReminder })
      )
      const pill = wrapper.get('[data-testid="system-notice"]')
      expect(pill.get('.system-notice-label').text()).toBe(label)
      // The raw text is the message verbatim, not markdown and not escaped.
      expect(pill.get('pre').element.textContent).toBe(raw)
      expect(wrapper.find('.markdown-content').exists()).toBe(false)
    }
  )

  it('opens and closes the raw text from the pill', async () => {
    const wrapper = mountBubble(
      makeMessage({ hidden: true, content: '<todo_reminder>\nuse TodoWrite\n</todo_reminder>' })
    )
    const button = wrapper.get('[data-testid="system-notice"] button')
    const raw = wrapper.get('[data-testid="system-notice"] pre')
    expect(button.attributes('aria-expanded')).toBe('false')
    expect(button.attributes('aria-controls')).toBe(raw.attributes('id'))
    expect(raw.attributes('inert')).toBeDefined()
    expect(button.text()).toContain('查看原文')

    await button.trigger('click')
    expect(button.attributes('aria-expanded')).toBe('true')
    expect(raw.attributes('inert')).toBeUndefined()
    expect(button.text()).toContain('收起原文')

    await button.trigger('click')
    expect(button.attributes('aria-expanded')).toBe('false')
  })

  it('falls back to the escaped markdown view for text it cannot recognize', () => {
    const wrapper = mountBubble(
      makeMessage({ hidden: true, notice: true, content: 'plain <b>notice</b>' })
    )
    expect(wrapper.find('[data-testid="system-notice"]').exists()).toBe(false)
    expect(wrapper.get('.markdown-content').text()).toContain('plain &lt;b&gt;notice&lt;/b&gt;')
    expect(wrapper.text()).toContain('后台任务通知')
  })
})
