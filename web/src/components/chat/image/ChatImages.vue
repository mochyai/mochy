<script setup lang="ts">
import {
  computed,
  inject,
  nextTick,
  onBeforeUnmount,
  reactive,
  ref,
  useId,
  watch,
  watchEffect,
} from 'vue'
import { t } from '@/shared/i18n'
import { AlertCircle, FileQuestion, Image, Quote, RefreshCw } from '@/shared/icons'
import {
  aspectRatioValue,
  MAX_IMAGE_COUNT,
  type ImageGenMeta,
  type ImageParams,
  type MessageImageItem,
} from '@/shared/models/imageCapabilities'
import { useImageSources } from './useImageSources'
import {
  injectImageReference,
  quotableAttachmentRef,
} from '@/features/chat/composables/useImageReference'
import { detachFromBottomKey } from '../messageBubble/useStickToBottom'
import { useRetainedRef } from '../retainedState'
import { useFollowHeight } from '@/shared/ui/useFollowHeight'
import { layoutSpring } from '@/shared/motion/tokens'
import { followedElements } from '@/shared/motion/followLayout'
import { injectImageLightbox, type ImageLightboxSource } from './imageLightboxContext'
import { parseDeliverableUri } from '@/shared/uri/deliverableUri'
import { injectComposerFileQuote } from './composerFileQuote'
import { buildPickedAttachment } from './useComposerAttachments'
import { FOLD_AFTER, injectMessageTurn } from './imageFold'
import { croppedShape, shownRatio } from './imageShape'
import { useImageFoldMotion } from './useImageFoldMotion'
import { decodeLiveImage, type ImageSize } from './liveImagePreload'
import { injectMenuTargetRegistry } from '../messageMenu/menuTargetActions'

const props = withDefaults(
  defineProps<{
    items: MessageImageItem[]
    source?: ImageLightboxSource
    isStreaming?: boolean
    /** Drives aspect-matched generating skeletons while streaming (from RUN_STARTED.imageParams). */
    generatingParams?: ImageParams
    /** True when generating skeletons should appear before the first image lands. */
    expectGenerating?: boolean
    imageGen?: ImageGenMeta
    /** How many images the call made when `items` shows only some of them. */
    generatedCount?: number
    conversationId?: string | null
    label?: string
    /** Marks each picture with its place, 1, 2, …, when there are two or more. */
    numbered?: boolean
  }>(),
  {
    source: 'assistant',
    isStreaming: false,
    expectGenerating: false,
  }
)

const uid = useId()
const lightbox = injectImageLightbox()
const imageRefHost = injectImageReference()
const quoteFileHost = injectComposerFileQuote()
const menuTargets = injectMenuTargetRegistry()
const targetIdOf = (index: number) => `chat-img-${uid}-${index}`
const { items, onLoad, onError, unavailable, deleted, retry, refreshing, revision } =
  useImageSources(
    () => props.conversationId,
    () => props.items
  )
const turn = injectMessageTurn()
const detachFromBottom = inject(detachFromBottomKey, () => {})

const loadedSrcs = reactive(new Set<string>())
// Natural sizes, known once each image loads: only they tell an extreme ratio apart.
const naturalSizes = reactive(new Map<string, { width: number; height: number }>())
// Keep height following active only while history images are still decoding/settling
// so the 48px placeholder smoothly springs open without turning layout following on forever.
const settlingLoad = ref(false)
let settleFrameA = 0
let settleFrameB = 0
const cancelSettle = () => {
  if (settleFrameA) cancelAnimationFrame(settleFrameA)
  if (settleFrameB) cancelAnimationFrame(settleFrameB)
  settleFrameA = 0
  settleFrameB = 0
}
onBeforeUnmount(cancelSettle)

watch(
  () => items.value.map((item) => item.src),
  (srcs) => {
    const active = new Set(srcs)
    for (const key of loadedSrcs) {
      if (!active.has(key)) loadedSrcs.delete(key)
    }
  }
)

const expectedCount = computed(() => {
  if (!props.isStreaming || !props.expectGenerating) return 0
  const n = props.generatingParams?.n ?? 1
  return Math.max(1, Math.min(MAX_IMAGE_COUNT, n))
})

// A picture that arrives while the reply is made (its host streaming, or just done with
// this change) shows once decoded, at its own size (liveImagePreload.ts). Until then a
// host that showed placeholders keeps one in its place; any other holds it, and those
// after it, back, so no picture takes another's place. History loads as it always has.
const LIVE_WAIT_MS = 1500
const arrived = reactive(new Set<string>())
const decoded = reactive(new Set<string>())
const keepsPlaceholders = ref(props.expectGenerating)
watch(
  () => props.expectGenerating,
  (expecting) => {
    if (expecting) keepsPlaceholders.value = true
  }
)
const show = (src: string, size: ImageSize | null) => {
  if (size) naturalSizes.set(src, size)
  decoded.add(src)
}
function admit(src: string) {
  arrived.add(src)
  const size = decodeLiveImage(src)
  if (!(size instanceof Promise)) return show(src, size)
  void size.then((known) => show(src, known))
  // With nothing standing in for it, a slow picture shows as it loads after a while.
  if (!keepsPlaceholders.value) setTimeout(() => decoded.add(src), LIVE_WAIT_MS)
}
watch(
  () => [items.value.map((item) => item.src), props.isStreaming] as const,
  ([srcs, streaming], previous) => {
    if (!streaming && !previous?.[1]) return
    for (const src of srcs) if (src && !arrived.has(src)) admit(src)
  },
  { immediate: true, flush: 'pre' }
)
const waiting = (item: MessageImageItem) =>
  !!item.src && arrived.has(item.src) && !decoded.has(item.src) && !unavailable(item)
const shownCount = computed(() => {
  const first = items.value.findIndex(waiting)
  return first < 0 ? items.value.length : first
})
const shownItems = computed(() => items.value.slice(0, shownCount.value))
const heldCount = computed(() => props.items.length - shownCount.value)

// Every image the call made, shown here or not: what the counts and placeholders go by.
const generated = computed(() => props.generatedCount ?? props.items.length)
const generatingCount = computed(() => Math.max(0, expectedCount.value - generated.value))
const skeletonCount = computed(
  () => generatingCount.value + (keepsPlaceholders.value ? heldCount.value : 0)
)
const totalSlots = computed(() => props.items.length + generatingCount.value)
const skeletonRatio = computed(() =>
  shownRatio(aspectRatioValue(props.generatingParams?.aspect_ratio))
)

// A reader's own fold or unfold wins over the default, and survives the row remounting.
const manualFold = useRetainedRef<boolean | null>('imageFold', () => null)
const foldable = computed(
  () => skeletonCount.value === 0 && heldCount.value === 0 && props.items.length > FOLD_AFTER
)
// The toggle's place is kept from the first placeholder on, so the pictures do not shrink
// to make room for it when the last one lands; it shows once they all have.
const keepsToggle = computed(() => totalSlots.value > FOLD_AFTER)
const folded = computed(() => foldable.value && (manualFold.value ?? turn?.older.value ?? false))
// The pile shows the first three; the first lies on top, the next two slant beneath it.
const PILE_DEPTH = 3
const depthOf = (index: number) => Math.min(index, PILE_DEPTH - 1)

const root = ref<HTMLElement>()
const shell = ref<HTMLElement>()
const list = ref<HTMLElement>()
const notice = ref<HTMLElement>()
const toggle = ref<HTMLButtonElement>()
const cells = ref<HTMLElement[]>([])

// The reader opens the pile where it is: it spreads down from there, rather than up to a
// bottom the view is pinned to.
const unfold = () => {
  detachFromBottom()
  manualFold.value = false
}
const toggleFold = () => (folded.value ? unfold() : (manualFold.value = true))

const { moving } = useImageFoldMotion({
  root,
  folded,
  carried: () => [
    ...(toggle.value ? [toggle.value] : []),
    ...cells.value,
    ...(notice.value ? [notice.value] : []),
  ],
  // Once the reader has set the fold, only they change it; until then the turn does, and
  // a turn the reader watched begin folds in view.
  mayPlay: () => manualFold.value !== null || !!turn?.live.value,
  alignEnd: () => props.source === 'user',
})

// The pictures' height moves on the layout spring while they arrive: the first opens from
// nothing where nothing opens it (a row that opens whole, carried up at once), and each
// later change (another picture, a placeholder giving way to a picture of another ratio)
// follows. Clipped below, none paints past the conversation's end, under the composer.
// The fold moves the root's height itself.
const live = () => props.isStreaming || arrived.size > 0
const hasPendingLoad = computed(() =>
  shownItems.value.some(
    (it) => it.src && !decoded.has(it.src) && !loadedSrcs.has(it.src) && !unavailable(it)
  )
)
watch(
  hasPendingLoad,
  (pending) => {
    cancelSettle()
    if (pending) {
      settlingLoad.value = true
      return
    }
    if (!settlingLoad.value) return
    // Stay active across the paint frames where ResizeObserver catches the decoded height.
    settleFrameA = requestAnimationFrame(() => {
      settleFrameA = 0
      settleFrameB = requestAnimationFrame(() => {
        settleFrameB = 0
        settlingLoad.value = false
      })
    })
  },
  { immediate: true }
)
// Created shut while the reply streams: ChatCard measures a row as it mounts, before any
// ref or hook here runs, and a new row must not count the pictures' full height.
const createdShut =
  props.isStreaming && !window.matchMedia('(prefers-reduced-motion: reduce)').matches
const vShut = {
  created: (el: HTMLElement) => {
    if (createdShut) Object.assign(el.style, { height: '0px', overflowY: 'clip' })
  },
}
const followsHeight = () => (live() || settlingLoad.value) && !folded.value && !moving.value
const follower = useFollowHeight(shell, () => list.value, followsHeight, {
  // A row opening on its own opens them with it. A shell morphing from the waiting dots
  // heads for what it holds without them, and a row that opened whole is carried up
  // without them: they open once that motion is done, not on top of it.
  opens: (box) => createdShut && !box.closest('[data-flow-entering]'),
  waits: () => {
    const box = shell.value
    return (
      !!box &&
      (!!box.closest('[data-morphing]') || followedElements().some((el) => el.contains(box)))
    )
  },
  // Stretched for the distance, as a row opening is: a picture's height never outruns
  // the room the pinned view follows growth with.
  spring: layoutSpring,
})
// A history picture or a slow live picture can gain its size without adding
// a slot. Hold the shell before the patch lets the picture size its cell.
watch([shownCount, skeletonCount, () => naturalSizes.size], () => {
  if (followsHeight()) follower.hold()
})

// A picture the fold makes inert loses focus: hand it to the toggle, which stays put.
watch(
  folded,
  async (next) => {
    const active = document.activeElement
    if (!next || !active || active === toggle.value || !root.value?.contains(active)) return
    await nextTick()
    toggle.value?.focus({ preventScroll: true })
  },
  { flush: 'pre' }
)

const partialFailureNotice = computed(() => {
  const meta = props.imageGen
  if (!meta) return ''
  if (meta.oversized_count) {
    return t('session.image.oversizedSkipped', { count: meta.oversized_count })
  }
  const requested = meta.requested_count ?? props.generatingParams?.n
  if (!props.isStreaming && requested && requested > 1 && generated.value < requested) {
    return t('session.image.generatedPartial', { generated: generated.value, requested })
  }
  return ''
})

function shapeOf(src: string) {
  const size = naturalSizes.get(src)
  return size ? croppedShape(size.width, size.height) : null
}

function cutStyle(src: string) {
  const size = naturalSizes.get(src)
  if (!size) return undefined
  if (croppedShape(size.width, size.height))
    return {
      '--natural-width': `${size.width}px`,
      '--natural-height': `${size.height}px`,
      '--shown-ratio': String(shownRatio(size.width / size.height)),
    }
  // A live picture takes its place sized from its decode: the browser may lay the element
  // out before handing it the decoded bytes, a frame in a 48px frame otherwise.
  if (!decoded.has(src)) return undefined
  return {
    '--natural-width': `${size.width}px`,
    '--natural-ratio': String(size.width / size.height),
  }
}

function imageClass(src: string) {
  const loading = src && !decoded.has(src) && !loadedSrcs.has(src) ? 'is-loading' : ''
  const shape = shapeOf(src)
  if (shape) return ['is-cut', `is-${shape}`, loading]
  return [decoded.has(src) && naturalSizes.has(src) ? 'is-sized' : '', loading]
}

function onImageLoad(item: MessageImageItem, event: Event) {
  onLoad(item)
  const { src } = item
  const img = event.target as HTMLImageElement
  if (src) loadedSrcs.add(src)
  if (src && img.naturalWidth > 0 && img.naturalHeight > 0) {
    naturalSizes.set(src, { width: img.naturalWidth, height: img.naturalHeight })
  }
}

const showsOrder = computed(() => props.numbered && props.items.length >= 2)
const deletedLabelOf = (item: MessageImageItem): string =>
  parseDeliverableUri(item.ref)?.kind === 'space'
    ? t('deliverable.missingBadge')
    : t('session.image.deletedBadge')
const spaceImageQuoteOf = (item: MessageImageItem) => {
  if (!item.ref || item.deleted || !item.fileId) return null
  const parsed = parseDeliverableUri(item.ref)
  if (parsed?.kind !== 'space') return null
  return buildPickedAttachment({
    fileId: item.fileId,
    name: item.name || parsed.name,
    contentType: item.mimeType,
    size: item.size,
    spacePath: parsed.path,
  })
}
// Only where something can take a quote, and only of a stored conversation or File Space picture.
const quotable = (item: MessageImageItem) =>
  Boolean(
    (imageRefHost && quotableAttachmentRef(item)) ||
    (quoteFileHost?.canQuote() && spaceImageQuoteOf(item))
  )
const quoteImage = (item: MessageImageItem) => {
  if (imageRefHost && quotableAttachmentRef(item)) {
    imageRefHost.insertReference(item)
    return
  }
  const spaceQuote = spaceImageQuoteOf(item)
  if (spaceQuote) quoteFileHost?.quoteSpaceFile(spaceQuote)
}

const registeredMenuIds = new Set<string>()
const clearMenuTargets = () => {
  if (!menuTargets) return
  for (const id of registeredMenuIds) menuTargets.unregister(id)
  registeredMenuIds.clear()
}
watchEffect(() => {
  clearMenuTargets()
  if (!menuTargets) return
  shownItems.value.forEach((item, index) => {
    const id = targetIdOf(index)
    registeredMenuIds.add(id)
    menuTargets.register(id, {
      kind: 'image',
      canQuote: () => !deleted(item) && quotable(item),
      quote: () => quoteImage(item),
    })
  })
})
onBeforeUnmount(clearMenuTargets)

function openLightbox(index: number) {
  if (!props.items.length) return
  lightbox?.open({
    items: () => items.value,
    index,
    source: props.source,
    conversationId: props.conversationId,
    imageGen: () => props.imageGen,
    label: props.label,
  })
}
</script>

<template>
  <div
    v-if="totalSlots > 0 || partialFailureNotice"
    ref="root"
    class="chat-images"
    :class="{
      'is-user': source === 'user',
      'has-toggle': keepsToggle,
      'can-fold': foldable,
      'is-folded': folded,
    }"
    :data-moving="moving || undefined"
    data-flow-clip="y"
  >
    <div ref="shell" v-shut class="chat-image-shell">
      <div v-if="totalSlots > 0" ref="list" data-testid="chat-image-list" class="chat-image-list">
        <!-- First in the tab order; the grid sets it beside the first picture. -->
        <button
          v-if="keepsToggle"
          ref="toggle"
          type="button"
          data-testid="chat-image-toggle"
          data-share-ui="true"
          class="chat-image-toggle text-xs text-ink-2"
          :class="{ 'is-waiting': !foldable }"
          :style="{ zIndex: items.length + 1 }"
          :inert="!foldable || undefined"
          :aria-expanded="!folded"
          :aria-label="
            folded
              ? t('session.image.expandImagesAria', { count: items.length })
              : t('session.image.collapseImagesAria', { count: items.length })
          "
          @click.stop="toggleFold"
        >
          {{ folded ? t('session.image.expand') : t('session.image.collapse') }}
        </button>
        <div
          v-for="(item, index) in shownItems"
          :key="item.ref || `${item.src}-${index}`"
          ref="cells"
          data-testid="chat-image"
          :data-menu-target-id="targetIdOf(index)"
          class="chat-image-cell"
          :class="{ 'is-lead': index === 0, 'is-extra': foldable && index >= PILE_DEPTH }"
          :data-depth="foldable ? depthOf(index) : undefined"
          :style="foldable ? { zIndex: items.length - index } : undefined"
          :inert="folded || undefined"
        >
          <div
            v-if="deleted(item)"
            data-testid="chat-image-deleted"
            class="chat-image-deleted"
            role="status"
          >
            <FileQuestion :size="16" class="shrink-0 text-ink-3" aria-hidden="true" />
            <span class="text-xs text-ink-3">{{ deletedLabelOf(item) }}</span>
            <span v-if="item.name" class="max-w-44 truncate text-meta text-ink-3">{{
              item.name
            }}</span>
          </div>

          <div
            v-else-if="item.unavailableReason"
            data-testid="chat-image-env-unavailable"
            class="chat-image-deleted"
            role="status"
          >
            <FileQuestion :size="16" class="shrink-0 text-ink-3" aria-hidden="true" />
            <span class="text-xs text-ink-3">{{ item.unavailableReason }}</span>
            <span v-if="item.name" class="max-w-44 truncate text-meta text-ink-3">{{
              item.name
            }}</span>
          </div>

          <div v-else-if="unavailable(item)" class="chat-image-expired" role="status">
            <Image :size="20" class="text-ink-3" />
            <span class="text-xs text-ink-2">{{ t('session.image.loadFailed') }}</span>
            <button
              type="button"
              data-testid="chat-image-refresh"
              data-share-ui="true"
              class="chat-image-refresh-btn"
              :disabled="refreshing(item)"
              @click.stop="retry(item)"
            >
              <RefreshCw :size="12" :class="refreshing(item) ? 'motion-safe:animate-spin' : ''" />
              <span>{{
                refreshing(item) ? t('session.image.refreshing') : t('session.image.refresh')
              }}</span>
            </button>
          </div>

          <template v-else>
            <button
              type="button"
              data-message-press
              class="chat-image-trigger"
              :aria-label="
                t('session.image.viewAria', {
                  label: item.alt || label || t('session.image.nthImage', { index: index + 1 }),
                })
              "
              @click.stop="openLightbox(index)"
            >
              <img
                :key="revision(item)"
                :src="item.src"
                :alt="
                  item.alt ||
                  (label
                    ? t('session.image.previewAlt', { label })
                    : t('session.image.imageAlt', { index: index + 1 }))
                "
                loading="lazy"
                decoding="async"
                class="chat-image-img"
                :class="imageClass(item.src)"
                :style="cutStyle(item.src)"
                @load="onImageLoad(item, $event)"
                @error="onError(item)"
              />
            </button>
            <span
              v-if="showsOrder"
              data-testid="chat-image-order"
              class="chat-image-order media-theme-dark tabular-nums"
              aria-hidden="true"
            >
              {{ index + 1 }}
            </span>
            <button
              v-if="quotable(item)"
              type="button"
              data-testid="chat-image-quote"
              data-share-ui="true"
              class="chat-image-quote media-theme-dark"
              :aria-label="
                t('session.image.quoteAria', {
                  label: item.alt || label || t('session.image.nthImage', { index: index + 1 }),
                })
              "
              @click.stop="quoteImage(item)"
            >
              <Quote :size="14" aria-hidden="true" />
              <span>{{ t('session.image.quote') }}</span>
            </button>
            <span
              v-if="shapeOf(item.src)"
              data-testid="chat-image-crop-mark"
              class="chat-image-badge chat-image-mark media-theme-dark text-meta"
            >
              {{
                shapeOf(item.src) === 'tall' ? t('session.image.tall') : t('session.image.panorama')
              }}
            </span>
          </template>
          <span
            v-if="foldable && index === 0"
            data-testid="chat-image-count"
            class="chat-image-badge chat-image-count media-theme-dark text-meta"
            aria-hidden="true"
          >
            {{ t('session.image.countLabel', { count: items.length }) }}
          </span>
        </div>

        <div
          v-for="slot in skeletonCount"
          :key="`skeleton-${slot}`"
          data-testid="chat-image-skeleton"
          class="chat-image-skeleton"
          :class="{ 'is-lead': slot === 1 && shownItems.length === 0 }"
          :style="{ '--shown-ratio': String(skeletonRatio) }"
          role="status"
          :aria-label="t('session.image.generatingAria')"
        >
          <svg
            class="chat-image-skeleton-size"
            :viewBox="`0 0 ${skeletonRatio} 1`"
            aria-hidden="true"
          />
          <Image
            :size="20"
            class="chat-image-skeleton-icon text-ink-3 opacity-60"
            aria-hidden="true"
          />
        </div>

        <!-- The pile takes a click too; it is no control, so a long press is the message's. -->
        <div
          v-if="folded"
          data-testid="chat-image-pile"
          class="chat-image-pile"
          aria-hidden="true"
          :style="{ zIndex: items.length + 1 }"
          @click.stop="unfold"
        />
      </div>
    </div>

    <p
      v-if="partialFailureNotice"
      ref="notice"
      data-testid="chat-image-notice"
      role="status"
      class="chat-image-notice flex items-center gap-1 text-xs text-ink-2"
    >
      <AlertCircle :size="14" class="shrink-0 text-warn-ink" aria-hidden="true" />
      <span>{{ partialFailureNotice }}</span>
    </p>
  </div>
</template>

<style scoped>
/* Every picture fits one square, whatever its source (--chat-image-box, design-tokens.css),
   and never more than the width it is given: where its host (a tool card, a row with the
   share checkbox) or the fold toggle beside it leaves less, it shrinks instead of
   spilling out. */
.chat-images {
  /* How open the fold is: 1 spread out, 0 piled. The fold motion writes it inline
     while it moves (useImageFoldMotion.ts); everything below follows it. */
  --unfold: 1;
  position: relative;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 4px;
  width: fit-content;
  max-width: 100%;
}
.chat-images.is-folded {
  --unfold: 0;
}
.chat-images.is-user {
  align-items: flex-end;
}
/* What the arrival motion moves (useFollowHeight): the list's box, its alignment carried
   through to it. */
.chat-image-shell {
  max-width: 100%;
  align-items: inherit;
}
/* No wider than the host gives it, so a placeholder's fixed width gives way as well;
   its own layering (the pile's, the toggle's) stays inside it. */
.chat-image-list {
  position: relative;
  isolation: isolate;
  display: flex;
  flex-direction: column;
  align-items: inherit;
  gap: 4px;
  max-width: 100%;
}
/* A picture smaller than 48px on both sides keeps its size, centred in a 48px frame,
   so it can still be clicked; nothing is scaled up. */
.chat-image-cell {
  position: relative;
  overflow: hidden;
  min-width: 48px;
  min-height: 48px;
  border-radius: var(--radius-lg);
  border: 1px solid var(--edge);
  background: var(--fill-1);
}
.chat-image-deleted {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-height: 48px;
  padding: 8px 12px;
  color: var(--ink-3);
}
/* The box caps the picture here, with no percentage in it: a percentage cap would not
   count when the cell and its column size to their content (a replaced element's), and a
   wide picture would widen them past the box. The picture itself only follows this, so a
   narrower cell shrinks it. */
.chat-image-trigger {
  display: grid;
  place-items: center;
  width: 100%;
  max-width: var(--chat-image-box);
  height: 100%;
  padding: 0;
  border: 0;
  background: transparent;
  cursor: zoom-in;
  line-height: 0;
}
.chat-image-trigger:focus-visible,
.chat-image-toggle:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: -2px;
}
.chat-image-img {
  display: block;
  width: auto;
  height: auto;
  max-width: 100%;
  max-height: var(--chat-image-box);
  object-fit: contain;
  transition: opacity 200ms ease-out;
}
/* Keep a lazy image in the clickable cell without letting its intrinsic size
   grow the row before Vue can hold the shell. */
.chat-image-img.is-loading {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  opacity: 0;
}
@media (prefers-reduced-motion: reduce) {
  .chat-image-img {
    transition: none;
  }
}
/* A live picture before its element has its bytes: the size the rule above gives it once
   loaded, from the size its decode found. */
.chat-image-img.is-sized {
  width: min(
    var(--natural-width),
    var(--chat-image-box),
    var(--chat-image-box) * var(--natural-ratio)
  );
  aspect-ratio: var(--natural-ratio);
}
/* An image cut to its shown ratio takes the box a placeholder of that ratio takes, and
   covers it: a long screenshot from its top, a panorama around its middle. No side of
   the box is longer than the image's, so covering never scales the image up. */
.chat-image-img.is-cut {
  width: min(
    var(--chat-image-box) * min(1, var(--shown-ratio)),
    var(--natural-width),
    var(--natural-height) * var(--shown-ratio)
  );
  height: auto;
  max-height: none;
  aspect-ratio: var(--shown-ratio);
  object-fit: cover;
}
.chat-image-img.is-tall {
  object-position: top;
}
/* Light text on the media scrim: the dark palette's ink, as the lightbox uses. */
.chat-image-badge {
  position: absolute;
  right: 8px;
  bottom: 8px;
  padding: 0 8px;
  border-radius: var(--radius-sm);
  background: var(--color-media-scrim);
  color: var(--ink);
  pointer-events: none;
}

/* A picture's place among several, bottom left beside the shape mark at bottom right. */
.chat-image-order {
  position: absolute;
  bottom: 8px;
  left: 8px;
  min-width: 20px;
  padding: 2px 4px;
  border-radius: var(--radius-sm);
  background: var(--color-media-scrim);
  color: var(--ink);
  font-size: var(--text-label-sm);
  line-height: var(--text-label-sm--line-height);
  font-weight: 600;
  text-align: center;
  pointer-events: none;
}
/* Quoting a picture: a frosted pill that shows while the pointer or focus is on it. A
   touch screen has no hover, so there the lightbox's 引作参考图 is the way in. */
.chat-image-quote {
  position: absolute;
  top: 8px;
  right: 8px;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 24px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--radius-lg);
  background: var(--color-media-scrim);
  -webkit-backdrop-filter: var(--island-glass-filter);
  backdrop-filter: var(--island-glass-filter);
  box-shadow: inset 0 0 0 1px rgb(255 255 255 / 0.18);
  color: var(--ink);
  font-size: var(--text-xs);
  line-height: var(--text-xs--line-height);
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
  opacity: 0;
  transition:
    opacity var(--motion-fade-duration) var(--motion-fade),
    background-color var(--motion-fade-duration) var(--motion-fade);
}
.chat-image-cell:is(:hover, :has(:focus-visible)) .chat-image-quote {
  opacity: 1;
}
.chat-image-quote:hover {
  background: var(--accent-color);
  color: var(--on-accent);
}
.chat-image-quote:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: 2px;
}
@media (hover: none) {
  .chat-image-quote {
    display: none;
  }
}

/* --- Folding: more than three pictures, a toggle beside the first, a pile --- */
/* Two columns: the first picture with the toggle beside it, at its bottom; the other
   pictures under them, across both. A wider picture below widens only the toggle's column
   (the flexible one), so the toggle stays by the first. The toggle is in the flow, so the
   pictures' surface (where the message menu's ⋯ hangs) and a shrink-to-fit host take its
   width; where they are too narrow, the first picture's column gives way, never the
   toggle's. It keeps its place from the first placeholder on. A user's pictures mirror
   this against the right edge. */
.chat-images.has-toggle .chat-image-list {
  display: grid;
  grid-template-columns: minmax(0, max-content) 1fr;
  column-gap: 12px;
  row-gap: 4px;
  justify-items: start;
  align-items: start;
}
.chat-images.has-toggle.is-user .chat-image-list {
  grid-template-columns: 1fr minmax(0, max-content);
  justify-items: end;
}
.chat-images.has-toggle .chat-image-list > :is(.chat-image-cell, .chat-image-skeleton) {
  grid-column: 1 / -1;
}
.chat-images.has-toggle .chat-image-list > .is-lead {
  grid-area: 1 / 1;
}
.chat-images.has-toggle.is-user .chat-image-list > .is-lead {
  grid-area: 1 / 2;
}
.chat-image-toggle {
  grid-area: 1 / 2;
  justify-self: start;
  align-self: end;
  position: relative;
  display: inline-grid;
  place-items: center;
  min-width: 40px;
  height: 24px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--radius-md);
  background: var(--fill-1);
  white-space: nowrap;
  cursor: pointer;
}
.chat-images.is-user .chat-image-toggle {
  grid-area: 1 / 1;
  justify-self: end;
}
.chat-image-toggle.is-waiting {
  visibility: hidden;
}
.chat-image-toggle:hover {
  background: var(--fill-2);
}
/* A fingertip's 44px, reached upward: above the toggle is empty in both states, while
   below it a wider picture may reach under. */
@media (pointer: coarse) {
  .chat-image-toggle::after {
    content: '';
    position: absolute;
    inset: -20px -2px 0;
  }
}
/* The pile is the pictures themselves, each its own size: the first on top, the next
   two slanting beneath it, the rest hidden under them. Between the two layouts each
   picture is painted on its way by --unfold (the --fold-* lengths of its way are the
   motion's), and the slant eases out as the pile spreads. */
.chat-images.can-fold .chat-image-cell {
  translate: calc(
      var(--layer-x, 0px) * (1 - var(--unfold)) + var(--fold-from-x, 0px) +
        var(--fold-span-x, 0px) * var(--unfold)
    )
    calc(
      var(--layer-y, 0px) * (1 - var(--unfold)) + var(--fold-from-y, 0px) +
        var(--fold-span-y, 0px) * var(--unfold)
    );
  rotate: calc(var(--layer-turn, 0deg) * (1 - var(--unfold)));
}
.chat-image-cell[data-depth='1'] {
  --layer-x: -4px;
  --layer-y: 6px;
  --layer-turn: -4deg;
}
.chat-image-cell[data-depth='2'] {
  --layer-x: 10px;
  --layer-y: 4px;
  --layer-turn: 6deg;
}
/* A user's pile slants the other way: the larger corner goes toward the toggle's gap. */
.chat-images.is-user .chat-image-cell[data-depth='1'] {
  --layer-x: 4px;
  --layer-turn: 4deg;
}
.chat-images.is-user .chat-image-cell[data-depth='2'] {
  --layer-x: -10px;
  --layer-turn: -6deg;
}
.chat-image-cell.is-extra {
  opacity: var(--unfold);
}
/* The pile's cards are lifted: their shadow comes as they gather and goes once spread. */
.chat-images.can-fold .chat-image-cell {
  transition: box-shadow var(--motion-fade-duration) var(--motion-fade);
}
.chat-images:is(.is-folded, [data-moving]) .chat-image-cell {
  box-shadow: var(--elev-bubble);
}
/* Piled, the first three share the first picture's cell, which takes the largest of
   them, and the toggle stands by the pile. The margin above and below is room for the
   slanting corners; none at the sides, so the pictures keep the width they have spread
   (the corners reach a little into the gap and the row's padding). */
.chat-images.is-folded .chat-image-list > .chat-image-cell,
.chat-image-pile {
  grid-area: 1 / 1;
}
.chat-images.is-folded.is-user .chat-image-list > .chat-image-cell,
.chat-images.is-user .chat-image-pile {
  grid-area: 1 / 2;
}
.chat-images.is-folded .chat-image-list {
  margin: 8px 0 12px;
}
.chat-images.is-folded .chat-image-cell.is-extra {
  position: absolute;
  top: 0;
  left: 0;
}
.chat-images.is-folded.is-user .chat-image-cell.is-extra {
  right: 0;
  left: auto;
}
.chat-image-pile {
  align-self: stretch;
  justify-self: stretch;
  cursor: pointer;
}
/* The toggle and what follows the pictures ride between their two places too. */
.chat-images.can-fold :is(.chat-image-notice, .chat-image-toggle) {
  translate: calc(var(--fold-from-x, 0px) + var(--fold-span-x, 0px) * var(--unfold))
    calc(var(--fold-from-y, 0px) + var(--fold-span-y, 0px) * var(--unfold));
}
/* The count shows on the pile, a cut picture's mark once spread: the same corner. */
.chat-image-count {
  opacity: calc(1 - var(--unfold));
}
.chat-images.can-fold :is(.chat-image-mark, .chat-image-order) {
  opacity: var(--unfold);
}

.chat-image-expired {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 8px;
  min-width: min(160px, 100%);
  min-height: 120px;
  width: 100%;
  height: 100%;
  padding: 16px;
  background: var(--fill-1);
}
.chat-image-refresh-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 4px 12px;
  border-radius: var(--radius-md);
  font-size: var(--text-xs);
  line-height: var(--text-xs--line-height);
  color: var(--ink);
  background: var(--fill-2);
  cursor: pointer;
}
.chat-image-refresh-btn:hover:not(:disabled) {
  background: var(--accent-fill-1);
  color: var(--accent-ink);
}
.chat-image-refresh-btn:disabled {
  opacity: 0.5;
  cursor: default;
}
/* A placeholder takes the size its image will land at: the same box, the requested
   ratio cut to the shown range, its border outside the box as a landed image's cell. */
.chat-image-skeleton {
  position: relative;
  border-radius: var(--radius-lg);
  background: var(--fill-1);
  border: 1px solid var(--edge);
  animation: chat-image-pulse 1.6s ease-in-out infinite;
}
/* The placeholder's size comes from an empty picture of the requested ratio, sized as a
   landed picture is (the box, never wider than it is given): a plain box of a fixed
   width would hold its column at that width where the host is narrower. */
.chat-image-skeleton-size {
  display: block;
  width: calc(var(--chat-image-box) * min(1, var(--shown-ratio)));
  max-width: 100%;
  height: auto;
}
.chat-image-skeleton-icon {
  position: absolute;
  inset: 0;
  margin: auto;
}
@keyframes chat-image-pulse {
  0%,
  100% {
    opacity: 0.55;
  }
  50% {
    opacity: 0.95;
  }
}
@media (prefers-reduced-motion: reduce) {
  .chat-images.can-fold .chat-image-cell,
  .chat-image-quote {
    transition: none;
  }
  .chat-image-skeleton {
    animation: none;
    opacity: 0.75;
  }
}
</style>
