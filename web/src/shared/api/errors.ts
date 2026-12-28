import axios from 'axios'

export type ApiErrorKind =
  | 'network'
  | 'timeout'
  | 'abort'
  | 'unauthorized'
  | 'forbidden'
  | 'http'
  | 'unknown'

export interface ApiClientErrorInit {
  kind: ApiErrorKind
  message: string
  status?: number
  code?: string | number
  retryable?: boolean
  cause?: unknown
}

export class ApiClientError extends Error {
  readonly kind: ApiErrorKind
  readonly status?: number
  readonly code?: string | number
  readonly retryable: boolean
  readonly cause?: unknown

  constructor(init: ApiClientErrorInit) {
    super(init.message)
    this.name = 'ApiClientError'
    this.kind = init.kind
    this.status = init.status
    this.code = init.code
    this.retryable = init.retryable ?? false
    this.cause = init.cause
  }
}

const nonEmpty = (value: unknown): value is string =>
  typeof value === 'string' && value.trim().length > 0

// A body read as bytes (ArrayBuffer, typed array) is decoded as UTF-8 JSON,
// so a binary request's error reads like any other; bytes that are not JSON
// say nothing. The buffer is recognised by shape, not instanceof: it may come
// from another realm.
const decodePayload = (payload: unknown): unknown => {
  if (!payload || typeof payload !== 'object') return payload
  const bytes = ArrayBuffer.isView(payload)
    ? new Uint8Array(payload.buffer, payload.byteOffset, payload.byteLength)
    : Object.prototype.toString.call(payload) === '[object ArrayBuffer]'
      ? new Uint8Array(payload as ArrayBuffer)
      : undefined
  if (!bytes) return payload
  try {
    return JSON.parse(new TextDecoder().decode(bytes)) as unknown
  } catch {
    return undefined
  }
}

// Native HTTP APIs return {error, message} via httpkit.WriteError. Legacy
// {code, error}, {code, message}, and bare {error} shapes remain accepted
// during rolling deploys and for third-party responses.
const readErrorBody = (input: unknown): { code?: string; message?: string } => {
  if (!input || typeof input !== 'object') return {}
  const value = input as Record<string, unknown>
  const code = nonEmpty(value.code)
    ? value.code
    : nonEmpty(value.message) && nonEmpty(value.error)
      ? value.error
      : undefined
  return { code, message: [value.msg, value.message, value.error].find(nonEmpty) }
}

export const createHttpStatusError = (
  status: number,
  statusText: string,
  payload?: unknown
): ApiClientError => {
  const body = decodePayload(payload)
  const { code, message } = readErrorBody(body)

  if (status === 401) {
    return new ApiClientError({
      kind: 'unauthorized',
      status,
      code,
      message: message || 'Unauthorized',
      retryable: false,
      cause: body,
    })
  }

  if (status === 403) {
    return new ApiClientError({
      kind: 'forbidden',
      status,
      code,
      message: message || 'Forbidden',
      retryable: false,
      cause: body,
    })
  }

  return new ApiClientError({
    kind: 'http',
    status,
    code,
    message: message || statusText || `HTTP ${status}`,
    retryable: status === 429 || status >= 500,
    cause: body,
  })
}

const isAbortError = (error: unknown): boolean =>
  typeof error === 'object' && error !== null && (error as { name?: unknown }).name === 'AbortError'

// Narrow TypeError classification to actual fetch/transport failures rather than
// arbitrary JS bugs (e.g. "Cannot read properties of undefined" / "is not a function").
const JS_BUG_TYPE_ERROR_RE =
  /cannot (read|set|destructure|convert)|is not (a function|iterable|an object|a constructor)|assignment to constant|invalid url|failed to construct/i
const FETCH_NETWORK_TYPE_ERROR_RE =
  /\b(failed to fetch|fetch failed|load failed|networkerror|network|offline|connection|response lost|cors|socket|econn\w*|enotfound|etimedout|err_network|internet)\b/i

const isFetchNetworkTypeError = (error: TypeError): boolean => {
  const msg = error.message
  if (!msg || JS_BUG_TYPE_ERROR_RE.test(msg)) return false
  return FETCH_NETWORK_TYPE_ERROR_RE.test(msg)
}

export const normalizeApiError = (
  error: unknown,
  fallbackMessage = 'Request failed'
): ApiClientError => {
  if (error instanceof ApiClientError) {
    return error
  }

  // A cancelled axios request (CanceledError, an AxiosError without a
  // response) is the caller's abort, never a retryable network error.
  if (isAbortError(error) || axios.isCancel(error)) {
    return new ApiClientError({
      kind: 'abort',
      message: 'Request aborted',
      retryable: false,
      cause: error,
    })
  }

  if (axios.isAxiosError(error)) {
    const status = error.response?.status
    const payload = error.response?.data

    if (error.code === 'ECONNABORTED') {
      return new ApiClientError({
        kind: 'timeout',
        message: 'Request timeout',
        status,
        code: error.code,
        retryable: true,
        cause: error,
      })
    }

    if (status !== undefined) {
      return createHttpStatusError(status, error.message, payload)
    }

    return new ApiClientError({
      kind: 'network',
      message: error.message || 'Network error',
      code: error.code,
      retryable: true,
      cause: error,
    })
  }

  if (error instanceof TypeError && isFetchNetworkTypeError(error)) {
    return new ApiClientError({
      kind: 'network',
      message: error.message || 'Network error',
      retryable: true,
      cause: error,
    })
  }

  if (error instanceof Error) {
    return new ApiClientError({
      kind: 'unknown',
      message: error.message || fallbackMessage,
      retryable: false,
      cause: error,
    })
  }

  return new ApiClientError({
    kind: 'unknown',
    message: fallbackMessage,
    retryable: false,
    cause: error,
  })
}

export const isApiClientError = (error: unknown): error is ApiClientError =>
  error instanceof ApiClientError
