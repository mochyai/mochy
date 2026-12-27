<script setup lang="ts">
import { t } from '@/shared/i18n'
import { Code2, File, FileQuestion, FileText, Image, Loader2, RefreshCw } from '@/shared/icons'
import type { SessionFileRow } from './sessionFiles'

defineProps<{
  files: readonly SessionFileRow[]
  loading?: boolean
  error?: string
}>()

const emit = defineEmits<{
  'open-file': [file: SessionFileRow]
  retry: []
}>()

const fileIcon = (row: SessionFileRow) => {
  if (row.deleted) return FileQuestion
  if (row.previewKind === 'image') return Image
  if (row.previewKind === 'markdown') return FileText
  if (row.previewKind === 'text') return Code2
  return File
}
</script>

<template>
  <div class="section-list" data-testid="session-files-list">
    <div
      v-if="loading && !files.length"
      class="flex items-center gap-2 py-2 text-xs text-ink-3"
      role="status"
    >
      <Loader2 :size="14" class="animate-spin" aria-hidden="true" />
      <span>{{ t('session.panel.loadingFiles') }}</span>
    </div>
    <div
      v-else-if="error && !files.length"
      class="flex flex-col items-start gap-2 py-1"
      role="alert"
      data-testid="session-files-error"
    >
      <p class="note is-error">{{ error }}</p>
      <button
        type="button"
        class="row-action"
        data-testid="session-files-retry"
        @click="emit('retry')"
      >
        <RefreshCw :size="12" aria-hidden="true" />
        <span>{{ t('session.image.retry') }}</span>
      </button>
    </div>
    <p v-else-if="!files.length" class="note">{{ t('session.panel.noFiles') }}</p>
    <button
      v-for="file in files"
      :key="file.key"
      type="button"
      class="row"
      :class="{ 'is-ended': file.deleted }"
      :data-session-file="file.key"
      :disabled="file.deleted"
      @click="emit('open-file', file)"
    >
      <component :is="fileIcon(file)" :size="15" class="row-icon" aria-hidden="true" />
      <span class="row-main">
        <strong>{{
          file.deleted ? `${t('session.image.deletedBadge')} ${file.name}` : file.name
        }}</strong>
        <small>{{ file.detail }}</small>
      </span>
    </button>
  </div>
</template>

<style scoped src="./sessionPanelRows.css"></style>
