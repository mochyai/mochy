import { onScopeDispose, watch } from 'vue'
import type { ActivityRun } from '@/features/chat/wire'
import type { AguiEvent } from '@/shared/types/agui'
import { t } from '@/shared/i18n'
import { mochyName } from '@/shared/api/sse/mochyProfile'
import { onAccountReset } from '@/shared/lib/accountReset'
import { showSystemNotification } from '@/shared/services/systemNotification'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import type { ToolCallState } from './types'
import type { StreamHandler } from './composables/streamHandlerContract'
import { parseAskUserEvent, parseAskUserQuestions } from './mappers/displayMetadata'
import { useChatStore } from './stores/chatStore'
import { conversationTitle } from './utils/conversationPreview'
import { localizeRunFailure } from './utils/localizeRunFailure'

// A run hands the turn back to the user: it ended (not by a stop), or a question
// started waiting on them (a model question or a server confirmation such as
// using their computer).
type Attention =
  | { kind: 'finished'; reply?: string }
  | { kind: 'failed'; error?: string }
  | { kind: 'question'; toolCallId: string; question?: string }

const BODY_CHARS = 120

export const conversationRoutePath = (conversationId: string) =>
  `/chat/c/${encodeURIComponent(conversationId)}`

// The user already sees it: this page is in front and shows that conversation.
const watching = (conversationId: string) =>
  document.visibilityState === 'visible' &&
  document.hasFocus() &&
  window.location.pathname === conversationRoutePath(conversationId)

const clip = (text: string) => {
  const chars = Array.from(text.trim().replace(/\s+/g, ' '))
  return chars.length > BODY_CHARS ? `${chars.slice(0, BODY_CHARS).join('')}…` : chars.join('')
}

const bodyOf = (attention: Attention) => {
  switch (attention.kind) {
    case 'finished':
      return attention.reply?.trim() ? clip(attention.reply) : t('chat.notify.finished')
    case 'failed': {
      const reason = attention.error?.trim() ? localizeRunFailure(attention.error) : ''
      return reason
        ? t('chat.notify.failedWithError', { error: clip(reason) })
        : t('chat.notify.failed')
    }
    case 'question':
      return attention.question?.trim() ? clip(attention.question) : t('chat.notify.waitingReply')
  }
}

const notify = (conversationId: string, attention: Attention) => {
  if (!usePreferenceStore().systemNotifications || watching(conversationId)) return
  const conversation = useChatStore().conversations.find((c) => c.id === conversationId)
  void showSystemNotification({
    title: conversation ? conversationTitle(conversation) : t('chat.untitled'),
    body: bodyOf(attention),
    // A question keeps its own notice; a run's end replaces the conversation's last one.
    tag: attention.kind === 'question' ? `question:${attention.toolCallId}` : conversationId,
    path: conversationRoutePath(conversationId),
  }).catch(() => {
    // A notification the browser refuses is not worth interrupting the run for.
  })
}

// A model question's first question. Its arguments are a JSON string while live, and
// complete by the time it is pending (their end comes before the question waits).
const firstQuestion = (args: ToolCallState['args']) => {
  try {
    return parseAskUserQuestions(typeof args === 'string' ? JSON.parse(args) : args)[0]?.question
  } catch {
    return undefined
  }
}

// A question notifies once, however often its pending state is re-sent.
const announcedQuestions = new Set<string>()
onAccountReset(() => announcedQuestions.clear())

/**
 * Called after a followed stream applied `event`: a question counts only once its
 * call took the pending state (one that already has its result did not). Only a
 * stream carries questions; the activity feed does not.
 */
export function announceQuestion(
  conversationId: string,
  event: AguiEvent,
  handler: Pick<StreamHandler, 'findTC'>
) {
  if (event.type !== 'CUSTOM' || mochyName(event) !== 'ask_user_question') return
  const parsed = parseAskUserEvent(event.value)
  const tc = parsed && handler.findTC(parsed.toolCallId)?.tc
  if (!tc || tc.result !== undefined || tc.meta?.askUser?.status !== 'pending') return
  if (announcedQuestions.has(parsed.toolCallId)) return
  announcedQuestions.add(parsed.toolCallId)
  notify(conversationId, {
    kind: 'question',
    toolCallId: parsed.toolCallId,
    question: tc.meta.askUser.prompt?.question ?? firstQuestion(tc.args),
  })
}

// The ends a user waits for. A stop is their own doing; an interrupted run is
// resumed after a release, so its end comes later.
const handsBack = (run: ActivityRun): Attention | undefined =>
  run.status === 'succeeded'
    ? { kind: 'finished' }
    : run.status === 'failed'
      ? { kind: 'failed', error: run.stop?.error }
      : undefined

/**
 * Notifies when a run of any listed conversation ends, as the account's activity
 * feed reports it: the runs this page streams and the ones it never opened alike.
 * A conversation seen for the first time counts if it changed after the page
 * loaded (made elsewhere while the feed was away); one that ended before stays
 * quiet. A sub-agent's conversation does not: the run that started it reports back.
 */
export function watchRunEnds(loadedAt: number) {
  const chat = useChatStore()
  const seen = new Map<string, ActivityRun | undefined>()
  onScopeDispose(
    onAccountReset(() => seen.clear()),
    true
  )
  watch(
    () => Object.entries(chat.activities).map(([id, a]) => [id, a.latest_run] as const),
    (entries) => {
      for (const [id, run] of entries) {
        const known = seen.has(id)
        const before = seen.get(id)
        seen.set(id, run)
        if (!run || run.status === 'running') continue
        if (before?.run_id === run.run_id && before.status !== 'running') continue
        const attention = handsBack(run)
        const conversation = chat.conversations.find((c) => c.id === id)
        if (!attention || !conversation || conversation.origin) continue
        if (!known && conversation.updatedAt <= loadedAt) continue
        if (attention.kind === 'finished') attention.reply = conversation.lastMessage?.content
        notify(id, attention)
      }
    },
    // The first route may already have hydrated the list. Remember its runs before the feed.
    { immediate: true }
  )
}
