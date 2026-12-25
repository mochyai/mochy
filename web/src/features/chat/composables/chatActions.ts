import { inject, provide, type InjectionKey } from 'vue'
import type { AskUserAnswerPayload } from './askUserQuestion'
import { findAskUserCard, type AskUserSubmitOutcome } from './useAskUserCard'
import { useSessionInbox } from './sessionInbox'
import type { useChat } from './useChat'

const SHELL_ACTIONS = [
  'sendMessage',
  'regenerateMessage',
  'continueRun',
  'compactRun',
  'editMessage',
  'switchMessageBranch',
  // Picking a conversation-map node sets where the next send branches from.
  'selectMapTarget',
  'stopStreaming',
] as const

export const RECORDED_CHAT_ACTIONS = [
  ...SHELL_ACTIONS,
  // Queued turns: send now / after this run, withdraw, confirm-or-resend, refresh.
  'setQueuedDelivery',
  'withdrawQueued',
  'retryQueued',
  'reconcileQueue',
  // The card's submit calls this; it drives the card the answer belongs to.
  'answerQuestion',
] as const

export type RecordedChatAction = (typeof RECORDED_CHAT_ACTIONS)[number]

export type ShellActions = Pick<ReturnType<typeof useChat>, (typeof SHELL_ACTIONS)[number]>

type Inbox = ReturnType<typeof useSessionInbox>

interface QueueActions {
  setQueuedDelivery: Inbox['setDelivery']
  withdrawQueued: Inbox['withdraw']
  retryQueued: Inbox['retry']
  reconcileQueue: (conversationId: string) => Promise<boolean>
}

interface Handlers extends ShellActions, QueueActions {
  answerQuestion: (
    conversationId: string,
    toolCallId: string,
    answers: AskUserAnswerPayload[]
  ) => Promise<AskUserSubmitOutcome>
}

// Keyed by the list, so every recorded name has a handler.
export type ChatActions = { [K in RecordedChatAction]: Handlers[K] }

// App-level observer hook (registered by the application shell with experience's recorder)
// so chat never imports features/experience directly.
export type ChatActionsObserver = (source: ShellActions) => ChatActions

let observer: ChatActionsObserver | undefined

// Returns an unregister function; a later registration replaces an earlier one.
export function registerChatActionsObserver(wrapper: ChatActionsObserver): () => void {
  observer = wrapper
  return () => {
    if (observer === wrapper) observer = undefined
  }
}

/** Build the default (unrecorded) chat actions directly from the shell and inbox composables. */
export function createChatActions(source: ShellActions): ChatActions {
  const inbox = useSessionInbox()
  return {
    sendMessage: source.sendMessage,
    regenerateMessage: source.regenerateMessage,
    continueRun: source.continueRun,
    compactRun: source.compactRun,
    editMessage: source.editMessage,
    switchMessageBranch: source.switchMessageBranch,
    selectMapTarget: source.selectMapTarget,
    stopStreaming: source.stopStreaming,
    setQueuedDelivery: inbox.setDelivery,
    withdrawQueued: inbox.withdraw,
    retryQueued: inbox.retry,
    reconcileQueue: (id: string) => inbox.reconcile(id),
    answerQuestion: (conversationId: string, toolCallId: string, answers: AskUserAnswerPayload[]) =>
      findAskUserCard(conversationId, toolCallId).answer(answers),
  }
}

/** Wrap the shell's user actions with the registered observer when present. */
export function wrapChatActions(source: ShellActions): ChatActions {
  return observer ? observer(source) : createChatActions(source)
}

// The chat shell's one set of user actions. Components take these instead of
// calling the composables behind them, so a click and its replay run the same
// handler.
export const chatActionsKey: InjectionKey<ChatActions> = Symbol('chat-actions')

export function provideChatActions(actions: ChatActions) {
  provide(chatActionsKey, actions)
}

export function injectChatActions(): ChatActions | undefined {
  return inject(chatActionsKey, undefined)
}
