<script setup lang="ts">
import { onBeforeUnmount, provide, reactive, ref, watch } from 'vue'
import ToolCallBubble from '@/components/chat/toolCall/ToolCallBubble.vue'
import { askUserKey, type AskUserTransport } from '@/features/chat/composables/askUserQuestion'
import type { AskUserAnswer, ToolCallState } from '@/features/chat/types'
import type { AskUserAnswerPayload } from '@/features/chat/composables/askUserQuestion'

// In-page stand-in for the backend registry: same lease, away-clock and settle rules.
interface DemoOption {
  label: string
  description: string
  preview?: string
}
interface DemoQuestion {
  question: string
  header: string
  multiSelect: boolean
  options: DemoOption[]
}
interface DemoCase {
  id: string
  title: string
  hint: string
  questions: DemoQuestion[]
  toolCall: ToolCallState
  watchers: Map<string, number>
  awaySince: number
  engaged: boolean
  timer?: ReturnType<typeof setTimeout>
  modelText: string
  log: string[]
}

const originalDark = document.documentElement.classList.contains('dark')
const dark = ref(originalDark)
watch(dark, (value) => document.documentElement.classList.toggle('dark', value))
const timeoutSeconds = ref(15)
// Production is 30 min; a short option lets the demo show the abandon path.
const engagedSeconds = ref(1800)
const leaseMs = 30_000
const latencyMs = 300

const multiQuestions: DemoQuestion[] = [
  {
    question: '数据库用哪个？',
    header: '数据库',
    multiSelect: false,
    options: [
      {
        label: 'Postgres (Recommended)',
        description: '团队已有运维经验，支持 JSONB',
        preview: 'CREATE TABLE users (\n  id bigserial PRIMARY KEY,\n  profile jsonb\n);',
      },
      {
        label: 'MySQL',
        description: '另一个项目在用',
        preview: 'CREATE TABLE users (\n  id BIGINT AUTO_INCREMENT PRIMARY KEY\n);',
      },
    ],
  },
  {
    question: '首版要做哪些功能？',
    header: '功能',
    multiSelect: true,
    options: [
      { label: '登录', description: 'OIDC 单点登录' },
      { label: '计费', description: '按量计费 + 账单' },
      { label: '搜索', description: '全文检索' },
    ],
  },
]
const singleQuestions: DemoQuestion[] = [
  {
    question: '部署到哪个环境？',
    header: '环境',
    multiSelect: false,
    options: [
      { label: '预发 (Recommended)', description: '先在预发验证' },
      { label: '生产', description: '直接上线' },
      { label: '只构建镜像', description: '不部署' },
    ],
  },
]

const now = () => Date.now()
const stamp = () => new Date().toLocaleTimeString('zh-CN', { hour12: false })

function makeCase(id: string, title: string, hint: string, questions: DemoQuestion[]): DemoCase {
  return reactive({
    id,
    title,
    hint,
    questions,
    toolCall: { id, name: 'AskUserQuestion', args: { questions }, status: 'running' },
    watchers: new Map(),
    awaySince: 0,
    engaged: false,
    modelText: '',
    log: [],
  }) as DemoCase
}

const cases = reactive([
  makeCase(
    'demo_multi',
    '多题 + 多选',
    '选完两题后点「提交」；选中单选项会显示预览。',
    multiQuestions
  ),
  makeCase('demo_single', '单题单选', '点选后点「提交」确认。', singleQuestions),
])

const findCase = (id: string) => cases.find((c) => c.id === id)
const pending = (c: DemoCase) => c.toolCall.meta?.askUser?.status === 'pending'
const fmt = (sec: number) => (sec >= 60 ? `${sec / 60}m` : `${sec}s`)
const windowMs = (c: DemoCase) => (c.engaged ? engagedSeconds.value : timeoutSeconds.value) * 1000

// Mirrors rescheduleLocked: drop lapsed leases, settle once nobody has watched
// for a full window, otherwise wake at the next lease end or away deadline.
function reschedule(c: DemoCase) {
  clearTimeout(c.timer)
  if (!pending(c)) return
  const t = now()
  let next = 0
  for (const [client, end] of c.watchers) {
    if (end > t) {
      next = next ? Math.min(next, end) : end
      continue
    }
    c.watchers.delete(client)
    c.awaySince = Math.max(c.awaySince, end)
    c.log.push(`${stamp()} 标签页心跳租约过期，按离开计时`)
  }
  if (!c.watchers.size) {
    const deadline = c.awaySince + windowMs(c)
    if (deadline <= t) return timeOut(c)
    next = deadline
  }
  c.timer = setTimeout(() => reschedule(c), next - t)
  publish(c)
}

// Pushes pending state; the countdown exists only while nobody watches and the
// user has not started answering.
function publish(c: DemoCase) {
  const counting = !c.engaged && !c.watchers.size
  const prev = c.toolCall.meta?.askUser
  const expiresAt = counting ? c.awaySince + windowMs(c) : undefined
  if (prev?.status === 'pending' && prev.expiresAt === expiresAt && !!prev.engaged === c.engaged)
    return
  c.toolCall.meta = {
    askUser: {
      status: 'pending',
      ...(c.engaged ? { engaged: true } : {}),
      ...(expiresAt ? { expiresAt, timeoutMs: windowMs(c) } : {}),
    },
  }
}

function start(c: DemoCase) {
  clearTimeout(c.timer)
  c.watchers.clear()
  c.awaySince = now()
  c.engaged = false
  c.modelText = ''
  c.log = [
    `${stamp()} 模型调用 AskUserQuestion；无人查看 ${fmt(timeoutSeconds.value)} 后不作答继续`,
  ]
  c.toolCall.status = 'running'
  c.toolCall.result = undefined
  c.toolCall.meta = { askUser: { status: 'pending' } }
  reschedule(c)
}

function finish(c: DemoCase, status: 'answered' | 'timed_out', answers: AskUserAnswer[]) {
  clearTimeout(c.timer)
  c.toolCall.meta = { askUser: status === 'answered' ? { status, answers } : { status } }
  c.toolCall.result = c.modelText
  c.toolCall.status = 'done'
}

function answer(c: DemoCase, given: AskUserAnswerPayload[]) {
  const answers = given.map((a): AskUserAnswer => {
    const other = a.other?.trim()
    return { selected: a.selected, ...(other ? { other } : {}) }
  })
  const parts = c.questions.map((q, i) => {
    const a = answers[i] ?? { selected: [] }
    return `"${q.question}"="${[...a.selected, ...('other' in a && a.other ? [a.other] : [])].join(', ')}"`
  })
  c.modelText = `User has answered your questions: ${parts.join(', ')}. You can now continue with the user's answers in mind.`
  finish(c, 'answered', answers)
  c.log.push(`${stamp()} 用户提交，工具返回`)
}

function timeOut(c: DemoCase) {
  const away = fmt(windowMs(c) / 1000)
  const lead = c.engaged
    ? `No response: the user started answering but left without submitting and was away for ${away}`
    : `No response: the user was away for ${away} without answering`
  c.modelText = `${lead}. Proceed using your best judgment based on the context so far, tell the user what you assumed, and re-ask later if it is still relevant.`
  finish(c, 'timed_out', [])
  c.log.push(`${stamp()} 无人查看满 ${away}，不作答结算，模型自行判断`)
}

function cancel(c: DemoCase) {
  if (!pending(c)) return
  clearTimeout(c.timer)
  c.toolCall.meta = { askUser: { status: 'cancelled' } }
  c.toolCall.status = 'done'
  c.log.push(`${stamp()} 用户点了停止，run 取消`)
}

const delay = () => new Promise((r) => setTimeout(r, latencyMs))
// Mirrors the server: a question that is no longer pending answers 409 (settled).
const transport: AskUserTransport = {
  conversationId: 'demo',
  answer: async (toolCallId, answers) => {
    await delay()
    const c = findCase(toolCallId)
    if (!c || !pending(c)) return 'settled'
    answer(c, answers)
    return 'accepted'
  },
  presence: async (toolCallId, { watching, engaged }) => {
    await delay()
    const c = findCase(toolCallId)
    if (!c || !pending(c)) return
    const client = 'this-tab'
    const was = c.watchers.has(client)
    if (watching) c.watchers.set(client, now() + leaseMs)
    else if (was) {
      c.watchers.delete(client)
      c.awaySince = now()
    }
    if (watching !== was) {
      c.log.push(
        `${stamp()} ${watching ? '页面在看 → 停止计时' : '页面隐藏/失焦/闲置 → 开始离开计时'}`
      )
    }
    if (engaged && !c.engaged) {
      c.engaged = true
      c.log.push(`${stamp()} 用户开始作答 → 隐藏倒计时，离开窗口改为 ${fmt(engagedSeconds.value)}`)
    }
    reschedule(c)
  },
}
provide(askUserKey, { bind: () => transport })

const restartAll = () => cases.forEach(start)
restartAll()
watch([timeoutSeconds, engagedSeconds], restartAll)

onBeforeUnmount(() => {
  cases.forEach((c) => clearTimeout(c.timer))
  document.documentElement.classList.toggle('dark', originalDark)
})
</script>

<template>
  <main class="h-full overflow-y-auto bg-background text-foreground">
    <div class="mx-auto max-w-3xl px-4 py-8">
      <header class="mb-6">
        <h1 class="text-xl font-semibold">AskUserQuestion · 演示</h1>
        <p class="mt-2 text-sm leading-6 text-muted-foreground">
          卡片是线上同一个组件；服务端用页面内模拟，规则和后端一致：只要页面可见、有焦点且 60
          秒内有操作，就算有人在看，问题一直等；没人看（切走标签页、窗口失焦、闲置或关掉页面）才开始计时，满时长后不作答结算，模型按上下文自行判断并告知用户。没人看时卡片才显示倒计时；用户一开始作答就不再显示，离开窗口改为
          30 分钟。截止时间以服务端为准，前端到 0 不会自己提交。
        </p>
      </header>

      <div class="mb-6 flex flex-wrap items-center gap-x-5 gap-y-3 text-sm">
        <label class="flex items-center gap-2">
          离开超时
          <select
            v-model.number="timeoutSeconds"
            class="rounded-md border border-border bg-background px-2 py-1"
          >
            <option :value="8">8 秒</option>
            <option :value="15">15 秒</option>
            <option :value="30">30 秒（默认）</option>
          </select>
        </label>
        <label class="flex items-center gap-2">
          作答后离开超时
          <select
            v-model.number="engagedSeconds"
            class="rounded-md border border-border bg-background px-2 py-1"
          >
            <option :value="20">20 秒（演示用）</option>
            <option :value="1800">30 分钟（默认）</option>
          </select>
        </label>
        <label class="flex items-center gap-2">
          <input v-model="dark" type="checkbox" class="accent-primary" />深色模式
        </label>
        <button class="demo-button border border-border hover:bg-muted/50" @click="restartAll">
          全部重新开始
        </button>
      </div>

      <div class="flex flex-col gap-8">
        <section v-for="c in cases" :key="c.id" :aria-label="c.title">
          <div class="mb-2 flex flex-wrap items-baseline justify-between gap-2">
            <h2 class="font-medium">{{ c.title }}</h2>
            <div class="flex gap-2">
              <button
                class="demo-button border border-border hover:bg-muted/50"
                :disabled="!pending(c)"
                @click="cancel(c)"
              >
                停止 run
              </button>
              <button class="demo-button border border-border hover:bg-muted/50" @click="start(c)">
                重新提问
              </button>
            </div>
          </div>
          <p class="mb-3 text-sm text-muted-foreground">{{ c.hint }}</p>
          <div class="demo-bubble">
            <ToolCallBubble :tool-call="c.toolCall" />
          </div>
          <div class="mt-3 grid gap-3 text-xs md:grid-cols-2">
            <div>
              <h3 class="mb-1 font-medium text-muted-foreground">事件</h3>
              <ol class="flex flex-col gap-1 leading-5" role="log">
                <li v-for="(line, i) in c.log" :key="i">{{ line }}</li>
              </ol>
            </div>
            <div>
              <h3 class="mb-1 font-medium text-muted-foreground">模型收到的工具结果</h3>
              <p v-if="c.modelText" class="demo-result">{{ c.modelText }}</p>
              <p v-else class="text-muted-foreground">等待结算…</p>
            </div>
          </div>
        </section>
      </div>
    </div>
  </main>
</template>

<style scoped>
.demo-button {
  border-radius: var(--radius-lg);
  padding: 0.375rem 0.75rem;
  font-size: 0.8125rem;
  transition: background-color 150ms ease;
}
.demo-button:disabled {
  cursor: not-allowed;
  opacity: 0.45;
}
.demo-bubble {
  border-radius: var(--radius-lg);
  background: hsl(var(--muted) / 0.35);
  padding: 12px;
}
.demo-result {
  border-radius: var(--radius-md);
  background: hsl(var(--muted) / 0.45);
  padding: 8px;
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  line-height: 1.5;
  overflow-wrap: anywhere;
}
</style>
