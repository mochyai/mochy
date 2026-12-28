<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive } from 'vue'
import type { AxiosAdapter, InternalAxiosRequestConfig } from 'axios'
import { Moon, Play, Sun } from '@/shared/icons'
import ChatCard from '@/components/chat/ChatCard.vue'
import { nativeTransport, setTransport } from '@/shared/api/transport'
import {
  createWireStreamHandler,
  type WireStreamHandler,
} from '@/features/chat/composables/wireStreamHandler'
import { useChatStore } from '@/features/chat/stores/chatStore'
import type { Message } from '@/features/chat/types'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import type { WireEvent } from '@/shared/types'

// Real ChatCard and AG-UI stream handler. Each scenario replays one event
// sequence twice and ends it the way the stop used to end (left) and now ends
// (right). Only the backend is simulated; the API stub answers empty.
const store = useChatStore()
const preferences = usePreferenceStore()

type Side = 'before' | 'after'
type Ending = (handler: WireStreamHandler, list: Message[]) => void
interface Scenario {
  id: string
  title: string
  when: string
  events: WireEvent[]
  end: Record<Side, Ending>
}

const text = (delta: string): WireEvent[] => [
  { type: 'TEXT_MESSAGE_START', messageId: 'm1', role: 'assistant' },
  ...delta
    .split(/(?<=，|。)/)
    .map((d): WireEvent => ({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: d })),
]
const bash = (cmd: string): WireEvent[] => [
  { type: 'TOOL_CALL_START', toolCallId: 'tc1', toolCallName: 'exec_command' },
  { type: 'TOOL_CALL_ARGS', toolCallId: 'tc1', delta: JSON.stringify({ cmd }) },
  { type: 'TOOL_CALL_END', toolCallId: 'tc1' },
]
const cancelled: WireEvent = { type: 'RUN_ERROR', code: 'cancelled', message: 'run was cancelled' }
const canceledResult: WireEvent = {
  type: 'TOOL_CALL_RESULT',
  toolCallId: 'tc1',
  content: '{"error":"context canceled"}',
}

// The old cancelled branch: close, then fill an empty last reply with "已取消".
const oldCancelled: Ending = (handler, list) => {
  handler.closeAllStreaming()
  const last = [...list].reverse().find((m) => m.role === 'assistant')
  if (last && !last.content?.trim() && !last.tool_calls?.length) last.content = '已取消'
}
const newCancelled: Ending = (handler) => handler.handleEvent(cancelled)

const scenarios: Scenario[] = [
  {
    id: 'mid-text',
    title: '模型输出中停止',
    when: '对照组：两边一致，半截回答保留',
    events: text('先看一下现有的取消逻辑，它分散在三处，'),
    end: { before: oldCancelled, after: newCancelled },
  },
  {
    id: 'first-token',
    title: '首个 token 前停止',
    when: '旧：气泡写入"已取消"；新：不留空气泡，只有终止条',
    events: [],
    end: { before: oldCancelled, after: newCancelled },
  },
  {
    id: 'tool',
    title: '工具执行中停止',
    when: '旧：工具卡红字 context canceled（并落库）；新：中性"已中止"',
    events: bash('go test ./...'),
    end: {
      before: (handler, list) => {
        handler.handleEvent(canceledResult)
        oldCancelled(handler, list)
      },
      after: newCancelled,
    },
  },
  {
    id: 'resumed',
    title: '断线续接后停止（截图场景）',
    when: '旧：续接流透出原始 Go 错误，红横幅 + 工具红字；新：与上一条一致',
    events: bash('rg authorizeSocketPeer'),
    end: {
      before: (handler) => {
        handler.handleEvent(canceledResult)
        handler.handleEvent({
          type: 'RUN_ERROR',
          code: 'internal_error',
          message:
            'run cancelled: agent run: [NodeRunError] context canceled\n------------------------\nnode path: [node_1, ChatModel]',
        })
      },
      after: newCancelled,
    },
  },
  {
    id: 'client-abort',
    title: '客户端中止兜底（取消接口失败 / 5s 未关流）',
    when: '旧：只有推理时写入"已停止生成"；新：推理原样保留',
    events: [
      { type: 'REASONING_START', messageId: 'r1' },
      { type: 'REASONING_MESSAGE_CONTENT', messageId: 'r1', delta: '用户想统一停止的表现，' },
      { type: 'REASONING_MESSAGE_CONTENT', messageId: 'r1', delta: '先列出现有的几条路径。' },
    ],
    end: {
      before: (handler, list) => {
        for (const m of list) {
          if (m.role !== 'assistant' || m.status !== 'streaming') continue
          m.status = 'sent'
          if (!m.content && !m.tool_calls?.length) m.content = '已停止生成'
        }
        handler.closeAllStreaming()
      },
      after: (handler) => handler.closeStopped(),
    },
  },
]

interface Panel {
  streaming: boolean
  token: number
}
const panels = reactive<Record<string, Panel>>({})
const key = (s: Scenario, side: Side) => `run_stop_demo_${s.id}_${side}`
for (const s of scenarios)
  for (const side of ['before', 'after'] as const)
    panels[key(s, side)] = { streaming: false, token: 0 }

const messagesOf = (id: string) => store.messages[id] ?? []
const wait = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms))

const play = async (s: Scenario, side: Side) => {
  const id = key(s, side)
  const panel = panels[id]
  if (!panel) return
  const token = ++panel.token
  const live = () => panel.token === token
  const now = Date.now()
  store.messages[id] = [
    {
      id: `${id}-u`,
      conversationId: id,
      sessionId: id,
      role: 'user',
      content: '帮我统一一下停止的表现',
      timestamp: now,
      status: 'sent',
    },
    {
      id: `${id}-a`,
      conversationId: id,
      sessionId: id,
      role: 'assistant',
      content: '',
      timestamp: now,
      status: 'streaming',
    },
  ]
  store.activities[id] = { version: 1, running: true, has_unread: false, unread_runs: [] }
  panel.streaming = true
  const handler = createWireStreamHandler({
    getConversationId: () => id,
    messagesMap: computed(() => store.messages),
    initialAssistantMsgId: `${id}-a`,
    onRunComplete: () => {},
  })
  handler.handleEvent({ type: 'RUN_STARTED', threadId: id, runId: `${id}-run` })
  for (const event of s.events) {
    await wait(380)
    if (!live()) return
    handler.handleEvent(event)
  }
  // The user presses Stop.
  await wait(900)
  if (!live()) return
  s.end[side](handler, store.messages[id] ?? [])
  panel.streaming = false
  store.activities[id] = {
    version: 2,
    running: false,
    has_unread: false,
    unread_runs: [],
    latest_run: { run_id: `${id}-run`, session_id: id, status: 'cancelled', final_message_id: 0 },
  }
}

const playScenario = (s: Scenario) => Promise.all([play(s, 'before'), play(s, 'after')])
const playAll = () => Promise.all(scenarios.map(playScenario))

// Background tasks and the like ask the backend; there is none here.
const stubAdapter: AxiosAdapter = async (config: InternalAxiosRequestConfig) => ({
  data: (config.url ?? '').endsWith('/tasks') ? { tasks: [] } : {},
  status: 200,
  statusText: 'OK',
  headers: {},
  config,
})

onMounted(() => {
  setTransport({ fetch: nativeTransport.fetch, adapter: stubAdapter })
  void playAll()
})
onBeforeUnmount(() => {
  for (const panel of Object.values(panels)) panel.token++
  setTransport()
})
</script>

<template>
  <main class="h-dvh overflow-y-auto bg-background text-foreground">
    <div class="mx-auto flex w-full max-w-6xl flex-col gap-6 px-4 py-6">
      <header
        class="flex flex-col gap-3 border-b border-border/60 pb-4 sm:flex-row sm:items-end sm:justify-between"
      >
        <div>
          <h1 class="text-base font-semibold">停止呈现 · 改前 / 改后</h1>
          <p class="mt-1 max-w-2xl text-sm text-muted-foreground">
            真实 ChatCard
            与流处理器，同一串事件分别按旧、新逻辑收尾。每个场景先流一会儿，再模拟按下停止。
          </p>
        </div>
        <div class="flex items-center gap-2">
          <button
            type="button"
            class="inline-flex items-center gap-1 rounded-md border border-border px-3 py-1.5 text-sm hover:bg-muted/60"
            @click="playAll"
          >
            <Play class="h-4 w-4" aria-hidden="true" />全部重播
          </button>
          <button
            type="button"
            class="grid h-8 w-8 place-items-center rounded-full hover:bg-muted"
            :aria-label="preferences.isDark ? '切换浅色' : '切换深色'"
            @click="preferences.setTheme(preferences.isDark ? 'light' : 'dark')"
          >
            <Sun v-if="preferences.isDark" class="h-4 w-4" /><Moon v-else class="h-4 w-4" />
          </button>
        </div>
      </header>

      <section
        v-for="(s, i) in scenarios"
        :key="s.id"
        class="flex flex-col gap-3"
        :aria-labelledby="`${s.id}-title`"
      >
        <div class="flex flex-wrap items-baseline justify-between gap-2">
          <div>
            <h2 :id="`${s.id}-title`" class="text-sm font-medium">{{ i + 1 }}. {{ s.title }}</h2>
            <p class="text-xs text-muted-foreground">{{ s.when }}</p>
          </div>
          <button
            type="button"
            class="inline-flex items-center gap-1 rounded-md border border-border px-2 py-1 text-xs hover:bg-muted/60"
            @click="playScenario(s)"
          >
            <Play class="h-3 w-3" aria-hidden="true" />重播
          </button>
        </div>
        <div class="grid gap-4 md:grid-cols-2">
          <div v-for="side in ['before', 'after'] as const" :key="side" class="flex flex-col gap-2">
            <span class="text-xs font-medium text-muted-foreground">
              {{ side === 'before' ? '改前' : '改后' }}
            </span>
            <div class="run-stop-chat overflow-hidden rounded-xl border border-border/70">
              <ChatCard
                :messages="messagesOf(key(s, side))"
                :conversation-id="key(s, side)"
                :session-id="key(s, side)"
                :is-streaming="panels[key(s, side)]!.streaming"
                :is-running="panels[key(s, side)]!.streaming"
                class="h-full w-full"
              />
            </div>
          </div>
        </div>
      </section>
    </div>
  </main>
</template>

<style scoped>
.run-stop-chat {
  height: 440px;
}
</style>
