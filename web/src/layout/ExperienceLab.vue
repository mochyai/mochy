<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useI18n, type PlainMessageKey } from '@/shared/i18n'
import {
  annotateRecording,
  listRecordings,
  recordingBundle,
  recordingDownloadUrl,
} from '@/features/experience/api/experienceApi'
import { scenarios } from '@/features/experience/lab/scenarios'
import {
  bodyText,
  SCHEMA_VERSION,
  type RecordingBundle,
  type RecordingEvent,
  type RecordingSummary,
} from '@/shared/experience/types'
import {
  createLabSession,
  isLegacyClientBundle,
  recordingQuery,
  type LaneState,
  type RecordingFilters,
} from '@/features/experience/lab/session'
import {
  focusOf,
  inFocus,
  rowAt,
  rowForCall,
  rowForMessage,
  type TimelineRow,
} from '@/features/experience/lab/timeline'
import ExperienceTimeline from './experience/ExperienceTimeline.vue'

const { t, locale } = useI18n()

// `remote`: the app's own Lab, with a backend. It opens on the recording list
// (client turns, newest first); the local dev Lab opens on constructed scenarios.
const props = defineProps<{ remote?: boolean }>()

const LIST_SIZE = 100
const rows = ref<RecordingSummary[]>([])
const cursor = ref<string>()
const selected = ref<RecordingSummary>()
const scenario = ref('text')
const mode = ref<'fixture' | 'recording'>(props.remote ? 'recording' : 'fixture')
const frame = ref<HTMLIFrameElement>()
// Remounts the replay frame (restart, seek).
const frameKey = ref(0)
const ready = ref(false)
const paused = ref(true)
const speed = ref(1)
const elapsed = ref(0)
const mobile = ref(false)
const error = ref('')
const notice = ref('')
const busy = ref(false)
const filters = reactive<Required<RecordingFilters>>({
  source: 'client',
  user: '',
  thread: '',
  run: '',
  model: '',
  from: '',
  to: '',
  regression: '',
  errorsOnly: false,
})
const stages = ref<Array<{ at: number; label: string }>>([])
const note = ref(''),
  name = ref(''),
  regression = ref(false)
const seekTarget = ref<number>()
const frameURL = new URL('experience-frame.html', new URL(import.meta.env.BASE_URL, location.href))
  .href

const session = createLabSession({ list: listRecordings, bundle: recordingBundle }, (message) => {
  error.value = message
})
const { lanes, primary, primaryLane, timeline } = session
const legacyClient = computed(
  () =>
    mode.value === 'recording' &&
    primaryLane.value?.source === 'client' &&
    isLegacyClientBundle(primaryLane.value.events)
)
// Only a native client recording (or a scenario) renders in the frame; legacy
// /api/v1/* client recordings and server calls are read on the timeline.
const playable = computed(
  () => mode.value === 'fixture' || (primaryLane.value?.source === 'client' && !legacyClient.value)
)

// Requests the replayed page made that the recording does not answer as sent:
// answered by the lenient rules, playback goes on.
const unrecorded = ref<string[]>([])
const unrecordedText = computed(() => {
  const keys = unrecorded.value
  if (!keys.length) return ''
  const sep = locale.value === 'zh-CN' ? '，' : ', '
  const items = keys.slice(0, 3).join(sep)
  if (mode.value === 'recording') {
    return keys.length > 3
      ? t('lab.unrecordedRecordingMore', { items, total: keys.length })
      : t('lab.unrecordedRecording', { items })
  }
  return keys.length > 3
    ? t('lab.unrecordedFixtureMore', { items, total: keys.length })
    : t('lab.unrecordedFixture', { items })
})
const SCENARIO_LABEL_KEYS: Record<string, PlainMessageKey> = {
  text: 'lab.scenario.text',
  reasoning: 'lab.scenario.reasoning',
  markdown: 'lab.scenario.markdown',
  tools: 'lab.scenario.tools',
  files: 'lab.scenario.files',
  web: 'lab.scenario.web',
  outputs: 'lab.scenario.outputs',
  background: 'lab.scenario.background',
  automatic: 'lab.scenario.automatic',
  interactive: 'lab.scenario.interactive',
  ask_answer: 'lab.scenario.ask_answer',
  ask_timeout: 'lab.scenario.ask_timeout',
  ask_engaged: 'lab.scenario.ask_engaged',
  failed: 'lab.scenario.failed',
  cancelled: 'lab.scenario.cancelled',
  timed_out: 'lab.scenario.timed_out',
  interrupted: 'lab.scenario.interrupted',
  queue: 'lab.scenario.queue',
  retry: 'lab.scenario.retry',
  error: 'lab.scenario.error',
  stop: 'lab.scenario.stop',
  images: 'lab.scenario.images',
  history: 'lab.scenario.history',
  scroll: 'lab.scenario.scroll',
  branch: 'lab.scenario.branch',
  raw: 'lab.scenario.raw',
}
const scenarioLabel = (id: string, fallback: string) => {
  const key = SCENARIO_LABEL_KEYS[id]
  return key ? t(key) : fallback
}
const source = (value: string) =>
  value === 'server' ? t('lab.sourceServer') : t('lab.sourceClient')
const wallTimeLabel = (value: string) =>
  value === 'server' ? t('lab.serverWallTime') : t('lab.clientWallTime')
const short = (id: string) => (id.length > 12 ? `${id.slice(0, 8)}…` : id)
const seconds = (ms: number) => `${(ms / 1000).toFixed(1)}s`
const rowTitle = (row: RecordingSummary) =>
  row.name ||
  row.title ||
  (row.source === 'server'
    ? t('lab.serverCallRowTitle', { id: short(row.run_id) })
    : t('lab.untitledSession'))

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
      // The frame's clock only moves forward: replay from the start to the target.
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
function changeMode() {
  seekTarget.value = undefined
  selected.value = undefined
  selectedKey.value = undefined
  stages.value = []
  session.reset()
  restart()
}
/** Play a client lane (of an imported file with several). */
function choose(lane: LaneState) {
  if (lane.source !== 'client' || lane.id === primary.value) return
  session.setPrimary(lane.id)
  seekTarget.value = undefined
  restart()
}
async function search(more = false) {
  busy.value = true
  error.value = ''
  try {
    const page = await listRecordings(
      recordingQuery(filters, more ? cursor.value : undefined, LIST_SIZE)
    )
    rows.value = more ? [...rows.value, ...page.items] : page.items
    cursor.value = page.next_cursor
  } catch (e) {
    error.value = t('lab.queryFailed', { reason: String(e) })
  } finally {
    busy.value = false
  }
}
// The open recording is in the URL (?case=), so a reload or a shared link reopens it.
function selectRecording(row: RecordingSummary) {
  selected.value = row
  const url = new URL(location.href)
  url.searchParams.set('case', row.id)
  history.replaceState(history.state, '', url)
  name.value = row.name
  note.value = row.notes
  regression.value = row.regression
}
async function load(row: RecordingSummary) {
  busy.value = true
  error.value = ''
  selectedKey.value = undefined
  seekTarget.value = undefined
  stages.value = []
  selectRecording(row)
  // Set first: the frame playing until now may still report its own events,
  // and only a fixture-mode Lab takes them.
  mode.value = 'recording'
  try {
    await session.openRemote(row)
    // A newer row was opened meanwhile: it restarts the frame.
    if (primaryLane.value?.summary?.id === row.id) restart()
  } catch {
    /* Reported by the session. */
  } finally {
    busy.value = false
  }
}
async function importFile(event: Event) {
  const file = (event.target as HTMLInputElement).files?.[0]
  if (!file) return
  try {
    const value = JSON.parse(await file.text()) as RecordingBundle
    if (value.schema_version !== SCHEMA_VERSION || !Array.isArray(value.events))
      throw new Error(t('lab.unsupportedFormat'))
    for (const item of value.events)
      if (!item.id || !Number.isFinite(item.offset_ms) || !item.kind)
        throw new Error(t('lab.missingEventFields'))
    selected.value = undefined
    selectedKey.value = undefined
    seekTarget.value = undefined
    stages.value = []
    mode.value = 'recording'
    session.openLocal(value, 'client')
    restart()
  } catch (e) {
    error.value = String(e)
  }
}
/** The stored bundle, as the server keeps it. */
function exportFile() {
  if (!selected.value) return
  const link = document.createElement('a')
  link.href = recordingDownloadUrl(selected.value.id)
  link.click()
}
/** Open the recording a ?case= link names. */
async function openCase(id: string) {
  try {
    const [row] = (await listRecordings({ id })).items
    if (row) await load(row)
    else error.value = t('lab.recordingNotFound', { id })
  } catch (e) {
    error.value = t('lab.queryFailed', { reason: String(e) })
  }
}
async function annotate() {
  if (!selected.value) return
  try {
    await annotateRecording(selected.value.id, {
      name: name.value,
      notes: note.value,
      regression: regression.value,
    })
  } catch (e) {
    error.value = t('lab.saveAnnotationFailed', { reason: String(e) })
  }
}
/** Seek to an absolute position on the session timeline. */
const seek = (at: number) => control({ action: 'seek', seek_ms: Math.max(0, at) })
// Selection links three views of one thing: the timeline row, its model call
// and the chat message it rendered in the replay frame.
const timelineView = ref<InstanceType<typeof ExperienceTimeline>>()
const selectedKey = ref<string>()
const focusedRow = computed(() => timeline.value.rows.find((row) => row.key === selectedKey.value))
const focus = computed(() =>
  focusedRow.value ? focusOf(focusedRow.value, timeline.value) : undefined
)
/** The first event of the other end that belongs to the same call or message. */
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
const locateCall = (id: string) =>
  reveal(rowForCall(timeline.value.rows, id), t('lab.callNotInTimeline'))
// A click in the frame already shows the message; only the timeline follows.
const locateMessage = (id: string) =>
  reveal(rowForMessage(timeline.value.rows, id), t('lab.messageNotInTimeline'), false)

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
    // A seek replays the frame from the start up to the target; otherwise a
    // recording plays at once, from the moment its turn was sent.
    if (seekTarget.value !== undefined) {
      post({ type: 'experience:control', paused: true, speed: speed.value, seek: seekTarget.value })
      seekTarget.value = undefined
    } else if (mode.value === 'recording') control({ action: 'play' })
  }
  if (data.type === 'experience:fixture-event' && mode.value === 'fixture')
    session.pushLocal([data.event as RecordingEvent])
  if (data.type === 'experience:unrecorded')
    unrecorded.value = [...unrecorded.value, String(data.key)]
  if (data.type === 'experience:message') locateMessage(String(data.id))
  if (data.type === 'experience:located' && data.found === false)
    notice.value = t('lab.messageNotYetRendered')
  if (data.type === 'experience:position') elapsed.value = Number(data.elapsed)
  if (data.type === 'experience:stages') stages.value = data.stages as typeof stages.value
  if (data.type === 'experience:error') {
    error.value = String(data.message)
    paused.value = true
    post({ type: 'experience:control', paused: true, speed: speed.value })
  }
}
// Positions arrive every 100 ms, so at high speed the last one lands past the
// end before the pause does: what is shown never passes the end.
const shown = computed(() => Math.min(elapsed.value, duration.value))
// Playback stops at the end of the recording.
watch(elapsed, (at) => {
  if (!paused.value && at >= duration.value) control({ action: 'pause' })
})
onMounted(() => {
  window.addEventListener('message', receive)
  if (!props.remote) return
  void search()
  const id = new URL(location.href).searchParams.get('case')
  if (id) void openCase(id)
})
onBeforeUnmount(() => {
  window.removeEventListener('message', receive)
  session.reset()
})
</script>
<template>
  <main class="experience-lab">
    <header>
      <div>
        <h1>{{ t('lab.title') }}</h1>
        <p>{{ t('lab.subtitle') }}</p>
      </div>
      <a href="/chat">{{ t('lab.backToChat') }}</a>
    </header>
    <div class="lab-toolbar">
      <select v-model="mode" :aria-label="t('lab.replayMode')" @change="changeMode">
        <option value="fixture">{{ t('lab.modeFixture') }}</option>
        <option value="recording">{{ t('lab.modeRecording') }}</option>
      </select>
      <select
        v-if="mode === 'fixture'"
        id="scenario"
        v-model="scenario"
        :aria-label="t('lab.modeFixture')"
        @change="restart"
      >
        <option v-for="item in scenarios" :key="item.id" :value="item.id">
          {{ scenarioLabel(item.id, item.label) }}
        </option>
      </select>
      <label class="file-input"
        >{{ t('lab.importRecording') }}<input type="file" accept=".json" @change="importFile"
      /></label>
      <button type="button" :disabled="!selected" @click="exportFile">{{ t('lab.export') }}</button>
      <button type="button" :disabled="!ready" @click="togglePlayback">
        {{ paused ? t('lab.play') : t('lab.pause') }}
      </button>
      <button type="button" @click="restart">{{ t('lab.replay') }}</button>
      <button type="button" :disabled="!ready" @click="control({ action: 'frame' })">
        {{ t('lab.stepFrame') }}
      </button>
      <button type="button" :disabled="!ready" @click="control({ action: 'step' })">
        {{ t('lab.nextEvent') }}
      </button>
      <select
        :value="speed"
        :aria-label="t('lab.playbackSpeed')"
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
        <details :open="mode !== 'fixture'">
          <summary>{{ t('lab.library') }}</summary>
          <form class="filters" @submit.prevent="search()">
            <select v-model="filters.source" :aria-label="t('lab.sourceLabel')">
              <option value="client">{{ t('lab.sourceClientPerTurn') }}</option>
              <option value="server">{{ t('lab.sourceServerPerCall') }}</option>
              <option value="">{{ t('lab.sourceBoth') }}</option>
            </select>
            <input
              v-model="filters.user"
              :placeholder="t('lab.accountId')"
              :aria-label="t('lab.accountId')"
            />
            <input
              v-model="filters.thread"
              :placeholder="t('lab.threadId')"
              :aria-label="t('lab.threadId')"
            />
            <input
              v-model="filters.run"
              :placeholder="t('lab.runId')"
              :aria-label="t('lab.runId')"
            />
            <input
              v-model="filters.model"
              :placeholder="t('lab.model')"
              :aria-label="t('lab.model')"
            />
            <input v-model="filters.from" type="datetime-local" :aria-label="t('lab.startTime')" />
            <input v-model="filters.to" type="datetime-local" :aria-label="t('lab.endTime')" />
            <select v-model="filters.regression" :aria-label="t('lab.regressionSet')">
              <option value="">{{ t('lab.regressionAll') }}</option>
              <option value="true">{{ t('lab.regressionOnly') }}</option>
              <option value="false">{{ t('lab.regressionExcluded') }}</option>
            </select>
            <label
              ><input v-model="filters.errorsOnly" type="checkbox" />{{
                t('lab.errorsOnly')
              }}</label
            >
            <button type="submit" :disabled="busy">
              {{ busy ? t('common.loading') : t('lab.searchRecordings') }}
            </button>
          </form>
          <button
            v-for="row in rows"
            :key="row.id"
            type="button"
            class="recording-row"
            :aria-current="row.id === selected?.id"
            @click="load(row)"
          >
            <strong>{{ rowTitle(row) }}</strong
            ><small v-if="row.preview">{{ row.preview }}</small
            ><small
              >{{ new Date(row.started_at).toLocaleString(locale)
              }}<template v-if="row.model"> · {{ row.model }}</template> ·
              {{ seconds(row.duration_ms)
              }}<template v-if="row.has_error">
                · <span class="lab-error">{{ t('lab.hasError') }}</span></template
              ></small
            ><small v-if="row.incomplete.length" class="lab-gap">{{
              t('lab.incomplete', {
                items: row.incomplete.join(locale === 'zh-CN' ? '、' : ', '),
              })
            }}</small>
          </button>
          <button v-if="cursor" type="button" class="more" :disabled="busy" @click="search(true)">
            {{ t('lab.loadMore') }}
          </button>
        </details>
        <div v-if="selected" class="annotation">
          <input
            v-model="name"
            :placeholder="t('lab.caseName')"
            :aria-label="t('lab.caseName')"
          /><textarea
            v-model="note"
            :placeholder="t('lab.caseNotes')"
            :aria-label="t('lab.caseNotes')"
          /><label
            ><input v-model="regression" type="checkbox" />{{ t('lab.addToRegression') }}</label
          ><button type="button" @click="annotate">{{ t('lab.saveAnnotation') }}</button>
        </div>
        <h2>{{ t('lab.eventTimeline') }}</h2>
        <input
          type="range"
          :value="shown"
          min="0"
          :max="duration || 1"
          step="16.67"
          :aria-label="t('lab.seekTime')"
          @change="seek(Number(($event.target as HTMLInputElement).value))"
        />
        <ExperienceTimeline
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
          :title="t('lab.replayFrameTitle')"
          sandbox="allow-scripts allow-same-origin allow-downloads"
        />
        <p v-else-if="legacyClient" class="placeholder" role="status">
          {{ t('lab.legacyClientNoticePrefix') }}<code>/api/v1/*</code
          >{{ t('lab.legacyClientNoticeSuffix') }}
        </p>
        <p v-else class="placeholder">
          {{
            primaryLane
              ? t('lab.serverOnlyPlaceholder')
              : busy
                ? t('common.loading')
                : t('lab.emptyPlaceholder')
          }}
        </p>
      </section>
      <section class="raw-data">
        <div v-if="lanes.length" class="lanes" :aria-label="t('lab.sourceLabel')">
          <button
            v-for="lane in lanes"
            :key="lane.id"
            type="button"
            class="lane"
            :aria-pressed="lane.id === primary"
            :disabled="lane.source !== 'client'"
            :title="
              lane.id === primary
                ? t('lab.activeReplayEnd')
                : lane.source === 'client'
                  ? t('lab.setAsReplayEnd')
                  : ''
            "
            @click="choose(lane)"
          >
            {{
              t('lab.laneSummary', {
                source: source(lane.source),
                id: short(lane.id),
                count: lane.events.length,
              })
            }}<template v-if="timeline.unaligned.includes(lane.id)">
              · {{ t('lab.unaligned') }}</template
            >
          </button>
        </div>
        <details v-if="timeline.calls.length" open class="calls">
          <summary>{{ t('lab.modelCalls', { count: timeline.calls.length }) }}</summary>
          <button
            v-for="call in timeline.calls"
            :key="call.id"
            type="button"
            class="call"
            :aria-pressed="call.id === focus?.callId"
            @click="locateCall(call.id)"
          >
            <span>{{ t('lab.modelCallItem', { name: call.name || short(call.id) }) }}</span
            ><small>{{ call.status }} · {{ (call.at / 1000).toFixed(3) }}s</small>
          </button>
        </details>
        <h2>{{ t('lab.rawData') }}</h2>
        <template v-if="focusedRow">
          <dl class="times">
            <dt>{{ wallTimeLabel(focusedRow.event.source) }}</dt>
            <dd data-testid="own-time">{{ focusedRow.event.at }}</dd>
            <template v-if="counterpart">
              <dt>{{ wallTimeLabel(counterpart.event.source) }}</dt>
              <dd data-testid="other-time">{{ counterpart.event.at }}</dd>
            </template>
            <dt>{{ t('lab.monotonicClock') }}</dt>
            <dd>{{ focusedRow.event.offset_ms }} ms</dd>
            <dt>{{ t('lab.playbackAxis') }}</dt>
            <dd>{{ (focusedRow.at / 1000).toFixed(3) }} s</dd>
          </dl>
          <p>
            {{ t('lab.threadLabel', { id: focusedRow.event.thread_id || t('lab.pendingLink') })
            }}<br />Run {{ focusedRow.event.run_id || t('lab.pendingLink')
            }}<template v-if="focus?.callId"
              ><br />{{ t('lab.callLabel', { id: focus.callId }) }}</template
            >
          </p>
          <pre>{{ focusedRow.event.meta }}</pre>
          <pre>{{ raw }}</pre>
        </template>
        <p v-else>{{ t('lab.rawDataHint') }}</p>
      </section>
    </div>
  </main>
</template>
<style scoped>
.experience-lab {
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
textarea,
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
button[aria-pressed='true'],
button[aria-current='true'] {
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
.filters,
.annotation {
  display: grid;
  gap: 4px;
  margin: 8px 0;
}
.recording-row,
.call,
.more {
  display: block;
  width: 100%;
  text-align: left;
  margin-top: 4px;
  overflow: hidden;
}
.recording-row strong,
.recording-row small,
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
  color: #dc655b;
  overflow-wrap: anywhere;
}
.lab-gap {
  color: #b7791f;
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
  .experience-lab {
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
