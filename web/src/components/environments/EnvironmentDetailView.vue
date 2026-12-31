<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from '@/shared/i18n'
import SandboxAccessNotice from '@/components/environments/SandboxAccessNotice.vue'
import PillToggle, { type PillOption } from '@/shared/ui/PillToggle.vue'
import { ChevronLeft, Loader2, Plus, Server } from '@/shared/icons'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import {
  environmentDisplayName,
  environmentTargetId,
  isRunningState,
  useContainerInspectorStore,
  type ContainerDetail,
  type CreateEnvironmentRequest,
  type UpgradeEnvironmentSpecRequest,
} from '@/features/container-inspector'
import { useInspectorMetrics, type PreviewFile } from '@/features/file-preview'
import { useMachineStore } from '@/features/machines/stores/machineStore'
import type { UserMachine } from '@/features/machines/types'
import ComputerDetailSection from './ComputerDetailSection.vue'
import WorkspaceHeaderBar from './WorkspaceHeaderBar.vue'
import EnvironmentFilesTab from './EnvironmentFilesTab.vue'
import EnvironmentTerminalTab from './EnvironmentTerminalTab.vue'
import EnvironmentPreviewsTab from './EnvironmentPreviewsTab.vue'
import EnvironmentModals, { type RenameTarget } from './EnvironmentModals.vue'
import {
  VIRTUAL_EMPTY_ID,
  getAvailableTiers,
  environmentStatus,
  environmentSpecs,
  hasMultipleSpecTiers,
  isEnvMatch,
  nextWorkspacePlaceholder,
} from './envDisplay'
import { useEnvironmentSelection } from './useEnvironmentSelection'

const props = withDefaults(
  defineProps<{
    activeId?: string
    mobile?: boolean
    fullBleed?: boolean
  }>(),
  {
    activeId: '',
    mobile: false,
    fullBleed: false,
  }
)

const emit = defineEmits<{
  back: []
  select: [id: string]
  openConversation: [branchId: string]
}>()

const { t } = useI18n()
const router = useRouter()
const capabilities = useCapabilitiesStore()
const containerStore = useContainerInspectorStore()
const machineStore = useMachineStore()

const filesTab = ref<InstanceType<typeof EnvironmentFilesTab> | null>(null)
defineExpose({ previewOpen: computed(() => filesTab.value?.previewOpen ?? false) })
const plateRef = ref<HTMLElement | null>(null)
const { inspectorWidth, minWidth, maxWidth, isOverlay, layoutAttr, plateStyle, grow, shrink } =
  useInspectorMetrics({ plateRef, mode: 'env' })

type WorkTab = 'files' | 'terminal' | 'previews'
const selection = defineModel<{ id: string; tab: WorkTab } | null>('selection')
const preview = defineModel<PreviewFile | null>('preview')
const nowMs = ref(Date.now())

const renameTarget = ref<RenameTarget | null>(null)
const specTarget = ref<ContainerDetail | null>(null)
const specMode = ref<'spec' | 'startup'>('spec')
const createWorkspaceOpen = ref(false)
const deleteTarget = ref<ContainerDetail | null>(null)
const revokeMachineTarget = ref<UserMachine | null>(null)
const modalSubmitting = ref(false)

let clockTimer: ReturnType<typeof setInterval> | undefined
let releaseContainerView: (() => void) | undefined

onMounted(() => {
  releaseContainerView = containerStore.retainEnvironmentView()
  if (sandboxesEnabled.value) void machineStore.ensureDefaultLoaded()
  clockTimer = setInterval(() => {
    nowMs.value = Date.now()
  }, 30000)
})

onBeforeUnmount(() => {
  releaseContainerView?.()
  releaseContainerView = undefined
  clearInterval(clockTimer)
})

const previewAvailable = computed(() => capabilities.previewMode === 'isolated_proxy')
const { sandboxesEnabled, workspaces, ephemerals, defaultId } = useEnvironmentSelection()
const resolvedId = computed(() => props.activeId || defaultId.value)

type ResolvedTarget =
  | { kind: 'virtual-empty' }
  | { kind: 'computer'; machine: UserMachine; isHost: boolean }
  | { kind: 'workspace'; env: ContainerDetail }
  | { kind: 'ephemeral'; env: ContainerDetail }
  | null

const target = computed<ResolvedTarget>(() => {
  const id = resolvedId.value
  if (!id) return machineStore.sandboxLocked ? { kind: 'virtual-empty' } : null
  if (id === VIRTUAL_EMPTY_ID) return { kind: 'virtual-empty' }
  if (machineStore.host && machineStore.host.id === id) {
    return { kind: 'computer', machine: machineStore.host, isHost: true }
  }
  const machine = machineStore.machines.find((m) => m.id === id)
  if (machine) return { kind: 'computer', machine, isHost: false }
  if (machineStore.sandboxLocked) return { kind: 'virtual-empty' }
  const ws = workspaces.value.find((e) => isEnvMatch(e, id))
  if (ws) return { kind: 'workspace', env: ws }
  const tmp = ephemerals.value.find((e) => isEnvMatch(e, id))
  if (tmp) return { kind: 'ephemeral', env: tmp }
  if (sandboxesEnabled.value && workspaces.value.length === 0) return { kind: 'virtual-empty' }
  return null
})

const workTabs = computed<PillOption[]>(() => {
  const tabs: PillOption[] = [
    { value: 'files', label: t('env.tabFiles') },
    { value: 'terminal', label: t('env.tabTerminal') },
  ]
  if (showPreviews.value) {
    const count = activePreviewCount.value
    tabs.push({
      value: 'previews',
      label: count ? t('env.tabPreviewsCount', { count }) : t('env.tabPreviews'),
    })
  }
  return tabs
})

const activeTab = computed<WorkTab>({
  get: () => {
    const tab = selection.value?.id === resolvedId.value ? selection.value.tab : 'files'
    return tab === 'previews' && !showPreviews.value ? 'files' : tab
  },
  set: (tab) => {
    if (resolvedId.value) selection.value = { id: resolvedId.value, tab }
  },
})

const activeEnv = computed<ContainerDetail | null>(() => {
  const current = target.value
  if (!current || current.kind === 'virtual-empty') return null
  if (current.kind !== 'computer') return current.env
  return containerStore.userMachines.find((item) => item.id === current.machine.id) ?? null
})
const isComputer = computed(() => target.value?.kind === 'computer')
const showPreviews = computed(() => !isComputer.value || !!activeEnv.value?.machine_preview)

const activeEnvKey = computed(() => (activeEnv.value ? environmentTargetId(activeEnv.value) : ''))
const activeEnvBusy = computed(() =>
  activeEnvKey.value ? Boolean(containerStore.busyOps[activeEnvKey.value]) : false
)
const activeEnvError = computed(() =>
  activeEnvKey.value ? containerStore.envErrors[activeEnvKey.value] || '' : ''
)

const activePreviewCount = computed(() => {
  if (!activeEnvKey.value) return 0
  const list = containerStore.previewsByEnv[activeEnvKey.value] ?? []
  return list.filter((p) => Date.parse(p.expires_at) > nowMs.value).length
})

const availableTiers = computed(() => getAvailableTiers(activeEnv.value, capabilities.sandboxTiers))
const showSpecMenuItem = computed(() =>
  hasMultipleSpecTiers(activeEnv.value, capabilities.sandboxTiers, capabilities.sandboxProfiles)
)
const isRunning = computed(() => (activeEnv.value ? isRunningState(activeEnv.value.state) : false))

const status = computed(() =>
  activeEnv.value ? environmentStatus(activeEnv.value, nowMs.value) : null
)

const sourceBranchId = computed(
  () => activeEnv.value?.source_branch_id || activeEnv.value?.tree_id || ''
)

const selectNextAvailable = () => {
  if (defaultId.value) emit('select', defaultId.value)
  else if (props.mobile) emit('back')
}

const handleToggleSleep = async (env: ContainerDetail) => {
  if (isRunningState(env.state)) await containerStore.sleep(env)
  else await containerStore.wake(env)
}

const handleOpenConversation = (branchId: string) => {
  emit('openConversation', branchId)
  void router.push({ name: 'conversation', params: { id: branchId } })
}

const handleConfirmRename = async (item: RenameTarget, name: string) => {
  modalSubmitting.value = true
  try {
    if (item.kind === 'machine') {
      if (await machineStore.rename(item.id, name)) renameTarget.value = null
    } else if (await containerStore.rename(item.id, name)) {
      renameTarget.value = null
    }
  } finally {
    modalSubmitting.value = false
  }
}

const handleConfirmSpec = async (env: ContainerDetail, req: UpgradeEnvironmentSpecRequest) => {
  modalSubmitting.value = true
  try {
    if (await containerStore.upgradeSpec(env, req)) specTarget.value = null
  } finally {
    modalSubmitting.value = false
  }
}

const handleConfirmCreateWorkspace = async (
  req: Omit<CreateEnvironmentRequest, 'trust' | 'persistent'>
) => {
  modalSubmitting.value = true
  try {
    const result = await containerStore.createWorkspace(req)
    if (result.ok) {
      createWorkspaceOpen.value = false
      emit('select', environmentTargetId(result.created))
    } else if (result.code === 'sandbox_locked') {
      createWorkspaceOpen.value = false
      machineStore.sandboxDenied()
    }
  } finally {
    modalSubmitting.value = false
  }
}

const handleConfirmDelete = async (env: ContainerDetail) => {
  modalSubmitting.value = true
  try {
    if (await containerStore.remove(env)) {
      deleteTarget.value = null
      selectNextAvailable()
    }
  } finally {
    modalSubmitting.value = false
  }
}

const handleConfirmRevokeMachine = async (machine: UserMachine) => {
  modalSubmitting.value = true
  try {
    if (await machineStore.revoke(machine.id)) {
      revokeMachineTarget.value = null
      selectNextAvailable()
    }
  } finally {
    modalSubmitting.value = false
  }
}

const openEnvMenuAction = (action: 'rename' | 'spec' | 'startup' | 'create' | 'delete') => {
  const env = activeEnv.value
  if (!env) return
  if (action === 'rename') {
    renameTarget.value = {
      id: environmentTargetId(env),
      name: env.name?.trim() || '',
      kind: 'workspace',
    }
  } else if (action === 'spec') {
    specMode.value = 'spec'
    specTarget.value = env
  } else if (action === 'startup') {
    specMode.value = 'startup'
    specTarget.value = env
  } else if (action === 'create') {
    createWorkspaceOpen.value = true
  } else if (action === 'delete') {
    deleteTarget.value = env
  }
}
</script>

<template>
  <div
    ref="plateRef"
    :style="plateStyle"
    :data-inspector-layout="layoutAttr"
    class="detail-plate relative flex h-full min-h-0 min-w-0 flex-1 flex-col overflow-hidden"
    :class="mobile || fullBleed ? '' : 'workspace-material rounded-2xl'"
    data-testid="environment-detail-view"
  >
    <!-- 0-VM smooth 1-click onboarding empty invite -->
    <div
      v-if="!target || target.kind === 'virtual-empty'"
      class="flex flex-1 flex-col items-center justify-center px-6 py-10"
      :style="
        mobile || fullBleed ? { paddingTop: 'max(2.5rem, env(safe-area-inset-top))' } : undefined
      "
    >
      <div v-if="mobile" class="absolute left-2 top-[max(0.5rem,env(safe-area-inset-top))]">
        <button
          type="button"
          class="grid h-11 w-11 place-items-center rounded-full text-ink-2 hover:bg-fill-1 hover:text-ink"
          :aria-label="t('env.backToListAria')"
          @click="emit('back')"
        >
          <ChevronLeft :size="20" aria-hidden="true" />
        </button>
      </div>
      <div
        class="flex w-full max-w-sm flex-col items-center gap-4 rounded-xl bg-fill-1 px-7 py-8 text-center"
      >
        <div class="grid h-12 w-12 place-items-center rounded-xl bg-accent-fill-1 text-accent-ink">
          <Server :size="22" aria-hidden="true" />
        </div>
        <SandboxAccessNotice v-if="machineStore.sandboxLocked" class="justify-center" />
        <template v-else>
          <h2 class="text-lg font-medium text-ink">{{ t('env.emptyWorkspaceTitle') }}</h2>
          <button
            v-if="sandboxesEnabled"
            type="button"
            class="ms-btn ms-btn-primary ms-btn-lg"
            data-testid="create-first-workspace-btn"
            :disabled="containerStore.creating"
            @click="handleConfirmCreateWorkspace({ confirm_additional_persistent: false })"
          >
            <Loader2
              v-if="containerStore.creating"
              :size="16"
              class="animate-spin"
              aria-hidden="true"
            />
            <Plus v-else :size="16" aria-hidden="true" />
            <span>{{ t('env.createWorkspace') }}</span>
          </button>
          <p v-if="containerStore.globalError" class="text-xs text-danger-ink" role="alert">
            {{ containerStore.globalError }}
          </p>
        </template>
      </div>
    </div>

    <ComputerDetailSection
      v-else-if="target.kind === 'computer'"
      :machine="target.machine"
      :online="activeEnv ? isRunning : target.machine.online"
      :is-host="target.isHost"
      :is-default="machineStore.defaultMachineId === target.machine.id"
      :mobile="mobile"
      :full-bleed="fullBleed"
      :error="machineStore.error || machineStore.defaultError"
      @back="emit('back')"
      @set-default="(id) => machineStore.chooseDefault(id)"
      @rename="
        (m) =>
          (renameTarget = {
            id: m.id,
            name: m.name || m.hostname,
            kind: 'machine',
          })
      "
      @revoke="(m) => (revokeMachineTarget = m)"
    />

    <p v-if="isComputer && !activeEnv" class="m-auto text-sm text-ink-2" role="status">
      {{ containerStore.globalError || t('env.loadingDeviceStatus') }}
    </p>
    <template v-if="activeEnv && status">
      <WorkspaceHeaderBar
        v-if="!isComputer"
        :name="environmentDisplayName(activeEnv)"
        :is-ephemeral="target?.kind === 'ephemeral'"
        :is-running="isRunning"
        :show-default-chip="
          target?.kind === 'workspace' && workspaces.length > 1 && Boolean(activeEnv.is_default)
        "
        :show-spec-item="showSpecMenuItem"
        :lamp-class="status.lamp"
        :status-text="status.text"
        :specs="environmentSpecs(activeEnv)"
        :source-branch-id="sourceBranchId"
        :busy="activeEnvBusy"
        :mobile="mobile"
        :full-bleed="fullBleed"
        @back="emit('back')"
        @toggle-sleep="handleToggleSleep(activeEnv)"
        @open-conversation="handleOpenConversation"
        @menu-action="openEnvMenuAction"
      />

      <p
        v-if="activeEnvError"
        class="mx-4 md:mx-7 mb-2 rounded-lg bg-danger-soft px-3 py-1.5 text-xs text-danger-ink"
        role="alert"
      >
        {{ activeEnvError }}
      </p>

      <div class="shrink-0 px-4 md:px-7 pb-2.5">
        <PillToggle
          class="w-fit max-w-full"
          :aria-label="t('env.viewTabsAria')"
          :model-value="activeTab"
          :options="workTabs"
          @update:model-value="activeTab = $event as WorkTab"
        />
      </div>

      <div class="flex min-h-0 flex-1 flex-col overflow-hidden">
        <p v-if="isComputer && !isRunning" class="m-auto px-4 text-sm text-ink-2" role="status">
          {{ t('env.computerOfflineHint') }}
        </p>
        <EnvironmentFilesTab
          v-if="activeTab === 'files'"
          v-show="!isComputer || isRunning"
          ref="filesTab"
          v-model:preview="preview"
          :env="activeEnv"
          :plate-el="plateRef"
          :inspector-width="inspectorWidth"
          :min-width="minWidth"
          :max-width="maxWidth"
          :is-overlay="isOverlay"
          :mobile="mobile"
          :busy="activeEnvBusy"
          @wake="handleToggleSleep(activeEnv)"
          @grow="grow"
          @shrink="shrink"
        />
        <EnvironmentTerminalTab
          v-else-if="activeTab === 'terminal' && (!isComputer || isRunning)"
          :env="activeEnv"
          :busy="activeEnvBusy"
          @wake="handleToggleSleep(activeEnv)"
          @open-conversation="handleOpenConversation"
        />
        <EnvironmentPreviewsTab
          v-else-if="showPreviews && (!isComputer || isRunning)"
          :key="activeEnvKey"
          :env="activeEnv"
          :preview-available="previewAvailable"
        />
      </div>
    </template>

    <EnvironmentModals
      :rename-target="renameTarget"
      :spec-target="specTarget"
      :spec-mode="specMode"
      :create-workspace-open="createWorkspaceOpen"
      :next-workspace-name="nextWorkspacePlaceholder(workspaces)"
      :delete-target="deleteTarget"
      :revoke-machine-target="revokeMachineTarget"
      :available-tiers="availableTiers"
      :available-profiles="capabilities.sandboxProfiles"
      :submitting="modalSubmitting || containerStore.creating"
      @close-rename="renameTarget = null"
      @confirm-rename="handleConfirmRename"
      @close-spec="specTarget = null"
      @confirm-spec="handleConfirmSpec"
      @close-create-workspace="createWorkspaceOpen = false"
      @confirm-create-workspace="handleConfirmCreateWorkspace"
      @close-delete="deleteTarget = null"
      @confirm-delete="handleConfirmDelete"
      @close-revoke-machine="revokeMachineTarget = null"
      @confirm-revoke-machine="handleConfirmRevokeMachine"
    />
  </div>
</template>
