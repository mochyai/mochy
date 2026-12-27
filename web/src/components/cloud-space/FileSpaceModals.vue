<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { Loader2 } from '@/shared/icons'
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
      return `该目录内有 ${impact.affected_files} 个文件被历史会话引用（共 ${impact.total_refs} 处引用），删除后这些对话将无法再查看，仍要删除？`
    }
    return `有 ${impact.session_count} 个会话引用了此文件，删除后这些对话将无法再查看，仍要删除？`
  }
  return target.is_dir ? '将删除该文件夹及其中的全部内容，无法恢复。' : '删除后无法恢复。'
})
</script>

<template>
  <BaseDialog :is-open="newFolderOpen" max-width="md:max-w-sm" @close="emit('closeNewFolder')">
    <form class="space-y-4 px-5 pt-4 pb-5" @submit.prevent="submitNewFolder">
      <h3 class="text-base font-medium text-ink">新建文件夹</h3>
      <input
        ref="folderInput"
        v-model="folderName"
        type="text"
        maxlength="128"
        placeholder="输入文件夹名称"
        aria-label="文件夹名称"
        class="surface-input min-h-11 md:min-h-9 w-full rounded-lg px-3 py-2 text-sm text-ink placeholder:text-ink-3"
      />
      <div class="flex flex-col-reverse gap-2 md:flex-row md:justify-end">
        <button type="button" class="ms-btn ms-btn-quiet" @click="emit('closeNewFolder')">
          取消
        </button>
        <button
          type="submit"
          class="ms-btn ms-btn-primary"
          :disabled="!folderName.trim() || creatingFolder"
        >
          {{ creatingFolder ? '创建中…' : '创建' }}
        </button>
      </div>
    </form>
  </BaseDialog>

  <BaseDialog :is-open="!!moveTarget" max-width="md:max-w-sm" @close="!moving && emit('closeMove')">
    <form v-if="moveTarget" class="space-y-4 px-5 pt-4 pb-5" @submit.prevent="submitMove">
      <h3 class="text-base font-medium text-ink">
        {{ moveMode === 'rename' ? '重命名' : '移动到' }}「{{ moveTarget.name }}」
      </h3>
      <div class="space-y-2">
        <input
          ref="moveInput"
          v-model="moveValue"
          type="text"
          maxlength="256"
          :placeholder="
            moveMode === 'rename' ? '输入新名称' : '输入目标路径，如 Documents/report.md'
          "
          :aria-label="moveMode === 'rename' ? '新名称' : '目标路径'"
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
          取消
        </button>
        <button
          type="submit"
          data-testid="file-move-confirm"
          class="ms-btn ms-btn-primary"
          :disabled="!canSubmitMove"
        >
          <Loader2 v-if="moving" :size="14" class="animate-spin" aria-hidden="true" />
          <span>{{ moveMode === 'rename' ? '保存' : '移动' }}</span>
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
        {{ deleteTarget.is_dir ? '删除文件夹' : '删除文件' }}「{{ deleteTarget.name }}」？
      </h3>
      <div v-if="impactLoading" class="flex items-center gap-2 text-xs text-ink-3" role="status">
        <Loader2 :size="14" class="animate-spin" aria-hidden="true" />
        <span>正在检查会话引用…</span>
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
          共 {{ deleteImpact.total_refs }} 处引用。
        </p>
        <p
          v-if="deleteImpact && deleteImpact.sibling_copies > 0"
          data-testid="file-delete-sibling-note"
          class="rounded-md bg-fill-1 px-2.5 py-1.5 text-xs text-ink-2"
        >
          另有 {{ deleteImpact.sibling_copies }} 份副本使用相同内容，删除此项不会影响其他副本。
        </p>
        <p
          v-if="impactDrifted"
          data-testid="file-delete-drifted"
          role="status"
          class="rounded-md bg-warn-soft px-2.5 py-1.5 text-xs text-warn-ink"
        >
          引用状态已更新，请核对上方提示后重新确认删除。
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
          取消
        </button>
        <button
          type="button"
          data-testid="file-delete-confirm"
          class="ms-btn ms-btn-danger-solid"
          :disabled="deleting || impactLoading"
          @click="emit('confirmDelete', deleteTarget)"
        >
          <Loader2 v-if="deleting" :size="14" class="animate-spin" aria-hidden="true" />
          <span>{{ deleteImpact && deleteImpact.total_refs > 0 ? '仍要删除' : '删除' }}</span>
        </button>
      </div>
    </div>
  </BaseDialog>
</template>
