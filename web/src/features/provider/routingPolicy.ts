import type { RoutingPolicy, RoutingPolicyOverride } from './types'

export interface ApiRoutingPolicy {
  sticky_ttl_sec: number
  slow_ttft_sec: number
  slow_ttft_auto: boolean
  first_frame_timeout_sec: number
}

export interface ApiRoutingPolicyOverride {
  sticky_ttl_sec?: number
  slow_ttft_sec?: number
  slow_ttft_auto?: boolean
  first_frame_timeout_sec?: number
}

export const ROUTING_POLICY_BOUNDS = {
  stickyTtlSec: { min: 30, max: 86400 },
  slowTtftSec: { min: 5, max: 600 },
  firstFrameTimeoutSec: { min: 10, max: 1800 },
} as const

export type DurationUnit = 'sec' | 'min'

export interface DurationBounds {
  readonly min: number
  readonly max: number
}

/** Unparsed or out-of-range duration text preserved in a form draft across remounts. */
export interface RawDurationDraft {
  raw: string
  unit?: DurationUnit
}

/** Valid integer seconds, or raw text/unit while the user edits an invalid custom value. */
export type DurationDraftValue = number | RawDurationDraft

/** JSON-serializable routing policy draft held inside channel forms. */
export interface RoutingPolicyDraft {
  stickyTtlSec?: DurationDraftValue
  slowTtftSec?: DurationDraftValue
  slowTtftAuto?: boolean
  firstFrameTimeoutSec?: DurationDraftValue
}

export const isRawDurationDraft = (value: unknown): value is RawDurationDraft =>
  typeof value === 'object' && value !== null && 'raw' in value && typeof value.raw === 'string'

export const parseStrictInt = (raw: string): number => {
  const trimmed = raw.trim()
  if (!/^\d+$/.test(trimmed)) return Number.NaN
  return Number.parseInt(trimmed, 10)
}

export const validDuration = (value: number, bounds: DurationBounds): boolean =>
  Number.isInteger(value) && (value === 0 || (value >= bounds.min && value <= bounds.max))

/**
 * Parses typed custom duration text into integer seconds when valid, or preserves
 * the exact raw text (and unit when minutes are enabled) as a RawDurationDraft.
 */
export const toDurationDraft = (
  raw: string,
  unit: DurationUnit,
  allowMinutes: boolean,
  bounds: DurationBounds
): DurationDraftValue => {
  const num = parseStrictInt(raw)
  if (!Number.isNaN(num)) {
    const sec = allowMinutes && unit === 'min' ? num * 60 : num
    if (validDuration(sec, bounds)) return sec
  }
  return allowMinutes ? { raw, unit } : { raw }
}

export const sameDurationDraft = (
  a: DurationDraftValue | undefined,
  b: DurationDraftValue | undefined
): boolean => {
  if (a === b) return true
  if (isRawDurationDraft(a) && isRawDurationDraft(b)) {
    return a.raw === b.raw && a.unit === b.unit
  }
  return false
}

export const STICKY_TTL_PRESETS = [
  { value: 0, label: '关闭' },
  { value: 300, label: '5 分钟（默认）', shortLabel: '5 分钟' },
  { value: 900, label: '15 分钟', shortLabel: '15 分钟' },
  { value: 1800, label: '30 分钟', shortLabel: '30 分钟' },
  { value: 3600, label: '1 小时', shortLabel: '1 小时' },
] as const

export const SLOW_TTFT_PRESETS = [
  { value: 0, label: '关闭' },
  { value: 15, label: '15 秒', shortLabel: '15 秒' },
  { value: 30, label: '30 秒', shortLabel: '30 秒' },
  { value: 60, label: '60 秒（默认）', shortLabel: '60 秒' },
  { value: 120, label: '120 秒', shortLabel: '120 秒' },
] as const

export const FIRST_FRAME_TIMEOUT_PRESETS = [
  { value: 0, label: '关闭' },
  { value: 120, label: '120 秒', shortLabel: '120 秒' },
  { value: 180, label: '180 秒', shortLabel: '180 秒' },
  { value: 300, label: '300 秒（默认）', shortLabel: '300 秒' },
  { value: 600, label: '600 秒', shortLabel: '600 秒' },
] as const

const cloneDurationDraft = (v: DurationDraftValue): DurationDraftValue =>
  typeof v === 'number' ? v : v.unit ? { raw: v.raw, unit: v.unit } : { raw: v.raw }

/** Clone an override in canonical key order, omitting undefined fields. */
export const cloneRoutingOverride = (ov?: RoutingPolicyOverride): RoutingPolicyOverride => {
  const out: RoutingPolicyOverride = {}
  if (!ov) return out
  if (ov.stickyTtlSec !== undefined) out.stickyTtlSec = ov.stickyTtlSec
  if (ov.slowTtftSec !== undefined) out.slowTtftSec = ov.slowTtftSec
  if (ov.slowTtftAuto !== undefined) out.slowTtftAuto = ov.slowTtftAuto
  if (ov.firstFrameTimeoutSec !== undefined) out.firstFrameTimeoutSec = ov.firstFrameTimeoutSec
  return out
}

/** Clone a routing policy draft in canonical key order, omitting undefined fields. */
export const cloneRoutingDraft = (draft?: RoutingPolicyDraft): RoutingPolicyDraft => {
  const out: RoutingPolicyDraft = {}
  if (!draft) return out
  if (draft.stickyTtlSec !== undefined) out.stickyTtlSec = cloneDurationDraft(draft.stickyTtlSec)
  if (draft.slowTtftSec !== undefined) out.slowTtftSec = cloneDurationDraft(draft.slowTtftSec)
  if (draft.slowTtftAuto !== undefined) out.slowTtftAuto = draft.slowTtftAuto
  if (draft.firstFrameTimeoutSec !== undefined)
    out.firstFrameTimeoutSec = cloneDurationDraft(draft.firstFrameTimeoutSec)
  return out
}

export const countRoutingOverrides = (ov?: RoutingPolicyDraft): number => {
  if (!ov) return 0
  let count = 0
  if (ov.stickyTtlSec !== undefined) count++
  if (ov.slowTtftSec !== undefined) count++
  if (ov.slowTtftAuto !== undefined) count++
  if (ov.firstFrameTimeoutSec !== undefined) count++
  return count
}

export const hasRoutingOverrides = (ov?: RoutingPolicyDraft): boolean =>
  countRoutingOverrides(ov) > 0

export const sameRoutingOverride = (
  a?: RoutingPolicyOverride,
  b?: RoutingPolicyOverride
): boolean =>
  a?.stickyTtlSec === b?.stickyTtlSec &&
  a?.slowTtftSec === b?.slowTtftSec &&
  a?.slowTtftAuto === b?.slowTtftAuto &&
  a?.firstFrameTimeoutSec === b?.firstFrameTimeoutSec

export const mergeRoutingPolicy = (
  base: RoutingPolicy,
  ov?: RoutingPolicyOverride
): RoutingPolicy => ({
  stickyTtlSec: ov?.stickyTtlSec ?? base.stickyTtlSec,
  slowTtftSec: ov?.slowTtftSec ?? base.slowTtftSec,
  slowTtftAuto: ov?.slowTtftAuto ?? base.slowTtftAuto,
  firstFrameTimeoutSec: ov?.firstFrameTimeoutSec ?? base.firstFrameTimeoutSec,
})

export const routingPolicyFromApi = (p: ApiRoutingPolicy): RoutingPolicy => ({
  stickyTtlSec: p.sticky_ttl_sec,
  slowTtftSec: p.slow_ttft_sec,
  slowTtftAuto: p.slow_ttft_auto,
  firstFrameTimeoutSec: p.first_frame_timeout_sec,
})

export const routingOverrideFromApi = (
  p?: ApiRoutingPolicyOverride
): RoutingPolicyOverride | undefined => {
  if (!p) return undefined
  const out: RoutingPolicyOverride = {}
  if (p.sticky_ttl_sec !== undefined) out.stickyTtlSec = p.sticky_ttl_sec
  if (p.slow_ttft_sec !== undefined) out.slowTtftSec = p.slow_ttft_sec
  if (p.slow_ttft_auto !== undefined) out.slowTtftAuto = p.slow_ttft_auto
  if (p.first_frame_timeout_sec !== undefined) out.firstFrameTimeoutSec = p.first_frame_timeout_sec
  return hasRoutingOverrides(out) ? out : undefined
}

export const routingOverrideToApi = (ov: RoutingPolicyOverride): ApiRoutingPolicyOverride => {
  const out: ApiRoutingPolicyOverride = {}
  if (ov.stickyTtlSec !== undefined) out.sticky_ttl_sec = ov.stickyTtlSec
  if (ov.slowTtftSec !== undefined) out.slow_ttft_sec = ov.slowTtftSec
  if (ov.slowTtftAuto !== undefined) out.slow_ttft_auto = ov.slowTtftAuto
  if (ov.firstFrameTimeoutSec !== undefined) out.first_frame_timeout_sec = ov.firstFrameTimeoutSec
  return out
}

const resolveDurationSec = (
  value: DurationDraftValue | undefined,
  bounds: DurationBounds,
  allowMinutes: boolean
): number | null => {
  if (value === undefined) return null
  if (typeof value === 'number') return validDuration(value, bounds) ? value : null
  const num = parseStrictInt(value.raw)
  if (Number.isNaN(num)) return null
  const sec = allowMinutes && value.unit === 'min' ? num * 60 : num
  return validDuration(sec, bounds) ? sec : null
}

/** Converts a routing policy draft to a clean API override, omitting invalid or unset fields. */
export const keptRoutingPolicy = (draft?: RoutingPolicyDraft): RoutingPolicyOverride => {
  const out: RoutingPolicyOverride = {}
  if (!draft) return out
  const sticky = resolveDurationSec(draft.stickyTtlSec, ROUTING_POLICY_BOUNDS.stickyTtlSec, true)
  if (sticky !== null) out.stickyTtlSec = sticky
  const slow = resolveDurationSec(draft.slowTtftSec, ROUTING_POLICY_BOUNDS.slowTtftSec, false)
  if (slow !== null) out.slowTtftSec = slow
  if (draft.slowTtftAuto !== undefined) out.slowTtftAuto = draft.slowTtftAuto
  const hard = resolveDurationSec(
    draft.firstFrameTimeoutSec,
    ROUTING_POLICY_BOUNDS.firstFrameTimeoutSec,
    false
  )
  if (hard !== null) out.firstFrameTimeoutSec = hard
  return out
}

const durationDraftProblem = (
  value: DurationDraftValue | undefined,
  label: string,
  bounds: DurationBounds,
  allowMinutes: boolean
): string => {
  if (value === undefined) return ''
  if (typeof value === 'number') {
    return validDuration(value, bounds)
      ? ''
      : `${label}需为关闭（0）或 ${bounds.min}–${bounds.max} 秒`
  }
  const num = parseStrictInt(value.raw)
  if (Number.isNaN(num)) {
    return allowMinutes ? '请输入有效的整数时长' : '请输入有效的整数秒数'
  }
  const sec = allowMinutes && value.unit === 'min' ? num * 60 : num
  if (!validDuration(sec, bounds)) {
    return `${label}需为关闭（0）或 ${bounds.min}–${bounds.max} 秒`
  }
  return ''
}

/** Validates defined fields (including unparsed raw drafts) and same-layer constraints; '' when valid. */
export const routingPolicyProblem = (policy: RoutingPolicyDraft): string => {
  const stickyProblem = durationDraftProblem(
    policy.stickyTtlSec,
    '缓存粘性窗口',
    ROUTING_POLICY_BOUNDS.stickyTtlSec,
    true
  )
  if (stickyProblem) return stickyProblem
  const slowProblem = durationDraftProblem(
    policy.slowTtftSec,
    '慢首字响应阈值',
    ROUTING_POLICY_BOUNDS.slowTtftSec,
    false
  )
  if (slowProblem) return slowProblem
  const hardProblem = durationDraftProblem(
    policy.firstFrameTimeoutSec,
    '首字超时红线',
    ROUTING_POLICY_BOUNDS.firstFrameTimeoutSec,
    false
  )
  if (hardProblem) return hardProblem
  const slow = resolveDurationSec(policy.slowTtftSec, ROUTING_POLICY_BOUNDS.slowTtftSec, false)
  const hard = resolveDurationSec(
    policy.firstFrameTimeoutSec,
    ROUTING_POLICY_BOUNDS.firstFrameTimeoutSec,
    false
  )
  if (slow !== null && slow > 0 && hard !== null && hard > 0 && hard <= slow) {
    return '首字超时红线须大于慢首字响应阈值'
  }
  return ''
}

export const formatStickySec = (sec: number): string => {
  if (sec === 0) return '关闭'
  if (sec % 3600 === 0) return `${sec / 3600} 小时`
  if (sec % 60 === 0) return `${sec / 60} 分钟`
  return `${sec} 秒`
}

export const formatTimeoutSec = (sec: number): string => (sec === 0 ? '关闭' : `${sec} 秒`)

export const summarizeRoutingPolicy = (policy: RoutingPolicy): string => {
  const slow =
    policy.slowTtftSec === 0
      ? '关闭'
      : `${formatTimeoutSec(policy.slowTtftSec)}（${policy.slowTtftAuto ? '自动切换' : '提示手动切换'}）`
  return `粘性 ${formatStickySec(policy.stickyTtlSec)} · 慢首字 ${slow} · 超时红线 ${formatTimeoutSec(policy.firstFrameTimeoutSec)}`
}

/**
 * Non-blocking cross-layer warnings when a channel overrides only one half of a
 * coupled rule against the inherited user default or global manual switch mode.
 */
export const channelRoutingWarnings = (
  ov: RoutingPolicyDraft,
  userDefaults: RoutingPolicy,
  manualChannelSwitch: boolean
): string[] => {
  const warnings: string[] = []
  const valid = keptRoutingPolicy(ov)
  const eff = mergeRoutingPolicy(userDefaults, valid)
  const bothSet = ov.slowTtftSec !== undefined && ov.firstFrameTimeoutSec !== undefined
  if (
    !bothSet &&
    eff.slowTtftSec > 0 &&
    eff.firstFrameTimeoutSec > 0 &&
    eff.slowTtftSec >= eff.firstFrameTimeoutSec
  ) {
    if (valid.slowTtftSec !== undefined) {
      warnings.push(
        `慢首字阈值（${formatTimeoutSec(eff.slowTtftSec)}）不小于继承的首字超时红线（${formatTimeoutSec(eff.firstFrameTimeoutSec)}），慢首字提示将不会生效，建议同时调大红线。`
      )
    } else if (valid.firstFrameTimeoutSec !== undefined) {
      warnings.push(
        `首字超时红线（${formatTimeoutSec(eff.firstFrameTimeoutSec)}）不大于继承的慢首字阈值（${formatTimeoutSec(eff.slowTtftSec)}），慢首字提示将不会生效，建议同时调小慢首字阈值或关闭。`
      )
    }
  }
  if (manualChannelSwitch && ov.slowTtftAuto === true && eff.slowTtftSec > 0) {
    warnings.push('全局「渠道切换」为手动模式，慢首字时仍仅提示手动切换，不会自动切换。')
  }
  return warnings
}
