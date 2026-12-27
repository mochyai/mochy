import { t } from '@/shared/i18n'
import type { ProviderFallbackInfo, RunStop } from '@/features/chat/wire'
import type { Message, RunTrouble } from '@/features/chat/types'
import { hasMessageBody } from '@/features/chat/messageIdentity'
import { isInterrupted } from '@/features/chat/utils/runContinuation'

export interface RetryInfo {
  reason?: string
  attempt?: number
  max_retries?: number
  switchable?: boolean
  phase?: string
  /** The call's channel and its provider id (request_failed, machine_disconnected, slow_ttft);
   *  request_failed: the failed call's error and the wait before the retry;
   *  slow_ttft: delay_ms carries the configured slow-TTFT threshold in milliseconds. */
  channel?: string
  provider_id?: string
  error?: string
  delay_ms?: number
}

const isRecord = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null && !Array.isArray(value)

export const isProviderFallbackInfo = (value: unknown): value is ProviderFallbackInfo => {
  if (!isRecord(value)) return false
  const maybeString = (field: string) =>
    value[field] === undefined || typeof value[field] === 'string'
  return (
    maybeString('from_provider_id') &&
    maybeString('from_provider_name') &&
    maybeString('from_model') &&
    maybeString('to_provider_id') &&
    maybeString('to_provider_name') &&
    maybeString('to_model') &&
    maybeString('reason') &&
    maybeString('error') &&
    (value.attempt === undefined || typeof value.attempt === 'number')
  )
}

export const fallbackLabel = (
  name?: string,
  id?: string,
  model?: string,
  fallback = t('chat.trouble.defaultChannel')
) => name || id || model || fallback

export const formatRetryHint = (info: RetryInfo): string => {
  if (info.reason === 'machine_disconnected') return t('chat.trouble.retryMachineDisconnected')
  if (info.reason === 'slow_ttft') return t('chat.trouble.retrySlowTtft')
  if (info.attempt && info.max_retries) {
    return t('chat.trouble.retryRequestFailedCount', {
      attempt: info.attempt,
      max: info.max_retries,
    })
  }
  return t('chat.trouble.retryRequestFailed')
}

/**
 * Pure slow-TTFT notice: no failed attempt and no machine wait preceded it, so
 * first output or cancellation clears the line outright instead of showing
 * "0 次重试后恢复" or a bogus stopped-failure bubble.
 */
export const isPureSlowTtft = (trouble: RunTrouble | undefined): boolean =>
  !!trouble &&
  trouble.state === 'retrying' &&
  !trouble.attempts.length &&
  !trouble.machine &&
  trouble.slowTtftSec !== undefined

/**
 * Whether a trouble line currently represents an active wait or retry (pulsing
 * status text, actionable switch controls, and needing settlement on output/end).
 */
export const isActiveTrouble = (trouble: RunTrouble | undefined): boolean =>
  !!trouble && (trouble.state === 'retrying' || trouble.slowTtftSec !== undefined)

/**
 * Whether a trouble line represents an active wait for model output (slow TTFT
 * or post-switch/recovered wait for the first token), where waiting dots stay
 * visible rather than being suppressed by failure/backoff UI.
 */
export const isWaitingTrouble = (trouble: RunTrouble | undefined): boolean =>
  !!trouble &&
  (trouble.state === 'switched' ||
    trouble.state === 'recovered' ||
    (trouble.state === 'retrying' &&
      trouble.slowTtftSec !== undefined &&
      trouble.machine !== 'waiting'))

export const keepsWaitingDots = (message: Pick<Message, 'trouble' | 'retryHint'>): boolean =>
  (!message.trouble && !message.retryHint) || isWaitingTrouble(message.trouble)

/**
 * The trouble line actually shown on a row: an assistant error without a run record
 * reads as a stopped run, and a share export with `hideRetries` keeps only stopped
 * outcomes.
 */
export const shownTroubleOf = (
  message: Pick<Message, 'role' | 'status' | 'timestamp' | 'errorText' | 'trouble'>,
  hideRetries = false
): RunTrouble | undefined => {
  const trouble =
    message.trouble ??
    (message.role !== 'user' && message.status === 'error'
      ? {
          state: 'stopped' as const,
          channel: '',
          attempts: [{ at: message.timestamp, channel: '', error: message.errorText ?? '' }],
        }
      : undefined)
  return hideRetries && trouble?.state !== 'stopped' ? undefined : trouble
}

/**
 * Places a trouble line under content already shown on its row, or heading an
 * empty row (`above: true`) — except active waiting lines (`isWaitingTrouble`,
 * i.e. slow-TTFT and post-switch waits), which stay below the waiting dots so
 * the bubble never shifts and expands in place when the first token lands.
 * A recovery, and the line already on a row that still shows nothing
 * (`earlier`), stay where they are: a wait's dots then open below a heading line.
 */
export const placeTrouble = (
  next: RunTrouble,
  canHead: boolean,
  earlier?: RunTrouble
): RunTrouble => {
  const { above: _, ...rest } = next
  const above =
    next.state === 'recovered'
      ? next.above
      : canHead && (earlier ? earlier.above : !isWaitingTrouble(next))
  return above ? { ...rest, above } : rest
}

export const recoveredTrouble = (t: RunTrouble): RunTrouble => {
  const { slowTtftSec: _slow, switchable: _sw, ...rest } = t
  if (t.state !== 'retrying') return rest
  return { ...rest, state: 'recovered', nextAt: undefined }
}

export const settleActiveTrouble = (
  trouble: RunTrouble,
  finished: boolean,
  runStop: RunStop | undefined
): RunTrouble | undefined => {
  if (
    isPureSlowTtft(trouble) ||
    (finished && trouble.state === 'retrying' && !trouble.attempts.length && !trouble.machine)
  ) {
    return undefined
  }
  return finished || trouble.state !== 'retrying'
    ? recoveredTrouble(trouble)
    : stoppedTroubleOf(trouble, runStop)
}

export const stoppedTroubleOf = (
  trouble: RunTrouble | undefined,
  runStop: RunStop | undefined
): RunTrouble => {
  const channelId = runStop ? runStop.provider_id : trouble?.channelId
  return {
    state: 'stopped',
    ...(runStop ? { stop: runStop.kind } : {}),
    channel: runStop?.channel || trouble?.channel || '',
    ...(channelId ? { channelId } : {}),
    attempts: trouble?.attempts ?? [],
  }
}

export const nextRetryTrouble = (
  v: RetryInfo,
  prev: RunTrouble | undefined,
  now: number
): RunTrouble | null => {
  if (v.reason === 'machine_disconnected') {
    return {
      state: 'retrying',
      channel: v.channel ?? prev?.channel ?? '',
      ...(v.provider_id ? { channelId: v.provider_id } : {}),
      machine: v.phase === 'retrying' ? 'reconnected' : 'waiting',
      switchable: v.switchable === true,
      attempts: [...(prev?.attempts ?? [])],
    }
  }
  if (v.reason === 'slow_ttft') {
    const slowTtftSec =
      typeof v.delay_ms === 'number' && v.delay_ms > 0
        ? Math.max(1, Math.round(v.delay_ms / 1000))
        : 0
    if (prev && (prev.state === 'switched' || prev.state === 'recovered')) {
      return {
        ...prev,
        channel: v.channel ?? prev.channel,
        ...(v.provider_id ? { channelId: v.provider_id } : {}),
        slowTtftSec,
        switchable: v.switchable === true,
        attempts: [...prev.attempts],
      }
    }
    return {
      state: 'retrying',
      channel: v.channel ?? prev?.channel ?? '',
      ...(v.provider_id ? { channelId: v.provider_id } : {}),
      ...(prev?.machine ? { machine: prev.machine } : {}),
      slowTtftSec,
      switchable: v.switchable === true,
      attempts: [...(prev?.attempts ?? [])],
    }
  }
  if (v.reason === 'request_failed') {
    const attempts = [...(prev?.attempts ?? [])]
    if (v.error) attempts.push({ at: now, channel: v.channel ?? '', error: v.error })
    return {
      state: 'retrying',
      channel: v.channel ?? '',
      ...(v.provider_id ? { channelId: v.provider_id } : {}),
      retry: v.attempt,
      maxRetries: v.max_retries,
      nextAt: v.delay_ms ? now + v.delay_ms : undefined,
      switchable: v.switchable === true,
      attempts,
    }
  }
  return null
}

export const messageShowsContent = (m: Message): boolean =>
  hasMessageBody(m.content, m.images) || !!m.tool_calls?.length || !!m.reasoning_content

/** The last shown assistant row in the current turn (ignoring hidden notices and interrupted rows). */
export const findTroubleHome = (list: Message[]): Message | undefined => {
  let lastUser = -1
  list.forEach((m, i) => m.role === 'user' && !m.hidden && (lastUser = i))
  return list
    .slice(lastUser + 1)
    .findLast((m) => m.role === 'assistant' && !isInterrupted(m) && messageShowsContent(m))
}

/**
 * Picks the row to attach a live trouble line to: prefers an existing empty
 * streaming placeholder (e.g. opened after a hidden inbox notification or round
 * discard) so notices stay paired with its waiting dots, else falls back to the
 * last shown row (such as a completed tool row).
 */
export const findTroubleTarget = (
  list: Message[],
  activeMsg: Message | null
): Message | undefined => {
  if (
    activeMsg?.status === 'streaming' &&
    !messageShowsContent(activeMsg) &&
    list.includes(activeMsg)
  )
    return activeMsg
  return findTroubleHome(list) ?? activeMsg ?? undefined
}

export const nextFallbackTrouble = (
  info: ProviderFallbackInfo,
  prev: RunTrouble | undefined,
  now: number
): RunTrouble => {
  const attempts = [...(prev?.attempts ?? [])]
  const from = fallbackLabel(
    info.from_provider_name,
    info.from_provider_id,
    info.from_model,
    t('chat.trouble.previousChannel')
  )
  if (info.error) attempts.push({ at: now, channel: from, error: info.error })
  const switchReason =
    info.reason === 'slow_ttft' || info.reason === 'first_frame_timeout' ? info.reason : undefined
  return {
    state: 'switched',
    channel: fallbackLabel(info.to_provider_name, info.to_provider_id, info.to_model),
    ...(info.to_provider_id ? { channelId: info.to_provider_id } : {}),
    ...(switchReason ? { switchReason } : {}),
    from,
    attempts,
  }
}
