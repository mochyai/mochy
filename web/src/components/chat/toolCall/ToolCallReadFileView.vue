<script setup lang="ts">
import ToolCallPreviewTransition from './ToolCallPreviewTransition.vue'
import ToolCallFileLines from './ToolCallFileLines.vue'
import { computed } from 'vue'
import { t } from '@/shared/i18n'
import { FileText } from '@/shared/icons'
import type { FriendlyReadView } from './toolCallFriendly'
import { useToolCallFloatingPreview } from './useToolCallFloatingPreview'
import { displayFilePath } from './toolFilePath'
import { formatAttachmentUri, parseResourceUri } from '@/shared/uri/resourceUri'
import ToolStreamText from '../toolStream/ToolStreamText.vue'

const props = withDefaults(
  defineProps<{
    read: FriendlyReadView
    isRunning?: boolean
    argsStreaming?: boolean
    variant?: 'inline' | 'row'
    // The content is open in place: hovering the file must not repeat it.
    previewDisabled?: boolean
    // Images the result shows (a Read of an image); the preview shows them.
    images?: string[]
    // The result carries images, shown or not: its text only names the file then.
    hasImages?: boolean
  }>(),
  {
    variant: 'inline',
  }
)

const {
  previewOpen,
  setPreviewTriggerRef,
  setPreviewBodyRef,
  previewStyle,
  previewBodyMaxHeight,
  showPreview: showFloatingPreview,
  hidePreview,
} = useToolCallFloatingPreview({
  maxWidthPx: 544,
  closeDelayMs: 0,
  disabled: () => props.previewDisabled,
})

const filters = computed(() => {
  const items: string[] = []
  if (props.read.offset) items.push(`offset:${props.read.offset}`)
  if (props.read.limit) items.push(`limit:${props.read.limit}`)
  return items
})

const hasPath = computed(() => !!props.read.filePath.trim())
const isPathStreaming = computed(() => props.argsStreaming ?? !!props.isRunning)

const displayFileName = computed(() => {
  const path = props.read.filePath.trim()
  if (!path) return t('tools.read.readingPath')
  const ref = parseResourceUri(path)
  if (ref.kind === 'space') return ref.path.split('/').at(-1) || path
  // An attachment's segments are a node and an index; only the whole reference names it.
  if (ref.kind === 'attachment') return formatAttachmentUri(ref)
  const parts = path.split(/[\\/]+/).filter(Boolean)
  return parts.at(-1) || path
})

const displayPath = computed(() => {
  const path = props.read.filePath.trim()
  if (!path) return t('tools.read.readingPath')

  return displayFilePath(path)
})

const previewLabel = computed(() =>
  t('tools.images.previewAlt', { label: props.read.filePath || t('tools.read.fallback') })
)

// A Read of an image shows its image in the card; its text only names the file.
const previewable = computed(
  () => !!props.read.content && !props.hasImages && !props.images?.length
)

function showPreview() {
  void showFloatingPreview()
}
</script>

<template>
  <div v-if="variant === 'row'" class="relative text-xs">
    <div
      :ref="setPreviewTriggerRef"
      :role="previewable ? 'button' : undefined"
      :tabindex="previewable ? 0 : undefined"
      :aria-label="previewable ? previewLabel : undefined"
      class="flex min-w-0 items-center gap-3 rounded-sm px-0.5 py-0 transition-colors"
      :class="previewable ? 'cursor-default hover:bg-fill-1' : ''"
      @mouseenter="showPreview"
      @mouseleave="hidePreview"
      @focus="showPreview"
      @blur="hidePreview"
    >
      <span class="flex min-w-0 flex-1 items-center gap-1.5">
        <FileText class="h-3 w-3 shrink-0 text-ink-3" aria-hidden="true" />
        <span class="min-w-0 truncate font-mono text-xs leading-4 text-ink-soft">
          <ToolStreamText v-if="hasPath" :text="displayPath" :streaming="isPathStreaming" />
          <template v-else>{{ displayPath }}</template>
        </span>
      </span>
      <span v-if="filters.length" class="inline-flex shrink-0 items-center gap-1">
        <span
          v-for="filter in filters"
          :key="filter"
          class="rounded-full bg-fill-1 px-1.5 py-0.5 font-mono text-meta leading-tight text-ink-3"
        >
          {{ filter }}
        </span>
      </span>
    </div>

    <Teleport to="body">
      <ToolCallPreviewTransition>
        <span
          v-if="previewOpen && previewable"
          class="pointer-events-none fixed z-50 block overflow-hidden rounded-md border border-edge bg-popover text-left text-ink shadow-2"
          :style="previewStyle"
        >
          <span class="block truncate px-2.5 pb-1 pt-1.5 font-mono text-meta text-ink-2">
            {{ read.filePath || t('tools.read.fallback') }}
          </span>
          <span
            :ref="setPreviewBodyRef"
            class="mx-1.5 mb-1.5 block overflow-auto tool-code-well py-1"
            :style="{ maxHeight: `${previewBodyMaxHeight}px` }"
          >
            <ToolCallFileLines :lines="read.lines" />
            <span
              v-if="read.lines.length === 0"
              class="block whitespace-pre-wrap px-2.5 py-1 font-mono text-xs leading-5 text-ink-soft [overflow-wrap:anywhere]"
            >
              {{ read.content }}
            </span>
          </span>
        </span>
      </ToolCallPreviewTransition>
    </Teleport>
  </div>

  <span
    v-else
    :ref="setPreviewTriggerRef"
    :role="previewable ? 'button' : undefined"
    :tabindex="previewable ? 0 : undefined"
    :aria-label="previewable ? previewLabel : undefined"
    class="relative inline-flex min-w-0 shrink-0 items-center gap-2 text-xs text-ink-2 outline-none"
    :class="previewable ? 'cursor-default rounded-sm transition-colors hover:text-ink-soft' : ''"
    @mouseenter="showPreview"
    @mouseleave="hidePreview"
    @focus="showPreview"
    @blur="hidePreview"
  >
    <span
      class="min-w-0 max-w-36 truncate font-mono text-ink-2"
      :title="read.filePath || undefined"
    >
      <ToolStreamText v-if="hasPath" :text="displayFileName" :streaming="isPathStreaming" />
      <template v-else>{{ displayFileName }}</template>
    </span>
    <span
      v-if="filters.length"
      class="tool-header-meta-optional inline-flex shrink-0 items-center gap-1.5"
    >
      <span
        v-for="filter in filters"
        :key="filter"
        class="rounded-full bg-fill-1 px-1.5 py-0.5 font-mono text-meta text-ink-3"
      >
        {{ filter }}
      </span>
    </span>

    <Teleport to="body">
      <ToolCallPreviewTransition>
        <span
          v-if="previewOpen && previewable"
          class="pointer-events-none fixed z-50 block overflow-hidden rounded-md border border-edge bg-popover text-left text-ink shadow-2"
          :style="previewStyle"
        >
          <span class="block truncate px-2.5 pb-1 pt-1.5 font-mono text-meta text-ink-2">
            {{ read.filePath || t('tools.read.fallback') }}
          </span>
          <span
            :ref="setPreviewBodyRef"
            class="mx-1.5 mb-1.5 block overflow-auto tool-code-well py-1"
            :style="{ maxHeight: `${previewBodyMaxHeight}px` }"
          >
            <ToolCallFileLines :lines="read.lines" />
            <span
              v-if="read.lines.length === 0"
              class="block whitespace-pre-wrap px-2.5 py-1 font-mono text-xs leading-5 text-ink-soft [overflow-wrap:anywhere]"
            >
              {{ read.content }}
            </span>
          </span>
        </span>
      </ToolCallPreviewTransition>
    </Teleport>
  </span>
</template>
