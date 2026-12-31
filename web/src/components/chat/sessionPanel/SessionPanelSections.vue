<script setup lang="ts">
import SandboxAccessNotice from '@/components/environments/SandboxAccessNotice.vue'
import { computed, ref, watch } from 'vue'
import { storeToRefs } from 'pinia'
import { t } from '@/shared/i18n'
import { formatWorldDisplayName } from '@/shared/utils/worldName'
import {
  AlertCircle,
  Check,
  ChevronDown,
  ChevronRight,
  Code2,
  Eye,
  FileText,
  Globe2,
  Image,
  Info,
  Laptop,
  Loader2,
  Lock,
  Plus,
  Server,
  Square,
  TerminalSquare,
  X,
} from '@/shared/icons'
import AgentSymbol from '@/shared/ui/AgentSymbol.vue'
import ModelAvatar from '../ModelAvatar.vue'
import UsageDetails from '../UsageDetails.vue'
import Collapse from '@/shared/ui/Collapse.vue'
import { useMachineStore } from '@/features/machines/stores/machineStore'
import {
  environmentDisplayName,
  environmentTargetId,
  useContainerInspectorStore,
} from '@/features/container-inspector'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { useModelWorld } from '@/features/settings/models/useModelWorld'
import { sendProblem } from '@/features/settings/models/modelRules'
import { modelNameOf } from '@/features/settings/agents/agentRules'
import { outputsImage } from '@/shared/models/imageCapabilities'
import { useConversationMount } from './conversationMount'
import type { DraftConfig, ToolOption } from '@/features/agent/sessionTypes'
import type { ConversationUsage } from '@/features/chat/usage'
import type { SessionResource } from './sessionResources'
import type { MonitorRow } from './sessionMonitors'
import type { SessionFileRow } from './sessionFiles'
import SessionFilesSection from './SessionFilesSection.vue'

export type PanelSection =
  | 'machine'
  | 'tools'
  | 'imageModel'
  | 'skills'
  | 'running'
  | 'files'
  | 'monitor'
  | 'usage'

const props = defineProps<{
  draft: DraftConfig
  section: PanelSection
  conversationId?: string | null
  draftKey?: string | null
  tools: ToolOption[]
  skills: { name: string; description: string }[]
  usage?: ConversationUsage
  canCompact?: boolean
  compacting?: boolean
  running: SessionResource[]
  ended: SessionResource[]
  monitors: { active: MonitorRow[]; ended: MonitorRow[] }
  files?: SessionFileRow[]
  filesLoading?: boolean
  filesError?: string
  envLocked?: boolean
}>()
const emit = defineEmits<{
  stop: [item: SessionResource]
  open: [item: SessionResource]
  'open-file': [file: SessionFileRow]
  'retry-files': []
  'cancel-monitor': [row: MonitorRow]
  'update-tools': [tools: string[]]
  'update-skills': [skills: string[]]
  compact: []
  'open-image-model': []
}>()

const machines = useMachineStore()
const capabilities = useCapabilitiesStore()
const containerStore = useContainerInspectorStore()
const {
  isNew,
  envLocked,
  mountedMachineIds,
  mountedWorlds,
  focusMachineId,
  focusWorldId,
  error: mountError,
  mountMachine,
  unmountMachine,
  mountWorld,
  unmountWorld,
  switchFocus,
} = useConversationMount(
  () => props.conversationId,
  () => Boolean(props.envLocked),
  () => props.draftKey
)

watch(
  [() => props.section, () => capabilities.sandboxes.length],
  ([section, sandboxCount]) => {
    if (
      section === 'machine' &&
      sandboxCount > 0 &&
      !containerStore.containers.length &&
      !containerStore.isLoading
    ) {
      void containerStore.loadContainers()
    }
  },
  { immediate: true }
)

const busy = ref(false)

interface MountedEnvRow {
  key: string
  kind: 'machine' | 'world' | 'base_sandbox'
  id: string
  name: string
  subtitle: string
  online?: boolean
  focused: boolean
  removable: boolean
}

interface AddableEnvRow {
  key: string
  kind: 'machine' | 'world'
  id: string
  name: string
  subtitle: string
  online: boolean
}

const mountedRows = computed<MountedEnvRow[]>(() => {
  const rows: MountedEnvRow[] = []
  // Mounted physical machines (including host machine if mounted)
  for (const id of mountedMachineIds.value) {
    const view = machines.machineView(id)
    const isHost = id === machines.hostId
    const machineRecord = machines.machines.find((m) => m.id === id)
    rows.push({
      key: `machine:${id}`,
      kind: 'machine',
      id,
      name: view?.name ?? id,
      subtitle: isHost
        ? t('session.panel.thisComputer')
        : machineRecord
          ? `${machineRecord.online ? t('session.panel.online') : t('session.panel.offline')} · ${machineRecord.os}/${machineRecord.arch}`
          : t('session.panel.personalComputer'),
      online: view?.online ?? false,
      focused: focusMachineId.value === id,
      removable: true,
    })
  }
  // Explicit mounted worlds reported by backend or staged on a new draft
  for (const world of mountedWorlds.value) {
    const known = containerStore.containers.find(
      (env) => environmentTargetId(env) === world.world_id
    )
    const rawName = world.name || (known ? environmentDisplayName(known) : '')
    const displayName =
      (rawName ? formatWorldDisplayName(rawName) : '') ||
      (world.lifecycle === 'ephemeral_sandbox'
        ? t('session.panel.isolatedSandbox')
        : t('session.panel.workspace'))
    rows.push({
      key: `world:${world.world_id}`,
      kind: 'world',
      id: world.world_id,
      name: displayName,
      subtitle:
        world.lifecycle === 'ephemeral_sandbox'
          ? t('session.panel.ephemeralEnv')
          : t('session.panel.virtualEnv'),
      focused: !focusMachineId.value && focusWorldId.value === world.world_id,
      removable: true,
    })
  }
  // Base sandbox row whenever deployment has a sandbox and no explicit worlds were returned
  if (machines.sandbox && mountedWorlds.value.length === 0) {
    rows.push({
      key: 'base_sandbox',
      kind: 'base_sandbox',
      id: '',
      name: envLocked.value ? t('session.panel.isolatedSandbox') : t('session.panel.workspace'),
      subtitle: envLocked.value
        ? t('session.panel.ephemeralEnv')
        : t('session.panel.cloudVirtualEnv'),
      focused: !focusMachineId.value && !focusWorldId.value,
      removable: false,
    })
  }
  return rows
})

const addableRows = computed<AddableEnvRow[]>(() => {
  const mountedSet = new Set(mountedMachineIds.value)
  const mountedWorldSet = new Set(mountedWorlds.value.map((w) => w.world_id))
  const rows: AddableEnvRow[] = []
  if (machines.hostId && !mountedSet.has(machines.hostId)) {
    const hostView = machines.machineView(machines.hostId)
    rows.push({
      key: `add:${machines.hostId}`,
      kind: 'machine',
      id: machines.hostId,
      name: hostView?.name ?? t('session.panel.thisComputer'),
      subtitle: t('session.panel.hostComputerDesc'),
      online: hostView?.online ?? false,
    })
  }
  for (const m of machines.machines) {
    if (mountedSet.has(m.id)) continue
    rows.push({
      key: `add:${m.id}`,
      kind: 'machine',
      id: m.id,
      name: m.name || m.hostname,
      subtitle: `${m.online ? t('session.panel.online') : t('session.panel.offline')} · ${m.os}/${m.arch}`,
      online: m.online,
    })
  }
  if (!machines.sandboxLocked) {
    for (const env of containerStore.persistentWorkspaces) {
      const worldId = environmentTargetId(env)
      if (!worldId || mountedWorldSet.has(worldId)) continue
      rows.push({
        key: `add:world:${worldId}`,
        kind: 'world',
        id: worldId,
        name: formatWorldDisplayName(environmentDisplayName(env)),
        subtitle: env.is_default
          ? t('session.panel.defaultVirtualEnv')
          : t('session.panel.virtualEnv'),
        online: true,
      })
    }
  }
  return rows
})

async function handleFocusRow(row: MountedEnvRow) {
  if (busy.value || row.focused) return
  if (row.kind === 'machine' && row.online === false) return
  busy.value = true
  try {
    if (row.kind === 'machine') await switchFocus({ kind: 'machine', machine_id: row.id })
    else if (row.kind === 'world') await switchFocus({ kind: 'sandbox', world_id: row.id })
    else await switchFocus({ kind: 'sandbox' })
  } finally {
    busy.value = false
  }
}

async function handleRemoveRow(row: MountedEnvRow) {
  if (busy.value || !row.removable) return
  busy.value = true
  try {
    if (row.kind === 'machine') await unmountMachine(row.id)
    else if (row.kind === 'world') await unmountWorld(row.id)
  } finally {
    busy.value = false
  }
}

async function handleMountAddable(row: AddableEnvRow) {
  if (busy.value) return
  busy.value = true
  try {
    if (row.kind === 'world') {
      await mountWorld(row.id, { name: row.name, lifecycle: 'persistent_workspace' })
    } else {
      await mountMachine(row.id)
    }
  } finally {
    busy.value = false
  }
}

function toggleTool(id: string) {
  const nextTools = props.draft.tools.includes(id)
    ? props.draft.tools.filter((t) => t !== id)
    : props.tools.filter((t) => [...props.draft.tools, id].includes(t.id)).map((t) => t.id)
  emit('update-tools', nextTools)
}
function toggleSkill(name: string) {
  const nextSkills = props.draft.skills.includes(name)
    ? props.draft.skills.filter((s) => s !== name)
    : [...props.draft.skills, name]
  emit('update-skills', nextSkills)
}
const kindIcon: Record<SessionResource['kind'], unknown> = {
  task: TerminalSquare,
  agent: AgentSymbol,
}
const showEnded = ref(false)
const openInfoId = ref<string | null>(null)
watch(
  () => props.section,
  () => {
    openInfoId.value = null
  }
)
const toggleToolInfo = (id: string) => {
  openInfoId.value = openInfoId.value === id ? null : id
}
const preferenceStore = usePreferenceStore()
const { defaultImageModel } = storeToRefs(preferenceStore)
const world = useModelWorld()
const imageModelOptions = computed(() =>
  world.value.catalog.filter(outputsImage).map((m) => ({
    id: m.id,
    name: m.name,
    problem: sendProblem(world.value, m.id),
  }))
)
const defaultImageModelName = computed(() =>
  defaultImageModel.value
    ? modelNameOf(world.value, defaultImageModel.value)
    : t('session.image.auto')
)
const savingImageModel = ref(false)
const imageModelError = ref('')
async function chooseGlobalImageModel(id: string) {
  if (id === defaultImageModel.value || savingImageModel.value) return
  imageModelError.value = ''
  savingImageModel.value = true
  try {
    await preferenceStore.setDefaultImageModel(id)
  } catch {
    imageModelError.value = t('session.panel.saveImageModelFailed')
  } finally {
    savingImageModel.value = false
  }
}
const toolIcon = (id: string) =>
  id === 'agent'
    ? AgentSymbol
    : id === 'web'
      ? Globe2
      : id === 's3'
        ? FileText
        : id === 'image'
          ? Image
          : Code2
</script>

<template>
  <!-- Execution Environments: 2-section mounted / addable list + calm lock note -->
  <div
    v-if="section === 'machine'"
    class="section-list"
    :aria-label="t('session.panel.pageMachine')"
    :aria-busy="busy || undefined"
  >
    <SandboxAccessNotice v-if="machines.sandboxLocked" />
    <div v-if="envLocked" class="lock-note" data-testid="env-lock-note" data-state="locked">
      <Lock :size="14" class="lock-note-icon" aria-hidden="true" />
      <span>{{
        machines.sandbox
          ? t('session.panel.lockedEnvDescSandbox')
          : t('session.panel.lockedEnvDescBase')
      }}</span>
    </div>

    <div class="env-subhead">
      <span class="env-subhead-title">{{ t('session.panel.mountedSubhead') }}</span>
      <span class="env-subhead-count">{{ mountedRows.length }}</span>
    </div>

    <p v-if="!mountedRows.length" class="note">{{ t('session.panel.noMountedEnvs') }}</p>

    <div
      v-for="row in mountedRows"
      :key="row.key"
      class="row row--split"
      :class="{ 'is-focused': row.focused }"
      :data-mounted-env="row.key"
      :data-focused="row.focused ? 'true' : 'false'"
    >
      <button
        type="button"
        class="row-hit"
        :aria-current="row.focused ? 'true' : undefined"
        :disabled="busy || (row.kind === 'machine' ? row.online === false : machines.sandboxLocked)"
        @click="handleFocusRow(row)"
      >
        <span
          v-if="row.kind === 'machine'"
          class="ms-lamp"
          :class="row.online ? 'ms-lamp-ok' : 'ms-lamp-off'"
          aria-hidden="true"
        />
        <Server v-else :size="14" class="row-icon" aria-hidden="true" />
        <span class="row-main">
          <strong>{{ row.name }}</strong>
          <small>{{
            row.focused ? t('session.panel.currentFocus', { subtitle: row.subtitle }) : row.subtitle
          }}</small>
        </span>
      </button>
      <button
        v-if="row.removable"
        type="button"
        class="env-remove-btn"
        :disabled="busy"
        :aria-label="t('session.image.removeAria', { name: row.name })"
        :title="t('session.panel.removeFromSession')"
        @click="handleRemoveRow(row)"
      >
        <X :size="14" aria-hidden="true" />
      </button>
    </div>

    <template v-if="addableRows.length">
      <div class="env-group-sep" aria-hidden="true" />
      <div class="env-subhead">
        <span class="env-subhead-title">{{ t('session.panel.availableSubhead') }}</span>
      </div>
      <div
        v-for="row in addableRows"
        :key="row.key"
        class="row is-static"
        :data-addable-env="row.id"
      >
        <Server v-if="row.kind === 'world'" :size="14" class="row-icon" aria-hidden="true" />
        <Laptop v-else :size="14" class="row-icon" aria-hidden="true" />
        <span class="row-main">
          <strong>{{ row.name }}</strong>
          <small>{{ row.subtitle }}</small>
        </span>
        <button
          type="button"
          class="row-action is-add"
          :disabled="busy"
          :aria-label="t('session.panel.mountAria', { name: row.name })"
          @click="handleMountAddable(row)"
        >
          <Plus :size="12" aria-hidden="true" />
          <span>{{ t('session.panel.mount') }}</span>
        </button>
      </div>
    </template>

    <p v-if="mountError" role="alert" class="note is-error">{{ mountError }}</p>
    <p class="note">
      {{
        isNew ? t('session.panel.newSessionMultiMountNote') : t('session.panel.existingSessionNote')
      }}
    </p>
  </div>

  <!-- Capabilities -->
  <div v-else-if="section === 'tools'" class="section-list">
    <template v-for="tool in tools" :key="tool.id">
      <div class="row cap-row" :data-cap="tool.id" @click="toggleTool(tool.id)">
        <component :is="toolIcon(tool.id)" :size="16" class="row-icon" />
        <span class="row-main">
          <span class="cap-title-line">
            <strong>{{ tool.name }}</strong>
            <button
              v-if="tool.description"
              type="button"
              class="cap-info-btn"
              :data-cap-info="tool.id"
              :aria-expanded="openInfoId === tool.id"
              :aria-label="t('session.panel.toolInfoAria', { name: tool.name })"
              :title="tool.description"
              @click.stop="toggleToolInfo(tool.id)"
            >
              <Info :size="13" aria-hidden="true" />
            </button>
          </span>
          <button
            v-if="tool.id === 'image' && draft.tools.includes('image')"
            type="button"
            class="cap-sub-link"
            data-testid="session-image-model-trigger"
            :aria-label="t('session.panel.selectDefaultImageModelAria')"
            @click.stop="emit('open-image-model')"
          >
            <span class="truncate">{{
              t('session.panel.globalDefaultValue', { name: defaultImageModelName })
            }}</span>
            <ChevronRight :size="12" class="shrink-0" aria-hidden="true" />
          </button>
        </span>
        <button
          type="button"
          role="switch"
          class="ui-switch ui-switch--sm"
          :aria-checked="draft.tools.includes(tool.id)"
          :aria-label="tool.name"
          @click.stop="toggleTool(tool.id)"
        />
      </div>
      <Collapse v-if="tool.description" :open="openInfoId === tool.id" lazy>
        <p class="cap-info-note" :data-cap-desc="tool.id">{{ tool.description }}</p>
      </Collapse>
    </template>
  </div>

  <!-- Global default image model (Level 3) -->
  <div
    v-else-if="section === 'imageModel'"
    class="section-list"
    role="menu"
    :aria-label="t('session.panel.pageImageModel')"
    :aria-busy="savingImageModel || undefined"
  >
    <p class="note">{{ t('session.panel.imageModelNote') }}</p>
    <p v-if="imageModelError" role="alert" class="note is-error">{{ imageModelError }}</p>
    <button
      type="button"
      role="menuitemradio"
      class="row"
      data-image-model=""
      :aria-checked="!defaultImageModel"
      :disabled="savingImageModel"
      @click="chooseGlobalImageModel('')"
    >
      <span class="image-auto-avatar" aria-hidden="true">
        <Image :size="13" />
      </span>
      <span class="row-main">
        <strong>{{ t('session.image.auto') }}</strong>
        <small>{{ t('session.panel.autoImageModelDesc') }}</small>
      </span>
      <Check v-if="!defaultImageModel" :size="14" class="row-check" />
    </button>
    <button
      v-for="m in imageModelOptions"
      :key="m.id"
      type="button"
      role="menuitemradio"
      class="row"
      :data-image-model="m.id"
      :aria-checked="defaultImageModel === m.id"
      :disabled="savingImageModel"
      @click="chooseGlobalImageModel(m.id)"
    >
      <ModelAvatar :avatars="[{ id: m.id, type: 'model' }]" size="message" class="shrink-0" />
      <span class="row-main">
        <strong>{{ m.name }}</strong>
        <small v-if="m.problem" class="is-warn">
          <AlertCircle :size="11" class="inline-block shrink-0 align-[-1px]" aria-hidden="true" />
          {{ m.problem }}
        </small>
      </span>
      <Check v-if="defaultImageModel === m.id" :size="14" class="row-check" />
    </button>
    <p v-if="!imageModelOptions.length" class="note">
      {{ t('session.panel.noImageModels') }}
    </p>
  </div>

  <!-- Skills -->
  <div v-else-if="section === 'skills'" class="section-list">
    <p v-if="!skills.length" class="note">{{ t('session.panel.noSkills') }}</p>
    <button
      v-for="skill in skills"
      :key="skill.name"
      type="button"
      role="switch"
      class="row"
      :aria-checked="draft.skills.includes(skill.name)"
      @click="toggleSkill(skill.name)"
    >
      <span class="row-main"
        ><strong>{{ skill.name }}</strong
        ><small>{{ skill.description }}</small></span
      >
      <span class="ui-switch ui-switch--sm" aria-hidden="true" />
    </button>
  </div>

  <!-- Running: the background tasks and sub-agents this branch started -->
  <div v-else-if="section === 'running'" class="section-list">
    <p v-if="!running.length" class="note">{{ t('session.panel.noRunningTasks') }}</p>
    <div v-for="item in running" :key="item.key" class="row is-static" :data-resource="item.key">
      <span class="kind-icon" :class="`kind-${item.kind}`"
        ><component :is="kindIcon[item.kind]" :size="14"
      /></span>
      <span class="row-main"
        ><strong>{{ item.title }}</strong
        ><small>{{ item.stopping ? t('session.panel.stopping') : item.detail }}</small></span
      >
      <button
        v-if="item.sessionId"
        type="button"
        class="row-action"
        :aria-label="t('session.panel.openAria', { title: item.title })"
        @click="emit('open', item)"
      >
        {{ t('session.panel.open') }}
      </button>
      <button
        v-if="item.taskId || item.sessionId"
        type="button"
        class="row-action is-stop"
        :aria-label="t('session.panel.stopAria', { title: item.title })"
        :disabled="item.stopping"
        @click="emit('stop', item)"
      >
        <Loader2 v-if="item.stopping" :size="12" class="animate-spin" /><Square v-else :size="12" />
      </button>
    </div>
    <button
      v-if="ended.length"
      type="button"
      class="expander"
      :aria-expanded="showEnded"
      @click="showEnded = !showEnded"
    >
      {{ t('session.panel.endedCount', { count: ended.length }) }}
      <ChevronDown :size="12" :class="{ 'rotate-180': showEnded }" />
    </button>
    <Collapse :open="showEnded" lazy>
      <div class="section-list">
        <div
          v-for="item in ended"
          :key="item.key"
          class="row is-static is-ended"
          :data-resource="item.key"
        >
          <span class="kind-icon"><component :is="kindIcon[item.kind]" :size="14" /></span>
          <span class="row-main"
            ><strong>{{ item.title }}</strong
            ><small>{{ item.detail }}</small></span
          >
          <button
            v-if="item.sessionId"
            type="button"
            class="row-action"
            :aria-label="t('session.panel.openAria', { title: item.title })"
            @click="emit('open', item)"
          >
            {{ t('session.panel.open') }}
          </button>
        </div>
      </div>
    </Collapse>
  </div>

  <!-- Monitor: the conversation's timed checks, its sub-agents' included -->
  <div v-else-if="section === 'monitor'" class="section-list">
    <p v-if="!monitors.active.length" class="note">{{ t('session.panel.noMonitors') }}</p>
    <div v-for="row in monitors.active" :key="row.id" class="row is-static" :data-monitor="row.id">
      <span class="kind-icon kind-monitor"><Eye :size="14" /></span>
      <span class="row-main"
        ><strong>{{ row.title }}</strong
        ><small>{{ row.schedule }}</small
        ><small :class="{ 'is-error': row.cancelFailed }">{{ row.detail }}</small
        ><small v-if="row.error" class="is-error" :title="row.error">{{ row.error }}</small></span
      >
      <button
        type="button"
        class="row-action is-stop"
        :aria-label="t('session.panel.cancelAria', { title: row.title })"
        :disabled="row.stopping"
        @click="emit('cancel-monitor', row)"
      >
        <Loader2 v-if="row.stopping" :size="12" class="animate-spin" /><Square v-else :size="12" />
      </button>
    </div>
    <button
      v-if="monitors.ended.length"
      type="button"
      class="expander"
      :aria-expanded="showEnded"
      @click="showEnded = !showEnded"
    >
      {{ t('session.panel.endedCount', { count: monitors.ended.length }) }}
      <ChevronDown :size="12" :class="{ 'rotate-180': showEnded }" />
    </button>
    <Collapse :open="showEnded" lazy>
      <div class="section-list">
        <div
          v-for="row in monitors.ended"
          :key="row.id"
          class="row is-static is-ended"
          :data-monitor="row.id"
        >
          <span class="kind-icon"><Eye :size="14" /></span>
          <span class="row-main"
            ><strong>{{ row.title }}</strong
            ><small>{{ row.schedule }}</small
            ><small>{{ row.detail }}</small
            ><small v-if="row.error" class="is-error" :title="row.error">{{
              row.error
            }}</small></span
          >
        </div>
      </div>
    </Collapse>
  </div>

  <SessionFilesSection
    v-else-if="section === 'files'"
    :files="files ?? []"
    :loading="filesLoading"
    :error="filesError"
    @open-file="emit('open-file', $event)"
    @retry="emit('retry-files')"
  />

  <div v-else-if="section === 'usage'" class="usage-box">
    <UsageDetails
      v-if="usage"
      :usage="usage"
      :show-compact="!!conversationId"
      :can-compact="canCompact"
      :compacting="compacting"
      @compact="emit('compact')"
    />
    <p v-else class="note">{{ t('session.panel.noUsage') }}</p>
  </div>
</template>

<style scoped src="./sessionPanelRows.css"></style>
