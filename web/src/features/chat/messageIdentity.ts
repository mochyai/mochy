// Shared by live events and persisted-message projection. DB ids remain action
// metadata; a public message identity never changes when the message is saved.
export const messageUid = (extra?: Record<string, unknown>): string | undefined => {
  const value = extra?._message_uid
  return typeof value === 'string' && value.length > 0 ? value : undefined
}

export const toolMessageId = (messageId: string | undefined, toolCallId: string): string =>
  messageId ? `${messageId}:tc:${toolCallId}` : `tc-${toolCallId}`

// Row-scoped fallback when an assistant row has no public uid so repeated
// tool call IDs across distinct rows never collide in either full or map views.
export const persistedToolMessageId = (
  conversationId: string,
  uid: string | undefined,
  rowNo: number | undefined,
  toolCallId: string
): string => {
  if (uid) return toolMessageId(uid, toolCallId)
  return rowNo
    ? `${conversationId}-${rowNo}-tool-${toolCallId}`
    : `${conversationId}-tool-${toolCallId}`
}

export const hasMessageBody = (
  content?: string,
  images?: readonly string[],
  imageItems?: readonly unknown[]
): boolean => !!content?.trim() || !!images?.length || !!imageItems?.length
