import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia, type Pinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  computed,
  defineComponent,
  h,
  ref,
  toRef,
  type App,
  type PropType,
  type ShallowRef,
} from 'vue'
import QueuedTurns from '@/components/chat/QueuedTurns.vue'
import ToolCallAskUserView from '@/components/chat/toolCall/ToolCallAskUserView.vue'
import { buildScenario } from './scenarios'
import { provideAskUserQuestion } from '@/features/chat/composables/askUserQuestion'
import { useAskUserCard } from '@/features/chat/composables/useAskUserCard'
import { provideChatActions } from '@/features/chat/composables/chatActions'
import { useSessionInbox } from '@/features/chat/composables/sessionInbox'
import { useChatStore } from '@/features/chat/stores/chatStore'
import type { AskUserMeta, ChatSend } from '@/features/chat/types'
import { chatApiClient } from '@/shared/api/base'
import { nativeTransport, setTransport } from '@/shared/api/transport'
import { encodeBytes, requestKey, type RecordingBundle, type RecordingEvent } from './types'
import {
  provideChatActionsSlot,
  bindReplayChatActions,
  type ChatActions,
  type ShellActions,
} from './replayActions'
import { replayChatAction } from './replayAction'
import { createReplayTransport, type ReplayTransport } from './replayTransport'

// Requirements under test:
// - queued-turn controls (send now, run end, withdraw, retry) are recorded inputs
//   that client replay reproduces through the production handlers
// - a replayed AskUserQuestion answer goes through the real card: the card shows
//   the selection and its answered state, and the answer is sent exactly once
// - a replayed input whose target is not on the page is a difference
// - a replayed answer finds its card by (conversation, tool call)

let transport: ReplayTransport | undefined
let errors: string[]
let pinia: Pinia
let native: ReturnType<typeof vi.fn>
let mounted: Array<{ unmount: () => void }>

beforeEach(() => {
  vi.useFakeTimers({ now: 0 })
  errors = []
  mounted = []
  pinia = createPinia()
  setActivePinia(pinia)
  native = vi.fn(() => Promise.reject(new Error('native request')))
  nativeTransport.adapter = native
  nativeTransport.fetch = native
})
afterEach(() => {
  for (const wrapper of mounted) wrapper.unmount()
  transport?.dispose()
  transport = undefined
  setTransport()
  document.body.innerHTML = ''
  vi.useRealTimers()
  expect(native).not.toHaveBeenCalled()
})

// The replay host: a page that fills the action slot, inputs routed through it.
function play(bundle: RecordingBundle, render: () => ReturnType<typeof h>, shell: ShellActions) {
  transport = createReplayTransport(
    bundle,
    () => Date.now(),
    (error) => errors.push(error)
  )
  transport.install()
  let slot!: ShallowRef<ChatActions | undefined>
  // The shell's one instance: provided to its components, filled into the slot.
  const Page = defineComponent({
    setup() {
      provideChatActions(bindReplayChatActions(shell))
      return render
    },
  })
  const wrapper = mount(Page, {
    attachTo: document.body,
    global: {
      plugins: [pinia, { install: (app: App) => void (slot = provideChatActionsSlot(app)) }],
    },
  })
  mounted.push(wrapper)
  transport.inputs({
    action: (name, args) => replayChatAction(slot, name, args),
  })
  return wrapper
}

const THREAD = 'tree_motion_lab'
// The composer's send while a run is active queues into the inbox, as useChat does.
// The first send consumes the scenario's initial admission POST on /messages.
function queueingShell(): ShellActions {
  const inbox = useSessionInbox()
  let sends = 0
  const send = ({ text, selection }: ChatSend) =>
    ++sends === 1
      ? void chatApiClient.post(`/api/branches/${THREAD}/messages`)
      : inbox.queue(THREAD, THREAD, text, [], [{ type: 'text', text }], { agent: selection })
  return {
    sendMessage: send,
    regenerateMessage: vi.fn(),
    editMessage: vi.fn(),
    switchMessageBranch: vi.fn(),
    selectMapTarget: vi.fn(),
    stopStreaming: vi.fn(),
  } as unknown as ShellActions
}

describe('queued turns replay through the production handlers', () => {
  const end = (bundle: RecordingBundle) => bundle.events.at(-1)!.offset_ms
  const submissionIdsOf = (bundle: RecordingBundle) =>
    bundle.events
      .filter((e) => e.meta?.action === 'client_value')
      .map((e) => (e.meta?.args as unknown[]) ?? [])
      .filter(([name]) => name === 'inbox_submission_id')
      .map(([, value]) => String(value))

  it('queues with the recorded submission ids and withdraws the turn the person withdrew', async () => {
    const { bundle } = buildScenario('queue')
    const [firstSub, secondSub] = submissionIdsOf(bundle)
    const withdrawAt = bundle.events.find((e) => e.meta?.action === 'withdrawQueued')!.offset_ms
    const store = useChatStore()
    play(
      bundle,
      () => h(QueuedTurns, { conversationId: THREAD, delivered: () => false }),
      queueingShell()
    )
    await vi.advanceTimersByTimeAsync(withdrawAt - 10)
    // Recorded ids: no duplicate rows when the recorded replies arrive.
    expect(store.queuedInputs[THREAD]?.map((item) => [item.localId, item.status])).toEqual([
      [`queued-${firstSub}`, 'queued'],
      [`queued-${secondSub}`, 'queued'],
    ])
    await vi.advanceTimersByTimeAsync(400)
    expect(errors).toEqual([])
    expect(store.queuedInputs[THREAD]?.map((item) => item.text)).toEqual(['完成后给我一个总结'])
    // Withdrawn back into the composer, as a click does.
    expect(store.composerRestores[THREAD]).toEqual([
      expect.objectContaining({ text: '这条稍后撤回' }),
    ])
    await vi.advanceTimersByTimeAsync(end(bundle))
    expect(errors).toEqual([])
  })

  it('stops at the queued turn whose request is not the recorded one', async () => {
    const { bundle } = buildScenario('queue')
    const [firstSub] = submissionIdsOf(bundle)
    // Without the recorded values the client draws new ids: its first queue
    // request already differs from the recorded body, and playback stops there.
    bundle.events = bundle.events.filter((e) => e.meta?.action !== 'client_value')
    play(
      bundle,
      () => h(QueuedTurns, { conversationId: THREAD, delivered: () => false }),
      queueingShell()
    )
    await vi.advanceTimersByTimeAsync(end(bundle))
    expect(errors).toHaveLength(1)
    expect(errors[0]).toMatch(
      new RegExp(
        `^回放与录制不一致：POST /api/branches/${THREAD}/messages 请求体 \\.key：发送 "[0-9a-f]{32}"，录制 "${firstSub}"$`
      )
    )
  })

  it('stops at a withdraw whose turn the page does not hold', async () => {
    const { bundle } = buildScenario('queue')
    const [, secondSub] = submissionIdsOf(bundle)
    // The queue requests carry no body to compare: the withdraw finds no turn.
    for (const e of bundle.events)
      if (e.kind === 'api_request' && String(e.meta?.url).endsWith('/messages')) delete e.body
    bundle.events = bundle.events.filter((e) => e.meta?.action !== 'client_value')
    play(
      bundle,
      () => h(QueuedTurns, { conversationId: THREAD, delivered: () => false }),
      queueingShell()
    )
    await vi.advanceTimersByTimeAsync(end(bundle))
    expect(errors).toEqual([`Error: 回放找不到排队消息：queued-${secondSub}`])
  })
})

describe('a replayed AskUserQuestion answer goes through the card', () => {
  const CALL = 'call_1'
  const QUESTION_ID = 'q-call_1'
  const question = {
    question: 'Which DB?',
    header: 'DB',
    multiSelect: false,
    options: [
      { label: 'Postgres', description: '' },
      { label: 'MySQL', description: '' },
    ],
  }
  let sequence = 0
  const event = (kind: string, at: number, meta: Record<string, unknown>, body?: unknown) =>
    ({
      id: `e${++sequence}`,
      recording_id: 'r',
      source: 'client',
      kind,
      connection_id: kind.startsWith('api_') ? `c-${String(meta.url)}` : undefined,
      sequence,
      at: new Date(at).toISOString(),
      offset_ms: at,
      ...(body === undefined
        ? {}
        : { body: encodeBytes(new TextEncoder().encode(JSON.stringify(body))) }),
      meta,
    }) as RecordingEvent
  const exchange = (
    method: string,
    url: string,
    at: number,
    repeat = false,
    body: unknown = {}
  ) => [
    event('api_request', at, { url, method, key: requestKey(method, url), repeat }, body),
    event('api_response', at + 50, { url, status: 200 }, {}),
  ]
  const answers = [{ selected: ['MySQL'] }]
  const nativeAnswerBody = { selections: [{ labels: ['MySQL'] }] }
  const base = `/api/questions/${QUESTION_ID}`
  const recording = (conversation = THREAD): RecordingBundle => ({
    schema_version: 1,
    events: [
      event('client_snapshot', 0, { state: {} }),
      ...exchange('POST', `${base}/presence`, 0, true),
      event('ui_action', 1000, { action: 'answerQuestion', args: [conversation, CALL, answers] }),
      ...exchange('POST', `${base}/answer`, 1000, false, nativeAnswerBody),
    ],
  })

  // The card as its tool call hosts it.
  const Host = defineComponent({
    props: { askUser: { type: Object as PropType<AskUserMeta>, required: true } },
    setup(props) {
      const card = useAskUserCard({
        toolCallId: computed(() => CALL),
        askUser: toRef(props, 'askUser'),
      })
      return () =>
        h(ToolCallAskUserView, {
          view: { kind: 'ask-user', displayName: '提问', questions: [question] },
          card,
        })
    },
  })
  // The card inside a conversation (provideAskUserQuestion), or with none.
  const Card = defineComponent({
    props: {
      askUser: { type: Object as PropType<AskUserMeta>, required: true },
      inConversation: Boolean,
    },
    setup(props) {
      if (props.inConversation) provideAskUserQuestion(ref(THREAD))
      return () => h(Host, { askUser: props.askUser })
    },
  })
  function mountCard(
    bundle: RecordingBundle,
    inConversation = true,
    initial: AskUserMeta = {
      status: 'pending',
      questionId: QUESTION_ID,
      expiresAt: 60000,
      timeoutMs: 60000,
    }
  ) {
    const askUser = ref<AskUserMeta>(initial)
    const posted: unknown[] = []
    const wrapper = play(
      bundle,
      () => h(Card, { askUser: askUser.value, inConversation }),
      queueingShell()
    )
    // Count what reaches the (replayed) server.
    const inner = transport!.adapter
    setTransport({
      fetch: transport!.fetch,
      adapter: (config) => {
        if (config.url?.endsWith('/answer')) posted.push(JSON.parse(String(config.data)))
        return inner(config)
      },
    })
    return { wrapper, askUser, posted }
  }

  it('selects, submits once and shows the answered card', async () => {
    const { wrapper, askUser, posted } = mountCard(recording())
    await vi.advanceTimersByTimeAsync(1100)
    await flushPromises()
    expect(errors).toEqual([])
    expect(posted).toEqual([nativeAnswerBody])
    expect(wrapper.get('.is-selected').text()).toContain('MySQL')
    expect(wrapper.get('[data-testid="ask-user-status"]').text()).toBe('正在提交…')
    // The run's stream settles the card, as it does live.
    askUser.value = { status: 'answered', answers }
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(wrapper.get('[data-testid="ask-user-status"]').text()).toBe('已回答')
    expect(wrapper.get('.is-selected').text()).toContain('MySQL')
    expect(posted).toHaveLength(1)
  })

  it('stops when the card cannot take the answer', async () => {
    // The card is on the page but already settled: it no longer takes answers.
    const { posted } = mountCard(recording(), true, { status: 'cancelled' })
    await vi.advanceTimersByTimeAsync(1100)
    expect(errors).toEqual([`Error: 回放时问答卡片不可作答：${CALL}`])
    expect(posted).toEqual([])
  })

  it('does not answer the same tool call id in another conversation', async () => {
    const { posted } = mountCard(recording('another-thread'))
    await vi.advanceTimersByTimeAsync(1100)
    expect(errors).toEqual([`Error: 回放找不到问答卡片：${CALL}`])
    expect(posted).toEqual([])
  })

  it('a card outside any conversation cannot be found', async () => {
    // Without a conversation the card has no transport and never registers.
    const { posted } = mountCard(recording(), false)
    await vi.advanceTimersByTimeAsync(1100)
    expect(errors).toEqual([`Error: 回放找不到问答卡片：${CALL}`])
    expect(posted).toEqual([])
  })

  it('stops when the question is not on the page at all', async () => {
    play(recording(), () => h('div'), queueingShell())
    await vi.advanceTimersByTimeAsync(1100)
    expect(errors).toEqual([`Error: 回放找不到问答卡片：${CALL}`])
  })
})
