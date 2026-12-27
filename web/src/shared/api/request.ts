import type { AxiosProgressEvent } from 'axios'
import {
  registerRequestProgress,
  touchRequestProgress,
  transportFetch,
} from '@/shared/api/transport'
import {
  ApiClientError,
  createHttpStatusError,
  normalizeApiError,
  type ApiErrorKind,
} from '@/shared/api/errors'
import { getActiveLocale } from '@/shared/i18n'

export { touchRequestProgress }

export interface RequestPolicy {
  timeoutMs?: number
  /** Return the new idle window, or undefined to keep the existing deadline. */
  uploadIdleMs?: (progress: AxiosProgressEvent) => number | undefined
  retryCount?: number
  retryDelayMs?: number
  retryMaxDelayMs?: number
  shouldRetry?: (error: ApiClientError) => boolean
  onRetry?: () => void
  onUnauthorized?: () => void | Promise<void>
}

const DEFAULT_TIMEOUT_MS = 15000
const DEFAULT_RETRY_DELAY_MS = 250

/** Waits out a retry delay, or ends as soon as the browser is back online. Rejects on abort. */
export const sleep = async (ms: number, signal?: AbortSignal): Promise<void> => {
  signal?.throwIfAborted()
  if (ms <= 0) return
  await new Promise<void>((resolve, reject) => {
    const cleanup = () => {
      clearTimeout(timer)
      signal?.removeEventListener('abort', onAbort)
      window.removeEventListener('online', wake)
    }
    const onAbort = () => {
      cleanup()
      reject(new DOMException('The operation was aborted.', 'AbortError'))
    }
    const wake = () => {
      cleanup()
      resolve()
    }
    const timer = setTimeout(wake, ms)
    signal?.addEventListener('abort', onAbort, { once: true })
    window.addEventListener('online', wake, { once: true })
  })
}

const shouldRetry = (
  error: ApiClientError,
  attempt: number,
  retryCount: number,
  policy?: RequestPolicy
): boolean => {
  if (attempt >= retryCount || error.kind === 'abort') return false
  if (policy?.shouldRetry) return policy.shouldRetry(error)
  if (!error.retryable) return false

  const retryableKinds: ApiErrorKind[] = ['network', 'timeout', 'http']
  return retryableKinds.includes(error.kind)
}

const runWithAbortAndTimeout = async <T>(
  task: (signal: AbortSignal) => Promise<T>,
  signal: AbortSignal | undefined,
  { timeoutMs = DEFAULT_TIMEOUT_MS, uploadIdleMs }: RequestPolicy = {}
): Promise<T> => {
  const controller = new AbortController()
  let timer: ReturnType<typeof setTimeout> | null = null
  let timedOut = false
  let settled = false

  const onAbort = () => {
    if (timer) {
      clearTimeout(timer)
      timer = null
    }
    controller.abort()
  }

  if (signal?.aborted) {
    controller.abort()
  } else {
    signal?.addEventListener('abort', onAbort, { once: true })
  }

  const resetTimer = (upload?: AxiosProgressEvent) => {
    if (settled || controller.signal.aborted) return
    if (upload && uploadIdleMs) {
      const delay = uploadIdleMs(upload)
      if (delay === undefined) return
      timeoutMs = delay
    }
    if (timer) clearTimeout(timer)
    timer = setTimeout(() => {
      timedOut = true
      controller.abort()
    }, timeoutMs)
  }

  let unregisterProgress: (() => void) | undefined
  if (timeoutMs > 0) {
    resetTimer()
    unregisterProgress = registerRequestProgress(controller.signal, resetTimer)
  }

  try {
    return await task(controller.signal)
  } catch (error) {
    if (timedOut) {
      throw new ApiClientError({
        kind: 'timeout',
        message: 'Request timeout',
        retryable: true,
        cause: error,
      })
    }
    throw error
  } finally {
    settled = true
    unregisterProgress?.()
    if (timer) {
      clearTimeout(timer)
    }
    signal?.removeEventListener('abort', onAbort)
  }
}

const createAbortError = (cause?: unknown): ApiClientError =>
  new ApiClientError({
    kind: 'abort',
    message: 'Request aborted',
    retryable: false,
    cause,
  })

const runWithPolicy = async <T>(
  task: (signal: AbortSignal) => Promise<T>,
  policy?: RequestPolicy,
  signal?: AbortSignal
): Promise<T> => {
  const retryCount = policy?.retryCount ?? 0
  const retryDelayMs = policy?.retryDelayMs ?? DEFAULT_RETRY_DELAY_MS

  let attempt = 0
  while (true) {
    if (signal?.aborted) {
      throw createAbortError(signal.reason)
    }
    try {
      return await runWithAbortAndTimeout(task, signal, policy)
    } catch (error) {
      if (signal?.aborted) {
        throw createAbortError(signal.reason ?? error)
      }

      const normalized = normalizeApiError(error)

      if (normalized.kind === 'unauthorized' && policy?.onUnauthorized) {
        await policy.onUnauthorized()
      }

      if (!shouldRetry(normalized, attempt, retryCount, policy)) {
        throw normalized
      }

      attempt += 1
      policy?.onRetry?.()
      try {
        await sleep(Math.min(retryDelayMs * attempt, policy?.retryMaxDelayMs ?? Infinity), signal)
      } catch (sleepError) {
        throw normalizeApiError(sleepError)
      }
    }
  }
}

export const requestWithPolicy = async <T>(
  task: (signal: AbortSignal) => Promise<T>,
  policy?: RequestPolicy,
  signal?: AbortSignal
): Promise<T> => {
  return runWithPolicy(task, policy, signal)
}

const parseResponseBody = async (response: Response): Promise<unknown> => {
  const contentType = response.headers.get('content-type') || ''

  if (contentType.includes('application/json')) {
    try {
      return await response.json()
    } catch {
      return null
    }
  }

  try {
    const text = await response.text()
    return text || null
  } catch {
    return null
  }
}

export interface FetchPolicy extends RequestPolicy {
  signal?: AbortSignal
}

export const fetchWithPolicy = async (
  input: RequestInfo | URL,
  init: RequestInit,
  policy?: FetchPolicy
): Promise<Response> => {
  const headers = new Headers(init.headers)
  if (!headers.has('Accept-Language')) {
    headers.set('Accept-Language', getActiveLocale())
  }
  return runWithPolicy(
    async (signal) => {
      const response = await transportFetch(input, {
        ...init,
        headers,
        signal,
      })

      if (!response.ok) {
        const payload = await parseResponseBody(response)
        throw createHttpStatusError(response.status, response.statusText, payload)
      }

      return response
    },
    policy,
    policy?.signal
  )
}
