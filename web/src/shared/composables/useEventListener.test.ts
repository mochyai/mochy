import { describe, expect, it, vi } from 'vitest'
import { defineComponent, nextTick, ref } from 'vue'
import { mount } from '@vue/test-utils'
import { useEventListener } from './useEventListener'

function mountSetup(setup: () => void) {
  return mount(
    defineComponent({
      setup() {
        setup()
        return () => null
      },
    })
  )
}

describe('useEventListener', () => {
  it('rebinds across multiple reactive target switches without stopping the watcher', async () => {
    const first = document.createElement('button')
    const second = document.createElement('button')
    const third = document.createElement('button')
    const target = ref<HTMLElement | null>(null)
    const calls: EventTarget[] = []

    const wrapper = mountSetup(() => {
      useEventListener(target, 'click', (event) => {
        if (event.currentTarget) calls.push(event.currentTarget)
      })
    })

    target.value = first
    await nextTick()
    first.dispatchEvent(new Event('click'))
    expect(calls).toEqual([first])

    target.value = second
    await nextTick()
    first.dispatchEvent(new Event('click'))
    second.dispatchEvent(new Event('click'))
    expect(calls).toEqual([first, second])

    target.value = null
    await nextTick()
    second.dispatchEvent(new Event('click'))
    expect(calls).toEqual([first, second])

    target.value = third
    await nextTick()
    third.dispatchEvent(new Event('click'))
    expect(calls).toEqual([first, second, third])

    wrapper.unmount()
    third.dispatchEvent(new Event('click'))
    expect(calls).toEqual([first, second, third])
  })

  it('unbinds and stops watching further target changes when stop() is called', async () => {
    const first = document.createElement('button')
    const second = document.createElement('button')
    const target = ref<HTMLElement | null>(first)
    const handler = vi.fn()
    let stopHandle: (() => void) | undefined

    const wrapper = mountSetup(() => {
      const { stop } = useEventListener(target, 'click', handler)
      stopHandle = stop
    })

    first.dispatchEvent(new Event('click'))
    expect(handler).toHaveBeenCalledTimes(1)

    stopHandle?.()
    first.dispatchEvent(new Event('click'))
    expect(handler).toHaveBeenCalledTimes(1)

    target.value = second
    await nextTick()
    second.dispatchEvent(new Event('click'))
    expect(handler).toHaveBeenCalledTimes(1)

    wrapper.unmount()
  })

  it('binds plain targets and getter targets on mount and cleans up on unmount', () => {
    const plain = document.createElement('div')
    const getterTarget = document.createElement('div')
    const plainHandler = vi.fn()
    const getterHandler = vi.fn()

    const wrapper = mountSetup(() => {
      useEventListener(plain, 'custom', plainHandler)
      useEventListener(() => getterTarget, 'custom', getterHandler)
    })

    plain.dispatchEvent(new Event('custom'))
    getterTarget.dispatchEvent(new Event('custom'))
    expect(plainHandler).toHaveBeenCalledTimes(1)
    expect(getterHandler).toHaveBeenCalledTimes(1)

    wrapper.unmount()
    plain.dispatchEvent(new Event('custom'))
    getterTarget.dispatchEvent(new Event('custom'))
    expect(plainHandler).toHaveBeenCalledTimes(1)
    expect(getterHandler).toHaveBeenCalledTimes(1)
  })
})
