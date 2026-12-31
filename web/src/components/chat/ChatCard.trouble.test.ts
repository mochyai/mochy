import { flushPromises, mount, type DOMWrapper, type VueWrapper } from '@vue/test-utils'
import { createWireStreamHandler } from '@/features/chat/composables/wireStreamHandler'
import { createPinia } from 'pinia'
import { ref } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import ChatCard from './ChatCard.vue'
import TroubleAttempts from './TroubleAttempts.vue'
import { ROUND_DISCARD_EVENT } from '@/features/chat/composables/agUiStreamHandler'
import { mapSessionMessages } from '@/features/chat/mappers/sessionMappers'
import { nativeRow } from '@/features/chat/__tests__/nativeRowFixture'
import type { Message, RunTrouble } from '@/features/chat/types'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { chatApiClient } from '@/shared/api/base'

// A reply's trouble line acts on the run the page can act on: the stopped run the
// branch ends with (continue, switching or not; the channel settings), or the
// run retrying now (switch now). History and earlier runs only show what happened.

vi.mock('@/features/chat/composables/useModelManagement', () => ({
  useModelManagement: () => ({ models: ref([]), getModelById: () => undefined }),
}))
vi.mock('@/features/agent', () => ({
  useAgentManagement: () => ({ agents: ref([]) }),
}))

const CONV = 'tree_1'
const SESSION = 'session_1'
const T0 = new Date('2026-01-01T10:00:00').getTime()

const user = (id: string): Message => ({
  id,
  conversationId: CONV,
  sessionId: SESSION,
  role: 'user',
  content: `问题 ${id}`,
  timestamp: 1,
  status: 'sent',
})
const assistant = (id: string, extra: Partial<Message> = {}): Message => ({
  id,
  conversationId: CONV,
  sessionId: SESSION,
  role: 'assistant',
  content: `回答 ${id}`,
  timestamp: T0,
  status: 'sent',
  model: 'gpt-x',
  ...extra,
})
const trouble = (extra: Partial<RunTrouble> = {}): RunTrouble => ({
  state: 'stopped',
  stop: 'channel_failed',
  channel: 'A',
  channelId: 'pa',
  attempts: [{ at: T0, channel: 'A', error: '上游 503' }],
  ...extra,
})
const errored = (extra: Partial<Message> = {}) =>
  assistant('a1', { status: 'error', errorText: 'Error: 上游 503', trouble: trouble(), ...extra })

let wrapper: VueWrapper | undefined
afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  vi.restoreAllMocks()
})

function setup(
  messages: Message[],
  options: { mergeTools?: boolean; isStreaming?: boolean; isRunning?: boolean } = {}
) {
  const pinia = createPinia()
  usePreferenceStore(pinia).mergeToolCalls = options.mergeTools ?? false
  wrapper = mount(ChatCard, {
    attachTo: document.body,
    props: {
      messages,
      conversationId: CONV,
      sessionId: SESSION,
      isRunning: options.isRunning ?? false,
      isStreaming: options.isStreaming ?? false,
    },
    global: {
      plugins: [pinia],
      stubs: {
        ChatInput: { template: '<div />' },
        ModelAvatar: true,
        ToolCallDetailsTransition: { template: '<div><slot /></div>' },
        MdPreview: { props: ['modelValue'], template: '<p>{{ modelValue }}</p>' },
      },
    },
  })
  return wrapper
}

const line = (w: VueWrapper, id = 'a1') => w.get(`[data-message-id="${id}"] [data-run-trouble]`)
// An attempt's error is a button too (a click opens it in full); the line's actions are the rest.
const actionLabels = (w: VueWrapper, scope: Pick<DOMWrapper<Element>, 'findAll'>) => {
  const attempts = w.findAllComponents(TroubleAttempts).map((a) => a.element)
  return scope
    .findAll('button')
    .filter((b) => b.text() && !attempts.some((a) => a.contains(b.element)))
    .map((b) => b.text())
}
const labels = (w: VueWrapper, id = 'a1') => actionLabels(w, line(w, id))
const click = (w: VueWrapper, label: string) =>
  line(w)
    .findAll('button')
    .find((b) => b.text() === label)!
    .trigger('click')
const hops = [
  { key: 'pa', channel: 'pa', name: 'A', location: { kind: 'server' }, available: true },
  { key: 'pb', channel: 'pb', name: 'B', location: { kind: 'server' }, available: true },
]
const pick = async (w: VueWrapper, name: string) => {
  vi.spyOn(chatApiClient, 'get').mockImplementation(async (url: string) => {
    if (url === '/api/models/gpt-x/route-preview') return { data: { hops } }
    throw new Error(`unexpected GET ${url}`)
  })
  await click(w, '指定渠道')
  await flushPromises()
  await line(w)
    .findAll('[role="option"]')
    .find((o) => o.text().startsWith(name))!
    .trigger('click')
}

describe('a stopped run the branch ends with', () => {
  it('on its channel: to the next channel, this one again, or the one picked', async () => {
    const w = setup([user('u1'), errored()])
    expect(labels(w)).toEqual(['切换至下一渠道', '重试当前渠道', '指定渠道'])
    await click(w, '切换至下一渠道')
    await click(w, '重试当前渠道')
    await pick(w, 'B')
    expect(w.emitted('continue')).toEqual([
      [{ switchChannel: true }],
      [{}],
      [{ switchChannel: true, channel: 'pb' }],
    ])
  })

  it('otherwise: continue, or the channel settings', async () => {
    const w = setup([user('u1'), errored({ trouble: trouble({ stop: undefined }) })])
    expect(labels(w)).toEqual(['继续', '渠道设置'])
    await click(w, '继续')
    await click(w, '渠道设置')
    expect(w.emitted('continue')).toEqual([[{}]])
    expect(w.emitted('open-settings')).toEqual([['channels']])
  })
})

describe('a run retrying now', () => {
  const retrying = () =>
    assistant('a1', {
      status: 'streaming',
      trouble: trouble({
        state: 'retrying',
        retry: 1,
        maxRetries: 10,
        switchable: true,
        stop: undefined,
      }),
    })

  it('switches now: to the next channel, or to the one picked', async () => {
    const post = vi.spyOn(chatApiClient, 'post').mockResolvedValue({ data: {} })
    const w = setup([user('u1'), retrying()], { isStreaming: true, isRunning: true })
    expect(labels(w)).toEqual(['立即切换至下一渠道', '指定渠道'])
    await click(w, '立即切换至下一渠道')
    await pick(w, 'B')
    // Each names the channel the user saw the run on.
    expect(post.mock.calls).toEqual([
      [`/api/branches/${SESSION}/switch-channel`, { from: 'pa' }],
      [`/api/branches/${SESSION}/switch-channel`, { to: 'pb', from: 'pa' }],
    ])
    expect(w.emitted('continue')).toBeUndefined()
  })

  it('once the run is over, a retrying line left behind offers nothing', () => {
    const w = setup([user('u1'), retrying()])
    expect(labels(w)).toEqual([])
  })
})

describe('no buttons', () => {
  it('on a stopped run once another run started after it', () => {
    const w = setup(
      [user('u1'), errored(), assistant('a2', { status: 'streaming', content: '' })],
      {
        isStreaming: true,
        isRunning: true,
      }
    )
    expect(labels(w)).toEqual([])
  })

  it('a new run starting takes them from the stopped run', async () => {
    const w = setup([user('u1'), errored()])
    expect(labels(w)).not.toEqual([])
    await w.setProps({
      messages: [user('u1'), errored(), assistant('a2', { status: 'streaming', content: '' })],
      isStreaming: true,
      isRunning: true,
    })
    expect(labels(w)).toEqual([])
  })

  it('on a stopped run the branch went on from', () => {
    const w = setup([user('u1'), errored(), user('u2')])
    expect(labels(w)).toEqual([])
  })

  it('on an errored reply from history (no record of its run)', () => {
    const w = setup([user('u1'), errored({ trouble: undefined })])
    expect(line(w).text()).toContain('请求失败，本轮已停止')
    expect(line(w).text()).toContain('Error: 上游 503')
    expect(labels(w)).toEqual([])
  })
})

// The line sits under the reply's last row; a row the display groups with others
// still shows it, with its buttons.
describe('a line on a grouped tool row', () => {
  const read = (id: string, extra: Partial<Message> = {}) =>
    assistant(id, {
      content: '',
      tool_calls: [{ id: `c-${id}`, name: 'Read', args: {}, status: 'done', result: 'x' }],
      ...extra,
    })
  const retrying = () =>
    trouble({ state: 'retrying', retry: 1, maxRetries: 10, switchable: true, stop: undefined })

  it.each([false, true])(
    'merged tool calls %s: the retrying line and its buttons',
    (mergeTools) => {
      const messages = [
        user('u1'),
        read('t1'),
        read('t2', { trouble: retrying() }),
        assistant('p', { content: '', status: 'streaming' }),
      ]
      const w = setup(messages, { mergeTools, isStreaming: true, isRunning: true })
      const lines = w.findAll('[data-run-trouble]')
      expect(lines).toHaveLength(1)
      expect(lines[0]!.text()).toContain('请求失败，重试中 1/10')
      expect(actionLabels(w, lines[0]!)).toEqual(['立即切换至下一渠道', '指定渠道'])
    }
  )

  it('the stopped line on a grouped tail offers its buttons', () => {
    const w = setup([user('u1'), read('t1'), read('t2', { trouble: trouble() })])
    const line = w.get('[data-run-trouble]')
    expect(line.text()).toContain('A 请求失败')
    expect(actionLabels(w, line)).toEqual(['切换至下一渠道', '重试当前渠道', '指定渠道'])
  })
})

describe('no old hint lines under a reply', () => {
  it('neither a retry hint nor a switch hint renders beside the trouble line', () => {
    const w = setup(
      [
        user('u1'),
        assistant('a1', { trouble: trouble({ state: 'retrying', retry: 1, stop: undefined }) }),
        assistant('p', {
          content: '',
          status: 'streaming',
          retryInfo: { reason: 'request_failed', attempt: 1, max_retries: 10 },
        }),
      ],
      { isStreaming: true, isRunning: true }
    )
    const replies = w.findAll('[data-message-id]').map((r) => r.text())
    expect(replies.join()).not.toContain('正在重试（1/10）')
    expect(w.findAll('[data-run-trouble]')).toHaveLength(1)
  })
})

describe('sender labels around interrupted output', () => {
  it('keeps the sender visible when the first reply ends in refusal', async () => {
    const messagesMap = ref<Record<string, Message[]>>({ [CONV]: [user('u1')] })
    const handler = createWireStreamHandler({
      getConversationId: () => CONV,
      messagesMap,
      onRunComplete: vi.fn(),
    })
    handler.handleEvent({ type: 'RUN_STARTED', threadId: CONV, model: 'gpt-x' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_START', messageId: 'refused', role: 'assistant' })
    handler.handleEvent({
      type: 'TEXT_MESSAGE_CONTENT',
      messageId: 'refused',
      delta: 'Request restricted',
    })
    handler.handleEvent({
      type: 'CUSTOM',
      name: ROUND_DISCARD_EVENT,
      value: { message_id: 'refused', preserved: true },
    })
    handler.handleEvent({ type: 'RUN_ERROR', message: '输出被提前终止（refusal）' })
    const w = setup(messagesMap.value[CONV]!)
    const current = w.get(`[data-message-id="${messagesMap.value[CONV]!.at(-1)!.id}"]`)
    expect(w.get('[data-testid="superseded-toggle"]').attributes('aria-expanded')).toBe('false')
    expect(current.get('[data-testid="message-sender"]').isVisible()).toBe(true)
    expect(current.get('[data-testid="message-sender"]').text()).toContain('gpt-x')
    expect(current.text()).toContain('输出被提前终止（refusal）')
    await w.get('[data-testid="superseded-toggle"]').trigger('click')
    expect(current.get('[data-testid="message-sender"]').isVisible()).toBe(true)
  })

  it.each([false, true])(
    'keeps a sender after restored interrupted output (merge=%s)',
    (mergeTools) => {
      const messages = mapSessionMessages(
        [
          nativeRow({ no: 1, role: 'user', text: '问题' }),
          nativeRow({
            no: 2,
            role: 'assistant',
            text: 'Request restricted',
            origin: { model: 'gpt-x' },
            incomplete: true,
            superseded: true,
          }),
        ],
        CONV
      )
      const w = setup(
        [...messages, errored({ content: '', errorText: '输出被提前终止（refusal）' })],
        { mergeTools }
      )
      expect(w.get('[data-message-id="a1"] [data-testid="message-sender"]').isVisible()).toBe(true)
    }
  )

  it('keeps one sender for ordinary consecutive assistant rows', () => {
    const w = setup([user('u1'), assistant('a1'), assistant('a2')])
    expect(w.findAll('[data-testid="message-sender"]')).toHaveLength(1)
  })
})
