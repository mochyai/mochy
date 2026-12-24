import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { followedElements, followLayout, holdFollow, releaseFollow } from './followLayout'
import { layoutSpring } from './tokens'

// jsdom has no Web Animations: keyframes on a test clock, interpolated linearly as the
// browser composites them; a new animation holds its first frame until the next frame.
type Keyframe = { offset: number; transform: string }
let clock = 0
let live: {
  el: Element
  start: number | null
  duration: number
  frames: Keyframe[]
  cancelled: boolean
  paused: boolean
  done: () => void
}[]
let callbacks: FrameRequestCallback[]
const y = (t: string) => parseFloat(t.match(/translate3d\([^,]+,\s*([^,]+)px/)?.[1] ?? '0')
/** Painted offset of `el` now. */
function painted(el: Element) {
  const a = live.findLast((x) => x.el === el && !x.cancelled)
  if (!a) return 0
  const p = Math.min(1, (clock - (a.start ?? clock)) / a.duration)
  const i = Math.max(
    1,
    a.frames.findIndex((k) => k.offset >= p)
  )
  const [f, g] = [a.frames[i - 1]!, a.frames[i]!]
  return (
    y(f.transform) +
    (y(g.transform) - y(f.transform)) * ((p - f.offset) / (g.offset - f.offset || 1))
  )
}
async function frame(ms = 16) {
  clock += ms
  const run = callbacks
  callbacks = []
  run.forEach((cb) => cb(clock))
  for (const a of live) {
    if (a.paused && a.start === null) continue
    a.start ??= clock
    if (!a.cancelled && clock - a.start >= a.duration) a.done()
  }
  await Promise.resolve()
  await Promise.resolve()
}

let el: HTMLElement
beforeEach(() => {
  clock = 0
  live = []
  callbacks = []
  vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => callbacks.push(cb))
  Object.defineProperty(document, 'timeline', {
    configurable: true,
    value: {
      get currentTime() {
        return clock
      },
    },
  })
  HTMLElement.prototype.animate = function (keyframes, options) {
    let done = () => {}
    const finished = new Promise<void>((r) => (done = r))
    const a = {
      el: this,
      start: null as number | null,
      duration: Number((options as KeyframeAnimationOptions).duration),
      frames: keyframes as Keyframe[],
      cancelled: false,
      paused: false,
      done,
    }
    live.push(a)
    return {
      get currentTime() {
        return a.cancelled ? null : Math.min(clock - (a.start ?? clock), a.duration)
      },
      set startTime(t: number) {
        a.start = t
        a.paused = false
      },
      finished,
      pause: () => void (a.paused = true),
      cancel: () => void (a.cancelled = true),
    } as unknown as Animation
  }
  el = document.createElement('div')
})
afterEach(() => {
  followedElements().forEach(releaseFollow)
  delete (HTMLElement.prototype as Partial<HTMLElement>).animate
  Reflect.deleteProperty(document, 'timeline')
  vi.unstubAllGlobals()
})

describe('followLayout', () => {
  it('paints a moved surface where it was, then carries it to its new place without overshoot', async () => {
    // The layout moved up 120px (content pushed up by a new row).
    followLayout(el, -120)
    expect(painted(el)).toBe(120)
    await frame()
    let previous = painted(el)
    const steps: number[] = []
    while (followedElements().includes(el)) {
      await frame()
      steps.push(previous - painted(el))
      expect(painted(el)).toBeGreaterThanOrEqual(0)
      previous = painted(el)
      expect(steps.length).toBeLessThan(60)
    }
    // Moves on the first frame, never back, and no frame takes more than a sixth of the way.
    expect(steps[0]).toBeGreaterThan(0)
    expect(Math.min(...steps)).toBeGreaterThanOrEqual(0)
    expect(Math.max(...steps)).toBeLessThan(120 / 6)
    expect(painted(el)).toBe(0)
    expect(el.style.transform).toBe('')
  })

  it('a long move on the spring for its distance takes longer and moves less per frame', async () => {
    const run = async (spring?: typeof layoutSpring) => {
      followLayout(el, -480, undefined, { spring })
      const duration = live.at(-1)!.duration
      let previous = painted(el)
      let fastest = 0
      while (followedElements().includes(el)) {
        await frame()
        fastest = Math.max(fastest, previous - painted(el))
        previous = painted(el)
      }
      return { duration, fastest }
    }
    const plain = await run()
    const long = await run(layoutSpring)
    expect(long.duration).toBeGreaterThan(plain.duration * 2)
    expect(long.fastest).toBeLessThan(plain.fastest / 2)
  })

  it('a second move bends the running one from where it is painted, at its speed', async () => {
    followLayout(el, -100)
    for (let i = 0; i < 4; i++) await frame()
    const before = painted(el)
    await frame()
    const step = before - painted(el)
    const at = painted(el)
    // Another row opens mid-way: held for the relayout, the layout moves up 60px more.
    followLayout(el, -60, holdFollow(el))
    // Same place on screen (within the keyframes' straight segments)...
    expect(Math.abs(painted(el) - (at + 60))).toBeLessThan(0.5)
    const relaid = painted(el)
    await frame()
    // ...and it keeps moving on the very next frame instead of restarting from rest.
    expect(relaid - painted(el)).toBeGreaterThan(step / 2)
    for (let i = 0; i < 60 && followedElements().includes(el); i++) await frame()
    expect(painted(el)).toBe(0)
  })

  it('a held surface measures at its layout and carries on from its painted place', async () => {
    followLayout(el, -100)
    for (let i = 0; i < 3; i++) await frame()
    const at = painted(el)
    const held = holdFollow(el)
    // Held: nothing painted over the layout while it is measured. Its painted place is
    // measured from where it was laid out when the motion started, 100px below.
    expect(painted(el)).toBe(0)
    // (within a pixel: the keyframes are straight segments, the hold samples the spring)
    expect(Math.abs(held!.top + 100 - at)).toBeLessThan(0.5)
    expect(held!.speed).toBeLessThan(0)
    followLayout(el, 0, held)
    expect(Math.abs(painted(el) - at)).toBeLessThan(0.5)
  })

  it('held until the relayout has painted, it starts from its painted place then', async () => {
    followLayout(el, -120, undefined, { afterPaint: true })
    // Painted where it was while the relayout's frame renders, its clock not started.
    expect(painted(el)).toBe(120)
    await frame()
    expect(live[0]!.start).toBeNull()
    expect(painted(el)).toBe(120)
    // The frame after it starts it there, and it moves on from then like any follower.
    await frame()
    expect(live[0]!.start).toBe(clock)
    expect(painted(el)).toBe(120)
    await frame()
    expect(painted(el)).toBeLessThan(120)
    for (let i = 0; i < 60 && followedElements().includes(el); i++) await frame()
    expect(painted(el)).toBe(0)
  })

  it('ignores a sub-pixel move of a surface at rest', () => {
    followLayout(el, 0.3)
    expect(followedElements()).not.toContain(el)
    expect(live).toHaveLength(0)
  })

  it('releasing puts the surface at its layout at once', async () => {
    followLayout(el, -80)
    await frame()
    releaseFollow(el)
    expect(painted(el)).toBe(0)
    expect(followedElements()).not.toContain(el)
  })

  it('is a no-op when Web Animations are unavailable', () => {
    delete (HTMLElement.prototype as Partial<HTMLElement>).animate
    expect(() => followLayout(el, -80)).not.toThrow()
    expect(followedElements()).not.toContain(el)
  })
})
