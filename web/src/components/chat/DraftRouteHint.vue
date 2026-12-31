<script setup lang="ts">
// Where the next request goes, said where the next user bubble will land: the user
// side's counterpart of the switch hint under a reply ("已从 X 切换到 Y"), under the
// user side's waiting dots, the bubble about to be.
import { computed, onUnmounted, ref, shallowRef, watch } from 'vue'
import { t } from '@/shared/i18n'
import { describeSkipped, type NextRoute } from '@/features/provider'
import { USER_BUBBLE_WIDTH_CLASS, USER_WAITING_PILL_CLASS } from './messageBubble/bubbleWidth'
import StreamWaitingDots from './StreamWaitingDots.vue'

const props = defineProps<{
  /** Given only while the composer holds a draft. */
  route?: NextRoute | null
  /** A newer route is being checked (the model changed under the draft). */
  checking?: boolean
}>()

const describe = (route: NextRoute) => {
  const first = route.skipped[0]?.providerName
  if (!route.via) return t('chatUi.routeHint.unavailable', { first: first ?? '' })
  if (first) return t('chatUi.routeHint.switch', { first, next: route.via.providerName })
  return route.via.sticky
    ? t('chatUi.routeHint.cached', { channel: route.via.providerName })
    : t('chatUi.routeHint.use', { channel: route.via.providerName })
}
const text = computed(() => (props.route ? describe(props.route) : ''))
// The words stay while the line folds away, so they leave with it.
const shown = shallowRef<NextRoute | null>(null)
watch(
  () => props.route,
  (route) => {
    if (route) shown.value = route
  },
  { immediate: true }
)
const shownText = computed(() => (shown.value ? describe(shown.value) : ''))
// Why the first channel is skipped; the line itself says where it goes instead.
const title = computed(() =>
  shown.value?.skipped.length ? describeSkipped(shown.value.skipped) : undefined
)

// A model changed under a draft drops its route while the new one is checked: an open
// line keeps its place until the answer, instead of closing and opening again.
const holding = ref(false)
watch([text, () => !!props.checking], ([now, checking], [before]) => {
  holding.value = !now && checking && (!!before || holding.value)
})

const open = computed(() => !!text.value || holding.value)
// Sent rather than cleared: the bubble takes the dots' place at once while the route
// words leave out-of-flow from where they sat, behind the expanding bubble.
const handedOff = ref(false)
const fold = ref<HTMLElement | null>(null)
const textEl = ref<HTMLElement | null>(null)
const reducedMotion = window.matchMedia('(prefers-reduced-motion: reduce)')
let exitId = 0
const exiting = shallowRef<{
  id: number
  text: string
  style: Record<string, string>
} | null>(null)
const clearExit = () => {
  exiting.value = null
}
// Positioned against the scroll content containing block (offsetParent) so the exiting
// words stay at their pre-send coordinates, scroll with the conversation, never affect
// layout, and paint at z-index: -1 below the message list inside its isolated host.
const startExit = () => {
  const el = textEl.value
  const host = el?.offsetParent as HTMLElement | null
  if (
    !text.value ||
    reducedMotion.matches ||
    !el ||
    !host ||
    getComputedStyle(host).position === 'static'
  ) {
    exiting.value = null
    return
  }
  const opacity = parseFloat(getComputedStyle(el).opacity)
  const box = el.getBoundingClientRect()
  if (!(opacity > 0.01) || !box.width || !box.height) {
    exiting.value = null
    return
  }
  const hostBox = host.getBoundingClientRect()
  exiting.value = {
    id: ++exitId,
    text: text.value,
    style: {
      top: `${box.top - hostBox.top - host.clientTop}px`,
      left: `${box.left - hostBox.left - host.clientLeft}px`,
      width: `${box.width}px`,
      '--exit-opacity': String(opacity),
    },
  }
}
reducedMotion.addEventListener?.('change', clearExit)
onUnmounted(() => {
  reducedMotion.removeEventListener?.('change', clearExit)
})
const emit = defineEmits<{
  /** About to open, before the patch: the list is still where it was read from. */
  opening: []
  /** Open at its full height, in the patch's own task: the list carries what is above. */
  opened: []
}>()
watch(open, (isOpen) => {
  if (!isOpen) return
  exiting.value = null
  handedOff.value = false
  fold.value?.style.removeProperty('grid-template-rows')
  fold.value?.style.removeProperty('transition')
  emit('opening')
})
watch(open, (isOpen) => isOpen && emit('opened'), { flush: 'post' })
defineExpose({
  /**
   * The room the line takes, when its dots show: the sent bubble opens from them there,
   * its row holding that room meanwhile.
   */
  handOff(): number | undefined {
    const room = open.value ? fold.value?.getBoundingClientRect().height : undefined
    startExit()
    handedOff.value = true
    return room
  },
  /**
   * The sent bubble's row opened in this place: close the line in the same layout,
   * so the conversation moves once, by the row less this line (ChatCard carries that
   * on the layout spring), instead of rising for the row and sinking for the line.
   */
  settle() {
    if (!handedOff.value || !fold.value) return
    fold.value.style.transition = 'none'
    fold.value.style.gridTemplateRows = '0fr'
  },
})
</script>

<template>
  <div
    class="draft-route"
    :class="{ 'is-open': open, 'is-holding': holding, 'is-handed-off': handedOff }"
    data-testid="draft-route-hint"
  >
    <div ref="fold" class="draft-route-fold">
      <div class="draft-route-body">
        <div class="ml-auto flex flex-col items-end" :class="USER_BUBBLE_WIDTH_CLASS">
          <div class="draft-route-pill" :class="USER_WAITING_PILL_CLASS" aria-hidden="true">
            <StreamWaitingDots />
          </div>
          <p
            ref="textEl"
            class="draft-route-text mr-1 mt-1 text-right text-xs text-ink-3 break-words"
            :title="open ? title : undefined"
            :aria-hidden="!open"
          >
            {{ shownText }}
          </p>
        </div>
      </div>
    </div>
    <p
      v-if="exiting"
      :key="exiting.id"
      class="draft-route-exiting text-right text-xs text-ink-3 break-words"
      aria-hidden="true"
      data-draft-route-exiting="true"
      :style="exiting.style"
      @animationend="exiting = null"
    >
      {{ exiting.text }}
    </p>
    <span class="sr-only" role="status">{{ text }}</span>
  </div>
</template>

<style scoped>
/* The last child of a space-y-6 stack, pulled back over its 24px gap: the dots stand
   where the sent bubble's row will, right under the row above (each row keeps its own
   spacing below it), the words under them. */
.draft-route {
  margin-top: -24px;
}
/* Closing or opening as the draft changes. A send closes it at once instead, in the
   layout the bubble's row opens in (settle), so the list moves along one curve. */
.draft-route-fold {
  display: grid;
  grid-template-rows: 0fr;
  transition: grid-template-rows var(--motion-layout-duration) var(--motion-layout) 100ms;
}
.draft-route.is-handed-off .draft-route-fold {
  transition-delay: 0ms;
}
/* It opens at its full height at once, as a new row does: the list carries the rows
   above up from where they were (ChatCard). Growing it frame by frame instead, the
   pinned list trails the growth and the dots, already at their place, sink and rise. */
.draft-route.is-open .draft-route-fold {
  grid-template-rows: 1fr;
  transition: none;
}
/* Not clipped, so the dots keep their bubble's shadow. Closed, what it shows stands
   unseen above the fold, and lets the pointer through to the rows. */
.draft-route-body {
  display: flex;
  flex-direction: column;
  justify-content: flex-end;
  min-height: 0;
  pointer-events: none;
}
/* The dots pop in from their tail corner, as the bubble they become does. */
.draft-route-pill {
  transform-origin: bottom right;
  opacity: 0;
  transform: scale(0.4);
  transition:
    opacity var(--motion-fade-duration) var(--motion-fade),
    transform var(--motion-fade-duration) var(--motion-fade);
}
.draft-route.is-open:not(.is-handed-off) .draft-route-pill {
  opacity: 1;
  transform: none;
  transition:
    opacity var(--motion-fade-duration) var(--motion-fade),
    transform var(--motion-pop-duration) var(--motion-pop);
}
/* Closed, the dots hold still: nothing runs under a conversation nobody writes in. */
.draft-route:not(.is-open) .draft-route-pill :deep(span) {
  animation-play-state: paused;
}
/* Rising a little as the user bubble does, without its scale: small type blurs. */
.draft-route-text {
  opacity: 0;
  transform: translateY(6px);
  transition:
    opacity var(--motion-fade-duration) var(--motion-fade),
    transform var(--motion-fade-duration) var(--motion-fade);
}
.draft-route.is-open:not(.is-holding, .is-handed-off) .draft-route-text {
  pointer-events: auto;
  opacity: 1;
  transform: none;
  transition:
    opacity var(--motion-fade-duration) var(--motion-fade) 80ms,
    transform var(--motion-layout-duration) var(--motion-layout) 80ms;
}
/* The new rows go in above this line, and it closes in their layout: the in-flow dots
   and words hide in the send's own frame so the bubble replaces the dots in place, while
   .draft-route-exiting fades the words out behind the bubble from their pre-send position. */
.draft-route.is-handed-off .draft-route-pill,
.draft-route.is-handed-off .draft-route-text {
  opacity: 0;
  transition: none;
}
.draft-route-exiting {
  position: absolute;
  z-index: -1;
  margin: 0;
  pointer-events: none;
  animation: draft-route-exit var(--motion-fade-duration) var(--motion-fade) forwards;
}
@keyframes draft-route-exit {
  from {
    opacity: var(--exit-opacity, 1);
    transform: translateY(0);
  }
  to {
    opacity: 0;
    transform: translateY(6px);
  }
}
@media (prefers-reduced-motion: reduce) {
  .draft-route-fold,
  .draft-route-pill,
  .draft-route-text {
    transition: none !important;
  }
  .draft-route-exiting {
    animation: none;
  }
}
</style>
