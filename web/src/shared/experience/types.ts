export interface Identity {
  user_id?: string
  thread_id?: string
  session_id?: string
  run_id?: string
}
// Event kinds, word for word the backend's kind table (devops-backend
// internal/ports/experience/kind.go, the only vocabulary): ClientKind is its
// Client kinds (the only kinds an upload may carry), ServerKind its Server
// kinds. Adding, renaming or removing a kind changes both files.
export type ClientKind =
  | 'client_snapshot'
  | 'ui_action'
  | 'stream_open'
  | 'stream_response'
  | 'stream_chunk'
  | 'stream_end'
  | 'stream_identity'
  // Only a turn's own history read or run admission exchange.
  | 'api_request'
  | 'api_response'
  | 'recording_paused'
  | 'recording_error'
export type ServerKind =
  | 'provider_config'
  | 'llm_request'
  | 'llm_request_body'
  | 'llm_request_body_end'
  | 'llm_response'
  | 'llm_response_body'
  | 'llm_response_body_end'
  | 'llm_error'
  | 'recording_error'
export type RecordingKind = ClientKind | ServerKind
export interface RecordingEvent extends Identity {
  id: string
  recording_id: string
  source: 'client' | 'server'
  kind: RecordingKind
  connection_id?: string
  call_id?: string
  device_id?: string
  page_id?: string
  sequence: number
  at: string
  offset_ms: number
  received_at?: string
  body?: string
  meta?: Record<string, unknown> | null
}
/** Bundle and upload format version; readers reject any other. */
export const SCHEMA_VERSION = 1 as const
export type SchemaVersion = typeof SCHEMA_VERSION
/** ui_action a constructed scenario scripts for a value the client draws at random: args [name, value]. */
export const CLIENT_VALUE = 'client_value'
export interface RecordingBundle {
  schema_version: SchemaVersion
  events: RecordingEvent[]
}
/** One stored recording (a list row): a client turn or one server model call. */
export interface RecordingSummary {
  id: string
  source: 'client' | 'server'
  user_id: string
  thread_id: string
  run_id: string
  started_at: string
  duration_ms: number
  title: string
  preview: string
  model: string
  has_error: boolean
  /** outside_consent | rejected | truncated | paused */
  incomplete: string[]
  event_count: number
  bytes: number
  name: string
  notes: string
  regression: boolean
}
export const encodeBytes = (bytes: Uint8Array): string => {
  let value = ''
  for (let i = 0; i < bytes.length; i += 8192)
    value += String.fromCharCode(...bytes.subarray(i, i + 8192))
  return btoa(value)
}
export const decodeBytes = (body = ''): Uint8Array =>
  Uint8Array.from(atob(body), (char) => char.charCodeAt(0))
export const bodyText = (event: RecordingEvent): string =>
  new TextDecoder().decode(decodeBytes(event.body))

/**
 * Identity of an API request for recording and replay: method, path and the
 * query from both the URL and axios `params`, sorted. Recording and replay use
 * this one function so they cannot disagree on what "the same request" is.
 * The event stream's `profile` only picks how its events are written, and the
 * client reads either, so a recording replays whichever profile it holds.
 */
export function requestKey(method: string | undefined, url: string, params?: unknown): string {
  const parsed = new URL(url || '/', 'http://recording.local')
  const query = new URLSearchParams(parsed.search)
  query.delete('profile')
  if (params && typeof params === 'object')
    for (const [key, value] of Object.entries(params as Record<string, unknown>))
      if (value !== undefined && value !== null) query.append(key, String(value))
  const pairs = [...query.entries()].sort(([a], [b]) => a.localeCompare(b))
  const search = new URLSearchParams(pairs).toString()
  return `${(method ?? 'GET').toUpperCase()} ${parsed.pathname}${search ? '?' + search : ''}`
}

/** One API exchange the client already holds, carried in client_snapshot.meta.api. */
export interface SnapshotExchange {
  key: string
  status: number
  body: string
  at: string
}

// Credential-bearing field names. Only non-empty strings are masked, so flags
// such as has_api_key and counters such as max_tokens stay intact.
const SECRET_KEY =
  /^(api[_-]?key|.*[_-]?token|access[_-]?key|secret|.*[_-]secret|client[_-]secret|password|passwd|authorization|cookie|set-cookie|credentials?)$/i
export const REDACTED = '[已脱敏]' // i18n-match

/** Deep copy with credential values masked. */
export function redactSecrets(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(redactSecrets)
  if (!value || typeof value !== 'object') return value
  return Object.fromEntries(
    Object.entries(value as Record<string, unknown>).map(([key, item]) => [
      key,
      SECRET_KEY.test(key) && typeof item === 'string' && item !== ''
        ? REDACTED
        : redactSecrets(item),
    ])
  )
}
