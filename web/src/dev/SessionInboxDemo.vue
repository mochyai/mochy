<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import axios, { type AxiosAdapter, type InternalAxiosRequestConfig } from 'axios'
import { ListEnd, Moon, Sun, Zap } from '@/shared/icons'
import ChatCard from '@/components/chat/ChatCard.vue'
import { nativeTransport, setTransport } from '@/shared/api/transport'
import { createWireStreamHandler } from '@/features/chat/composables/wireStreamHandler'
import type { WireStreamHandler } from '@/features/chat/composables/wireStreamHandler'
import { useSessionInbox } from '@/features/chat/composables/sessionInbox'
import { useChatStore } from '@/features/chat/stores/chatStore'
import type { ImageAttachment, Message } from '@/features/chat/types'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import type { WireEvent } from '@/shared/types'
import type {
  InboxDelivery,
  InboxDeliveryRequest,
  InboxEntry,
  SessionMessage,
} from '@/features/chat/wire'

// Real ChatCard, chat store, inbox composable and AG-UI stream handler. Only the
// backend is simulated: the inbox endpoints and a scripted agent run that drains
// pending items before every model call, the way inboxDrain does.
const CONV = 'tree_inbox_demo'
const preferences = usePreferenceStore()
const store = useChatStore()
const inbox = useSessionInbox()

type RowStatus = 'pending' | 'delivered' | 'withdrawn'
interface InboxRow {
  id: number
  submissionId?: string
  kind: 'user_message' | 'task_notification'
  text: string
  status: RowStatus
  deliver: InboxDelivery
  // The run it was pushed under: a run_end row waits for a later run.
  pushedInRun: number
  message: SessionMessage
}
const rows = reactive<InboxRow[]>([])
const log = ref<{ at: string; text: string }[]>([])
const autoplaying = ref(false)
let nextId = 1
let seq = 0
// Bumped by reset so background tools of an earlier session stay silent.
let epoch = 0

const addLog = (text: string) => {
  const at = new Date().toLocaleTimeString('zh-CN', { hour12: false })
  log.value.unshift({ at, text })
  if (log.value.length > 40) log.value.pop()
}

// ---------------------------------------------------------------------------
// Fake inbox endpoints (everything else passes through to the real adapter)
// ---------------------------------------------------------------------------

const wait = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms))
const rowResponse = (row: InboxRow) => ({
  item: `item-${row.id}`,
  branch: CONV,
  seq: row.id,
  deliver: row.deliver,
  status: row.status === 'pending' ? 'queued' : row.status,
  ...(row.submissionId ? { key: row.submissionId } : {}),
  message: { text: row.text },
})

const inboxAdapter: AxiosAdapter = async (config: InternalAxiosRequestConfig) => {
  const url = config.url ?? ''
  const isQueuePost = config.method === 'post' && /\/branches\/[^/]+\/messages$/.test(url)
  const isInboxGet = config.method === 'get' && /\/branches\/[^/]+\/inbox$/.test(url)
  const itemMatch = url.match(/\/inbox\/([^/]+?)(?:\/delivery)?$/)
  if (!isQueuePost && !isInboxGet && !itemMatch) return nativeTransport.adapter(config)
  const respond = (status: number, data: unknown) => {
    const response = { data, status, statusText: String(status), headers: {}, config }
    if (status >= 400) {
      throw new axios.AxiosError(`HTTP ${status}`, String(status), config, {}, response)
    }
    return response
  }
  if (isQueuePost) {
    await wait(350)
    const body = JSON.parse(config.data as string) as {
      key?: string
      message?: {
        content?: string
        parts?: Array<{ t: string; text?: string }>
      }
    }
    const existing = rows.find((row) => body.key && row.submissionId === body.key)
    if (existing) return respond(202, { tree: CONV, queued: true, ...rowResponse(existing) })
    const text =
      body.message?.content ||
      (body.message?.parts ?? [])
        .map((part) => (part.t === 'text' ? part.text : ''))
        .join('')
        .trim()
    const row = pushRow('user_message', text, body.key)
    addLog(`POST /messages (queue) → 202，#${row.id} 进入 queued`)
    return respond(202, { tree: CONV, queued: true, ...rowResponse(row) })
  }
  if (isInboxGet) {
    const key = config.params?.key as string | undefined
    return respond(200, {
      items: rows
        .filter((row) => row.kind === 'user_message' && (!key || row.submissionId === key))
        .map(rowResponse),
    })
  }
  await wait(config.method === 'patch' ? 250 : 400)
  const matchedId = itemMatch?.[1]
  if (!matchedId) return respond(404, { error: 'not found' })
  const rawItem = decodeURIComponent(matchedId)
  const seqNum = Number(rawItem.replace(/^item-/, ''))
  const row = rows.find((r) => r.id === seqNum)
  if (!row) return respond(404, { error: 'not found' })
  if (row.status !== 'pending') {
    addLog(`${config.method?.toUpperCase()} /inbox/${rawItem} → 200，${row.status}`)
    return respond(200, rowResponse(row))
  }
  if (config.method === 'patch') {
    const { deliver } = JSON.parse(config.data as string) as { deliver: InboxDeliveryRequest }
    row.deliver = deliver === 'run_end' ? 'run_end' : 'next_call'
    if (deliver === 'now') {
      const moved = detachTools()
      addLog(
        moved
          ? `PATCH #${row.id} deliver=now → 前台工具转后台，下一次模型调用立刻发生`
          : `PATCH #${row.id} deliver=now → 没有前台工具，下一次模型调用前送达`
      )
    } else {
      addLog(`PATCH #${row.id} deliver=${deliver}`)
    }
    return respond(200, rowResponse(row))
  }
  row.status = 'withdrawn'
  addLog(`DELETE /inbox/${rawItem} → 204，撤回`)
  return respond(204, undefined)
}

// Pushing a wake item onto an idle conversation starts a run, like pushInbox.
function pushRow(kind: InboxRow['kind'], text: string, submissionId?: string): InboxRow {
  const row: InboxRow = {
    id: nextId++,
    submissionId,
    kind,
    text,
    status: 'pending',
    deliver: 'next_call',
    pushedInRun: running.value ? runNo : 0,
    message: { role: 'user', content: text },
  }
  rows.push(row)
  if (!running.value) void runAgent({ wake: true })
  return row
}

// ---------------------------------------------------------------------------
// Scripted agent run
// ---------------------------------------------------------------------------

const running = ref(false)
let runNo = 0
const background = ref(0)
// Resolvers of the foreground tool calls in flight; send-now fires them.
const foreground = new Set<() => void>()
function detachTools(): number {
  const n = foreground.size
  for (const detach of foreground) detach()
  foreground.clear()
  return n
}
let handler: WireStreamHandler | null = null
let requestId = 0
let token = { cancelled: false }
class Cancelled extends Error {}

const emit = (event: Record<string, unknown>) => handler?.handleEvent(event as unknown as WireEvent)

async function tick(ms: number, own: { cancelled: boolean }) {
  await wait(ms)
  if (own.cancelled) throw new Cancelled()
}

async function streamText(text: string, own: { cancelled: boolean }) {
  const id = `text-${++seq}`
  emit({ type: 'TEXT_MESSAGE_START', messageId: id, role: 'assistant' })
  for (let i = 0; i < text.length; i += 3) {
    emit({ type: 'TEXT_MESSAGE_CONTENT', messageId: id, delta: text.slice(i, i + 3) })
    await tick(45, own)
  }
  emit({ type: 'TEXT_MESSAGE_END', messageId: id })
}

async function runTool(command: string, ms: number, output: string, own: { cancelled: boolean }) {
  const id = `tc-${++seq}`
  emit({
    type: 'TOOL_CALL_START',
    toolCallId: id,
    toolCallName: 'exec_command',
    parentMessageId: `p-${id}`,
  })
  emit({ type: 'TOOL_CALL_ARGS', toolCallId: id, delta: JSON.stringify({ cmd: command }) })
  emit({ type: 'TOOL_CALL_END', toolCallId: id })
  addLog(`工具 exec_command「${command}」执行中（${ms / 1000}s）`)
  const started = Date.now()
  let detach!: () => void
  const detached = new Promise<'detached'>((resolve) => (detach = () => resolve('detached')))
  foreground.add(detach)
  const outcome = await Promise.race([tick(ms, own).then(() => 'done' as const), detached])
  foreground.delete(detach)
  const wall = () => `Wall time: ${((Date.now() - started) / 1000).toFixed(4)} seconds\n`
  const exited = () => `${wall()}Process exited with code 0\nOutput:\n${output}`
  if (outcome === 'done') {
    emit({ type: 'TOOL_CALL_RESULT', toolCallId: id, messageId: `r-${id}`, content: exited() })
    return
  }
  // Send now: the call answers with its session ID and keeps running in the background.
  emit({
    type: 'TOOL_CALL_RESULT',
    toolCallId: id,
    messageId: `r-${id}`,
    content: `${wall()}Process running with session ID ${id}\nOutput:\n`,
  })
  const left = Math.max(ms - (Date.now() - started), 0)
  const mine = epoch
  background.value++
  addLog(`「${command}」转到后台，还剩约 ${Math.ceil(left / 1000)}s`)
  void wait(left).then(() => {
    if (mine !== epoch) return
    background.value--
    const note = pushRow(
      'task_notification',
      `<system-reminder kind="task_notification" source="tool_call:${id}" status="completed">\n${exited()}\n</system-reminder>`
    )
    addLog(`后台任务 ${id} 完成 → #${note.id} task_notification（wake）`)
  })
}

// The one delivery point: claim pending rows before a model call. A run_end row
// waits for a run started after it was pushed.
function drainInbox(): InboxRow[] {
  const claimed = rows.filter(
    (r) => r.status === 'pending' && (r.deliver !== 'run_end' || r.pushedInRun < runNo)
  )
  for (const row of claimed) {
    row.status = 'delivered'
    const entry: InboxEntry = {
      item: `item-${row.id}`,
      seq: row.id,
      key: row.submissionId,
      kind: row.kind,
      message_id: `inbox-msg-${row.id}`,
      message: row.message,
    }
    emit({ type: 'CUSTOM', name: 'inbox_delivered', value: entry })
    addLog(`模型调用前投递 #${row.id} → inbox_delivered`)
  }
  return claimed
}

async function runAgent({ wake = false } = {}) {
  const own = { cancelled: false }
  token = own
  running.value = true
  runNo++
  requestId = store.beginStreamingRequest(CONV, 'Claude-Sonnet-4.6').requestId
  handler = createWireStreamHandler({
    getConversationId: () => CONV,
    messagesMap: computed(() => store.messages),
    onRunComplete: () => store.completeStreamingRequest(requestId),
    onInboxDelivered: (entry, message) => inbox.onDelivered(CONV, entry, message),
    onInboxWithdrawn: (entries) => inbox.onWithdrawn(CONV, entries),
  })
  emit({ type: 'RUN_STARTED', threadId: CONV, runId: `run-${++seq}` })
  addLog(wake ? '空闲时有 pending，唤醒新 run（trigger=inbox）' : '用户发送，开始 run')
  try {
    await tick(600, own)
    for (let step = 0; ; step++) {
      const delivered = drainInbox()
      if (step === 0 && !wake) {
        await streamText('我先把测试完整跑一遍，看看现在的状态。', own)
        await runTool(
          'bun run test',
          24000,
          'Test Files  110 passed (110)\nTests  1074 passed',
          own
        )
        continue
      }
      const notes = delivered.filter((r) => r.kind === 'task_notification')
      const asks = delivered.filter((r) => r.kind === 'user_message')
      if (notes.length > 0 && asks.length === 0) {
        await tick(500, own)
        await streamText('后台的测试跑完了：110 个文件、1074 个用例全部通过。', own)
        break
      }
      if (asks.length > 0) {
        const quoted = asks.map((r) => `「${r.text}」`).join('、')
        await tick(500, own)
        await streamText(`收到你补充的 ${quoted}，我接着处理。`, own)
        await runTool('bun run lint && bun run type-check', 6000, '0 errors', own)
        continue
      }
      await tick(400, own)
      await streamText(
        background.value > 0
          ? 'lint 和 type-check 没有错误。测试还在后台跑，跑完我会收到通知再告诉你。'
          : '都跑完了：测试 1074 个全部通过，lint 和 type-check 没有错误。',
        own
      )
      break
    }
    emit({ type: 'RUN_FINISHED', threadId: CONV })
    running.value = false
    addLog('run 结束')
    // Items that arrived during the final answer had no boundary left: wake again.
    if (rows.some((r) => r.status === 'pending')) void runAgent({ wake: true })
  } catch (error) {
    if (!(error instanceof Cancelled)) throw error
  }
}

function stopRun() {
  if (!running.value) return
  token.cancelled = true
  // Stop hands queued input back; notifications stay pending.
  const withdrawn = rows.filter((r) => r.status === 'pending' && r.kind === 'user_message')
  for (const row of withdrawn) row.status = 'withdrawn'
  if (withdrawn.length > 0) {
    emit({
      type: 'CUSTOM',
      name: 'inbox_withdrawn',
      value: withdrawn.map((row) => ({
        item: `item-${row.id}`,
        seq: row.id,
        key: row.submissionId,
        kind: 'user_message',
        message: row.message,
      })),
    })
    addLog(`停止：${withdrawn.map((r) => `#${r.id}`).join(' ')} 撤回 → inbox_withdrawn`)
  }
  emit({ type: 'RUN_ERROR', code: 'cancelled', message: 'cancelled' })
  running.value = false
  addLog('run 已停止')
}

// Same branch as useChat.sendMessage: a running conversation queues instead.
async function onSend({ text, attachments }: { text: string; attachments?: ImageAttachment[] }) {
  const trimmed = text.trim()
  if (!trimmed) return
  if (running.value) {
    await inbox.queue(CONV, CONV, trimmed, attachments ?? [], [{ type: 'text', text: trimmed }])
    return
  }
  const user: Message = {
    id: `user-${++seq}`,
    conversationId: CONV,
    role: 'user',
    content: trimmed,
    timestamp: Date.now(),
    status: 'sent',
  }
  store.setConversationMessages(CONV, [...(store.messages[CONV] ?? []), user])
  void runAgent()
}

function reset() {
  epoch++
  foreground.clear()
  background.value = 0
  token.cancelled = true
  if (running.value) store.abortStreamingRequest(CONV)
  running.value = false
  autoplaying.value = false
  rows.splice(0)
  log.value = []
  store.setConversationMessages(CONV, [])
  delete store.queuedInputs[CONV]
  delete store.composerRestores[CONV]
  store.clearInboxComposerDraft(CONV)
  store.setDraft(CONV, '')
  const textarea = composer()
  if (textarea) {
    textarea.value = ''
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
  }
}

// ---------------------------------------------------------------------------
// Autoplay: drives the real composer through DOM events
// ---------------------------------------------------------------------------

const composer = () => document.querySelector<HTMLTextAreaElement>('textarea[aria-label="消息"]')

async function typeAndEnter(text: string) {
  const textarea = composer()
  if (!textarea) return
  textarea.focus()
  for (const ch of text) {
    textarea.value += ch
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
    await wait(55)
  }
  await wait(250)
  textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
}

async function autoplay() {
  reset()
  autoplaying.value = true
  const alive = () => autoplaying.value
  await wait(300)
  const lastButton = (label: string) => {
    const buttons = document.querySelectorAll<HTMLButtonElement>(`[aria-label="${label}"]`)
    buttons[buttons.length - 1]?.click()
  }
  await typeAndEnter('帮我把 session-inbox 分支的测试跑一遍')
  await wait(2400)
  if (!alive()) return
  await typeAndEnter('跑完再帮我写个总结')
  await wait(900)
  if (!alive()) return
  lastButton('本轮结束后发送')
  await wait(900)
  if (!alive()) return
  await typeAndEnter('这条发错了')
  await wait(900)
  if (!alive()) return
  lastButton('撤回排队消息')
  await wait(900)
  if (!alive()) return
  // The withdrawn text came back to the composer; clear it for the next line.
  const textarea = composer()
  if (textarea) {
    textarea.value = ''
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
  }
  await typeAndEnter('别等测试了，先跑 lint 和 type-check')
  await wait(900)
  if (!alive()) return
  lastButton('立即发送排队消息')
  autoplaying.value = false
}

const statusLabel: Record<RowStatus, string> = {
  pending: 'pending',
  delivered: 'delivered',
  withdrawn: 'withdrawn',
}

onMounted(() => {
  setTransport({ fetch: nativeTransport.fetch, adapter: inboxAdapter })
  reset()
})
onBeforeUnmount(() => {
  reset()
  setTransport()
})
</script>

<template>
  <main class="inbox-demo min-h-[100dvh] bg-background text-foreground">
    <div class="mx-auto flex w-full max-w-6xl flex-col gap-4 px-4 py-6">
      <header
        class="flex flex-col gap-3 border-b border-border/60 pb-4 sm:flex-row sm:items-end sm:justify-between"
      >
        <div>
          <h1 class="text-base font-semibold">插话队列 Demo</h1>
          <p class="mt-1 max-w-2xl text-sm text-muted-foreground">
            运行中回车：消息排进会话收件箱，默认在下一次模型调用前送达。每条可以
            <Zap class="inline h-3 w-3" /> 立即发送（前台工具转后台继续跑，跑完发通知），或
            <ListEnd class="inline h-3 w-3" />
            延后到本轮结束后再发；送达前可以撤回，点停止会把没送达的消息退回输入框。
            界面是真实组件，只有后端是模拟的。
          </p>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <button
            type="button"
            class="rounded-md border border-border bg-background px-3 py-1.5 text-sm hover:bg-muted/60 disabled:opacity-50"
            :disabled="autoplaying"
            @click="autoplay"
          >
            自动演示
          </button>
          <button
            type="button"
            class="rounded-md border border-border bg-background px-3 py-1.5 text-sm hover:bg-muted/60"
            @click="reset"
          >
            重置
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

      <div class="grid gap-4 lg:grid-cols-[minmax(0,1fr)_320px]">
        <section
          class="inbox-demo-chat overflow-hidden rounded-xl border border-border/70"
          aria-label="对话"
        >
          <ChatCard
            :messages="store.messages[CONV] ?? []"
            :conversation-id="CONV"
            conversation-title="插话队列"
            :is-streaming="store.isConversationStreaming(CONV)"
            class="h-full w-full"
            @send="onSend"
            @stop="stopRun"
          >
            <template #composer-toolbar>
              <span class="text-xs text-muted-foreground">
                {{ running ? '运行中：回车排队' : '空闲：回车开始' }}
              </span>
            </template>
          </ChatCard>
        </section>

        <aside class="flex min-w-0 flex-col gap-4">
          <section class="rounded-xl border border-border/70 p-4" aria-labelledby="inbox-table">
            <h2 id="inbox-table" class="mb-3 text-sm font-medium">session_inbox（模拟后端）</h2>
            <p v-if="rows.length === 0" class="text-xs text-muted-foreground">
              运行中发送的消息会出现在这里。
            </p>
            <ul v-else class="flex flex-col gap-2">
              <li
                v-for="row in rows"
                :key="row.id"
                class="flex items-center gap-2 rounded-md border border-border/50 px-2 py-1.5 text-xs"
              >
                <span class="shrink-0 tabular-nums text-muted-foreground">#{{ row.id }}</span>
                <span class="min-w-0 flex-1 truncate">
                  {{ row.kind === 'task_notification' ? '后台任务通知' : row.text }}
                </span>
                <span
                  v-if="row.kind === 'user_message'"
                  class="shrink-0 text-xs text-muted-foreground"
                >
                  {{ row.deliver }}
                </span>
                <span
                  class="shrink-0 rounded px-1.5 py-0.5 text-xs"
                  :class="{
                    'bg-primary/10 text-primary': row.status === 'pending',
                    'bg-muted text-muted-foreground': row.status === 'delivered',
                    'bg-destructive/10 text-destructive': row.status === 'withdrawn',
                  }"
                >
                  {{ statusLabel[row.status] }}
                </span>
              </li>
            </ul>
          </section>

          <section
            class="min-h-0 flex-1 rounded-xl border border-border/70 p-4"
            aria-labelledby="inbox-log"
          >
            <h2 id="inbox-log" class="mb-3 text-sm font-medium">事件</h2>
            <ol class="flex max-h-80 flex-col gap-1.5 overflow-y-auto text-xs" aria-live="polite">
              <li v-for="(item, i) in log" :key="log.length - i" class="flex gap-2">
                <span class="shrink-0 tabular-nums text-muted-foreground">{{ item.at }}</span>
                <span class="min-w-0">{{ item.text }}</span>
              </li>
            </ol>
          </section>
        </aside>
      </div>
    </div>
  </main>
</template>

<style scoped>
.inbox-demo-chat {
  height: min(760px, calc(100dvh - 180px));
  min-height: 520px;
}
</style>
