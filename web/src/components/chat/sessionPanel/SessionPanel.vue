<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { t } from '@/shared/i18n'
import {
  Activity,
  ArrowLeft,
  BarChart3,
  Eye,
  Folder,
  Laptop,
  Layers,
  Lock,
  Share2,
  SlidersHorizontal,
} from '@/shared/icons'
import { useEventListener } from '@/shared/composables/useEventListener'
import { useFollowHeight } from '@/shared/ui/useFollowHeight'
import { useMachineStore } from '@/features/machines/stores/machineStore'
import { useContainerInspectorStore } from '@/features/container-inspector'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { useConversationMount } from './conversationMount'
import type { DraftConfig, ToolOption, WorkMode } from '@/features/agent/sessionTypes'
import { formatPercent, formatTokens, type ConversationUsage } from '@/features/chat/usage'
import SessionTile from './SessionTile.vue'
import SessionPanelSections, { type PanelSection } from './SessionPanelSections.vue'
import type { SessionResource } from './sessionResources'
import type { MonitorRow } from './sessionMonitors'
import type { SessionFileRow } from './sessionFiles'

// The session's own corner: a control-center tile popover under the header capsule.
const props = defineProps<{
  draft: DraftConfig
  open: boolean
  /** Absent until the conversation has a reply that reported usage. */
  usage?: ConversationUsage
  canCompact?: boolean
  compacting?: boolean
  canShare: boolean
  conversationId?: string | null
  draftKey?: string | null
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
const containerStore = useContainerInspectorStore()
const capabilities = useCapabilitiesStore()
const lockOverride = () => Boolean(props.envLocked ?? props.isolated)
const {
  isNew,
  envLocked,
  focusedMachine,
  mounted,
  mountedWorlds,
  focusLabel,
  mountedCount,
  setLocked,
} = useConversationMount(
  () => props.conversationId,
  lockOverride,
  () => props.draftKey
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

const hasMultipleWorkspaces = computed(
  () =>
    !machines.sandboxLocked &&
    (containerStore.persistentWorkspaces.length > 1 || mountedWorlds.value.length > 1)
)

const envTileNote = computed(() => {
  if (
    !machines.loaded ||
    machines.sandbox === null ||
    machines.choosesMount ||
    hasMultipleWorkspaces.value ||
    machines.sandboxLocked
  )
    return undefined
  if (machines.hostId) return t('session.panel.hostOnly')
  if (machines.machines.length) return t('session.panel.singleDevice')
  // The server's workspace is the one place to work, not an absence of places.
  return machines.sandbox || capabilities.sandboxes.length > 0
    ? t('session.panel.workspaceOnly')
    : t('session.panel.noDevices')
})

const envTileValue = computed(() => {
  const base = focusLabel.value
  if (mountedCount.value > 1) return `${base} · ${mountedCount.value}`
  return base
})

const tileMachine = computed(
  () => focusedMachine.value ?? (!machines.sandbox ? mounted.value : undefined)
)

const sessionFiles = computed(() => props.files ?? [])
const activeFileCount = computed(() => sessionFiles.value.filter((file) => !file.deleted).length)

const tiles = computed(() => ({
  machine: {
    icon: Laptop,
    label: t('session.panel.rowEnv'),
    value: envTileValue.value,
    note: envTileNote.value,
    on: !!mounted.value || mountedCount.value > 0,
    lamp: tileMachine.value
      ? tileMachine.value.online
        ? ('ok' as const)
        : ('off' as const)
      : undefined,
  },
  lock: {
    icon: Lock,
    label: t('session.panel.rowLockEnv'),
    value: envLocked.value ? t('session.panel.lockReadOnly') : t('session.panel.unlocked'),
    on: envLocked.value,
  },
  tools: {
    icon: SlidersHorizontal,
    label: t('session.panel.rowTools'),
    value: t('session.panel.toolsEnabledCount', { count: props.draft.tools.length }),
    on: props.draft.tools.length > 0,
  },
  skills: {
    icon: Layers,
    label: t('session.panel.rowSkills'),
    value: props.draft.skills.length
      ? t('session.panel.skillsEnabledCount', { count: props.draft.skills.length })
      : t('session.panel.notEnabled'),
    on: props.draft.skills.length > 0,
  },
  running: {
    icon: Activity,
    label: t('session.panel.rowRunning'),
    value: props.running[0]
      ? props.running.length > 1
        ? t('session.panel.runningMore', {
            title: props.running[0].title,
            count: props.running.length,
          })
        : props.running[0].title
      : t('session.panel.none'),
    on: props.running.length > 0,
    lamp: props.running.length ? ('run' as const) : undefined,
  },
  monitor: {
    icon: Eye,
    label: t('session.panel.rowMonitors'),
    value: props.monitors.active.length
      ? t('session.panel.runningCount', { count: props.monitors.active.length })
      : t('session.panel.none'),
    on: props.monitors.active.length > 0,
    lamp: props.monitors.active.length ? ('run' as const) : undefined,
  },
  usage: {
    icon: BarChart3,
    label: t('session.panel.rowContext'),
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
    label: t('session.panel.rowFiles'),
    value: activeFileCount.value
      ? t('session.panel.filesCount', { count: activeFileCount.value })
      : t('session.panel.none'),
    on: activeFileCount.value > 0,
  },
}))
const sectionProps = computed(() => ({
  draft: props.draft,
  conversationId: props.conversationId,
  draftKey: props.draftKey,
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
const quickIdleNote = computed(() => t('session.panel.chatIdleNote'))

const sectionTitle: Record<PanelSection, string> = {
  get machine() {
    return t('session.panel.pageMachine')
  },
  get tools() {
    return t('session.panel.rowTools')
  },
  get imageModel() {
    return t('session.panel.pageImageModel')
  },
  get skills() {
    return t('session.panel.rowSkills')
  },
  get running() {
    return t('session.panel.rowRunning')
  },
  get files() {
    return t('session.panel.rowFiles')
  },
  get monitor() {
    return t('session.panel.rowMonitors')
  },
  get usage() {
    return t('session.panel.pageUsage')
  },
}

// Which sub-page is drilled into inside the tile popover.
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
watch(page, markSwap, { flush: 'sync' })
const tilesBox = ref<HTMLElement>()
const tilesStage = ref<HTMLElement>()
useFollowHeight(
  tilesBox,
  () => tilesStage.value,
  () => swapping
)

const quickIdle = computed(() => props.mode === 'chat')
watch(quickIdle, (idle) => {
  if (
    idle &&
    (page.value === 'machine' ||
      page.value === 'tools' ||
      page.value === 'imageModel' ||
      page.value === 'skills')
  ) {
    page.value = null
  }
})

watch(
  [() => props.open, () => capabilities.sandboxes.length, () => machines.choosesMount],
  ([open, sandboxCount, choosesMount]) => {
    if (
      open &&
      sandboxCount > 0 &&
      !choosesMount &&
      !machines.sandboxLocked &&
      !containerStore.containers.length &&
      !containerStore.isLoading
    ) {
      void containerStore.loadContainers()
    }
  },
  { immediate: true }
)

watch(
  () => props.open,
  (open) => {
    if (!open) {
      page.value = null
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
    if (props.open && !inside(event)) emit('close')
  }
)
</script>

<template>
  <Transition name="session-pop">
    <div
      v-if="open"
      class="session-panel session-tiles workspace-popover"
      role="dialog"
      :aria-label="t('session.panel.dialogAria')"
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
                {{ t('chatUi.card.lockedEnvNeedsSandbox') }}
              </p>
              <div class="tile-grid" data-testid="session-tile-grid">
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
                  :label="t('session.panel.shareLabel')"
                  :value="t('session.panel.shareValue')"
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
                  {{ t('session.panel.saveAsAgent') }}
                </button>
                <button type="button" class="link-btn" @click="emit('manage')">
                  {{ manageLabel }}
                </button>
              </div>
            </div>
            <div v-else :key="page" class="tiles-view">
              <header class="page-head">
                <button
                  type="button"
                  class="icon-btn"
                  :aria-label="t('common.back')"
                  @click="backPage"
                >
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
