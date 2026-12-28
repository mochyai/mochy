import type { WorkMode } from '@/features/agent/types'
import type { ImageAttachment, LocalRunTiming, Message, QueuedInput } from '@/features/chat/types'
import { isApiClientError } from '@/shared/api/errors'
import { CHAT_STREAM_INCOMPLETE_CODE, CHAT_STREAM_RESET_CODE } from '@/shared/api/sse/agUiAdapter'
import { isPureImageModel, type ModelCapabilityLike } from '@/shared/models/imageCapabilities'
import type { NativeAgentSelection } from '@/shared/types'
import { isChatImageAttachment } from '@/features/chat/utils/chatImages'
import type { ContextStart, TurnInputContentPart } from '@/features/chat/wire'

export const isAbortLikeError = (error: unknown): boolean =>
  (error instanceof Error && error.name === 'AbortError') ||
  (isApiClientError(error) && error.kind === 'abort')

// A dropped stream worth reconnecting: not a user abort, not a definitive server reply.
export const isRetryableDrop = (error: unknown): boolean =>
  !isAbortLikeError(error) && (isApiClientError(error) ? error.retryable : true)

// Planned server-side stream close (e.g. connection lifetime reset); resume silently.
export const isStreamResetError = (error: unknown): boolean =>
  isApiClientError(error) && error.code === CHAT_STREAM_RESET_CODE

// Stream ended cleanly without RUN_FINISHED/RUN_ERROR (either planned reset or unexpected EOF).
export const isCleanStreamEndError = (error: unknown): boolean =>
  isApiClientError(error) &&
  (error.code === CHAT_STREAM_INCOMPLETE_CODE || error.code === CHAT_STREAM_RESET_CODE)

// Detaches in-progress assistant bubbles when the local SSE stream stops without
// proving the run failed (e.g. still running in background): empty placeholders are
// dropped, partial replies stay visible as non-error messages.
export const detachStreamingAssistants = (list: Message[] | undefined): void => {
  if (!list) return
  for (let i = list.length - 1; i >= 0; i--) {
    const m = list[i]
    if (!m || m.role !== 'assistant' || m.status !== 'streaming') continue
    if (!m.content && !m.tool_calls?.length) list.splice(i, 1)
    else m.status = 'sent'
  }
}

export const createCompactionHooks = (
  store: {
    setRunPhase: (requestId: number, phase: LocalRunTiming['phase']) => void
    setCompactingTarget: (requestId: number, target: ContextStart | undefined) => void
  },
  withRequestId: (fn: (requestId: number) => void) => void
) => ({
  onStep: (stepName: string, active: boolean) => {
    if (stepName === 'context_compaction')
      withRequestId((id) => store.setRunPhase(id, active ? 'compacting' : undefined))
  },
  onCompactionStarted: (target: ContextStart) =>
    withRequestId((id) => store.setCompactingTarget(id, target)),
  onCompactionCompleted: () => withRequestId((id) => store.setCompactingTarget(id, undefined)),
})

export const selectionMode = (selection?: NativeAgentSelection): WorkMode | undefined =>
  selection ? (selection.chat ? 'chat' : 'agent') : undefined

export const selectionPresetId = (selection?: NativeAgentSelection): string | undefined =>
  selection?.kind === 'preset' && !selection.chat ? selection.presetId : undefined

export const selectionModel = (selection?: NativeAgentSelection): string | undefined =>
  selection?.kind === 'preset' ? selection.overrides.model : selection?.model

export const createOptimisticUserMessage = (
  conversationId: string,
  normalizedText: string,
  attachments: ImageAttachment[],
  model?: string
): Message => ({
  id: Date.now().toString(),
  conversationId,
  role: 'user',
  content: normalizedText,
  inputText: normalizedText,
  attachments: attachments.length > 0 ? attachments : undefined,
  timestamp: Date.now(),
  status: 'sending',
  model,
})

// The attachments in the order the composer holds them: a quote by what it quotes, a
// non-image file as a file part, an uploaded image by its stored key, anything else by its bytes.
const attachmentPart = (attachment: ImageAttachment): TurnInputContentPart => {
  const meta = {
    ...(attachment.name ? { name: attachment.name } : {}),
    ...(attachment.size !== undefined && attachment.size > 0 ? { size: attachment.size } : {}),
    ...(attachment.fileId ? { fileId: attachment.fileId } : {}),
    ...(attachment.objectId ? { objectId: attachment.objectId } : {}),
  }
  if (attachment.quotedRef) {
    return { type: 'image_quote', quotedRef: attachment.quotedRef, mimeType: attachment.mimeType }
  }
  if (!isChatImageAttachment(attachment)) {
    return {
      type: 'file',
      mimeType: attachment.mimeType || 'application/octet-stream',
      ...(attachment.s3Key ? { s3Key: attachment.s3Key } : {}),
      ...(attachment.data ? { data: attachment.data } : {}),
      ...meta,
    }
  }
  if (attachment.s3Key) {
    return { type: 's3_key', s3Key: attachment.s3Key, mimeType: attachment.mimeType, ...meta }
  }
  if (attachment.fileId) {
    return { type: 'file_id', fileId: attachment.fileId, mimeType: attachment.mimeType, ...meta }
  }
  return { type: 'binary', mimeType: attachment.mimeType, data: attachment.data, ...meta }
}

export const buildRunInputContent = (
  text: string,
  attachments: ImageAttachment[]
): TurnInputContentPart[] => [
  ...(text.trim() ? [{ type: 'text' as const, text: text.trim() }] : []),
  ...attachments.map(attachmentPart),
]

export const runActivityKindForModel = (
  model: ModelCapabilityLike | null | undefined
): LocalRunTiming['activityKind'] => (isPureImageModel(model) ? 'image' : undefined)

export const buildQueueOptions = (
  selection: NativeAgentSelection | undefined,
  modelObj: ModelCapabilityLike | null | undefined
) => {
  const deliver: QueuedInput['deliver'] = isPureImageModel(modelObj) ? 'run_end' : 'next_call'
  return {
    agent: selection,
    queueOpts: {
      model: selectionModel(selection),
      imageParams: selection?.imageParams,
      agent: selection,
      deliver,
    },
  }
}
