<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { t } from '@/shared/i18n'
import {
  AlertCircle,
  AnimatedCheck,
  ChevronRight,
  Loader2,
  MessageQuestion,
  RotateCcw,
  Footprints,
  Square,
  Timer,
  XCircle,
} from '@/shared/icons'
import type { Message, MessageBranchInfo } from '@/features/chat'
import type { TodoChapterSummary } from '@/features/chat/utils/todoChapters'
import type { CompactionDividerState } from '../compaction/useCompactionDividerState'
import { formatRunElapsed } from '../useRunActivity'
import RowTopChrome from '../messageBubble/RowTopChrome.vue'
import MessageSenderHeader from '../messageBubble/MessageSenderHeader.vue'
import AssistantBranchPager from '../messageBubble/AssistantBranchPager.vue'
import StallPill from '../messageBubble/StallPill.vue'
import { ASSISTANT_BUBBLE_WIDTH_CLASS } from '../messageBubble/bubbleWidth'

export type TodoChapterVisualPhase = 'placeholder' | 'revealing' | 'completing' | 'idle'

const props = defineProps<{
  chapter: TodoChapterSummary
  labelSource: Message
  rowKey: string
  visualPhase?: TodoChapterVisualPhase
  wipeDurationMs?: number
  hideLabel?: boolean
  showTimeSeparator?: boolean
  animateTimeSeparator?: boolean
  dividerState?: CompactionDividerState
  dividerSummary?: string
  animateDivider?: boolean
  branchInfo?: MessageBranchInfo
  branchDisabled?: boolean
  canRetry?: boolean
  stalled?: boolean
  stallHandedOff?: boolean
  isNew?: boolean
  sharing?: boolean
  exporting?: boolean
  chosen?: boolean
}>()

const emit = defineEmits<{
  toggle: [chapterId: string, triggerEl: HTMLElement | null]
  'divider-entered': []
  branch: [sessionId: string]
  retry: [messageId: string]
}>()

const triggerRef = ref<HTMLButtonElement | null>(null)

const now = ref(Date.now())
watch(
  () => (props.chapter.finishedAt === undefined ? props.chapter.startedAt : undefined),
  (start, _, onCleanup) => {
    if (start === undefined) return
    now.value = Date.now()
    const interval = setInterval(() => {
      now.value = Date.now()
    }, 1000)
    onCleanup(() => clearInterval(interval))
  },
  { immediate: true }
)
const elapsed = computed(() => {
  const { startedAt, finishedAt } = props.chapter
  if (startedAt === undefined || (finishedAt !== undefined && finishedAt < startedAt)) return ''
  return formatRunElapsed((finishedAt ?? now.value) - startedAt)
})

const activeVisualPhase = computed<TodoChapterVisualPhase>(() => props.visualPhase ?? 'idle')
const isLocked = computed(() => !!props.sharing || props.chapter.forceExpanded)
const hasBranches = computed(() => (props.branchInfo?.total ?? 0) > 1)
const showTurnEndControls = computed(() => !props.sharing && (hasBranches.value || props.canRetry))

const titleClass = computed(() => {
  switch (props.chapter.status) {
    case 'in_progress':
    case 'blocked':
    case 'failed':
      return isLocked.value
        ? 'font-medium text-ink-soft'
        : 'font-medium text-ink-soft group-hover:text-ink'
    case 'cancelled':
      return isLocked.value
        ? 'font-normal text-ink-3'
        : 'font-normal text-ink-3 group-hover:text-ink-2'
    default:
      return isLocked.value
        ? 'font-normal text-ink-2'
        : 'font-normal text-ink-2 group-hover:text-ink'
  }
})

const abnormalStatusBadge = computed(() => {
  if (props.chapter.status === 'blocked')
    return { label: t('chatUi.chapter.pendingConfirm'), cls: 'font-medium text-accent-ink' }
  if (props.chapter.status === 'failed')
    return { label: t('chatUi.chapter.failed'), cls: 'font-medium text-danger-ink' }
  if (props.chapter.status === 'aborted')
    return { label: t('chatUi.chapter.aborted'), cls: 'text-ink-3' }
  return null
})

const triggerTitle = computed(() => {
  if (props.chapter.status === 'blocked' && props.chapter.forceExpanded) {
    return t('chatUi.chapter.keepExpandedHint')
  }
  if (props.chapter.status === 'cancelled') return t('chatUi.chapter.cancelled')
  if (props.chapter.status === 'failed') return t('chatUi.chapter.executionFailed')
  if (props.chapter.status === 'aborted') return t('chatUi.chapter.aborted')
  return undefined
})

const handleToggle = () => {
  if (isLocked.value) return
  emit('toggle', props.chapter.id, triggerRef.value)
}
</script>

<template>
  <div class="flow-root" :class="sharing && !chosen ? 'opacity-45' : ''">
    <RowTopChrome
      :row-key="rowKey"
      :timestamp="labelSource.timestamp"
      :sharing="sharing"
      :show-time-separator="showTimeSeparator"
      :animate-time-separator="animateTimeSeparator"
      :divider-state="dividerState"
      :divider-summary="dividerSummary ?? labelSource.compactionSummary"
      :animate-divider="animateDivider"
      @divider-entered="emit('divider-entered')"
    />

    <MessageSenderHeader v-if="!hideLabel" :message="labelSource" :animate="isNew" />

    <div
      data-testid="todo-chapter-row"
      :data-chapter-id="chapter.id"
      :data-chapter-status="chapter.status"
      :data-expanded="chapter.expanded ? 'true' : 'false'"
      :data-visual-phase="activeVisualPhase"
      :class="['mb-1 flex flex-col items-start', ASSISTANT_BUBBLE_WIDTH_CLASS]"
    >
      <button
        ref="triggerRef"
        type="button"
        data-testid="todo-chapter-toggle"
        :aria-expanded="chapter.expanded"
        :disabled="isLocked"
        :title="triggerTitle"
        :style="wipeDurationMs ? { '--chapter-wipe-duration': `${wipeDurationMs}ms` } : undefined"
        class="group relative -ml-0.5 inline-flex max-w-full items-center rounded-md px-1.5 py-0.5 text-left text-xs select-none focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
        :class="isLocked ? 'cursor-default' : 'cursor-pointer'"
        @click="handleToggle"
      >
        <span
          v-if="activeVisualPhase === 'completing'"
          class="todo-chapter-pulse-bloom pointer-events-none absolute -inset-x-2.5 -inset-y-1.5 z-0"
          aria-hidden="true"
        />
        <span
          v-if="activeVisualPhase === 'completing'"
          class="todo-chapter-pulse-track pointer-events-none absolute -inset-x-2 -inset-y-1.5 z-0 overflow-hidden"
          aria-hidden="true"
        >
          <span class="todo-chapter-pulse-sweep absolute inset-0" />
        </span>

        <span
          class="todo-chapter-hud-content relative z-10 inline-flex min-w-0 max-w-full items-center gap-1.5"
          :class="{
            'todo-chapter-hud-content--hidden': activeVisualPhase === 'placeholder',
            'todo-chapter-hud-content--revealing': activeVisualPhase === 'revealing',
          }"
        >
          <span
            v-if="chapter.status === 'in_progress'"
            class="todo-chapter-run-icon relative inline-flex h-3.5 w-3.5 shrink-0 items-center justify-center text-lamp-run"
            aria-hidden="true"
          >
            <Loader2 class="h-3.5 w-3.5 animate-spin motion-reduce:animate-none" />
          </span>
          <AnimatedCheck
            v-else-if="chapter.status === 'completed'"
            :animate="activeVisualPhase === 'completing'"
            class="h-3.5 w-3.5 shrink-0 text-ok-ink"
            aria-hidden="true"
          />
          <XCircle
            v-else-if="chapter.status === 'cancelled'"
            class="h-3.5 w-3.5 shrink-0 text-ink-3 transition-colors ease-fade duration-(--motion-fade-duration)"
            :class="isLocked ? '' : 'group-hover:text-ink-2'"
            aria-hidden="true"
          />
          <MessageQuestion
            v-else-if="chapter.status === 'blocked'"
            class="h-3.5 w-3.5 shrink-0 text-accent-ink"
            aria-hidden="true"
          />
          <AlertCircle
            v-else-if="chapter.status === 'failed'"
            class="h-3.5 w-3.5 shrink-0 text-danger-ink"
            aria-hidden="true"
          />
          <Square
            v-else
            class="h-3.5 w-3.5 shrink-0 text-ink-3 opacity-60 transition-opacity ease-fade duration-(--motion-fade-duration)"
            :class="isLocked ? '' : 'group-hover:opacity-90'"
            aria-hidden="true"
          />

          <span
            class="min-w-0 shrink truncate leading-4 transition-colors ease-fade duration-(--motion-fade-duration)"
            :class="titleClass"
          >
            {{ chapter.title }}
          </span>

          <span
            v-if="abnormalStatusBadge"
            class="shrink-0 text-xs"
            :class="abnormalStatusBadge.cls"
          >
            {{ abnormalStatusBadge.label }}
          </span>

          <span
            v-if="elapsed"
            data-testid="todo-chapter-elapsed"
            class="inline-flex shrink-0 items-center gap-0.5 text-xs tabular-nums text-ink-3"
          >
            <Timer class="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            <span data-elapsed-time>{{ elapsed }}</span>
          </span>

          <Transition name="todo-steps">
            <span v-if="chapter.stepCount > 0" class="grid shrink-0 grid-cols-[1fr]">
              <span
                data-testid="todo-chapter-steps"
                class="inline-flex min-w-0 items-center gap-0.5 overflow-hidden whitespace-nowrap text-xs tabular-nums text-ink-3 transition-colors ease-fade duration-(--motion-fade-duration)"
                :class="isLocked ? '' : 'group-hover:text-ink-2'"
              >
                <Footprints
                  class="todo-footsteps h-3.5 w-3.5 shrink-0"
                  :stroke-width="0.6"
                  aria-hidden="true"
                />
                <span>{{ chapter.stepCount }}</span>
              </span>
            </span>
          </Transition>

          <ChevronRight
            v-if="!exporting"
            class="h-3.5 w-3.5 shrink-0 text-ink-3 transition-[transform,color] ease-layout duration-(--motion-layout-duration) motion-reduce:transition-none"
            :class="[chapter.expanded ? 'rotate-90' : '', isLocked ? '' : 'group-hover:text-ink-2']"
            aria-hidden="true"
          />
        </span>

        <span
          v-if="activeVisualPhase === 'placeholder' || activeVisualPhase === 'revealing'"
          class="todo-chapter-placeholder-track pointer-events-none absolute inset-x-0.5 inset-y-0.5 z-20 overflow-hidden rounded-full"
          aria-hidden="true"
        >
          <span
            class="todo-chapter-placeholder absolute inset-0 rounded-full"
            :class="activeVisualPhase === 'revealing' ? 'todo-chapter-placeholder--peeling' : ''"
          />
        </span>
      </button>

      <StallPill :visible="!!stalled && !sharing" :handed-off="stallHandedOff" />

      <div
        v-if="showTurnEndControls"
        class="ml-1 mt-1 flex max-w-[95%] items-center gap-1 text-ink-2"
        data-share-ui="true"
      >
        <AssistantBranchPager
          v-if="hasBranches"
          :branch-info="branchInfo"
          :disabled="branchDisabled"
          @branch="emit('branch', $event)"
        />
        <button
          v-if="canRetry"
          type="button"
          data-testid="todo-chapter-retry"
          :aria-label="t('chatUi.chapter.retryTurn')"
          :title="t('chatUi.chapter.retryTurn')"
          class="ml-1 inline-flex h-6 items-center gap-1 rounded-full px-2 text-xs text-ink-2 transition-colors hover:bg-fill-1 hover:text-ink"
          @click="emit('retry', chapter.lastMessageId)"
        >
          <RotateCcw class="h-3.5 w-3.5" aria-hidden="true" />
          <span>{{ t('chatUi.chapter.retry') }}</span>
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
@media (prefers-reduced-motion: no-preference) {
  .todo-steps-enter-active {
    transition:
      grid-template-columns var(--motion-layout-duration) var(--motion-layout),
      margin-left var(--motion-layout-duration) var(--motion-layout),
      opacity var(--motion-fade-duration) var(--motion-fade);
  }

  .todo-steps-enter-from {
    grid-template-columns: 0fr;
    margin-left: calc(-1.5 * var(--spacing));
    opacity: 0;
  }
}

.todo-footsteps {
  transform: rotate(22deg) scale(0.9);
}

.todo-chapter-run-icon::after {
  content: '';
  position: absolute;
  inset: 0;
  border-radius: 9999px;
  box-shadow: 0 0 6px var(--lamp-run-glow);
  animation: todo-chapter-run-breathe 1.8s ease-in-out infinite;
  pointer-events: none;
}

@keyframes todo-chapter-run-breathe {
  0%,
  100% {
    opacity: 0.28;
  }
  50% {
    opacity: 1;
  }
}

/* Completion emerald luminous pulse: pure borderless light blooming from checkmark + feathered beam. */
.todo-chapter-pulse-bloom {
  background:
    radial-gradient(
      16px 14px at 16px 50%,
      color-mix(in oklch, var(--ok) 38%, transparent) 0%,
      transparent 100%
    ),
    radial-gradient(
      62% 92% at 36% 50%,
      color-mix(in oklch, var(--ok) 22%, transparent) 0%,
      color-mix(in oklch, var(--ok) 8%, transparent) 60%,
      transparent 100%
    );
  filter: blur(4px);
  animation: todo-chapter-bloom calc(var(--motion-layout-duration) * 1.5) var(--motion-layout) both;
}

.todo-chapter-pulse-track {
  -webkit-mask-image: radial-gradient(50% 85% at 50% 50%, #000 38%, transparent 100%);
  mask-image: radial-gradient(50% 85% at 50% 50%, #000 38%, transparent 100%);
}

.todo-chapter-pulse-sweep {
  background: linear-gradient(
    100deg,
    transparent 0%,
    color-mix(in oklch, var(--ok) 10%, transparent) 28%,
    color-mix(in oklch, var(--ok) 34%, transparent) 50%,
    color-mix(in oklch, var(--ok) 10%, transparent) 72%,
    transparent 100%
  );
  filter: blur(3px);
  animation: todo-chapter-sweep calc(var(--motion-layout-duration) * 1.35) var(--motion-layout) both;
}

@keyframes todo-chapter-bloom {
  0% {
    opacity: 0;
  }
  22% {
    opacity: 1;
  }
  52% {
    opacity: 0.78;
  }
  100% {
    opacity: 0;
  }
}

@keyframes todo-chapter-sweep {
  0% {
    opacity: 0;
    transform: translate3d(-90%, 0, 0);
  }
  18% {
    opacity: 1;
  }
  78% {
    opacity: 0.85;
  }
  100% {
    opacity: 0;
    transform: translate3d(105%, 0, 0);
  }
}

/* New active step entrance: borderless luminous shimmer bar -> compositor-driven wipe. */
.todo-chapter-hud-content--hidden {
  clip-path: inset(-4px 100% -4px -4px);
  opacity: 0.01;
}

.todo-chapter-hud-content--revealing {
  animation: todo-chapter-reveal-content var(--chapter-wipe-duration, var(--motion-layout-duration))
    var(--motion-layout) both;
}

.todo-chapter-placeholder {
  background: linear-gradient(
    90deg,
    color-mix(in oklch, var(--lamp-run) 22%, var(--fill-1)) 0%,
    color-mix(in oklch, var(--lamp-run) 11%, var(--fill-1)) 55%,
    color-mix(in oklch, var(--lamp-run) 4%, transparent) 100%
  );
}

.todo-chapter-placeholder::before {
  content: '';
  position: absolute;
  inset: 0;
  background: linear-gradient(
    90deg,
    transparent 0%,
    color-mix(in oklch, var(--lamp-run) 26%, transparent) 50%,
    transparent 100%
  );
  filter: blur(2px);
  animation: todo-chapter-placeholder-sheen calc(var(--motion-layout-duration) * 1.8)
    var(--motion-layout) infinite;
}

.todo-chapter-placeholder--peeling {
  animation: todo-chapter-reveal-cover var(--chapter-wipe-duration, var(--motion-layout-duration))
    var(--motion-layout) both;
}

@keyframes todo-chapter-placeholder-sheen {
  0% {
    transform: translate3d(-100%, 0, 0);
  }
  100% {
    transform: translate3d(100%, 0, 0);
  }
}

@keyframes todo-chapter-reveal-content {
  from {
    clip-path: inset(-4px 100% -4px -4px);
    opacity: 0.92;
  }
  to {
    clip-path: inset(-4px 0% -4px -4px);
    opacity: 1;
  }
}

@keyframes todo-chapter-reveal-cover {
  0% {
    transform: translate3d(0, 0, 0);
    opacity: 1;
  }
  75% {
    opacity: 0.9;
  }
  100% {
    transform: translate3d(102%, 0, 0);
    opacity: 0;
  }
}

@media (prefers-reduced-motion: reduce) {
  .todo-chapter-run-icon::after {
    animation: none;
    opacity: 0.6;
  }

  .todo-chapter-pulse-bloom,
  .todo-chapter-pulse-track,
  .todo-chapter-placeholder-track {
    display: none;
  }

  .todo-chapter-hud-content--hidden,
  .todo-chapter-hud-content--revealing {
    animation: none;
    clip-path: none;
    opacity: 1;
  }
}
</style>
