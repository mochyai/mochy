import { afterEach, describe, expect, it, vi } from 'vitest'
import { focusFirstMenuItem, handleMenuKeydown } from './menuKeyboard'

afterEach(() => {
  document.body.innerHTML = ''
})

function buildMenu() {
  const menu = document.createElement('div')
  menu.setAttribute('role', 'menu')
  const a = document.createElement('button')
  a.setAttribute('role', 'menuitem')
  a.textContent = 'First'
  const disabled = document.createElement('button')
  disabled.setAttribute('role', 'menuitem')
  disabled.disabled = true
  disabled.textContent = 'Disabled'
  const b = document.createElement('button')
  b.setAttribute('role', 'menuitem')
  b.textContent = 'Second'
  const c = document.createElement('button')
  c.setAttribute('role', 'menuitem')
  c.textContent = 'Third'
  menu.append(a, disabled, b, c)
  document.body.append(menu)
  return { menu, a, b, c }
}

function dispatchKey(menu: HTMLElement, key: string, extra: KeyboardEventInit = {}) {
  const onClose = vi.fn()
  const restoreFocus = vi.fn()
  const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true, ...extra })
  const stopPropagation = vi.spyOn(event, 'stopPropagation')
  Object.defineProperty(event, 'currentTarget', { value: menu })
  handleMenuKeydown(event, onClose, restoreFocus)
  return { event, onClose, restoreFocus, stopPropagation }
}

describe('menuKeyboard', () => {
  it('focuses the first enabled menuitem and moves focus across ArrowDown, ArrowUp, Home, and End', () => {
    const { menu, a, b, c } = buildMenu()
    focusFirstMenuItem(menu)
    expect(document.activeElement).toBe(a)

    dispatchKey(menu, 'ArrowDown')
    expect(document.activeElement).toBe(b)

    dispatchKey(menu, 'End')
    expect(document.activeElement).toBe(c)

    dispatchKey(menu, 'ArrowDown')
    expect(document.activeElement).toBe(a)

    dispatchKey(menu, 'ArrowUp')
    expect(document.activeElement).toBe(c)

    dispatchKey(menu, 'Home')
    expect(document.activeElement).toBe(a)
  })

  it('closes and restores focus on Escape while stopping propagation', () => {
    const { menu } = buildMenu()
    const { event, onClose, restoreFocus, stopPropagation } = dispatchKey(menu, 'Escape')
    expect(event.defaultPrevented).toBe(true)
    expect(stopPropagation).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(restoreFocus).toHaveBeenCalledTimes(1)
  })

  it('closes on Tab without preventing default tab navigation', () => {
    const { menu } = buildMenu()
    const { event, onClose, restoreFocus } = dispatchKey(menu, 'Tab')
    expect(event.defaultPrevented).toBe(false)
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(restoreFocus).not.toHaveBeenCalled()
  })

  it('ignores keys during IME composition', () => {
    const { menu } = buildMenu()
    const { event, onClose } = dispatchKey(menu, 'Escape', { isComposing: true })
    expect(event.defaultPrevented).toBe(false)
    expect(onClose).not.toHaveBeenCalled()
  })
})
