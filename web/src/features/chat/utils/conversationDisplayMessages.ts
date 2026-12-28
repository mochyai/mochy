import type { ContextStart } from '@/features/chat/wire'
import type { Message } from '../types'
import type { ModelResolver } from '@/shared/lib/modelRef'
import { matchesContextStart } from '../mappers/sessionMappers'
import { conversationLabels } from './conversationLabels'
import { isTodoWriteMessage } from './todoChapters'
import {
  type DisplayMessage,
  groupFriendlyToolCallMessages,
  groupToolCallMessages,
} from '../groupToolCallMessages'

/** The first message built from the active compaction target, if present in `messages`. */
export const compactingStartMessage = (
  messages: readonly Message[],
  target?: ContextStart | null
): Message | undefined =>
  target ? messages.find((m) => matchesContextStart(m, target)) : undefined

/**
 * A display bubble may not span a fork: both children must remain addressable.
 * Nor may it span the edge of superseded output, which folds away on its own.
 * Speakers compare through resolveModel, as the labels drawn over these bubbles do.
 */
export function conversationDisplayMessages(
  messages: Message[],
  mergeTools: boolean,
  superseded?: ReadonlySet<Message>,
  resolveModel?: ModelResolver,
  compactingTarget?: ContextStart | null
): DisplayMessage[] {
  const group = mergeTools ? groupToolCallMessages : groupFriendlyToolCallMessages
  const result: DisplayMessage[] = []
  const labels = conversationLabels(messages, superseded, resolveModel)
  const compactingIdx = compactingTarget
    ? messages.findIndex((m) => matchesContextStart(m, compactingTarget))
    : -1
  let start = 0
  messages.forEach((message, index) => {
    const previous = messages[index - 1]
    const supersededEdge =
      !!superseded && !!previous && superseded.has(previous) !== superseded.has(message)
    // A compaction divider (completed or in progress) sits above its message, so no group may absorb it.
    // Atomic update_plan calls act as chapter boundaries in both friendly and classic merged modes.
    const label = labels[index]
    if (
      label?.showTime ||
      (message.role === 'assistant' && !label?.hideLabel) ||
      message.startsBranch ||
      message.compactedAbove ||
      index === compactingIdx ||
      (message.branch?.total ?? 1) > 1 ||
      supersededEdge ||
      isTodoWriteMessage(message) ||
      isTodoWriteMessage(previous)
    ) {
      result.push(...group(messages.slice(start, index)))
      start = index
    }
  })
  result.push(...group(messages.slice(start)))
  return result
}
