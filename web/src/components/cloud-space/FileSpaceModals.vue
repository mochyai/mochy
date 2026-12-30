<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { Loader2 } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import BaseDialog from '@/shared/ui/BaseDialog.vue'
import type { CloudFile, DeleteImpact } from '@/features/cloud-space'

const QUICK_DIRS = ['Documents', 'Pictures', 'Projects', 'Downloads'] as const

const props = defineProps<{
  newFolderOpen: boolean
  creatingFolder: boolean
  moveTarget: CloudFile | null
  moveMode: 'rename' | 'move'
  moving: boolean
  moveError?: string
  deleteTarget: CloudFile | null
  deleting: boolean
  deleteImpact: DeleteImpact | null
  impactLoading: boolean
  impactError?: string
  impactDrifted?: boolean
}>()

const emit = defineEmits<{
  closeNewFolder: []
  confirmNewFolder: [name: string]
  closeMove: []
  confirmMove: [payload: { entry: CloudFile; destPath: string }]
  closeDelete: []
  confirmDelete: [entry: CloudFile]
}>()

const { t } = useI18n()
const folderName = ref('')
const folderInput = ref<HTMLInputElement | null>(null)
const moveValue = ref('')
const moveInput = ref<HTMLInputElement | null>(null)

const cleanPath = (raw: string) => raw.replace(/^\/+|\/+$/g, '')
const parentOf = (raw: string) => {
  const clean = cleanPath(raw)
  const cut = clean.lastIndexOf('/')
  return cut >= 0 ? clean.slice(0, cut) : ''
}

watch(
  () => props.newFolderOpen,
  (open) => {
    if (!open) return
    folderName.value = ''
    void nextTick(() => folderInput.value?.focus())
  }
)

watch(
  () => [props.moveTarget, props.moveMode] as const,
  ([target, mode]) => {
    if (!target) return
    moveValue.value = mode === 'rename' ? target.name : cleanPath(target.path)
    void nextTick(() => {
      moveInput.value?.focus()
      moveInput.value?.select()
    })
  }
)

const resolvedMoveDest = computed(() => {
  const target = props.moveTarget
  const trimmed = cleanPath(moveValue.value.trim())
  if (!target || !trimmed) return ''
  if (props.moveMode === 'rename') {
    if (trimmed.includes('/')) return ''
    const parent = parentOf(target.path)
    return parent ? `${parent}/${trimmed}` : trimmed
  }
  return trimmed
})

const canSubmitMove = computed(() => {
  const target = props.moveTarget
  if (!target || props.moving) return false
  const dest = resolvedMoveDest.value
  return Boolean(dest && dest !== cleanPath(target.path))
})

const applyQuickDir = (dir: string) => {
  if (!props.moveTarget) return
  moveValue.value = `${dir}/${props.moveTarget.name}`
  void nextTick(() => moveInput.value?.focus())
}

const submitNewFolder = () => {
  const trimmed = folderName.value.trim()
  if (!trimmed) return
  emit('confirmNewFolder', trimmed)
}

const submitMove = () => {
  if (!props.moveTarget || !canSubmitMove.value) return
  emit('confirmMove', { entry: props.moveTarget, destPath: resolvedMoveDest.value })
}

const deleteDescription = computed(() => {
  const target = props.deleteTarget
  if (!target) return ''
  const impact = props.deleteImpact
  if (impact && impact.total_refs > 0) {
    if (target.is_dir) {
      return t('files.deleteDirRefsBody', {
        files: impact.affected_files,
        refs: impact.total_refs,
      })
    }
    return t('files.deleteFileRefsBody', { sessions: impact.session_count })
  }
  return target.is_dir ? t('files.deleteDirEmptyBody') : t('files.deleteFileBody')
})
</script>

<template>
  <BaseDialog :is-open="newFolderOpen" max-width="md:max-w-sm" @close="emit('closeNewFolder')">
    <form class="space-y-4 px-5 pt-4 pb-5" @submit.prevent="submitNewFolder">
      <h3 class="text-base font-medium text-ink">{{ t('files.newFolder') }}</h3>
      <input
        ref="folderInput"
        v-model="folderName"
        type="text"
        maxlength="128"
        :placeholder="t('files.folderNamePlaceholder')"
        :aria-label="t('files.folderNameAria')"
        class="surface-input min-h-11 md:min-h-9 w-full rounded-lg px-3 py-2 text-sm text-ink placeholder:text-ink-3"
      />
      <div class="flex flex-col-reverse gap-2 md:flex-row md:justify-end">
        <button type="button" class="ms-btn ms-btn-quiet" @click="emit('closeNewFolder')">
          {{ t('devices.cancel') }}
        </button>
        <button
          type="submit"
          class="ms-btn ms-btn-primary"
          :disabled="!folderName.trim() || creatingFolder"
        >
          {{ creatingFolder ? t('env.modalCreating') : t('files.create') }}
        </button>
      </div>
    </form>
  </BaseDialog>

  <BaseDialog :is-open="!!moveTarget" max-width="md:max-w-sm" @close="!moving && emit('closeMove')">
    <form v-if="moveTarget" class="space-y-4 px-5 pt-4 pb-5" @submit.prevent="submitMove">
      <h3 class="text-base font-medium text-ink">
        {{
          moveMode === 'rename'
            ? t('files.renameTitle', { name: moveTarget.name })
            : t('files.moveTitle', { name: moveTarget.name })
        }}
      </h3>
      <div class="space-y-2">
        <input
          ref="moveInput"
          v-model="moveValue"
          type="text"
          maxlength="256"
          :placeholder="
            moveMode === 'rename' ? t('env.modalNamePlaceholder') : t('files.destPathPlaceholder')
          "
          :aria-label="moveMode === 'rename' ? t('files.newNameAria') : t('files.destPathAria')"
          data-testid="file-move-input"
          class="surface-input min-h-11 md:min-h-9 w-full rounded-lg px-3 py-2 text-sm text-ink placeholder:text-ink-3"
        />
        <div v-if="moveMode === 'move'" class="flex flex-wrap gap-1.5">
          <button
            v-for="dir in QUICK_DIRS"
            :key="dir"
            type="button"
            class="rounded-md bg-fill-1 px-2 py-1 text-meta text-ink-2 hover:bg-fill-2 hover:text-ink"
            @click="applyQuickDir(dir)"
          >
            {{ dir }}/
          </button>
        </div>
        <p v-if="moveError" role="alert" class="text-xs text-danger-ink">{{ moveError }}</p>
      </div>
      <div class="flex flex-col-reverse gap-2 md:flex-row md:justify-end">
        <button
          type="button"
          class="ms-btn ms-btn-quiet"
          :disabled="moving"
          @click="emit('closeMove')"
        >
          {{ t('devices.cancel') }}
        </button>
        <button
          type="submit"
          data-testid="file-move-confirm"
          class="ms-btn ms-btn-primary"
          :disabled="!canSubmitMove"
        >
          <Loader2 v-if="moving" :size="14" class="animate-spin" aria-hidden="true" />
          <span>{{ moveMode === 'rename' ? t('env.modalSave') : t('files.moveAction') }}</span>
        </button>
      </div>
    </form>
  </BaseDialog>

  <BaseDialog
    :is-open="!!deleteTarget"
    max-width="md:max-w-sm"
    role="alertdialog"
    @close="!deleting && emit('closeDelete')"
  >
    <div v-if="deleteTarget" class="space-y-4 px-5 pt-4 pb-5" data-testid="file-delete-dialog">
      <h3 class="text-base font-medium text-ink">
        {{
          deleteTarget.is_dir
            ? t('files.deleteFolderTitle', { name: deleteTarget.name })
            : t('files.deleteFileTitle', { name: deleteTarget.name })
        }}
      </h3>
      <div v-if="impactLoading" class="flex items-center gap-2 text-xs text-ink-3" role="status">
        <Loader2 :size="14" class="animate-spin" aria-hidden="true" />
        <span>{{ t('files.checkingRefs') }}</span>
      </div>
      <div v-else class="space-y-2">
        <p data-testid="file-delete-impact-copy" class="text-sm leading-6 text-ink-2">
          {{ deleteDescription }}
        </p>
        <p
          v-if="
            deleteImpact &&
            !deleteTarget.is_dir &&
            deleteImpact.total_refs > deleteImpact.session_count
          "
          class="text-xs text-ink-3"
        >
          {{ t('files.totalRefsNote', { count: deleteImpact.total_refs }) }}
        </p>
        <p
          v-if="deleteImpact && deleteImpact.sibling_copies > 0"
          data-testid="file-delete-sibling-note"
          class="rounded-md bg-fill-1 px-2.5 py-1.5 text-xs text-ink-2"
        >
          {{
            deleteImpact.sibling_copies === 1
              ? t('files.siblingCopyOne')
              : t('files.siblingCopiesNote', { count: deleteImpact.sibling_copies })
          }}
        </p>
        <p
          v-if="impactDrifted"
          data-testid="file-delete-drifted"
          role="status"
          class="rounded-md bg-warn-soft px-2.5 py-1.5 text-xs text-warn-ink"
        >
          {{ t('files.refsDriftedNote') }}
        </p>
        <p v-if="impactError" role="alert" class="text-xs text-danger-ink">{{ impactError }}</p>
      </div>
      <div class="flex flex-col-reverse gap-2 md:flex-row md:justify-end">
        <button
          type="button"
          class="ms-btn ms-btn-quiet"
          :disabled="deleting"
          @click="emit('closeDelete')"
        >
          {{ t('devices.cancel') }}
        </button>
        <button
          type="button"
          data-testid="file-delete-confirm"
          class="ms-btn ms-btn-danger-solid"
          :disabled="deleting || impactLoading"
          @click="emit('confirmDelete', deleteTarget)"
        >
          <Loader2 v-if="deleting" :size="14" class="animate-spin" aria-hidden="true" />
          <span>{{
            deleteImpact && deleteImpact.total_refs > 0
              ? t('files.deleteAnyway')
              : t('files.delete')
          }}</span>
        </button>
      </div>
    </div>
  </BaseDialog>
</template>
