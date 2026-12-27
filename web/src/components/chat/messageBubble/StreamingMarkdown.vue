<script setup lang="ts">
import { computed, watch } from 'vue'
import { MdPreview } from 'md-editor-v3'
import { markdownIcons } from '@/shared/icons/markdownIcons'
import { markdownLanguage } from '@/shared/lib/markdownLanguage'
import { createMarkdownBlockSplitter, type FrozenMarkdownBlock } from './splitMarkdownBlocks'

const props = withDefaults(
  defineProps<{
    editorId: string
    markdown: string
    /** True for messages that streamed (latched true across streaming -> sent for zero jump). */
    freeze: boolean
    /** Temporarily pin settled chunks (e.g. during a fast-forward catch-up burst or head fade). */
    holdFreeze?: boolean
    /** True ONLY on the single active segment where streaming glyphs and caret live. */
    active: boolean
    /** Stable key identifying this markdown segment (e.g. 'lead' or partKey). */
    segmentKey?: string
    liveSanitize: (html: string) => string
    restingSanitize: (html: string) => string
    attachmentVersion?: string
    theme: 'light' | 'dark'
    showCodeRowNumber?: boolean
    /** Called synchronously when the active tail's settled prefix length changes. */
    onTailBoundary?: (boundary: {
      segmentKey: string
      settledLength: number
      settledBlockCount: number
    }) => void
    /** Called when active markdown changes without mutating the tail MdPreview's modelValue. */
    onUnchangedTail?: () => void
  }>(),
  {
    holdFreeze: false,
    segmentKey: 'lead',
    attachmentVersion: '',
    showCodeRowNumber: true,
    onTailBoundary: undefined,
    onUnchangedTail: undefined,
  }
)

const splitter = createMarkdownBlockSplitter()

const split = computed(() => {
  if (!props.freeze) {
    return {
      settled: [] as readonly FrozenMarkdownBlock[],
      tail: props.markdown,
      settledCount: 0,
      settledLength: 0,
      settledBlockCount: 0,
    }
  }
  return splitter(props.markdown, { holdFreeze: props.holdFreeze })
})

// Notify the stream presenter synchronously BEFORE the tail MdPreview re-renders so
// liveSanitize always sees the aligned tail baseline, and ONLY from the active segment.
watch(
  () => (props.active ? `${props.segmentKey}:${split.value.settledLength}` : ''),
  (key) => {
    if (!key) return
    props.onTailBoundary?.({
      segmentKey: props.segmentKey,
      settledLength: split.value.settledLength,
      settledBlockCount: split.value.settledBlockCount,
    })
  },
  { flush: 'sync', immediate: true }
)

// If props.markdown changes (e.g. line-ending normalization or freezing into an identical
// repeated tail string) while split.tail stays identical, MdPreview skips calling
// liveSanitize; acknowledge the cursor revision so typing does not stick.
let lastActiveTail: string | undefined = props.active ? split.value.tail : undefined
watch(
  () => [props.active, props.markdown] as const,
  ([active]) => {
    if (!active) {
      lastActiveTail = undefined
      return
    }
    const tail = split.value.tail
    if (lastActiveTail !== undefined && tail === lastActiveTail) {
      props.onUnchangedTail?.()
    }
    lastActiveTail = tail
  },
  { flush: 'sync' }
)

const previewProps = computed(() => ({
  theme: props.theme,
  language: markdownLanguage.value,
  showCodeRowNumber: props.showCodeRowNumber,
  codeTheme: 'github',
  previewTheme: 'default',
  customIcon: markdownIcons,
  codeFoldable: false,
}))

const blockKey = (block: FrozenMarkdownBlock) =>
  `${block.key}:${block.hasAttachment ? props.attachmentVersion : ''}`

const tailKey = computed(() => `tail:${props.attachmentVersion}`)

// Keep a stable wrapper from frame 0 while freeze is enabled so the first chunk
// settlement never replaces the root element or remounts the active tail subtree.
const tailSanitize = computed(() => (props.active ? props.liveSanitize : props.restingSanitize))
</script>

<template>
  <div v-if="freeze" class="streaming-md-blocks">
    <MdPreview
      v-for="block in split.settled"
      :key="blockKey(block)"
      :editor-id="`${editorId}-${block.key}`"
      :model-value="block.markdown"
      :sanitize="restingSanitize"
      v-bind="previewProps"
    />
    <MdPreview
      :key="tailKey"
      :editor-id="editorId"
      :model-value="split.tail"
      :sanitize="tailSanitize"
      v-bind="previewProps"
    />
  </div>
  <MdPreview
    v-else
    :key="attachmentVersion"
    :editor-id="editorId"
    :model-value="markdown"
    :sanitize="tailSanitize"
    v-bind="previewProps"
  />
</template>
