import { afterEach, describe, expect, it, vi } from 'vitest'
import { createMotionClock, type MotionClock } from './clock'

// Requirements under test (seek = restore the initial state, then replay fast):
// - every logical frame is delivered: a timer fires at its own due time, in due
//   order, ties in scheduling order; rAF callbacks see the frame's time
// - one long step plays exactly what many single-frame steps play, animations included
// - a frame runs in a browser's order: due tasks, then animations move, then frame
//   callbacks; an animation created between frames paints its first frame at 0
// - an animation the clock holds is stepped by logical time; one whose element
//   leaves the stage is let go and, if it comes back, is stepped on from where it
//   was, exactly as if it had been held all along

let clock: MotionClock | undefined
let stage: HTMLElement | undefined
afterEach(() => {
  clock?.dispose()
  clock = undefined
  stage?.remove()
  stage = undefined
})

function start() {
  const created = createMotionClock(0)
  created.paused.value = true
  created.speed.value = 1
  clock = created
  return created
}

/** Seed-driven schedule; callbacks log their logical time and schedule more. */
function randomSchedule(seed: number, log: string[]) {
  let state = seed
  const rand = () => (state = (state * 1103515245 + 12345) % 2147483648) / 2147483648
  const intervals: number[] = []
  const add = (name: string, depth: number) => {
    const delay = [0, 1, 16.67, 20, 33.34, 50][Math.floor(rand() * 6)] ?? 0
    const kind = rand()
    if (kind < 0.15 && intervals.length < 3) {
      let runs = 0
      const id = window.setInterval(() => {
        log.push(`${name}@${performance.now()}`)
        if (++runs === 4) window.clearInterval(id)
      }, delay + 10)
      intervals.push(id)
    } else if (kind < 0.3) {
      window.requestAnimationFrame((ts) => {
        log.push(`${name}:raf@${ts}`)
        if (depth < 3) add(`${name}.r`, depth + 1)
      })
    } else {
      const id = window.setTimeout(() => {
        log.push(`${name}@${performance.now()}`)
        if (depth < 3 && rand() < 0.6) add(`${name}.t`, depth + 1)
      }, delay)
      if (rand() < 0.1) window.clearTimeout(id)
    }
  }
  for (let i = 0; i < 40; i++) add(`n${i}`, 0)
}

describe('timers and frames on the logical clock', () => {
  it('fires due timers in due order, ties in scheduling order, at their own time', async () => {
    const c = start()
    const t0 = performance.now()
    const log: string[] = []
    const at = (name: string) => () => log.push(`${name}@${performance.now() - t0}`)
    // A repeating timer keeps its scheduling position when it comes due again.
    const tick = window.setInterval(at('tick'), 5)
    window.setTimeout(at('late'), 10)
    window.setTimeout(at('a'), 5)
    window.setTimeout(at('b'), 5)
    window.setTimeout(() => window.clearInterval(tick), 12)
    window.setTimeout(at('first'), 1)
    window.clearTimeout(window.setTimeout(at('never'), 2))
    await c.step(16.67)
    expect(log).toEqual(['first@1', 'tick@5', 'a@5', 'b@5', 'tick@10', 'late@10'])
  })

  it('a timer scheduled while timers run fires in the same frame when it is due', async () => {
    const c = start()
    const log: number[] = []
    const t0 = performance.now()
    window.setTimeout(() => {
      log.push(performance.now() - t0)
      window.setTimeout(() => log.push(performance.now() - t0), 0)
      window.setTimeout(() => log.push(performance.now() - t0), 3)
    }, 2)
    await c.step(16.67)
    expect(log).toEqual([2, 2, 5])
  })

  it('a frame callback sees the end of its logical frame; one it requests waits a frame', async () => {
    const c = start()
    const t0 = performance.now()
    const seen: number[] = []
    window.requestAnimationFrame((ts) => {
      seen.push(ts - t0)
      window.requestAnimationFrame((next) => seen.push(next - t0))
    })
    await c.step(16.67)
    expect(seen).toHaveLength(1)
    expect(seen[0]).toBeCloseTo(16.67, 9)
    await c.step(16.67)
    expect(seen).toHaveLength(2)
    expect(seen[1]).toBeCloseTo(33.34, 9)
  })

  it('one long step plays exactly what single-frame steps play', async () => {
    for (const seed of [1, 7, 42, 1234, 99991]) {
      const traces: string[][] = []
      for (const whole of [true, false]) {
        const c = start()
        const t0 = performance.now()
        const log: string[] = []
        randomSchedule(seed, log)
        if (whole) await c.step(16.67 * 30)
        else for (let i = 0; i < 30; i++) await c.step(16.67)
        traces.push(
          log.map((entry) => entry.replace(/@(.+)$/, (_, t) => `@${(Number(t) - t0).toFixed(6)}`))
        )
        c.dispose()
        clock = undefined
      }
      expect(traces[0]?.length).toBeGreaterThan(40)
      expect(traces[0]).toEqual(traces[1])
    }
  })
})

class FakeAnimation {
  playState: AnimationPlayState = 'running'
  pending = false
  currentTime: number | null = 120
  rate = 1
  touched = 0
  readonly effect: { getComputedTiming: () => { endTime: number } }
  constructor(end = Infinity) {
    this.effect = { getComputedTiming: () => ({ endTime: end }) }
  }
  pause() {
    this.touched++
    this.playState = 'paused'
  }
  play() {
    this.touched++
    this.playState = 'running'
  }
  finish() {
    this.touched++
    this.currentTime = this.effect.getComputedTiming().endTime
    this.playState = 'finished'
  }
  updatePlaybackRate(rate: number) {
    this.touched++
    this.rate = rate
  }
}

/** A stage whose getAnimations lists `onStage` (jsdom has no animations). */
function mountStage(onStage: Set<FakeAnimation>) {
  stage = document.createElement('div')
  stage.setAttribute('data-motion-stage', '')
  Object.defineProperty(stage, 'getAnimations', { value: () => [...onStage] })
  document.body.append(stage)
}

describe('animations on the logical clock', () => {
  it('holds a running animation from its start and finishes it at its end', async () => {
    const c = start()
    const fade = new FakeAnimation(40)
    mountStage(new Set([fade]))
    await c.step(16.67)
    expect(fade.playState).toBe('paused')
    expect(fade.rate).toBe(1)
    expect(fade.currentTime).toBeCloseTo(16.67, 9)
    await c.step(16.67)
    expect(fade.currentTime).toBeCloseTo(33.34, 9)
    await c.step(16.67)
    expect(fade.playState).toBe('finished')
    const touched = fade.touched
    await c.step(16.67)
    expect(fade.touched).toBe(touched)
  })

  it('keeps a held animation the page sets going on logical time', async () => {
    const c = start()
    const rise = new FakeAnimation(400)
    mountStage(new Set([rise]))
    await c.step(16.67)
    await c.step(16.67)
    // The page starts it (startTime = timeline.currentTime): it runs on real time,
    // which a slow step lets run far ahead of the logical frame.
    rise.playState = 'running'
    rise.currentTime = 300
    await c.step(16.67)
    expect(rise.playState).toBe('paused')
    expect(rise.currentTime).toBeCloseTo(16.67 * 3, 9)
  })

  it('lets go of an animation that left the stage and steps it on when it returns', async () => {
    const c = start()
    const onStage = new Set<FakeAnimation>()
    const loop = new FakeAnimation()
    const stays = new FakeAnimation()
    onStage.add(loop).add(stays)
    mountStage(onStage)
    await c.step(16.67)
    await c.step(16.67)
    onStage.delete(loop)
    const touched = loop.touched
    for (let i = 0; i < 3; i++) await c.step(16.67)
    // Off the stage it is neither stepped nor played nor paused.
    expect(loop.touched).toBe(touched)
    expect(loop.currentTime).toBeCloseTo(33.34, 9)
    onStage.add(loop)
    await c.step(16.67)
    // Back on the stage it is held, as if never let go: paused and stepped on.
    expect(loop.playState).toBe('paused')
    expect(loop.currentTime).toBeCloseTo(50.01, 9)
    expect(stays.currentTime).toBeCloseTo(16.67 * 6, 9)
  })

  it('moves animations frame by frame within one long step, as single-frame steps do', async () => {
    const c = start()
    const fade = new FakeAnimation(1000)
    mountStage(new Set([fade]))
    const t0 = performance.now()
    const seen: string[] = []
    // A task reads the animation as the page would mid-way through the step.
    window.setTimeout(() => seen.push(`${performance.now() - t0}:${fade.currentTime}`), 20)
    await c.step(16.67 * 3)
    // At 20 ms the first frame (16.67) is on screen, not the end of the step.
    expect(seen).toHaveLength(1)
    expect(Number(seen[0]?.split(':')[1])).toBeCloseTo(16.67, 9)
    expect(fade.currentTime).toBeCloseTo(16.67 * 3, 9)
  })

  it('runs tasks before animations move: a task sees the last frame, its animation starts at 0', async () => {
    const c = start()
    const onStage = new Set<FakeAnimation>()
    const moving = new FakeAnimation(1000)
    onStage.add(moving)
    mountStage(onStage)
    await c.step(16.67)
    expect(moving.currentTime).toBeCloseTo(16.67, 9)
    let read: number | null = null
    let created: FakeAnimation | undefined
    window.setTimeout(() => {
      // A retarget in a task: it reads where the motion is, then starts a new one.
      read = moving.currentTime
      created = new FakeAnimation(1000)
      onStage.add(created)
    }, 5)
    await c.step(16.67)
    // The task saw the frame before it (a browser updates animations at the frame).
    expect(read).toBeCloseTo(16.67, 9)
    // Created between frames, the new animation paints its first frame at 0 ...
    expect(created?.currentTime).toBe(0)
    await c.step(16.67)
    // ... and moves from the next one.
    expect(created?.currentTime).toBeCloseTo(16.67, 9)
    expect(moving.currentTime).toBeCloseTo(16.67 * 3, 9)
  })

  it('cancels a held CSS animation once the page no longer styles it, as a browser does', async () => {
    class CssAnimation extends FakeAnimation {
      animationName = 'spin'
      constructor(target: Element) {
        super()
        Object.assign(this.effect, { target, pseudoElement: null })
      }
      cancel() {
        this.playState = 'idle'
        onStage.delete(this)
      }
    }
    vi.stubGlobal('CSSAnimation', CssAnimation)
    const onStage = new Set<FakeAnimation>()
    const dot = document.createElement('i')
    document.body.append(dot)
    let named = 'spin'
    const style = vi
      .spyOn(window, 'getComputedStyle')
      .mockImplementation(() => ({ animationName: named }) as CSSStyleDeclaration)
    try {
      const c = start()
      const spin = new CssAnimation(dot)
      onStage.add(spin)
      mountStage(onStage)
      await c.step(16.67)
      await c.step(16.67)
      expect(spin.playState).toBe('paused')
      // The class that ran it is gone: pausing took it out of style control, so the
      // clock must end it rather than step it on.
      named = 'none'
      await c.step(16.67)
      expect(spin.playState).toBe('idle')
      // Ended where it was painted, not stepped once more.
      expect(spin.currentTime).toBeCloseTo(33.34, 9)
    } finally {
      style.mockRestore()
      dot.remove()
      vi.unstubAllGlobals()
    }
  })

  it('keeps a held transition its style asks for through a shorthand', async () => {
    class CssTransition extends FakeAnimation {
      transitionProperty = 'border-bottom-right-radius'
      constructor(target: Element) {
        super()
        Object.assign(this.effect, { target, pseudoElement: null })
      }
      cancel() {
        this.playState = 'idle'
      }
    }
    vi.stubGlobal('CSSTransition', CssTransition)
    const dot = document.createElement('i')
    document.body.append(dot)
    const style = vi
      .spyOn(window, 'getComputedStyle')
      .mockImplementation(
        () => ({ transitionProperty: 'border-radius, margin-bottom' }) as CSSStyleDeclaration
      )
    try {
      const c = start()
      const corner = new CssTransition(dot)
      mountStage(new Set([corner]))
      await c.step(16.67)
      await c.step(16.67)
      // `border-radius` covers the corner's longhand: the transition plays on.
      expect(corner.playState).toBe('paused')
      expect(corner.currentTime).toBeCloseTo(33.34, 9)
    } finally {
      style.mockRestore()
      dot.remove()
      vi.unstubAllGlobals()
    }
  })

  it('resumes a returning animation when playback resumes, as one held all along', async () => {
    // Drive the clock's own frame loop by hand: it runs on the page's frames.
    const pageFrames: FrameRequestCallback[] = []
    const pageFrame = window.requestAnimationFrame
    window.requestAnimationFrame = (callback) => pageFrames.push(callback)
    try {
      const c = start()
      const onStage = new Set<FakeAnimation>()
      const loop = new FakeAnimation()
      onStage.add(loop)
      mountStage(onStage)
      await c.step(16.67)
      onStage.delete(loop)
      await c.step(16.67)
      onStage.add(loop)
      c.paused.value = false
      pageFrames.shift()?.(0)
      expect(loop.playState).toBe('running')
    } finally {
      // Disposing restores the frame function the clock found: the stub.
      clock?.dispose()
      clock = undefined
      window.requestAnimationFrame = pageFrame
    }
  })
})

// The page's own timer, taken before any clock patches window.setTimeout.
const pageTimeout = window.setTimeout.bind(window)
const pageClearTimeout = window.clearTimeout.bind(window)

/** Runs `body` with page frames as macrotasks (jsdom has none); seek renders on them. */
async function withPageFrames<T>(body: () => Promise<T>) {
  const frame = window.requestAnimationFrame
  const cancel = window.cancelAnimationFrame
  window.requestAnimationFrame = (callback) => pageTimeout(() => callback(0)) as unknown as number
  window.cancelAnimationFrame = (id) => pageClearTimeout(id)
  try {
    return await body()
  } finally {
    // Disposing restores the frame function the clock found: the stub.
    clock?.dispose()
    clock = undefined
    window.requestAnimationFrame = frame
    window.cancelAnimationFrame = cancel
  }
}

/**
 * Two streamed segments with a long idle gap: chunks every 70 ms, a typewriter
 * on frames (per-frame delta capped, as in production), promise work after each
 * chunk, a fade that starts with the fourth chunk and a timer due mid-gap.
 */
function streamScenario(log: string[], onStage: Set<FakeAnimation>) {
  const t0 = performance.now()
  const at = () => (performance.now() - t0).toFixed(6)
  const state = { text: '', shown: 0, fade: undefined as FakeAnimation | undefined }
  let typing = false
  let last = 0
  const type = (ts: number) => {
    state.shown = Math.min(state.text.length, state.shown + Math.min(48, ts - last) * 0.05)
    last = ts
    log.push(`frame@${(ts - t0).toFixed(6)}:${state.shown.toFixed(6)}`)
    if (state.shown < state.text.length) window.requestAnimationFrame(type)
    else typing = false
  }
  const chunk = (name: string) => {
    state.text += 'x'
    log.push(`${name}@${at()}`)
    if (name.endsWith('.3') && !state.fade) {
      state.fade = new FakeAnimation(200)
      onStage.add(state.fade)
      stage?.append(document.createElement('span'))
    }
    if (!typing) {
      typing = true
      last = performance.now()
      window.requestAnimationFrame(type)
    }
    void Promise.resolve()
      .then(() => Promise.resolve())
      .then(() => log.push(`${name} settled@${at()}`))
  }
  const segment = (from: number, count: number, name: string) => {
    for (let i = 0; i < count; i++) window.setTimeout(() => chunk(`${name}.${i}`), from + i * 70)
  }
  segment(1000, 10, 'a')
  window.setTimeout(() => log.push(`mid-gap@${at()}`), 20000)
  segment(40000, 10, 'b')
  return state
}

describe('seek: fast replay from the initial state', () => {
  it('passes idle stretches yet fires every callback at the time stepping every frame does', async () => {
    const runs: { log: string[]; final: string; played: { frames: number; idle: number } }[] = []
    for (const exact of [true, false])
      await withPageFrames(async () => {
        const c = start()
        const onStage = new Set<FakeAnimation>()
        mountStage(onStage)
        const log: string[] = []
        const state = streamScenario(log, onStage)
        const played = await c.seek(45000, { exact })
        const final = JSON.stringify({
          now: c.now().toFixed(6),
          text: state.text,
          shown: state.shown.toFixed(6),
          fade: [state.fade?.playState, state.fade?.currentTime],
        })
        runs.push({ log, final, played })
        stage?.remove()
        stage = undefined
      })
    const [exact, skipped] = runs
    expect(exact?.log.filter((entry) => entry.startsWith('frame@')).length).toBeGreaterThan(20)
    expect(exact?.log).toContain('mid-gap@20000.000000')
    expect(skipped?.log).toEqual(exact?.log)
    expect(skipped?.final).toEqual(exact?.final)
    expect(exact?.played.idle).toBe(0)
    // About 38 s of the 45 s is idle (1.7 s to 40 s and after the second segment).
    expect(skipped?.played.idle).toBeGreaterThan(2000)
    expect(skipped?.played.frames).toBe(exact?.played.frames)
  })

  it('steps every frame while a stage animation is unfinished', async () => {
    const times: (number | null)[] = []
    for (const exact of [true, false])
      await withPageFrames(async () => {
        const c = start()
        const loop = new FakeAnimation()
        mountStage(new Set([loop]))
        const played = await c.seek(2000, { exact })
        expect(played.idle).toBe(0)
        times.push(loop.currentTime)
        stage?.remove()
        stage = undefined
      })
    // First seen, it starts from 0; then every logical frame steps it.
    expect(times[0]).toBeCloseTo(2000, 6)
    expect(times[1]).toBe(times[0])
  })

  it('runs work a callback queues as a task before the next logical frame', async () => {
    // Node drains one port before others; a browser queues every port's messages
    // on one task source, first in first out. Model that.
    const queue: (() => void)[] = []
    class Port {
      onmessage: ((event: { data: unknown }) => void) | null = null
      other?: Port
      postMessage(data: unknown) {
        queue.push(() => this.other?.onmessage?.({ data }))
        pageTimeout(() => queue.shift()?.())
      }
      close() {
        this.onmessage = null
      }
    }
    class Channel {
      port1 = new Port()
      port2 = new Port()
      constructor() {
        this.port1.other = this.port2
        this.port2.other = this.port1
      }
    }
    vi.stubGlobal('MessageChannel', Channel)
    const runs: string[][] = []
    try {
      for (const exact of [true, false])
        await withPageFrames(async () => {
          const c = start()
          const log: string[] = []
          // A response body read, say: the page continues in a task, not a microtask.
          const channel = new MessageChannel()
          channel.port1.onmessage = (event) => log.push(`${event.data} read@${c.now().toFixed(6)}`)
          for (const due of [100, 5000, 5070])
            window.setTimeout(() => {
              log.push(`${due} arrived@${c.now().toFixed(6)}`)
              channel.port2.postMessage(due)
            }, due)
          await c.seek(6000, { exact })
          runs.push(log)
        })
    } finally {
      vi.unstubAllGlobals()
    }
    const [exact, skipped] = runs
    expect(skipped).toEqual(exact)
    // Each read lands at the end of the logical frame its arrival happened in.
    for (const due of [100, 5000, 5070]) {
      const time = (what: string) =>
        Number(exact?.find((entry) => entry.startsWith(`${due} ${what}@`))?.split('@')[1])
      expect(time('read')).toBeGreaterThanOrEqual(time('arrived'))
      expect(time('read') - time('arrived')).toBeLessThan(16.67)
    }
  })
})
