import { describe, expect, it } from 'vitest'
import { DEFAULT_ROUTING_POLICY } from './types'
import {
  channelRoutingWarnings,
  cloneRoutingDraft,
  cloneRoutingOverride,
  countRoutingOverrides,
  formatStickySec,
  formatTimeoutSec,
  hasRoutingOverrides,
  keptRoutingPolicy,
  mergeRoutingPolicy,
  ROUTING_POLICY_BOUNDS,
  routingOverrideFromApi,
  routingOverrideToApi,
  routingPolicyProblem,
  sameDurationDraft,
  sameRoutingOverride,
  summarizeRoutingPolicy,
  toDurationDraft,
} from './routingPolicy'

describe('routingPolicy helpers', () => {
  it('clones overrides in canonical key order and omits undefined values', () => {
    const a = cloneRoutingOverride({
      firstFrameTimeoutSec: 180,
      stickyTtlSec: 900,
      slowTtftSec: undefined,
    })
    const b = cloneRoutingOverride({
      stickyTtlSec: 900,
      firstFrameTimeoutSec: 180,
    })
    expect(JSON.stringify(a)).toBe(JSON.stringify(b))
    expect(Object.keys(a)).toEqual(['stickyTtlSec', 'firstFrameTimeoutSec'])
    expect(countRoutingOverrides(a)).toBe(2)
    expect(hasRoutingOverrides(a)).toBe(true)
    expect(hasRoutingOverrides({})).toBe(false)
    expect(sameRoutingOverride(a, b)).toBe(true)
    expect(sameRoutingOverride({}, undefined)).toBe(true)
  })

  it('maps between camelCase overrides and snake_case API payloads', () => {
    expect(routingOverrideFromApi(undefined)).toBeUndefined()
    expect(routingOverrideFromApi({})).toBeUndefined()
    expect(routingOverrideFromApi({ sticky_ttl_sec: 0, slow_ttft_auto: true })).toEqual({
      stickyTtlSec: 0,
      slowTtftAuto: true,
    })
    expect(routingOverrideToApi({})).toEqual({})
    expect(routingOverrideToApi({ slowTtftSec: 30, firstFrameTimeoutSec: 180 })).toEqual({
      slow_ttft_sec: 30,
      first_frame_timeout_sec: 180,
    })
  })

  it('merges overrides over user defaults while keeping explicit zeros', () => {
    expect(
      mergeRoutingPolicy(DEFAULT_ROUTING_POLICY, {
        stickyTtlSec: 0,
        slowTtftAuto: true,
      })
    ).toEqual({
      stickyTtlSec: 0,
      slowTtftSec: 60,
      slowTtftAuto: true,
      firstFrameTimeoutSec: 300,
    })
  })

  it('validates individual duration bounds and same-layer cross-field constraint', () => {
    expect(routingPolicyProblem({})).toBe('')
    expect(routingPolicyProblem(DEFAULT_ROUTING_POLICY)).toBe('')
    expect(routingPolicyProblem({ stickyTtlSec: 0, slowTtftSec: 0, firstFrameTimeoutSec: 0 })).toBe(
      ''
    )

    expect(routingPolicyProblem({ stickyTtlSec: 29 })).toMatch('缓存粘性窗口')
    expect(routingPolicyProblem({ stickyTtlSec: 86401 })).toMatch('缓存粘性窗口')
    expect(routingPolicyProblem({ stickyTtlSec: 30 })).toBe('')
    expect(routingPolicyProblem({ stickyTtlSec: 86400 })).toBe('')

    expect(routingPolicyProblem({ slowTtftSec: 4 })).toMatch('慢首字响应阈值')
    expect(routingPolicyProblem({ slowTtftSec: 601 })).toMatch('慢首字响应阈值')
    expect(routingPolicyProblem({ slowTtftSec: 5 })).toBe('')
    expect(routingPolicyProblem({ slowTtftSec: 600 })).toBe('')

    expect(routingPolicyProblem({ firstFrameTimeoutSec: 9 })).toMatch('首字超时红线')
    expect(routingPolicyProblem({ firstFrameTimeoutSec: 1801 })).toMatch('首字超时红线')
    expect(routingPolicyProblem({ firstFrameTimeoutSec: 10 })).toBe('')
    expect(routingPolicyProblem({ firstFrameTimeoutSec: 1800 })).toBe('')

    expect(routingPolicyProblem({ slowTtftSec: 120, firstFrameTimeoutSec: 120 })).toBe(
      '首字超时红线须大于慢首字响应阈值'
    )
    expect(routingPolicyProblem({ slowTtftSec: 150, firstFrameTimeoutSec: 120 })).toBe(
      '首字超时红线须大于慢首字响应阈值'
    )
    // Either side set to 0 (disabled) has no cross-field conflict.
    expect(routingPolicyProblem({ slowTtftSec: 150, firstFrameTimeoutSec: 0 })).toBe('')
    expect(routingPolicyProblem({ slowTtftSec: 0, firstFrameTimeoutSec: 10 })).toBe('')
  })

  it('produces cross-layer warnings against inherited defaults and global manual switch', () => {
    expect(channelRoutingWarnings({}, DEFAULT_ROUTING_POLICY, false)).toEqual([])

    const slowVsInheritedHard = channelRoutingWarnings(
      { slowTtftSec: 300 },
      DEFAULT_ROUTING_POLICY,
      false
    )
    expect(slowVsInheritedHard).toHaveLength(1)
    expect(slowVsInheritedHard[0]).toContain('建议同时调大红线')

    const hardVsInheritedSlow = channelRoutingWarnings(
      { firstFrameTimeoutSec: 60 },
      DEFAULT_ROUTING_POLICY,
      false
    )
    expect(hardVsInheritedSlow).toHaveLength(1)
    expect(hardVsInheritedSlow[0]).toContain('建议同时调小慢首字阈值')

    // Same-layer conflict is a blocking validation error, not duplicated as a warning.
    expect(
      channelRoutingWarnings(
        { slowTtftSec: 120, firstFrameTimeoutSec: 60 },
        DEFAULT_ROUTING_POLICY,
        false
      )
    ).toEqual([])

    const manualAuto = channelRoutingWarnings({ slowTtftAuto: true }, DEFAULT_ROUTING_POLICY, true)
    expect(manualAuto).toHaveLength(1)
    expect(manualAuto[0]).toContain('全局「渠道切换」为手动模式')

    // Invalid raw drafts do not emit bogus cross-layer warnings against inherited defaults.
    expect(
      channelRoutingWarnings({ slowTtftSec: { raw: '3' } }, DEFAULT_ROUTING_POLICY, false)
    ).toEqual([])
    expect(
      channelRoutingWarnings(
        { slowTtftSec: { raw: '' }, firstFrameTimeoutSec: 20 },
        DEFAULT_ROUTING_POLICY,
        false
      )
    ).toEqual([])
  })

  it('parses, clones, validates, and extracts raw duration drafts cleanly', () => {
    expect(toDurationDraft('45', 'sec', true, ROUTING_POLICY_BOUNDS.stickyTtlSec)).toBe(45)
    expect(toDurationDraft('5', 'min', true, ROUTING_POLICY_BOUNDS.stickyTtlSec)).toBe(300)
    expect(toDurationDraft('0', 'sec', true, ROUTING_POLICY_BOUNDS.stickyTtlSec)).toBe(0)
    expect(toDurationDraft('15', 'sec', true, ROUTING_POLICY_BOUNDS.stickyTtlSec)).toEqual({
      raw: '15',
      unit: 'sec',
    })
    expect(toDurationDraft('9999', 'min', true, ROUTING_POLICY_BOUNDS.stickyTtlSec)).toEqual({
      raw: '9999',
      unit: 'min',
    })
    expect(toDurationDraft('12.5', 'sec', false, ROUTING_POLICY_BOUNDS.slowTtftSec)).toEqual({
      raw: '12.5',
    })

    expect(sameDurationDraft(300, 300)).toBe(true)
    expect(sameDurationDraft({ raw: '9999', unit: 'min' }, { raw: '9999', unit: 'min' })).toBe(true)
    expect(sameDurationDraft({ raw: '9999', unit: 'min' }, { raw: '9999', unit: 'sec' })).toBe(
      false
    )
    expect(sameDurationDraft({ raw: '15', unit: 'sec' }, 15)).toBe(false)

    const draft = cloneRoutingDraft({
      firstFrameTimeoutSec: 0,
      stickyTtlSec: { raw: '9999', unit: 'min' },
      slowTtftAuto: true,
    })
    expect(Object.keys(draft)).toEqual(['stickyTtlSec', 'slowTtftAuto', 'firstFrameTimeoutSec'])
    expect(countRoutingOverrides(draft)).toBe(3)
    expect(keptRoutingPolicy(draft)).toEqual({ slowTtftAuto: true, firstFrameTimeoutSec: 0 })

    expect(routingPolicyProblem({ stickyTtlSec: { raw: '', unit: 'sec' } })).toBe(
      '请输入有效的整数时长'
    )
    expect(routingPolicyProblem({ stickyTtlSec: { raw: '12.5', unit: 'min' } })).toBe(
      '请输入有效的整数时长'
    )
    expect(routingPolicyProblem({ stickyTtlSec: { raw: '9999', unit: 'min' } })).toMatch(
      '缓存粘性窗口'
    )
    expect(routingPolicyProblem({ slowTtftSec: { raw: '' } })).toBe('请输入有效的整数秒数')
    expect(routingPolicyProblem({ slowTtftSec: { raw: '3' } })).toMatch('慢首字响应阈值')
    expect(routingPolicyProblem({ firstFrameTimeoutSec: { raw: '5' } })).toMatch('首字超时红线')
  })

  it('formats durations and summarizes routing policy clearly', () => {
    expect(formatStickySec(0)).toBe('关闭')
    expect(formatStickySec(45)).toBe('45 秒')
    expect(formatStickySec(300)).toBe('5 分钟')
    expect(formatStickySec(3600)).toBe('1 小时')
    expect(formatTimeoutSec(0)).toBe('关闭')
    expect(formatTimeoutSec(120)).toBe('120 秒')
    expect(summarizeRoutingPolicy(DEFAULT_ROUTING_POLICY)).toBe(
      '粘性 5 分钟 · 慢首字 60 秒（提示手动切换） · 超时红线 300 秒'
    )
  })
})
