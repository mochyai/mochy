<template>
  <Teleport to="body">
    <!-- A confirmation sits above whatever dialog asked for it, whichever mounted first. -->
    <Transition name="dialog" appear :duration="transitionDuration">
      <div
        v-if="isOpen"
        class="dialog-scrim fixed inset-0 flex items-end px-2 pt-10 pb-[max(0.5rem,env(safe-area-inset-bottom))] md:items-center md:justify-center md:p-4"
        :class="role === 'alertdialog' ? 'z-[110]' : 'z-[100]'"
        @keydown.escape.prevent="close"
        @keydown.tab="trapTab"
      >
        <div
          class="dialog-backdrop-layer absolute inset-0"
          :class="{ 'is-dragging': dragging }"
          :style="backdropDragStyle"
          aria-hidden="true"
          @click="close"
        />
        <div
          ref="panelRef"
          :role="role"
          aria-modal="true"
          :aria-labelledby="label ? undefined : (labelledby ?? headingId)"
          :aria-label="label"
          tabindex="-1"
          :class="[
            'dialog-panel workspace-popover relative z-[1] flex max-h-full w-full flex-col overflow-hidden rounded-2xl md:rounded-xl outline-none',
            { 'is-dragging': dragging || settling },
            maxWidth,
            containerClass,
          ]"
          :style="panelDragStyle"
          @pointerdown="onPointerDown"
        >
          <!-- Mobile drag handle -->
          <div
            data-sheet-handle
            class="md:hidden flex shrink-0 justify-center pt-2.5 pb-1.5 cursor-grab active:cursor-grabbing select-none touch-none"
            aria-hidden="true"
          >
            <div class="h-1 w-9 rounded-full bg-line-strong" />
          </div>

          <slot />
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from 'vue'
import { useMediaQuery } from '@/shared/composables/useMediaQuery'
import { springValue } from '@/shared/motion/springValue'
import { MOTION } from '@/shared/motion/tokens'

const props = withDefaults(
  defineProps<{
    isOpen: boolean
    maxWidth?: string
    containerClass?: string
    /** Id of the element that names the dialog; defaults to the first heading inside it. */
    labelledby?: string
    /** A name for a dialog with no visible title; wins over labelledby. */
    label?: string
    role?: 'dialog' | 'alertdialog'
  }>(),
  {
    maxWidth: 'md:max-w-xl',
    containerClass: '',
    labelledby: undefined,
    label: undefined,
    role: 'dialog',
  }
)

const emit = defineEmits<{
  (e: 'close'): void
}>()

const panelRef = ref<HTMLElement | null>(null)
const headingId = ref<string>()
const fallbackId = useId()

const isMobile = useMediaQuery('(max-width: 767.98px)')
const reducedMotion = useMediaQuery('(prefers-reduced-motion: reduce)')

const transitionDuration = computed(() => {
  if (reducedMotion.value) return 0
  if (isMobile.value) {
    return { enter: MOTION.layout.duration, leave: MOTION.layout.duration }
  }
  return { enter: MOTION.fade.duration, leave: MOTION.fade.duration }
})

const close = () => {
  emit('close')
}

// Mobile swipe-down-to-dismiss: tracks the pointer 1:1 downward (rubber-banding upward)
// and hands release velocity to the layout spring, using the same projection constant as
// SwipeConversationRow.vue.
const VELOCITY_WINDOW_MS = 100
const PROJECTION_MS = 0.99 / (1 - 0.99)
const DRAG_LOCK_PX = 6
const NON_DRAG_SELECTOR =
  'button, input, textarea, select, a, label, [role="option"], [role="checkbox"], [role="radio"], [role="listbox"], .overflow-y-auto'

const dragOffset = ref(0)
const dragging = ref(false)
const settling = ref(false)
const panelHeight = ref(320)

const settle = springValue(
  (value) => {
    dragOffset.value = value
  },
  {
    motion: 'layout',
    from: 0,
    onRest: () => {
      settling.value = false
    },
  }
)

interface DragGesture {
  id: number
  startX: number
  startY: number
  startOffset: number
  axis: 'x' | 'y' | null
}

let gesture: DragGesture | null = null
let trail: { t: number; y: number }[] = []

const releaseVelocity = () => {
  const now = performance.now()
  const recent = trail.filter(({ t }) => now - t <= VELOCITY_WINDOW_MS)
  const first = recent[0]
  const last = recent.at(-1)
  if (!first || !last || last.t - first.t < 1) return 0
  return (last.y - first.y) / (last.t - first.t)
}

const detachWindowPointer = () => {
  window.removeEventListener('pointermove', onPointerMove)
  window.removeEventListener('pointerup', onPointerEnd)
  window.removeEventListener('pointercancel', onPointerEnd)
}

const onPointerMove = (e: PointerEvent) => {
  if (!gesture || e.pointerId !== gesture.id) return
  const dx = e.clientX - gesture.startX
  const dy = e.clientY - gesture.startY
  if (gesture.axis === null) {
    if (Math.hypot(dx, dy) < DRAG_LOCK_PX) return
    if (Math.abs(dx) > Math.abs(dy)) {
      gesture = null
      trail = []
      detachWindowPointer()
      return
    }
    gesture.axis = 'y'
    dragging.value = true
    settling.value = false
    settle.stop()
  }
  const raw = gesture.startOffset + dy
  dragOffset.value = raw >= 0 ? raw : raw * 0.15
  trail.push({ t: performance.now(), y: e.clientY })
  if (trail.length > 16) trail.shift()
}

const onPointerEnd = (e: PointerEvent) => {
  if (!gesture || e.pointerId !== gesture.id) return
  const engaged = gesture.axis === 'y'
  gesture = null
  detachWindowPointer()
  if (!engaged) {
    trail = []
    return
  }
  dragging.value = false
  const velocity = releaseVelocity()
  trail = []

  const canceled = e.type === 'pointercancel'
  const threshold = Math.min(120, panelHeight.value * 0.28)
  if (
    !canceled &&
    dragOffset.value > 0 &&
    dragOffset.value + velocity * PROJECTION_MS > threshold
  ) {
    // Keep dragOffset where the finger released so Vue's leave transform composes
    // additively via CSS `translate` + `transform` without snapping back to 0.
    close()
    return
  }

  if (reducedMotion.value) {
    settle.stop()
    dragOffset.value = 0
    settling.value = false
    return
  }
  settling.value = true
  settle.to(0, { from: dragOffset.value, velocity })
}

const onPointerDown = (e: PointerEvent) => {
  if (e.button !== 0 && e.pointerType === 'mouse') return
  if (!isMobile.value) return
  const panel = panelRef.value
  if (!panel) return
  const target = e.target as Element | null
  if (!target) return
  const onHandle = !!target.closest('[data-sheet-handle]')
  if (!onHandle && target.closest(NON_DRAG_SELECTOR)) return

  const measured = panel.getBoundingClientRect().height
  if (measured > 0) panelHeight.value = measured
  gesture = {
    id: e.pointerId,
    startX: e.clientX,
    startY: e.clientY,
    startOffset: dragOffset.value,
    axis: null,
  }
  trail = [{ t: performance.now(), y: e.clientY }]
  window.addEventListener('pointermove', onPointerMove)
  window.addEventListener('pointerup', onPointerEnd)
  window.addEventListener('pointercancel', onPointerEnd)
}

const panelDragStyle = computed(() =>
  dragOffset.value !== 0 ? { translate: `0 ${dragOffset.value}px` } : undefined
)
const backdropDragStyle = computed(() =>
  dragOffset.value > 0
    ? {
        '--backdrop-drag-op': String(
          Math.max(0, 1 - dragOffset.value / Math.max(1, panelHeight.value))
        ),
      }
    : undefined
)

onBeforeUnmount(() => {
  detachWindowPointer()
  settle.stop()
})

// Focus goes into the dialog when it opens and back to what opened it when it closes,
// however it closes. The panel itself takes focus: focusing its first field would raise
// the on-screen keyboard over a sheet that only opened.
let opener: HTMLElement | null = null
watch(
  () => props.isOpen,
  (open) => {
    gesture = null
    trail = []
    detachWindowPointer()
    settle.stop()
    dragging.value = false
    settling.value = false
    if (open) {
      dragOffset.value = 0
      opener = document.activeElement as HTMLElement | null
      return
    }
    const el = opener
    opener = null
    nextTick(() => {
      if (el?.isConnected) el.focus({ preventScroll: true })
    })
  },
  { immediate: true }
)
watch(panelRef, (el) => {
  if (!el) return
  if (!props.labelledby && !props.label) {
    const heading = el.querySelector('h1, h2, h3, h4, h5, h6')
    if (heading && !heading.id) heading.id = fallbackId
    headingId.value = heading?.id
  }
  nextTick(() => el.focus({ preventScroll: true }))
})

// Tab and Shift+Tab cycle inside the dialog.
const tabbables = (panel: HTMLElement) =>
  [
    ...panel.querySelectorAll<HTMLElement>(
      'a[href], button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea:not(:disabled), [tabindex]'
    ),
  ].filter((el) => el.tabIndex >= 0 && !el.closest('[inert]') && el.getClientRects().length > 0)
const trapTab = (e: KeyboardEvent) => {
  const panel = panelRef.value
  if (!panel) return
  const items = tabbables(panel)
  const first = items[0]
  const last = items[items.length - 1]
  const active = document.activeElement
  if (!first || !last) {
    e.preventDefault()
    panel.focus()
  } else if (e.shiftKey && (active === first || active === panel)) {
    e.preventDefault()
    last.focus()
  } else if (!e.shiftKey && active === last) {
    e.preventDefault()
    first.focus()
  }
}
</script>

<style scoped>
/* The scrim sits on a sibling layer rather than on .dialog-scrim so its blur does not turn
   the outer container into a 4px backdrop root; mobile bottom sheets keep genuine 20px Tier-3
   .workspace-popover glass over the dimmed scene, while desktop centered modals stay high-occlusion
   via --popover-bg: var(--raised). */
.dialog-backdrop-layer {
  background-color: hsl(var(--dialog-backdrop) / var(--dialog-backdrop-op));
  opacity: var(--backdrop-drag-op, 1);
  -webkit-backdrop-filter: blur(4px);
  backdrop-filter: blur(4px);
  transition: opacity var(--motion-fade-duration) var(--motion-fade);
}
.dialog-backdrop-layer.is-dragging {
  transition: none;
}

/* Keep pointer events off while leaving so rapid taps pass straight through. */
.dialog-leave-active {
  pointer-events: none;
}

.dialog-enter-from .dialog-backdrop-layer,
.dialog-leave-to .dialog-backdrop-layer {
  opacity: 0;
}

@media (max-width: 767.98px) {
  .dialog-panel {
    transition: transform var(--motion-layout-duration) var(--motion-layout);
  }
  .dialog-panel.is-dragging {
    transition: none;
  }
  .dialog-enter-from .dialog-panel,
  .dialog-leave-to .dialog-panel {
    transform: translate3d(0, calc(100% + max(1rem, env(safe-area-inset-bottom)) + 1rem), 0);
  }
}

@media (min-width: 768px) {
  .dialog-panel {
    --popover-bg: var(--raised);
    -webkit-backdrop-filter: none;
    backdrop-filter: none;
    transition: opacity var(--motion-fade-duration) var(--motion-fade);
  }
  .dialog-enter-from .dialog-panel,
  .dialog-leave-to .dialog-panel {
    opacity: 0;
  }
}

@media (prefers-reduced-transparency: reduce), (forced-colors: active) {
  .dialog-backdrop-layer {
    -webkit-backdrop-filter: none;
    backdrop-filter: none;
  }
}

@media (prefers-reduced-motion: reduce) {
  .dialog-backdrop-layer,
  .dialog-panel {
    transition: none;
  }
  .dialog-enter-from .dialog-panel,
  .dialog-leave-to .dialog-panel {
    transform: none;
  }
}
</style>
