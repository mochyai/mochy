import { computed, shallowReactive } from 'vue'
import { randomUUID } from '@/shared/utils/randomUUID'
import {
  getRuntimeApiOrigin,
  getRuntimeWebSocketUrl,
  isAuthEnabled,
  notifyUnauthorized,
  onRuntimeApiOriginChange,
} from '@/shared/api/base'

const CLIENT_INSTANCE_STORAGE_KEY = 'eino_client_executor_instance_id'
const EXECUTOR_CHANNEL_NAME = 'eino_client_executor'
const LEASE_INTERVAL_MS = 30_000
const MAX_CHUNK_BYTES = 65_536
const MAX_REQUEST_BODY_BYTES = 16 * 1024 * 1024
const MAX_BUFFERED_BYTES = MAX_CHUNK_BYTES * 16
const UUID_BYTES = 16
const BINARY_PREFIX_BYTES = 1 + UUID_BYTES
const REQUEST_BODY_KIND = 1
const RESPONSE_BODY_KIND = 2
const SOCKET_OPEN = 1
const RECONNECT_DELAYS_MS = [500, 1_000, 2_000, 4_000, 8_000, 15_000] as const

let runtimeClientExecutorEnabled: boolean | null = null

export const setRuntimeClientExecutorEnabled = (enabled: boolean | null): void => {
  runtimeClientExecutorEnabled = enabled
}

export const isClientExecutorAllowed = (
  authEnabled: boolean = isAuthEnabled,
  capabilitiesEnabled?: boolean | null
): boolean => {
  const serverEnabled =
    capabilitiesEnabled ??
    runtimeClientExecutorEnabled ??
    import.meta.env.VITE_ENABLE_CLIENT_EXECUTOR === 'true'
  return (
    serverEnabled &&
    (authEnabled || import.meta.env.VITE_ALLOW_UNAUTHENTICATED_CLIENT_EXECUTOR === 'true')
  )
}

export const isClientExecutorEnabled = isClientExecutorAllowed()

interface ReadyMessage {
  type: 'ready'
  executor_id: string
  client_instance_id: string
  lease_expires_in_seconds: number
  max_concurrency: number
  max_chunk_bytes: number
}

interface ExecuteHttpMessage {
  type: 'execute_http'
  request_id: string
  method: string
  url: string
  allowed_base_url: string
  headers: Record<string, string[]>
  timeout_ms: number
}

interface RequestControlMessage {
  type: 'request_body_end' | 'cancel'
  request_id: string
}

type ServerControlMessage =
  | ReadyMessage
  | ExecuteHttpMessage
  | RequestControlMessage
  | { type: 'ping' | 'pong' }

interface ActiveRequest {
  abortController: AbortController
  message: ExecuteHttpMessage
  requestBodyChunks: Uint8Array[]
  requestBodyBytes: number
  started: boolean
  timeoutId?: ReturnType<typeof setTimeout>
  timedOut: boolean
}

interface ClientExecutorContext {
  clientInstanceId?: string
  clientExecutorId?: string
}

let clientInstanceId: string | null = null
let clientExecutorId: string | null = null
let executorOrigin = ''
let socket: WebSocket | null = null
let shouldRun = false
let reconnectAttempt = 0
let reconnectTimer: ReturnType<typeof setTimeout> | null = null
let leaseTimer: ReturnType<typeof setInterval> | null = null
let leaseFailures = 0
let maxConcurrency = 1
let negotiatedMaxChunkBytes = MAX_CHUNK_BYTES
let unsubscribeOriginChange: (() => void) | null = null
let logoutChannel: BroadcastChannel | null = null
// Reactive so a pending app update can wait out the requests this tab serves.
const activeRequests = shallowReactive(new Map<string, ActiveRequest>())
export const activeExecutorRequests = computed(() => activeRequests.size)

const isRecord = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null

const getClientInstanceId = (): string => {
  if (clientInstanceId) return clientInstanceId

  try {
    const stored = sessionStorage.getItem(CLIENT_INSTANCE_STORAGE_KEY)
    if (stored) {
      clientInstanceId = stored
      return stored
    }
    clientInstanceId = randomUUID()
    sessionStorage.setItem(CLIENT_INSTANCE_STORAGE_KEY, clientInstanceId)
    return clientInstanceId
  } catch {
    // sessionStorage is unavailable: the id lives as long as this page.
    return (clientInstanceId = randomUUID())
  }
}

const parseControlMessage = (data: string): ServerControlMessage | null => {
  try {
    const parsed: unknown = JSON.parse(data)
    if (!isRecord(parsed) || typeof parsed.type !== 'string') return null
    return parsed as unknown as ServerControlMessage
  } catch {
    return null
  }
}

const sendJson = (message: Record<string, unknown>): boolean => {
  if (!socket || socket.readyState !== SOCKET_OPEN) return false
  socket.send(JSON.stringify(message))
  return true
}

const uuidToBytes = (uuid: string): Uint8Array | null => {
  const hex = uuid.replaceAll('-', '')
  if (!/^[0-9a-fA-F]{32}$/.test(hex)) return null
  const bytes = new Uint8Array(UUID_BYTES)
  for (let index = 0; index < UUID_BYTES; index++) {
    bytes[index] = Number.parseInt(hex.slice(index * 2, index * 2 + 2), 16)
  }
  return bytes
}

const bytesToUuid = (bytes: Uint8Array): string => {
  const hex = Array.from(bytes, (value) => value.toString(16).padStart(2, '0')).join('')
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`
}

const waitForSocketCapacity = async (): Promise<void> => {
  while (socket?.readyState === SOCKET_OPEN && socket.bufferedAmount > MAX_BUFFERED_BYTES) {
    await new Promise((resolve) => setTimeout(resolve, 10))
  }
  if (!socket || socket.readyState !== SOCKET_OPEN) {
    throw new Error('executor_connection_closed')
  }
}

const sendBinaryChunk = async (requestId: string, chunk: Uint8Array): Promise<void> => {
  const uuid = uuidToBytes(requestId)
  if (!uuid) throw new Error('invalid_request_id')

  for (let offset = 0; offset < chunk.byteLength; offset += negotiatedMaxChunkBytes) {
    await waitForSocketCapacity()
    const part = chunk.subarray(
      offset,
      Math.min(offset + negotiatedMaxChunkBytes, chunk.byteLength)
    )
    const frame = new Uint8Array(BINARY_PREFIX_BYTES + part.byteLength)
    frame[0] = RESPONSE_BODY_KIND
    frame.set(uuid, 1)
    frame.set(part, BINARY_PREFIX_BYTES)
    const activeSocket = socket
    if (!activeSocket || activeSocket.readyState !== SOCKET_OPEN) {
      throw new Error('executor_connection_closed')
    }
    activeSocket.send(frame)
  }
}

const headersToFetchHeaders = (headers: Record<string, string[]>): Headers => {
  const result = new Headers()
  for (const [name, values] of Object.entries(headers)) {
    for (const value of values) result.append(name, value)
  }
  return result
}

const headersFromResponse = (headers: Headers): Record<string, string[]> => {
  const result: Record<string, string[]> = {}
  headers.forEach((value, name) => {
    ;(result[name] ??= []).push(value)
  })
  return result
}

const finishActiveRequest = (requestId: string): void => {
  const active = activeRequests.get(requestId)
  if (!active) return
  if (active.timeoutId) clearTimeout(active.timeoutId)
  activeRequests.delete(requestId)
}

const sendRequestError = (requestId: string, code: string, message: string): void => {
  sendJson({ type: 'error', request_id: requestId, code, message })
}

const isLoopbackHostname = (hostname: string): boolean => {
  const normalized = hostname.replace(/^\[|\]$/g, '').toLowerCase()
  return (
    normalized === 'localhost' ||
    normalized === '::1' ||
    normalized === '0:0:0:0:0:0:0:1' ||
    normalized.startsWith('127.')
  )
}

const isPathWithinBase = (pathname: string, basePathname: string): boolean => {
  const basePath = basePathname.replace(/\/+$/, '') || '/'
  if (basePath === '/') return pathname.startsWith('/')
  return pathname === basePath || pathname.startsWith(`${basePath}/`)
}

export const isAllowedClientFetchTarget = (targetValue: string, baseValue: string): boolean => {
  try {
    const target = new URL(targetValue)
    const base = new URL(baseValue)
    if (target.username || target.password || base.username || base.password) return false
    if (target.origin !== base.origin) return false
    if (
      target.protocol !== 'https:' &&
      !(target.protocol === 'http:' && isLoopbackHostname(target.hostname))
    ) {
      return false
    }
    return isPathWithinBase(target.pathname, base.pathname)
  } catch {
    return false
  }
}

const streamHttpResponse = async (requestId: string, response: Response): Promise<void> => {
  if (
    !sendJson({
      type: 'http_response_start',
      request_id: requestId,
      status: response.status,
      headers: headersFromResponse(response.headers),
    })
  ) {
    throw new Error('executor_connection_closed')
  }

  const reader = response.body?.getReader()
  if (reader) {
    while (true) {
      const { done, value } = await reader.read()
      if (done) break
      if (value.byteLength > 0) await sendBinaryChunk(requestId, value)
    }
  }
  sendJson({ type: 'http_response_end', request_id: requestId })
}

const concatenateRequestBody = (active: ActiveRequest): ArrayBuffer => {
  const body = new Uint8Array(active.requestBodyBytes)
  let offset = 0
  for (const chunk of active.requestBodyChunks) {
    body.set(chunk, offset)
    offset += chunk.byteLength
  }
  return body.buffer
}

const runHttpRequest = async (requestId: string, active: ActiveRequest): Promise<void> => {
  if (active.started || active.abortController.signal.aborted) return
  active.started = true
  const { message, abortController } = active
  const method = message.method.toUpperCase()

  try {
    const init: RequestInit = {
      method,
      headers: headersToFetchHeaders(message.headers),
      body: method === 'GET' || method === 'HEAD' ? undefined : concatenateRequestBody(active),
      credentials: 'omit',
      redirect: 'error',
      cache: 'no-store',
      referrerPolicy: 'no-referrer',
      signal: abortController.signal,
    }
    const response = await fetch(message.url, init)
    await streamHttpResponse(requestId, response)
  } catch {
    if (active.timedOut) {
      sendRequestError(requestId, 'request_timeout', 'The provider request timed out.')
    } else if (!abortController.signal.aborted) {
      sendRequestError(
        requestId,
        'CLIENT_FETCH_FAILED',
        'The browser could not complete the provider request.'
      )
    }
  } finally {
    finishActiveRequest(requestId)
  }
}

const executeHttpRequest = (message: ExecuteHttpMessage): void => {
  if (activeRequests.has(message.request_id) || !uuidToBytes(message.request_id)) {
    sendRequestError(message.request_id, 'invalid_request', 'The request identifier is invalid.')
    return
  }
  if (!isAllowedClientFetchTarget(message.url, message.allowed_base_url)) {
    sendRequestError(
      message.request_id,
      'CLIENT_FETCH_FAILED',
      'The provider target is not allowed.'
    )
    return
  }
  if (activeRequests.size >= maxConcurrency) {
    sendRequestError(message.request_id, 'executor_busy', 'The browser executor is busy.')
    return
  }

  const method = message.method.toUpperCase()
  const abortController = new AbortController()
  const active: ActiveRequest = {
    abortController,
    message,
    requestBodyChunks: [],
    requestBodyBytes: 0,
    started: false,
    timedOut: false,
  }
  activeRequests.set(message.request_id, active)

  if (message.timeout_ms > 0) {
    active.timeoutId = setTimeout(
      () => {
        active.timedOut = true
        abortController.abort()
        if (!active.started) {
          sendRequestError(message.request_id, 'request_timeout', 'The provider request timed out.')
          finishActiveRequest(message.request_id)
        }
      },
      Math.min(message.timeout_ms, 2_147_483_647)
    )
  }
  if (method === 'GET' || method === 'HEAD') void runHttpRequest(message.request_id, active)
}

const handleRequestBodyChunk = (frame: ArrayBuffer): void => {
  if (frame.byteLength < BINARY_PREFIX_BYTES) return
  const bytes = new Uint8Array(frame)
  if (bytes[0] !== REQUEST_BODY_KIND) return
  const requestId = bytesToUuid(bytes.subarray(1, BINARY_PREFIX_BYTES))
  const active = activeRequests.get(requestId)
  if (!active || active.started || active.abortController.signal.aborted) return

  const chunk = bytes.slice(BINARY_PREFIX_BYTES)
  if (chunk.byteLength > negotiatedMaxChunkBytes) {
    active.abortController.abort()
    sendRequestError(requestId, 'chunk_too_large', 'The request body chunk exceeds 64 KiB.')
    finishActiveRequest(requestId)
    return
  }
  active.requestBodyBytes += chunk.byteLength
  if (active.requestBodyBytes > MAX_REQUEST_BODY_BYTES) {
    active.abortController.abort()
    sendRequestError(requestId, 'request_body_too_large', 'The request body exceeds 16 MiB.')
    finishActiveRequest(requestId)
    return
  }
  active.requestBodyChunks.push(chunk)
}

const handleRequestControl = (message: RequestControlMessage): void => {
  const active = activeRequests.get(message.request_id)
  if (!active) return
  if (message.type === 'cancel') {
    active.abortController.abort()
    if (!active.started) finishActiveRequest(message.request_id)
    return
  }
  void runHttpRequest(message.request_id, active)
}

const clearLeaseTimer = (): void => {
  if (leaseTimer) clearInterval(leaseTimer)
  leaseTimer = null
  leaseFailures = 0
}

const executorApiUrl = (origin: string, executorId: string): string =>
  `${origin}/api/v1/client-executors/${encodeURIComponent(executorId)}`

const renewLease = async (): Promise<void> => {
  if (!clientExecutorId || !shouldRun) return
  try {
    const response = await fetch(`${executorApiUrl(executorOrigin, clientExecutorId)}/lease`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ client_instance_id: getClientInstanceId() }),
      credentials: isAuthEnabled ? 'include' : 'same-origin',
      cache: 'no-store',
    })
    if (response.status === 401) {
      notifyUnauthorized()
      return
    }
    if (!response.ok) throw new Error('lease_rejected')
    leaseFailures = 0
  } catch {
    leaseFailures += 1
    if (leaseFailures >= 3) socket?.close()
  }
}

const startLeaseTimer = (): void => {
  clearLeaseTimer()
  leaseTimer = setInterval(() => void renewLease(), LEASE_INTERVAL_MS)
}

const handleReady = (message: ReadyMessage): void => {
  if (message.client_instance_id !== getClientInstanceId()) {
    socket?.close()
    return
  }
  clientExecutorId = message.executor_id
  maxConcurrency = Math.max(1, Math.floor(message.max_concurrency))
  negotiatedMaxChunkBytes = Math.max(
    1,
    Math.min(MAX_CHUNK_BYTES, Math.floor(message.max_chunk_bytes))
  )
  reconnectAttempt = 0
  startLeaseTimer()
}

const handleControlMessage = (message: ServerControlMessage): void => {
  switch (message.type) {
    case 'ready':
      handleReady(message)
      break
    case 'execute_http':
      void executeHttpRequest(message)
      break
    case 'request_body_end':
    case 'cancel':
      handleRequestControl(message)
      break
    case 'ping':
      sendJson({ type: 'pong' })
      break
  }
}

const abortAllRequests = (): void => {
  for (const active of activeRequests.values()) active.abortController.abort()
  activeRequests.clear()
}

const clearReconnectTimer = (): void => {
  if (reconnectTimer) clearTimeout(reconnectTimer)
  reconnectTimer = null
}

const scheduleReconnect = (): void => {
  if (!shouldRun || reconnectTimer) return
  const delay = RECONNECT_DELAYS_MS[Math.min(reconnectAttempt, RECONNECT_DELAYS_MS.length - 1)]
  reconnectAttempt += 1
  reconnectTimer = setTimeout(() => {
    reconnectTimer = null
    connect()
  }, delay)
}

const connect = (): void => {
  if (!shouldRun || socket) return
  const instanceId = getClientInstanceId()
  const url = new URL(getRuntimeWebSocketUrl('/api/v1/client-executors/ws'))
  url.searchParams.set('client_instance_id', instanceId)
  executorOrigin = getRuntimeApiOrigin()

  const nextSocket = new WebSocket(url)
  nextSocket.binaryType = 'arraybuffer'
  socket = nextSocket
  nextSocket.onmessage = (event) => {
    if (typeof event.data === 'string') {
      const message = parseControlMessage(event.data)
      if (message) handleControlMessage(message)
      return
    }
    if (event.data instanceof ArrayBuffer) handleRequestBodyChunk(event.data)
  }
  nextSocket.onclose = () => {
    if (socket !== nextSocket) return
    socket = null
    clientExecutorId = null
    clearLeaseTimer()
    abortAllRequests()
    scheduleReconnect()
  }
  nextSocket.onerror = () => nextSocket.close()
}

const initLogoutChannel = (): void => {
  if (logoutChannel || typeof BroadcastChannel === 'undefined') return
  logoutChannel = new BroadcastChannel(EXECUTOR_CHANNEL_NAME)
  logoutChannel.onmessage = (event) => {
    if (isRecord(event.data) && event.data.type === 'logout') {
      void revokeClientExecutor({ broadcast: false })
    }
  }
}

export const getClientExecutorContext = (): ClientExecutorContext => {
  if (!isClientExecutorAllowed()) return {}
  return {
    clientInstanceId: getClientInstanceId(),
    ...(clientExecutorId && { clientExecutorId }),
  }
}

export const startClientExecutor = (): void => {
  if (!isClientExecutorAllowed() || shouldRun) return
  shouldRun = true
  initLogoutChannel()
  unsubscribeOriginChange ??= onRuntimeApiOriginChange(() => {
    if (!isClientExecutorAllowed()) {
      stopClientExecutor()
      return
    }
    if (socket) {
      const staleSocket = socket
      socket = null
      staleSocket.close()
    }
    clientExecutorId = null
    clearLeaseTimer()
    abortAllRequests()
    clearReconnectTimer()
    connect()
  })
  connect()
}

export const stopClientExecutor = (): void => {
  shouldRun = false
  clearReconnectTimer()
  clearLeaseTimer()
  abortAllRequests()
  clientExecutorId = null
  const currentSocket = socket
  socket = null
  currentSocket?.close()
}

// A build without the executor has no local lease. Other tabs may still be
// running the previous build, so they must keep receiving logout broadcasts.
function broadcastLogout() {
  initLogoutChannel()
  logoutChannel?.postMessage({ type: 'logout' })
}

export const revokeClientExecutor = async (
  options: { broadcast?: boolean } = {}
): Promise<void> => {
  const broadcast = options.broadcast !== false
  const serverEnabled =
    runtimeClientExecutorEnabled ?? import.meta.env.VITE_ENABLE_CLIENT_EXECUTOR === 'true'
  if (!serverEnabled) {
    if (broadcast) broadcastLogout()
    return
  }
  const executorId = clientExecutorId
  const origin = executorOrigin
  stopClientExecutor()
  if (broadcast) broadcastLogout()
  if (!executorId) return

  try {
    const response = await fetch(executorApiUrl(origin, executorId), {
      method: 'DELETE',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ client_instance_id: getClientInstanceId() }),
      credentials: isAuthEnabled ? 'include' : 'same-origin',
      cache: 'no-store',
      keepalive: true,
    })
    if (response.status === 401) notifyUnauthorized()
  } catch {
    // The 90-second server lease is the fallback when a tab cannot send its revoke request.
  }
}
