import { effectScope } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { onViewportResize, subscribeViewportResize, useViewportWidth } from './useViewportWidth'

describe('useViewportWidth / shared viewport resize', () => {
  const resize = new Set<unknown>()

  beforeEach(() => {
    resize.clear()
    const add = window.addEventListener.bind(window)
    const remove = window.removeEventListener.bind(window)
    vi.spyOn(window, 'addEventListener').mockImplementation((type, listener, opts) => {
      if (type === 'resize') resize.add(listener)
      add(type, listener, opts)
    })
    vi.spyOn(window, 'removeEventListener').mockImplementation((type, listener, opts) => {
      if (type === 'resize') resize.delete(listener)
      remove(type, listener, opts)
    })
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('shares one window resize listener across many subscribers and detaches at zero', () => {
    const a = vi.fn()
    const b = vi.fn()
    const c = vi.fn()
    const stopA = subscribeViewportResize(a)
    const stopB = subscribeViewportResize(b)
    const stopC = subscribeViewportResize(c)

    expect(resize.size).toBe(1)

    window.dispatchEvent(new Event('resize'))
    expect(a).toHaveBeenCalledTimes(1)
    expect(b).toHaveBeenCalledTimes(1)
    expect(c).toHaveBeenCalledTimes(1)

    stopA()
    stopB()
    expect(resize.size).toBe(1)

    // Calling unsubscribe twice is a safe no-op.
    stopB()
    expect(resize.size).toBe(1)

    stopC()
    expect(resize.size).toBe(0)

    window.dispatchEvent(new Event('resize'))
    expect(a).toHaveBeenCalledTimes(1)
    expect(b).toHaveBeenCalledTimes(1)
    expect(c).toHaveBeenCalledTimes(1)
  })

  it('tracks innerWidth reactively and cleans up on scope dispose', () => {
    const scope = effectScope()
    const seen = vi.fn()
    const width = scope.run(() => {
      onViewportResize(seen)
      return useViewportWidth()
    })!

    expect(resize.size).toBe(1)
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 412 })
    window.dispatchEvent(new Event('resize'))

    expect(width.value).toBe(412)
    expect(seen).toHaveBeenCalledTimes(1)

    scope.stop()
    expect(resize.size).toBe(0)
  })
})
