import { nextTick, ref } from 'vue'

const FRAME = 16.67
// A seek renders natively once every this many logical frames.
const RENDER_EVERY = 120

export function createMotionClock(wallTime?: number) {
  const speed = ref(0.1)
  const paused = ref(false)
  const elapsed = ref(0)
  const native = {
    timeout: window.setTimeout.bind(window),
    clearTimeout: window.clearTimeout.bind(window),
    interval: window.setInterval.bind(window),
    clearInterval: window.clearInterval.bind(window),
    frame: window.requestAnimationFrame.bind(window),
    cancelFrame: window.cancelAnimationFrame.bind(window),
    now: performance.now.bind(performance),
    date: Date,
  }
  const epoch = wallTime ?? native.date.now()
  const origin = native.now()
  let time = 0
  let sequence = 1000000
  let frameId = 0
  let last = native.now()
  let disposed = false
  const timers = new Map<number, { due: number; repeat: number; invoke: () => void }>()
  const frames = new Map<number, FrameRequestCallback>()
  const animationRates = new WeakMap<Animation, number>()
  // Animations this clock paused and steps. One no longer on the stage (its element
  // was removed) is let go, otherwise a long seek keeps every removed animation
  // alive and each frame's getAnimations walks all of them; it is held again if
  // it comes back.
  const held = new Set<Animation>()
  const released = new WeakSet<Animation>()
  // Where each held animation is on logical time. The page may set a held one going
  // (startTime, play()): it then runs on the document timeline, which is real time.
  const heldAt = new WeakMap<Animation, number>()
  const schedule = (callback: TimerHandler, delay = 0, repeat = false, args: unknown[] = []) => {
    const id = ++sequence
    const duration = Math.max(repeat ? 1 : 0, Number(delay) || 0)
    timers.set(id, {
      due: time + duration,
      repeat: repeat ? duration : 0,
      invoke: () => {
        if (typeof callback === 'function') callback(...args)
      },
    })
    return id
  }
  window.setTimeout = ((callback: TimerHandler, delay?: number, ...args: unknown[]) =>
    schedule(callback, delay, false, args)) as typeof window.setTimeout
  window.setInterval = ((callback: TimerHandler, delay?: number, ...args: unknown[]) =>
    schedule(callback, delay, true, args)) as typeof window.setInterval
  window.clearTimeout = (id) => {
    timers.delete(Number(id))
    native.clearTimeout(id)
  }
  window.clearInterval = (id) => {
    timers.delete(Number(id))
    native.clearInterval(id)
  }
  window.requestAnimationFrame = (callback) => {
    const id = ++sequence
    frames.set(id, callback)
    return id
  }
  window.cancelAnimationFrame = (id) => {
    frames.delete(id)
    native.cancelFrame(id)
  }
  Object.defineProperty(performance, 'now', { configurable: true, value: () => origin + time })
  window.Date = new Proxy(native.date, {
    construct(target, args) {
      return Reflect.construct(target, args.length ? args : [epoch + time])
    },
    apply() {
      return new native.date(epoch + time).toString()
    },
    get(target, key, receiver) {
      return key === 'now' ? () => epoch + time : Reflect.get(target, key, receiver)
    },
  })

  const styleDropped = (animation: Animation) => {
    const target = (animation.effect as KeyframeEffect | null)?.target
    if (!target || !target.isConnected) return false
    const style = getComputedStyle(target, (animation.effect as KeyframeEffect).pseudoElement)
    if (typeof CSSAnimation !== 'undefined' && animation instanceof CSSAnimation)
      return !style.animationName.split(',').some((name) => name.trim() === animation.animationName)
    if (typeof CSSTransition !== 'undefined' && animation instanceof CSSTransition) {
      // A transition names its longhand (border-bottom-right-radius); the style may
      // ask for it through a shorthand (border-radius, border) or `all`.
      const longhand = animation.transitionProperty
      const parts = longhand.split('-')
      return !style.transitionProperty.split(',').some((entry) => {
        const name = entry.trim()
        if (name === 'all' || name === longhand) return true
        const words = name.split('-')
        return words.every((word) => parts.includes(word)) && parts[0] === words[0]
      })
    }
    return false
  }
  /**
   * Holds the stage's animations on logical time; paused, `step` moves those already
   * held on by one logical frame. One seen for the first time starts at 0 and is not
   * stepped in that call, as a browser paints an animation's first frame at 0 in the
   * frame after the one it was created in.
   */
  const syncAnimations = (step = 0) => {
    const stage = document.querySelector('[data-motion-stage]')
    // A CSS animation or transition the page's styles no longer ask for is over, as
    // a browser cancels it; one this clock paused would otherwise stay on and be
    // stepped (pausing it took it out of style control).
    for (const animation of held) if (styleDropped(animation)) animation.cancel()
    const animations = stage?.getAnimations({ subtree: true }) ?? []
    const listed = new Set(animations)
    for (const animation of held) {
      if (listed.has(animation)) continue
      held.delete(animation)
      released.add(animation)
    }
    for (const animation of animations) {
      if (released.delete(animation)) held.add(animation)
      if (animation.playState === 'finished') {
        held.delete(animation)
        continue
      }
      const fresh = !animationRates.has(animation)
      if (fresh) {
        animation.currentTime = 0
      }
      if (animationRates.get(animation) !== speed.value) {
        animation.updatePlaybackRate(speed.value)
        animationRates.set(animation, speed.value)
      }
      if (paused.value) {
        if (animation.playState === 'running' || animation.pending) {
          // Set going by the page since: back to where logical time had it.
          const at = held.has(animation) ? heldAt.get(animation) : undefined
          animation.pause()
          if (at !== undefined) animation.currentTime = at
          held.add(animation)
        }
        if (step && !fresh && held.has(animation)) {
          const end = Number(animation.effect?.getComputedTiming().endTime ?? Infinity)
          animation.currentTime = Number(animation.currentTime ?? 0) + step
          if (Number.isFinite(end) && Number(animation.currentTime) >= end) {
            animation.finish()
            held.delete(animation)
          }
        }
        if (held.has(animation)) heldAt.set(animation, Number(animation.currentTime ?? 0))
      } else if (held.delete(animation)) {
        animation.play()
      }
    }
  }
  /**
   * One logical frame, in a browser's order: tasks (timers) due before it run while
   * animations still show the previous frame; then the frame starts, animations move
   * on (`animate`: held ones by `delta`) and frame callbacks run. An animation a task
   * created starts in this frame at 0; one a frame callback created is held at 0 now
   * and moves from the next frame.
   */
  const advance = async (delta: number, animate = false) => {
    const target = time + delta
    let budget = 10000
    while (budget-- > 0) {
      // Earliest due timer by target; ties fire in scheduling order.
      let id = 0
      let timer: { due: number; repeat: number; invoke: () => void } | undefined
      for (const [key, candidate] of timers)
        if (candidate.due <= target && (!timer || candidate.due < timer.due)) {
          id = key
          timer = candidate
        }
      if (!timer) break
      time = timer.due
      if (timer.repeat) timer.due += timer.repeat
      else timers.delete(id)
      timer.invoke()
      // Network, stream and Vue microtasks must settle between recorded events.
      // Otherwise fast playback can finish a run before its fetch is attached.
      for (let i = 0; i < 16; i++) await Promise.resolve()
    }
    time = target
    if (animate) syncAnimations(delta)
    const callbacks = [...frames.values()]
    frames.clear()
    for (const callback of callbacks) callback(origin + time)
    if (animate) syncAnimations()
    elapsed.value = time
  }
  const tick = async () => {
    if (disposed) return
    const current = native.now()
    syncAnimations()
    if (!paused.value) await advanceFrames(Math.min(current - last, 80) * speed.value)
    last = current
    frameId = native.frame(tick)
  }
  // One native task after each logical frame (a channel message: unclamped, unlike
  // nested timeouts). Work the page queues as a task, such as reading a response
  // body, then runs in the frame it would at 1x instead of seconds later.
  const channel = new MessageChannel()
  const waiting: (() => void)[] = []
  channel.port1.onmessage = () => waiting.shift()?.()
  const task = () =>
    new Promise<void>((resolve) => {
      waiting.push(resolve)
      channel.port2.postMessage(null)
    })
  const advanceFrames = async (delta: number, animate = false) => {
    // Production text/scroll motion caps its per-frame delta. Deliver each
    // logical frame even at high speed, otherwise data races ahead of the UI.
    let remaining = delta
    while (remaining > 0) {
      const step = Math.min(FRAME, remaining)
      if (disposed) return
      await advance(step, animate)
      await task()
      remaining -= step
    }
  }
  // Paused: animations move frame by frame with the timers and frame callbacks, so
  // one long step plays what single-frame steps play.
  const step = async (delta = FRAME) => {
    paused.value = true
    syncAnimations()
    await advanceFrames(delta, true)
  }
  const nextDue = () => {
    let due = Infinity
    for (const timer of timers.values()) if (timer.due < due) due = timer.due
    return due
  }
  // Style is clean while nothing changes the stage, so this reads no layout.
  const stageSettled = () =>
    (document.querySelector('[data-motion-stage]')?.getAnimations({ subtree: true }) ?? []).every(
      (animation) => animation.playState === 'finished'
    )
  const idleFrame = (delta: number) => !frames.size && nextDue() > time + delta && stageSettled()
  /**
   * Passes logical frames in which nothing can happen: no frame callback waits,
   * no stage animation is unfinished and no timer comes due.
   * Promise work left by the last frame is drained first (as a real frame
   * boundary would), then logical time jumps over up to `limit` such frames in one
   * go; nothing runs inside the jump. The caller renders at the same frames as a
   * frame-by-frame seek, so observer callbacks run at the same logical time too.
   * Returns the frames passed.
   */
  const passIdle = async (target: number, limit: number) => {
    if (!idleFrame(Math.min(FRAME, target - time))) return 0
    await task()
    let passed = 0
    while (passed < limit && time < target && !disposed) {
      const delta = Math.min(FRAME, target - time)
      if (!idleFrame(delta)) break
      time += delta
      passed++
    }
    elapsed.value = time
    return passed
  }
  frameId = native.frame(tick)
  return {
    speed,
    paused,
    elapsed,
    // Live logical time; `elapsed` only updates once an advance completes, while
    // timers that fire mid-advance must see the time they fire at.
    now: () => time,
    step,
    /**
     * Paused fast replay to `target`: every logical frame, with Vue settling after
     * each and a native render every RENDER_EVERY frames. Idle frames are passed
     * without stepping unless `exact`. Returns the frames played and how many of
     * them were idle.
     */
    async seek(target: number, { exact = false } = {}) {
      paused.value = true
      let played = 0
      let idle = 0
      while (time < target && !disposed) {
        const passed = exact ? 0 : await passIdle(target, RENDER_EVERY - (played % RENDER_EVERY))
        if (passed) idle += passed
        else {
          await step(Math.min(FRAME, target - time))
          await nextTick()
        }
        played += passed || 1
        if (played % RENDER_EVERY === 0)
          await new Promise<void>((resolve) => native.frame(() => resolve()))
      }
      return { frames: played, idle }
    },
    dispose() {
      disposed = true
      native.cancelFrame(frameId)
      channel.port1.close()
      for (const animation of held) animation.play()
      window.setTimeout = native.timeout
      window.clearTimeout = native.clearTimeout
      window.setInterval = native.interval
      window.clearInterval = native.clearInterval
      window.requestAnimationFrame = native.frame
      window.cancelAnimationFrame = native.cancelFrame
      Object.defineProperty(performance, 'now', { configurable: true, value: native.now })
      window.Date = native.date
      timers.clear()
      frames.clear()
    },
  }
}

export type MotionClock = ReturnType<typeof createMotionClock>
