import { nextTick } from 'vue'
import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import PillToggle from './PillToggle.vue'

const options = [
  { value: 'a', label: '甲' },
  { value: 'b', label: '乙', disabled: true },
  { value: 'c', label: '丙' },
]

const radio = (w: ReturnType<typeof mount>, label: string) => {
  const found = w.findAll('[role="radio"]').find((r) => r.text() === label)
  if (!found) throw new Error(`no option ${label}`)
  return found
}

describe('PillToggle', () => {
  it('shows a disabled option in place but never chooses it', async () => {
    const w = mount(PillToggle, { props: { modelValue: 'a', options } })
    expect(w.findAll('[role="radio"]').map((r) => r.text())).toEqual(['甲', '乙', '丙'])
    expect(radio(w, '乙').attributes('disabled')).toBeDefined()
    expect(radio(w, '甲').attributes('disabled')).toBeUndefined()
    await radio(w, '乙').trigger('click')
    expect(w.emitted('update:modelValue')).toBeUndefined()
  })

  it('moves past a disabled option with the arrow keys', async () => {
    const w = mount(PillToggle, { props: { modelValue: 'a', options } })
    await w.get('[role="radiogroup"]').trigger('keydown', { key: 'ArrowRight' })
    expect(w.emitted('update:modelValue')).toEqual([['c']])
  })

  it('stays put when the only other option is disabled', async () => {
    const w = mount(PillToggle, { props: { modelValue: 'a', options: options.slice(0, 2) } })
    await w.get('[role="radiogroup"]').trigger('keydown', { key: 'ArrowRight' })
    await w.get('[role="radiogroup"]').trigger('keydown', { key: 'End' })
    expect(w.emitted('update:modelValue')).toBeUndefined()
  })

  it('never assigns the roving tab stop to a disabled option', () => {
    const w = mount(PillToggle, { props: { modelValue: 'b', options } })
    expect(radio(w, '甲').attributes('tabindex')).toBe('0')
    expect(radio(w, '乙').attributes('tabindex')).toBe('-1')
    expect(radio(w, '丙').attributes('tabindex')).toBe('-1')

    const firstDisabled = [
      { value: 'a', label: '甲', disabled: true },
      { value: 'b', label: '乙' },
      { value: 'c', label: '丙' },
    ]
    const w2 = mount(PillToggle, { props: { modelValue: 'missing', options: firstDisabled } })
    expect(radio(w2, '甲').attributes('tabindex')).toBe('-1')
    expect(radio(w2, '乙').attributes('tabindex')).toBe('0')
    expect(radio(w2, '丙').attributes('tabindex')).toBe('-1')

    const allDisabled = [
      { value: 'a', label: '甲', disabled: true },
      { value: 'b', label: '乙', disabled: true },
    ]
    const w3 = mount(PillToggle, { props: { modelValue: 'a', options: allDisabled } })
    expect(w3.findAll('[role="radio"]').map((r) => r.attributes('tabindex'))).toEqual(['-1', '-1'])
  })

  it('re-measures the active thumb when option labels change on live locale switch', async () => {
    const w = mount(PillToggle, {
      props: {
        modelValue: 'system',
        options: [
          { value: 'system', label: '跟随系统' },
          { value: 'en', label: 'English' },
        ],
      },
    })
    const btn = radio(w, '跟随系统').element as HTMLElement
    let fakeWidth = 64
    Object.defineProperty(btn, 'offsetWidth', {
      configurable: true,
      get: () => fakeWidth,
    })

    fakeWidth = 48
    await w.setProps({
      options: [
        { value: 'system', label: 'System' },
        { value: 'en', label: 'English' },
      ],
    })
    await nextTick()
    await nextTick()

    const thumb = w.get('[role="radiogroup"] > div')
    expect(thumb.attributes('style')).toContain('width: 48px')
  })
})
