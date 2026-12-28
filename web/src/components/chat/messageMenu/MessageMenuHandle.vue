<script setup lang="ts">
// Where a mouse finds a message's menu: a ⋮ beside the bubble under it, on the side away
// from where the bubble sits (left of a user bubble, right of a reply), at its bottom.
// It opens the same menu a right click does. Mouse only: touch has the long press, the
// keyboard the menu key on a focused bubble. It lies in the list's content, at the
// bubbles' own depth: it scrolls with its bubble, and the header and the composer cover
// it as they do the bubble.
import { onBeforeUnmount, ref, watch } from 'vue'
import { MoreVertical } from '@/shared/icons'
import { useEventListener } from '@/shared/composables/useEventListener'
import { menuRequest, menuSurfaceAt, selectionWithin } from './useMessageMenuTrigger'
import type { MessageMenuRequest } from './types'

const props = defineProps<{
  /** The list the bubbles are in. */
  root: HTMLElement | null
  enabled: boolean
  /** A menu is open: the handle steps aside for it. */
  menuOpen: boolean
}>()
const emit = defineEmits<{ open: [request: MessageMenuRequest] }>()

const SIZE = 24
const GAP = 4
// The pointer may cross the gap between a bubble and its handle.
const LEAVE_GRACE_MS = 200

const layer = ref<HTMLElement | null>(null)
const handle = ref<HTMLElement | null>(null)
const surface = ref<HTMLElement | null>(null)
const place = ref<{ left: number; top: number } | null>(null)
// One handle per bubble shown: moving to the next, this one fades out as that one fades in.
const shown = ref(0)
let leaveTimer: ReturnType<typeof setTimeout> | undefined
let lastHoveredTarget: Element | null = null

const show = (el: HTMLElement | null) => {
  clearTimeout(leaveTimer)
  if (el !== surface.value) surface.value = el
  // Pointed at again: placed again, should the list have moved it since.
  else track()
}
const leave = () => {
  clearTimeout(leaveTimer)
  leaveTimer = setTimeout(() => {
    surface.value = null
    lastHoveredTarget = null
  }, LEAVE_GRACE_MS)
}

// From the document: anything else pointed at, the list's gaps or outside it, lets the
// handle go. The handle itself is in no bubble, so it is known first.
useEventListener<PointerEvent>(
  () => document,
  'pointerover',
  (event) => {
    if (event.pointerType !== 'mouse') return
    const target = event.target as Element
    if (handle.value?.contains(target)) return show(surface.value)
    const hit = props.enabled && props.root?.contains(target)
    const over = hit ? target.closest<HTMLElement>('[data-message-surface]') : null
    if (over) {
      lastHoveredTarget = target
      show(over)
    } else if (surface.value) {
      leave()
    }
  }
)

// Beside its bubble's bottom, kept within the list's width; the offset from the content,
// which scrolls the two together. Placed again as the bubble resizes (a reply streaming
// in) or the content does (rows above it growing, the window resizing).
function track() {
  const el = surface.value
  const list = props.root
  if (!el || !layer.value) return
  if (!el.isConnected || !list) return (surface.value = null)
  const box = el.getBoundingClientRect()
  const view = list.getBoundingClientRect()
  const origin = layer.value.getBoundingClientRect()
  const user = el.dataset.messageSurface === 'user'
  const x = user ? box.left - GAP - SIZE : box.right + GAP
  const left = Math.min(Math.max(x, view.left), view.right - SIZE) - origin.left
  const top = box.bottom - SIZE - origin.top
  if (place.value?.left !== left || place.value?.top !== top) place.value = { left, top }
}
const resized = new ResizeObserver(track)
watch(surface, (el) => {
  resized.disconnect()
  place.value = null
  shown.value++
  if (!el || !layer.value) return
  resized.observe(layer.value)
  resized.observe(el)
  track()
})
watch(
  () => props.enabled,
  (on) => {
    if (!on) surface.value = null
  }
)
onBeforeUnmount(() => {
  resized.disconnect()
  clearTimeout(leaveTimer)
})

function open() {
  const el = surface.value
  const inlineLink = lastHoveredTarget?.closest('a[data-deliverable-ref]')
  const target =
    lastHoveredTarget && !inlineLink && el?.contains(lastHoveredTarget) ? lastHoveredTarget : el
  const hit = target ? menuSurfaceAt(target) : null
  if (!hit || !handle.value) return
  const box = handle.value.getBoundingClientRect()
  // Below the handle, as a button's menu: it does not cover what opened it.
  const point = { x: box.left, y: box.bottom + GAP }
  const sel = selectionWithin(hit.surface)
  emit('open', menuRequest(hit, point, 'pointer', false, sel?.text ?? '', sel?.code ?? false))
}
</script>

<template>
  <div ref="layer" class="message-menu-handle-layer" aria-hidden="true">
    <Transition name="message-menu-handle">
      <button
        v-if="place && !menuOpen"
        :key="shown"
        ref="handle"
        type="button"
        tabindex="-1"
        class="message-menu-handle"
        data-testid="message-menu-handle"
        :style="{ left: `${place.left}px`, top: `${place.top}px` }"
        @mousedown.prevent
        @click="open"
      >
        <MoreVertical class="message-menu-handle-icon" aria-hidden="true" />
      </button>
    </Transition>
  </div>
</template>

<style scoped>
/* Over the content it lies in, the rows positioned within it. */
.message-menu-handle-layer {
  position: absolute;
  inset: 0;
  z-index: 1;
  pointer-events: none;
}
/* Recedes beside the text: the faintest ink, unfilled until it is pointed at. */
.message-menu-handle {
  position: absolute;
  pointer-events: auto;
  display: grid;
  place-items: center;
  width: 24px;
  height: 24px;
  border-radius: 999px;
  color: var(--ink-3);
  cursor: pointer;
  transition:
    background-color 150ms ease,
    color 150ms ease;
}
.message-menu-handle:hover {
  background: var(--fill-1);
  color: var(--ink-2);
}
.message-menu-handle-icon {
  width: 14px;
  height: 14px;
}
/* It fades in a little grown, and out a little quicker. */
.message-menu-handle-enter-active {
  transition:
    opacity var(--motion-fade-duration) var(--motion-fade),
    scale var(--motion-fade-duration) var(--motion-fade);
}
.message-menu-handle-leave-active {
  pointer-events: none;
  transition:
    opacity 120ms ease-in,
    scale 120ms ease-in;
}
.message-menu-handle-enter-from,
.message-menu-handle-leave-to {
  opacity: 0;
  scale: 0.8;
}
@media (prefers-reduced-motion: reduce) {
  .message-menu-handle-enter-from,
  .message-menu-handle-leave-to {
    scale: 1;
  }
}
</style>
