import { computed, ref, watch, type Ref } from 'vue'
import { goesOnAs, shownOn } from '@/features/chat/shownKey'
import type { Conversation, Message } from '@/features/chat/types'
import type { BindBranchOptions } from '@/features/agent/composables/useBranchSelectionSync'
import type { WorkMode } from '@/features/agent/sessionTypes'
import { isEphemeralConversationId } from '@/shared/utils/conversationId'

export interface CardAgentLifecycleOptions {
  ready: Readonly<Ref<boolean>>
  configurationActive: () => boolean
  conversation: () => Conversation | undefined
  conversationId: () => string | null | undefined
  draftKey: () => string | null | undefined
  messages: () => Message[]
  newSession: () => void
  resume: (last: { mode: WorkMode; agent?: string; model?: string }) => void
  bindBranch: (
    branchId: string | undefined,
    opts?: BindBranchOptions & { onLegacyFallback?: () => void }
  ) => void
  onBeginCommit?: () => void
  onReset?: () => void
}

/**
 * Coordinates conversation switching, draft-to-branch continuity (`goesOnAs`),
 * server branch-selection hydration, and legacy `resume(lastRun)` fallback.
 */
export function useCardAgentLifecycle(opts: CardAgentLifecycleOptions) {
  let restorePending = true
  let legacyFallbackAllowed = false
  let stayedOnSameScreen = false
  const sessionEpoch = ref(0)

  const boundBranchId = computed(() => {
    const id = opts.conversation()?.sessionId || opts.conversationId() || undefined
    return id && !isEphemeralConversationId(id) ? id : undefined
  })

  function startSession() {
    opts.newSession()
    restorePending = true
    legacyFallbackAllowed = false
    sessionEpoch.value++
    opts.onReset?.()
  }

  watch(opts.configurationActive, (active) => {
    if (active === false) startSession()
  })

  watch(
    () =>
      [
        opts.conversation() ?? opts.conversationId() ?? opts.draftKey(),
        shownOn(opts.draftKey() ?? opts.conversationId()),
        boundBranchId.value,
      ] as const,
    ([conversation, shown, branchId], [was, wasShown, wasBranchId]) => {
      if (conversation === was) return
      // Same server branch object refreshing or arriving after its conversationId is the same session.
      if (branchId && wasBranchId && branchId === wasBranchId) return
      if (goesOnAs(wasShown, shown)) {
        stayedOnSameScreen = true
        return
      }
      stayedOnSameScreen = false
      startSession()
    }
  )

  const lastRun = computed(() =>
    opts.messages().findLast((m) => m.role === 'assistant' && m.mode && !m.hidden)
  )

  function maybeResumeLegacy() {
    const last = lastRun.value
    if (
      !opts.ready.value ||
      !opts.configurationActive() ||
      !last ||
      !last.mode ||
      !restorePending ||
      !legacyFallbackAllowed
    ) {
      return
    }
    restorePending = false
    opts.resume({
      mode: last.mode,
      agent: last.agent,
      model: last.speakerModel ?? last.model,
    })
  }

  watch(
    () =>
      [
        opts.ready.value,
        opts.configurationActive(),
        boundBranchId.value,
        sessionEpoch.value,
      ] as const,
    ([isReady, active, branchId]) => {
      if (!isReady || !active) return
      if (!branchId) {
        opts.bindBranch(undefined)
        legacyFallbackAllowed = true
        maybeResumeLegacy()
        return
      }
      const hydrate = !stayedOnSameScreen
      stayedOnSameScreen = false
      if (!hydrate) restorePending = false
      opts.bindBranch(branchId, {
        hydrate,
        onLegacyFallback: () => {
          legacyFallbackAllowed = true
          maybeResumeLegacy()
        },
      })
    },
    { immediate: true, flush: 'post' }
  )

  watch(
    () => [opts.ready.value, opts.configurationActive(), lastRun.value] as const,
    () => maybeResumeLegacy(),
    { immediate: true, flush: 'post' }
  )

  return {
    beginCommit: () => {
      restorePending = false
      opts.onBeginCommit?.()
    },
  }
}
