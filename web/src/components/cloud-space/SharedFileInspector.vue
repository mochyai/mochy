<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { storeToRefs } from 'pinia'
import { Check, Copy, Download, TextWrap } from '@/shared/icons'
import { FileInspectorSheet, useInspectorPreviewStore } from '@/features/file-preview'
import BaseDialog from '@/shared/ui/BaseDialog.vue'
import FilePreviewEditActions from './FilePreviewEditActions.vue'
import FilePreviewBody from './FilePreviewBody.vue'

const props = defineProps<{
  open: boolean
  variant: 'files' | 'env'
  historyKey: 'workspace-files' | 'workspace-env'
  revealTarget: HTMLElement | null
  inspectorWidth: number
  minWidth: number
  maxWidth: number
  isOverlay: boolean
  mobile?: boolean
  pathFormatter?: (path: string) => string
}>()

const emit = defineEmits<{
  close: []
  closed: []
  grow: []
  shrink: []
  saved: []
}>()

const filePreview = useInspectorPreviewStore()
const {
  currentFile,
  text: previewText,
  wrapText,
  canEdit,
  isEditing,
  isSaving,
  markdownEditTab,
  discardConfirmOpen,
} = storeToRefs(filePreview)

const handleSaveEdit = async () => {
  const ok = await filePreview.saveEdit()
  if (ok) emit('saved')
}

const contentCopied = ref(false)
let copyTimer: ReturnType<typeof setTimeout> | undefined

const formatSize = (bytes: number): string => {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}

const title = computed(() => currentFile.value?.name ?? '')
const subtitle = computed(() => {
  const f = currentFile.value
  if (!f) return ''
  const kindLabel =
    f.previewKind === 'image' ? '图片' : f.previewKind === 'markdown' ? 'Markdown' : '文件'
  if (Number.isFinite(f.size) && f.size >= 0) {
    return `${kindLabel} · ${formatSize(f.size)}`
  }
  return kindLabel
})
const filePath = computed(() => {
  const raw = currentFile.value?.path ?? ''
  if (!raw) return ''
  return props.pathFormatter ? props.pathFormatter(raw) : raw
})
const contentKey = computed(() => {
  const f = currentFile.value
  if (!f) return ''
  return f.containerId ? `${f.containerId}:${f.path}` : f.id
})
const isText = computed(() => currentFile.value?.previewKind === 'text')

const copyText = async (value: string) => {
  try {
    await navigator.clipboard.writeText(value)
    clearTimeout(copyTimer)
    contentCopied.value = true
    copyTimer = setTimeout(() => {
      contentCopied.value = false
    }, 1800)
  } catch {
    // Clipboard access may be restricted.
  }
}

onBeforeUnmount(() => clearTimeout(copyTimer))
</script>

<template>
  <FileInspectorSheet
    :open="open"
    :title="title"
    :subtitle="subtitle"
    :file-path="filePath"
    :content-key="contentKey"
    :variant="variant"
    :history-key="historyKey"
    :reveal-target="revealTarget"
    :inspector-width="inspectorWidth"
    :min-width="minWidth"
    :max-width="maxWidth"
    :is-overlay="isOverlay"
    :mobile="mobile"
    :scrollable="false"
    @close="filePreview.guardUnsaved(() => emit('close'))"
    @closed="emit('closed')"
    @copy-path="(p: string) => copyText(p)"
    @grow="emit('grow')"
    @shrink="emit('shrink')"
  >
    <template #actions>
      <slot v-if="!isEditing" name="extra-actions" />
      <FilePreviewEditActions
        v-model:tab="markdownEditTab"
        :can-edit="canEdit"
        :is-editing="isEditing"
        :is-saving="isSaving"
        :is-markdown="currentFile?.previewKind === 'markdown'"
        test-id-prefix="inspector"
        compact-icon-button
        @start="filePreview.startEdit"
        @cancel="filePreview.cancelEdit"
        @save="handleSaveEdit"
      />
      <template v-if="!isEditing">
        <button
          v-if="isText"
          type="button"
          class="grid h-11 w-11 md:h-7 md:w-7 shrink-0 place-items-center rounded-md text-ink-2 hover:bg-fill-1 hover:text-ink"
          :class="wrapText ? 'bg-fill-2 text-ink' : ''"
          :aria-pressed="wrapText"
          :title="wrapText ? '取消自动换行' : '开启自动换行'"
          aria-label="自动换行"
          @click="wrapText = !wrapText"
        >
          <TextWrap :size="14" aria-hidden="true" />
        </button>
        <button
          type="button"
          class="grid h-11 w-11 md:h-7 md:w-7 shrink-0 place-items-center rounded-md text-ink-2 hover:bg-fill-1 hover:text-ink"
          :title="contentCopied ? '已复制' : '复制'"
          aria-label="复制"
          @click="copyText(previewText || filePath)"
        >
          <Check v-if="contentCopied" :size="14" class="text-ok-ink" aria-hidden="true" />
          <Copy v-else :size="14" aria-hidden="true" />
        </button>
        <button
          type="button"
          class="grid h-11 w-11 md:h-7 md:w-7 shrink-0 place-items-center rounded-md text-ink-2 hover:bg-fill-1 hover:text-ink"
          title="下载文件"
          aria-label="下载文件"
          @click="filePreview.download()"
        >
          <Download :size="14" aria-hidden="true" />
        </button>
      </template>
    </template>

    <div class="flex min-h-0 flex-1 flex-col overflow-hidden">
      <FilePreviewBody :store="filePreview" @save="handleSaveEdit" />
      <slot name="below-body" />
    </div>
  </FileInspectorSheet>

  <BaseDialog
    :is-open="discardConfirmOpen"
    max-width="md:max-w-sm"
    role="alertdialog"
    @close="filePreview.cancelDiscard()"
  >
    <div class="space-y-4 px-5 pt-4 pb-5" data-testid="preview-discard-dialog">
      <h3 class="text-base font-medium text-ink">放弃未保存的修改？</h3>
      <p class="text-sm leading-6 text-ink-2">当前文件有未保存的编辑内容，切换或关闭后将丢失。</p>
      <div class="flex flex-col-reverse gap-2 md:flex-row md:justify-end">
        <button
          type="button"
          data-testid="preview-discard-cancel"
          class="ms-btn ms-btn-quiet"
          @click="filePreview.cancelDiscard()"
        >
          继续编辑
        </button>
        <button
          type="button"
          data-testid="preview-discard-confirm"
          class="ms-btn ms-btn-danger-solid"
          @click="filePreview.confirmDiscard()"
        >
          放弃修改
        </button>
      </div>
    </div>
  </BaseDialog>
</template>
