<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from '@/shared/i18n'
import { Quote } from '@/shared/icons'
import { useEventListener } from '@/shared/composables/useEventListener'
import { useMediaQuery } from '@/shared/composables/useMediaQuery'

const props = defineProps<{
  root: HTMLElement | null
  scroller: HTMLElement | null
  dock: HTMLElement | null
  disabled?: boolean
}>()

const emit = defineEmits<{
  quote: [payload: { text: string; code: boolean }]
}>()

interface ActiveSelection {
  text: string
  code: boolean
  left: number
  top?: number
  bottom?: number
}

const { t } = useI18n()
const PILL_HEIGHT = 32
const PILL_HALF_WIDTH = 44
const PILL_GAP = 8
const HEADER_CLEAR = 48
const TOUCH_DOCK_GAP = 10

const isTouchLayout = useMediaQuery('(max-width: 767.98px), (pointer: coarse)')
const pillRef = ref<HTMLButtonElement | null>(null)
const active = ref<ActiveSelection | null>(null)
let mouseSelecting = false
let touchHandled = false
let frame = 0

function elementOf(node: Node | null): Element | null {
  if (!node) return null
  return node instanceof Element ? node : node.parentElement
}

function isEditableElement(el: Element | null): boolean {
  return Boolean(el?.closest('input, textarea, [contenteditable="true"]'))
}

function rangeRect(range: Range): DOMRect | null {
  if (typeof range.getBoundingClientRect !== 'function') return null
  const rect = range.getBoundingClientRect()
  if (rect.width > 0 || rect.height > 0) return rect
  if (typeof range.getClientRects === 'function') {
    for (const box of Array.from(range.getClientRects())) {
      if (box.width > 0 || box.height > 0) return box
    }
  }
  return null
}

function readSelection(): ActiveSelection | null {
  if (props.disabled || !props.root || !props.scroller) return null
  const sel = document.getSelection()
  if (!sel || sel.isCollapsed || sel.rangeCount === 0) return null
  const text = sel.toString()
  if (!text.trim()) return null

  const range = sel.getRangeAt(0)
  const startEl = elementOf(range.startContainer)
  const endEl = elementOf(range.endContainer)
  if (isEditableElement(startEl) || isEditableElement(endEl)) return null

  const startSurface = startEl?.closest<HTMLElement>('[data-message-surface]')
  const endSurface = endEl?.closest<HTMLElement>('[data-message-surface]')
  if (!startSurface || startSurface !== endSurface || !props.root.contains(startSurface)) {
    return null
  }

  const commonEl = elementOf(range.commonAncestorContainer)
  const code = Boolean(commonEl?.closest('pre'))
  const scrollerRect = props.scroller.getBoundingClientRect()
  const dockTop = props.dock?.getBoundingClientRect().top ?? scrollerRect.bottom

  if (isTouchLayout.value) {
    const left = scrollerRect.left + scrollerRect.width / 2
    const bottom = Math.max(12, window.innerHeight - dockTop + TOUCH_DOCK_GAP)
    return { text, code, left, bottom }
  }

  const rect = rangeRect(range)
  if (!rect) return null
  const topBound = scrollerRect.top + HEADER_CLEAR
  const bottomBound = dockTop - 4
  if (rect.bottom < topBound || rect.top > bottomBound) return null

  const aboveTop = rect.top - PILL_HEIGHT - PILL_GAP
  const top =
    aboveTop >= topBound
      ? aboveTop
      : Math.min(rect.bottom + PILL_GAP, Math.max(topBound, bottomBound - PILL_HEIGHT))
  const minLeft = scrollerRect.left + PILL_HALF_WIDTH
  const maxLeft = Math.max(minLeft, scrollerRect.right - PILL_HALF_WIDTH)
  const left = Math.min(Math.max(rect.left + rect.width / 2, minLeft), maxLeft)
  return { text, code, left, top }
}

function syncNow() {
  frame = 0
  if (mouseSelecting) {
    active.value = null
    return
  }
  active.value = readSelection()
}

function scheduleSync() {
  if (frame) return
  frame = requestAnimationFrame(syncNow)
}

onBeforeUnmount(() => {
  if (frame) cancelAnimationFrame(frame)
})

watch(
  () => [props.disabled, isTouchLayout.value] as const,
  ([disabled]) => {
    if (disabled) active.value = null
    else scheduleSync()
  }
)

useEventListener<PointerEvent>(
  () => document,
  'pointerdown',
  (event) => {
    if (event.pointerType !== 'mouse' || event.button !== 0) return
    if (pillRef.value?.contains(event.target as Node)) return
    mouseSelecting = true
    active.value = null
  },
  { capture: true }
)

const finishMouseSelect = () => {
  if (!mouseSelecting) return
  mouseSelecting = false
  scheduleSync()
}
useEventListener(() => window, 'pointerup', finishMouseSelect, { capture: true })
useEventListener(() => window, 'pointercancel', finishMouseSelect, { capture: true })

useEventListener(
  () => document,
  'selectionchange',
  () => {
    if (mouseSelecting) return
    scheduleSync()
  }
)
useEventListener(() => document, 'scroll', scheduleSync, { capture: true, passive: true })
useEventListener(() => window, 'resize', scheduleSync)
useEventListener<KeyboardEvent>(
  () => document,
  'keydown',
  (event) => {
    if (event.key === 'Escape' && active.value) {
      active.value = null
      document.getSelection()?.removeAllRanges()
    }
  }
)

function triggerQuote() {
  const current = active.value
  if (!current) return
  active.value = null
  document.getSelection()?.removeAllRanges()
  emit('quote', { text: current.text, code: current.code })
}

function onTouchEnd() {
  touchHandled = true
  triggerQuote()
  queueMicrotask(() => {
    touchHandled = false
  })
}

function onClick() {
  if (touchHandled) return
  triggerQuote()
}

const pillStyle = computed(() => {
  const current = active.value
  if (!current) return undefined
  return current.bottom !== undefined
    ? { left: `${current.left}px`, bottom: `${current.bottom}px` }
    : { left: `${current.left}px`, top: `${current.top ?? 0}px` }
})
</script>

<template>
  <Teleport to="body">
    <Transition name="selection-quote-pill">
      <button
        v-if="active"
        ref="pillRef"
        type="button"
        data-testid="selection-quote-pill"
        class="selection-quote-pill workspace-popover"
        :class="{ 'is-touch': isTouchLayout }"
        :style="pillStyle"
        :aria-label="t('chatUi.quotePill.aria')"
        @mousedown.prevent
        @touchend.prevent="onTouchEnd"
        @click="onClick"
      >
        <Quote :size="13" class="shrink-0 text-accent-ink" aria-hidden="true" />
        <span>{{
          isTouchLayout ? t('chatUi.quotePill.touchLabel') : t('chatUi.quotePill.label')
        }}</span>
      </button>
    </Transition>
  </Teleport>
</template>

<style scoped>
.selection-quote-pill {
  position: fixed;
  z-index: 125;
  transform: translateX(-50%);
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 32px;
  padding: 0 12px;
  border-radius: 999px;
  box-shadow: var(--elev-notice);
  color: var(--ink);
  font-size: var(--text-xs);
  line-height: var(--text-xs--line-height);
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
  user-select: none;
  -webkit-user-select: none;
  transition:
    background-color var(--motion-fade-duration) var(--motion-fade),
    opacity var(--motion-fade-duration) var(--motion-fade);
}
.selection-quote-pill.is-touch {
  height: 36px;
  padding: 0 14px;
}
.selection-quote-pill:hover {
  background-color: var(--raised);
}
.selection-quote-pill:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: 2px;
}
.selection-quote-pill-enter-active,
.selection-quote-pill-leave-active {
  transition:
    opacity var(--motion-fade-duration) var(--motion-fade),
    transform var(--motion-pop-duration) var(--motion-pop);
}
.selection-quote-pill-enter-from,
.selection-quote-pill-leave-to {
  opacity: 0;
  transform: translateX(-50%) scale(0.92);
}
@media (prefers-reduced-motion: reduce) {
  .selection-quote-pill,
  .selection-quote-pill-enter-active,
  .selection-quote-pill-leave-active {
    transition: none;
  }
}
</style>
