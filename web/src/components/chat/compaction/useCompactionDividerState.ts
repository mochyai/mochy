import { computed, onUnmounted, shallowReactive, toRaw, watch, type Ref } from 'vue'
import type { LocalRunTiming, Message } from '@/features/chat/types'
import { displaySources } from '@/features/chat/groupToolCallMessages'
import { compactingStartMessage } from '@/features/chat/utils/conversationDisplayMessages'
import { BUBBLE_ENTRANCE_MS } from '../useFlowEnterMotion'

export type CompactionDividerState = 'compacting' | 'completed'

export function useCompactionDividerState(options: {
  messages: Ref<Message[]>
  runTiming: Ref<LocalRunTiming | null>
  canAnimate: () => boolean
  showSharePreview: Ref<boolean>
}) {
  const isCompacting = computed(() => options.runTiming.value?.phase === 'compacting')
  const compactingTarget = computed(() =>
    isCompacting.value ? options.runTiming.value?.compactingTarget : undefined
  )
  const pendingStart = computed(() =>
    compactingStartMessage(options.messages.value, compactingTarget.value)
  )
  const completedStart = computed(() => options.messages.value.find((m) => m.compactedAbove))

  // Tracks source messages whose compaction divider just appeared live so only live
  // arrivals animate (not history hydration, replay release, or virtualizer remounts).
  const entering = shallowReactive(new Set<Message>())
  const timers = new Map<Message, ReturnType<typeof setTimeout>>()

  const clearEntry = (raw: Message) => {
    entering.delete(raw)
    const timer = timers.get(raw)
    if (timer !== undefined) {
      clearTimeout(timer)
      timers.delete(raw)
    }
  }

  const markEntering = (message: Message) => {
    const raw = toRaw(message)
    clearEntry(raw)
    entering.add(raw)
    // Auto-expire so a divider inserted offscreen never plays a stale entrance on scroll-in.
    timers.set(
      raw,
      setTimeout(() => clearEntry(raw), BUBBLE_ENTRANCE_MS)
    )
  }

  const reset = () => {
    for (const raw of [...entering]) clearEntry(raw)
  }

  watch(
    [pendingStart, completedStart],
    ([nextPending, nextCompleted], [prevPending, prevCompleted]) => {
      if (!options.canAnimate()) return
      const np = nextPending ? toRaw(nextPending) : undefined
      const pp = prevPending ? toRaw(prevPending) : undefined
      const nc = nextCompleted ? toRaw(nextCompleted) : undefined
      const pc = prevCompleted ? toRaw(prevCompleted) : undefined
      if (np && np !== pp && np !== pc) markEntering(np)
      if (nc && nc !== pc && nc !== pp) markEntering(nc)
    },
    { flush: 'sync' }
  )

  onUnmounted(reset)

  const firstMember = (msg: Message): Message => toRaw(displaySources(msg).members[0] ?? msg)

  const isCompactingBoundary = (msg: Message | undefined): boolean =>
    !!msg && !!pendingStart.value && firstMember(msg) === toRaw(pendingStart.value)

  const dividerStateOf = (msg: Message): CompactionDividerState | undefined => {
    if (isCompactingBoundary(msg)) return 'compacting'
    if (msg.compactedAbove) return 'completed'
    return undefined
  }

  const animatesDivider = (msg: Message): boolean =>
    !options.showSharePreview.value && entering.has(firstMember(msg))

  const finishDividerEnter = (msg: Message) => clearEntry(firstMember(msg))

  return {
    compactingTarget,
    isCompacting,
    isCompactingBoundary,
    dividerStateOf,
    animatesDivider,
    finishDividerEnter,
    reset,
  }
}
