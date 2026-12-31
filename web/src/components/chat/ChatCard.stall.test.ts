import { mount } from '@vue/test-utils'
import { createWireStreamHandler } from '@/features/chat/composables/wireStreamHandler'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, routerKey } from 'vue-router'
import { nextTick, reactive, ref } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ChatCard from './ChatCard.vue'
import { STREAM_STALL_DELAY } from './messageBubble/useStreamCursor'
import { STALL_MIN_SHOW_MS } from './useStallIndicator'
import { useChatStore } from '@/features/chat/stores/chatStore'
import type { Message, ToolCallState } from '@/features/chat/types'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { MOTION } from '@/shared/motion/tokens'

vi.mock('@/features/chat/composables/useModelManagement', () => ({
  useModelManagement: () => ({ models: ref([]), getModelById: () => undefined }),
}))
vi.mock('@/features/agent', () => ({
  useAgentManagement: () => ({ agents: ref([]) }),
}))

const CONV = 'c'
const user = (id: string): Message => ({
  id,
  conversationId: CONV,
  role: 'user',
  content: `question ${id}`,
  timestamp: 1,
  status: 'sent',
})
const assistant = (id: string, extra: Partial<Message> = {}): Message => ({
  id,
  conversationId: CONV,
  role: 'assistant',
  content: `answer ${id}`,
  timestamp: 2,
  status: 'sent',
  ...extra,
})
const tool = (id: string, extra: Partial<ToolCallState> = {}): ToolCallState => ({
  id,
  name: 'exec_command',
  args: { cmd: 'pwd' },
  status: 'done',
  result: 'ok',
  ...extra,
})
const toolRow = (id: string, call: ToolCallState) =>
  assistant(id, { content: '', tool_calls: [call] })

type Store = ReturnType<typeof useChatStore>
function setup(
  messages: Message[],
  options: {
    isStreaming?: boolean
    merge?: boolean
    prepare?: (store: Store) => void
  } = {}
) {
  const pinia = createPinia()
  usePreferenceStore(pinia).mergeToolCalls = options.merge ?? false
  const store = useChatStore(pinia)
  options.prepare?.(store)
  const wrapper = mount(ChatCard, {
    attachTo: document.body,
    props: { messages, conversationId: CONV, isStreaming: options.isStreaming ?? true },
    global: {
      plugins: [pinia],
      provide: { [routerKey]: createRouter({ history: createMemoryHistory(), routes: [] }) },
      stubs: {
        ToolCallDetailsTransition: { template: '<div><slot /></div>' },
        ChatInput: true,
        ModelAvatar: true,
        MdPreview: { props: ['modelValue'], template: '<p>{{ modelValue }}</p>' },
      },
    },
  })
  return { wrapper, store }
}

const settle = async () => {
  await nextTick()
  await nextTick()
}
const advance = async (ms: number) => {
  await vi.advanceTimersByTimeAsync(ms)
  await settle()
}
// Long enough for entrances and typing to finish, then a full stall delay.
const waitOutStall = () => advance(1000 + STREAM_STALL_DELAY)
const pills = (wrapper: ReturnType<typeof mount>) => wrapper.findAll('[data-stall-indicator]')
// The conversation's waiting dots (the draft's line keeps its own, still, below the rows).
const rowDots = (wrapper: ReturnType<typeof mount>) =>
  wrapper.findAll('[data-message-id] .typing-dots')
const pillIn = (wrapper: ReturnType<typeof mount>, id: string) =>
  wrapper.find(`[data-message-id="${id}"] [data-stall-indicator]`)

// Steps a frame at a time until the row mounts (the display may queue it behind
// earlier steps finishing). Returns what was on screen in the frame before.
async function untilRow(wrapper: ReturnType<typeof mount>, id: string) {
  let before = { pills: pills(wrapper).length }
  for (let i = 0; i < 500; i++) {
    if (wrapper.find(`[data-message-id="${id}"]`).exists()) return before
    before = { pills: pills(wrapper).length }
    await vi.advanceTimersByTimeAsync(4)
  }
  throw new Error(`row ${id} never mounted`)
}

let wrapper: ReturnType<typeof mount> | undefined
beforeEach(() => {
  // Advance interval ticks and performance.now() on the same clock as animation frames.
  vi.useFakeTimers()
})
afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  vi.useRealTimers()
})

describe('停顿提示：出现', () => {
  it.each([false, true])('后台通知后等待首字时显示三点（合并工具：%s）', async (merge) => {
    const messagesMap = ref<Record<string, Message[]>>({ [CONV]: [user('u1')] })
    const handler = createWireStreamHandler({
      getConversationId: () => CONV,
      messagesMap,
      mode: 'agent',
      model: 'gpt-4o',
      onRunComplete: () => {},
    })
    handler.handleEvent({ type: 'RUN_STARTED', threadId: CONV, mode: 'agent' })
    handler.handleEvent({
      type: 'TEXT_MESSAGE_CONTENT',
      messageId: 'm1',
      delta: '任务已在后台运行',
    })
    handler.handleEvent({ type: 'TEXT_MESSAGE_END', messageId: 'm1' })
    ;({ wrapper } = setup(messagesMap.value[CONV]!, { merge }))
    await waitOutStall()
    expect(rowDots(wrapper)).toHaveLength(0)

    handler.handleEvent({
      type: 'CUSTOM',
      name: 'inbox_delivered',
      value: {
        seq: 7,
        kind: 'task_notification',
        message_id: 'notice-7',
        message: { role: 'user', content: '<task-notification>任务已完成</task-notification>' },
      },
    })
    await waitOutStall()
    expect(rowDots(wrapper)).toHaveLength(1)
    expect(pills(wrapper)).toHaveLength(0)

    handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm2', delta: '结果已收到' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_END', messageId: 'm2' })
    handler.handleEvent({ type: 'RUN_FINISHED', threadId: CONV })
    await wrapper.setProps({ isStreaming: false })
    await waitOutStall()
    expect(rowDots(wrapper)).toHaveLength(0)
    expect(wrapper.text()).toContain('结果已收到')
  })

  it('a finished tool and nothing new yet: dots trail the last reply', async () => {
    ;({ wrapper } = setup([user('u1'), toolRow('t1', tool('c1'))]))
    await waitOutStall()
    expect(pills(wrapper)).toHaveLength(1)
    expect(pillIn(wrapper, 't1').exists()).toBe(true)
    expect(pillIn(wrapper, 't1').find('[role="status"]').attributes('aria-label')).toBe('正在生成')
  })

  it('a tool still executing without new output counts as stalled', async () => {
    const call = tool('c1', { status: 'done', awaitingResult: true, result: undefined })
    ;({ wrapper } = setup([user('u1'), toolRow('t1', call)]))
    await waitOutStall()
    expect(pillIn(wrapper, 't1').exists()).toBe(true)
  })

  it('text whose stream end is unknown (a reconnect missed TEXT_MESSAGE_END) counts as stalled', async () => {
    const paused = assistant('a1', { status: 'streaming', streamConnected: true })
    ;({ wrapper } = setup([user('u1'), paused]))
    await waitOutStall()
    expect(pillIn(wrapper, 'a1').exists()).toBe(true)
  })

  it('after the dots leave, the next dots wait a full stall delay of stillness', async () => {
    const reply = reactive(assistant('a1', { status: 'streaming', streamConnected: true }))
    ;({ wrapper } = setup([user('u1'), reply]))
    await waitOutStall()
    reply.content += ' more'
    // They hold their minimum, then go as the text types out: its last letter is the last change.
    let typedAt = 0
    for (let i = 0; i < 400 && !typedAt; i++) {
      await vi.advanceTimersByTimeAsync(4)
      if (wrapper.get('[data-message-id="a1"]').text().includes('more')) typedAt = Date.now()
    }
    expect(typedAt).toBeGreaterThan(0)
    expect(pills(wrapper)).toHaveLength(0)
    await advance(STREAM_STALL_DELAY - 150)
    expect(pills(wrapper)).toHaveLength(0)
    await advance(STREAM_STALL_DELAY)
    expect(pills(wrapper)).toHaveLength(1)
  })
})

describe('停顿提示：纯文字没打完不出现', () => {
  const open = (extra: Partial<Message> = {}) =>
    assistant('a1', {
      status: 'streaming',
      streamConnected: true,
      contentStreamEnded: false,
      ...extra,
    })

  it('a text reply whose stream is still open: its cursor speaks, no dots', async () => {
    ;({ wrapper } = setup([user('u1'), open()]))
    await waitOutStall()
    await advance(STREAM_STALL_DELAY * 3)
    expect(pills(wrapper)).toHaveLength(0)
  })

  it('reasoning still going: no dots', async () => {
    ;({ wrapper } = setup([
      user('u1'),
      open({ content: '', reasoning_content: '想一想', reasoningStatus: 'thinking' }),
    ]))
    await waitOutStall()
    expect(pills(wrapper)).toHaveLength(0)
  })

  it('once a text stream of an unknown round ends, the dots follow a full stall delay later', async () => {
    const reply = reactive(open())
    ;({ wrapper } = setup([user('u1'), reply]))
    await waitOutStall()
    reply.contentStreamEnded = true
    await settle()
    await advance(STREAM_STALL_DELAY - 100)
    expect(pills(wrapper)).toHaveLength(0)
    await advance(200)
    expect(pills(wrapper)).toHaveLength(1)
  })

  it('a bubble that also holds tools is not a text bubble: its open text still gets the dots', async () => {
    const messages = [
      user('u1'),
      toolRow('t1', tool('c1')),
      open({ id: 'a2', sourceMessageId: 'a2' }),
    ]
    ;({ wrapper } = setup(messages, { merge: true }))
    await waitOutStall()
    expect(pills(wrapper)).toHaveLength(1)
  })
})

describe('停顿提示：最终回复说完不出现', () => {
  // TEXT_MESSAGE_END comes once the round is out, its tool calls first.
  const ended = (id: string, round: string, extra: Partial<Message> = {}) =>
    assistant(id, {
      sourceMessageId: round,
      status: 'streaming',
      streamConnected: true,
      contentStreamEnded: true,
      ...extra,
    })
  const roundTool = (id: string, round: string, call: ToolCallState) => ({
    ...toolRow(id, call),
    sourceMessageId: round,
  })

  it('a reply whose round called no tool: the run is closing, no dots however long it takes', async () => {
    ;({ wrapper } = setup([user('u1'), roundTool('t1', 'm1', tool('c1')), ended('m2', 'm2')]))
    await waitOutStall()
    await advance(STREAM_STALL_DELAY * 4)
    expect(pills(wrapper)).toHaveLength(0)
  })

  it('a round that also called tools is not over: its tool row still gets the dots', async () => {
    ;({ wrapper } = setup([user('u1'), ended('m1', 'm1'), roundTool('t1', 'm1', tool('c1'))]))
    await waitOutStall()
    expect(pillIn(wrapper, 't1').exists()).toBe(true)
  })

  it('merged into the tools’ bubble, the final reply ends the wait too', async () => {
    const messages = reactive([user('u1'), roundTool('t1', 'm1', tool('c1'))])
    ;({ wrapper } = setup(messages, { merge: true }))
    await waitOutStall()
    expect(pills(wrapper)).toHaveLength(1)
    messages.push(ended('m2', 'm2'))
    await waitOutStall()
    await advance(STREAM_STALL_DELAY * 2)
    expect(pills(wrapper)).toHaveLength(0)
  })
})

describe('停顿提示：让位', () => {
  it('the dots hold until the next row shows, go in that frame, and later trail the new tail', async () => {
    const messages = reactive([user('u1'), toolRow('t1', tool('c1'))])
    ;({ wrapper } = setup(messages))
    await waitOutStall()
    expect(pillIn(wrapper, 't1').exists()).toBe(true)
    messages.push(toolRow('t2', tool('c2')))
    // Queued behind t1's details folding: nothing new on screen yet, the dots stay.
    expect((await untilRow(wrapper, 't2')).pills).toBe(1)
    expect(pills(wrapper)).toHaveLength(0)
    await waitOutStall()
    expect(pillIn(wrapper, 't2').exists()).toBe(true)
    expect(pills(wrapper)).toHaveLength(1)
  })

  it('new text on the last reply takes the dots away', async () => {
    const reply = reactive(assistant('a1', { status: 'streaming', streamConnected: true }))
    ;({ wrapper } = setup([user('u1'), reply]))
    await waitOutStall()
    expect(pills(wrapper)).toHaveLength(1)
    const rowText = () => wrapper!.get('[data-message-id="a1"]').element.textContent
    const before = rowText()
    reply.content += ' and more'
    for (let i = 0; i < 200 && pills(wrapper!).length; i++) await vi.advanceTimersByTimeAsync(4)
    expect(pills(wrapper)).toHaveLength(0)
    // They went as the new text started to show: in that frame the row reads differently.
    expect(rowText()).not.toBe(before)
  })

  it('the run ending takes the dots away', async () => {
    ;({ wrapper } = setup([user('u1'), toolRow('t1', tool('c1'))]))
    await waitOutStall()
    expect(pills(wrapper)).toHaveLength(1)
    await wrapper.setProps({ isStreaming: false })
    await settle()
    expect(pills(wrapper)).toHaveLength(0)
  })
})

describe('停顿提示：新内容从占位气泡展开', () => {
  const row = (wrapper: ReturnType<typeof mount>, id: string) =>
    wrapper.get(`[data-message-id="${id}"]`)
  // jsdom has no WAAPI: record what each element was asked to animate.
  let morphs: { el: Element; frames: Keyframe[] }[]
  beforeEach(() => {
    morphs = []
    HTMLElement.prototype.animate = function (frames, options) {
      morphs.push({ el: this, frames: frames as Keyframe[] })
      const ms = typeof options === 'number' ? options : Number(options?.duration ?? 0)
      return {
        finished: new Promise((resolve) => setTimeout(resolve, ms)),
        cancel() {},
        playState: 'running',
        effect: null,
      } as unknown as Animation
    }
  })
  beforeEach(() => {
    HTMLElement.prototype.getAnimations = () => []
  })
  // The shell morph writes its frames inline; its corners are what only it moves.
  let morphed: WeakSet<CSSStyleDeclaration>
  let spy: { mockRestore(): void } | undefined
  beforeEach(() => {
    morphed = new WeakSet()
    const setProperty = CSSStyleDeclaration.prototype.setProperty
    spy = vi.spyOn(CSSStyleDeclaration.prototype, 'setProperty').mockImplementation(function (
      this: CSSStyleDeclaration,
      name: string,
      ...rest
    ) {
      if (name === 'border-top-left-radius') morphed.add(this)
      return setProperty.call(this, name, ...rest)
    })
  })
  afterEach(() => {
    delete (HTMLElement.prototype as Partial<HTMLElement>).animate
    delete (HTMLElement.prototype as Partial<HTMLElement>).getAnimations
    spy?.mockRestore()
  })
  // The bubble's shell morph (the waiting-to-first-token handoff) ran on this bubble.
  const opensFrom = (bubble: Element) => morphed.has((bubble as HTMLElement).style) || undefined

  it('the next reply row takes the dots’ place: no row growth, no pop, its shell opens from them', async () => {
    const messages = reactive([user('u1'), toolRow('t1', tool('c1'))])
    ;({ wrapper } = setup(messages))
    await waitOutStall()
    messages.push(toolRow('t2', tool('c2', { status: 'running', result: undefined })))
    await untilRow(wrapper, 't2')
    await settle()
    // The trailing dots are gone and the row stands in their place: no growth, no pop.
    expect(pills(wrapper)).toHaveLength(0)
    expect(row(wrapper, 't2').attributes('data-flow-enter')).toBe('false')
    expect(row(wrapper, 't2').find('.message-surface-enter').exists()).toBe(false)
    expect(row(wrapper, 't2').find('.ai-bubble-animate').exists()).toBe(false)
    // Its shell opens from the dots' shape into its own content.
    const bubble = row(wrapper, 't2').get('.ai-bubble')
    expect(opensFrom(bubble.element)).toBeDefined()
    expect(bubble.classes()).not.toContain('waiting-state')
    expect(row(wrapper, 't2').find('[data-tool-ids="c2"]').exists()).toBe(true)
  })

  it('a text reply opens from the dots too', async () => {
    const messages = reactive([user('u1'), toolRow('t1', tool('c1'))])
    ;({ wrapper } = setup(messages))
    await waitOutStall()
    messages.push(assistant('a2', { content: 'next', status: 'streaming', streamConnected: true }))
    await untilRow(wrapper, 'a2')
    await advance(100)
    expect(pills(wrapper)).toHaveLength(0)
    expect(row(wrapper, 'a2').attributes('data-flow-enter')).toBe('false')
    expect(row(wrapper, 'a2').find('.message-surface-enter').exists()).toBe(false)
    expect(opensFrom(row(wrapper, 'a2').get('.ai-bubble').element)).toBeDefined()
  })

  it('reasoning that arrived under the dots shows as it appears, then streams on', async () => {
    const thought = 'Step 3 done, printed 1-5. Now step 4: three tools in parallel, one slow.'
    const messages = reactive([user('u1'), toolRow('t1', tool('c1'))])
    ;({ wrapper } = setup(messages))
    await waitOutStall()
    // The next round thinks while the dots still show; its row waits for them.
    const reply = reactive(
      assistant('a2', {
        content: '',
        reasoning_content: thought,
        reasoningStatus: 'thinking',
        status: 'streaming',
        streamConnected: true,
      })
    )
    messages.push(reply)
    await untilRow(wrapper, 'a2')
    await advance(50)
    const shown = () => row(wrapper!, 'a2').find('.reasoning-markdown-content').text()
    // What it had when its row came is not typed out as if it streamed in now.
    expect(shown()).toBe(thought)
    reply.reasoning_content = thought + ' More.'
    await advance(400)
    expect(shown()).toBe(thought + ' More.')
  })

  it('only the first of several rows arriving together takes them over', async () => {
    const messages = reactive([user('u1'), toolRow('t1', tool('c1'))])
    ;({ wrapper } = setup(messages))
    await waitOutStall()
    messages.push(toolRow('t2', tool('c2')), toolRow('t3', tool('c3')))
    await untilRow(wrapper, 't2')
    await untilRow(wrapper, 't3')
    await settle()
    expect(opensFrom(row(wrapper, 't2').get('.ai-bubble').element)).toBeDefined()
    expect(opensFrom(row(wrapper, 't3').get('.ai-bubble').element)).toBeUndefined()
  })

  it('without the dots on screen, a new row enters as before', async () => {
    const messages = reactive([user('u1'), toolRow('t1', tool('c1'))])
    ;({ wrapper } = setup(messages))
    await untilRow(wrapper, 't1')
    await advance(100)
    expect(pills(wrapper)).toHaveLength(0)
    messages.push(toolRow('t2', tool('c2')))
    await untilRow(wrapper, 't2')
    await settle()
    expect(row(wrapper, 't2').attributes('data-flow-enter')).toBe('true')
    expect(opensFrom(row(wrapper, 't2').get('.ai-bubble').element)).toBeUndefined()
  })

  it('a user turn delivered while the dots show does not take them over: they fold away', async () => {
    const messages = reactive([user('u1'), toolRow('t1', tool('c1'))])
    ;({ wrapper } = setup(messages))
    await waitOutStall()
    messages.push(user('u2'))
    await untilRow(wrapper, 'u2')
    expect(row(wrapper, 'u2').attributes('data-flow-enter')).toBe('true')
    const fold = morphs.find((m) => m.el.hasAttribute('data-stall-indicator'))
    expect(fold?.frames.at(-1)).toMatchObject({ height: '0px', opacity: 0 })
  })

  it('the run ending with no output after the dots folds them away', async () => {
    ;({ wrapper } = setup([user('u1'), toolRow('t1', tool('c1'))]))
    await waitOutStall()
    await wrapper.setProps({ isStreaming: false })
    await settle()
    // Still the last row: the dots fold into the bubble above, then go.
    const fold = morphs.find((m) => m.el.hasAttribute('data-stall-indicator'))
    expect(fold?.frames.at(-1)).toMatchObject({ height: '0px', opacity: 0 })
    // The fold runs its whole layout spring before the dots go.
    await advance(MOTION.layout.duration + 20)
    expect(pills(wrapper)).toHaveLength(0)
  })

  // Parallel calls close together at the round's end, sealing their rows while they
  // still wait behind the reasoning typing out.
  it('tool calls queued behind reasoning keep the dots, then open from them', async () => {
    const messagesMap = ref<Record<string, Message[]>>({ [CONV]: [user('u1')] })
    const handler = createWireStreamHandler({
      getConversationId: () => CONV,
      messagesMap,
      mode: 'agent',
      model: 'gpt-4o',
      onRunComplete: () => {},
    })
    handler.handleEvent({ type: 'RUN_STARTED', threadId: CONV, mode: 'agent' })
    ;({ wrapper } = setup(messagesMap.value[CONV]!))
    await settle()
    handler.handleEvent({ type: 'REASONING_START', messageId: 'm1' })
    handler.handleEvent({
      type: 'REASONING_MESSAGE_START',
      messageId: 'm1:reasoning',
      role: 'reasoning',
    })
    handler.handleEvent({
      type: 'REASONING_MESSAGE_CONTENT',
      messageId: 'm1:reasoning',
      delta: '这个问题有时效性，先搜索最新的信息再回答。'.repeat(4),
    })
    handler.handleEvent({ type: 'REASONING_MESSAGE_END', messageId: 'm1:reasoning' })
    handler.handleEvent({ type: 'REASONING_END', messageId: 'm1' })
    for (const id of ['c1', 'c2']) {
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: id,
        toolCallName: 'WebSearch',
        parentMessageId: 'm1',
      })
      handler.handleEvent({ type: 'TOOL_CALL_ARGS', toolCallId: id, delta: '{"query":"q"}' })
    }
    for (const id of ['c1', 'c2']) handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: id })
    await settle()
    const dots = wrapper.get('.ai-bubble .typing-dots').element.closest('.ai-bubble')!
    let shown = false
    for (let i = 0; i < 1000 && !shown; i++) {
      await vi.advanceTimersByTimeAsync(4)
      shown = wrapper.find('[data-tool-ids="c1"]').exists()
      // Until the first call shows, its shell keeps the dots.
      if (!shown) expect(dots.querySelector('.typing-dots')).not.toBeNull()
    }
    expect(shown).toBe(true)
    await settle()
    // The same shell opens from the dots into the card: no pop of its own.
    const shell = wrapper.get('[data-tool-ids="c1"]').element.closest('.ai-bubble')!
    expect(shell).toBe(dots)
    expect(opensFrom(shell)).toBeDefined()
    expect(shell.classList.contains('ai-bubble-animate')).toBe(false)
  })

  it('a row taking the dots over removes them at once, without folding', async () => {
    const messages = reactive([user('u1'), toolRow('t1', tool('c1'))])
    ;({ wrapper } = setup(messages))
    await waitOutStall()
    messages.push(toolRow('t2', tool('c2')))
    await untilRow(wrapper, 't2')
    expect(pills(wrapper)).toHaveLength(0)
    expect(morphs.some((m) => m.el.hasAttribute('data-stall-indicator'))).toBe(false)
  })
})

describe('停顿提示：最短显示 600ms，积压等它离场', () => {
  // Steps until the dots first show; returns that moment on the test clock.
  async function untilDots(wrapper: ReturnType<typeof mount>) {
    for (let i = 0; i < 1000; i++) {
      if (pills(wrapper).length) return Date.now()
      await vi.advanceTimersByTimeAsync(4)
    }
    throw new Error('the dots never showed')
  }
  const cardText = (wrapper: ReturnType<typeof mount>, id: string) =>
    wrapper.get(`[data-message-id="${id}"]`).text()

  it('a reply right after the dots appear waits until they have shown 600ms, then opens from them', async () => {
    const messages = reactive([user('u1'), toolRow('t1', tool('c1'))])
    ;({ wrapper } = setup(messages))
    const shownAt = await untilDots(wrapper)
    await advance(100)
    messages.push(toolRow('t2', tool('c2')))
    await advance(STALL_MIN_SHOW_MS - 200)
    expect(wrapper.find('[data-message-id="t2"]').exists()).toBe(false)
    expect(pills(wrapper)).toHaveLength(1)
    await untilRow(wrapper, 't2')
    expect(Date.now() - shownAt).toBeGreaterThanOrEqual(STALL_MIN_SHOW_MS)
    expect(wrapper.get('[data-message-id="t2"]').attributes('data-flow-enter')).toBe('false')
    expect(pills(wrapper)).toHaveLength(0)
  })

  it('output into the same card waits out their minimum, then plays as they fold', async () => {
    const running = reactive(
      tool('c1', { status: 'done', awaitingResult: true, result: undefined })
    )
    const messages = reactive([user('u1'), { ...toolRow('t1', running), tool_calls: [running] }])
    ;({ wrapper } = setup(messages))
    const shownAt = await untilDots(wrapper)
    const before = cardText(wrapper, 't1')
    running.awaitingResult = false
    running.result = 'RESULT-LANDED'
    await advance(STALL_MIN_SHOW_MS - 100)
    expect(cardText(wrapper, 't1')).toBe(before)
    expect(pills(wrapper)).toHaveLength(1)
    // Shown long enough: the result plays, and its landing takes the dots away.
    await advance(150)
    expect(Date.now() - shownAt).toBeGreaterThanOrEqual(STALL_MIN_SHOW_MS)
    expect(cardText(wrapper, 't1')).toContain('RESULT-LANDED')
    expect(pills(wrapper)).toHaveLength(0)
  })

  it('a reply and the run ending right after it, within their minimum: the reply still opens from them', async () => {
    const messages = reactive([user('u1'), toolRow('t1', tool('c1'))])
    ;({ wrapper } = setup(messages))
    await untilDots(wrapper)
    await advance(100)
    messages.push(assistant('a2', { content: 'done', status: 'sent', contentStreamEnded: true }))
    await wrapper.setProps({ isStreaming: false })
    expect((await untilRow(wrapper, 'a2')).pills).toBe(1)
    expect(wrapper.get('[data-message-id="a2"]').attributes('data-flow-enter')).toBe('false')
    expect(pills(wrapper)).toHaveLength(0)
  })

  it('the run ending right after the dots appear: they still show 600ms, then fold', async () => {
    ;({ wrapper } = setup([user('u1'), toolRow('t1', tool('c1'))]))
    await untilDots(wrapper)
    await advance(50)
    await wrapper.setProps({ isStreaming: false })
    await advance(STALL_MIN_SHOW_MS - 150)
    expect(pills(wrapper)).toHaveLength(1)
    await advance(200)
    expect(pills(wrapper)).toHaveLength(0)
  })

  it('a question arriving while they show is output too: they still show 600ms first', async () => {
    const messages = reactive([user('u1'), toolRow('t1', tool('c1'))])
    ;({ wrapper } = setup(messages))
    const shownAt = await untilDots(wrapper)
    messages.push(
      toolRow(
        't2',
        tool('c2', {
          name: 'AskUserQuestion',
          result: undefined,
          awaitingResult: true,
          meta: { askUser: { status: 'pending' } },
        })
      )
    )
    await advance(STALL_MIN_SHOW_MS / 2)
    expect(pills(wrapper)).toHaveLength(1)
    expect(wrapper.find('[data-message-id="t2"]').exists()).toBe(false)
    await untilRow(wrapper, 't2')
    expect(Date.now() - shownAt).toBeGreaterThanOrEqual(STALL_MIN_SHOW_MS)
  })

  it('compaction starting while they show: they still show 600ms, then fold', async () => {
    let timing: { phase?: string } | undefined
    ;({ wrapper } = setup([user('u1'), toolRow('t1', tool('c1'))], {
      prepare: (store) => {
        timing = store.beginRunProbe(CONV)
      },
    }))
    await untilDots(wrapper)
    timing!.phase = 'compacting'
    await advance(STALL_MIN_SHOW_MS / 2)
    expect(pills(wrapper)).toHaveLength(1)
    await advance(STALL_MIN_SHOW_MS / 2 + 50)
    expect(pills(wrapper)).toHaveLength(0)
  })

  it('an image landing while they show waits out their minimum, then takes them away', async () => {
    const reply = reactive(
      assistant('a1', { status: 'streaming', streamConnected: true, images: [] as string[] })
    )
    ;({ wrapper } = setup([user('u1'), reply]))
    await untilDots(wrapper)
    reply.images!.push('data:image/png;base64,AAAA')
    await advance(STALL_MIN_SHOW_MS / 2)
    expect(wrapper.find('[data-testid="chat-image-list"] img').exists()).toBe(false)
    await advance(STALL_MIN_SHOW_MS)
    expect(wrapper.find('[data-testid="chat-image-list"] img').exists()).toBe(true)
    expect(pills(wrapper)).toHaveLength(0)
  })

  it('arguments streaming into a field the card does not show: the dots stay up, no loop', async () => {
    // A command tool's card shows `cmd`; this call streams a file field it never shows.
    const call = reactive(
      tool('c1', {
        status: 'running',
        result: undefined,
        args: '{"file_path":"/w/a.ts","content":"',
      })
    )
    ;({ wrapper } = setup([
      user('u1'),
      { ...toolRow('t1', call), status: 'streaming', streamConnected: true, tool_calls: [call] },
    ]))
    let shows = 0
    let was = false
    for (let i = 0; i < 80; i++) {
      call.args = `${call.args}line ${i} `
      for (let k = 0; k < 10; k++) {
        await vi.advanceTimersByTimeAsync(10)
        const on = pills(wrapper).length > 0
        if (on && !was) shows++
        was = on
      }
    }
    expect(shows).toBe(1)
    expect(pills(wrapper)).toHaveLength(1)
  })

  // The tool's round ends (TOOL_CALL_END) while it still runs: only its lamp changes.
  it.each([
    ['within their minimum', 100],
    ['after their minimum', STALL_MIN_SHOW_MS + 500],
  ])('a change that never reaches the screen leaves them up (%s)', async (_, after) => {
    const running = reactive(tool('c1', { status: 'running', result: undefined }))
    ;({ wrapper } = setup([user('u1'), { ...toolRow('t1', running), tool_calls: [running] }]))
    await untilDots(wrapper)
    await advance(after)
    running.status = 'done'
    running.awaitingResult = true
    await advance(STALL_MIN_SHOW_MS + 5000)
    expect(pillIn(wrapper, 't1').exists()).toBe(true)
    // The result landing in the card is what takes them away.
    running.awaitingResult = false
    running.result = 'RESULT-LANDED'
    await advance(100)
    expect(cardText(wrapper, 't1')).toContain('RESULT-LANDED')
    expect(pills(wrapper)).toHaveLength(0)
  })

  it('card output arriving first, then a reply of its own: the reply still opens from them', async () => {
    const running = reactive(
      tool('c1', { status: 'done', awaitingResult: true, result: undefined })
    )
    const messages = reactive([user('u1'), { ...toolRow('t1', running), tool_calls: [running] }])
    ;({ wrapper } = setup(messages))
    await untilDots(wrapper)
    running.awaitingResult = false
    running.result = 'RESULT-LANDED'
    await settle()
    messages.push(toolRow('t2', tool('c2')))
    expect((await untilRow(wrapper, 't2')).pills).toBe(1)
    expect(wrapper.get('[data-message-id="t2"]').attributes('data-flow-enter')).toBe('false')
    expect(pills(wrapper)).toHaveLength(0)
  })

  it('the stream dropping takes them away at once, without waiting the 600ms', async () => {
    let timing: { reconnecting?: boolean } | undefined
    ;({ wrapper } = setup([user('u1'), toolRow('t1', tool('c1'))], {
      prepare: (store) => {
        timing = store.beginRunProbe(CONV)
      },
    }))
    await untilDots(wrapper)
    await advance(50)
    timing!.reconnecting = true
    await settle()
    expect(pills(wrapper)).toHaveLength(0)
  })
})

describe('停顿提示：不出现', () => {
  const stalledTail = () => [user('u1'), toolRow('t1', tool('c1'))]

  it('no stream: a settled conversation or a run followed only by activity', async () => {
    ;({ wrapper } = setup(stalledTail(), { isStreaming: false }))
    await waitOutStall()
    expect(pills(wrapper)).toHaveLength(0)
  })

  it('a question is waiting on the reader', async () => {
    const asking = tool('c1', {
      name: 'AskUserQuestion',
      result: undefined,
      awaitingResult: true,
      meta: { askUser: { status: 'pending' } },
    })
    ;({ wrapper } = setup([user('u1'), toolRow('t1', asking)]))
    await waitOutStall()
    expect(pills(wrapper)).toHaveLength(0)
  })

  it('the stream dropped and is reconnecting', async () => {
    ;({ wrapper } = setup(stalledTail(), {
      prepare: (store) => {
        store.beginRunProbe(CONV).reconnecting = true
      },
    }))
    await waitOutStall()
    expect(pills(wrapper)).toHaveLength(0)
  })

  it('the context is being compacted', async () => {
    ;({ wrapper } = setup(stalledTail(), {
      prepare: (store) => {
        store.beginRunProbe(CONV).phase = 'compacting'
      },
    }))
    await waitOutStall()
    expect(pills(wrapper)).toHaveLength(0)
  })

  it('a provider retry is being announced', async () => {
    const retrying = toolRow('t1', tool('c1'))
    retrying.retryInfo = { reason: 'request_failed', attempt: 1, max_retries: 3 }
    ;({ wrapper } = setup([user('u1'), retrying]))
    await waitOutStall()
    expect(pills(wrapper)).toHaveLength(0)
  })

  it('keeps trailing waiting dots continuously when slow-TTFT or switched arrives dynamically', async () => {
    const messages = reactive([user('u1'), toolRow('t1', tool('c1'))])
    ;({ wrapper } = setup(messages))
    await waitOutStall()
    // Past STALL_MIN_SHOW_MS so any spurious outputChanges immediately departs the pill.
    await advance(STALL_MIN_SHOW_MS + 50)
    expect(pills(wrapper)).toHaveLength(1)

    messages[1]!.retryInfo = { reason: 'slow_ttft' }
    messages[1]!.trouble = {
      state: 'retrying',
      channel: 'A',
      slowTtftSec: 20,
      switchable: true,
      attempts: [],
    }
    await settle()
    await Promise.resolve()
    await settle()
    expect(pills(wrapper)).toHaveLength(1)
    const slowLine = wrapper.get('[data-run-trouble]')
    expect(
      pills(wrapper)[0]!.element.compareDocumentPosition(slowLine.element) &
        Node.DOCUMENT_POSITION_FOLLOWING
    ).toBeTruthy()

    messages[1]!.retryInfo = undefined
    messages[1]!.trouble = {
      state: 'switched',
      from: 'A',
      channel: 'B',
      attempts: [{ at: Date.now(), channel: 'A', error: '503' }],
    }
    await settle()
    await Promise.resolve()
    await settle()
    expect(pills(wrapper)).toHaveLength(1)
    expect(wrapper.get('[data-run-trouble]').text()).toContain('已从 A 切换到 B')
  })

  it('a complete live reply that mounts after run end opens from the waiting dots', async () => {
    const reply = assistant('a1', {
      // Persistence can assign an id before the first paint; animation follows
      // the stream lifecycle marker instead of guessing from dbId.
      dbId: 42,
      content: 'complete live answer',
      contentStreamEnded: true,
      status: 'sent',
    })
    ;({ wrapper } = setup([user('u1'), reply], { isStreaming: false }))
    await settle()

    const row = wrapper.get('[data-message-id="a1"]')
    expect(row.find('.typing-dots').exists()).toBe(true)
    expect(row.text()).not.toContain('complete live answer')

    await advance(16)
    expect(row.find('.typing-dots').exists()).toBe(false)
    // Complete before the reader saw it: it appears whole, not typed out as if streaming.
    expect(row.text()).toContain('complete live answer')
  })

  it('that reply mounting again shows finished: the stream marker stays on it', async () => {
    const reply = assistant('a1', {
      content: 'complete live answer',
      contentStreamEnded: true,
      status: 'sent',
    })
    ;({ wrapper } = setup([user('u1'), reply], { isStreaming: false }))
    await advance(1000)
    expect(wrapper.get('[data-message-id="a1"]').text()).toContain('complete live answer')
    wrapper.unmount()

    // A virtualized row unmounts once the reader scrolls far away, and mounts again.
    ;({ wrapper } = setup([user('u1'), reply], { isStreaming: false }))
    await settle()
    const row = wrapper.get('[data-message-id="a1"]')
    expect(row.find('.typing-dots').exists()).toBe(false)
    expect(row.text()).toContain('complete live answer')
  })

  it('a reply merged into a mounted tools’ bubble also shows finished when it mounts again', async () => {
    const messages = reactive([user('u1'), toolRow('t1', tool('c1'))])
    ;({ wrapper } = setup(messages, { merge: true }))
    await advance(1000)
    messages.push(
      assistant('a2', { content: 'merged answer', contentStreamEnded: true, status: 'sent' })
    )
    await advance(1000)
    expect(wrapper.get('[data-message-id="t1"]').text()).toContain('merged answer')
    wrapper.unmount()
    ;({ wrapper } = setup(messages, { merge: true, isStreaming: false }))
    await settle()
    expect(wrapper.get('[data-message-id="t1"]').text()).toContain('merged answer')
  })

  it('a placeholder already shows its own waiting dots: never a second pill', async () => {
    const placeholder = assistant('a1', { content: '', status: 'streaming', streamConnected: true })
    ;({ wrapper } = setup([user('u1'), placeholder]))
    await waitOutStall()
    expect(rowDots(wrapper)).toHaveLength(1)
    expect(pills(wrapper)).toHaveLength(0)
  })

  it('the last row is not the reply (a turn delivered mid-run)', async () => {
    ;({ wrapper } = setup([user('u1'), toolRow('t1', tool('c1')), user('u2')]))
    await waitOutStall()
    expect(pills(wrapper)).toHaveLength(0)
  })
})
