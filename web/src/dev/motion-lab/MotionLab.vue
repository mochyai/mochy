<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { scenarios } from './scenarios'
import { bodyText, SCHEMA_VERSION, type RecordingBundle, type RecordingEvent } from './types'
import { createLabSession, type LaneState } from './session'
import { focusOf, inFocus, rowAt, rowForCall, rowForMessage, type TimelineRow } from './timeline'
import MotionTimeline from './MotionTimeline.vue'

const scenario = ref('text')
const mode = ref<'fixture' | 'import'>('fixture')
const frame = ref<HTMLIFrameElement>()
const frameKey = ref(0)
const ready = ref(false)
const paused = ref(true)
const speed = ref(1)
const elapsed = ref(0)
const mobile = ref(false)
const error = ref('')
const notice = ref('')
const stages = ref<Array<{ at: number; label: string }>>([])
const seekTarget = ref<number>()
const frameURL = new URL(
  'chat-motion-lab-frame.html',
  new URL(import.meta.env.BASE_URL, location.href)
).href

const session = createLabSession()
const { lanes, primary, primaryLane, timeline } = session
const playable = computed(() => mode.value === 'fixture' || primaryLane.value?.source === 'client')

const unrecorded = ref<string[]>([])
const unrecordedText = computed(() => {
  const keys = unrecorded.value
  if (!keys.length) return ''
  const more = keys.length > 3 ? ` 等 ${keys.length} 个` : ''
  return `脚本里没有这些请求（读取按接口不存在应答${mode.value === 'import' ? '，写入按成功应答，请求体不同照常继续' : ''}）：${keys.slice(0, 3).join('，')}${more}`
})
const source = (value: string) => (value === 'server' ? '服务端' : '客户端')
const short = (id: string) => (id.length > 12 ? `${id.slice(0, 8)}…` : id)

const duration = computed(
  () => Math.max(timeline.value.rows.at(-1)?.at ?? 0, stages.value.at(-1)?.at ?? 0) + 1200
)
const current = computed(() => rowAt(timeline.value.rows, elapsed.value))
const raw = computed(() => (focusedRow.value ? bodyText(focusedRow.value.event) : ''))
function post(data: Record<string, unknown>) {
  frame.value?.contentWindow?.postMessage(data, location.origin)
}
type Control =
  | { action: 'play' }
  | { action: 'pause' }
  | { action: 'speed'; speed: number }
  | { action: 'frame' }
  | { action: 'step' }
  | { action: 'seek'; seek_ms: number }
const FRAME_MS = 16.67
const SPEEDS = [0.05, 0.1, 0.25, 0.5, 1, 2, 4, 16, 64, 256]

function control(input: Control) {
  switch (input.action) {
    case 'play':
    case 'pause':
      paused.value = input.action === 'pause'
      return post({ type: 'experience:control', paused: paused.value, speed: speed.value })
    case 'speed':
      speed.value = input.speed
      return post({ type: 'experience:control', paused: paused.value, speed: speed.value })
    case 'frame':
      paused.value = true
      return post({ type: 'experience:control', paused: true, speed: speed.value, step: FRAME_MS })
    case 'step': {
      let at = Infinity
      for (const item of stages.value) {
        if (item.at > elapsed.value && item.at < at) at = item.at
      }
      for (const item of timeline.value.rows) {
        if (item.at > elapsed.value && item.at < at) at = item.at
      }
      paused.value = true
      const step = Number.isFinite(at) ? at - elapsed.value + 0.01 : FRAME_MS
      return post({ type: 'experience:control', paused: true, speed: speed.value, step })
    }
    case 'seek':
      seekTarget.value = input.seek_ms
      return restart()
  }
}
const togglePlayback = () => control(paused.value ? { action: 'play' } : { action: 'pause' })
const changeSpeed = (value: number) => control({ action: 'speed', speed: value })
function restart() {
  if (mode.value === 'fixture') {
    session.reset()
    stages.value = []
  }
  error.value = ''
  notice.value = ''
  unrecorded.value = []
  ready.value = false
  elapsed.value = 0
  paused.value = true
  frameKey.value++
}
function choose(lane: LaneState) {
  if (lane.source !== 'client' || lane.id === primary.value) return
  session.setPrimary(lane.id)
  seekTarget.value = undefined
  restart()
}
async function importFile(event: Event) {
  const file = (event.target as HTMLInputElement).files?.[0]
  if (!file) return
  try {
    const value = JSON.parse(await file.text()) as RecordingBundle
    if (value.schema_version !== SCHEMA_VERSION || !Array.isArray(value.events))
      throw new Error('不支持的脚本格式')
    for (const item of value.events)
      if (!item.id || !Number.isFinite(item.offset_ms) || !item.kind)
        throw new Error('脚本事件缺少必要字段')
    selectedKey.value = undefined
    seekTarget.value = undefined
    stages.value = []
    mode.value = 'import'
    session.openLocal(value, 'client')
    restart()
  } catch (e) {
    error.value = String(e)
  }
}
const seek = (at: number) => control({ action: 'seek', seek_ms: Math.max(0, at) })
const timelineView = ref<InstanceType<typeof MotionTimeline>>()
const selectedKey = ref<string>()
const focusedRow = computed(() => timeline.value.rows.find((row) => row.key === selectedKey.value))
const focus = computed(() =>
  focusedRow.value ? focusOf(focusedRow.value, timeline.value) : undefined
)
const counterpart = computed(() => {
  const row = focusedRow.value
  const target = focus.value
  if (!row || !target) return undefined
  return timeline.value.rows.find(
    (item) =>
      item.event.source !== row.event.source &&
      (inFocus(item, target) ||
        (target.callId !== undefined &&
          item.event.kind === 'llm_request' &&
          item.callId === target.callId))
  )
})
function selectRow(row: TimelineRow, locate = true) {
  selectedKey.value = row.key
  notice.value = ''
  const target = focusOf(row, timeline.value)
  if (locate && (target.messageIds.length || target.toolCallIds.length))
    post({
      type: 'experience:locate',
      messageIds: target.messageIds,
      toolCallIds: target.toolCallIds,
    })
}
function reveal(index: number, missing: string, locate = true) {
  const row = timeline.value.rows[index]
  if (!row) {
    notice.value = missing
    return
  }
  selectRow(row, locate)
  timelineView.value?.scrollToIndex(index)
}
const locateCall = (id: string) => reveal(rowForCall(timeline.value.rows, id), '时间线里没有该调用')
const locateMessage = (id: string) =>
  reveal(rowForMessage(timeline.value.rows, id), '时间线里没有该消息的事件', false)

function initMessage() {
  if (mode.value === 'fixture')
    return {
      bundle: { schema_version: SCHEMA_VERSION, events: [] },
      scenario: scenario.value,
    }
  return { bundle: { schema_version: SCHEMA_VERSION, events: primaryLane.value?.events ?? [] } }
}

function receive(message: MessageEvent<Record<string, unknown>>) {
  if (message.source !== frame.value?.contentWindow || message.origin !== location.origin) return
  const data = message.data
  if (data.type === 'experience:loaded') post({ type: 'experience:init', ...initMessage() })
  if (data.type === 'experience:ready') {
    ready.value = true
    if (seekTarget.value !== undefined) {
      post({ type: 'experience:control', paused: true, speed: speed.value, seek: seekTarget.value })
      seekTarget.value = undefined
    } else if (mode.value === 'import') control({ action: 'play' })
  }
  if (data.type === 'experience:fixture-event' && mode.value === 'fixture')
    session.pushLocal([data.event as RecordingEvent])
  if (data.type === 'experience:unrecorded')
    unrecorded.value = [...unrecorded.value, String(data.key)]
  if (data.type === 'experience:message') locateMessage(String(data.id))
  if (data.type === 'experience:located' && data.found === false)
    notice.value = '回放画面里还没有这条消息（播放到对应时间后再定位）'
  if (data.type === 'experience:position') elapsed.value = Number(data.elapsed)
  if (data.type === 'experience:stages') stages.value = data.stages as typeof stages.value
  if (data.type === 'experience:error') {
    error.value = String(data.message)
    paused.value = true
    post({ type: 'experience:control', paused: true, speed: speed.value })
  }
}
const shown = computed(() => Math.min(elapsed.value, duration.value))
watch(elapsed, (at) => {
  if (!paused.value && at >= duration.value) control({ action: 'pause' })
})
onMounted(() => {
  window.addEventListener('message', receive)
})
onBeforeUnmount(() => {
  window.removeEventListener('message', receive)
  session.reset()
})
</script>
<template>
  <main class="motion-lab">
    <header>
      <div>
        <h1>Motion Lab · 聊天动效慢放实验室</h1>
        <p>本地构造场景 · 真实聊天组件与处理链路 · 逻辑时钟慢放</p>
      </div>
      <a href="/chat">返回聊天</a>
    </header>
    <div class="lab-toolbar">
      <select
        id="scenario"
        v-model="scenario"
        aria-label="构造场景"
        @change="
          () => {
            mode = 'fixture'
            restart()
          }
        "
      >
        <option v-for="item in scenarios" :key="item.id" :value="item.id">{{ item.label }}</option>
      </select>
      <label class="file-input"
        >导入场景<input type="file" accept=".json" @change="importFile"
      /></label>
      <button type="button" :disabled="!ready" @click="togglePlayback">
        {{ paused ? '播放' : '暂停' }}</button
      ><button type="button" @click="restart">重播</button
      ><button type="button" :disabled="!ready" @click="control({ action: 'frame' })">逐帧</button
      ><button type="button" :disabled="!ready" @click="control({ action: 'step' })">
        下一事件
      </button>
      <select
        :value="speed"
        aria-label="播放速度"
        @change="changeSpeed(Number(($event.target as HTMLSelectElement).value))"
      >
        <option v-for="rate in SPEEDS" :key="rate" :value="rate">{{ rate }}×</option>
      </select>
      <label><input v-model="mobile" type="checkbox" />390px</label
      ><output>{{ (shown / 1000).toFixed(2) }} / {{ (duration / 1000).toFixed(2) }}s</output>
    </div>
    <p v-if="error" class="lab-error" role="alert">{{ error }}</p>
    <p v-if="notice" class="lab-notice" role="status">{{ notice }}</p>
    <p v-if="unrecordedText" class="lab-gap" role="status">{{ unrecordedText }}</p>
    <div class="lab-grid">
      <aside>
        <h2>事件时间线</h2>
        <input
          type="range"
          :value="shown"
          min="0"
          :max="duration || 1"
          step="16.67"
          aria-label="定位时间"
          @change="seek(Number(($event.target as HTMLInputElement).value))"
        />
        <MotionTimeline
          ref="timelineView"
          :rows="timeline.rows"
          :selected="selectedKey"
          :focus="focus"
          :current="current"
          @select="(row) => selectRow(row)"
          @seek="seek"
        />
      </aside>
      <section class="playback">
        <iframe
          v-if="playable"
          :key="frameKey"
          ref="frame"
          :src="frameURL"
          :style="{ width: mobile ? '390px' : '100%' }"
          title="真实聊天回放"
          sandbox="allow-scripts allow-same-origin allow-downloads"
        />
        <p v-else class="placeholder">选择上方构造场景或导入本地 JSON 脚本开始回放</p>
      </section>
      <section class="raw-data">
        <div v-if="lanes.length" class="lanes" aria-label="轨道">
          <button
            v-for="lane in lanes"
            :key="lane.id"
            type="button"
            class="lane"
            :aria-pressed="lane.id === primary"
            :disabled="lane.source !== 'client'"
            :title="
              lane.id === primary ? '正在回放的一端' : lane.source === 'client' ? '设为回放端' : ''
            "
            @click="choose(lane)"
          >
            {{ source(lane.source) }} {{ short(lane.id) }} · {{ lane.events.length }} 条<template
              v-if="timeline.unaligned.includes(lane.id)"
            >
              · 未对齐</template
            >
          </button>
        </div>
        <details v-if="timeline.calls.length" open class="calls">
          <summary>模型调用（{{ timeline.calls.length }}）</summary>
          <button
            v-for="call in timeline.calls"
            :key="call.id"
            type="button"
            class="call"
            :aria-pressed="call.id === focus?.callId"
            @click="locateCall(call.id)"
          >
            <span>模型 · {{ call.name || short(call.id) }}</span
            ><small>{{ call.status }} · {{ (call.at / 1000).toFixed(3) }}s</small>
          </button>
        </details>
        <h2>原始数据</h2>
        <template v-if="focusedRow">
          <dl class="times">
            <dt>{{ source(focusedRow.event.source) }}真实时间</dt>
            <dd data-testid="own-time">{{ focusedRow.event.at }}</dd>
            <template v-if="counterpart">
              <dt>{{ source(counterpart.event.source) }}真实时间</dt>
              <dd data-testid="other-time">{{ counterpart.event.at }}</dd>
            </template>
            <dt>本端单调时钟</dt>
            <dd>{{ focusedRow.event.offset_ms }} ms</dd>
            <dt>回放轴</dt>
            <dd>{{ (focusedRow.at / 1000).toFixed(3) }} s</dd>
          </dl>
          <p>
            会话 {{ focusedRow.event.thread_id || '待关联' }}<br />Run
            {{ focusedRow.event.run_id || '待关联'
            }}<template v-if="focus?.callId"><br />调用 {{ focus.callId }}</template>
          </p>
          <pre>{{ focusedRow.event.meta }}</pre>
          <pre>{{ raw }}</pre>
        </template>
        <p v-else>点击事件查看原文并定位消息；双击定位回放。</p>
      </section>
    </div>
  </main>
</template>
<style scoped>
.motion-lab {
  height: 100dvh;
  display: flex;
  flex-direction: column;
  background: hsl(var(--background));
  color: hsl(var(--foreground));
  padding: 16px;
  gap: 12px;
  font-size: 13px;
}
header {
  display: flex;
  justify-content: space-between;
  align-items: center;
}
h1 {
  font-size: 20px;
  font-weight: 600;
}
h2 {
  font-size: 13px;
  font-weight: 600;
  margin: 8px 0;
}
header p,
small,
.raw-data p,
.times dt {
  color: hsl(var(--muted-foreground));
  font-size: 12px;
}
.lab-toolbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
button,
select,
input:not([type='checkbox']):not([type='range']),
.file-input {
  border: 1px solid var(--line);
  border-radius: 8px;
  background: hsl(var(--muted) / 0.35);
  padding: 4px 8px;
  color: inherit;
  min-width: 0;
}
button {
  cursor: pointer;
}
button:disabled {
  opacity: 0.4;
}
button:hover {
  background: hsl(var(--muted) / 0.8);
}
button[aria-pressed='true'] {
  border-color: hsl(var(--primary) / 0.6);
  background: hsl(var(--primary) / 0.14);
}
label {
  display: flex;
  align-items: center;
  gap: 4px;
}
.file-input input {
  display: none;
}
.lab-notice {
  color: hsl(var(--muted-foreground));
  font-size: 12px;
}
.lab-grid {
  flex: 1;
  min-height: 0;
  display: grid;
  grid-template-columns: 280px minmax(390px, 1fr) 300px;
  gap: 12px;
}
aside {
  display: flex;
  flex-direction: column;
  min-height: 0;
  overflow: auto;
}
.call {
  display: block;
  width: 100%;
  text-align: left;
  margin-top: 4px;
  overflow: hidden;
}
.call span,
.call small {
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.playback {
  display: flex;
  justify-content: center;
  align-items: center;
  min-height: 0;
  overflow: auto;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: hsl(var(--muted) / 0.1);
}
.placeholder {
  color: hsl(var(--muted-foreground));
  padding: 16px;
}
iframe {
  align-self: stretch;
  height: 100%;
  border: 0;
  flex-shrink: 0;
  max-width: 100%;
}
.raw-data {
  min-height: 0;
  overflow: auto;
}
.lanes {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  margin-bottom: 8px;
}
.lane {
  font-size: 12px;
}
.calls {
  max-height: 240px;
  overflow: auto;
}
.times {
  display: grid;
  grid-template-columns: auto 1fr;
  gap: 4px 8px;
  margin: 8px 0;
}
.times dd {
  font-variant-numeric: tabular-nums;
  overflow-wrap: anywhere;
}
.raw-data pre {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font-size: 11px;
  padding: 8px;
  background: hsl(var(--muted) / 0.35);
  border-radius: 8px;
  margin-top: 8px;
}
.lab-error {
  color: hsl(var(--destructive));
  overflow-wrap: anywhere;
}
.lab-gap {
  color: hsl(var(--warning, var(--muted-foreground)));
  font-size: 12px;
  overflow-wrap: anywhere;
}
@media (max-width: 1100px) {
  .lab-grid {
    grid-template-columns: 260px minmax(390px, 1fr);
  }
  .raw-data {
    grid-column: 1/-1;
    max-height: 240px;
  }
}
@media (max-width: 760px) {
  .motion-lab {
    padding: 8px;
  }
  .lab-grid {
    display: flex;
    flex-direction: column;
    overflow: auto;
  }
  aside {
    flex: none;
    overflow: visible;
  }
  aside .timeline {
    flex: none;
    height: 280px;
  }
  .playback {
    min-height: 640px;
    flex: none;
  }
  .raw-data {
    flex: none;
    max-height: none;
  }
  h1 {
    font-size: 17px;
  }
}
</style>
