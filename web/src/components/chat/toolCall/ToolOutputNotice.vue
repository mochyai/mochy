<script setup lang="ts">
import { computed } from 'vue'
import { locale, t } from '@/shared/i18n'
import { AlertCircle, ChevronRight, FileText } from '@/shared/icons'
import type { ToolOutputMeta } from '@/features/chat/types'
import { useFilePreviewStore } from '@/features/file-preview'
import ToolCallPanel from './toolShell/ToolCallPanel.vue'

const props = withDefaults(
  defineProps<{
    output: ToolOutputMeta
    /** Standalone bordered card (workspace pane); default melts seamlessly into a tool bubble. */
    framed?: boolean
  }>(),
  { framed: false }
)

const canOpen = computed(() =>
  Boolean(props.output.path && props.output.environment_id && !props.output.error)
)

const fileName = computed(() => props.output.path?.split('/').pop() || 'tool-output.txt')

const formattedSize = computed(() => {
  const bytes = props.output.saved_bytes
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(bytes >= 100 * 1024 ? 0 : 1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
})

function openSavedOutput() {
  const { path, environment_id: environmentId, saved_bytes: size } = props.output
  if (!path || !environmentId) return
  useFilePreviewStore().requestOpen({
    source: 'container',
    id: `${environmentId}:${path}`,
    containerId: environmentId,
    name: fileName.value,
    path,
    size,
    contentType: 'text/plain',
    previewKind: 'text',
    previewable: true,
  })
}
</script>

<template>
  <component
    :is="framed ? 'button' : ToolCallPanel"
    v-if="canOpen"
    v-bind="framed ? { type: 'button' } : { as: 'button', padding: 'bar' }"
    class="group flex w-full min-w-0 cursor-pointer items-center text-left transition-colors duration-(--motion-fade-duration) ease-fade hover:bg-fill-2 active:bg-fill-2 motion-reduce:transition-none"
    :class="framed ? 'mt-2 gap-3 rounded-lg border border-line bg-fill-1 px-3 py-2' : 'mt-1 gap-2'"
    :aria-label="
      t('tools.output.savedAria', {
        status: output.complete ? t('tools.output.savedComplete') : t('tools.output.savedPartial'),
        name: fileName,
        size: formattedSize,
      })
    "
    @click="openSavedOutput"
  >
    <span
      v-if="framed"
      class="grid h-8 w-8 shrink-0 place-items-center rounded-md border border-line bg-(--surface-subtle) text-ink-2 transition-colors duration-(--motion-fade-duration) ease-fade group-hover:text-ink motion-reduce:transition-none"
      aria-hidden="true"
    >
      <FileText class="h-4 w-4" />
    </span>
    <FileText
      v-else
      class="h-4 w-4 shrink-0 text-ink-3 transition-colors duration-(--motion-fade-duration) ease-fade group-hover:text-ink-2 motion-reduce:transition-none"
      aria-hidden="true"
    />
    <span class="min-w-0 flex-1">
      <span class="flex min-w-0 items-baseline gap-2">
        <span class="truncate text-xs font-medium text-ink">
          {{ output.complete ? t('tools.output.savedComplete') : t('tools.output.savedPartial') }}
        </span>
        <span
          class="shrink-0 font-mono text-meta text-ink-3 tabular-nums"
          :title="
            t('tools.output.bytesTitle', { count: output.saved_bytes.toLocaleString(locale) })
          "
        >
          {{ formattedSize }}
        </span>
      </span>
      <span class="mt-0.5 block truncate font-mono text-meta text-ink-3" :title="output.path">
        {{ output.path }}
      </span>
    </span>
    <span
      class="inline-flex shrink-0 items-center gap-1 text-xs font-medium text-ink-2 transition-colors duration-(--motion-fade-duration) ease-fade group-hover:text-ink motion-reduce:transition-none"
      aria-hidden="true"
    >
      <span>{{ t('tools.output.view') }}</span>
      <ChevronRight
        class="h-3.5 w-3.5 text-ink-3 transition-transform duration-(--motion-fade-duration) ease-fade group-hover:translate-x-0.5 group-hover:text-ink motion-reduce:transition-none motion-reduce:group-hover:translate-x-0"
      />
    </span>
  </component>

  <component
    :is="framed ? 'div' : ToolCallPanel"
    v-else
    v-bind="framed ? {} : { padding: 'bar', tone: 'warn' }"
    role="status"
    class="tool-output-failed flex items-start gap-2"
    :class="
      framed ? 'mt-2 rounded-lg bg-warn-soft px-3 py-2 text-xs leading-5 text-warn-ink' : 'mt-1'
    "
  >
    <AlertCircle class="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
    <span class="min-w-0 flex-1">{{ t('tools.output.saveFailed') }}</span>
  </component>
</template>

<style scoped>
@media (forced-colors: active) {
  .tool-output-failed {
    border: 1px solid CanvasText;
  }
}
</style>
