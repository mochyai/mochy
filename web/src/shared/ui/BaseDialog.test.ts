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

  it('dismisses on a mobile downward drag past the threshold and stays open on a short pull', async () => {
    mockMatchMedia(true, true)
    wrapper = mount(BaseDialog, {
      props: { isOpen: true },
      slots: { default: '<div><h3>选择模型</h3></div>' },
      attachTo: document.body,
    })
    await wrapper.vm.$nextTick()

    const handle = document.body.querySelector<HTMLElement>('[data-sheet-handle]')
    expect(handle).not.toBeNull()

    // Short drag stays open.
    handle!.dispatchEvent(pointerEvent('pointerdown', 100))
    window.dispatchEvent(pointerEvent('pointermove', 120))
    window.dispatchEvent(pointerEvent('pointerup', 120))
    expect(wrapper.emitted('close')).toBeUndefined()

    // System-canceled drag past threshold snaps back without closing.
    handle!.dispatchEvent(pointerEvent('pointerdown', 100, 2))
    window.dispatchEvent(pointerEvent('pointermove', 260, 2))
    window.dispatchEvent(pointerEvent('pointercancel', 260, 2))
    expect(wrapper.emitted('close')).toBeUndefined()

    // Drag past dismiss threshold closes the sheet.
    handle!.dispatchEvent(pointerEvent('pointerdown', 100, 3))
    window.dispatchEvent(pointerEvent('pointermove', 260, 3))
    window.dispatchEvent(pointerEvent('pointerup', 260, 3))
    expect(wrapper.emitted('close')).toHaveLength(1)
  })
})
