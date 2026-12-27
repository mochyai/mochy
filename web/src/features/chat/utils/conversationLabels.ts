import type { Message } from '../types'
import type { ModelResolver } from '@/shared/lib/modelRef'
import { shownTroubleOf } from '../composables/runTroubleState'
import { displaySources } from '../groupToolCallMessages'

export const TIME_SEPARATOR_GAP_MS = 5 * 60 * 1000

type Timed = Pick<Message, 'timestamp' | 'contentEnd' | 'previousContentAt'>
const validTime = (at: number | undefined): at is number =>
  typeof at === 'number' && Number.isFinite(at) && at > 0
const sameDay = (a: number, b: number) => new Date(a).toDateString() === new Date(b).toDateString()

export const shouldShowTimeSeparator = (prev: Timed | undefined, cur: Timed): boolean => {
  if (!validTime(cur.timestamp)) return false
  if (!prev || !validTime(prev.timestamp)) return true
  const last = prev.contentEnd ?? prev.timestamp
  // Later text in an earlier bubble must not erase an existing boundary.
  const before =
    last > cur.timestamp && validTime(cur.previousContentAt)
      ? Math.max(prev.timestamp, Math.min(last, cur.previousContentAt))
      : last
  return !sameDay(before, cur.timestamp) || cur.timestamp - before > TIME_SEPARATOR_GAP_MS
}

export interface ConversationLabel {
  showTime: boolean
  hideLabel: boolean
}

export const speakerModelOf = (m: Message, resolveModel?: ModelResolver) => {
  const raw = m.speakerModel ?? m.model
  return resolveModel ? resolveModel(raw) : raw
}

const sameSpeaker = (a: Message, b: Message, resolveModel?: ModelResolver) =>
  a.agent === b.agent &&
  speakerModelOf(a, resolveModel) === speakerModelOf(b, resolveModel) &&
  a.mode === b.mode

/** Time and attribution are independent. Notices only end attribution when
 * they start a new execution; a date separator never does. */
export function conversationLabels(
  messages: readonly Message[],
  superseded?: ReadonlySet<Message>,
  resolveModel?: ModelResolver
): ConversationLabel[] {
  const folded = (m: Message) => {
    const first = displaySources(m).members[0]
    return (first !== undefined ? superseded?.has(first) : undefined) ?? !!m.superseded
  }
  let previous: Timed | undefined
  let speaker: Message | undefined
  return messages.map((message) => {
    const showTime = shouldShowTimeSeparator(previous, message)
    const hideLabel =
      message.role === 'assistant' &&
      !!speaker &&
      sameSpeaker(speaker, message, resolveModel) &&
      folded(speaker) === folded(message) &&
      !(speaker.replyRun && message.replyRun && speaker.replyRun !== message.replyRun)
    if (validTime(message.timestamp)) {
      previous = {
        timestamp: message.timestamp,
        contentEnd: Math.max(previous?.contentEnd ?? 0, message.contentEnd ?? message.timestamp),
      }
    }
    if (message.role === 'assistant') speaker = message
    else if (!(message.hidden && message.continuesRun)) speaker = undefined
    return { showTime, hideLabel }
  })
}

export interface TightToolSpacingOptions {
  hideTimestamp?: boolean
  hideRetries?: boolean
  hasDivider?: boolean
  endsWithImage?: boolean
}

/**
 * Only two directly adjacent assistant bubbles tighten to 4px when the second opens on
 * tools. Any intervening row (system notice pill, user turn) or chrome between their
 * edges (divider, time separator, sender label, trouble line, thought, trailing images)
 * keeps the regular 8px gap.
 */
export function isTightlyFollowedByTool(
  cur: Message | undefined,
  next: Message | undefined,
  nextLabel: ConversationLabel | undefined,
  options: TightToolSpacingOptions = {}
): boolean {
  if (!cur || !next || !nextLabel) return false
  if (cur.role !== 'assistant' || cur.hidden) return false
  if (next.role !== 'assistant' || next.hidden) return false
  // Current row must end on a bubble surface, not bare thought, trailing images, or trouble.
  if (!cur.tool_calls?.length && !cur.content.trim()) return false
  if (
    options.endsWithImage ||
    cur.images?.length ||
    cur.imageItems?.length ||
    cur.imageGen?.oversized_count
  ) {
    return false
  }
  const hideRetries = !!options.hideRetries
  const curTrouble = shownTroubleOf(cur, hideRetries)
  if (curTrouble && !curTrouble.above) return false
  // Next row must open directly on its tool bubble, with no separator or chrome above it.
  if (!next.tool_calls?.length) return false
  if (next.reasoning_content?.trim()) return false
  if (!nextLabel.hideLabel) return false
  if (!options.hideTimestamp && nextLabel.showTime) return false
  if (options.hasDivider) return false
  const nextTrouble = shownTroubleOf(next, hideRetries)
  if (nextTrouble?.above) return false
  return true
}
