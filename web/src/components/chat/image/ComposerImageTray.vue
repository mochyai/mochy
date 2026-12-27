<script setup lang="ts">
import { t } from '@/shared/i18n'
import {
  ChevronLeft,
  ChevronRight,
  File,
  FileText,
  Image,
  Quote,
  RefreshCw,
  X,
} from '@/shared/icons'
import { useImageSources } from './useImageSources'
import { isChatImageAttachment } from '@/features/chat/utils/chatImages'
import type { ComposerImageAttachment } from '@/features/chat/types'
import { injectImageLightbox } from './imageLightboxContext'
import { formatImageSize, uploadLabel } from './useComposerAttachments'

// The composer's images in the order they are sent: new uploads and quoted images share
// one row, each where it was added or moved to.
const props = defineProps<{
  images: readonly ComposerImageAttachment[]
  editing?: boolean
}>()

const emit = defineEmits<{
  remove: [id: string]
  move: [id: string, delta: -1 | 1]
  retry: [id: string]
}>()

const lightbox = injectImageLightbox()

const isImageItem = (image: ComposerImageAttachment) => isChatImageAttachment(image)

const fileIconOf = (image: ComposerImageAttachment) => {
  const mime = image.mimeType.toLowerCase()
  if (mime.startsWith('text/') || mime === 'application/pdf' || mime === 'application/json') {
    return FileText
  }
  return File
}

const srcOf = (image: ComposerImageAttachment) =>
  isImageItem(image)
    ? image.previewUrl || (image.data ? `data:${image.mimeType};base64,${image.data}` : '')
    : ''

const nameOf = (image: ComposerImageAttachment) =>
  image.name ||
  (image.quotedRef
    ? t('session.image.quotedImage')
    : isImageItem(image)
      ? t('chat.error.imageFileFallback')
      : t('session.image.fileFallback'))

const titleOf = (image: ComposerImageAttachment) =>
  image.quotedRef
    ? t('session.image.quotedImage')
    : [
        image.name ||
          (isImageItem(image) ? t('session.image.pendingImage') : t('session.image.pendingFile')),
        image.size ? formatImageSize(image.size) : '',
      ]
        .filter(Boolean)
        .join(' · ')

// A failed upload can be tried again while its bytes are still reachable.
const retryable = (image: ComposerImageAttachment) =>
  !!image.uploadError && !!(image.file || (image.url && !image.url.startsWith('blob:')))

const originals = () =>
  props.images.map((image) => ({
    src: srcOf(image),
    ref: image.quotedRef,
    mimeType: image.mimeType,
    alt: nameOf(image),
  }))
const { items, unavailable, onLoad, onError, revision } = useImageSources(
  () => undefined,
  originals
)
function imageEvent(image: ComposerImageAttachment, event: Event) {
  const item = items.value[props.images.indexOf(image)]
  if (!item) return
  if (event.type === 'load') onLoad(item)
  else onError(item)
}
function preview(index: number) {
  const entry = props.images[index]
  if (!entry || !isImageItem(entry)) return
  // Keep the selection stable, but let the lightbox resolve a replacement
  // when retrying a quote revokes the tray's temporary preview URL.
  const pictures = originals()
  const item = pictures[index]
  if (!item?.src && !item?.ref) return
  const shown = pictures.filter((pic) => pic.src || pic.ref)
  lightbox?.open({ items: shown, index: shown.indexOf(item), source: 'composer' })
}
</script>

<template>
  <div class="composer-image-tray" :class="{ 'is-editing': editing }">
    <ol class="composer-image-list" :aria-label="t('session.image.pendingImage')">
      <li
        v-for="(image, index) in images"
        :key="image.id"
        data-testid="composer-image"
        class="composer-tile"
        :class="{ 'is-quote': image.quotedRef, 'is-file': !isImageItem(image) }"
      >
        <div
          v-if="!isImageItem(image)"
          data-testid="composer-file-card"
          class="composer-file-inner"
          :title="titleOf(image)"
        >
          <component
            :is="fileIconOf(image)"
            :size="18"
            class="shrink-0 text-ink-2"
            aria-hidden="true"
          />
          <div class="min-w-0 flex-1">
            <p class="truncate text-xs font-medium text-ink">{{ nameOf(image) }}</p>
            <p v-if="image.size" class="truncate text-meta tabular-nums text-ink-3">
              {{ formatImageSize(image.size) }}
            </p>
          </div>
        </div>
        <button
          v-else
          type="button"
          class="composer-tile-open"
          :title="titleOf(image)"
          :aria-label="t('session.image.previewItemAria', { name: nameOf(image) })"
          @click="preview(index)"
        >
          <img
            v-if="items[index] && !unavailable(items[index])"
            :key="revision(items[index])"
            data-testid="composer-image-preview"
            :src="items[index].src"
            :alt="nameOf(image)"
            class="composer-tile-img"
            :class="{ 'is-uploading': image.uploading }"
            @load="imageEvent(image, $event)"
            @error="imageEvent(image, $event)"
          />
          <Image
            v-else
            :size="20"
            class="text-ink-3"
            :aria-label="t('session.image.cannotPreviewAria')"
          />
        </button>

        <span
          v-if="images.length >= 2"
          data-testid="composer-image-order"
          class="composer-tile-order media-theme-dark tabular-nums"
          aria-hidden="true"
        >
          {{ index + 1 }}
        </span>
        <span
          v-if="image.quotedRef"
          data-testid="composer-image-quote"
          class="composer-tile-quote"
          role="img"
          :aria-label="t('session.image.quote')"
        >
          <Quote :size="12" aria-hidden="true" />
        </span>

        <div
          v-if="image.uploading"
          class="composer-tile-cover"
          role="progressbar"
          :aria-label="
            t('session.image.uploadProgressAria', {
              name: image.name || t('chat.error.imageFileFallback'),
            })
          "
          :aria-valuenow="image.uploadProgress ?? undefined"
          :aria-valuetext="uploadLabel(image)"
          aria-valuemin="0"
          aria-valuemax="100"
        >
          <span
            data-testid="upload-clock"
            class="image-upload-clock media-theme-dark text-ink-3"
            :class="{ 'image-upload-clock--indeterminate': image.uploadProgress == null }"
            :style="{ '--upload-progress': `${image.uploadProgress ?? 25}%` }"
            aria-hidden="true"
          />
        </div>
        <button
          v-else-if="retryable(image)"
          type="button"
          class="composer-tile-cover composer-tile-retry media-theme-dark"
          :aria-label="
            t('session.image.retryUploadAria', {
              name: image.name || t('chat.error.imageFileFallback'),
            })
          "
          @click="emit('retry', image.id)"
        >
          <RefreshCw :size="14" aria-hidden="true" />
          <span>{{ t('session.image.retry') }}</span>
        </button>

        <button
          type="button"
          class="composer-tile-control composer-tile-remove media-theme-dark"
          :aria-label="
            t('session.image.removeAria', {
              name: image.name || t('chat.error.imageFileFallback'),
            })
          "
          @click="emit('remove', image.id)"
        >
          <X :size="12" />
        </button>
        <div v-if="images.length >= 2" class="composer-tile-control composer-tile-reorder">
          <button
            v-if="index > 0"
            type="button"
            class="media-theme-dark"
            :aria-label="t('session.image.moveEarlierAria', { name: nameOf(image) })"
            @click="emit('move', image.id, -1)"
          >
            <ChevronLeft :size="12" />
          </button>
          <button
            v-if="index < images.length - 1"
            type="button"
            class="media-theme-dark"
            :aria-label="t('session.image.moveLaterAria', { name: nameOf(image) })"
            @click="emit('move', image.id, 1)"
          >
            <ChevronRight :size="12" />
          </button>
        </div>
      </li>
    </ol>
  </div>
</template>

<style scoped>
.composer-image-tray {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.composer-image-list {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin: 0;
  padding: 0;
  list-style: none;
}
/* A glass card the picture covers; a quoted one keeps the accent rim and wash. */
.composer-tile {
  position: relative;
  flex-shrink: 0;
  width: 64px;
  height: 64px;
  overflow: hidden;
  border-radius: var(--radius-lg);
  border: 1px solid var(--line-strong);
  background: var(--fill-1);
  box-shadow: var(--elev-thumb);
}
.is-editing .composer-tile {
  width: 54px;
  height: 54px;
  border-radius: var(--radius-md);
}
.composer-tile.is-quote {
  border-color: color-mix(in oklab, var(--accent-color) 52%, var(--line-strong));
  background: var(--accent-fill-1);
}
.composer-tile.is-file {
  width: auto;
  min-width: 144px;
  max-width: 220px;
  height: 64px;
}
.is-editing .composer-tile.is-file {
  height: 54px;
}
.composer-file-inner {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  height: 100%;
  padding: 0 24px 0 12px;
}
.composer-tile-open {
  display: grid;
  place-items: center;
  width: 100%;
  height: 100%;
  padding: 0;
  border: 0;
  background: transparent;
  cursor: zoom-in;
}
.composer-tile-open:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: -2px;
}
.composer-tile-img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}
.composer-tile-img.is-uploading {
  filter: blur(4px);
}
/* Corner marks: the place among several on the media scrim, top left; a quote in the
   accent, bottom left. */
.composer-tile-order,
.composer-tile-quote {
  position: absolute;
  left: 4px;
  display: grid;
  place-items: center;
  min-width: 16px;
  height: 16px;
  padding: 0 4px;
  border-radius: var(--radius-sm);
  font-size: var(--text-label-sm);
  line-height: 1;
  font-weight: 600;
  pointer-events: none;
}
.composer-tile-order {
  top: 4px;
  background: var(--color-media-scrim);
  color: var(--ink);
}
.composer-tile-quote {
  bottom: 4px;
  padding: 0 2px;
  background: var(--accent-color);
  color: var(--on-accent);
}
.composer-tile-cover {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--color-media-scrim);
}
.composer-tile-retry {
  flex-direction: column;
  gap: 2px;
  border: 0;
  color: var(--ink);
  font-size: var(--text-meta);
  line-height: var(--text-meta--line-height);
  cursor: pointer;
}
.composer-tile-retry:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: -2px;
}
/* Remove (top right) and reorder (bottom right) come with the pointer or focus; a touch
   screen has no hover, so there they stay. */
.composer-tile-control {
  position: absolute;
  right: 4px;
  opacity: 0;
  transition: opacity var(--motion-fade-duration) var(--motion-fade);
}
.composer-tile:is(:hover, :focus-within) .composer-tile-control {
  opacity: 1;
}
@media (hover: none) {
  .composer-tile-control {
    opacity: 1;
  }
}
.composer-tile-remove,
.composer-tile-reorder button {
  display: grid;
  place-items: center;
  width: 16px;
  height: 16px;
  padding: 0;
  border: 0;
  background: var(--color-media-scrim);
  color: var(--ink);
  cursor: pointer;
  transition: background-color var(--motion-fade-duration) var(--motion-fade);
}
.composer-tile-remove {
  top: 4px;
  border-radius: var(--radius-lg);
}
.composer-tile-remove:hover {
  background: var(--danger);
}
/* One pill split in two, narrow enough to sit beside the quote mark on an editing card. */
.composer-tile-reorder {
  bottom: 4px;
  display: flex;
  overflow: hidden;
  border-radius: var(--radius-sm);
}
.composer-tile-reorder button {
  width: 14px;
}
.composer-tile-reorder button:hover {
  background: var(--accent-color);
  color: var(--on-accent);
}
.composer-tile-remove:focus-visible,
.composer-tile-reorder button:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: 1px;
}
.image-upload-clock {
  display: block;
  width: 24px;
  height: 24px;
  padding: 2px;
  border: 2px solid currentColor;
  border-radius: 50%;
  background: conic-gradient(currentColor var(--upload-progress), transparent 0);
  background-clip: content-box;
}
.image-upload-clock--indeterminate {
  animation: image-upload-clock-spin 1.2s linear infinite;
}
@keyframes image-upload-clock-spin {
  to {
    transform: rotate(360deg);
  }
}
@media (prefers-reduced-motion: reduce) {
  .image-upload-clock--indeterminate {
    animation: none;
  }
  .composer-tile-control,
  .composer-tile-remove,
  .composer-tile-reorder button {
    transition: none;
  }
}
</style>
