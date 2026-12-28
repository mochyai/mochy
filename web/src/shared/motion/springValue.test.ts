import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { springValue } from './springValue'

// Frames by hand: requestAnimationFrame queues, frame() runs them at `now`.
let now = 0
let queue: FrameRequestCallback[] = []
beforeEach(() => {
  now = 0
  queue = []
  vi.spyOn(performance, 'now').mockImplementation(() => now)
  vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => queue.push(cb))
  vi.stubGlobal('cancelAnimationFrame', () => (queue = []))
})
afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})
const frame = (ms = 1000 / 60) => {
  now += ms
  const run = queue
  queue = []
  for (const cb of run) cb(now)
}
const track = () => {
  const values: number[] = []
  return { values, write: (v: number) => values.push(v) }
}

describe('springValue', () => {
  it('from rest starts on screen at its start and eases in', () => {
    const { values, write } = track()
    const s = springValue(write, { motion: 'layout', from: 0 })
    s.to(100)
    frame()
    frame()
    expect(values[0]).toBe(0)
    expect(values[1]).toBeGreaterThan(0)
    expect(values[1]).toBeLessThan(100 / 6)
  })

  it('carries a handed-over speed from its first frame', () => {
    const { values, write } = track()
    const s = springValue(write, { motion: 'layout' })
    // A finger leaving at -1.5px/ms, 116px short of the target.
    s.to(-216, { from: -100, velocity: -1.5 })
    frame()
    // About one frame at the finger's speed, a little slowed by the spring.
    expect(values[0]! - -100).toBeLessThan(-15)
    expect(values[0]! - -100).toBeGreaterThan(-25)
  })

  it('a critically damped spring never passes its target, however fast it is handed', () => {
    const { values, write } = track()
    const s = springValue(write, { motion: 'layout' })
    s.to(-216, { from: -200, velocity: -3 })
    for (let i = 0; i < 60; i++) frame()
    expect(Math.min(...values)).toBeGreaterThanOrEqual(-216)
    expect(values.at(-1)).toBe(-216)
  })

  it('a new target mid-flight keeps position and speed', () => {
    const { values, write } = track()
    const s = springValue(write, { motion: 'layout', from: 0 })
    s.to(100)
    for (let i = 0; i < 6; i++) frame()
    const before = s.state()
    s.to(0)
    expect(s.state().at).toBeCloseTo(before.at, 6)
    expect(s.state().speed).toBeCloseTo(before.speed, 6)
    frame()
    // Still moving forward on the next frame: it decelerates before turning back.
    expect(values.at(-1)!).toBeGreaterThan(before.at)
  })

  it('stop keeps where it is and reports rest', () => {
    const { values, write } = track()
    const s = springValue(write, { motion: 'layout', from: 0 })
    s.to(100)
    for (let i = 0; i < 4; i++) frame()
    s.stop()
    expect(s.running).toBe(false)
    expect(s.state()).toEqual({ at: values.at(-1), speed: 0 })
  })

  it('a target within a quarter pixel lands at once and calls onRest', () => {
    const onRest = vi.fn()
    const { values, write } = track()
    const s = springValue(write, { motion: 'layout', from: 10, onRest })
    s.to(10.1)
    expect(values).toEqual([10.1])
    expect(onRest).toHaveBeenCalledOnce()
    expect(s.running).toBe(false)
  })

  it('reaches its target, writes it exactly and calls onRest once', () => {
    const onRest = vi.fn()
    const { values, write } = track()
    const s = springValue(write, { motion: 'layout', from: 0, onRest })
    s.to(300)
    for (let i = 0; i < 60; i++) frame()
    expect(values.at(-1)).toBe(300)
    expect(onRest).toHaveBeenCalledOnce()
  })

  it('honors prefers-reduced-motion by jumping directly to target and firing onRest', () => {
    vi.spyOn(window, 'matchMedia').mockReturnValue({
      matches: true,
      media: '(prefers-reduced-motion: reduce)',
    } as MediaQueryList)
    const onRest = vi.fn()
    const { values, write } = track()
    const s = springValue(write, { motion: 'layout', from: 0, onRest })
    s.to(300)
    expect(values).toEqual([300])
    expect(onRest).toHaveBeenCalledOnce()
    expect(s.running).toBe(false)
    expect(queue).toHaveLength(0)
  })
})
