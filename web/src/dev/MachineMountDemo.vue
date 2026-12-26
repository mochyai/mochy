<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import axios, { type AxiosAdapter, type InternalAxiosRequestConfig } from 'axios'
import { Moon, Sun } from '@/shared/icons'
import ChatCard from '@/components/chat/ChatCard.vue'
import SessionCapsule from '@/components/chat/sessionPanel/SessionCapsule.vue'
import SessionPanelSections from '@/components/chat/sessionPanel/SessionPanelSections.vue'
import type { DraftConfig } from '@/features/agent/sessionTypes'
import { useMachineStore } from '@/features/machines/stores/machineStore'
import type { UserMachine } from '@/features/machines/types'
import { nativeTransport, setTransport } from '@/shared/api/transport'
import { createWireStreamHandler } from '@/features/chat/composables/wireStreamHandler'
import type { WireStreamHandler } from '@/features/chat/composables/wireStreamHandler'
import { useChatStore } from '@/features/chat/stores/chatStore'
import type { ImageAttachment, Message } from '@/features/chat/types'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import type { WireEvent } from '@/shared/types'

// Real ChatCard, the session panel's capsule and computer list, tool bubbles (incl. the server-prompt gate),
// chat + machine stores and AG-UI stream handler. Only the backend is simulated:
// the machine/session/question endpoints and a scripted agent run. The approval
// wording mirrors devops-backend internal/service/mount_approver.go.
const CONV = 'tree_machine_mount_demo'
const AWAY_MS = 20_000 // demo away window; production comes from the question broker
const LATENCY_MS = 320

const preferences = usePreferenceStore()
// The computer list is the session panel's; the rest of its draft plays no part here.
const draft = ref<DraftConfig>({
  model: '',
  tools: [],
  skills: [],
  thinking: 'high',
  imageModel: '',
})
const store = useChatStore()
const machines = useMachineStore()

const iso = (msAgo: number) => new Date(Date.now() - msAgo).toISOString()
const MACHINES: UserMachine[] = [
  {
    id: 'm-af3d6cdf-8b1e-4c52-9d0a-3e7f51c2b8a4',
    name: 'studio-mac',
    os: 'darwin',
    arch: 'arm64',
    hostname: 'studio-mac',
    fingerprint: 'SHA256:3f9a0b7e…c21e',
    client_version: '0.1.0',
    online: true,
    created_at: iso(6 * 3600_000),
    last_seen_at: iso(5_000),
  },
  {
    id: 'm-19c07d2a-55f0-4e8b-a6d3-0b8e4f7a1c90',
    name: '家里的 Mac mini',
    os: 'darwin',
    arch: 'arm64',
    hostname: 'mac-mini.local',
    fingerprint: 'SHA256:91d4e2aa…07bf',
    client_version: '0.1.0',
    online: false,
    created_at: iso(9 * 86400_000),
    last_seen_at: iso(3 * 86400_000),
  },
]
const TARGET = MACHINES[0] as UserMachine
const WORKDIR = '/Users/me'
const REPO = '~/code/my-app'

// ---------------------------------------------------------------------------
// Server-side wording (copy of mount_approver.go; nothing comes from the model)
// ---------------------------------------------------------------------------

const MOUNT_ALLOW = '允许'
const MOUNT_DENY = '拒绝'

interface PromptOption {
  label: string
  description: string
}
interface Prompt {
  kind: string
  question: string
  detail: string
  header: string
  options: PromptOption[]
  default: string
}

const machineLabel = (m: UserMachine) => {
  const name = m.name || m.id
  return m.hostname && m.hostname !== name ? `${name}（${m.hostname}）` : name
}

function mountPrompt(m: UserMachine, current?: UserMachine): Prompt {
  let allow = 'Agent 可以在这台电脑上以你的身份运行命令、读写文件，直到你在输入框里卸载它'
  let deny = 'Agent 会继续在容器里工作'
  if (current && current.id !== m.id) {
    allow += `；本会话将不再能使用「${machineLabel(current)}」`
    deny = `本会话仍使用「${machineLabel(current)}」`
  }
  return {
    kind: 'mount_machine',
    question: `是否允许本会话使用你的电脑「${machineLabel(m)}」？`,
    detail: `允许后，${allow}。拒绝后，${deny}。`,
    header: '使用电脑',
    options: [
      { label: MOUNT_ALLOW, description: allow },
      { label: MOUNT_DENY, description: deny },
    ],
    default: MOUNT_DENY,
  }
}

// Model-facing tool errors, copied from internal/tools/env.go.
const ERR_DECLINED = `the user declined to let this conversation use their computer "${TARGET.name}"; stay on a container or ask the user why access was refused`
const ERR_UNANSWERED = `could not get permission to use "${TARGET.name}": the user was away and did not answer, so access stays denied; continue on a container and tell the user you need their computer`
const ERR_UNMOUNTED = `user machine "${TARGET.name}" was unmounted from this conversation by the user; use use_environment to switch to another environment`

// ---------------------------------------------------------------------------
// Simulated backend state + log
// ---------------------------------------------------------------------------

type QuestionStatus = 'pending' | 'answered' | 'timed_out' | 'cancelled'
type Outcome = 'allow' | 'deny' | 'timed_out' | 'cancelled'
interface Question {
  toolCallId: string
  prompt: Prompt
  status: QuestionStatus
  awaySince: number | null
  engaged: boolean
  timer?: ReturnType<typeof setTimeout>
  resolve: (outcome: Outcome) => void
}

const server = reactive({ mount: '', question: null as Question | null })
const log = ref<{ at: string; text: string; tone: 'run' | 'tool' | 'prompt' | 'mount' | 'http' }[]>(
  []
)
const addLog = (text: string, tone: (typeof log.value)[number]['tone']) => {
  const at = new Date().toLocaleTimeString('zh-CN', { hour12: false })
  log.value.unshift({ at, text, tone })
  if (log.value.length > 60) log.value.pop()
}
const pending = computed(() => server.question?.status === 'pending')
const mountedName = computed(
  () => MACHINES.find((m) => m.id === server.mount)?.name ?? '未挂载（容器）'
)

// ---------------------------------------------------------------------------
// Fake endpoints (everything else passes through to the real adapter)
// ---------------------------------------------------------------------------

const wait = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms))
const body = <T,>(config: InternalAxiosRequestConfig): T =>
  (typeof config.data === 'string' ? JSON.parse(config.data) : (config.data ?? {})) as T

const demoAdapter: AxiosAdapter = async (config: InternalAxiosRequestConfig) => {
  const url = config.url ?? ''
  const method = (config.method ?? 'get').toLowerCase()
  const respond = (status: number, data: unknown) => {
    const response = { data, status, statusText: String(status), headers: {}, config }
    if (status >= 400) {
      throw new axios.AxiosError(`HTTP ${status}`, String(status), config, {}, response)
    }
    return response
  }

  if (/\/api\/machines$/.test(url) && method === 'get') {
    await wait(180)
    return respond(200, { machines: MACHINES })
  }

  if (/\/api\/branches\/[^/]+\/environment$/.test(url) && method === 'get') {
    return respond(200, {
      branch_id: CONV,
      tree_id: CONV,
      focus: { kind: 'none' },
      mounts: server.mount ? [{ machine_id: server.mount, attached_at: iso(0) }] : [],
    })
  }

  if (/\/api\/branches\/[^/]+\/environment\/mounts$/.test(url)) {
    await wait(LATENCY_MS)
    if (method === 'delete') {
      server.mount = ''
      addLog(`DELETE /branches/${CONV}/environment/mounts → 卸载（用户操作，不写 run 流）`, 'http')
      return respond(204, null)
    }
    const { machine_id: machineId = '' } = body<{ machine_id?: string }>(config)
    const machine = MACHINES.find((m) => m.id === machineId)
    if (machineId && !machine?.online) return respond(409, { error: 'machine offline' })
    server.mount = machineId
    addLog(
      `POST /branches/${CONV}/environment/mounts → ${machine ? `挂载「${machine.name}」` : '卸载'}（用户操作，不写 run 流）`,
      'http'
    )
    return respond(204, null)
  }

  const question = url.match(/\/questions\/([^/]+)\/(answer|presence)$/)
  if (question) {
    const q = server.question
    const toolCallId = decodeURIComponent(question[1] ?? '')
    if (question[2] === 'presence') {
      const { watching, engaged } = body<{ watching: boolean; engaged: boolean }>(config)
      if (q && q.toolCallId === toolCallId) onPresence(q, watching, engaged)
      return respond(204, null)
    }
    await wait(LATENCY_MS)
    if (!q || q.toolCallId !== toolCallId || q.status !== 'pending') {
      addLog('POST answer → 409 QUESTION_NOT_PENDING', 'http')
      return respond(409, { code: 'QUESTION_NOT_PENDING' })
    }
    const { answers } = body<{ answers: { selected: string[] }[] }>(config)
    const choice = answers?.[0]?.selected?.[0]
    if (!choice || !q.prompt.options.some((o) => o.label === choice)) {
      return respond(400, { error: 'bad answer' })
    }
    addLog(`POST /questions/${toolCallId}/answer → 200（选「${choice}」）`, 'http')
    // The answer is stored; the run learns it right after and settles the card.
    setTimeout(() => settle(q, 'answered', [{ selected: [choice] }]), 60)
    return respond(200, { status: 'ok' })
  }

  return nativeTransport.adapter(config)
}

// The away clock runs only while no tab watches and the user has not started.
function onPresence(q: Question, watching: boolean, engaged: boolean) {
  if (q.status !== 'pending') return
  if (engaged) q.engaged = true
  const away = !watching && !q.engaged
  if (!away && q.awaySince !== null) {
    q.awaySince = null
    clearTimeout(q.timer)
    addLog('页面在看 → 服务端停止离开计时', 'prompt')
    emitPending(q)
  } else if (away && q.awaySince === null) {
    startAwayClock(q)
    addLog(
      `页面隐藏/失焦 → 开始离开计时（${AWAY_MS / 1000}s 后默认「${q.prompt.default}」）`,
      'prompt'
    )
    emitPending(q)
  }
}

function startAwayClock(q: Question) {
  q.awaySince = Date.now()
  clearTimeout(q.timer)
  q.timer = setTimeout(() => settle(q, 'timed_out'), AWAY_MS)
}

function emitPending(q: Question) {
  const awaySince = q.engaged ? null : q.awaySince
  emit({
    type: 'CUSTOM',
    name: 'ask_user_question',
    value: {
      tool_call_id: q.toolCallId,
      status: 'pending',
      prompt: q.prompt,
      ...(q.engaged ? { engaged: true } : {}),
      ...(awaySince !== null
        ? {
            expires_in_ms: Math.max(0, awaySince + AWAY_MS - Date.now()),
            timeout_ms: AWAY_MS,
          }
        : {}),
    },
  })
}

function settle(
  q: Question,
  status: Exclude<QuestionStatus, 'pending'>,
  answers?: { selected: string[] }[]
) {
  if (q.status !== 'pending') return
  clearTimeout(q.timer)
  q.status = status
  emit({
    type: 'CUSTOM',
    name: 'ask_user_question',
    value: { tool_call_id: q.toolCallId, status, prompt: q.prompt },
  })
  if (status !== 'cancelled') {
    emit({
      type: 'CUSTOM',
      name: 'tool_result_metadata',
      value: {
        tool_call_id: q.toolCallId,
        ask_user_question: { status, prompt: q.prompt, ...(answers ? { answers } : {}) },
      },
    })
  }
  const choice = answers?.[0]?.selected[0]
  q.resolve(status === 'answered' ? (choice === MOUNT_ALLOW ? 'allow' : 'deny') : status)
}

// ---------------------------------------------------------------------------
// Scripted agent run, streamed through the real AG-UI handler
// ---------------------------------------------------------------------------

class Cancelled extends Error {}
const running = ref(false)
const progress = reactive({ checked: false, synced: false })
let handler: WireStreamHandler | null = null
let token = { cancelled: false }
let seq = 0
let suggestion = ''

function describe(event: Record<string, unknown>): string | null {
  switch (event.type) {
    case 'RUN_STARTED':
    case 'RUN_FINISHED':
      return String(event.type)
    case 'RUN_ERROR':
      return `RUN_ERROR ${String(event.code ?? '')}`
    case 'TOOL_CALL_START':
      return `TOOL_CALL_START ${String(event.toolCallName)}`
    case 'TOOL_CALL_RESULT': {
      const content = String(event.content ?? '')
      return `TOOL_CALL_RESULT ${content.length > 90 ? `${content.slice(0, 90)}…` : content}`
    }
    case 'CUSTOM': {
      const value = event.value as Record<string, unknown>
      if (event.name === 'machine_mount') return `CUSTOM machine_mount ${String(value.machine_id)}`
      if (event.name === 'ask_user_question') {
        const clock =
          typeof value.expires_in_ms === 'number'
            ? ` · 剩 ${Math.ceil(value.expires_in_ms / 1000)}s`
            : ''
        return `CUSTOM ask_user_question ${String(value.status)}${clock}`
      }
      if (event.name === 'tool_result_metadata') return 'CUSTOM tool_result_metadata（定稿答案）'
      return `CUSTOM ${String(event.name)}`
    }
    default:
      return null
  }
}

function emit(event: Record<string, unknown>) {
  handler?.handleEvent(event as unknown as WireEvent)
  const text = describe(event)
  if (!text) return
  const tone =
    event.type === 'CUSTOM'
      ? event.name === 'machine_mount'
        ? 'mount'
        : 'prompt'
      : String(event.type).startsWith('TOOL')
        ? 'tool'
        : 'run'
  addLog(text, tone)
}

async function tick(ms: number, own: { cancelled: boolean }) {
  await wait(ms)
  if (own.cancelled) throw new Cancelled()
}

// Mirrors devops-backend aguiStreamEncoder (internal/api/chat.go): one assistant
// message id per model round; its reasoning, text and tool calls all hang off it,
// and the open streams close together when the round ends.
interface Round {
  id: string
  reasoning: boolean
  text: boolean
  tools: string[]
}
let round: Round | null = null
const openRound = () => (round ??= { id: `msg_${++seq}`, reasoning: false, text: false, tools: [] })

function closeReasoning() {
  if (!round?.reasoning) return
  emit({ type: 'REASONING_MESSAGE_END', messageId: `${round.id}:reasoning` })
  emit({ type: 'REASONING_END', messageId: round.id })
  round.reasoning = false
}

function endRound() {
  if (!round) return
  closeReasoning()
  for (const id of [...round.tools].sort()) emit({ type: 'TOOL_CALL_END', toolCallId: id })
  if (round.text) emit({ type: 'TEXT_MESSAGE_END', messageId: round.id })
  round = null
}

async function streamReasoning(text: string, own: { cancelled: boolean }) {
  const r = openRound()
  if (!r.reasoning) {
    emit({ type: 'REASONING_START', messageId: r.id })
    emit({ type: 'REASONING_MESSAGE_START', messageId: `${r.id}:reasoning`, role: 'reasoning' })
    r.reasoning = true
  }
  for (let i = 0; i < text.length; i += 4) {
    const delta = text.slice(i, i + 4)
    emit({ type: 'REASONING_MESSAGE_CONTENT', messageId: `${r.id}:reasoning`, delta })
    await tick(30, own)
  }
}

async function streamText(text: string, own: { cancelled: boolean }) {
  const r = openRound()
  closeReasoning()
  if (!r.text) {
    emit({ type: 'TEXT_MESSAGE_START', messageId: r.id, role: 'assistant' })
    r.text = true
  }
  for (let i = 0; i < text.length; i += 3) {
    emit({ type: 'TEXT_MESSAGE_CONTENT', messageId: r.id, delta: text.slice(i, i + 3) })
    await tick(32, own)
  }
  await tick(220, own)
}

// Streams the call into the current round, then ends the round: the tool only
// runs once the model turn is over, so its result arrives after TOOL_CALL_END.
async function callTool(name: string, args: Record<string, unknown>, own: { cancelled: boolean }) {
  const r = openRound()
  closeReasoning()
  const id = `call_${++seq}`
  r.tools.push(id)
  emit({ type: 'TOOL_CALL_START', toolCallId: id, toolCallName: name, parentMessageId: r.id })
  const json = JSON.stringify(args)
  for (let i = 0; i < json.length; i += 6) {
    emit({ type: 'TOOL_CALL_ARGS', toolCallId: id, delta: json.slice(i, i + 6) })
    await tick(18, own)
  }
  endRound()
  return id
}

const result = (toolCallId: string, content: string) =>
  emit({ type: 'TOOL_CALL_RESULT', toolCallId, messageId: `r-${toolCallId}`, content })
// A failed tool reaches the model as {"error": ...}, as the backend's toolErrorHandler writes it.
const failure = (toolCallId: string, error: string) => result(toolCallId, JSON.stringify({ error }))

// use_environment: switching to an unmounted machine asks the user first; the
// server writes the question, and a mount change reaches the chip as machine_mount.
async function useEnvironment(own: { cancelled: boolean }): Promise<boolean> {
  const id = await callTool('use_environment', { environment_id: TARGET.id }, own)
  await tick(450, own)
  const success = () =>
    result(
      id,
      JSON.stringify({
        environment_id: TARGET.id,
        info: {
          ID: TARGET.id,
          Kind: 'user_machine',
          WorkDir: WORKDIR,
          Meta: { name: TARGET.name, os: TARGET.os, arch: TARGET.arch, mounted: 'true' },
        },
      })
    )
  if (server.mount === TARGET.id) {
    success()
    return true
  }
  const current = MACHINES.find((m) => m.id === server.mount)
  const outcome = await new Promise<Outcome>((resolve) => {
    const q: Question = {
      toolCallId: id,
      prompt: mountPrompt(TARGET, current),
      status: 'pending',
      awaySince: null,
      engaged: false,
      resolve,
    }
    server.question = q
    // Nobody has reported yet: the clock runs until the first heartbeat.
    startAwayClock(q)
    emitPending(q)
  })
  if (own.cancelled) throw new Cancelled()
  await tick(260, own)
  if (outcome === 'allow') {
    server.mount = TARGET.id
    emit({ type: 'CUSTOM', name: 'machine_mount', value: { machine_id: TARGET.id } })
    success()
    await tick(400, own)
    return true
  }
  failure(id, outcome === 'timed_out' ? ERR_UNANSWERED : ERR_DECLINED)
  await tick(500, own)
  if (outcome === 'timed_out') {
    await streamText(
      '挂载请求一直没人回应，已按默认拒绝，我先停在这里。你回来后可以在输入框左下角挂载电脑，或者回我一句，我再申请一次。',
      own
    )
  } else {
    await streamText(
      '好，不用你的电脑。容器里没有这份工作区，我能在容器里 clone 远端看最近的提交，但看不到你本地落后多少。\n\n想继续查本地的话，在输入框左下角挂载电脑，或者直接告诉我。',
      own
    )
  }
  suggestion = '还是用我的电脑吧'
  return false
}

// Returns false when the machine was unmounted under the run.
async function bash(
  command: string,
  description: string,
  stdout: string,
  ms: number,
  own: { cancelled: boolean }
): Promise<boolean> {
  const id = await callTool('bash', { command, description }, own)
  await tick(ms, own)
  if (server.mount !== TARGET.id) {
    failure(id, ERR_UNMOUNTED)
    await tick(500, own)
    await streamText(
      '你刚在输入框里卸载了电脑，我先停在这里。需要继续的话重新挂载，或者直接告诉我。',
      own
    )
    return false
  }
  result(id, JSON.stringify({ stdout, stderr: '' }))
  await tick(300, own)
  return true
}

const LOG_LINES = [
  'c115719 Merge pull request #71 from octocat/feat/thinking-icons',
  'e4f75b3 feat(ui): refresh thinking state icons',
  'a639233 Merge pull request #70 from octocat/feat/client-download',
  '031db69 feat(machines): link the client release in the pairing flow',
  '42250e6 Merge pull request #69 from octocat/feat/user-machines',
  'ce227c0 feat: user machines in chat, AskUserQuestion hardening',
].join('\n')

async function checkRepo(own: { cancelled: boolean }): Promise<boolean> {
  return (
    (await bash(
      `cd ${REPO} && git fetch origin && git status -sb | head -1`,
      'Fetch and compare local main with origin',
      '## main...origin/main [behind 169]',
      1300,
      own
    )) &&
    (await bash(
      'git log --oneline main..origin/main | head -6',
      'List the newest commits missing locally',
      LOG_LINES,
      700,
      own
    )) &&
    (await bash(
      'git status --porcelain | wc -l',
      'Count uncommitted changes',
      '       0',
      500,
      own
    ))
  )
}

async function script(own: { cancelled: boolean }, first: boolean) {
  await tick(450, own)
  if (progress.synced) {
    await streamReasoning('本地已经快进过了，不需要再操作。', own)
    await streamText('本地 `main` 已经和 `origin/main` 一致，没有需要同步的提交。', own)
    return
  }
  const mounted = server.mount === TARGET.id
  await streamReasoning(
    first
      ? `用户问的是本机仓库，容器里没有这份工作区。${TARGET.name} 在线，${
          mounted
            ? '已经挂载到本会话，直接切过去。'
            : '但没挂载到本会话，access 是 "not mounted: use_environment asks the user first"，切过去时服务端会先问用户。'
        }`
      : mounted
        ? '电脑已挂载，可以直接在本地仓库操作。'
        : '电脑没挂载，要先通过 use_environment 申请，服务端会再问一次用户。',
    own
  )
  if (first) await streamText('这个仓库在你的电脑上，容器里没有。我先切换到你的电脑。', own)
  else if (!mounted) await streamText('要先用你的电脑，我再申请一次。', own)
  if (first || !mounted) {
    if (!(await useEnvironment(own))) return
    if (!mounted) await streamText('已切换到你的电脑。先看本地和远端差多少。', own)
  }
  if (!progress.checked) {
    if (!(await checkRepo(own))) return
    progress.checked = true
    await streamText(
      '本地 `main` 落后 `origin/main` **169** 个提交，工作区没有未提交的改动，可以直接快进。\n\n最近合进来的：\n\n- #71 思考状态图标更新\n- #70 配对流程里加了客户端下载链接\n- #69 用户电脑接入\n\n要我执行 `git merge --ff-only origin/main` 吗？',
      own
    )
    suggestion = '快进吧'
    return
  }
  if (
    !(await bash(
      `cd ${REPO} && git merge --ff-only origin/main`,
      'Fast-forward local main',
      'Updating 3e02dd3..c115719\nFast-forward\n 214 files changed, 18342 insertions(+), 2051 deletions(-)',
      1600,
      own
    ))
  )
    return
  if (
    !(await bash(
      'git status -sb | head -1',
      'Confirm main matches origin',
      '## main...origin/main',
      400,
      own
    ))
  )
    return
  progress.synced = true
  await streamText('已快进到 `c115719`，本地 `main` 和 `origin/main` 一致了。', own)
}

async function runAgent(first: boolean) {
  const own = { cancelled: false }
  token = own
  running.value = true
  suggestion = ''
  const { requestId } = store.beginStreamingRequest(CONV, 'Claude Opus 5.5')
  handler = createWireStreamHandler({
    getConversationId: () => CONV,
    messagesMap: computed(() => store.messages),
    onRunComplete: () => store.completeStreamingRequest(requestId),
    onMachineMount: (machineId) => machines.applyServerMount(CONV, machineId),
  })
  const runId = `run-${++seq}`
  emit({ type: 'RUN_STARTED', threadId: CONV, runId })
  try {
    await script(own, first)
    endRound()
    emit({ type: 'RUN_FINISHED', threadId: CONV, runId })
    running.value = false
    if (suggestion) setComposer(suggestion)
  } catch (error) {
    if (!(error instanceof Cancelled)) throw error
  }
}

function stopRun() {
  if (!running.value) return
  token.cancelled = true
  const q = server.question
  if (q?.status === 'pending') settle(q, 'cancelled')
  endRound()
  emit({ type: 'RUN_ERROR', code: 'cancelled', message: 'cancelled' })
  running.value = false
}

function onSend({ text }: { text: string; attachments?: ImageAttachment[] }) {
  const trimmed = text.trim()
  if (!trimmed) return
  if (running.value) {
    addLog('运行中发送：本页不模拟插话队列，已忽略', 'run')
    return
  }
  const first = !(store.messages[CONV] ?? []).some((m) => m.role === 'user')
  const user: Message = {
    id: `user-${++seq}`,
    conversationId: CONV,
    role: 'user',
    content: trimmed,
    timestamp: Date.now(),
    status: 'sent',
  }
  store.setConversationMessages(CONV, [...(store.messages[CONV] ?? []), user])
  void runAgent(first)
}

function timeOutNow() {
  const q = server.question
  if (q?.status !== 'pending') return
  addLog('手动触发：无人作答满离开窗口', 'prompt')
  settle(q, 'timed_out')
}

// ---------------------------------------------------------------------------
// Composer helpers (drive the real ChatInput through DOM events)
// ---------------------------------------------------------------------------

const composer = () => document.querySelector<HTMLTextAreaElement>('textarea[aria-label="消息"]')
function setComposer(text: string) {
  const textarea = composer()
  if (!textarea) return
  textarea.value = text
  textarea.dispatchEvent(new Event('input', { bubbles: true }))
}
async function typeAndEnter(text: string) {
  const textarea = composer()
  if (!textarea) return
  textarea.focus()
  for (const ch of text) {
    textarea.value += ch
    textarea.dispatchEvent(new Event('input', { bubbles: true }))
    await wait(40)
  }
  await wait(250)
  textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
}

let epoch = 0
async function restart(autoplay = true) {
  const mine = ++epoch
  token.cancelled = true
  // Settle it so the old run's await resolves and sees the cancelled token.
  if (server.question?.status === 'pending') settle(server.question, 'cancelled')
  if (running.value) store.abortStreamingRequest(CONV)
  running.value = false
  handler = null
  round = null
  server.mount = ''
  server.question = null
  progress.checked = false
  progress.synced = false
  log.value = []
  store.setConversationMessages(CONV, [])
  store.setDraft(CONV, '')
  machines.applyServerMount(CONV, '')
  setComposer('')
  if (!autoplay) return
  await wait(500)
  if (mine === epoch)
    await typeAndEnter('我电脑上的 my-app 是不是很久没同步了？帮我看看本地 main 落后远端多少。')
}

// Swap during setup: child onMounted hooks (the chip's machine load) run before ours.
setTransport({ fetch: nativeTransport.fetch, adapter: demoAdapter })
onMounted(() => void restart())
onBeforeUnmount(() => {
  void restart(false)
  setTransport()
})
</script>

<template>
  <main class="mount-demo min-h-[100dvh] bg-background text-foreground">
    <div class="mx-auto flex w-full max-w-6xl flex-col gap-4 px-4 py-6">
      <header
        class="flex flex-col gap-3 border-b border-border/60 pb-4 sm:flex-row sm:items-end sm:justify-between"
      >
        <div>
          <h1 class="text-base font-semibold">切换到用户电脑 Demo</h1>
          <p class="mt-1 max-w-2xl text-sm text-muted-foreground">
            Agent 调
            <code>use_environment</code> 申请你的电脑，工具卡下方展开服务端写的「系统确认」。
            点「允许」后输入框的电脑标签随 <code>machine_mount</code> 更新，Agent
            在你电脑上继续跑命令。 切到别的窗口卡片会倒计时（演示窗口
            {{ AWAY_MS / 1000 }} 秒），到时默认拒绝；
            运行中可以在电脑标签里卸载。界面是真实组件，模型回复与后端均为脚本模拟。
          </p>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <button
            type="button"
            class="rounded-md border border-border bg-background px-3 py-1.5 text-sm hover:bg-muted/60 disabled:opacity-50"
            :disabled="!pending"
            @click="timeOutNow"
          >
            模拟无人作答
          </button>
          <button
            type="button"
            class="rounded-md border border-border bg-background px-3 py-1.5 text-sm hover:bg-muted/60"
            @click="restart()"
          >
            重新开始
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
          class="mount-demo-chat overflow-hidden rounded-xl border border-border/70"
          aria-label="对话"
        >
          <ChatCard
            :messages="store.messages[CONV] ?? []"
            :conversation-id="CONV"
            conversation-title="本地仓库同步"
            :is-streaming="store.isConversationStreaming(CONV)"
            class="h-full w-full"
            @send="onSend"
            @stop="stopRun"
          >
            <template #header-actions>
              <SessionCapsule :conversation-id="CONV" :open="false" :running="0" />
            </template>
          </ChatCard>
        </section>

        <aside class="flex min-w-0 flex-col gap-4">
          <section class="rounded-xl border border-border/70 p-2" aria-label="挂载的电脑">
            <SessionPanelSections
              :draft="draft"
              section="machine"
              :conversation-id="CONV"
              :tools="[]"
              :skills="[]"
              :running="[]"
              :ended="[]"
              :monitors="{ active: [], ended: [] }"
            />
          </section>
          <section class="rounded-xl border border-border/70 p-4" aria-labelledby="mount-state">
            <h2 id="mount-state" class="mb-3 text-sm font-medium">服务端状态（模拟）</h2>
            <dl class="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1.5 text-xs">
              <dt class="text-muted-foreground">本会话挂载</dt>
              <dd class="truncate">{{ mountedName }}</dd>
              <dt class="text-muted-foreground">挂载审批</dt>
              <dd>
                <span
                  v-if="server.question"
                  class="rounded px-1.5 py-0.5 text-xs"
                  :class="{
                    'bg-primary/10 text-primary': server.question.status === 'pending',
                    'bg-muted text-muted-foreground': server.question.status !== 'pending',
                  }"
                >
                  {{ server.question.status }}
                </span>
                <span v-else class="text-muted-foreground">无</span>
              </dd>
              <dt class="text-muted-foreground">离开计时</dt>
              <dd>{{ server.question?.awaySince ? '计时中' : '未计时' }}</dd>
            </dl>
          </section>

          <section
            class="min-h-0 flex-1 rounded-xl border border-border/70 p-4"
            aria-labelledby="mount-log"
          >
            <h2 id="mount-log" class="mb-3 text-sm font-medium">事件</h2>
            <ol
              class="flex max-h-[28rem] flex-col gap-1.5 overflow-y-auto text-xs"
              aria-live="polite"
            >
              <li v-for="(item, i) in log" :key="log.length - i" class="flex gap-2">
                <span class="shrink-0 tabular-nums text-muted-foreground">{{ item.at }}</span>
                <span
                  class="min-w-0 break-words font-mono"
                  :class="{
                    'text-primary': item.tone === 'prompt',
                    'text-emerald-600 dark:text-emerald-400': item.tone === 'mount',
                    'text-foreground': item.tone === 'http',
                    'text-muted-foreground': item.tone === 'run' || item.tone === 'tool',
                  }"
                  >{{ item.text }}</span
                >
              </li>
            </ol>
          </section>
        </aside>
      </div>
    </div>
  </main>
</template>

<style scoped>
.mount-demo-chat {
  height: min(780px, calc(100dvh - 180px));
  min-height: 560px;
}
</style>
