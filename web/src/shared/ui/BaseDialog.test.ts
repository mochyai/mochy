import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import BaseDialog from './BaseDialog.vue'

let wrapper: VueWrapper | undefined
const originalMatchMedia = window.matchMedia

function mockMatchMedia(matchesMobile: boolean, reducedMotion = false) {
  window.matchMedia = vi.fn((query: string) => ({
    matches: query.includes('max-width')
      ? matchesMobile
      : query.includes('prefers-reduced-motion')
        ? reducedMotion
        : false,
    media: query,
    onchange: null,
    addListener: vi.fn(),
    removeListener: vi.fn(),
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    dispatchEvent: vi.fn(),
  })) as unknown as typeof window.matchMedia
}

function pointerEvent(type: string, clientY: number, pointerId = 1) {
  const evt = new Event(type, { bubbles: true, cancelable: true }) as PointerEvent
  Object.defineProperties(evt, {
    pointerId: { value: pointerId },
    pointerType: { value: 'touch' },
    button: { value: 0 },
    clientX: { value: 180 },
    clientY: { value: clientY },
  })
  return evt
}

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  document.body.innerHTML = ''
  window.matchMedia = originalMatchMedia
  vi.restoreAllMocks()
})

describe('BaseDialog', () => {
  it('links aria-labelledby to its first heading and closes on Escape or backdrop click', async () => {
    mockMatchMedia(false)
    wrapper = mount(BaseDialog, {
      props: { isOpen: true },
      slots: { default: '<div><h3>选择模型</h3><button type="button">确定</button></div>' },
      attachTo: document.body,
    })
    await wrapper.vm.$nextTick()

    const dialog = document.body.querySelector<HTMLElement>('[role="dialog"]')
    const heading = document.body.querySelector('h3')
    expect(dialog).not.toBeNull()
    expect(heading?.id).toBeTruthy()
    expect(dialog?.getAttribute('aria-labelledby')).toBe(heading?.id)

    dialog?.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    expect(wrapper.emitted('close')).toHaveLength(1)

    const backdrop = dialog?.previousElementSibling as HTMLElement | null
    backdrop?.click()
    expect(wrapper.emitted('close')).toHaveLength(2)
  })

  it('dismisses on a mobile downward drag past the threshold or fast flick and stays open on a short slow pull', async () => {
    let now = 0
    vi.spyOn(performance, 'now').mockImplementation(() => now)

    mockMatchMedia(true, true)
    wrapper = mount(BaseDialog, {
      props: { isOpen: true },
      slots: { default: '<div><h3>选择模型</h3></div>' },
      attachTo: document.body,
    })
    await wrapper.vm.$nextTick()

    const handle = document.body.querySelector<HTMLElement>('[data-sheet-handle]')
    expect(handle).not.toBeNull()

    // Short slow drag stays open: 20px over 80ms (0.25 px/ms) projects to 44.75px <= 89.6px.
    now = 1000
    handle!.dispatchEvent(pointerEvent('pointerdown', 100, 1))
    now = 1080
    window.dispatchEvent(pointerEvent('pointermove', 120, 1))
    window.dispatchEvent(pointerEvent('pointerup', 120, 1))
    expect(wrapper.emitted('close')).toBeUndefined()

    // System-canceled drag past threshold snaps back without closing.
    now = 2000
    handle!.dispatchEvent(pointerEvent('pointerdown', 100, 2))
    now = 2050
    window.dispatchEvent(pointerEvent('pointermove', 260, 2))
    window.dispatchEvent(pointerEvent('pointercancel', 260, 2))
    expect(wrapper.emitted('close')).toBeUndefined()

    // Slow drag past distance threshold closes the sheet.
    now = 3000
    handle!.dispatchEvent(pointerEvent('pointerdown', 100, 3))
    now = 3200
    window.dispatchEvent(pointerEvent('pointermove', 260, 3))
    window.dispatchEvent(pointerEvent('pointerup', 260, 3))
    expect(wrapper.emitted('close')).toHaveLength(1)

    // Reopen so dragOffset resets to 0 before verifying a short flick closes on velocity alone.
    await wrapper.setProps({ isOpen: false })
    await wrapper.setProps({ isOpen: true })
    await wrapper.vm.$nextTick()
    const reopenedHandle = document.body.querySelector<HTMLElement>('[data-sheet-handle]')
    expect(reopenedHandle).not.toBeNull()

    // Fast downward flick over a short distance closes via velocity projection:
    // 20px over 8ms (2.5 px/ms) projects to 267.5px > 89.6px.
    now = 4000
    reopenedHandle!.dispatchEvent(pointerEvent('pointerdown', 100, 4))
    now = 4008
    window.dispatchEvent(pointerEvent('pointermove', 120, 4))
    window.dispatchEvent(pointerEvent('pointerup', 120, 4))
    expect(wrapper.emitted('close')).toHaveLength(2)
  })
})
