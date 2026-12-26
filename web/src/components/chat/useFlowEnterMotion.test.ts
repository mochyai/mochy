import { mount } from '@vue/test-utils'
import { defineComponent } from 'vue'
import { expect, it, vi } from 'vitest'
import { useFlowEnterMotion } from './useFlowEnterMotion'

it('opens on a spring, bends toward content that grows mid-way, and restores layout on cancellation', () => {
  const media = { matches: false, addEventListener: vi.fn(), removeEventListener: vi.fn() }
  vi.spyOn(window, 'matchMedia').mockReturnValue(media as unknown as MediaQueryList)
  let resize = () => {}
  const disconnect = vi.fn()
  vi.stubGlobal(
    'ResizeObserver',
    class {
      constructor(callback: () => void) {
        resize = callback
      }
      observe() {}
      disconnect = disconnect
    }
  )
  let now = 0
  let pending: FrameRequestCallback[] = []
  vi.spyOn(performance, 'now').mockImplementation(() => now)
  vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => pending.push(cb))
  vi.stubGlobal('cancelAnimationFrame', () => {
    pending = []
  })
  const frame = () => {
    now += 1000 / 60
    const run = pending
    pending = []
    for (const cb of run) cb(now)
  }
  let motion: ReturnType<typeof useFlowEnterMotion> | undefined
  const wrapper = mount(
    defineComponent({
      setup() {
        motion = useFlowEnterMotion()
        return () => null
      },
    })
  )
  const shell = document.createElement('div')
  const inner = document.createElement('div')
  inner.style.height = '40px'
  shell.append(inner)
  document.body.append(shell)
  shell.style.width = '200px'
  shell.animate = vi.fn() as unknown as HTMLElement['animate']
  const done = vi.fn()
  const heights: number[] = []
  const paint = () => {
    frame()
    heights.push(parseFloat(shell.style.height))
  }
  try {
    motion?.beforeEnter(shell)
    expect(shell.style.height).toBe('0px')
    expect(shell.style.overflow).toBe('visible')
    motion?.enter(shell, done)
    // The first frame shows where it starts; then it opens.
    paint()
    expect(heights[0]).toBe(0)
    for (let i = 0; i < 6; i++) paint()
    expect(heights.at(-1)!).toBeGreaterThan(0)
    expect(heights.at(-1)!).toBeLessThan(40)
    // The content grows mid-way: the opening carries on toward it, no stop, no jump.
    inner.style.height = '80px'
    resize()
    paint()
    paint()
    const [a, b, c] = heights.slice(-3)
    expect(c! - b!).toBeGreaterThan(0)
    expect(Math.abs(c! - b! - (b! - a!))).toBeLessThan(b! - a!)
    // Cancelled part way: the row is back to its own layout.
    motion?.cancel(shell)
    expect(shell.style.height).toBe('')
    expect(shell.style.overflow).toBe('')
    expect(shell.style.width).toBe('200px')
    expect(done).toHaveBeenCalledOnce()
    expect(disconnect).toHaveBeenCalledOnce()
    // At rest it hands over too, without being cancelled.
    const settled = vi.fn()
    motion?.beforeEnter(shell)
    motion?.enter(shell, settled)
    for (let i = 0; i < 60; i++) frame()
    expect(settled).toHaveBeenCalledOnce()
    expect(shell.style.height).toBe('')
    // Reduced motion: no entrance at all.
    media.matches = true
    motion?.beforeEnter(shell)
    motion?.enter(shell, vi.fn())
    expect(shell.style.height).toBe('')
    expect(pending).toHaveLength(0)
  } finally {
    wrapper.unmount()
    shell.remove()
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  }
})

it.each([false, true])(
  'restores an outgoing item on completion or cancellation (cancel = %s)',
  async (cancelEarly) => {
    let motion: ReturnType<typeof useFlowEnterMotion> | undefined
    const wrapper = mount(
      defineComponent({
        setup() {
          motion = useFlowEnterMotion({ leaveInPlace: true })
          return () => null
        },
      })
    )
    const shell = document.createElement('div')
    shell.style.width = '200px'
    shell.style.opacity = '0.8'
    document.body.append(shell)
    let finish = () => {}
    const cancel = vi.fn()
    shell.animate = vi.fn(
      () =>
        ({
          finished: new Promise<void>((resolve) => {
            finish = resolve
          }),
          cancel,
        }) as unknown as Animation
    )
    const done = vi.fn()
    try {
      motion?.leave(shell, done)
      expect(done).not.toHaveBeenCalled()
      expect(shell.inert).toBe(true)
      expect(shell.style.position).toBe('absolute')
      if (cancelEarly) motion?.cancel(shell)
      else {
        finish()
        await Promise.resolve()
      }
      expect(done).toHaveBeenCalledOnce()
      expect(shell.style.position).toBe('')
      expect(shell.style.width).toBe('200px')
      expect(shell.style.opacity).toBe('0.8')
      expect(shell.dataset.flowLeaving).toBeUndefined()
      expect(shell.inert).not.toBe(true)
      motion?.cancel(shell)
      expect(done).toHaveBeenCalledOnce()
    } finally {
      wrapper.unmount()
      shell.remove()
    }
  }
)

it('removes an outgoing item immediately with reduced motion', () => {
  vi.spyOn(window, 'matchMedia').mockReturnValue({
    matches: true,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  } as unknown as MediaQueryList)
  let motion: ReturnType<typeof useFlowEnterMotion> | undefined
  const wrapper = mount(
    defineComponent({
      setup() {
        motion = useFlowEnterMotion()
        return () => null
      },
    })
  )
  const el = document.createElement('div')
  el.animate = vi.fn()
  const done = vi.fn()
  motion?.leave(el, done)
  expect(done).toHaveBeenCalledOnce()
  expect(el.animate).not.toHaveBeenCalled()
  expect(el.style.height).toBe('')
  wrapper.unmount()
})

it.each([
  [{}, 'visible'],
  [{ clip: true }, 'clip'],
] as const)('opens a row with overflow %o → %s, then restores it', (options, overflow) => {
  vi.spyOn(window, 'matchMedia').mockReturnValue({
    matches: false,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  } as unknown as MediaQueryList)
  let motion: ReturnType<typeof useFlowEnterMotion> | undefined
  const wrapper = mount(
    defineComponent({
      setup() {
        motion = useFlowEnterMotion(options)
        return () => null
      },
    })
  )
  const shell = document.createElement('div')
  shell.append(document.createElement('div'))
  shell.animate = vi.fn(
    () => ({ finished: new Promise(() => {}), cancel: vi.fn() }) as unknown as Animation
  )
  try {
    motion?.beforeEnter(shell)
    expect(shell.style.overflow).toBe(overflow)
    motion?.enter(shell, vi.fn())
    expect(shell.style.overflow).toBe(overflow)
    motion?.cancel(shell)
    expect(shell.style.overflow).toBe('')
  } finally {
    wrapper.unmount()
    vi.restoreAllMocks()
  }
})

it('past the entrance window, content still growing joins the row at once and the row rests at its own height', () => {
  const media = { matches: false, addEventListener: vi.fn(), removeEventListener: vi.fn() }
  vi.spyOn(window, 'matchMedia').mockReturnValue(media as unknown as MediaQueryList)
  let resize = () => {}
  vi.stubGlobal(
    'ResizeObserver',
    class {
      constructor(callback: () => void) {
        resize = callback
      }
      observe() {}
      disconnect() {}
    }
  )
  let now = 0
  let pending: FrameRequestCallback[] = []
  vi.spyOn(performance, 'now').mockImplementation(() => now)
  vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => pending.push(cb))
  vi.stubGlobal('cancelAnimationFrame', () => {
    pending = []
  })
  const frame = () => {
    now += 1000 / 60
    const run = pending
    pending = []
    for (const cb of run) cb(now)
  }
  let motion: ReturnType<typeof useFlowEnterMotion> | undefined
  const wrapper = mount(
    defineComponent({
      setup() {
        motion = useFlowEnterMotion()
        return () => null
      },
    })
  )
  const row = document.createElement('div')
  const inner = document.createElement('div')
  inner.style.height = '40px'
  row.append(inner)
  document.body.append(row)
  row.animate = vi.fn() as unknown as HTMLElement['animate']
  const done = vi.fn()
  try {
    motion?.beforeEnter(row)
    motion?.enter(row, done)
    // A slow opening: the content keeps growing until past the window.
    while (now < 300) frame()
    inner.style.height = '400px'
    resize()
    while (now < 650) frame()
    const before = parseFloat(row.style.height)
    // Past the window: 20px more content shows in the same frame, no jump to auto.
    inner.style.height = '420px'
    resize()
    expect(parseFloat(row.style.height) - before).toBeCloseTo(20, 6)
    expect(done).not.toHaveBeenCalled()
    for (let i = 0; i < 60; i++) frame()
    expect(done).toHaveBeenCalledOnce()
    expect(row.style.height).toBe('')
  } finally {
    wrapper.unmount()
    row.remove()
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  }
})

it('clips a picture below while its row opens, leaving its sides, and marks the row as opening', () => {
  vi.spyOn(window, 'matchMedia').mockReturnValue({
    matches: false,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  } as unknown as MediaQueryList)
  let motion: ReturnType<typeof useFlowEnterMotion> | undefined
  const wrapper = mount(
    defineComponent({
      setup() {
        motion = useFlowEnterMotion()
        return () => null
      },
    })
  )
  const shell = document.createElement('div')
  const card = document.createElement('div')
  const pictures = document.createElement('div')
  pictures.dataset.flowClip = 'y'
  card.append(pictures)
  shell.append(card)
  shell.animate = vi.fn(
    () => ({ finished: new Promise(() => {}), cancel: vi.fn() }) as unknown as Animation
  )
  try {
    motion?.beforeEnter(shell)
    expect(shell.style.overflow).not.toBe('clip')
    expect(shell.style.overflowX).not.toBe('clip')
    expect(shell.style.overflowY).toBe('clip')
    expect(shell.dataset.flowEntering).toBe('true')
    motion?.enter(shell, vi.fn())
    expect(shell.style.overflowY).toBe('clip')
    expect(shell.dataset.flowEntering).toBe('true')
    motion?.cancel(shell)
    expect(shell.style.overflowY).toBe('')
    expect(shell.dataset.flowEntering).toBeUndefined()
  } finally {
    wrapper.unmount()
    vi.restoreAllMocks()
  }
})
