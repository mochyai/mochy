import { describe, expect, it, vi } from 'vitest'
import { TransitionGroup } from 'vue'
import { mount } from '@vue/test-utils'
import MotionList from './MotionList.vue'

describe('MotionList', () => {
  it('cleans up inline leave positioning and pointer-events on leave-cancelled', () => {
    vi.spyOn(window, 'matchMedia').mockReturnValue({
      matches: false,
      media: '(prefers-reduced-motion: reduce)',
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    } as unknown as MediaQueryList)

    const wrapper = mount(MotionList, {
      slots: {
        default: '<div key="row-1" data-testid="row">Row 1</div>',
      },
    })

    const group = wrapper.findComponent(TransitionGroup)
    const row = wrapper.get('[data-testid="row"]').element as HTMLElement

    group.vm.$emit('before-leave', row)
    expect(row.style.position).toBe('absolute')
    expect(row.style.pointerEvents).toBe('none')

    group.vm.$emit('leave-cancelled', row)
    expect(row.style.position).toBe('')
    expect(row.style.top).toBe('')
    expect(row.style.left).toBe('')
    expect(row.style.width).toBe('')
    expect(row.style.margin).toBe('')
    expect(row.style.pointerEvents).toBe('')

    wrapper.unmount()
  })
})
