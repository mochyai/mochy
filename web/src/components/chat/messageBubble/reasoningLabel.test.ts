import { afterEach, describe, expect, it } from 'vitest'
import { setLocalePreference } from '@/shared/i18n'
import { reasoningLabel } from './reasoningLabel'

// Requirement: a finished thought is named by how long it took ("思考 x 秒"); a
// thought with no recorded time (older messages) keeps "思考过程".
describe('reasoningLabel', () => {
  it.each([
    [undefined, '思考过程'],
    [0, '思考过程'],
    [-5, '思考过程'],
    [120, '思考 1 秒'],
    [1499, '思考 1 秒'],
    [1500, '思考 2 秒'],
    [42_000, '思考 42 秒'],
    [59_400, '思考 59 秒'],
    [59_600, '思考 1 分 0 秒'],
    [60_000, '思考 1 分 0 秒'],
    [83_000, '思考 1 分 23 秒'],
    [600_000, '思考 10 分 0 秒'],
  ])('%s ms → %s', (ms, want) => {
    expect(reasoningLabel(ms)).toBe(want)
  })

  describe('English locale', () => {
    afterEach(() => {
      setLocalePreference('zh-CN')
    })

    it.each([
      [undefined, 'Reasoning'],
      [120, 'Thought for 1s'],
      [83_000, 'Thought for 1m 23s'],
    ])('%s ms → %s', (ms, want) => {
      setLocalePreference('en')
      expect(reasoningLabel(ms)).toBe(want)
    })
  })
})
