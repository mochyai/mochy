<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from '@/shared/i18n'
import { Quote } from '@/shared/icons'
import { cloudEntryKey, type CloudFile } from '@/features/cloud-space'
import { filePreviewIcon } from '@/features/file-preview'
import { SPACE_FILE_DRAG_MIME, serializeSpaceFileDrag } from '@/shared/lib/spaceFileDrag'
import { isAgentsSpacePath } from '@/shared/uri/deliverableUri'
import { formatSpaceUri, normalizeSpacePath } from './fileSpaceState'

const props = withDefaults(
  defineProps<{
    entry: CloudFile
    selected?: boolean
    subtitle?: string
    showSize?: boolean
    rowClass?: string
    rowTestId?: string
    iconSize?: number
  }>(),
  {
    selected: false,
    subtitle: '',
    showSize: true,
    rowClass: '',
    rowTestId: 'tree-file-row',
    iconSize: 14,
  }
)

const emit = defineEmits<{
  preview: [entry: CloudFile]
  quote: [entry: CloudFile]
  contextmenu: [payload: { entry: CloudFile; x: number; y: number }]
}>()

const { t } = useI18n()
const canQuote = computed(() => !isAgentsSpacePath(props.entry.path))
const hasSize = computed(() => Boolean(props.showSize && props.entry.size))

const fileIconOf = (entry: CloudFile) =>
  filePreviewIcon(entry.name, entry.content_type, entry.preview_kind)

const formatSize = (bytes: number): string => {
  if (bytes < 1024) return `${bytes}B`
  if (bytes < 1024 * 1024) return `${Math.round(bytes / 1024)}K`
  return `${(bytes / (1024 * 1024)).toFixed(1)}M`
}

const handleDragStart = (event: DragEvent) => {
  if (!event.dataTransfer) return
  event.dataTransfer.effectAllowed = 'copy'
  event.dataTransfer.setData(
    SPACE_FILE_DRAG_MIME,
    serializeSpaceFileDrag({
      fileId: cloudEntryKey(props.entry),
      name: props.entry.name,
      path: normalizeSpacePath(props.entry.path),
      size: props.entry.size ?? 0,
      contentType: props.entry.content_type || 'application/octet-stream',
    })
  )
}

const handleMouseDown = (event: MouseEvent) => {
  if (event.button === 2 || (event.button === 0 && event.ctrlKey)) {
    event.preventDefault()
  }
}

const handleContextMenu = (event: MouseEvent) => {
  document.getSelection()?.removeAllRanges()
  emit('contextmenu', { entry: props.entry, x: event.clientX, y: event.clientY })
}
</script>

<template>
  <div
    class="tree-file-row nav-row group relative flex items-center rounded-md"
    :class="[props.rowClass, { 'nav-selected': props.selected, 'has-quote': canQuote }]"
    draggable="true"
    :data-testid="props.rowTestId"
    @mousedown="handleMouseDown"
    @dragstart="handleDragStart"
    @contextmenu.prevent="handleContextMenu"
  >
    <button
      type="button"
      data-testid="tree-file-item"
      class="tree-file-hit flex min-w-0 flex-1 items-center gap-2 rounded-md text-left"
      :class="props.subtitle ? 'min-h-10 px-2.5 py-1' : 'min-h-9 md:min-h-7 px-2'"
      :aria-label="t('env.previewFileAria', { name: entry.name })"
      :title="formatSpaceUri(entry.path)"
      @click="emit('preview', entry)"
    >
      <component
        :is="fileIconOf(entry)"
        :size="props.iconSize"
        class="shrink-0 text-ink-3"
        aria-hidden="true"
      />
      <span class="min-w-0 flex-1">
        <span
          class="block truncate text-xs text-ink"
          :class="props.subtitle ? 'font-medium' : undefined"
        >
          {{ entry.name }}
        </span>
        <span v-if="props.subtitle" class="block truncate font-mono text-meta text-ink-3">
          {{ props.subtitle }}
        </span>
      </span>
      <span
        v-if="hasSize"
        data-testid="tree-file-size"
        class="tree-file-size shrink-0 text-right text-meta tabular-nums text-ink-3"
      >
        {{ formatSize(entry.size) }}
      </span>
    </button>
    <button
      v-if="canQuote"
      type="button"
      data-testid="tree-quote-file"
      class="tree-quote-btn grid h-6 w-6 place-items-center rounded-md text-ink-2 hover:bg-fill-2 hover:text-accent-ink"
      :class="{ 'is-backed': !hasSize }"
      :title="t('files.quoteFileToChat', { name: entry.name })"
      :aria-label="t('files.quoteFileToChat', { name: entry.name })"
      @click.stop="emit('quote', entry)"
    >
      <Quote :size="13" aria-hidden="true" />
    </button>
  </div>
</template>

<style scoped>
.tree-file-row {
  cursor: grab;
  user-select: none;
  -webkit-user-select: none;
  transition: background-color var(--motion-fade-duration) var(--motion-fade);
}
.tree-file-row:active {
  cursor: grabbing;
}
.tree-file-hit:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: -2px;
}
.tree-file-size {
  transition: opacity var(--motion-fade-duration) var(--motion-fade);
}
.tree-quote-btn {
  position: absolute;
  right: 4px;
  top: 50%;
  transform: translateY(-50%);
  opacity: 0;
  pointer-events: none;
  transition:
    opacity var(--motion-fade-duration) var(--motion-fade),
    background-color var(--motion-fade-duration) var(--motion-fade),
    color var(--motion-fade-duration) var(--motion-fade);
}
.tree-quote-btn.is-backed {
  background-color: var(--plate-solid);
}
.tree-quote-btn:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: 1px;
}
@media (hover: hover) {
  .tree-file-row:hover:not(.nav-selected) {
    background-color: var(--fill-1);
  }
  .tree-file-row.has-quote:is(:hover, :focus-within) .tree-file-size {
    opacity: 0;
  }
  .tree-file-row:is(:hover, :focus-within) .tree-quote-btn {
    opacity: 1;
    pointer-events: auto;
  }
}
@media (hover: none) {
  .tree-quote-btn {
    display: none;
  }
}
@media (prefers-reduced-motion: reduce) {
  .tree-file-row,
  .tree-file-size,
  .tree-quote-btn {
    transition: none;
  }
}
</style>
