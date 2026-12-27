import { computed, reactive, ref, watch, type Ref } from 'vue'
import { t } from '@/shared/i18n'
import type { AskUserAnswer, AskUserMeta } from '@/features/chat/types'
import type { AskUserAnswerPayload } from '../api/chatApi'
import { injectAskUserQuestion } from './askUserQuestion'
import { injectChatActions } from './chatActions'
import { useAskUserCountdown } from './useAskUserCountdown'
import { useAskUserPresence } from './useAskUserPresence'
import { questionRecovery } from '../questionRecoveryStorage'

// idle: nothing sent (or a failed send can be retried); submitting: in flight;
// awaiting: the server holds the answer and the settled state is on its way.
export type AskUserSubmitPhase = 'idle' | 'submitting' | 'awaiting'
export type AskUserSubmitOutcome = 'accepted' | 'settled' | 'failed' | 'ignored'

// Where a card stands, for its status line. open: waiting on the user (or
// sending, which shows nothing new); expiring: the away clock ran out and the
// server is settling it; awaiting: the server holds the answer.
export type AskUserLifecycle =
  | 'open'
  | 'expiring'
  | 'awaiting'
  | 'answered'
  | 'timed_out'
  | 'cancelled'
  | 'superseded'
  | 'unknown'

// The countdown turns to a warning in its final seconds.
export const ASK_USER_WARN_SECONDS = 10

// The answer being composed for one question, before it is submitted.
export interface AskUserDraft {
  selected: string[]
  otherChosen: boolean
  other: string
}

interface Options {
  toolCallId: Ref<string>
  askUser: Ref<AskUserMeta | undefined>
}

// The answers a settled card shows. A timed-out prompt shows the default it
// settled on; any other unanswered close shows nothing picked.
export function settledAnswers(askUser: AskUserMeta | undefined): AskUserAnswer[] | undefined {
  if (!askUser || askUser.status === 'pending') return undefined
  if (askUser.status === 'answered') return askUser.answers ?? []
  if (askUser.status === 'timed_out' && askUser.prompt)
    return [{ selected: [askUser.prompt.default] }]
  return []
}

// Mounted cards by (conversation, tool call). An answer, clicked or replayed,
// goes through the card it belongs to: the card shows the selection and submits.
export interface AskUserCardAnswerer {
  answerable: () => boolean
  answer: (answers: AskUserAnswerPayload[]) => Promise<AskUserSubmitOutcome>
}
const mountedCards = new Map<string, AskUserCardAnswerer>()
const cardKey = (conversationId: string, toolCallId: string) => `${conversationId}\n${toolCallId}`

/** Register the card answering `toolCallId` in `conversationId`; returns the unregister call. */
function registerAskUserCard(
  conversationId: string,
  toolCallId: string,
  card: AskUserCardAnswerer
): () => void {
  const key = cardKey(conversationId, toolCallId)
  mountedCards.set(key, card)
  return () => {
    if (mountedCards.get(key) === card) mountedCards.delete(key)
  }
}

/** The mounted card that can take an answer now. Throws when there is none. */
export function findAskUserCard(conversationId: string, toolCallId: string): AskUserCardAnswerer {
  const card = mountedCards.get(cardKey(conversationId, toolCallId))
  if (!card) throw new Error(t('lab.replay.missingAskUserCard', { id: toolCallId }))
  if (!card.answerable())
    throw new Error(t('lab.replay.unanswerableAskUserCard', { id: toolCallId }))
  return card
}

// AskUserQuestion protocol for one card: presence reporting, the server's away
// countdown and the answer round trip. The view only renders what this exposes.
export function useAskUserCard({ toolCallId, askUser }: Options) {
  // Bound once: a card always talks to the conversation it was created in.
  const transport = injectAskUserQuestion()?.bind()
  const actions = injectChatActions()

  const status = computed(() => askUser.value?.status)
  const pending = computed(() => askUser.value?.status === 'pending')
  const questionId = computed(
    () =>
      (askUser.value?.status === 'pending' ? askUser.value.questionId : undefined) ||
      toolCallId.value
  )
  const phase = ref<AskUserSubmitPhase>('idle')
  const failed = ref(false)
  // Kept here, not in the view, so an unsent draft survives the view unmounting
  // (e.g. a switch to the raw view and back).
  const drafts = reactive<AskUserDraft[]>([])
  let submitted: AskUserAnswerPayload[] | undefined
  const recovery = transport
    ? questionRecovery(transport.conversationId, toolCallId.value)
    : undefined
  const saveDraft = () => {
    if (pending.value) recovery?.write({ drafts, submitted })
  }
  watch(drafts, saveDraft, { deep: true, flush: 'sync' })

  // Engaged once the user has started answering; the server then gives a long
  // away window and no countdown is shown. Set locally on the first action so the
  // card does not wait for the echo.
  const localEngaged = ref(false)
  const engaged = computed(() => {
    const meta = askUser.value
    return (meta?.status === 'pending' && !!meta.engaged) || localEngaged.value
  })

  const { watching, delivered } = useAskUserPresence({
    active: computed(() => pending.value && !!transport && phase.value !== 'awaiting'),
    engaged,
    report: (presence) => transport?.presence(questionId.value, presence) ?? Promise.resolve(),
  })

  // The server only counts while nobody watches. When this tab is watching and
  // told the server so, hide the countdown at once instead of waiting for the echo.
  const { seconds, remainingMs, expired } = useAskUserCountdown(
    computed(() => {
      const meta = askUser.value
      if (meta?.status !== 'pending' || engaged.value || (watching.value && delivered.value))
        return undefined
      return meta.expiresAt
    })
  )

  const interactive = computed(
    () => pending.value && !!transport && phase.value === 'idle' && !expired.value
  )
  const progress = computed(() => {
    const meta = askUser.value
    const total = meta?.status === 'pending' ? meta.timeoutMs : undefined
    return total ? Math.min(1, remainingMs.value / total) : 0
  })
  const counting = computed(() => remainingMs.value > 0 && phase.value !== 'awaiting')
  const warning = computed(() => counting.value && seconds.value <= ASK_USER_WARN_SECONDS)

  const lifecycle = computed<AskUserLifecycle>(() => {
    const current = status.value
    if (current !== 'pending') return current ?? 'unknown'
    if (expired.value) return 'expiring'
    return phase.value === 'awaiting' ? 'awaiting' : 'open'
  })

  // A card seeing its question close only resets itself: a stream that ends marks it
  // cancelled locally without the server settling it, so what this tab kept stays
  // until the settlement reaches it (forgetSettledQuestion).
  watch(pending, (open) => {
    if (!open) {
      phase.value = 'idle'
      submitted = undefined
    }
  })

  const engage = () => {
    if (interactive.value) localEngaged.value = true
  }

  const deliver = async (
    bound: NonNullable<typeof transport>,
    answers: AskUserAnswerPayload[]
  ): Promise<AskUserSubmitOutcome> => {
    phase.value = 'submitting'
    failed.value = false
    submitted = structuredClone(answers)
    saveDraft()
    try {
      const meta = askUser.value
      const result =
        meta?.kind === 'approval'
          ? await bound.answer(questionId.value, answers, {
              kind: 'approval',
              prompt: meta.prompt,
            })
          : await bound.answer(questionId.value, answers)
      // Either way the outcome now comes from the server; settled means another
      // tab, a timeout or a new message closed it first.
      phase.value = pending.value ? 'awaiting' : 'idle'
      submitted = undefined
      recovery?.write()
      return result
    } catch {
      phase.value = 'idle'
      failed.value = true
      submitted = undefined
      saveDraft()
      return 'failed'
    }
  }
  const fill = (answers: AskUserAnswerPayload[]) =>
    answers.forEach((answer, qi) => {
      drafts[qi] = {
        selected: [...answer.selected],
        otherChosen: !!answer.other,
        other: answer.other ?? '',
      }
    })
  // Bumped each time the server takes this card's answer; the view announces it.
  const answered = ref(0)
  let restored = false
  watch(
    pending,
    (open) => {
      if (!open || restored || !transport) return
      restored = true
      const saved = recovery?.read()
      if (!saved) return
      drafts.splice(0, drafts.length, ...saved.drafts)
      localEngaged.value = drafts.some((draft) => draft.selected.length > 0 || !!draft.other)
      if (saved.submitted) {
        void deliver(transport, saved.submitted).then((outcome) => {
          if (outcome === 'accepted' || outcome === 'settled') answered.value++
        })
      }
    },
    { immediate: true }
  )
  // The one answer path, clicked or replayed: show the selection, submit, announce.
  const answerer: AskUserCardAnswerer = {
    answerable: () => !!transport && interactive.value,
    async answer(answers) {
      if (!transport || !answerer.answerable()) return 'ignored'
      fill(answers)
      engage()
      const outcome = await deliver(transport, answers)
      if (outcome === 'accepted' || outcome === 'settled') answered.value++
      return outcome
    },
  }
  // Only a call carrying a question is a card; every tool call hosts this composable.
  if (transport)
    watch(
      () => (askUser.value ? toolCallId.value : undefined),
      (id, _, onCleanup) => {
        if (id) onCleanup(registerAskUserCard(transport.conversationId, id, answerer))
      },
      { immediate: true }
    )

  // A person's submit is the recorded answerQuestion action, which drives this
  // card through its answerer exactly as a replay does. Without a chat shell
  // (demo pages) nothing records and the card answers directly.
  const submit = async (answers: AskUserAnswerPayload[]): Promise<AskUserSubmitOutcome> => {
    if (!transport || !actions) return answerer.answer(answers)
    if (!answerer.answerable()) return 'ignored'
    return actions.answerQuestion(transport.conversationId, toolCallId.value, answers)
  }

  return {
    status,
    lifecycle,
    pending,
    phase,
    failed,
    engaged,
    engage,
    interactive,
    drafts,
    submit,
    answered,
    seconds,
    expired,
    progress,
    counting,
    warning,
    settled: computed(() => settledAnswers(askUser.value)),
  }
}

export type AskUserCard = ReturnType<typeof useAskUserCard>
