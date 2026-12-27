import { toRaw } from 'vue'
import { parse as parsePartialJson } from 'partial-json'
import { t } from '@/shared/i18n'
import type { ToolCallState } from '@/features/chat/types'

const formatCache = new WeakMap<object, string>()

/**
 * Parse a tool call's args, which stream in as a JSON string
 * assembled delta-by-delta. Mid-stream the string is a valid PREFIX but not yet
 * closed (`{"query":"北` — missing the trailing `"}`). Standard JSON.parse is
 * all-or-nothing and throws on any unclosed token, which forced a raw half-JSON
 * string to be shown while streaming. partial-json virtually completes the
 * missing closers so the structured fields take shape progressively instead of
 * jittering as a broken string (mirrors lobe-chat's `partial-json` usage in its
 * Arguments renderer).
 *
 * - non-string (already an object) → returned as-is
 * - empty string → returned as-is (no payload yet)
 * - truly malformed input (not merely incomplete) → fall back to the raw string
 */
export function parseToolArgs(raw: unknown): unknown {
  if (raw === undefined || raw === null) return undefined
  if (typeof raw === 'string') {
    if (raw === '') return raw
    try {
      return parsePartialJson(raw)
    } catch {
      return raw
    }
  }
  return raw
}

/**
 * Parse a tool result, or the preview of one the server saved aside. A result
 * arrives whole, so it is JSON only when it parses as JSON; anything else is
 * the tool's text. partial-json would read text that merely starts like JSON
 * — a page's `[Skip to content](…)`, a grep line `42-…` — as `[]` or `42`.
 */
export function parseToolResult(raw: unknown): unknown {
  if (raw === undefined || raw === null) return undefined
  if (typeof raw !== 'string' || raw === '') return raw
  try {
    return JSON.parse(raw)
  } catch {
    return raw
  }
}

type PayloadField = 'args' | 'result'
const parsedPayloads = new WeakMap<
  object,
  Partial<Record<PayloadField, { raw: unknown; value: unknown }>>
>()

/**
 * A tool call's parsed args or result, parsed again only when that field changed. A
 * delta re-renders every view of a group, and each would otherwise re-parse every
 * call's payload, not just the one still streaming.
 */
export function parseToolCallPayload(toolCall: ToolCallState, field: PayloadField): unknown {
  // Read through the proxy so a computed calling this tracks the field.
  const raw = toolCall[field]
  const owner = toRaw(toolCall)
  let fields = parsedPayloads.get(owner)
  if (!fields) parsedPayloads.set(owner, (fields = {}))
  const last = fields[field]
  if (last && last.raw === raw) return last.value
  const value = field === 'args' ? parseToolArgs(raw) : parseToolResult(raw)
  fields[field] = { raw, value }
  return value
}

function unescapeString(val: string): string {
  return val.replace(/\\n/g, '\n').replace(/\\t/g, '\t').replace(/\\r/g, '\r').replace(/\\"/g, '"')
}

export function formatValue(val: unknown): string {
  if (typeof val === 'string') return unescapeString(val)
  if (val === null) return 'null'
  if (typeof val === 'boolean' || typeof val === 'number') return String(val)
  return JSON.stringify(val, null, 2)
}

export function cachedFormatValue(val: unknown): string {
  if (typeof val === 'object' && val !== null) {
    let cached = formatCache.get(val)
    if (!cached) {
      cached = formatValue(val)
      formatCache.set(val, cached)
    }
    return cached
  }
  return formatValue(val)
}

// Tool failures are stored as a JSON envelope so the Agent can reliably
// recognize them. For display, a single error field is clearer as plain text
// and avoids re-escaping quotes that are already part of the error message.
export function formatToolResult(val: unknown): string {
  if (isPlainObject(val) && Object.keys(val).length === 1 && typeof val.error === 'string') {
    return formatValue(val.error)
  }
  return cachedFormatValue(val)
}

export function isMultiline(val: unknown): boolean {
  return cachedFormatValue(val).includes('\n')
}

export function isPlainObject(val: unknown): val is Record<string, unknown> {
  return typeof val === 'object' && val !== null && !Array.isArray(val)
}

export function isCollapsible(val: unknown): boolean {
  const formatted = cachedFormatValue(val)
  return formatted.split('\n').length > 4 || formatted.length > 300
}

export function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`
}

// Milliseconds as the largest whole-ish unit ("2分钟", "1.5小时"); non-numbers pass through.
export function formatDuration(value: string | number): string {
  const milliseconds = Number(value)
  if (!Number.isFinite(milliseconds) || milliseconds <= 0) {
    return String(value)
  }

  const units = [
    { label: t('tools.format.day'), value: 24 * 60 * 60 * 1000 },
    { label: t('tools.format.hour'), value: 60 * 60 * 1000 },
    { label: t('tools.format.minute'), value: 60 * 1000 },
    { label: t('tools.format.second'), value: 1000 },
  ]
  const unit = units.find((entry) => milliseconds >= entry.value)
  if (!unit) {
    return `${milliseconds}ms`
  }

  const amount = milliseconds / unit.value
  const text = Number.isInteger(amount) ? String(amount) : amount.toFixed(1).replace(/\.0$/, '')
  return `${text}${unit.label}`
}

// Readers of one field of a tool payload, trying each key in turn.
export function getStringField(data: Record<string, unknown>, keys: string[]): string {
  for (const key of keys) {
    const value = data[key]
    if (typeof value === 'string') return value
    if (typeof value === 'number') return String(value)
  }
  return ''
}

export function getNumberField(data: Record<string, unknown>, keys: string[]): number {
  for (const key of keys) {
    const value = data[key]
    if (typeof value === 'number' && Number.isFinite(value)) return value
    if (typeof value === 'string') {
      const parsed = Number(value)
      if (Number.isFinite(parsed)) return parsed
    }
  }
  return 0
}

export function getBooleanField(data: Record<string, unknown>, keys: string[]): boolean {
  for (const key of keys) {
    const value = data[key]
    if (typeof value === 'boolean') return value
    if (typeof value === 'string') return value.toLowerCase() === 'true'
  }
  return false
}
