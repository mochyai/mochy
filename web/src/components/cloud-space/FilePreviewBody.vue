<script setup lang="ts">
/* eslint-disable vue/no-v-html -- renderSafeMarkdown strips HTML, links, and images */
import { computed, onBeforeUnmount, ref } from 'vue'
import { storeToRefs } from 'pinia'
import {
  AlertCircle,
  Check,
  Copy,
  Download,
  FileQuestion,
  Loader2,
  RefreshCw,
} from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import {
  renderSafeMarkdown,
  type useFilePreviewStore,
  type useInspectorPreviewStore,
} from '@/features/file-preview'

const props = defineProps<{
  store: ReturnType<typeof useFilePreviewStore | typeof useInspectorPreviewStore>
  pdfTitlePrefix?: string
}>()

const { t } = useI18n()
const effectivePdfTitlePrefix = computed(() => props.pdfTitlePrefix ?? t('preview.pdfTitlePrefix'))

const emit = defineEmits<{
  save: []
}>()

const store = props.store
const {
  currentFile,
  isLoading,
  errorMessage,
  text,
  loadedBytes,
  totalBytes,
  blobUrl,
  contentUrl,
  wrapText,
  hasMore,
  isTruncated,
  isEditing,
  draftText,
  isSaving,
  saveError,
  conflictDetected,
  markdownEditTab,
} = storeToRefs(store)

const downloadError = ref('')
const copiedDraft = ref(false)
const copyDraftFailed = ref(false)
let copyDraftTimer: ReturnType<typeof setTimeout> | undefined

const lines = computed(() => text.value.split('\n'))
const renderedMarkdown = computed(() => renderSafeMarkdown(text.value))
const renderedDraftMarkdown = computed(() => renderSafeMarkdown(draftText.value))

const formatSize = (bytes: number): string => {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}

const handleDownload = async () => {
  downloadError.value = ''
  try {
    await store.download()
  } catch (error) {
    downloadError.value = error instanceof Error ? error.message : t('env.downloadFailed')
  }
}

const handleCopyDraft = async () => {
  copyDraftFailed.value = false
  if (!navigator.clipboard?.writeText) {
    copyDraftFailed.value = true
    return
  }
  try {
    await navigator.clipboard.writeText(draftText.value)
    copiedDraft.value = true
    clearTimeout(copyDraftTimer)
    copyDraftTimer = setTimeout(() => {
      copiedDraft.value = false
    }, 1800)
  } catch {
    copyDraftFailed.value = true
  }
}

const handleEditorKeydown = (event: KeyboardEvent) => {
  if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 's') {
    event.preventDefault()
    emit('save')
    return
  }
  if (event.key === 'Escape') {
    event.preventDefault()
    store.cancelEdit()
  }
}

onBeforeUnmount(() => clearTimeout(copyDraftTimer))
</script>

<template>
  <div v-if="currentFile" class="file-preview-body flex min-h-0 flex-1 flex-col">
    <p v-if="downloadError" class="bg-danger-soft px-4 py-2 text-xs text-danger-ink" role="alert">
      {{ downloadError }}
    </p>

    <div
      v-if="conflictDetected"
      data-testid="file-preview-conflict-banner"
      class="flex flex-wrap items-center justify-between gap-2 border-b border-line bg-danger-soft px-4 py-2 text-xs text-danger-ink"
      role="alert"
    >
      <span>{{ saveError }}</span>
      <div class="flex shrink-0 items-center gap-1.5">
        <button type="button" class="ms-btn ms-btn-quiet ms-btn-sm" @click="handleCopyDraft">
          <Check v-if="copiedDraft" class="h-3.5 w-3.5 text-ok-ink" aria-hidden="true" />
          <Copy v-else class="h-3.5 w-3.5" aria-hidden="true" />
          <span>{{
            copiedDraft
              ? t('devices.copied')
              : copyDraftFailed
                ? t('preview.copyDraftFailed')
                : t('preview.copyMyChanges')
          }}</span>
        </button>
        <button
          type="button"
          data-testid="file-preview-reload-conflict"
          class="ms-btn ms-btn-primary ms-btn-sm"
          @click="store.reload"
        >
          <RefreshCw class="h-3.5 w-3.5" aria-hidden="true" />
          <span>{{ t('preview.reloadLatest') }}</span>
        </button>
      </div>
    </div>

    <p
      v-else-if="saveError"
      data-testid="file-preview-save-error"
      class="bg-danger-soft px-4 py-2 text-xs text-danger-ink"
      role="alert"
    >
      {{ saveError }}
    </p>

    <div
      v-if="isLoading && !text && !blobUrl && !contentUrl"
      class="flex flex-1 items-center justify-center py-12"
      role="status"
    >
      <Loader2 class="h-5 w-5 animate-spin text-ink-3" aria-hidden="true" />
      <span class="sr-only">{{ t('preview.loadingSr') }}</span>
    </div>

    <div
      v-else-if="errorMessage"
      class="flex flex-1 flex-col items-center justify-center gap-3 p-6 text-center"
      role="alert"
    >
      <AlertCircle class="h-7 w-7 text-danger-ink" aria-hidden="true" />
      <div>
        <p class="text-sm font-medium text-ink">{{ t('preview.cannotPreview') }}</p>
        <p class="mt-1 max-w-xs text-xs text-ink-2">{{ errorMessage }}</p>
      </div>
      <button type="button" class="ms-btn ms-btn-quiet ms-btn-sm" @click="store.reload">
        <RefreshCw class="h-3.5 w-3.5" aria-hidden="true" />
        <span>{{ t('files.retry') }}</span>
      </button>
    </div>

    <div
      v-else-if="currentFile.previewKind === 'unsupported' || !currentFile.previewable"
      class="flex flex-1 flex-col items-center justify-center gap-3 p-6 text-center"
    >
      <FileQuestion class="h-8 w-8 text-ink-3" aria-hidden="true" />
      <p class="text-sm font-medium text-ink">{{ t('preview.unsupported') }}</p>
      <button type="button" class="ms-btn ms-btn-primary ms-btn-sm" @click="handleDownload">
        <Download class="h-3.5 w-3.5" aria-hidden="true" />
        <span>{{ t('preview.downloadFile') }}</span>
      </button>
    </div>

    <div
      v-else-if="
        isEditing && currentFile.previewKind === 'markdown' && markdownEditTab === 'preview'
      "
      data-testid="file-preview-edit-markdown"
      class="preview-markdown prose prose-sm dark:prose-invert max-w-none flex-1 overflow-auto px-5 py-4"
      v-html="renderedDraftMarkdown"
    />

    <div v-else-if="isEditing" class="flex min-h-0 flex-1 flex-col p-3">
      <textarea
        v-model="draftText"
        data-testid="file-preview-editor"
        :disabled="isSaving"
        :aria-label="t('preview.editorAria')"
        spellcheck="false"
        class="file-preview-editor min-h-0 flex-1 resize-none rounded-lg border border-edge bg-fill-1 p-3 font-mono text-code leading-5 text-ink focus:border-line focus:bg-fill-2 focus:outline-none disabled:opacity-60"
        @keydown="handleEditorKeydown"
      />
    </div>

    <div
      v-else-if="currentFile.previewKind === 'text'"
      class="min-h-0 flex-1 overflow-auto font-mono text-code leading-5"
    >
      <ol class="min-w-full py-3" :class="wrapText ? 'w-full' : 'w-max'">
        <li
          v-for="(line, index) in lines"
          :key="index"
          class="code-line grid grid-cols-[2.75rem_minmax(0,1fr)]"
        >
          <span class="select-none pr-3 text-right text-meta text-ink-3">{{ index + 1 }}</span>
          <span
            class="pr-4 text-ink-soft"
            :class="wrapText ? 'whitespace-pre-wrap break-words' : 'whitespace-pre'"
            >{{ line || ' ' }}</span
          >
        </li>
      </ol>
    </div>

    <div
      v-else-if="currentFile.previewKind === 'markdown'"
      class="preview-markdown prose prose-sm dark:prose-invert max-w-none flex-1 overflow-auto px-5 py-4"
      v-html="renderedMarkdown"
    />

    <div
      v-else-if="currentFile.previewKind === 'image'"
      class="flex flex-1 items-center justify-center overflow-auto p-4"
    >
      <img
        v-if="blobUrl || contentUrl"
        :src="blobUrl || contentUrl"
        :alt="currentFile.name"
        class="max-h-full max-w-full rounded-lg object-contain"
        @error="store.handleImageError"
      />
    </div>

    <iframe
      v-else-if="currentFile.previewKind === 'pdf' && contentUrl"
      class="min-h-0 flex-1 border-0"
      :src="contentUrl"
      :title="`${effectivePdfTitlePrefix}${currentFile.name}`"
    />

    <div
      v-if="!isEditing && (hasMore || isTruncated || (isLoading && !!text))"
      class="flex shrink-0 items-center justify-between gap-2 px-4 py-1.5 text-meta text-ink-3"
    >
      <span>{{ formatSize(loadedBytes) }} / {{ formatSize(totalBytes) }}</span>
      <span v-if="isTruncated">{{ t('preview.truncated') }}</span>
      <button
        v-else-if="hasMore"
        type="button"
        class="ms-btn ms-btn-quiet ms-btn-sm"
        :disabled="isLoading"
        @click="store.loadMore"
      >
        {{ isLoading ? t('common.loading') : t('env.loadMore') }}
      </button>
    </div>
  </div>
</template>

<style scoped>
.code-line:hover {
  background: var(--fill-1);
}

.preview-markdown :deep(.file-preview-disabled-resource),
.preview-markdown :deep(.file-preview-disabled-link) {
  color: var(--ink-3);
  text-decoration: none;
}
</style>
