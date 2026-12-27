import { ApiClientError } from '@/shared/api/errors'
import { fetchWithPolicy, type FetchPolicy } from '@/shared/api/request'
import { SseParser } from '@/shared/api/sse/parser'
import type { SseMessage } from '@/shared/api/sse/types'

// Server emits `: keepalive` comment frames every 2s; 45s aborts half-open TCP
// connections cleanly without false disconnects on normal runs.
export const DEFAULT_SSE_IDLE_TIMEOUT_MS = 45_000

export interface StreamSseOptions extends FetchPolicy {
  idleTimeoutMs?: number
  onChunk?: (chunk: string) => void
  onMessage?: (message: SseMessage) => void
  onComplete?: () => void
  onOpen?: () => void
  onResponse?: (response: Response) => Promise<boolean>
}

const cancelStreamSafely = (
  target: { cancel?: () => unknown } | null | undefined
): Promise<void> => {
  if (typeof target?.cancel !== 'function') return Promise.resolve()
  try {
    return Promise.resolve(target.cancel()).then(
      () => undefined,
      () => undefined
    )
  } catch {
    return Promise.resolve()
  }
}

export const streamSse = async (
  url: string,
  init: RequestInit,
  options?: StreamSseOptions
): Promise<void> => {
  const response = await fetchWithPolicy(url, init, options)
  try {
    if (await options?.onResponse?.(response)) return
  } catch (error) {
    if (!response.body?.locked) void cancelStreamSafely(response.body)
    throw error
  }

  const reader = response.body?.getReader()
  if (!reader) {
    throw new Error('Response body is not readable')
  }

  // Connect abort signal directly to stream reader so abort works
  // after fetchWithPolicy resolves (its internal listener is already cleaned up).
  const signal = options?.signal
  let aborted = false
  let idleTimedOut = false
  let idleTimer: ReturnType<typeof setTimeout> | undefined
  const clearIdleTimer = () => {
    if (idleTimer !== undefined) {
      clearTimeout(idleTimer)
      idleTimer = undefined
    }
  }
  const onAbort = () => {
    aborted = true
    clearIdleTimer()
    void cancelStreamSafely(reader)
  }
  signal?.addEventListener('abort', onAbort, { once: true })

  // Handle race: signal may have fired between fetchWithPolicy return and listener registration
  if (signal?.aborted) {
    signal.removeEventListener('abort', onAbort)
    await cancelStreamSafely(reader)
    throw new DOMException('The operation was aborted.', 'AbortError')
  }

  const idleTimeoutMs = options?.idleTimeoutMs ?? DEFAULT_SSE_IDLE_TIMEOUT_MS
  const readNext = () => {
    if (idleTimeoutMs <= 0) return reader.read()
    return new Promise<ReadableStreamReadResult<Uint8Array>>((resolve, reject) => {
      idleTimer = setTimeout(() => {
        idleTimer = undefined
        idleTimedOut = true
        void cancelStreamSafely(reader)
        reject(
          new ApiClientError({
            kind: 'timeout',
            message: 'SSE stream idle timeout',
            retryable: true,
          })
        )
      }, idleTimeoutMs)
      reader.read().then(
        (result) => {
          clearIdleTimer()
          resolve(result)
        },
        (err) => {
          clearIdleTimer()
          reject(err)
        }
      )
    })
  }

  const parser = new SseParser()
  const decoder = new TextDecoder()

  try {
    options?.onOpen?.()
    while (true) {
      const { done, value } = await readNext()
      if (done) break
      const chunk = decoder.decode(value, { stream: true })
      options?.onChunk?.(chunk)

      const messages = parser.push(chunk)
      messages.forEach((message) => {
        options?.onMessage?.(message)
      })
    }

    if (aborted) {
      throw new DOMException('The operation was aborted.', 'AbortError')
    }

    const tailChunk = decoder.decode()
    if (tailChunk) {
      options?.onChunk?.(tailChunk)
      parser.push(tailChunk).forEach((message) => {
        options?.onMessage?.(message)
      })
    }

    parser.flush().forEach((message) => {
      options?.onMessage?.(message)
    })

    options?.onComplete?.()
  } catch (error) {
    // A failed callback leaves the underlying HTTP connection reading indefinitely.
    // A broken stream may reject or omit cancel(); preserve the original failure.
    if (!aborted && !idleTimedOut) void cancelStreamSafely(reader)
    throw error
  } finally {
    clearIdleTimer()
    signal?.removeEventListener('abort', onAbort)
  }
}
