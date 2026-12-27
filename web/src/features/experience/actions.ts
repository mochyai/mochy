import { inject, shallowRef, type App, type InjectionKey, type ShallowRef } from 'vue'
import { t } from '@/shared/i18n'
import type { AskUserAnswerPayload } from '@/features/chat/composables/askUserQuestion'
import type { NativeAgentSelection } from '@/shared/types'
import { findAskUserCard } from '@/features/chat/composables/useAskUserCard'
import { useSessionInbox } from '@/features/chat/composables/sessionInbox'
import { selectionModel } from '@/features/chat/composables/chatRunHelpers'
import {
  RECORDED_CHAT_ACTIONS,
  type ChatActions,
  type RecordedChatAction,
  type ShellActions,
} from '@/features/chat/composables/chatActions'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { useDraftStore } from '@/features/chat/stores/draftStore'
import { shownMessages } from '@/features/chat/shownKey'
import { RECORDED_DRAFT_KEY } from './recordedDraft'
import { openTurn, recordAction, type TurnEntry } from '@/shared/experience/recorder'
import { isEphemeralConversationId } from '@/shared/utils/conversationId'

export { RECORDED_CHAT_ACTIONS }
export type { ChatActions, ShellActions }

// A replay host provides this slot on its app; the shell fills it, so replayed
// actions take the same handlers as clicks.
const CHAT_ACTIONS: InjectionKey<ShallowRef<ChatActions | undefined>> = Symbol('chat-actions')

export function provideChatActionsSlot(app: App): ShallowRef<ChatActions | undefined> {
  const slot = shallowRef<ChatActions>()
  app.provide(CHAT_ACTIONS, slot)
  return slot
}

const preview = (text: unknown) => (typeof text === 'string' ? text.trim().slice(0, 200) : '')

/** Wrap the shell's user actions so each call is recorded, and fill the replay slot. */
export function recordChatActions(source: ShellActions): ChatActions {
  const store = useChatStore()
  const drafts = useDraftStore()
  const inbox = useSessionInbox()
  // What is shown: an entry by its id (one with a view over it too: the view's admission is
  // on its tree), or a draft by its key.
  const shown = (key?: string | null) => key ?? store.activeConversationId ?? drafts.openKey ?? ''
  const first = (conversationId: string) => conversationId
  // What a call records: its arguments, a draft's key among them under the recorded key.
  const recordedArgs = (args: unknown[], key: string) =>
    drafts.get(key) ? args.map((arg) => (arg === key ? RECORDED_DRAFT_KEY : arg)) : args
  // Each call is recorded into the open turns of what it acts on, then run. A guard runs
  // first: an input whose target is not there throws (on replay, a difference) and records
  // nothing. Without a conversation it is not recorded.
  const recorded =
    <A extends unknown[], R>(
      action: RecordedChatAction,
      run: (...args: A) => R,
      conversationOf?: (...args: A) => string,
      guard?: (...args: A) => void
    ) =>
    (...args: A): R => {
      guard?.(...args)
      const key = conversationOf?.(...args)
      if (key !== undefined) recordAction(action, recordedArgs(args, key), key)
      return run(...args)
    }
  // The entry a run starts from, named as the run's request names it: a new tree (a
  // draft's, or the demo's) names no session, and a draft is matched by its key here alone.
  const entryOf = (key: string): TurnEntry => {
    if (drafts.get(key)) return { conversationId: '', localKey: key }
    const entry = store.conversations.find((c) => c.id === key)
    const unbacked = !key || isEphemeralConversationId(key)
    return {
      conversationId: key,
      treeId: entry?.treeId,
      sessionId: unbacked ? undefined : entry?.sessionId || key,
    }
  }
  const lastUserText = (key: string, beforeId?: string) => {
    const list = shownMessages(key) ?? []
    const end = beforeId ? list.findIndex((m) => m.id === beforeId) : list.length
    return list.slice(0, end < 0 ? list.length : end).findLast((m) => m.role === 'user')?.content
  }
  // An entry call is one turn: it opens now and seals once the call settles.
  const turn =
    <A extends unknown[]>(
      action: RecordedChatAction,
      run: (...args: A) => Promise<void>,
      conversationOf: (...args: A) => string,
      describe: (...args: A) => { preview: string; model?: string }
    ) =>
    (...args: A): Promise<void> => {
      const key = conversationOf(...args)
      const entry = entryOf(key)
      const { preview, model } = describe(...args)
      const seal = openTurn(
        entry,
        action,
        recordedArgs(args, key),
        (ids) => ({
          title: store.conversations.find((c) => ids.has(c.id))?.title ?? '',
          preview,
          model: model ?? '',
        }),
        { thread_id: entry.treeId, session_id: entry.sessionId || entry.conversationId }
      )
      let pending: Promise<void>
      try {
        pending = Promise.resolve(run(...args))
      } catch (error) {
        seal()
        throw error
      }
      void pending.then(seal, seal)
      return pending
    }
  // Replay names a queued turn by the id the recording saw (recorded submission
  // ids keep it stable). A turn that is not there is a difference, not a no-op.
  const queuedExists = (conversationId: string, localId: string) => {
    if (!store.findQueuedInput(conversationId, localId))
      throw new Error(t('lab.replay.missingQueuedMessage', { id: localId }))
  }
  const actions: ChatActions = {
    sendMessage: turn(
      'sendMessage',
      source.sendMessage,
      () => shown(),
      ({ text, selection }) => ({
        preview: preview(text),
        model: selectionModel(selection),
      })
    ),
    regenerateMessage: turn(
      'regenerateMessage',
      source.regenerateMessage,
      first,
      (conversationId: string, assistantMsgId: string, selection?: NativeAgentSelection) => ({
        preview: preview(lastUserText(conversationId, assistantMsgId)),
        model: selectionModel(selection),
      })
    ),
    continueRun: turn(
      'continueRun',
      source.continueRun,
      first,
      (conversationId: string, selection?: NativeAgentSelection) => ({
        preview: preview(lastUserText(conversationId)),
        model: selectionModel(selection),
      })
    ),
    compactRun: recorded('compactRun', source.compactRun, first),
    editMessage: turn(
      'editMessage',
      source.editMessage,
      first,
      (
        _conversationId: string,
        _userMsgId: string,
        text: string,
        selection?: NativeAgentSelection
      ) => ({
        preview: preview(text),
        model: selectionModel(selection),
      })
    ),
    switchMessageBranch: recorded('switchMessageBranch', source.switchMessageBranch, first),
    selectMapTarget: recorded('selectMapTarget', source.selectMapTarget, first),
    stopStreaming: recorded('stopStreaming', source.stopStreaming, shown),
    setQueuedDelivery: recorded('setQueuedDelivery', inbox.setDelivery, first, queuedExists),
    withdrawQueued: recorded('withdrawQueued', inbox.withdraw, first, queuedExists),
    retryQueued: recorded('retryQueued', inbox.retry, first, queuedExists),
    reconcileQueue: recorded('reconcileQueue', (id: string) => inbox.reconcile(id), first),
    // The card of (conversation, tool call) shows the answer and submits it.
    answerQuestion: recorded(
      'answerQuestion',
      (conversationId: string, toolCallId: string, answers: AskUserAnswerPayload[]) =>
        findAskUserCard(conversationId, toolCallId).answer(answers),
      first,
      (conversationId, toolCallId) => void findAskUserCard(conversationId, toolCallId)
    ),
  }
  const slot = inject(CHAT_ACTIONS, undefined)
  if (slot) slot.value = actions
  return actions
}
