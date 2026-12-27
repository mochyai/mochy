<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import type { LocalRunTiming } from '@/features/chat/types'
import type { ActivityRun } from '@/features/chat/wire'
import { t } from '@/shared/i18n'
import { springDriver, type SpringDriver } from '@/shared/motion/springAnimate'
import AgentSymbol from '@/shared/ui/AgentSymbol.vue'
import { runStatusState, type AgentState } from './agentState'
import CompactSymbol from './CompactSymbol.vue'
import RunActivityVerb from './RunActivityVerb.vue'
import RunActivityName from './RunActivityName.vue'
import { useRunActivity } from './useRunActivity'

const props = defineProps<{
  /** What the card shows: another one's symbol starts fresh, its changes not watched. */
  scope?: string | null
  timing: LocalRunTiming | null
  retryHint: string
  hidden?: boolean
  /** How the last run ended, or what still runs after it; takes the row's words over. */
  notice?: string
  /** The branch's last run as the server reports it, once the stream is done. */
  runStatus?: ActivityRun['status']
  /** A question or confirmation waits on the reader. */
  waiting?: boolean
}>()
// A question parks the run on the reader: the row says so instead of what the run does.
const waitingCopy = computed(() => t('chatUi.activity.waitingCopy'))
const { running, visible, compacting, actorName, verb, label, elapsed } = useRunActivity(
  () => props.timing,
  () => props.retryHint
)
// Preserve the outgoing contents when switching away from what the card showed.
const presentation = shallowRef({
  scope: '',
  symbol: 'rest' as AgentState,
  running: false,
  compacting: false,
  actorName: '',
  verb: '',
  label: '',
  elapsed: '',
  notice: '',
  retryHint: '',
})
const shown = computed(() => !!props.notice || (visible.value && !props.hidden))
watch(
  [
    shown,
    running,
    compacting,
    actorName,
    verb,
    label,
    elapsed,
    waitingCopy,
    () => props.notice,
    () => props.retryHint,
    () => props.runStatus,
    () => props.waiting,
    () => props.scope,
  ],
  () => {
    if (shown.value) {
      presentation.value = {
        scope: props.scope ?? '',
        symbol: props.waiting
          ? 'waiting'
          : running.value
            ? 'working'
            : runStatusState(props.runStatus),
        notice: props.notice ?? '',
        retryHint: running.value ? props.retryHint : '',
        running: running.value,
        compacting: compacting.value,
        actorName: actorName.value,
        verb: verb.value,
        label: props.waiting ? waitingCopy.value : label.value,
        elapsed: elapsed.value,
      }
    }
  },
  { immediate: true }
)

// The labels cross-fade in one place (the leaving one is out of flow). The row is
// right-aligned, so every width in it moves on one layout spring: the labels' from
// the old words to the new, and the timer's, which a notice folds away.
const labels = ref<HTMLElement>()
const timer = ref<HTMLElement>()
const phase = computed(() =>
  presentation.value.notice
    ? `notice:${presentation.value.notice}`
    : presentation.value.symbol === 'waiting'
      ? 'waiting'
      : presentation.value.running
        ? 'running'
        : 'finished'
)
const reduceMotion = window.matchMedia?.('(prefers-reduced-motion: reduce)')
type Widths = { labels: number; timer: number }
const parts = () =>
  labels.value && timer.value ? { labels: labels.value, timer: timer.value } : undefined
const measure = (els: NonNullable<ReturnType<typeof parts>>): Widths => {
  const outer = (el: HTMLElement) => {
    const style = getComputedStyle(el)
    return (
      (parseFloat(style.width) || 0) +
      (parseFloat(style.marginLeft) || 0) +
      (parseFloat(style.marginRight) || 0)
    )
  }
  return { labels: outer(els.labels), timer: outer(els.timer) }
}
// Each part's outer width as one inline width; its margins fold into it.
const write = (values: Partial<Widths>) => {
  const els = parts()
  if (!els) return
  for (const key of Object.keys(values) as (keyof Widths)[]) {
    const style = els[key].style
    style.width = `${values[key]}px`
    style.margin = '0'
    style.overflowX = 'clip'
  }
}
const release = () => {
  const els = parts()
  if (els)
    for (const el of Object.values(els))
      Object.assign(el.style, { width: '', margin: '', overflowX: '' })
}
let widthDriver: SpringDriver | undefined
let from: Widths | undefined
watch(
  phase,
  () => {
    const els = parts()
    from = els && !reduceMotion?.matches ? measure(els) : undefined
  },
  { flush: 'pre' }
)
watch(
  phase,
  () => {
    const els = parts()
    if (!from || !els) return
    release()
    const target = measure(els)
    write(from)
    widthDriver ??= springDriver(write, { motion: 'layout', from, onRest: release })
    widthDriver.to(target, from)
  },
  { flush: 'post' }
)
onBeforeUnmount(() => widthDriver?.stop())
</script>

<template>
  <div class="run-activity-slot" :aria-hidden="!shown">
    <div
      class="run-activity text-glass"
      :class="{ 'is-visible': shown, 'has-notice': !!presentation.notice }"
      :title="presentation.notice || retryHint || presentation.label"
    >
      <span class="run-activity-agent" aria-hidden="true">
        <Transition name="run-symbol">
          <CompactSymbol
            v-if="presentation.compacting"
            key="compact"
            class="run-activity-symbol"
            :size="19"
            :working="visible && !hidden"
          />
          <AgentSymbol
            v-else
            :key="`agent:${presentation.scope}`"
            class="run-activity-symbol"
            :size="19"
            :state="presentation.symbol"
            :paused="!shown"
          />
        </Transition>
      </span>
      <span class="sr-only">{{
        presentation.compacting
          ? t('chatUi.activity.compactingSr')
          : presentation.symbol === 'waiting'
            ? waitingCopy
            : presentation.running
              ? t('chatUi.activity.workingSr')
              : t('chatUi.activity.finishedSr')
      }}</span>
      <span class="sr-only" role="status">{{ presentation.notice || presentation.retryHint }}</span>
      <span ref="labels" class="run-activity-labels" aria-hidden="true">
        <Transition name="run-phrase" appear>
          <span
            :key="phase"
            class="run-activity-label"
            :class="{ 'is-breathing': presentation.running }"
          >
            <span v-if="presentation.notice" class="run-activity-notice">{{
              presentation.notice
            }}</span>
            <span v-else-if="presentation.retryHint" class="run-activity-notice">{{
              presentation.retryHint
            }}</span>
            <span v-else class="run-activity-copy">
              <template v-if="phase === 'running'">
                <RunActivityName :value="presentation.actorName" :paused="hidden || !visible" />
                <span class="run-activity-verb">{{ t('chatUi.activity.runningPrefix') }}</span>
                <RunActivityVerb :key="timing?.runId" :value="presentation.verb" />
                <span class="run-activity-verb">...</span>
              </template>
              <span v-else>{{ presentation.label }}</span>
            </span>
          </span>
        </Transition>
      </span>
      <span
        ref="timer"
        class="run-activity-elapsed"
        :aria-label="t('chatUi.activity.elapsedAria', { elapsed: presentation.elapsed })"
        ><span>{{ presentation.elapsed }}</span></span
      >
    </div>
  </div>
</template>

<style scoped>
.run-activity-slot {
  height: 32px;
  flex-shrink: 0;
  padding: 0 20px;
  display: flex;
  align-items: center;
  justify-content: flex-end;
  color: var(--ink-2);
  font-size: var(--text-xs);
  font-weight: 500;
  pointer-events: none;
  line-height: var(--text-xs--line-height);
}
.run-activity {
  display: flex;
  align-items: center;
  gap: 0;
  min-width: 0;
  max-width: 100%;
  --text-glass-opacity: 0;
  --text-glass-fade: var(--motion-fade-duration) var(--motion-fade);
}
.run-activity.is-visible {
  --text-glass-opacity: 1;
}
.run-activity-agent {
  display: grid;
  place-items: center;
  width: 20px;
  height: 20px;
  margin-right: 2px;
  flex-shrink: 0;
  color: var(--ink-2);
}
.run-activity-symbol {
  grid-area: 1 / 1;
}
.run-symbol-enter-active,
.run-symbol-leave-active {
  transition:
    opacity var(--motion-fade-duration) var(--motion-fade),
    transform var(--motion-pop-duration) var(--motion-pop);
}
.run-symbol-enter-from,
.run-symbol-leave-to {
  opacity: 0;
  transform: scale(0.7);
}
.run-activity-labels {
  position: relative;
  display: grid;
  min-width: 0;
}
.run-activity-label {
  grid-area: 1 / 1;
  min-width: 0;
  white-space: nowrap;
  display: flex;
  align-items: center;
  justify-content: flex-start;
}
.run-activity-copy {
  display: flex;
  align-items: center;
  min-width: 0;
  max-width: 100%;
  transform-origin: left center;
}
.is-breathing .run-activity-copy {
  animation: run-copy-breathe 3.4s cubic-bezier(0.45, 0, 0.55, 1) infinite;
}
/* Faded out, it holds where it is rather than repainting unseen. */
.run-activity:not(.is-visible) .run-activity-copy {
  animation-play-state: paused;
}
.run-activity-notice {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  font-size: 12px;
  font-weight: 400;
}
/* A notice takes the timer's place; the symbol stays to say how the run ended. */
.has-notice .run-activity-elapsed {
  width: 0;
  margin: 0;
  overflow-x: clip;
  opacity: 0;
}
.run-activity-verb {
  flex-shrink: 0;
}
.run-activity-elapsed {
  display: flex;
  justify-content: flex-end;
  margin-left: 6px;
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
  flex-shrink: 0;
  text-align: right;
  font-size: 12px;
  font-weight: 500;
}
/* One tier quieter than the activity line it ends. */
.run-activity-elapsed > span {
  color: var(--ink-3);
}
.run-phrase-enter-active {
  transition: opacity var(--motion-layout-duration) var(--motion-layout);
}
/* Out of flow, where it was: the space moves to the incoming words' width. */
.run-phrase-leave-active {
  position: absolute;
  inset: 0 auto 0 0;
  transition: opacity var(--motion-fade-duration) var(--motion-fade);
}
.run-phrase-enter-from,
.run-phrase-leave-to {
  opacity: 0;
}
@keyframes run-copy-breathe {
  0%,
  100% {
    color: var(--ink-3);
    transform: scale(0.99);
  }
  50% {
    color: var(--ink-2);
    transform: scale(1.012);
  }
}
@media (prefers-reduced-motion: reduce) {
  .run-activity {
    --text-glass-fade: 0s;
  }
  .run-symbol-enter-active,
  .run-symbol-leave-active,
  .run-phrase-enter-active,
  .run-phrase-leave-active {
    transition: none;
  }
  .is-breathing .run-activity-copy {
    animation: none;
  }
}
</style>
