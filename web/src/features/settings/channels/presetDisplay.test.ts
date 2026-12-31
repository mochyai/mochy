import { afterEach, describe, expect, it } from 'vitest'
import { setLocalePreference } from '@/shared/i18n'
import { localizePresetKeyHint, presetDisplayName } from './presetDisplay'

describe('presetDisplay', () => {
  afterEach(() => {
    setLocalePreference('zh-CN')
  })

  it('localizes known Chinese preset names in English and keeps international names untouched', () => {
    setLocalePreference('en')
    expect(presetDisplayName({ id: 'siliconflow-cn', name: '硅基流动' })).toBe('SiliconFlow')
    expect(presetDisplayName({ id: 'zhipuai', name: '智谱' })).toBe('Zhipu AI')
    expect(presetDisplayName({ id: 'alibaba-cn', name: '阿里云百炼' })).toBe(
      'Alibaba Cloud Bailian'
    )
    expect(presetDisplayName({ id: 'minimax-cn', name: 'MiniMax' })).toBe('MiniMax')
    expect(presetDisplayName({ id: 'openrouter', name: 'OpenRouter' })).toBe('OpenRouter')
  })

  it('keeps Chinese preset names in zh-CN', () => {
    setLocalePreference('zh-CN')
    expect(presetDisplayName({ id: 'siliconflow-cn', name: '硅基流动' })).toBe('硅基流动')
    expect(presetDisplayName({ id: 'zhipuai', name: '智谱' })).toBe('智谱')
    expect(presetDisplayName({ id: 'alibaba-cn', name: '阿里云百炼' })).toBe('阿里云百炼')
  })

  it('localizes known Coding Plan and M Plan key hints in English', () => {
    setLocalePreference('en')
    expect(
      localizePresetKeyHint('alibaba-cn', {
        prefix: 'sk-sp-',
        text: '这是百炼 Coding Plan 的 Key。',
      })
    ).toContain('Bailian Coding Plan')
    expect(
      localizePresetKeyHint('minimax-cn', {
        prefix: 'sk-cp-',
        text: '这是 M Plan 订阅 Key，用量计入套餐额度。',
      })
    ).toContain('M Plan subscription key')
    expect(localizePresetKeyHint('unknown', { prefix: 'sk-', text: 'raw hint' })).toBe('raw hint')
  })
})
