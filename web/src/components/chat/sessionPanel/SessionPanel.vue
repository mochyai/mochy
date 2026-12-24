<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  Activity,
  ArrowLeft,
  BarChart3,
  Bookmark,
  Eye,
  Folder,
  Laptop,
  Layers,
  Lock,
  Settings,
  Share2,
  SlidersHorizontal,
  X,
} from '@/shared/icons'
import { useEventListener } from '@/shared/composables/useEventListener'
import Collapse from '@/shared/ui/Collapse.vue'
import { useFollowHeight } from '@/shared/ui/useFollowHeight'
import { useMachineStore } from '@/features/machines/stores/machineStore'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { useConversationMount } from './conversationMount'
import type { DraftConfig, ToolOption, WorkMode } from '@/features/agent/sessionTypes'
import { formatPercent, formatTokens, type ConversationUsage } from '@/features/chat/usage'
import type { SessionPanelLayout } from '@/shared/stores/preferenceStore'
import SessionTile from './SessionTile.vue'
import SessionPanelSections, { type PanelSection } from './SessionPanelSections.vue'
import type { SessionResource } from './sessionResources'
import type { MonitorRow } from './sessionMonitors'
import type { SessionFileRow } from './sessionFiles'

// The session's own corner: quick switches, what it holds, what it has used.
// drawer = a side column (a page on phones); tiles = a control-center popover.
const props = defineProps<{
  draft: DraftConfig
  layout: SessionPanelLayout
  open: boolean
  /** Absent until the conversation has a reply that reported usage. */
  usage?: ConversationUsage
  canCompact?: boolean
  compacting?: boolean
  canShare: boolean
  conversationId?: string | null
  mode: WorkMode
  tools: ToolOption[]
  skills: { name: string; description: string }[]
  running: SessionResource[]
  ended: SessionResource[]
  monitors: { active: MonitorRow[]; ended: MonitorRow[] }
  files?: SessionFileRow[]
  filesLoading?: boolean
  filesError?: string
  /** The 管理 button's text, naming what it opens: 管理 Agent, 管理模型. */
  manageLabel: string
  envLocked?: boolean
  presetLocked?: boolean
  isolated?: boolean
  presetIsolated?: boolean
}>()
const emit = defineEmits<{
  close: []
  share: []
  save: []
  manage: []
  compact: []
  stop: [item: SessionResource]
  open: [item: SessionResource]
  'open-file': [file: SessionFileRow]
  'retry-files': []
  'cancel-monitor': [row: MonitorRow]
  'update-tools': [tools: string[]]
  'update-skills': [skills: string[]]
  'toggle-lock': [locked: boolean]
  'update-isolated': [value: boolean]
}>()

const machines = useMachineStore()
const capabilities = useCapabilitiesStore()
const lockOverride = () => Boolean(props.envLocked ?? props.isolated)
const { isNew, envLocked, mounted, focusLabel, mountedCount, setLocked } = useConversationMount(
  () => props.conversationId,
  lockOverride
)
const presetLockActive = computed(() => Boolean(props.presetLocked ?? props.presetIsolated))
const lockBusy = ref(false)
const lockUnavailableNotice = computed(
  () =>
    presetLockActive.value &&
    isNew.value &&
    capabilities.loaded &&
    capabilities.sandboxes.length === 0
)

const canToggleLock = computed(() => {
  if (props.mode === 'chat') return false
  if (isNew.value) return capabilities.sandboxes.length > 0 || envLocked.value
  return true
})

async function handleToggleLock() {
  if (lockBusy.value || !canToggleLock.value) return
  const next = !envLocked.value
  if (isNew.value) {
    emit('toggle-lock', next)
    emit('update-isolated', next)
    return
  }
  lockBusy.value = true
  try {
    await setLocked(next)
    emit('toggle-lock', next)
  } finally {
    lockBusy.value = false
  }
}

const envTileNote = computed(() => {
  if (
    !machines.loaded ||
    machines.sandbox === null ||
    machines.choosesMount ||
    machines.sandboxLocked
  )
    return undefined
  if (machines.hostId) return '仅本机'
  if (machines.machines.length) return '仅一台设备'
  // The server's workspace is the one place to work, not an absence of places.
  return machines.sandbox || capabilities.sandboxes.length > 0 ? '仅工作区' : '没有设备'
})

const envTileValue = computed(() => {
  const base = focusLabel.value
  if (mountedCount.value > 1) return `${base} · ${mountedCount.value}`
  return base
})

const sessionFiles = computed(() => props.files ?? [])
const activeFileCount = computed(() => sessionFiles.value.filter((file) => !file.deleted).length)

const tiles = computed(() => ({
  machine: {
    icon: Laptop,
    label: '环境',
    value: envTileValue.value,
    note: envTileNote.value,
    on: !!mounted.value || mountedCount.value > 0,
    lamp: mounted.value ? (mounted.value.online ? ('ok' as const) : ('off' as const)) : undefined,
  },
  lock: {
    icon: Lock,
    label: '锁定环境',
    value: envLocked.value ? '已锁定 · 只读' : '未锁定',
    on: envLocked.value,
  },
  tools: {
    icon: SlidersHorizontal,
    label: '能力',
    value: `${props.draft.tools.length} 项已开`,
    on: props.draft.tools.length > 0,
  },
  skills: {
    icon: Layers,
    label: 'Skills',
    value: props.draft.skills.length ? `${props.draft.skills.length} 个已开` : '未开启',
    on: props.draft.skills.length > 0,
  },
  running: {
    icon: Activity,
    label: '运行中',
    value: props.running.length
      ? `${props.running[0]!.title}${props.running.length > 1 ? ` 等 ${props.running.length} 个` : ''}`
      : '无',
    on: props.running.length > 0,
    lamp: props.running.length ? ('run' as const) : undefined,
  },
  monitor: {
    icon: Eye,
    label: 'Monitor',
    value: props.monitors.active.length ? `${props.monitors.active.length} 个运行中` : '无',
    on: props.monitors.active.length > 0,
    lamp: props.monitors.active.length ? ('run' as const) : undefined,
  },
  usage: {
    icon: BarChart3,
    label: '上下文',
    value:
      props.usage?.context === undefined
        ? '—'
        : props.usage.share === undefined
          ? formatTokens(props.usage.context)
          : `${formatTokens(props.usage.context)} · ${formatPercent(props.usage.share)}`,
    on: false,
  },
  files: {
    icon: Folder,
    label: '文件',
    value: activeFileCount.value ? `${activeFileCount.value} 个` : '无',
    on: activeFileCount.value > 0,
  },
}))
const sectionProps = computed(() => ({
  draft: props.draft,
  conversationId: props.conversationId,
  tools: props.tools,
  skills: props.skills,
  usage: props.usage,
  canCompact: props.canCompact,
  compacting: props.compacting,
  running: props.running,
  ended: props.ended,
  monitors: props.monitors,
  files: sessionFiles.value,
  filesLoading: Boolean(props.filesLoading),
  filesError: props.filesError || '',
  envLocked: envLocked.value,
}))
const quickIdleNote = 'Chat 模式只对话，环境、能力和 Skills 不生效。'

const sectionTitle: Record<PanelSection, string> = {
  machine: '环境与电脑',
  tools: '能力',
  imageModel: '默认画图模型',
  skills: 'Skills',
  running: '运行中',
  files: '文件',
  monitor: 'Monitor',
  usage: '用量',
}

// Drawer: which quick tile is unfolded. Tiles: which page is drilled into.
const expanded = ref<'machine' | 'tools' | 'imageModel' | 'skills' | null>(null)
const page = ref<PanelSection | null>(null)
const pageDepth = (p: PanelSection | null) => (p === 'imageModel' ? 2 : p ? 1 : 0)
const backPage = () => {
  page.value = page.value === 'imageModel' ? 'tools' : null
}
const drill = ref<'in' | 'out'>('in')
watch(page, (next, last) => (drill.value = pageDepth(next) >= pageDepth(last) ? 'in' : 'out'))

let swapping = false
const markSwap = () => {
  swapping = true
  requestAnimationFrame(() => requestAnimationFrame(() => (swapping = false)))
}
watch([page, expanded], markSwap, { flush: 'sync' })
const tilesBox = ref<HTMLElement>()
const tilesStage = ref<HTMLElement>()
useFollowHeight(
  tilesBox,
  () => tilesStage.value,
  () => swapping
)
const detailBox = ref<HTMLElement>()
const detailStage = ref<HTMLElement>()
useFollowHeight(
  detailBox,
  () => detailStage.value,
  () => swapping
)

const quickIdle = computed(() => props.mode === 'chat')
watch(quickIdle, (idle) => {
  if (idle) expanded.value = null
})

watch(
  () => props.open,
  (open) => {
    if (!open) {
      page.value = null
      if (expanded.value === 'imageModel') expanded.value = 'tools'
    } else {
      void machines.load()
      void machines.ensureDefaultLoaded(true)
      void capabilities.load()
      if (props.conversationId) void machines.loadMount(props.conversationId)
    }
  }
)
useEventListener(
  () => document,
  'keydown',
  (event: KeyboardEvent) => {
    if (event.key !== 'Escape' || !props.open) return
    event.preventDefault()
    if (page.value) backPage()
    else if (expanded.value === 'imageModel') expanded.value = 'tools'
    else emit('close')
  }
)
const inside = (event: Event) =>
  event
    .composedPath()
    .some(
      (node) => node instanceof Element && node.matches('.session-panel, [data-session-capsule]')
    )
useEventListener(
  () => document,
  'click',
  (event: MouseEvent) => {
    if (props.layout === 'tiles' && props.open && !inside(event)) emit('close')
  }
)
</script>

<template>
  <!-- Drawer -->
  <aside
    v-if="layout === 'drawer'"
    class="session-panel session-drawer workspace-popover"
    :class="{ 'is-open': open }"
    :inert="!open"
    :aria-hidden="!open"
    aria-label="会话"
  >
    <div class="drawer-inner">
      <header class="panel-head">
        <h2>会话</h2>
        <button type="button" class="icon-btn" aria-label="关闭" @click="emit('close')">
          <X :size="18" />
        </button>
      </header>
      <div class="panel-body">
        <p
          v-if="lockUnavailableNotice"
          role="status"
          class="lock-unavailable-note"
          data-testid="lock-unavailable-notice"
        >
          默认锁定环境需要沙箱部署
        </p>
        <div class="quick-row">
          <SessionTile
            v-bind="tiles.machine"
            :disabled="quickIdle"
            :selected="expanded === 'machine'"
            @click="expanded = expanded === 'machine' ? null : 'machine'"
          />
          <SessionTile
            v-bind="tiles.lock"
            :class="{ 'is-toggle-on': envLocked }"
            :disabled="quickIdle || !canToggleLock || lockBusy"
            :aria-pressed="envLocked"
            data-testid="session-lock-tile"
            @click="handleToggleLock"
          />
          <SessionTile
            v-bind="tiles.tools"
            :disabled="quickIdle"
            :selected="expanded === 'tools' || expanded === 'imageModel'"
            @click="expanded = expanded === 'tools' || expanded === 'imageModel' ? null : 'tools'"
          />
          <SessionTile
            v-bind="tiles.skills"
            :disabled="quickIdle"
            :selected="expanded === 'skills'"
            @click="expanded = expanded === 'skills' ? null : 'skills'"
          />
        </div>
        <p v-if="quickIdle" class="quick-note">{{ quickIdleNote }}</p>
        <Collapse :open="!!expanded" :hold="expanded" lazy>
          <template #default="{ held }">
            <div ref="detailBox" class="quick-detail-box">
              <div ref="detailStage" class="quick-detail">
                <div v-if="held === 'imageModel'" class="sub-head">
                  <button
                    type="button"
                    class="icon-btn !h-7 !w-7"
                    aria-label="返回能力"
                    @click="expanded = 'tools'"
                  >
                    <ArrowLeft :size="14" />
                  </button>
                  <span>{{ sectionTitle.imageModel }}</span>
                </div>
                <Transition name="detail-swap">
                  <SessionPanelSections
                    v-if="held"
                    :key="held"
                    :section="held"
                    v-bind="sectionProps"
                    @update-tools="emit('update-tools', $event)"
                    @update-skills="emit('update-skills', $event)"
                    @open-image-model="expanded = 'imageModel'"
                  />
                </Transition>
              </div>
            </div>
          </template>
        </Collapse>
        <section>
          <h3 class="section-head">
            {{ sectionTitle.running }}
            <span v-if="props.running.length" class="count">{{ props.running.length }}</span>
          </h3>
          <SessionPanelSections
            section="running"
            v-bind="sectionProps"
            @stop="emit('stop', $event)"
            @open="emit('open', $event)"
          />
        </section>
        <section data-testid="session-files-section">
          <h3 class="section-head">
            {{ sectionTitle.files }}
            <span v-if="activeFileCount" class="count">{{ activeFileCount }}</span>
          </h3>
          <SessionPanelSections
            section="files"
            v-bind="sectionProps"
            @open-file="emit('open-file', $event)"
            @retry-files="emit('retry-files')"
          />
        </section>
        <section>
          <h3 class="section-head">
            {{ sectionTitle.monitor }}
            <span v-if="monitors.active.length" class="count">{{ monitors.active.length }}</span>
          </h3>
          <SessionPanelSections
            section="monitor"
            v-bind="sectionProps"
            @cancel-monitor="emit('cancel-monitor', $event)"
          />
        </section>
        <section>
          <h3 class="section-head">{{ sectionTitle.usage }}</h3>
          <SessionPanelSections section="usage" v-bind="sectionProps" @compact="emit('compact')" />
        </section>
      </div>
      <footer class="panel-foot">
        <button type="button" class="foot-btn" :disabled="!canShare" @click="emit('share')">
          <Share2 :size="14" />截图分享
        </button>
        <button v-if="mode === 'agent'" type="button" class="foot-btn" @click="emit('save')">
          <Bookmark :size="14" />存为 Agent
        </button>
        <button type="button" class="foot-btn" @click="emit('manage')">
          <Settings :size="14" />{{ manageLabel }}
        </button>
      </footer>
    </div>
  </aside>

  <!-- Tiles -->
  <Transition v-else name="session-pop">
    <div
      v-if="open"
      class="session-panel session-tiles workspace-popover"
      role="dialog"
      aria-label="会话"
    >
      <div ref="tilesBox" class="tiles-box">
        <div ref="tilesStage" class="tiles-stage">
          <Transition :name="`drill-${drill}`">
            <div v-if="!page" key="grid" class="tiles-view">
              <p
                v-if="lockUnavailableNotice"
                role="status"
                class="lock-unavailable-note"
                data-testid="lock-unavailable-notice"
              >
                默认锁定环境需要沙箱部署
              </p>
              <div class="tile-grid">
                <SessionTile
                  v-bind="tiles.machine"
                  :disabled="quickIdle"
                  @click="page = 'machine'"
                />
                <SessionTile
                  v-bind="tiles.lock"
                  :class="{ 'is-toggle-on': envLocked }"
                  :disabled="quickIdle || !canToggleLock || lockBusy"
                  :aria-pressed="envLocked"
                  data-testid="session-lock-tile"
                  @click="handleToggleLock"
                />
                <SessionTile v-bind="tiles.tools" :disabled="quickIdle" @click="page = 'tools'" />
                <SessionTile v-bind="tiles.skills" :disabled="quickIdle" @click="page = 'skills'" />
                <SessionTile
                  :icon="Share2"
                  label="截图"
                  value="分享对话"
                  :disabled="!canShare"
                  @click="emit('share')"
                />
                <SessionTile v-bind="tiles.monitor" @click="page = 'monitor'" />
                <SessionTile
                  v-for="key in ['running', 'usage', 'files'] as const"
                  :key="key"
                  v-bind="tiles[key]"
                  class="tile-wide"
                  @click="page = key"
                />
              </div>
              <p v-if="quickIdle" class="quick-note">{{ quickIdleNote }}</p>
              <div class="tiles-foot">
                <button
                  v-if="mode === 'agent'"
                  type="button"
                  class="link-btn"
                  @click="emit('save')"
                >
                  存为 Agent
                </button>
                <button type="button" class="link-btn" @click="emit('manage')">
                  {{ manageLabel }}
                </button>
              </div>
            </div>
            <div v-else :key="page" class="tiles-view">
              <header class="page-head">
                <button type="button" class="icon-btn" aria-label="返回" @click="backPage">
                  <ArrowLeft :size="16" />
                </button>
                <h2>{{ sectionTitle[page] }}</h2>
              </header>
              <div class="page-body">
                <SessionPanelSections
                  :section="page"
                  v-bind="sectionProps"
                  @stop="emit('stop', $event)"
                  @open="emit('open', $event)"
                  @open-file="emit('open-file', $event)"
                  @retry-files="emit('retry-files')"
                  @cancel-monitor="emit('cancel-monitor', $event)"
                  @update-tools="emit('update-tools', $event)"
                  @update-skills="emit('update-skills', $event)"
                  @compact="emit('compact')"
                  @open-image-model="page = 'imageModel'"
                />
              </div>
            </div>
          </Transition>
        </div>
      </div>
    </div>
  </Transition>
</template>

<style scoped src="./sessionPanel.css"></style>
