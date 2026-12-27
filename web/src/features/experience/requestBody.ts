import { t } from '@/shared/i18n'
import { redactSecrets } from '@/shared/experience/types'
import type { JsonValue } from '@/shared/types'
import { readThinking } from '@/features/agent/thinking'

// One comparison for "is this the request that was recorded": client replay
// checks every non-GET body against its api_request / stream_open body, and a
// backend replay checks the run the page posts against the recorded run
// request. Both normalize, then report the first path that differs.
//
// Normalization drops only what a replayed page cannot reproduce and the
// server does not act on: values minted per page instance (admission key,
// client message id, AskUserQuestion's per-tab client id and report counter)
// and credentials the recording masked. Everything a person chose (messages,
// model parameters, branch start, mount, channel switch, answers, queued
// turns) stays.

const isRecord = (v: unknown): v is Record<string, JsonValue> =>
  !!v && typeof v === 'object' && !Array.isArray(v)

/**
 * What the backend parses a native run admission body back to: client-minted
 * ids (`key`, `client_id`) dropped, unset and empty values omitted as the
 * canonical request omits them, while every semantic choice stays.
 */
export function canonicalRunInput(input: Record<string, JsonValue>): Record<string, JsonValue> {
  const out: Record<string, JsonValue> = {}
  if (isRecord(input.message)) {
    // Only what the server reads as nothing is folded: a missing or null content
    // is "", and missing, null or empty parts are none. Anything else stays as
    // sent, so a message the server would refuse (a retired field, parts that
    // are not a list) still shows as a difference.
    const { content, parts, ...rest } = input.message
    const message: Record<string, JsonValue> = { ...rest, content: content ?? '' }
    if (Array.isArray(parts)) {
      if (parts.length > 0)
        message.parts = parts.map((part) =>
          isRecord(part)
            ? Object.fromEntries(Object.entries(part).filter(([, v]) => v !== undefined))
            : part
        )
    } else if (parts != null) {
      message.parts = parts
    }
    out.message = message
  }
  if (isRecord(input.agent)) {
    const agent: Record<string, JsonValue> = {}
    for (const field of ['preset_id', 'use_draft', 'model', 'system_prompt'] as const)
      if (input.agent[field]) agent[field] = input.agent[field]
    if (input.agent.chat === true) agent.chat = true
    // As the backend parses it: a switch from before levels is the level it meant.
    if (input.agent.thinking != null && input.agent.thinking !== '')
      agent.thinking = readThinking(input.agent.thinking)
    if (Array.isArray(input.agent.tools)) agent.tools = input.agent.tools
    if (Array.isArray(input.agent.skills)) agent.skills = input.agent.skills
    if (typeof input.agent.image_model === 'string') agent.image_model = input.agent.image_model
    if (isRecord(input.agent.image_params)) agent.image_params = input.agent.image_params
    if (isRecord(input.agent.inline)) {
      agent.inline = {
        instructions: input.agent.inline.instructions ?? '',
        tools: input.agent.inline.tools ?? [],
        skills: input.agent.inline.skills ?? [],
      }
    }
    if (Object.keys(agent).length > 0) out.agent = agent
  }
  if (input.from) out.from = input.from
  if (typeof input.from_no === 'number' && input.from_no !== 0) out.from_no = input.from_no
  if (input.from_root === true) out.from_root = true
  if (typeof input.at_no === 'number' && input.at_no !== 0) out.at_no = input.at_no
  if (input.tree) out.tree = input.tree
  // Mount is a pointer on the server: "" unmounts while omitted keeps the current mount.
  if (typeof input.mount === 'string') out.mount = input.mount
  if (input.switch_channel === true) out.switch_channel = true
  if (input.channel) out.channel = input.channel
  if (input.reject_busy === true) out.reject_busy = true
  if (input.queue === true) {
    out.queue = true
    // Queued turns key local optimistic rows by submission id (scripted via
    // client_value in scenarios), so a mismatched key must fail comparison.
    if (input.key) out.key = input.key
  }
  if (input.deliver) out.deliver = input.deliver
  return out
}

/** The first path where two normalized values differ. */
function firstDifference(a: JsonValue, b: JsonValue, path: string): string | undefined {
  if (Array.isArray(a) && Array.isArray(b)) {
    if (a.length !== b.length) return `${path}.length`
    for (let i = 0; i < a.length; i++) {
      const found = firstDifference(a[i] as JsonValue, b[i] as JsonValue, `${path}[${i}]`)
      if (found) return found
    }
    return undefined
  }
  const isObject = (v: JsonValue) => !!v && typeof v === 'object' && !Array.isArray(v)
  if (isObject(a) && isObject(b)) {
    const x = a as Record<string, JsonValue>
    const y = b as Record<string, JsonValue>
    for (const key of new Set([...Object.keys(x), ...Object.keys(y)])) {
      const found = firstDifference(x[key] as JsonValue, y[key] as JsonValue, `${path}.${key}`)
      if (found) return found
    }
    return undefined
  }
  return a === b ? undefined : path || '.'
}

const valueAt = (value: JsonValue, path: string) =>
  path
    .split(/\.|\[(\d+)\]/)
    .filter(Boolean)
    .reduce<JsonValue | undefined>(
      (v, key) => (v && typeof v === 'object' ? (v as Record<string, JsonValue>)[key] : undefined),
      value
    )

/** Where `actual` departs from `expected`: "path：发送 X，录制 Y", or undefined when equal. */
export function mismatch(actual: JsonValue, expected: JsonValue): string | undefined {
  const path = firstDifference(actual, expected, '')
  if (!path) return undefined
  const show = (value: JsonValue) =>
    JSON.stringify(valueAt(value, path)) ?? t('lab.replay.valueNone')
  return t('lab.replay.bodyDiffDetail', { path, actual: show(actual), expected: show(expected) })
}

const RUN_PATH =
  /^\/api\/(?:trees(?:\/[^/]+\/fork)?|branches\/[^/]+\/(?:messages|send-now|continue|regenerate))$/
const PRESENCE_PATH = /^\/api\/questions\/[^/]+\/presence$/

/** A request body as the recording keeps it: parsed JSON with credentials masked, else raw text. */
function recorded(text: string): JsonValue {
  try {
    return redactSecrets(JSON.parse(text)) as JsonValue
  } catch {
    return text
  }
}

/** A body with the values a replayed page instance cannot reproduce removed. */
function normalized(path: string, text: string): JsonValue {
  const value = recorded(text)
  if (!value || typeof value !== 'object' || Array.isArray(value)) return value
  if (RUN_PATH.test(path)) return canonicalRunInput(value as Record<string, JsonValue>)
  if (PRESENCE_PATH.test(path)) {
    const { client: _client, seq: _seq, ...rest } = value
    return rest
  }
  return value
}

/**
 * Where a request body sent to `path` departs from the recorded one; undefined
 * when they are the same request.
 */
export function bodyMismatch(path: string, sent: string, recordedBody: string) {
  return mismatch(normalized(path, sent), normalized(path, recordedBody))
}
