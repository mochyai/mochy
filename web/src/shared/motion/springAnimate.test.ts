import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { springDriver, writeLengths, type Lengths } from './springAnimate'
import { LAYOUT_REACH, MOTION, SPRINGS, layoutDuration, layoutSpring } from './tokens'

// Frames by hand: each `frame()` runs the pending callbacks at the next 60Hz tick.
let now = 0
let pending: Array<(t: number) => void> = []
const frame = (ms = 1000 / 60) => {
  now += ms
  const run = pending
  pending = []
  for (const cb of run) cb(now)
}
const frames = (n: number) => {
  for (let i = 0; i < n; i++) frame()
}
beforeEach(() => {
  now = 0
  pending = []
  vi.spyOn(performance, 'now').mockImplementation(() => now)
  vi.stubGlobal('requestAnimationFrame', (cb: (t: number) => void) => pending.push(cb))
  vi.stubGlobal('cancelAnimationFrame', () => {
    pending = []
  })
})
afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

const record = () => {
  const writes: Lengths[] = []
  return { writes, write: (v: Lengths) => writes.push({ ...v }) }
}

describe('springDriver: lengths on a spring, frame by frame', () => {
  it('from rest, the first frame shows the start; then it moves and settles on the target', () => {
    const { writes, write } = record()
    const onRest = vi.fn()
    const driver = springDriver(write, { motion: 'layout', from: { height: 0 }, onRest })
    driver.to({ height: 100 })
    frame()
    expect(writes[0]!.height).toBe(0)
    frames(3)
    expect(writes.at(-1)!.height).toBeGreaterThan(0)
    expect(writes.at(-1)!.height).toBeLessThan(60)
    frames(60)
    expect(writes.at(-1)!.height).toBe(100)
    expect(onRest).toHaveBeenCalledOnce()
    expect(driver.running).toBe(false)
  })

  it('a new target mid-flight carries on from where it is, at the same speed', () => {
    const { writes, write } = record()
    const driver = springDriver(write, { motion: 'layout', from: { height: 0 } })
    driver.to({ height: 100 })
    frames(8)
    const before = driver.state()
    driver.to({ height: 160 })
    // Same place, same speed at the moment of the change.
    const after = driver.state()
    expect(after.at.height).toBeCloseTo(before.at.height!, 6)
    expect(after.speed.height).toBeCloseTo(before.speed.height!, 6)
    // And the next frames keep the frame-to-frame step continuous: no stop, no jump.
    frame()
    frame()
    const [a, b, c] = writes.slice(-3).map((w) => w.height!)
    const stepIn = b! - a!
    const stepOut = c! - b!
    expect(Math.abs(stepOut - stepIn) / stepIn).toBeLessThan(0.35)
    frames(60)
    expect(writes.at(-1)!.height).toBe(160)
  })

  it('a change between frames continues from the last painted frame, not from a later now', () => {
    const { writes, write } = record()
    const driver = springDriver(write, { motion: 'layout', from: { height: 0 } })
    driver.to({ height: 100 })
    frames(6)
    const painted = writes.at(-1)!.height!
    // A task runs 10ms after the frame; the next frame comes 6.7ms after it.
    now += 10
    driver.to({ height: 120 })
    expect(driver.state().at.height).toBeCloseTo(painted, 6)
    frame(1000 / 60 - 10)
    // One frame's progress from the painted one, as if nothing had happened.
    expect(writes.at(-1)!.height! - painted).toBeGreaterThan(0)
    expect(writes.at(-1)!.height! - painted).toBeLessThan(20)
  })

  it('a target less than a quarter pixel away is written at once and counts as rest', () => {
    const { writes, write } = record()
    const onRest = vi.fn()
    const driver = springDriver(write, { motion: 'layout', from: { height: 40 }, onRest })
    driver.to({ height: 40.2 })
    expect(writes).toEqual([{ height: 40.2 }])
    expect(onRest).toHaveBeenCalledOnce()
    expect(pending).toHaveLength(0)
  })

  it('honors prefers-reduced-motion by snapping immediately to target without queueing frames', () => {
    vi.spyOn(window, 'matchMedia').mockReturnValue({
      matches: true,
      media: '(prefers-reduced-motion: reduce)',
    } as MediaQueryList)
    const { writes, write } = record()
    const onRest = vi.fn()
    const driver = springDriver(write, { motion: 'layout', from: { height: 0 }, onRest })
    driver.to({ height: 200 })
    expect(writes).toEqual([{ height: 200 }])
    expect(onRest).toHaveBeenCalledOnce()
    expect(driver.running).toBe(false)
    expect(pending).toHaveLength(0)
  })

  it('stop holds where it is and writes nothing more', () => {
    const { writes, write } = record()
    const driver = springDriver(write, { motion: 'layout', from: { height: 0 } })
    driver.to({ height: 100 })
    frames(5)
    const held = driver.state().at.height
    driver.stop()
    const count = writes.length
    frames(10)
    expect(writes).toHaveLength(count)
    expect(driver.state().at.height).toBeCloseTo(held!, 6)
    expect(driver.running).toBe(false)
  })

  it('every length rides one curve: they arrive together', () => {
    const { writes, write } = record()
    const driver = springDriver(write, {
      motion: 'stream',
      from: { width: 50, height: 28, paddingRight: 12 },
    })
    driver.to({ width: 250, height: 40, paddingRight: 16 })
    frames(4)
    const w = writes.at(-1)!
    const share = (k: string, a: number, b: number) => (w[k]! - a) / (b - a)
    expect(share('height', 28, 40)).toBeCloseTo(share('width', 50, 250), 6)
    expect(share('paddingRight', 12, 16)).toBeCloseTo(share('width', 50, 250), 6)
    frames(Math.ceil(MOTION.stream.duration / 16) + 2)
    expect(writes.at(-1)).toEqual({ width: 250, height: 40, paddingRight: 16 })
  })
})

describe('springDriver: a new target keeps every length’s own speed', () => {
  it('a length whose target did not change carries on at its speed', () => {
    const { write } = record()
    const driver = springDriver(write, { motion: 'layout', from: { width: 250, height: 40 } })
    driver.to({ width: 300, height: 48 })
    frames(7)
    const before = driver.state()
    // Only the height's target moves; height now moves furthest.
    driver.to({ width: 300, height: 68 })
    const after = driver.state()
    expect(after.speed.width).toBeCloseTo(before.speed.width!, 6)
    expect(after.speed.height).toBeCloseTo(before.speed.height!, 6)
    frames(60)
    expect(driver.state().at).toEqual({ width: 300, height: 68 })
  })

  it('layout never passes its target, even pulled back to just ahead of a fast motion', () => {
    const { writes, write } = record()
    const driver = springDriver(write, { motion: 'layout', from: { width: 100 } })
    driver.to({ width: 300 })
    frames(5)
    const { at, speed } = driver.state()
    const target = at.width! + 10
    driver.to({ width: target })
    // Same place, same speed at the change.
    expect(driver.state().at.width).toBeCloseTo(at.width!, 6)
    expect(driver.state().speed.width).toBeCloseTo(speed.width!, 6)
    frames(60)
    expect(Math.max(...writes.map((w) => w.width!))).toBeLessThanOrEqual(target + 1e-9)
    expect(writes.at(-1)!.width).toBe(target)
  })

  it('pop still overshoots once: it is meant to', () => {
    const { writes, write } = record()
    springDriver(write, { motion: 'pop', from: { width: 0 } }).to({ width: 100 })
    frames(40)
    expect(Math.max(...writes.map((w) => w.width!))).toBeGreaterThan(100.5)
    expect(writes.at(-1)!.width).toBe(100)
  })

  it('a length not moving toward a new target written with others stays put', () => {
    const { writes, write } = record()
    const driver = springDriver(write, { motion: 'layout', from: { width: 100, height: 20 } })
    driver.to({ width: 200, height: 20 })
    frames(30)
    expect(writes.every((w) => w.height === 20)).toBe(true)
  })
})

describe('layout over a distance', () => {
  // A height moving `distance` px on layoutSpring: the largest change of speed between
  // two 1ms steps (px/ms per ms), i.e. how hard it pulls what it moves. The last steps
  // are its landing (within a quarter pixel it is put on the target), not the motion.
  const peakPull = (distance: number) => {
    const { writes, write } = record()
    const driver = springDriver(write, { motion: layoutSpring, from: { height: 0 } })
    driver.to({ height: distance })
    for (let i = 0; i < 3000; i++) frame(1)
    const steps = writes.slice(1, -2).map((w, i) => w.height! - writes[i]!.height!)
    return Math.max(...steps.slice(1).map((step, i) => Math.abs(step - steps[i]!)))
  }

  it('is the layout spring for moves up to its reach', () => {
    for (const distance of [0, 12, LAYOUT_REACH]) {
      expect(layoutSpring(distance)).toEqual(SPRINGS.layout)
      expect(layoutDuration(distance)).toBe(MOTION.layout.duration)
    }
  })

  it('takes longer the farther it goes, by the square root of the distance', () => {
    vi.stubGlobal('innerHeight', 900)
    expect(layoutSpring(4 * LAYOUT_REACH).response).toBeCloseTo(2 * SPRINGS.layout.response)
    expect(layoutSpring(-4 * LAYOUT_REACH)).toEqual(layoutSpring(4 * LAYOUT_REACH))
    expect(layoutDuration(9 * LAYOUT_REACH)).toBe(3 * MOTION.layout.duration)
  })

  it('pulls a long move no harder than a move of its reach', () => {
    vi.stubGlobal('innerHeight', 900)
    const reach = peakPull(LAYOUT_REACH)
    for (const distance of [300, 800]) expect(peakPull(distance)).toBeLessThan(reach * 1.05)
    // Within its reach a move is the layout spring as is: a shorter one pulls less.
    expect(peakPull(40)).toBeLessThan(reach)
  })

  it('takes no longer past one screen: farther goes faster instead', () => {
    vi.stubGlobal('innerHeight', 720)
    const screen = layoutSpring(720)
    expect(layoutSpring(2000)).toEqual(screen)
    expect(layoutSpring(-5000)).toEqual(screen)
    expect(layoutDuration(5000)).toBe(layoutDuration(720))
    expect(layoutSpring(360).response).toBeLessThan(screen.response)
  })

  it('moves every length of a course on the spring its farthest one needs', () => {
    const { writes, write } = record()
    const driver = springDriver(write, {
      motion: layoutSpring,
      from: { height: 0, marginTop: 0 },
    })
    driver.to({ height: 800, marginTop: 8 })
    frames(10)
    const w = writes.at(-1)!
    expect(w.marginTop! / 8).toBeCloseTo(w.height! / 800, 6)
  })
})

describe('writeLengths', () => {
  it('writes px inline styles under their CSS names', () => {
    const el = document.createElement('div')
    writeLengths(el)({ height: 12.5, marginTop: 4, borderTopLeftRadius: 12 })
    expect(el.style.height).toBe('12.5px')
    expect(el.style.marginTop).toBe('4px')
    expect(el.style.borderTopLeftRadius).toBe('12px')
  })
})
