<script setup lang="ts">
// The images a tool result shows the model (a Read of an image, or of an attachment's scaled copy),
// clickable to open the unified lightbox with clear scaled-preview metadata.
import { reactive } from 'vue'
import { t } from '@/shared/i18n'
import { useImageSources } from '../image/useImageSources'
import { Image } from '@/shared/icons'
import { resolveImageItems } from '@/features/chat/mappers/displayMetadata'
import type { MessageImageItem } from '@/shared/models/imageCapabilities'
import { injectImageLightbox } from '../image/imageLightboxContext'
import { scaledUp } from '../image/imageShape'
import ToolCallPanel from './toolShell/ToolCallPanel.vue'

const props = defineProps<{
  images: string[]
  imageItems?: MessageImageItem[]
  label: string
  conversationId?: string | null
  // How many of the tool's pictures an earlier tool of its turn already shows: they
  // fold into one grey line here, and the tool's details show them in full.
  repeated?: number
}>()

const lightbox = injectImageLightbox()
const { items, unavailable, onLoad, onError, revision } = useImageSources(
  () => props.conversationId,
  () => resolveImageItems(props.images, props.imageItems)
)
// Pictures the frame would scale up to fill it: shown at their own size instead.
const smallSrcs = reactive(new Set<string>())

function onImageLoad(item: MessageImageItem, event: Event) {
  onLoad(item)
  if (scaledUp(event.target as HTMLImageElement)) smallSrcs.add(item.src)
}

function openPreview(index: number) {
  if (!items.value.length) return
  lightbox?.open({
    items: () => items.value,
    index,
    source: 'tool_read',
    conversationId: props.conversationId,
    label: props.label,
  })
}
</script>

<template>
  <ToolCallPanel
    :padding="items.length ? 'default' : 'bar'"
    class="flex flex-wrap items-center gap-2"
  >
    <button
      v-for="(item, index) in items"
      :key="item.ref || index"
      type="button"
      class="generated-image-frame cursor-zoom-in"
      :class="{ 'is-small': smallSrcs.has(item.src) }"
      :aria-label="
        t('tools.images.viewPreviewAria', { label: label || t('chat.error.imageFileFallback') })
      "
      @click.stop="openPreview(index)"
    >
      <img
        v-if="!unavailable(item)"
        :key="revision(item)"
        :src="item.src"
        :alt="t('tools.images.previewAlt', { label: label || t('chat.error.imageFileFallback') })"
        loading="lazy"
        decoding="async"
        class="generated-image"
        :class="{ 'is-small': smallSrcs.has(item.src) }"
        @load="onImageLoad(item, $event)"
        @error="onError(item)"
      />
      <span
        v-else
        class="flex h-20 w-20 flex-col items-center justify-center gap-1 bg-fill-1 px-2 text-meta text-ink-3"
      >
        <Image :size="16" aria-hidden="true" />
        <span>{{ t('tools.images.loadFailed') }}</span>
      </span>
    </button>
    <span
      v-if="repeated"
      data-testid="tool-image-repeated"
      class="inline-flex items-center gap-1.5 text-xs text-ink-3"
    >
      <Image :size="13" class="shrink-0 opacity-75" aria-hidden="true" />
      <span>{{ t('tools.images.shownAbove') }}</span>
    </span>
  </ToolCallPanel>
</template>

<style scoped src="../messageBubble/styles/image-frame.css"></style>
