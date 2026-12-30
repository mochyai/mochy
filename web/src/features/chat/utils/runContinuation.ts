import type { Message } from '../types'

/** An assistant entry the run did not finish: flagged incomplete, or ended in an error. */
export const isInterrupted = (message: Message): boolean =>
  message.role === 'assistant' &&
  (message.incomplete === true || message.superseded === true || message.status === 'error')

/**
 * The branch can be continued: its last visible message is anything but a complete
 * text-only assistant reply. Mirrors the backend's CanContinue; empty means no.
 */
export const canContinueBranch = (messages: Message[]): boolean => {
  const tail = messages.findLast((message) => !message.hidden)
  return !!tail && (tail.role !== 'assistant' || !!tail.tool_calls?.length || isInterrupted(tail))
}

/**
 * Interrupted entries a later assistant entry of the same turn has replaced, i.e.
 * what a "continue" regenerated. Pieces of one stored message share a source id.
 */
export const supersededInterrupted = (messages: Message[]): Set<Message> => {
  const superseded = new Set<Message>()
  let pending: Message[] = []
  for (const message of messages) {
    if (message.role === 'user' && !message.hidden) {
      pending = []
      continue
    }
    if (message.role !== 'assistant' || message.hidden) continue
    if (message.superseded) superseded.add(message)
    const key = message.sourceMessageId ?? message.id
    const stale = pending.filter((entry) => (entry.sourceMessageId ?? entry.id) !== key)
    for (const entry of stale) superseded.add(entry)
    pending = pending.filter((entry) => !stale.includes(entry))
    if (isInterrupted(message)) pending.push(message)
  }
  return superseded
}

/** Freeze an abandoned attempt before the next one starts. */
export function supersedeMessage(message: Message): void {
  message.superseded = true
  message.incomplete = true
  message.status = 'sent'
  message.contentStreamEnded = true
  message.reasoningStatus = message.reasoning_content ? 'done' : undefined
  message.retryHint = undefined
  message.retryInfo = undefined
  message.trouble = undefined
  for (const tool of message.tool_calls ?? []) {
    tool.status = 'done'
    tool.awaitingResult = false
    tool.notExecuted = true
  }
}
