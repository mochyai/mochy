<script setup lang="ts">
import { computed, nextTick, onScopeDispose, ref, watch } from 'vue'
import { storeToRefs } from 'pinia'
import { Check, Copy, Download, TextWrap, X } from '@/shared/icons'
import { formatSpaceUri } from '@/shared/uri/resourceUri'
import { useFilePreviewStore } from '@/features/file-preview'
import BaseDialog from '@/shared/ui/BaseDialog.vue'
import FilePreviewBody from '@/components/cloud-space/FilePreviewBody.vue'
import FilePreviewEditActions from '@/components/cloud-space/FilePreviewEditActions.vue'

const props = withDefaults(
  defineProps<{
    closing?: boolean
    hosted?: boolean
  }>(),
  {
    closing: false,
    hosted: false,
  }
)

const emit = defineEmits<{
  close: []
  saved: []
  openIn: [target: { source: 'cloud-space' | 'container'; path: string; containerId?: string }]
}>()

const store = useFilePreviewStore()
const {
  currentFile,
  text,
  encoding,
  wrapText,
  canEdit,
  isEditing,
  isSaving,
  markdownEditTab,
  discardConfirmOpen,
} = storeToRefs(store)

const handleSaveEdit = async () => {
  const ok = await store.saveEdit()
  if (ok) emit('saved')
}
const downloadError = ref('')
const copiedContent = ref(false)
const copiedPath = ref(false)
const swapping = ref(false)

let swapTimer: ReturnType<typeof setTimeout> | undefined
let copyContentTimer: ReturnType<typeof setTimeout> | undefined
let copyPathTimer: ReturnType<typeof setTimeout> | undefined

const formatSize = (bytes: number): string => {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}

const formattedSize = computed(() => {
  const size = currentFile.value?.size
  return typeof size === 'number' && Number.isFinite(size) && size >= 0 ? formatSize(size) : ''
})

const sourceLabel = computed(() => {
  if (currentFile.value?.source === 'cloud-space') return '文件空间'
  if (currentFile.value?.source === 'attachment') return '会话附件'
  return '工作区'
})

const displayPath = computed(() => {
  const file = currentFile.value
  if (!file?.path) return ''
  if (file.source === 'cloud-space') {
    return formatSpaceUri(file.path)
  }
  return file.path
})

const openInLabel = computed(() => {
  const file = currentFile.value
  if (!file) return ''
  if (file.source === 'cloud-space') return '在文件空间中打开'
  if (file.source === 'container' && file.containerId) return '在环境中打开'
  return ''
})

const canCopyText = computed(
  () =>
    !!text.value &&
    (currentFile.value?.previewKind === 'text' || currentFile.value?.previewKind === 'markdown')
)

watch(
  () =>
    currentFile.value
      ? `${currentFile.value.source}:${currentFile.value.id}:${currentFile.value.path}`
      : '',
  (nextKey, prevKey) => {
    downloadError.value = ''
    if (!nextKey || !prevKey || nextKey === prevKey) return
    if (
      typeof window !== 'undefined' &&
      typeof window.matchMedia === 'function' &&
      window.matchMedia('(prefers-reduced-motion: reduce)').matches
    ) {
      return
    }
    swapping.value = false
    if (swapTimer !== undefined) clearTimeout(swapTimer)
    void nextTick(() => {
      swapping.value = true
      swapTimer = setTimeout(() => {
        swapping.value = false
        swapTimer = undefined
      }, 180)
    })
  }
)

const handleDownload = async () => {
  downloadError.value = ''
  try {
    await store.download()
  } catch (error) {
    downloadError.value = error instanceof Error ? error.message : '下载失败'
  }
}

const handleCopyContent = async () => {
  if (!text.value) return
  try {
    await navigator.clipboard?.writeText(text.value)
    copiedContent.value = true
    if (copyContentTimer !== undefined) clearTimeout(copyContentTimer)
    copyContentTimer = setTimeout(() => {
      copiedContent.value = false
      copyContentTimer = undefined
    }, 1500)
  } catch {
    // Clipboard may be unavailable in restricted contexts.
  }
}

const handleCopyPath = async () => {
  if (!displayPath.value) return
  try {
    await navigator.clipboard?.writeText(displayPath.value)
    copiedPath.value = true
    if (copyPathTimer !== undefined) clearTimeout(copyPathTimer)
    copyPathTimer = setTimeout(() => {
      copiedPath.value = false
      copyPathTimer = undefined
    }, 1500)
  } catch {
    // Clipboard may be unavailable in restricted contexts.
  }
}

const handleOpenIn = () => {
  const file = currentFile.value
  if (!file || file.source === 'attachment') return
  const target = {
    source: file.source,
    path: file.path,
    containerId: file.containerId,
  }
  store.guardUnsaved(() => {
    emit('openIn', target)
  })
}

onScopeDispose(() => {
  if (swapTimer !== undefined) clearTimeout(swapTimer)
  if (copyContentTimer !== undefined) clearTimeout(copyContentTimer)
  if (copyPathTimer !== undefined) clearTimeout(copyPathTimer)
})
</script>

<template>
  <aside
    v-if="currentFile"
    class="file-preview-pane flex h-full min-h-0 flex-col overflow-hidden text-ink"
    :class="[
      props.hosted
        ? 'file-preview-pane--hosted'
        : 'border border-transparent workspace-material workspace-material-mobile-flat',
      { 'is-closing': closing, 'is-swapping': swapping },
    ]"
    :aria-hidden="closing || undefined"
    :inert="closing"
    aria-label="文件预览"
  >
    <header class="file-preview-head flex h-12 shrink-0 items-center gap-2 pl-4 pr-2">
      <div class="file-preview-title-wrap min-w-0 flex-1">
        <h2 class="truncate text-sm font-medium text-ink" :title="currentFile.name">
          {{ currentFile.name }}
        </h2>
        <p class="truncate text-meta text-ink-3" :title="displayPath || currentFile.path">
          {{ sourceLabel }}<template v-if="formattedSize"> · {{ formattedSize }}</template
          ><template v-if="currentFile.previewKind === 'text' && encoding">
            · {{ encoding.toUpperCase() }}</template
          >
        </p>
      </div>
      <div class="flex shrink-0 items-center gap-1">
        <FilePreviewEditActions
          v-model:tab="markdownEditTab"
          :can-edit="canEdit"
          :is-editing="isEditing"
          :is-saving="isSaving"
          :is-markdown="currentFile.previewKind === 'markdown'"
          @start="store.startEdit"
          @cancel="store.cancelEdit"
          @save="handleSaveEdit"
        />
        <template v-if="!isEditing">
          <button
            v-if="currentFile.previewKind === 'text'"
            class="inspector-action-btn"
            :class="{ 'is-active-action': wrapText }"
            type="button"
            title="自动换行"
            aria-label="自动换行"
            :aria-pressed="wrapText"
            @click="wrapText = !wrapText"
          >
            <TextWrap class="h-4 w-4" />
          </button>
          <button
            v-if="canCopyText"
            class="inspector-action-btn"
            type="button"
            :title="copiedContent ? '已复制' : '复制内容'"
            aria-label="复制内容"
            @click="handleCopyContent"
          >
            <Check v-if="copiedContent" class="h-4 w-4 text-ok-ink" />
            <Copy v-else class="h-4 w-4" />
          </button>
          <button
            class="inspector-action-btn"
            type="button"
            title="下载"
            aria-label="下载文件"
            @click="handleDownload"
          >
            <Download class="h-4 w-4" />
          </button>
        </template>
        <button
          class="inspector-action-btn"
          type="button"
          title="关闭预览"
          aria-label="关闭预览"
          @click="store.guardUnsaved(() => emit('close'))"
        >
          <X class="h-4 w-4" />
        </button>
      </div>
    </header>

    <p v-if="downloadError" class="bg-danger-soft px-4 py-2 text-xs text-danger-ink" role="alert">
      {{ downloadError }}
    </p>

    <FilePreviewBody :store="store" @save="handleSaveEdit" />

    <footer
      v-if="displayPath || (openInLabel && props.hosted)"
      class="file-preview-foot flex shrink-0 items-center justify-between gap-3 px-4 pt-1 pb-2 text-meta text-ink-3"
    >
      <button
        v-if="displayPath"
        type="button"
        class="flex min-w-0 flex-1 items-center gap-1 text-left font-mono text-meta text-ink-3 transition-colors hover:text-ink"
        :title="`点击复制路径：${displayPath}`"
        :aria-label="`复制路径 ${displayPath}`"
        @click="handleCopyPath"
      >
        <Check v-if="copiedPath" class="h-3 w-3 shrink-0 text-ok-ink" />
        <span class="truncate">{{ copiedPath ? '已复制路径' : displayPath }}</span>
      </button>
      <span v-else class="flex-1" />

      <div v-if="openInLabel && props.hosted" class="flex shrink-0 items-center gap-2">
        <button
          type="button"
          class="whitespace-nowrap text-meta text-accent-ink hover:underline"
          @click="handleOpenIn"
        >
          {{ openInLabel }}
        </button>
      </div>
    </footer>

    <BaseDialog
      :is-open="discardConfirmOpen"
      max-width="md:max-w-sm"
      role="alertdialog"
      @close="store.cancelDiscard()"
    >
      <div class="space-y-4 px-5 pt-4 pb-5" data-testid="preview-discard-dialog">
        <h3 class="text-base font-medium text-ink">放弃未保存的修改？</h3>
        <p class="text-sm leading-6 text-ink-2">当前文件有未保存的编辑内容，切换或关闭后将丢失。</p>
        <div class="flex flex-col-reverse gap-2 md:flex-row md:justify-end">
          <button
            type="button"
            data-testid="preview-discard-cancel"
            class="ms-btn ms-btn-quiet"
            @click="store.cancelDiscard()"
          >
            继续编辑
          </button>
          <button
            type="button"
            data-testid="preview-discard-confirm"
            class="ms-btn ms-btn-danger-solid"
            @click="store.confirmDiscard()"
          >
            放弃修改
          </button>
        </div>
      </div>
    </BaseDialog>
  </aside>
</template>

<style scoped>
.file-preview-pane:not(.file-preview-pane--hosted) {
  position: fixed;
  inset: 0;
  z-index: 90;
  padding-top: env(safe-area-inset-top);
}

.file-preview-pane--hosted {
  position: static;
  width: 100%;
  height: 100%;
  background: transparent;
}

@media (min-width: 768px) {
  .file-preview-pane:not(.file-preview-pane--hosted) {
    padding-top: 0;
    position: absolute;
    inset: var(--shell-edge) var(--shell-edge) var(--shell-edge) auto;
    z-index: 40;
    height: auto;
    width: var(--inspector-width, var(--file-preview-width, 420px));
    border-radius: var(--radius-2xl);
    opacity: var(--workspace-reveal, 1);
    transform: translateX(calc((1 - var(--workspace-reveal, 1)) * (100% + var(--shell-edge))));
  }

  .file-preview-pane.is-closing {
    pointer-events: none;
  }
}

.file-preview-head {
  position: relative;
}

.file-preview-head::after {
  content: '';
  position: absolute;
  left: 18px;
  right: 18px;
  bottom: 0;
  height: 1px;
  pointer-events: none;
  background: linear-gradient(
    90deg,
    transparent 0%,
    var(--line) 10%,
    var(--line) 90%,
    transparent 100%
  );
}

.inspector-action-btn {
  display: grid;
  place-items: center;
  width: 32px;
  height: 32px;
  border-radius: var(--radius-md);
  color: var(--ink-2);
  flex-shrink: 0;
  transition:
    background-color 140ms var(--motion-fade),
    color 140ms var(--motion-fade);
}

.inspector-action-btn:hover {
  background: var(--fill-1);
  color: var(--ink);
}

.inspector-action-btn.is-active-action {
  background: var(--accent-fill-1);
  color: var(--accent-ink);
}

@media (max-width: 767.98px) {
  .inspector-action-btn {
    width: 44px;
    height: 44px;
    border-radius: 9999px;
  }
}

.file-preview-pane.is-swapping :deep(.file-preview-body),
.file-preview-pane.is-swapping .file-preview-title-wrap {
  animation: preview-swap 180ms var(--motion-fade);
}

@keyframes preview-swap {
  from {
    opacity: 0.45;
  }
  to {
    opacity: 1;
  }
}

@media (prefers-reduced-motion: reduce) {
  .file-preview-pane.is-swapping :deep(.file-preview-body),
  .file-preview-pane.is-swapping .file-preview-title-wrap {
    animation: none;
  }
}
</style>
