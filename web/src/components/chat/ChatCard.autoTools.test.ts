import { mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { reactive, ref, nextTick } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ChatCard from './ChatCard.vue'
import RunActivity from './RunActivity.vue'
import { STALL_MIN_SHOW_MS } from './useStallIndicator'
import { useChatStore } from '@/features/chat/stores/chatStore'
import type { Message, ToolCallState } from '@/features/chat/types'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'

vi.mock('@/features/chat/composables/useModelManagement', () => ({
  useModelManagement: () => ({ models: ref([]), getModelById: () => undefined }),
}))
vi.mock('@/features/agent', () => ({
  useAgentManagement: () => ({ agents: ref([]) }),
}))

// The tools finish motion (TOOL_DETAILS_DURATION).
const TOOL_FINISH = 260
// Enough for the typewriter to show a short reply once its step is revealed.
const TYPED = 500

function visible(wrapper: { element: Element }) {
  let el: HTMLElement | null = wrapper.element as HTMLElement
  while (el) {
    if (el.style.display === 'none') return false
    el = el.parentElement
  }
  return true
}
const running = (id: string, name = 'exec_command'): ToolCallState => ({
  id,
  name,
  status: 'running',
  args: {
    cmd: 'pwd',
    file_path: `/workspace/${id}.ts`,
    content: 'first',
    old_string: 'old',
    new_string: 'new',
  },
})
const finished = (id: string, name = 'exec_command'): ToolCallState => ({
  ...running(id, name),
  status: 'done',
  result: `${id} output`,
})
const msg = (id: string, tools: ToolCallState[], sourceMessageId?: string): Message => ({
  id,
  conversationId: 'c',
  role: 'assistant',
  content: '',
  timestamp: 1,
  status: 'sent',
  tool_calls: tools,
  ...(sourceMessageId ? { sourceMessageId } : {}),
})
const reply = (id: string, content = 'reply'): Message => ({
  ...msg(id, []),
  tool_calls: undefined,
  content,
  status: 'streaming',
})
function setup(merge: boolean, messages: Message[], isStreaming = true) {
  const pinia = createPinia()
  const store = usePreferenceStore(pinia)
  store.mergeToolCalls = merge
  const wrapper = mount(ChatCard, {
    props: { messages, isStreaming },
    global: {
      plugins: [pinia],
      stubs: {
        ToolCallDetailsTransition: { template: '<div><slot /></div>' },
        ChatInput: true,
        ModelAvatar: true,
        MdPreview: { props: ['modelValue'], template: '<p>{{modelValue}}</p>' },
      },
    },
  })
  return { wrapper, store, chatStore: useChatStore(pinia) }
}
const settle = async () => {
  await nextTick()
  await nextTick()
}
// The sequencer's wake-up fires 1ms past each done time; allow it per slot.
const advance = async (ms: number) => {
  await vi.advanceTimersByTimeAsync(ms + 2)
  await settle()
}

beforeEach(() => {
  vi.useFakeTimers({
    toFake: ['setTimeout', 'clearTimeout', 'Date', 'requestAnimationFrame', 'cancelAnimationFrame'],
  })
})
afterEach(() => {
  vi.useRealTimers()
})

it('follows a queued row when it is revealed, never against a pending gesture', async () => {
  const messages = reactive([msg('a', [finished('a')])])
  const { wrapper } = setup(false, messages)
  try {
    await settle()
    const viewport = wrapper.get('[data-keyboard-scroll]').element
    let top = 500
    Object.defineProperties(viewport, {
      scrollHeight: { configurable: true, value: 1100 },
      clientHeight: { configurable: true, value: 500 },
      scrollTop: {
        configurable: true,
        get: () => top,
        set: (value: number) => {
          top = Math.min(value, 600)
        },
      },
    })
    // Input has arrived, but its native scroll event has not: following mode
    // is still true, so checking atBottom alone would override the gesture.
    viewport.dispatchEvent(new WheelEvent('wheel', { deltaY: -30 }))
    messages.push(reply('reply', 'new reply'))
    await settle()
    expect(top).toBe(500)
    // The reader scrolls up; the queued reply's later reveal must not pull them back.
    viewport.dispatchEvent(new Event('scroll'))
    await advance(TOOL_FINISH)
    expect(wrapper.find('[data-message-id="reply"]').exists()).toBe(true)
    expect(top).toBe(500)
  } finally {
    wrapper.unmount()
  }
})

it('marks a queued row as entering when it is revealed, not when its data arrives', async () => {
  const messages = reactive([msg('a', [finished('a')])])
  const { wrapper } = setup(false, messages)
  try {
    await settle()
    messages.push(reply('reply'))
    await settle()
    expect(wrapper.find('[data-message-id="reply"]').exists()).toBe(false)
    await advance(TOOL_FINISH)
    expect(wrapper.get('[data-message-id="reply"]').attributes('data-flow-enter')).toBe('true')
  } finally {
    wrapper.unmount()
  }
})

it('keeps instant tools behind a long thought: it types out first, then they show together, then it folds', async () => {
  const thought = 'a long line of thinking '.repeat(40)
  const messages = reactive<Message[]>([
    {
      ...reply('r', ''),
      reasoning_content: thought.slice(0, 40),
      reasoningStatus: 'thinking',
    },
  ])
  const { wrapper } = setup(false, messages)
  try {
    await advance(100)
    const collapse = () => wrapper.get('.reasoning-collapse-wrapper').classes()
    // One upstream burst: the rest of the thought, its end and two instant tools.
    Object.assign(messages[0]!, {
      reasoning_content: thought,
      reasoningStatus: 'done',
      status: 'sent',
    })
    messages.push(msg('t1', [finished('t1')]), msg('t2', [finished('t2')]))
    await settle()
    const shown = (id: string) => wrapper.find(`[data-tool-ids="${id}"]`).exists()
    expect(shown('t1')).toBe(false)
    // One stream: the thought types out what it has (within the lag bound) instead of
    // skipping to its end; the tools, already final, show together the moment it is.
    for (let waited = 0; !shown('t1') && waited < 1200; waited += 50) {
      expect(collapse()).not.toContain('grid-rows-[0fr]')
      await advance(50)
    }
    expect(shown('t1')).toBe(true)
    expect(shown('t2')).toBe(true)
    // It folds a beat later, not before the tools show.
    expect(collapse()).not.toContain('grid-rows-[0fr]')
    await advance(400)
    expect(collapse()).toContain('grid-rows-[0fr]')
  } finally {
    wrapper.unmount()
  }
})

for (const merge of [false, true])
  describe(`automatic tool details, merge=${merge}`, () => {
    const details = (wrapper: ReturnType<typeof setup>['wrapper'], id: string) =>
      wrapper.get(`[data-tool-ids="${id}"] .tool-details`)

    it.each(['exec_command', 'Bash'])(
      '%s keeps long input and output folds independent of automatic details',
      async (name) => {
        const tool = running('a', name)
        tool.args = name === 'Bash' ? { command: 'pwd' } : { cmd: 'pwd' }
        const messages = reactive([msg('a', [tool])])
        const { wrapper } = setup(merge, messages)
        try {
          await settle()
          expect(visible(details(wrapper, 'a'))).toBe(true)
          const call = messages[0]!.tool_calls![0]!
          const command = Array.from({ length: 8 }, (_, i) => `echo line ${i}`).join('\n')
          call.args = name === 'Bash' ? { command } : { cmd: command }
          call.result = Array.from({ length: 8 }, (_, i) => `line ${i}`).join('\n')
          await settle()

          const folds = [
            { open: '展开完整命令', close: '收起命令', height: 'max-h-(--fold-height)' },
            { open: '展开完整输出', close: '收起命令输出', height: 'max-h-(--fold-height)' },
          ]
          for (const fold of folds) {
            const button = wrapper.get(`[aria-label="${fold.open}"]`)
            const content = button.element.parentElement!.firstElementChild!
            expect(content.classList.contains(fold.height)).toBe(true)
            await button.trigger('click')
            expect(content.classList.contains(fold.height)).toBe(false)
            await wrapper.get(`[aria-label="${fold.close}"]`).trigger('click')
            await wrapper.vm.$nextTick()
            content.dispatchEvent(new Event('transitionend'))
            await settle()
            expect(content.classList.contains(fold.height)).toBe(true)
          }

          // Stream updates preserve both folds while the outer details stay open.
          call.result += '\nlatest output'
          await settle()
          expect(visible(details(wrapper, 'a'))).toBe(true)
          for (const fold of folds) {
            const button = wrapper.get(`[aria-label="${fold.open}"]`)
            expect(button.element.parentElement!.firstElementChild!.classList).toContain(
              fold.height
            )
          }
          expect(details(wrapper, 'a').text()).toContain('latest output')

          // A reader-opened inner fold collapses again when the outer details next reopen.
          await wrapper.get('[aria-label="展开完整命令"]').trigger('click')
          call.status = 'done'
          await wrapper.setProps({ isStreaming: false })
          await settle()
          expect(visible(details(wrapper, 'a'))).toBe(false)
          await wrapper.get('.tool-disclosure').trigger('click')
          expect(visible(details(wrapper, 'a'))).toBe(true)
          expect(wrapper.get('[aria-label="展开完整命令"]').attributes('aria-expanded')).toBe(
            'false'
          )
          expect(wrapper.get('[aria-label="展开完整输出"]').attributes('aria-expanded')).toBe(
            'false'
          )
        } finally {
          wrapper.unmount()
        }
      }
    )

    it('keeps a finished tool open until its successor arrives, then folds it before the successor shows', async () => {
      const messages = reactive([msg('a', [running('a')])])
      const { wrapper } = setup(merge, messages)
      try {
        await settle()
        expect(visible(details(wrapper, 'a'))).toBe(true)
        // Live output updates in place while it runs.
        messages[0]!.tool_calls![0]!.result = 'latest live output'
        await settle()
        expect(details(wrapper, 'a').text()).toContain('latest live output')
        // Done with nothing after it yet: stays open, however long that takes.
        messages[0]!.tool_calls![0]!.status = 'done'
        await advance(10_000)
        expect(visible(details(wrapper, 'a'))).toBe(true)
        // The successor arrives: the tool folds first, the reply follows its fold.
        messages.push(reply('reply'))
        await settle()
        expect(visible(details(wrapper, 'a'))).toBe(false)
        await advance(TOOL_FINISH - 20)
        expect(wrapper.text()).not.toContain('reply')
        await advance(TYPED)
        expect(wrapper.text()).toContain('reply')
      } finally {
        wrapper.unmount()
      }
    })

    it('reveals queued instant tools together, already folded, with the reply typing behind them', async () => {
      const messages = reactive([msg('a', [running('a')])])
      const { wrapper } = setup(merge, messages)
      try {
        await settle()
        // One burst: a finishes, b and c complete instantly, the reply starts.
        Object.assign(messages[0]!.tool_calls![0]!, finished('a'))
        messages.push(msg('b', [finished('b')]), msg('c', [finished('c')]), reply('reply'))
        await settle()
        expect(wrapper.find('[data-tool-ids="b"]').exists()).toBe(false)
        await advance(TOOL_FINISH)
        expect(visible(details(wrapper, 'b'))).toBe(false)
        expect(visible(details(wrapper, 'c'))).toBe(false)
        // No appear slots for b and c: the reply types right behind them.
        await advance(TYPED)
        expect(wrapper.text()).toContain('reply')
        // Folded is not lost: a click still shows the output.
        await wrapper.get('[data-tool-ids="b"] .tool-disclosure').trigger('click')
        expect(visible(details(wrapper, 'b'))).toBe(true)
      } finally {
        wrapper.unmount()
      }
    })

    it('treats parallel tools as one group: open together, folded together after a successor', async () => {
      const messages = reactive([msg('a', [running('a')], 'm1'), msg('b', [running('b')], 'm1')])
      const { wrapper } = setup(merge, messages)
      try {
        await settle()
        expect(visible(details(wrapper, 'a'))).toBe(true)
        expect(visible(details(wrapper, 'b'))).toBe(true)
        // A sibling arriving or finishing is not a successor.
        messages[0]!.tool_calls![0]!.status = 'done'
        messages[0]!.tool_calls![0]!.result = 'a output'
        await advance(1000)
        expect(visible(details(wrapper, 'a'))).toBe(true)
        messages.push(reply('reply'))
        await advance(1000)
        // b still runs: the group holds, the reply waits.
        expect(visible(details(wrapper, 'a'))).toBe(true)
        expect(wrapper.text()).not.toContain('reply')
        messages[1]!.tool_calls![0]!.status = 'done'
        messages[1]!.tool_calls![0]!.result = 'b output'
        await settle()
        expect(visible(details(wrapper, 'a'))).toBe(false)
        expect(visible(details(wrapper, 'b'))).toBe(false)
        await advance(TOOL_FINISH - 20)
        expect(wrapper.text()).not.toContain('reply')
        await advance(TYPED)
        expect(wrapper.text()).toContain('reply')
      } finally {
        wrapper.unmount()
      }
    })

    it('hands bubbles the same open-tool set while only text changes, a new one when a tool closes', async () => {
      const messages = reactive([msg('a', [running('a')], 'm1'), msg('b', [running('b')], 'm1')])
      const { wrapper } = setup(merge, messages)
      const openSet = () =>
        wrapper.findAllComponents({ name: 'MessageBubble' })[0]!.props('autoExpandedToolIds')
      try {
        await settle()
        const open = openSet()
        expect([...(open ?? [])].sort()).toEqual(['a', 'b'])
        // Output streaming into an open tool changes no membership.
        messages[0]!.tool_calls![0]!.result = 'a output'
        await settle()
        messages[0]!.tool_calls![0]!.result = 'a output, more'
        await settle()
        expect(openSet()).toBe(open)
        // Both finish and a successor arrives: the set changes, and so does its identity.
        messages[0]!.tool_calls![0]!.status = 'done'
        messages[1]!.tool_calls![0]!.status = 'done'
        messages.push(reply('reply'))
        await settle()
        expect(openSet()).not.toBe(open)
        expect(openSet()?.size).toBe(0)
      } finally {
        wrapper.unmount()
      }
    })

    it('closes when the stream stops and preserves the legacy behavior when disabled', async () => {
      const { wrapper, store } = setup(merge, [msg('a', [finished('a')])])
      try {
        await settle()
        expect(visible(wrapper.get('.tool-details'))).toBe(true)
        await wrapper.setProps({ isStreaming: false })
        await settle()
        expect(visible(wrapper.get('.tool-details'))).toBe(false)
        store.setAutoExpandStreamingTools(false)
        await wrapper.setProps({ isStreaming: true })
        await settle()
        expect(visible(wrapper.get('.tool-details'))).toBe(false)
        await wrapper.get('.tool-disclosure').trigger('click')
        expect(visible(wrapper.get('.tool-details'))).toBe(true)
      } finally {
        wrapper.unmount()
      }
    })

    it('keeps a reader-reopened tool open through later automatic folds', async () => {
      const messages = reactive([msg('a', [finished('a')])])
      const { wrapper } = setup(merge, messages)
      try {
        await settle()
        messages.push(msg('b', [running('b')]))
        await advance(TOOL_FINISH)
        expect(visible(details(wrapper, 'a'))).toBe(false)
        await wrapper.get('[data-tool-ids="a"] .tool-disclosure').trigger('click')
        expect(visible(details(wrapper, 'a'))).toBe(true)
        // Neither another step nor the run's end overrides the reader's choice.
        messages[1]!.tool_calls![0]!.status = 'done'
        messages.push(reply('reply'))
        await advance(TOOL_FINISH)
        await wrapper.setProps({ isStreaming: false })
        await settle()
        expect(visible(details(wrapper, 'a'))).toBe(true)
      } finally {
        wrapper.unmount()
      }
    })

    it.each(['Read', 'Write', 'Edit'])(
      '%s file groups fold each file once the next one arrives',
      async (name) => {
        const messages = reactive([msg('a', [running('a', name)])])
        const { wrapper } = setup(merge, messages)
        try {
          const files = () => wrapper.findAll('[data-tool-file-details]')
          await settle()
          expect(files().map((e) => visible(e))).toEqual([true])
          Object.assign(messages[0]!.tool_calls![0]!, finished('a', name))
          messages.push(msg('b', [running('b', name)]))
          await advance(TOOL_FINISH)
          expect(files().map((e) => visible(e))).toEqual([false, true])
          messages[1]!.tool_calls![0]!.status = 'error'
          await advance(1000)
          // The failed tail has no successor yet: it stays open for reading.
          expect(files().map((e) => visible(e))).toEqual([false, true])
          await wrapper.setProps({ isStreaming: false })
          // Run completion lets the visible stall pill finish its minimum before the tool folds.
          await advance(STALL_MIN_SHOW_MS)
          expect(files().map((e) => visible(e))).toEqual([false, false])
        } finally {
          wrapper.unmount()
        }
      }
    )
  })

describe('only the live tail queues', () => {
  it('shows opened history at once: every row, nothing open', async () => {
    const messages = [
      msg('a', [finished('a')]),
      msg('b', [finished('b')]),
      { ...reply('reply'), status: 'sent' as const },
    ]
    const { wrapper } = setup(false, messages, false)
    try {
      await settle()
      expect(wrapper.findAll('[data-tool-ids]')).toHaveLength(2)
      expect(wrapper.text()).toContain('reply')
      expect(wrapper.findAll('.tool-details').some((e) => visible(e))).toBe(false)
    } finally {
      wrapper.unmount()
    }
  })

  it('snaps queued rows to their latest state when the user stops', async () => {
    const messages = reactive([msg('a', [finished('a')])])
    const { wrapper } = setup(false, messages)
    try {
      await settle()
      messages.push(msg('b', [finished('b')]), msg('c', [finished('c')]), reply('reply'))
      await settle()
      expect(wrapper.find('[data-tool-ids="c"]').exists()).toBe(false)
      wrapper.findComponent({ name: 'ChatInput' }).vm.$emit('stop')
      await settle()
      expect(wrapper.emitted('stop')).toHaveLength(1)
      expect(wrapper.find('[data-tool-ids="c"]').exists()).toBe(true)
      expect(wrapper.text()).toContain('reply')
    } finally {
      wrapper.unmount()
    }
  })

  it('snaps queued rows to their latest state when the round ends in an error', async () => {
    const messages = reactive([msg('a', [finished('a')])])
    const { wrapper } = setup(false, messages)
    try {
      await settle()
      messages.push(msg('b', [finished('b')]), msg('c', [finished('c')]))
      await settle()
      expect(wrapper.find('[data-tool-ids="c"]').exists()).toBe(false)
      messages.push({ ...reply('err', 'network down'), status: 'error' })
      await wrapper.setProps({ isStreaming: false })
      await settle()
      expect(wrapper.find('[data-tool-ids="c"]').exists()).toBe(true)
      expect(wrapper.text()).toContain('network down')
    } finally {
      wrapper.unmount()
    }
  })

  it('shows queued rows before a turn delivered mid-run, never below it', async () => {
    const messages = reactive([msg('a', [finished('a')])])
    const { wrapper } = setup(false, messages)
    try {
      await settle()
      messages.push(msg('b', [finished('b')]), msg('c', [finished('c')]))
      await settle()
      expect(wrapper.find('[data-tool-ids="c"]').exists()).toBe(false)
      messages.push({ ...reply('u', 'also check logs'), role: 'user', status: 'sent' })
      await settle()
      expect(wrapper.find('[data-tool-ids="c"]').exists()).toBe(true)
      expect(wrapper.text()).toContain('also check logs')
      const html = wrapper.html()
      expect(html.indexOf('data-tool-ids="c"')).toBeLessThan(html.indexOf('also check logs'))
    } finally {
      wrapper.unmount()
    }
  })
})

it('shows the time only as a stream separator when an automatic tool falls back to raw output', async () => {
  const entry = {
    ...running('a', 'Grep'),
    args: { pattern: 'needle', path: 'src' },
    status: 'done' as const,
    result: 'invalid result',
  }
  const { wrapper } = setup(false, [msg('a', [entry])])
  try {
    await wrapper.setProps({ isStreaming: false })
    expect(wrapper.find('.tool-header-time').exists()).toBe(false)
    expect(wrapper.findAll('[data-time-separator] time')).toHaveLength(1)
    expect(wrapper.findAll('time')).toHaveLength(1)
  } finally {
    wrapper.unmount()
  }
})

it('scopes local run timing to its conversation while retaining it across view switches', async () => {
  const { wrapper, chatStore } = setup(false, [])
  try {
    await wrapper.setProps({ conversationId: 'c' })
    const { requestId } = chatStore.beginStreamingRequest('c')
    await nextTick()
    expect(wrapper.getComponent(RunActivity).props('timing')?.requestId).toBe(requestId)
    await wrapper.setProps({ conversationId: 'other', isStreaming: false })
    expect(wrapper.getComponent(RunActivity).props('timing')).toBeNull()
    chatStore.completeStreamingRequest(requestId)
    await wrapper.setProps({ conversationId: 'c' })
    expect(wrapper.getComponent(RunActivity).props('timing')?.finishedAt).toBeDefined()
  } finally {
    wrapper.unmount()
  }
})
