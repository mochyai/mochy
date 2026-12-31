import { afterEach, describe, expect, it } from 'vitest'
import type { AskUserPrompt } from '@/features/chat/types'
import { setLocalePreference } from '@/shared/i18n'
import { localizeApprovalPrompt } from './localizeApprovalPrompt'

const sampleMountPrompt: AskUserPrompt = {
  kind: 'mount',
  header: '使用电脑',
  question: '是否允许本会话使用你的电脑「MacBook Pro（dev-mbp）」？',
  detail:
    '允许后，Agent 可以在这台电脑上以你的身份运行命令、读写文件，直到你在面板里卸载它；已挂载的「Workstation」也会保留。拒绝后，本会话仍使用「Workstation」。',
  default: '拒绝',
  options: [
    {
      label: '允许',
      description:
        'Agent 可以在这台电脑上以你的身份运行命令、读写文件，直到你在面板里卸载它；已挂载的「Workstation」也会保留',
    },
    { label: '拒绝', description: '本会话仍使用「Workstation」' },
  ],
}

describe('localizeApprovalPrompt', () => {
  afterEach(() => {
    setLocalePreference('zh-CN')
  })

  it('preserves Chinese copy and wire values in zh-CN', () => {
    setLocalePreference('zh-CN')
    const out = localizeApprovalPrompt(sampleMountPrompt)
    expect(out.header).toBe('使用电脑')
    expect(out.options.map((o) => o.displayLabel)).toEqual(['允许', '拒绝'])
    expect(out.options.map((o) => o.value)).toEqual(['允许', '拒绝'])
  })

  it('localizes mountPrompt in en while preserving wire values', () => {
    setLocalePreference('en')
    const out = localizeApprovalPrompt(sampleMountPrompt)
    expect(out.header).toBe('Use Computer')
    expect(out.question).toBe(
      'Allow this conversation to use your computer "MacBook Pro (dev-mbp)"?'
    )
    expect(out.defaultValue).toBe('拒绝')
    expect(out.options[0]).toMatchObject({
      value: '允许',
      displayLabel: 'Allow',
    })
    expect(out.options[0]?.description).toContain('Workstation')
    expect(out.options[1]).toMatchObject({
      value: '拒绝',
      displayLabel: 'Deny',
      description: 'This conversation will continue using "Workstation"',
    })
    expect(out.detail).toContain('If allowed:')
    expect(out.detail).toContain('If denied:')
  })

  it('passes non-mount prompts through unchanged', () => {
    setLocalePreference('en')
    const custom: AskUserPrompt = {
      kind: 'custom',
      header: 'Deploy',
      question: 'Ship to production?',
      detail: '',
      default: 'No',
      options: [
        { label: 'Yes', description: 'Deploy now' },
        { label: 'No', description: 'Cancel' },
      ],
    }
    const out = localizeApprovalPrompt(custom)
    expect(out.header).toBe('Deploy')
    expect(out.question).toBe('Ship to production?')
    expect(out.options.map((o) => [o.value, o.displayLabel])).toEqual([
      ['Yes', 'Yes'],
      ['No', 'No'],
    ])
  })
})
