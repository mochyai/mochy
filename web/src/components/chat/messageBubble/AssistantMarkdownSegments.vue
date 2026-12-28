<script setup lang="ts">
import { computed } from 'vue'
import type { ImageAttachment } from '@/features/chat/types'
import type { MessageImageItem } from '@/shared/models/imageCapabilities'
import type {
  MarkdownSegment,
  MarkdownSegmentFile,
  MarkdownSegmentImage,
} from './markdownImageSegments'

/**
 * The rest of a reply that splits at its top-level pictures or standalone file links,
 * after the bubble holding its tools and its first text: text bubbles, bare picture
 * piles, and independent file cards, in the reply's order, all of the one message.
 */
const props = defineProps<{
  segments: readonly MarkdownSegment[]
  /** A pile's pictures as they can show now; one with none yet is not drawn. */
  imagesOf: (images: readonly MarkdownSegmentImage[]) => MessageImageItem[]
  /** Standalone file deliverables as unified file attachment cards. */
  filesOf: (files: readonly MarkdownSegmentFile[]) => ImageAttachment[]
}>()

defineSlots<{
  /** `last`: the reply's last text, where its stream types and its caret stands. */
  text(props: { markdown: string; partKey: string; last: boolean }): unknown
  images(props: { items: MessageImageItem[] }): unknown
  files(props: { items: ImageAttachment[] }): unknown
}>()

const parts = computed(() => {
  const last = props.segments.findLastIndex((segment) => segment.kind === 'text')
  return props.segments.map((segment, index) => {
    if (segment.kind === 'text') return { ...segment, last: index === last }
    if (segment.kind === 'images') return { ...segment, items: props.imagesOf(segment.images) }
    return { ...segment, items: props.filesOf(segment.files) }
  })
})
</script>

<template>
  <template v-for="part in parts" :key="part.key">
    <slot
      v-if="part.kind === 'text'"
      name="text"
      :markdown="part.markdown"
      :part-key="part.key"
      :last="part.last"
    />
    <slot
      v-else-if="part.kind === 'images' && part.items.length"
      name="images"
      :items="part.items"
    />
    <slot v-else-if="part.kind === 'files' && part.items.length" name="files" :items="part.items" />
  </template>
</template>
