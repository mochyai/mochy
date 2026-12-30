<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/shared/i18n'
import { ChevronDown, MessageQuestion } from '@/shared/icons'
import ToolCallFlipCount from './ToolCallFlipCount.vue'

const props = withDefaults(
  defineProps<{ count?: number; completed?: boolean; waiting?: boolean; lifted?: boolean }>(),
  { count: 0, completed: false, waiting: false, lifted: false }
)
const emit = defineEmits<{ activate: [] }>()
// iOS drops the click of a tap when the page changes under the finger (a history
// row mounting as the list coasts): only mouseover follows. A touch lifted on the
// button is the tap; a pointer click after it, when it does come, belongs to that
// same press. A keyboard click (detail 0) never does.
let released = false
const release = (event: PointerEvent) => {
  if (event.pointerType === 'mouse') return
  const r = (event.currentTarget as HTMLElement).getBoundingClientRect()
  const { clientX: x, clientY: y } = event
  if (x < r.left || x > r.right || y < r.top || y > r.bottom) return
  released = true
  emit('activate')
}
const click = (event: MouseEvent) => {
  if (!released || event.detail === 0) emit('activate')
  released = false
}
// A run held on the user outranks news: nothing else moves until they answer.
const state = computed(() =>
  props.waiting ? 'waiting' : props.completed ? 'completed' : props.count > 0 ? 'count' : 'idle'
)
const label = computed(() =>
  props.waiting
    ? t('chatUi.bottom.waiting')
    : props.completed
      ? t('chatUi.bottom.completed')
      : props.count > 0
        ? t('chatUi.bottom.newBubbles', { count: props.count })
        : t('chatUi.bottom.idle')
)
</script>

<template>
  <button
    type="button"
    class="absolute right-2 z-[100] grid place-items-center h-12 w-11 text-ink-2 hover:text-ink"
    :class="lifted ? 'bottom-14' : 'bottom-1'"
    data-keyboard-bottom-button
    :data-bottom-state="state"
    :aria-label="label"
    :title="label"
    @pointerdown="released = false"
    @pointerup="release"
    @click="click"
  >
    <span
      class="bottom-button-surface grid place-items-center border-[0.5px] border-edge shadow-1 backdrop-blur-md"
      :class="{
        'bottom-button-pin': state !== 'idle',
        'bottom-button-count': state === 'count',
        'bottom-button-complete': state === 'completed',
        'bottom-button-waiting': state === 'waiting',
      }"
    >
      <span class="bottom-button-content">
        <Transition name="bottom-symbol">
          <MessageQuestion
            v-if="state === 'waiting'"
            key="waiting"
            class="bottom-button-symbol h-4 w-4"
          />
          <svg
            v-else-if="state === 'completed'"
            key="completed"
            class="bottom-button-symbol h-4 w-4"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="2.5"
            stroke-linecap="round"
            stroke-linejoin="round"
            aria-hidden="true"
          >
            <path class="bottom-button-check-stroke" d="m4 12 5 5L20 6" pathLength="1" />
          </svg>
          <span
            v-else-if="state === 'count'"
            key="count"
            class="bottom-button-symbol bottom-button-number text-xs font-semibold tabular-nums"
          >
            <ToolCallFlipCount
              :value="Math.min(count, 99)"
              tone="neutral"
              direction="up"
              :animate="true"
              :bidirectional="true"
            />
            <span
              class="bottom-button-plus"
              :class="{ 'is-visible': count > 99 }"
              aria-hidden="true"
              >+</span
            >
          </span>
          <ChevronDown v-else key="idle" class="bottom-button-symbol h-4 w-4" />
        </Transition>
      </span>
    </span>
  </button>
</template>

<style scoped>
.bottom-button-surface {
  width: 32px;
  height: 32px;
  margin-bottom: 0;
  border-radius: 50% 50% 50% 50%;
  /* Keep the morphing corner pointed down throughout the transition. */
  transform: rotate(45deg);
  background: hsl(var(--background) / 0.8);
  transition:
    border-radius var(--motion-layout-duration) var(--motion-layout),
    margin-bottom var(--motion-layout-duration) var(--motion-layout),
    background-color var(--motion-fade-duration) var(--motion-fade),
    color var(--motion-fade-duration) var(--motion-fade);
}
.bottom-button-pin {
  margin-bottom: 7px;
  border-radius: 50% 50% 4px 50%;
}
.bottom-button-content {
  display: grid;
  place-items: center;
  transform: rotate(-45deg);
}
.bottom-button-symbol {
  grid-area: 1 / 1;
}
.bottom-button-check-stroke {
  stroke-dasharray: 1;
  stroke-dashoffset: 0;
  animation: bottom-check-draw 320ms ease-out both;
}
@keyframes bottom-check-draw {
  from {
    stroke-dashoffset: 1;
  }
  to {
    stroke-dashoffset: 0;
  }
}
.bottom-button-number {
  display: inline-flex;
  align-items: center;
}
.bottom-button-plus {
  max-width: 0;
  opacity: 0;
  overflow: hidden;
  transition:
    max-width var(--motion-layout-duration) var(--motion-layout),
    opacity var(--motion-fade-duration) var(--motion-fade);
}
.bottom-button-plus.is-visible {
  max-width: 0.8em;
  opacity: 1;
}
.bottom-button-count {
  background: color-mix(in srgb, hsl(var(--background) / 0.8) 78%, #3b82f6 22%);
  color: #3b82f6;
}
.bottom-button-complete {
  background: color-mix(in srgb, hsl(var(--background) / 0.8) 78%, #22c55e 22%);
  color: #16a34a;
}
.bottom-button-waiting {
  background: color-mix(in srgb, hsl(var(--background) / 0.8) 78%, hsl(var(--primary)) 22%);
  color: hsl(var(--primary));
}
.bottom-symbol-enter-active,
.bottom-symbol-leave-active {
  transition:
    opacity var(--motion-fade-duration) var(--motion-fade),
    transform var(--motion-fade-duration) var(--motion-fade);
}
.bottom-symbol-enter-from {
  opacity: 0;
  transform: translateY(4px) scale(0.8);
}
.bottom-symbol-leave-to {
  opacity: 0;
  transform: translateY(-4px) scale(0.8);
}
@media (prefers-reduced-motion: reduce) {
  .bottom-button-check-stroke {
    animation: none;
  }
  .bottom-button-surface,
  .bottom-button-content,
  .bottom-button-plus,
  .bottom-symbol-enter-active,
  .bottom-symbol-leave-active {
    transition: none;
  }
}
</style>
