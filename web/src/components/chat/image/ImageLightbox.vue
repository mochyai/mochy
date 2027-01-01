<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { t } from '@/shared/i18n'
import {
  ChevronLeft,
  ChevronRight,
  Download,
  FileQuestion,
  Image,
  Quote,
  RefreshCw,
  X,
} from '@/shared/icons'
import {
  formatImageParamsSummary,
  type ImageGenMeta,
  type MessageImageItem,
} from '@/shared/models/imageCapabilities'
import {
  prefersNativeShare,
  prefetchImageBlob,
  saveImage,
  type PrefetchedImageBlob,
} from '@/shared/utils/saveImage'
import {
  injectImageReference,
  quotableAttachmentRef,
} from '@/features/chat/composables/useImageReference'
import { useImageSources } from './useImageSources'
import type { ImageLightboxSource } from './imageLightboxContext'

const props = defineProps<{
  open: boolean
  items: MessageImageItem[]
  index: number
  source: ImageLightboxSource
  conversationId?: string | null
  imageGen?: ImageGenMeta
  label?: string
}>()

const emit = defineEmits<{
  close: []
  'update:index': [index: number]
}>()

const imageRefHost = injectImageReference()
const dialogRef = ref<HTMLElement | null>(null)
const currentIndex = computed(() =>
  props.items.length ? Math.max(0, Math.min(props.index, props.items.length - 1)) : 0
)
const {
  items: selected,
  onLoad,
  onError,
  unavailable,
  deleted,
  retry,
  refreshing,
  revision,
  proxyFor,
} = useImageSources(
  () => props.conversationId,
  () => (props.open ? props.items.slice(currentIndex.value, currentIndex.value + 1) : [])
)
const current = computed(() => selected.value[0])
const stageImage = ref<HTMLImageElement>()
function onImageEvent(event: Event) {
  if (event.target !== stageImage.value || !current.value) return
  if (event.type === 'load') onLoad(current.value)
  else onError(current.value)
}
const hasMultiple = computed(() => props.items.length > 1)
const busy = computed(() => !!current.value && refreshing(current.value))
// Where focus returns when the dialog closes.
let opener: HTMLElement | null = null
const saving = ref(false)
const prefetching = ref(false)
const feedback = ref('')
let feedbackTimer: ReturnType<typeof setTimeout> | undefined

const prefetched = ref<PrefetchedImageBlob | null>(null)
let prefetchController: AbortController | undefined

const isDeleted = computed(() => !!current.value && deleted(current.value))
const isExpired = computed(() => !current.value || unavailable(current.value))
const savePreparing = computed(
  () =>
    prefersNativeShare() &&
    prefetching.value &&
    !prefetched.value &&
    !current.value?.src?.startsWith('data:')
)

function showFeedback(text: string) {
  clearTimeout(feedbackTimer)
  feedback.value = text
  feedbackTimer = setTimeout(() => {
    feedback.value = ''
  }, 2400)
}

function abortPrefetch() {
  prefetchController?.abort()
  prefetchController = undefined
  prefetched.value = null
  prefetching.value = false
}

// Pre-fetch the current image Blob as soon as the lightbox opens or advances so
// clicking "保存" can invoke navigator.share synchronously inside the user gesture.
watch(
  [() => current.value?.src, () => current.value && revision(current.value), isExpired],
  ([src, , failed]) => {
    abortPrefetch()
    feedback.value = ''
    if (!src || failed || (current.value && proxyFor(current.value))) return
    const controller = new AbortController()
    prefetchController = controller
    prefetching.value = true
    void prefetchImageBlob(src, {
      signal: controller.signal,
      mimeType: current.value?.mimeType,
    })
      .then((result) => {
        if (prefetchController === controller) prefetched.value = result
      })
      .finally(() => {
        if (prefetchController === controller) prefetching.value = false
      })
  },
  { immediate: true }
)

const isScaledPreview = computed(() => props.source === 'tool_read' || !!current.value?.sourceRef)

// What the stage shows, said only while it shows it: an image that failed to load is no
// original or preview, so only what is known of it (its model and parameters) stays.
const shownAs = computed(() => {
  if (isExpired.value) return ''
  if (isScaledPreview.value) return t('session.image.scaledPreview')
  if (props.source === 'composer') return t('session.image.pendingImage')
  if (props.source === 'user') return t('session.image.originalAttachment')
  return props.imageGen?.model_name || props.imageGen?.model
    ? t('session.image.originalShort')
    : t('session.image.fullOriginal')
})

const sourceSummary = computed(() => {
  if (isScaledPreview.value || props.source === 'composer') return shownAs.value
  const model = props.source === 'user' ? '' : props.imageGen?.model_name || props.imageGen?.model
  const params = formatImageParamsSummary(props.imageGen?.params)
  return [shownAs.value, model, params].filter(Boolean).join(' · ')
})

// An image waiting in the composer is already on its way into the next message.
const offersReference = computed(() => !!imageRefHost && props.source !== 'composer')

// A quote names the stored attachment, so an expired link does not stop it,
// except when the attachment itself was deleted.
const referenceBlockedReason = computed(() => {
  const item = current.value
  if (!item) return t('session.image.unavailable')
  if (isDeleted.value) return t('session.image.deletedCannotQuote')
  if (props.source === 'composer') return ''
  if (!quotableAttachmentRef(item)) return t('session.imageRef.notSaved')
  return ''
})

function step(delta: -1 | 1) {
  if (!hasMultiple.value) return
  const next = (currentIndex.value + delta + props.items.length) % props.items.length
  emit('update:index', next)
}

function handleSave() {
  const item = current.value
  if (!item || !item.src || saving.value || savePreparing.value) return
  saving.value = true
  // Pass preloadedBlob directly so saveImage invokes navigator.share synchronously on iOS PWA.
  void saveImage(item.src, {
    preloadedBlob: proxyFor(item)?.blob ?? prefetched.value?.blob ?? null,
    filename: prefetched.value?.filename,
    mimeType: item.mimeType || prefetched.value?.mimeType,
  })
    .then((outcome) => {
      if (outcome === 'downloaded') showFeedback(t('session.image.downloadStarted'))
      else if (outcome === 'shared') showFeedback(t('chat.share.statusShared'))
      else if (outcome === 'opened') showFeedback(t('session.image.openedInNewTab'))
    })
    .catch(() => {
      showFeedback(t('session.image.saveFailed'))
    })
    .finally(() => {
      saving.value = false
    })
}

function handleUseAsReference() {
  const item = current.value
  if (!item || referenceBlockedReason.value) return
  const res = imageRefHost?.insertReference(item, { notifyError: false })
  if (res?.ok) {
    // The composer now has focus; closing must not hand it back to the opener.
    opener = null
    emit('close')
  } else if (res?.notice) {
    showFeedback(res.notice)
  }
}

const tabbables = (root: HTMLElement) =>
  [
    ...root.querySelectorAll<HTMLElement>(
      'a[href], button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea:not(:disabled), [tabindex]'
    ),
  ].filter((el) => el.tabIndex >= 0 && !el.closest('[inert]') && el.getClientRects().length > 0)

function trapTab(e: KeyboardEvent) {
  const panel = dialogRef.value
  if (!panel) return
  const focusable = tabbables(panel)
  const first = focusable[0]
  const last = focusable[focusable.length - 1]
  const active = document.activeElement
  if (!first || !last) {
    e.preventDefault()
    panel.focus()
  } else if (e.shiftKey && (active === first || active === panel || !panel.contains(active))) {
    e.preventDefault()
    last.focus()
  } else if (!e.shiftKey && (active === last || !panel.contains(active))) {
    e.preventDefault()
    first.focus()
  }
}

function onKeydown(e: KeyboardEvent) {
  if (!props.open) return
  if (e.key === 'Escape') {
    e.preventDefault()
    emit('close')
  } else if (e.key === 'Tab') {
    trapTab(e)
  } else if (e.key === 'ArrowLeft') {
    e.preventDefault()
    step(-1)
  } else if (e.key === 'ArrowRight') {
    e.preventDefault()
    step(1)
  }
}

watch(
  () => props.open,
  (isOpen) => {
    if (isOpen) {
      opener = document.activeElement as HTMLElement | null
      document.addEventListener('keydown', onKeydown)
      void nextTick(() => dialogRef.value?.focus({ preventScroll: true }))
      return
    }
    document.removeEventListener('keydown', onKeydown)
    const el = opener
    opener = null
    void nextTick(() => {
      if (el?.isConnected) el.focus({ preventScroll: true })
    })
  },
  { immediate: true }
)

onBeforeUnmount(() => {
  abortPrefetch()
  clearTimeout(feedbackTimer)
  document.removeEventListener('keydown', onKeydown)
})
</script>

<template>
  <Teleport to="body">
    <Transition name="lightbox-fade">
      <div
        v-if="open && current"
        ref="dialogRef"
        data-testid="image-lightbox"
        class="lightbox-backdrop media-theme-dark outline-none"
        role="dialog"
        aria-modal="true"
        :aria-label="t('session.image.viewLightboxAria')"
        tabindex="-1"
        @click.self="emit('close')"
      >
        <header class="lightbox-bar lightbox-bar--top">
          <div class="min-w-0 flex-1">
            <p data-testid="lightbox-source" class="truncate text-xs font-medium text-ink">
              {{ sourceSummary }}
            </p>
            <p v-if="hasMultiple" class="text-meta tabular-nums text-ink-3">
              {{ currentIndex + 1 }} / {{ items.length }}
            </p>
          </div>
          <button
            type="button"
            data-testid="lightbox-close"
            class="lightbox-icon-btn rounded-full"
            :aria-label="t('session.image.closeLightboxAria')"
            @click="emit('close')"
          >
            <X :size="18" />
          </button>
        </header>

        <div class="lightbox-stage" @click.self="emit('close')">
          <button
            v-if="hasMultiple"
            type="button"
            class="lightbox-nav lightbox-nav--prev rounded-full"
            :aria-label="t('session.image.prevImageAria')"
            @click.stop="step(-1)"
          >
            <ChevronLeft :size="20" />
          </button>

          <div
            v-if="isDeleted"
            data-testid="lightbox-deleted"
            class="lightbox-expired rounded-lg"
            role="status"
          >
            <FileQuestion :size="28" class="text-ink-3" aria-hidden="true" />
            <p class="text-sm text-ink-2">{{ t('session.image.deletedBadge') }}</p>
          </div>

          <div v-else-if="isExpired" class="lightbox-expired rounded-lg" role="status">
            <Image :size="28" class="text-ink-3" />
            <p class="text-sm text-ink-2">{{ t('session.image.loadFailed') }}</p>
            <button
              type="button"
              data-testid="lightbox-refresh"
              class="lightbox-action-btn rounded-full"
              :disabled="busy"
              @click="retry(current)"
            >
              <RefreshCw :size="14" :class="busy ? 'motion-safe:animate-spin' : ''" />
              <span>{{
                busy ? t('session.image.refreshing') : t('session.image.refreshImage')
              }}</span>
            </button>
          </div>

          <img
            v-else
            :key="`${current.ref}:${revision(current)}:${current.src}`"
            ref="stageImage"
            data-testid="lightbox-img"
            :src="current.src"
            :alt="current.alt || label || t('session.image.previewFallbackAlt')"
            class="lightbox-image rounded-md"
            decoding="async"
            @load="onImageEvent"
            @error="onImageEvent"
          />

          <button
            v-if="hasMultiple"
            type="button"
            class="lightbox-nav lightbox-nav--next rounded-full"
            :aria-label="t('session.image.nextImageAria')"
            @click.stop="step(1)"
          >
            <ChevronRight :size="20" />
          </button>
        </div>

        <footer class="lightbox-bar lightbox-bar--bottom">
          <div class="flex flex-wrap items-center justify-center gap-2">
            <button
              type="button"
              data-testid="lightbox-save"
              class="lightbox-action-btn rounded-full"
              :disabled="saving || savePreparing || isExpired"
              @click="handleSave"
            >
              <Download :size="15" />
              <span>{{
                savePreparing ? t('session.image.preparing') : t('session.image.save')
              }}</span>
            </button>
            <button
              v-if="offersReference"
              type="button"
              data-testid="lightbox-use-ref"
              class="lightbox-action-btn lightbox-action-btn--primary rounded-full"
              :disabled="!!referenceBlockedReason"
              :title="referenceBlockedReason || t('session.image.quoteTooltip')"
              @click="handleUseAsReference"
            >
              <Quote :size="15" />
              <span>{{ t('session.image.useAsRef') }}</span>
            </button>
          </div>
          <p
            v-if="referenceBlockedReason || feedback"
            data-testid="lightbox-feedback"
            role="status"
            class="mt-2 text-center text-xs text-ink-2"
          >
            {{ feedback || referenceBlockedReason }}
          </p>
        </footer>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.lightbox-backdrop {
  position: fixed;
  /* Teleported outside #app: yield the desktop window strip just like #app and boot splash. */
  inset: var(--desktop-top-strip, 0px) 0 0 0;
  z-index: 200;
  display: flex;
  flex-direction: column;
  background: var(--color-media-scrim);
  -webkit-backdrop-filter: var(--island-glass-filter);
  backdrop-filter: var(--island-glass-filter);
  padding: env(safe-area-inset-top) env(safe-area-inset-right) env(safe-area-inset-bottom)
    env(safe-area-inset-left);
}
.lightbox-bar {
  display: flex;
  align-items: center;
  padding: 12px 16px;
  flex-shrink: 0;
}
.lightbox-bar--top {
  justify-content: space-between;
  gap: 12px;
}
.lightbox-bar--bottom {
  flex-direction: column;
  justify-content: center;
}
.lightbox-stage {
  position: relative;
  display: flex;
  flex: 1;
  min-height: 0;
  align-items: center;
  justify-content: center;
  padding: 8px 16px;
}
.lightbox-image {
  max-width: 100%;
  max-height: 100%;
  object-fit: contain;
  user-select: none;
}
.lightbox-expired {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 12px;
  padding: 24px;
  background: var(--fill-1);
}
.lightbox-icon-btn,
.lightbox-nav {
  display: grid;
  place-items: center;
  width: 44px;
  height: 44px;
  color: var(--ink);
  background: var(--fill-1);
  cursor: pointer;
  transition: background-color var(--motion-fade-duration) var(--motion-fade);
}
.lightbox-icon-btn:hover {
  background: var(--fill-2);
}
/* Paging sits over the picture whenever the picture reaches the sides, as it does on
   phones: the media scrim keeps it visible on bright images, and hover lightens it. */
.lightbox-nav {
  position: absolute;
  top: 50%;
  transform: translateY(-50%);
  background: var(--color-media-scrim);
}
.lightbox-nav:hover {
  background: linear-gradient(var(--fill-2), var(--fill-2)), var(--color-media-scrim);
}
.lightbox-nav--prev {
  left: 12px;
}
.lightbox-nav--next {
  right: 12px;
}
.lightbox-action-btn {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  height: 36px;
  padding: 0 16px;
  font-size: var(--text-xs);
  line-height: var(--text-xs--line-height);
  font-weight: 500;
  color: var(--ink);
  background: var(--fill-1);
  cursor: pointer;
  transition: background-color var(--motion-fade-duration) var(--motion-fade);
}
.lightbox-action-btn:hover:not(:disabled) {
  background: var(--fill-2);
}
/* The primary action, as .ms-btn-primary: a solid slab of ink, not the brand colour. */
.lightbox-action-btn--primary {
  background: var(--btn-primary-bg);
  color: var(--btn-primary-fg);
}
.lightbox-action-btn--primary:hover:not(:disabled) {
  background: var(--btn-primary-hover);
}
.lightbox-action-btn:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}
.lightbox-fade-enter-active,
.lightbox-fade-leave-active {
  transition: opacity var(--motion-fade-duration) var(--motion-fade);
}
.lightbox-fade-enter-from,
.lightbox-fade-leave-to {
  opacity: 0;
}
@media (prefers-reduced-motion: reduce) {
  .lightbox-fade-enter-active,
  .lightbox-fade-leave-active,
  .lightbox-icon-btn,
  .lightbox-nav,
  .lightbox-action-btn {
    transition: none;
  }
}
</style>
