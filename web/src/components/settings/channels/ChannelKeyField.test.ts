import { afterEach, describe, expect, it } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import ChannelKeyField from './ChannelKeyField.vue'

let wrapper: VueWrapper | undefined
afterEach(() => wrapper?.unmount())

describe('ChannelKeyField', () => {
  it('masks the key with a standard password input and new-password autocomplete', async () => {
    wrapper = mount(ChannelKeyField, {
      props: { modelValue: '', hasKey: false },
    })
    const input = wrapper.find<HTMLInputElement>('input')
    expect(input.attributes('type')).toBe('password')
    expect(input.attributes('autocomplete')).toBe('new-password')
    expect(input.attributes('autocorrect')).toBe('off')
    expect(input.attributes('autocapitalize')).toBe('off')
    expect(input.attributes('spellcheck')).toBe('false')

    const toggle = wrapper.find('button[aria-label="显示 Key"]')
    await toggle.trigger('click')
    expect(input.attributes('type')).toBe('text')
    expect(wrapper.find('button[aria-label="隐藏 Key"]').exists()).toBe(true)
  })
})
