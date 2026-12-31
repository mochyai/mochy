<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from '@/shared/i18n'
import BaseDialog from '@/shared/ui/BaseDialog.vue'
import {
  environmentDisplayName,
  isPersistentWorkspace,
  type ContainerDetail,
  type CreateEnvironmentRequest,
  type UpgradeEnvironmentSpecRequest,
} from '@/features/container-inspector'
import type { UserMachine } from '@/features/machines/types'
import { formatProfileLabel } from './envDisplay'

export interface RenameTarget {
  id: string
  name: string
  kind: 'workspace' | 'machine'
}

const props = defineProps<{
  renameTarget: RenameTarget | null
  specTarget: ContainerDetail | null
  specMode: 'spec' | 'startup'
  createWorkspaceOpen: boolean
  nextWorkspaceName: string
  deleteTarget: ContainerDetail | null
  revokeMachineTarget: UserMachine | null
  availableTiers: string[]
  availableProfiles: string[]
  submitting: boolean
}>()

const emit = defineEmits<{
  closeRename: []
  confirmRename: [target: RenameTarget, name: string]
  closeSpec: []
  confirmSpec: [env: ContainerDetail, req: UpgradeEnvironmentSpecRequest]
  closeCreateWorkspace: []
  confirmCreateWorkspace: [req: Omit<CreateEnvironmentRequest, 'trust' | 'persistent'>]
  closeDelete: []
  confirmDelete: [env: ContainerDetail]
  closeRevokeMachine: []
  confirmRevokeMachine: [machine: UserMachine]
}>()

const { t } = useI18n()
const showTierPicker = computed(() => props.availableTiers.length > 1)
const showProfilePicker = computed(() => props.availableProfiles.length > 1)

// Rename state
const renameValue = ref('')
watch(
  () => props.renameTarget,
  (target) => {
    renameValue.value = target?.name ?? ''
  }
)

// Spec & startup_cmd state
const specTier = ref('')
const specProfile = ref('')
const startupCmd = ref('')
watch(
  () => [props.specTarget, props.specMode] as const,
  ([target]) => {
    if (!target) return
    specTier.value = target.capability_tier || props.availableTiers[0] || ''
    specProfile.value = target.profile || props.availableProfiles[0] || ''
    startupCmd.value = target.startup_cmd ?? ''
  }
)

// Create extra workspace state
const newWorkspaceName = ref('')
const newWorkspaceTier = ref('')
const newWorkspaceProfile = ref('')
watch(
  () => props.createWorkspaceOpen,
  (open) => {
    if (!open) return
    newWorkspaceName.value = ''
    newWorkspaceTier.value = props.availableTiers[0] || ''
    newWorkspaceProfile.value = props.availableProfiles[0] || ''
  }
)

// Destroy confirmation checkbox (required for persistent workspaces)
const deleteChecked = ref(false)
watch(
  () => props.deleteTarget,
  () => {
    deleteChecked.value = false
  }
)

const deleteRequiresCheck = computed(
  () => !!props.deleteTarget && isPersistentWorkspace(props.deleteTarget)
)

const submitRename = () => {
  if (!props.renameTarget) return
  const trimmed = renameValue.value.trim()
  if (!trimmed) return
  if (trimmed === props.renameTarget.name.trim()) {
    emit('closeRename')
    return
  }
  emit('confirmRename', props.renameTarget, trimmed)
}

const submitSpec = () => {
  if (!props.specTarget) return
  const req: UpgradeEnvironmentSpecRequest = {}
  if (props.specMode === 'spec') {
    if (showTierPicker.value && specTier.value) req.capability_tier = specTier.value
    if (showProfilePicker.value && specProfile.value) req.profile = specProfile.value
  }
  req.startup_cmd = startupCmd.value.trim()
  emit('confirmSpec', props.specTarget, req)
}

const submitCreateWorkspace = () => {
  const req: Omit<CreateEnvironmentRequest, 'trust' | 'persistent'> = {
    confirm_additional_persistent: true,
  }
  if (newWorkspaceName.value.trim()) req.name = newWorkspaceName.value.trim()
  if (showTierPicker.value && newWorkspaceTier.value) req.capability_tier = newWorkspaceTier.value
  if (showProfilePicker.value && newWorkspaceProfile.value) req.profile = newWorkspaceProfile.value
  emit('confirmCreateWorkspace', req)
}
</script>

<template>
  <!-- Rename modal -->
  <BaseDialog :is-open="!!renameTarget" max-width="md:max-w-sm" @close="emit('closeRename')">
    <form
      v-if="renameTarget"
      class="px-5 pt-4 pb-5 space-y-4"
      data-testid="rename-env-modal"
      @submit.prevent="submitRename"
    >
      <h3 class="text-base font-medium text-ink">
        {{ renameTarget.kind === 'machine' ? t('env.modalRenameDevice') : t('env.modalRenameEnv') }}
      </h3>
      <input
        v-model="renameValue"
        type="text"
        maxlength="64"
        :aria-label="t('env.modalNameAria')"
        :placeholder="t('env.modalNamePlaceholder')"
        class="surface-input min-h-11 md:min-h-9 w-full rounded-lg px-3 py-2 text-sm text-ink placeholder:text-ink-3"
      />
      <div class="flex flex-col-reverse gap-2 md:flex-row md:justify-end">
        <button type="button" class="ms-btn ms-btn-quiet" @click="emit('closeRename')">
          {{ t('devices.cancel') }}
        </button>
        <button
          type="submit"
          class="ms-btn ms-btn-primary"
          :disabled="!renameValue.trim() || submitting"
        >
          {{ submitting ? t('env.modalSaving') : t('env.modalSave') }}
        </button>
      </div>
    </form>
  </BaseDialog>

  <!-- Spec / Startup script modal -->
  <BaseDialog :is-open="!!specTarget" max-width="md:max-w-sm" @close="emit('closeSpec')">
    <form
      v-if="specTarget"
      class="px-5 pt-4 pb-5 space-y-4"
      data-testid="env-spec-modal"
      @submit.prevent="submitSpec"
    >
      <h3 class="text-base font-medium text-ink">
        {{ specMode === 'spec' ? t('env.modalSpecTitle') : t('env.modalStartupTitle') }}
      </h3>
      <div class="space-y-3">
        <label v-if="specMode === 'spec' && showTierPicker" class="block space-y-1.5">
          <span class="block text-xs text-ink-2">{{ t('env.modalTierLabel') }}</span>
          <select
            v-model="specTier"
            :aria-label="t('env.modalTierLabel')"
            class="surface-input min-h-11 md:min-h-9 w-full rounded-lg px-3 py-2 text-sm text-ink"
          >
            <option v-for="tier in availableTiers" :key="tier" :value="tier">{{ tier }}</option>
          </select>
        </label>
        <label v-if="specMode === 'spec' && showProfilePicker" class="block space-y-1.5">
          <span class="block text-xs text-ink-2">{{ t('env.modalProfileLabel') }}</span>
          <select
            v-model="specProfile"
            :aria-label="t('env.modalProfileLabel')"
            class="surface-input min-h-11 md:min-h-9 w-full rounded-lg px-3 py-2 text-sm text-ink"
          >
            <option v-for="p in availableProfiles" :key="p" :value="p">
              {{ formatProfileLabel(p) }}
            </option>
          </select>
        </label>
        <label class="block space-y-1.5">
          <span class="block text-xs text-ink-2">{{ t('env.modalStartupCmdLabel') }}</span>
          <textarea
            v-model="startupCmd"
            rows="3"
            :placeholder="t('env.modalStartupCmdPlaceholder')"
            :aria-label="t('env.modalStartupCmdAria')"
            class="surface-input w-full rounded-lg px-3 py-2 font-mono text-xs text-ink placeholder:text-ink-3"
          />
        </label>
      </div>
      <div class="flex flex-col-reverse gap-2 md:flex-row md:justify-end">
        <button type="button" class="ms-btn ms-btn-quiet" @click="emit('closeSpec')">
          {{ t('devices.cancel') }}
        </button>
        <button
          type="submit"
          data-testid="confirm-spec-btn"
          class="ms-btn ms-btn-primary"
          :disabled="submitting"
        >
          {{ submitting ? t('env.modalSaving') : t('env.modalApply') }}
        </button>
      </div>
    </form>
  </BaseDialog>

  <!-- Create additional workspace modal -->
  <BaseDialog
    :is-open="createWorkspaceOpen"
    max-width="md:max-w-sm"
    @close="emit('closeCreateWorkspace')"
  >
    <form
      class="px-5 pt-4 pb-5 space-y-4"
      data-testid="create-workspace-modal"
      @submit.prevent="submitCreateWorkspace"
    >
      <h3 class="text-base font-medium text-ink">{{ t('env.newWorkspace') }}</h3>
      <div class="space-y-3">
        <label class="block space-y-1.5">
          <span class="block text-xs text-ink-2">{{ t('env.modalNameOptional') }}</span>
          <input
            v-model="newWorkspaceName"
            type="text"
            maxlength="64"
            :placeholder="nextWorkspaceName"
            :aria-label="t('env.modalWorkspaceNameAria')"
            class="surface-input min-h-11 md:min-h-9 w-full rounded-lg px-3 py-2 text-sm text-ink placeholder:text-ink-3"
          />
        </label>
        <label v-if="showTierPicker" class="block space-y-1.5">
          <span class="block text-xs text-ink-2">{{ t('env.modalTierLabel') }}</span>
          <select
            v-model="newWorkspaceTier"
            :aria-label="t('env.modalTierLabel')"
            class="surface-input min-h-11 md:min-h-9 w-full rounded-lg px-3 py-2 text-sm text-ink"
          >
            <option v-for="tier in availableTiers" :key="tier" :value="tier">{{ tier }}</option>
          </select>
        </label>
        <label v-if="showProfilePicker" class="block space-y-1.5">
          <span class="block text-xs text-ink-2">{{ t('env.modalProfileLabel') }}</span>
          <select
            v-model="newWorkspaceProfile"
            :aria-label="t('env.modalProfileLabel')"
            class="surface-input min-h-11 md:min-h-9 w-full rounded-lg px-3 py-2 text-sm text-ink"
          >
            <option v-for="p in availableProfiles" :key="p" :value="p">
              {{ formatProfileLabel(p) }}
            </option>
          </select>
        </label>
      </div>
      <div class="flex flex-col-reverse gap-2 md:flex-row md:justify-end">
        <button type="button" class="ms-btn ms-btn-quiet" @click="emit('closeCreateWorkspace')">
          {{ t('devices.cancel') }}
        </button>
        <button
          type="submit"
          data-testid="confirm-create-workspace-btn"
          class="ms-btn ms-btn-primary"
          :disabled="submitting"
        >
          {{ submitting ? t('env.modalCreating') : t('env.createWorkspace') }}
        </button>
      </div>
    </form>
  </BaseDialog>

  <!-- Confirm destroy environment modal -->
  <BaseDialog
    :is-open="!!deleteTarget"
    max-width="md:max-w-sm"
    role="alertdialog"
    @close="emit('closeDelete')"
  >
    <div
      v-if="deleteTarget"
      class="px-5 pt-4 pb-5 space-y-4"
      data-testid="confirm-delete-env-modal"
    >
      <h3 class="text-base font-medium text-ink">
        {{ t('env.modalDestroyTitle', { name: environmentDisplayName(deleteTarget) }) }}
      </h3>
      <p class="text-sm leading-6 text-ink-2">
        {{
          deleteRequiresCheck
            ? t('env.modalDestroyWorkspaceBody')
            : t('env.modalDestroyEphemeralBody')
        }}
      </p>
      <label
        v-if="deleteRequiresCheck"
        class="flex min-h-11 md:min-h-0 cursor-pointer items-center gap-2 text-xs text-ink"
      >
        <input
          v-model="deleteChecked"
          type="checkbox"
          data-testid="confirm-delete-checkbox"
          class="h-4 w-4 rounded border-edge accent-primary"
        />
        <span>{{ t('env.modalDestroyConfirmCheck') }}</span>
      </label>
      <div class="flex flex-col-reverse gap-2 md:flex-row md:justify-end">
        <button type="button" class="ms-btn ms-btn-quiet" @click="emit('closeDelete')">
          {{ t('devices.cancel') }}
        </button>
        <button
          type="button"
          data-testid="confirm-delete-env-btn"
          class="ms-btn ms-btn-danger-solid"
          :disabled="(deleteRequiresCheck && !deleteChecked) || submitting"
          @click="emit('confirmDelete', deleteTarget)"
        >
          {{ submitting ? t('env.modalDestroying') : t('env.modalDestroy') }}
        </button>
      </div>
    </div>
  </BaseDialog>

  <!-- Confirm revoke/disconnect computer modal -->
  <BaseDialog
    :is-open="!!revokeMachineTarget"
    max-width="md:max-w-sm"
    role="alertdialog"
    @close="emit('closeRevokeMachine')"
  >
    <div
      v-if="revokeMachineTarget"
      class="px-5 pt-4 pb-5 space-y-4"
      data-testid="confirm-revoke-machine-modal"
    >
      <h3 class="text-base font-medium text-ink">
        {{
          t('env.modalUnbindTitle', {
            name: revokeMachineTarget.name || revokeMachineTarget.hostname,
          })
        }}
      </h3>
      <p class="text-sm leading-6 text-ink-2">{{ t('env.modalUnbindBody') }}</p>
      <div class="flex flex-col-reverse gap-2 md:flex-row md:justify-end">
        <button type="button" class="ms-btn ms-btn-quiet" @click="emit('closeRevokeMachine')">
          {{ t('devices.cancel') }}
        </button>
        <button
          type="button"
          data-testid="confirm-revoke-machine-btn"
          class="ms-btn ms-btn-danger-solid"
          :disabled="submitting"
          @click="emit('confirmRevokeMachine', revokeMachineTarget)"
        >
          {{ submitting ? t('env.modalUnbinding') : t('env.modalUnbindConfirm') }}
        </button>
      </div>
    </div>
  </BaseDialog>
</template>
