import { ApiClientError } from '@/shared/api/errors'
import type { StreamChatCallbacks } from '@/features/chat/api/chatApi'
import type { WireEvent } from '@/shared/types'
import type { TurnInput } from '@/features/chat/wire'
import { profile2 } from './profile2'

/** A chat stream a test drives by hand: it sends the events and ends the stream itself. */
export interface PendingStream {
  request: TurnInput
  callbacks: StreamChatCallbacks
  signal?: AbortSignal
  resolve: () => void
}

/** The streams opened since the last reset, in the order they opened. */
export const pendingStreams: PendingStream[] = []

// The 202 comes with the request unless a test holds it back: a turn on a branch names
// that branch; a new tree or a fork names a new one.
export const admission: { held: boolean; next?: string } = { held: false }

export const accept = (stream: PendingStream, branch?: string, tree?: string) => {
  const { request } = stream
  const opens =
    !request.continue &&
    (!request.sessionId ||
      !!request.regenerate ||
      !!request.branchFromRoot ||
      request.branchParentMessageId !== undefined)
  stream.callbacks.onAccepted?.({
    tree: tree ?? request.threadId ?? `tree_new_${pendingStreams.length}`,
    branch:
      branch ??
      (opens
        ? (admission.next ?? `branch_new_${pendingStreams.length}`)
        : (request.sessionId ?? '')),
    queued: false,
  })
}

export const resetPendingStreams = () => {
  pendingStreams.splice(0, pendingStreams.length)
  admission.held = false
  admission.next = undefined
}

export const abortError = (): ApiClientError =>
  new ApiClientError({
    kind: 'abort',
    message: 'Request aborted',
    retryable: false,
  })

/**
 * Stands in for streamChatMessage: each stream stays open, in pendingStreams, until the
 * test resolves it; an abort, before or after it opens, rejects it as the client would.
 */
export const manualStreamChatMessage = (
  request: TurnInput,
  callbacks: StreamChatCallbacks,
  signal?: AbortSignal
) =>
  new Promise<void>((resolve, reject) => {
    let settled = false
    const safeResolve = () => {
      if (settled) return
      settled = true
      resolve()
    }
    const safeReject = (error: Error) => {
      if (settled) return
      settled = true
      callbacks.onError?.(error.message)
      reject(error)
    }

    if (signal?.aborted) {
      safeReject(abortError())
      return
    }
    signal?.addEventListener('abort', () => safeReject(abortError()), { once: true })
    const stream = { request, callbacks, signal, resolve: safeResolve }
    pendingStreams.push(stream)
    if (!admission.held) accept(stream)
  })

/** Sends the stream an event as a server before profile 3 writes it. */
export const emitEvent = (stream: PendingStream, event: WireEvent): void =>
  profile2(stream.callbacks)(event)

export const getPendingStream = (index: number): PendingStream => {
  const stream = pendingStreams[index]
  if (!stream) throw new Error(`pending stream ${index} not found`)
  return stream
}
