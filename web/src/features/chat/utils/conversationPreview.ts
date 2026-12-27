import { t } from '@/shared/i18n'
import type { Conversation, Message } from '../types'

// 'New Chat' is the stored placeholder title (useChat swaps it for a generated one).
const untitled = () => t('chat.untitled')

/** The name a conversation shows by: its title, else its last message. */
export const conversationTitle = (conversation: Conversation) => {
  const rawTitle = conversation.title?.trim()
  if (rawTitle === 'New Chat') return untitled()
  if (rawTitle) return rawTitle

  const fallback = conversation.lastMessage?.content?.trim() || ''
  if (!fallback) return untitled()
  return fallback.length > 28 ? `${fallback.slice(0, 28)}...` : fallback
}

/** During search, returns the most recent former title matching query when the current title does not already match. */
export function matchedFormerTitle(
  conversation: Pick<Conversation, 'title' | 'lastMessage' | 'previousTitles'>,
  query?: string
): string | undefined {
  const q = query?.trim().toLowerCase()
  if (!q || !conversation.previousTitles?.length) return undefined
  const current = conversationTitle(conversation as Conversation)
  if (current.toLowerCase().includes(q)) return undefined
  return conversation.previousTitles.find((t) => t && t !== current && t.toLowerCase().includes(q))
}

/** Characters of the last text bubble the conversation list keeps for its preview. */
export const PREVIEW_CHARS = 100

/** The list's copy of a message: its first characters only, none of its tools. */
export function previewMessage(message: Message): Message {
  const { id, conversationId, role, timestamp } = message
  const content = Array.from(message.content).slice(0, PREVIEW_CHARS).join('')
  return { id, conversationId, role, content, timestamp }
}

/** The last text bubble's preview: a tool turn or a hidden message says nothing. */
export function lastTextPreview(messages: readonly Message[]): Message | undefined {
  for (let i = messages.length - 1; i >= 0; i--) {
    const message = messages[i]
    if (message && !message.hidden && message.content.trim()) return previewMessage(message)
  }
  return undefined
}
