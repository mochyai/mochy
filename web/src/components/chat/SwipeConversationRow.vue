<script setup lang="ts">
import { ref, watch, computed, onMounted, onBeforeUnmount } from 'vue'
import { t } from '@/shared/i18n'
import { Pin, PinOff, SquareUnread, Trash2 } from '@/shared/icons'
import { springValue } from '@/shared/motion/springValue'

const props = defineProps<{
  open: boolean
  pinned: boolean
  unread?: boolean
  disabled?: boolean
  busy?: boolean
  compact?: boolean
}>()
const emit = defineEmits<{
  'update:open': [open: boolean]
  select: []
  pin: []
  read: []
  delete: []
}>()
const row = ref<HTMLElement>()
const rowWidth = ref(Infinity)
const actionWidth = computed(() => Math.min(props.compact ? 264 : 216, rowWidth.value))
let resizeObserver: ResizeObserver | undefined
onMounted(() => {
  const width = row.value?.getBoundingClientRect().width ?? 0
  if (width > 0) rowWidth.value = width
  resizeObserver = new ResizeObserver(([entry]) => {
    if (entry && entry.contentRect.width > 0) rowWidth.value = entry.contentRect.width
  })
  if (row.value) resizeObserver.observe(row.value)
})
const reducedMotion = window.matchMedia('(prefers-reduced-motion: reduce)')
const offset = ref(props.open && !props.disabled ? -actionWidth.value : 0)
const dragging = ref(false)
// The track settles on the layout spring, from where it is on screen and as fast as it
// moves there: a released finger's speed carries on into the settle.
const settle = springValue((value) => (offset.value = value), {
  motion: 'layout',
  from: offset.value,
  onRest: () => (settling.value = false),
})
// Keep the whole track clipped until it has settled.
const settling = ref(false)
const settleTo = (target: number, velocity?: number) => {
  if (reducedMotion.matches) {
    settle.stop()
    offset.value = target
    settling.value = false
    return
  }
  settling.value = true
  settle.to(target, { from: offset.value, velocity })
}
onBeforeUnmount(() => {
  settle.stop()
  resizeObserver?.disconnect()
})
const moving = computed(() => offset.value !== 0 || settling.value)
let gesture: { id: number; x: number; y: number; start: number; axis: 'x' | 'y' | null } | null =
  null
// The finger's recent positions, for its speed when it lets go.
let trail: { t: number; x: number }[] = []
const VELOCITY_WINDOW_MS = 100
// Where a release would carry the row: its speed over iOS's fast scroll deceleration
// (0.99 per ms, so speed × 99ms). A quick flick opens the row as a long drag does.
const PROJECTION_MS = 0.99 / (1 - 0.99)
const releaseVelocity = () => {
  const now = performance.now()
  const recent = trail.filter(({ t }) => now - t <= VELOCITY_WINDOW_MS)
  const first = recent[0]
  const last = recent.at(-1)
  if (!first || !last || last.t - first.t < 1) return 0
  return (last.x - first.x) / (last.t - first.t)
}
let suppressClick = false
watch([() => props.open, actionWidth], ([open]) => {
  if (dragging.value) return
  settleTo(open && !props.disabled ? -actionWidth.value : 0)
})
watch(
  () => props.disabled,
  () => {
    settleTo(0)
    emit('update:open', false)
  }
)
const style = computed(() => ({
  transform: offset.value === 0 ? undefined : `translateX(${offset.value}px)`,
  '--swipe-action-width': `${actionWidth.value / 3}px`,
  '--swipe-right-radius': `calc(var(--radius-md) * ${1 + offset.value / actionWidth.value})`,
}))
const start = (event: PointerEvent) => {
  suppressClick = false
  if (props.disabled || props.busy || !event.isPrimary || event.button !== 0) return
  // Caught mid-settle, the row stays where it is on screen under the finger.
  settle.stop()
  trail = [{ t: performance.now(), x: event.clientX }]
  gesture = {
    id: event.pointerId,
    x: event.clientX,
    y: event.clientY,
    start: offset.value,
    axis: null,
  }
}
const move = (event: PointerEvent) => {
  if (!gesture || event.pointerId !== gesture.id) return
  trail.push({ t: performance.now(), x: event.clientX })
  if (trail.length > 8) trail.shift()
  const dx = event.clientX - gesture.x
  const dy = event.clientY - gesture.y
  if (!gesture.axis && Math.max(Math.abs(dx), Math.abs(dy)) > 8) {
    gesture.axis = Math.abs(dx) > Math.abs(dy) ? 'x' : 'y'
    suppressClick = true
    if (gesture.axis === 'x') {
      dragging.value = true
      settling.value = false
      ;(event.currentTarget as HTMLElement).setPointerCapture(event.pointerId)
    }
  }
  if (gesture.axis !== 'x') return
  event.preventDefault()
  offset.value = Math.max(-actionWidth.value, Math.min(0, gesture.start + dx))
}
const finish = (cancelled = false) => {
  if (gesture?.axis === 'x') {
    const velocity = cancelled ? 0 : releaseVelocity()
    const projected = offset.value + velocity * PROJECTION_MS
    const open = cancelled ? props.open : projected < -actionWidth.value / 3
    dragging.value = false
    settleTo(open ? -actionWidth.value : 0, velocity)
    emit('update:open', open)
  } else if (gesture && offset.value !== (props.open ? -actionWidth.value : 0)) {
    // Pressed mid-settle and let go without dragging: finish the settle.
    settleTo(props.open && !props.disabled ? -actionWidth.value : 0)
  }
  gesture = null
  trail = []
  dragging.value = false
}
const select = () => {
  if (suppressClick) {
    suppressClick = false
    return
  }
  if (props.open) {
    emit('update:open', false)
    return
  }
  emit('select')
}
const action = (name: 'pin' | 'read' | 'delete') => {
  if (suppressClick) {
    suppressClick = false
    return
  }
  if (props.busy) return
  if (name !== 'delete') {
    if (name === 'pin') emit('pin')
    else emit('read')
    emit('update:open', false)
  } else {
    // Keep the track open so content and actions exit left as one row.
    emit('delete')
  }
}
const toggle = (open: boolean) => {
  if (!props.disabled) emit('update:open', open)
}
// Consumed when it closes the row: that is not the first press of the double-Esc stop.
const closeOnEscape = (event: KeyboardEvent) => {
  if (!props.open) return
  event.preventDefault()
  toggle(false)
}
</script>

<template>
  <div
    ref="row"
    class="swipe-row relative"
    :class="{ 'overflow-hidden rounded-md': moving }"
    @keydown.esc="closeOnEscape"
  >
    <div
      class="swipe-track relative"
      :class="{ 'is-dragging': dragging }"
      :style="style"
      @pointerdown="start"
      @pointermove="move"
      @pointerup="finish()"
      @pointercancel="finish(true)"
    >
      <div
        class="swipe-content relative"
        role="button"
        tabindex="0"
        :aria-expanded="disabled ? undefined : open"
        @click="select"
        @keydown.enter.prevent="select"
        @keydown.space.prevent="select"
        @keydown.left.prevent="toggle(true)"
        @keydown.right.prevent="toggle(false)"
        @contextmenu.prevent="toggle(!open)"
      >
        <slot />
      </div>
      <!-- A control of the row's own: on the moving track but outside the row's button. -->
      <div v-if="$slots.accessory" class="contents" @pointerdown.stop>
        <slot name="accessory" />
      </div>
      <!-- Actions sit after the row on the same moving track. -->
      <div
        v-if="!disabled"
        v-show="moving"
        class="swipe-actions absolute inset-y-0 left-full flex"
        :class="{ 'swipe-actions-compact': compact && actionWidth >= 240 }"
        :inert="!open || busy"
        :aria-hidden="!open"
      >
        <button
          type="button"
          class="swipe-action bg-primary text-primary-foreground"
          :disabled="busy"
          @click.stop="action('pin')"
        >
          <PinOff v-if="pinned" class="h-4 w-4 shrink-0" aria-hidden="true" /><Pin
            v-else
            class="h-4 w-4 shrink-0"
            aria-hidden="true"
          />
          {{ pinned ? t('chatUi.sidebar.unpin') : t('chatUi.sidebar.pin') }}
        </button>
        <button
          type="button"
          class="swipe-action bg-warn text-on-warn"
          :disabled="busy"
          @click.stop="action('read')"
        >
          <SquareUnread class="h-4 w-4 shrink-0" aria-hidden="true" />
          {{ unread ? t('chatUi.sidebar.markRead') : t('chatUi.sidebar.markUnread') }}
        </button>
        <button
          type="button"
          class="swipe-action bg-destructive text-white"
          :disabled="busy"
          @click.stop="action('delete')"
        >
          <Trash2 class="h-4 w-4 shrink-0" aria-hidden="true" />{{ t('chatUi.sidebar.delete') }}
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.swipe-track {
  touch-action: pan-y;
  user-select: none;
}
.swipe-track :deep(.swipe-surface) {
  border-top-right-radius: var(--swipe-right-radius);
  border-bottom-right-radius: var(--swipe-right-radius);
  transition:
    padding-inline var(--motion-layout-duration) var(--motion-layout),
    column-gap var(--motion-layout-duration) var(--motion-layout),
    background-color 200ms var(--default-transition-timing-function, ease),
    box-shadow 200ms var(--default-transition-timing-function, ease);
}
.swipe-action {
  flex: 0 0 var(--swipe-action-width);
  width: var(--swipe-action-width);
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 5px;
  font-size: 12px;
}
.swipe-actions-compact .swipe-action {
  flex-direction: row;
  gap: 4px;
  white-space: nowrap;
}
.swipe-action:disabled {
  opacity: 0.5;
}
@media (prefers-reduced-motion: reduce) {
  .swipe-track :deep(.swipe-surface) {
    transition: none;
  }
}
</style>
