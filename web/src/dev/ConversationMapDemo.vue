<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref } from 'vue'
import { MapPinned, Moon, Sun } from '@/shared/icons'
import ChatCard from '@/components/chat/ChatCard.vue'
import ConversationMap from '@/components/chat/ConversationMap.vue'
import {
  buildConversationTree,
  addLiveRunPlaceholders,
} from '@/features/chat/utils/conversationTree'
import type { ConversationMapAction } from '@/features/chat/utils/conversationMapActions'
import { liveNodeId, liveStatusLabel } from '@/features/chat/utils/conversationMapLayout'
import type { ActivityRun, BranchActivity, NativeMessageRow } from '@/features/chat/wire'
import type { Message } from '@/features/chat/types'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'

// The fixture feeds the production tree projection and map; it simulates runs, not SSE.
const preferences = usePreferenceStore()
const card = ref<InstanceType<typeof ChatCard>>()
const surface = ref<HTMLElement>()
const map = ref<InstanceType<typeof ConversationMap>>()
const mapOpen = ref(false),
  mapTarget = ref(false),
  composerVisible = ref(true)
const conversationId = 'conversation-map-demo'
const activeSession = ref('a')
const historyId = ref<string>()
const draftParent = ref<number>()
const autoFinish = ref(true)
const multiReply = ref(true)
const notice = ref('先点“开始生成”，运行中也可以打开地图。')
// `split`: where a multi-message reply's first message was saved, mid-run.
type DemoRun = ActivityRun & { elapsed: number; content: string; multi: boolean; split?: number }
const runs = ref<Record<string, DemoRun>>({})
const titles = ref<Record<string, string>>({
  a: '极简编辑器',
  b: '卡片式整理',
  c: 'AI 陪伴写作',
  d: '纯粹专注模式',
})
const persisted = ref<NativeMessageRow[]>([])
const makeRow = (
  no: number,
  parentNo: number,
  branchId: string,
  role: 'user' | 'assistant',
  content: string,
  createdAt: string
): NativeMessageRow => ({
  no,
  parent_no: parentNo,
  branch_id: branchId,
  created_at: createdAt,
  starts_branch: false,
  node: { role, parts: [{ t: 'text', text: content }], view: {} },
})
const retryParents = ref<Record<string, number>>({})
let sequence = 100
let pendingAction: ConversationMapAction | undefined

const rows: Array<[string, string | null, 'user' | 'assistant', string, string, string?]> = [
  [
    'root',
    null,
    'user',
    '设计一个写作工作台',
    '我想设计一个专注写作的工作台，帮助我把零散想法变成文章。',
  ],
  [
    'idea',
    'root',
    'assistant',
    '先确定写作的起点',
    '可以从三个方向出发：**极简编辑器**、**卡片式整理**，或者 **AI 陪伴写作**。你更想先试哪一个？',
  ],
  ['a1', 'idea', 'user', '先做极简编辑器', '先做极简编辑器。打开后就能写，不要太多功能干扰。'],
  [
    'a2',
    'a1',
    'assistant',
    '把注意力留给文字',
    '让正文成为主角。工具只在需要时出现，侧栏默认收起，保留一个轻量的大纲入口。',
  ],
  ['a3', 'a2', 'user', '大纲能否自动生成？', '大纲能不能根据正文自动生成？我不想打断写作去整理。'],
  [
    'a4',
    'a3',
    'assistant',
    '安静生长的文章大纲',
    '可以。大纲随段落自然生长；写作时安静收在边缘，停下来时再展开调整。',
    '极简编辑器',
  ],
  [
    'b1',
    'idea',
    'user',
    '试试卡片式整理',
    '换个方向，试试卡片式整理。先收集，再把素材串成一篇文章。',
  ],
  [
    'b2',
    'b1',
    'assistant',
    '让想法自由排列',
    '每张卡片承载一个想法。拖动卡片排列顺序，相邻卡片可以组合成章节。',
  ],
  ['b3', 'b2', 'user', '卡片怎样变成文章？', '整理好了之后，怎样把卡片自然地变成一篇文章？'],
  [
    'b4',
    'b3',
    'assistant',
    '从素材过渡到成稿',
    '把选中的卡片串成草稿，保留原始素材在旁边，你可以逐段补充过渡和论证。',
    '卡片式整理',
  ],
  ['c1', 'idea', 'user', '让 AI 陪我写', '我想试试 AI 陪伴写作，卡住的时候它能帮我向前走。'],
  [
    'c2',
    'c1',
    'assistant',
    '提问，而不是代写',
    '让 AI 先提出一个具体问题，帮你找到下一句话；只有你需要时，才给出改写建议。',
  ],
  ['c3', 'c2', 'user', '它怎么知道我卡住了？', '它怎么知道我卡住了？我不希望它一直跳出来打断我。'],
  [
    'c4',
    'c3',
    'assistant',
    '把帮助的时机交给你',
    '保留一个安静的“帮我想想”入口。你主动呼叫时，AI 再根据光标附近的内容提问。',
    'AI 陪伴写作',
  ],
  ['d1', 'a2', 'user', '先把大纲也收起来', '换个更简单的方案：我连大纲也不想看到。'],
  [
    'd2',
    'd1',
    'assistant',
    '只有光标和文字',
    '进入专注模式后，只留下光标和正文。退出专注模式时，再回到完整工作台。',
    '纯粹专注模式',
  ],
]
function reset() {
  runs.value = {}
  retryParents.value = {}
  titles.value = { a: '极简编辑器', b: '卡片式整理', c: 'AI 陪伴写作', d: '纯粹专注模式' }
  const ids = new Map(rows.map(([id], i) => [id, i + 1]))
  persisted.value = rows.map(([id, parent, role, , content], i) =>
    makeRow(
      i + 1,
      parent ? (ids.get(parent) ?? 0) : 0,
      id === 'root' || id === 'idea' ? 'a' : id.charAt(0),
      role,
      content,
      new Date(1792540800000 + i * 1000).toISOString()
    )
  )
  activeSession.value = 'a'
  historyId.value = undefined
  draftParent.value = undefined
  pendingAction = undefined
  card.value?.setComposerText('')
  notice.value = '先点“开始生成”，运行中也可以打开地图。'
}
reset()
const activity = computed<BranchActivity[]>(() =>
  Object.entries(titles.value).map(([session, title]) => ({
    session_id: session,
    tree_id: conversationId,
    title,
    last_message: '',
    pinned: false,
    updated_at: '',
    running: runs.value[session]?.status === 'running',
    has_unread: false,
    unread_runs: [],
    active_run: runs.value[session]?.status === 'running' ? runs.value[session] : undefined,
    latest_run: runs.value[session],
    path_end: tail(session)?.no,
  }))
)
const tree = computed(() =>
  addLiveRunPlaceholders(
    buildConversationTree(conversationId, activeSession.value, persisted.value, {
      mergeTools: true,
    }),
    activity.value,
    conversationId
  )
)
const tail = (session: string) =>
  persisted.value.filter((row) => row.branch_id === session).at(-1) ??
  persisted.value.find((row) => row.no === retryParents.value[session])
const tailId = (session: string) => {
  const run = runs.value[session]
  return run && !run.final_message_id
    ? liveNodeId({ sessionId: session, runId: run.run_id })
    : `${conversationId}-${tail(session)?.no}`
}
const activeId = computed(() => historyId.value ?? tailId(activeSession.value))
const currentRun = computed(() => runs.value[activeSession.value])
const currentTarget = computed(() => tree.value.targets[activeId.value])
const messages = computed<Message[]>(() => {
  const saved = currentTarget.value?.messages ?? []
  if (historyId.value || currentRun.value?.status !== 'running') return saved
  const run = currentRun.value
  return [
    ...saved,
    {
      id: `stream-${run.run_id}`,
      conversationId,
      sessionId: activeSession.value,
      role: 'assistant',
      content: streamed(run),
      timestamp: 1792540900000,
      status: 'streaming',
    },
  ]
})
// What a run's current message has written so far, as the chat and the map show it.
const written = (run: DemoRun) => Math.floor(run.elapsed * 7)
const streamed = (run: DemoRun) => run.content.slice(run.split ?? 0, written(run))
// Branch a stays on another client: its map card writes skeleton lines instead.
const liveText = (session: string) => {
  const run = runs.value[session]
  return run?.status === 'running' && session !== 'a' ? streamed(run) : undefined
}
const runningCount = computed(
  () => Object.values(runs.value).filter((run) => run.status === 'running').length
)
const viewingHistory = computed(() => historyId.value !== undefined)
function start(session: string) {
  if (runs.value[session]?.status === 'running') return
  const runId = `run-${++sequence}`
  const content = `关于${titles.value[session]}，建议从一个最小可用的写作流程开始：先记录想法，再整理段落，最后打磨表达。地图中的历史与其他分支都可以继续浏览，当前分支会独立完成。`
  const existingTail = tail(session)
  if (existingTail?.node.role === 'assistant') {
    const parent = ++sequence
    persisted.value = [
      ...persisted.value,
      makeRow(
        parent,
        existingTail.no,
        session,
        'user',
        '请展开这个方向，给我一个可执行的方案。',
        new Date().toISOString()
      ),
    ]
  }
  runs.value = {
    ...runs.value,
    [session]: {
      run_id: runId,
      session_id: session,
      status: 'running',
      final_message_id: 0,
      elapsed: 0,
      content,
      multi: multiReply.value,
    },
  }
  activeSession.value = session
  historyId.value = undefined
  draftParent.value = undefined
  notice.value = `${titles.value[session]}开始运行。可以打开地图、拖拽缩放，或进入历史节点。`
}
function finish(session: string, status: Exclude<ActivityRun['status'], 'running'>) {
  const run = runs.value[session]
  if (!run || run.status !== 'running') return
  let finalId = 0
  if (status === 'succeeded') {
    finalId = ++sequence
    persisted.value = [
      ...persisted.value,
      makeRow(
        finalId,
        tail(session)?.no ?? 0,
        session,
        'assistant',
        run.content.slice(run.split ?? 0),
        new Date().toISOString()
      ),
    ]
  }
  const oldId = liveNodeId({ sessionId: session, runId: run.run_id })
  runs.value = { ...runs.value, [session]: { ...run, status, final_message_id: finalId } }
  if (historyId.value === oldId && finalId) historyId.value = `${conversationId}-${finalId}`
  notice.value = `${titles.value[session]}：${liveStatusLabel[status]}。${finalId ? '占位节点已替换为真实回复，镜头保持原位。' : '保留终态，便于对照。'}`
}
// A multi-message reply saves its first message mid-run; the run writes on.
function saveFirstMessage(session: string, run: DemoRun) {
  const split = written(run)
  persisted.value = [
    ...persisted.value,
    makeRow(
      ++sequence,
      tail(session)?.no ?? 0,
      session,
      'assistant',
      run.content.slice(0, split),
      new Date().toISOString()
    ),
  ]
  runs.value = { ...runs.value, [session]: { ...run, split } }
  notice.value = `${titles.value[session]}：第一条回复已保存，指针移到下一条继续写。`
}
const timer = setInterval(() => {
  for (const [session, run] of Object.entries(runs.value)) {
    if (run.status !== 'running') continue
    run.elapsed += 0.25
    if (run.multi && run.split === undefined && run.elapsed >= 5) saveFirstMessage(session, run)
    if (autoFinish.value && run.elapsed >= 12) finish(session, 'succeeded')
  }
}, 250)
onBeforeUnmount(() => clearInterval(timer))
function toggleMap() {
  if (surface.value) map.value?.toggle(surface.value)
}
function returnLive(session = activeSession.value) {
  activeSession.value = session
  historyId.value = undefined
  draftParent.value = undefined
  card.value?.setComposerText('')
}
async function prepare(id: string, action?: ConversationMapAction) {
  const target = tree.value.targets[action?.nodeId ?? id]
  if (!target) return
  activeSession.value = target.sessionId
  historyId.value = id === tailId(target.sessionId) ? undefined : id
  draftParent.value = undefined
  pendingAction = action
  await nextTick()
}
function setMapTarget(open: boolean) {
  mapTarget.value = open
  if (open) pendingAction = undefined
}
function onClosed() {
  const pending = pendingAction
  pendingAction = undefined
  if (!pending) return
  if (pending.type === 'retry') retry(pending.nodeId)
  else {
    draftParent.value = pending.parentId ? tree.value.targets[pending.parentId]?.anchor : 0
    card.value?.setComposerText(pending.text)
    notice.value = '已复制这条历史问题，修改并发送即可新开分支。'
  }
}
function newBranch(parent: number | undefined, content: string) {
  const session = `branch-${++sequence}`
  titles.value = { ...titles.value, [session]: `新分支 ${Object.keys(titles.value).length + 1}` }
  persisted.value = [
    ...persisted.value,
    makeRow(++sequence, parent ?? 0, session, 'user', content, new Date().toISOString()),
  ]
  returnLive(session)
  start(session)
}
function retry(id: string) {
  const target = tree.value.targets[id]
  if (!target) return
  const user = [...target.messages].reverse().find((message) => message.role === 'user')
  const row = persisted.value.find((item) => item.no === user?.dbId)
  if (!row?.no) return
  const session = 'branch-' + ++sequence
  titles.value = {
    ...titles.value,
    [session]: '重试分支 ' + (Object.keys(titles.value).length + 1),
  }
  retryParents.value = { ...retryParents.value, [session]: row.no }
  returnLive(session)
  start(session)
}
function send({ text }: { text: string }) {
  if (!text.trim()) return
  newBranch(draftParent.value ?? currentTarget.value?.anchor, text.trim())
}
function startTwo() {
  start('a')
  start('b')
}
</script>

<template>
  <main class="map-demo-shell bg-background text-foreground">
    <header class="demo-topbar">
      <div><strong>会话地图</strong><span class="demo-subtitle">实时交互 demo</span></div>
      <div class="demo-top-actions">
        <span class="demo-label">模拟数据 · 真实组件</span
        ><button
          class="demo-theme"
          aria-label="切换明暗主题"
          @click="preferences.setTheme(preferences.isDark ? 'light' : 'dark')"
        >
          <Sun v-if="preferences.isDark" class="h-4 w-4" /><Moon v-else class="h-4 w-4" />
        </button>
      </div>
    </header>
    <div class="demo-controls">
      <button
        data-demo-start
        class="demo-primary"
        :disabled="currentRun?.status === 'running'"
        @click="start(activeSession)"
      >
        开始生成
      </button>
      <button data-demo-parallel @click="startTwo">双分支运行</button>
      <button data-demo-reset @click="reset">重置</button>
      <label><input v-model="autoFinish" type="checkbox" />12 秒自动完成</label>
      <label><input v-model="multiReply" type="checkbox" />多条回复（5 秒时存下第一条）</label>
      <span class="demo-count">{{ runningCount }} 个分支运行中</span>
    </div>
    <p class="demo-notice" role="status">{{ notice }}</p>
    <div class="demo-workspace">
      <aside class="demo-sidebar" aria-label="分支运行控制">
        <div
          v-for="(title, session) in titles"
          :key="session"
          class="demo-branch"
          :class="{ active: activeSession === session }"
        >
          <button class="demo-branch-title" @click="returnLive(String(session))">
            {{ title
            }}<span :class="['demo-status', runs[session]?.status]">{{
              runs[session] ? liveStatusLabel[runs[session]!.status] : '就绪'
            }}</span>
          </button>
          <div v-if="runs[session]?.status === 'running'" class="demo-endings">
            <button :data-demo-success="session" @click="finish(String(session), 'succeeded')">
              完成</button
            ><button :data-demo-fail="session" @click="finish(String(session), 'failed')">
              失败</button
            ><button @click="finish(String(session), 'cancelled')">取消</button
            ><button @click="finish(String(session), 'interrupted')">中断</button>
          </div>
          <div v-if="runs[session]?.status === 'running'" class="demo-progress">
            <i :style="{ width: `${Math.min(100, (runs[session]!.elapsed / 12) * 100)}%` }" />
          </div>
        </div>
        <p class="demo-help">
          点节点查看；双击进入历史。<br />节点旁可 Fork / Retry。<br />拖拽、滚轮和缩放按钮均可用。<br />切换到历史时，后台生成不受影响。
        </p>
      </aside>
      <section
        ref="surface"
        class="demo-chat conversation-map-host"
        :class="{ 'has-map': mapOpen, 'composer-hidden': !composerVisible }"
      >
        <ChatCard
          ref="card"
          :is-streaming="!viewingHistory && currentRun?.status === 'running'"
          :messages="messages"
          :conversation-id="conversationId"
          conversation-title="设计一个写作工作台"
          :interaction-blocked="mapOpen"
          @regenerate="retry($event.messageId)"
          @stop="finish(activeSession, 'cancelled')"
          @send="send"
        >
          <template #header-actions>
            <button
              v-if="viewingHistory"
              class="workspace-island header-island-btn"
              @click="returnLive()"
            >
              返回当前分支
            </button>
            <button
              data-map-toggle
              class="workspace-island header-island-btn"
              :aria-expanded="mapTarget"
              @click="toggleMap"
            >
              <MapPinned class="h-4 w-4" /><span>{{ mapTarget ? '返回对话' : '会话地图' }}</span>
            </button>
          </template>
          <template #composer-toolbar
            ><span class="text-xs text-muted-foreground">{{
              viewingHistory ? '正在查看历史 · 后台运行不受影响' : titles[activeSession]
            }}</span></template
          >
          <template #overlay
            ><ConversationMap
              ref="map"
              :nodes="tree.nodes"
              :active-id="activeId"
              :live-text="liveText"
              @visibility="mapOpen = $event"
              @target="setMapTarget"
              @composer="composerVisible = $event"
              @prepare="prepare"
              @closed="onClosed"
          /></template>
        </ChatCard>
      </section>
    </div>
  </main>
</template>

<style scoped src="@/components/chat/conversationMapHost.css"></style>
<style scoped>
.map-demo-shell {
  height: 100dvh;
  display: flex;
  flex-direction: column;
  padding: 0 24px 20px;
}
.demo-topbar {
  min-height: 64px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.demo-subtitle {
  margin-left: 12px;
  font-size: 12px;
  color: hsl(var(--muted-foreground));
}
.demo-top-actions {
  display: flex;
  align-items: center;
  gap: 10px;
}
.demo-label {
  font-size: 11px;
  color: hsl(var(--muted-foreground));
}
.demo-theme {
  display: grid;
  place-items: center;
  width: 32px;
  height: 32px;
  border-radius: 50%;
}
.demo-controls {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.demo-controls button,
.demo-endings button {
  padding: 7px 12px;
  font-size: 12px;
  border: 1px solid hsl(var(--border));
  border-radius: 9px;
  background: hsl(var(--background));
}
.demo-controls button:hover,
.demo-endings button:hover {
  background: hsl(var(--muted));
}
.demo-controls .demo-primary {
  background: hsl(var(--primary));
  color: hsl(var(--primary-foreground));
  border-color: transparent;
}
.demo-controls label {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  margin-left: 4px;
}
.demo-count {
  color: hsl(var(--muted-foreground));
  font-size: 12px;
  margin-left: auto;
}
.demo-notice {
  margin: 10px 0;
  min-height: 18px;
  font-size: 12px;
  color: hsl(var(--muted-foreground));
}
.demo-workspace {
  display: flex;
  flex: 1;
  min-height: 0;
  gap: 16px;
}
.demo-sidebar {
  width: 220px;
  flex-shrink: 0;
  overflow-y: auto;
}
.demo-branch {
  border: 1px solid hsl(var(--border) / 0.6);
  border-radius: 12px;
  margin-bottom: 10px;
  overflow: hidden;
}
.demo-branch.active {
  border-color: hsl(var(--primary) / 0.5);
  background: hsl(var(--primary) / 0.04);
}
.demo-branch-title {
  width: 100%;
  display: flex;
  align-items: center;
  justify-content: space-between;
  text-align: left;
  gap: 6px;
  padding: 12px;
  font-size: 12px;
}
.demo-status {
  font-size: 10px;
  color: hsl(var(--muted-foreground));
  white-space: nowrap;
}
.demo-status.running {
  color: hsl(var(--primary));
}
.demo-status.failed {
  color: hsl(var(--destructive));
}
.demo-endings {
  display: flex;
  gap: 4px;
  padding: 0 8px 10px;
}
.demo-endings button {
  padding: 5px 7px;
  font-size: 11px;
}
.demo-progress {
  height: 2px;
  background: hsl(var(--muted));
}
.demo-progress i {
  display: block;
  height: 100%;
  background: hsl(var(--primary));
  transition: width 0.2s linear;
}
.demo-help {
  color: hsl(var(--muted-foreground));
  font-size: 11px;
  line-height: 1.9;
  padding: 8px;
}
.demo-chat {
  flex: 1;
  min-width: 0;
  border: 1px solid hsl(var(--border) / 0.6);
  border-radius: 20px;
  overflow: hidden;
}
@media (max-width: 700px) {
  .map-demo-shell {
    padding: 0 10px 8px;
  }
  .demo-topbar {
    min-height: 48px;
  }
  .demo-subtitle {
    font-size: 11px;
    margin-left: 8px;
  }
  .demo-label {
    display: none;
  }
  .demo-controls {
    gap: 6px;
  }
  .demo-controls button {
    padding: 6px 9px;
  }
  .demo-count {
    margin-left: 0;
  }
  .demo-notice {
    margin: 7px 0;
    font-size: 11px;
  }
  .demo-workspace {
    flex-direction: column;
    gap: 8px;
  }
  .demo-sidebar {
    width: 100%;
    display: flex;
    gap: 8px;
    max-height: 96px;
    overflow-x: auto;
  }
  .demo-branch {
    min-width: 186px;
    margin: 0;
    flex-shrink: 0;
  }
  .demo-branch-title {
    padding: 9px;
  }
  .demo-help {
    display: none;
  }
  .demo-chat {
    border-radius: 14px;
  }
  .demo-map-toggle {
    padding: 0 6px;
    font-size: 11px;
  }
}
</style>
