import {
  prefersReducedMotion,
  springDuration,
  springProgress,
  springVelocity,
  type Spring,
} from './spring'
import { MOTION, type MotionName } from './tokens'

/**
 * One pixel length on a spring, driven frame by frame, whose position and speed can
 * be handed to it: a finger let go of a row carries its speed into the settle, and a
 * row whose layout moved under a running motion keeps its place on screen and its
 * speed. (springDriver bends a motion it runs itself; this one also takes over a
 * motion something else was making.)
 */
export interface SpringValue {
  /**
   * Head for `target` from `from` (default: where it is) at `velocity` px/ms (default:
   * its current speed). A critically damped spring never passes its target: a speed
   * that would carry it past is lowered to the fastest that does not.
   */
  to(target: number, options?: { from?: number; velocity?: number }): void
  /** Position and speed (px/ms) at the last painted frame; at rest, the last written. */
  state(): { at: number; speed: number }
  /** Stops where it is; the last written value stays. */
  stop(): void
  readonly running: boolean
}

interface Course {
  start?: number
  from: number
  to: number
  v0: number
  duration: number
}

/** `write` puts each frame's value on screen; `onRest` runs once it reaches its target. */
export function springValue(
  write: (value: number) => void,
  options: { motion: MotionName; from?: number; onRest?: () => void }
): SpringValue {
  const spring: Spring = MOTION[options.motion].spring
  const omega = (2 * Math.PI) / spring.response
  let course: Course | undefined
  let at = options.from ?? 0
  let painted: number | undefined
  let frame: number | undefined

  const sample = (c: Course, t: number) => {
    const elapsed = c.start === undefined ? 0 : Math.min(Math.max(0, t - c.start), c.duration)
    if (elapsed >= c.duration) return { at: c.to, speed: 0, done: true }
    const span = c.to - c.from
    return {
      at: c.from + span * springProgress(spring, elapsed, c.v0),
      speed: span * springVelocity(spring, elapsed, c.v0),
      done: false,
    }
  }

  const cancelFrame = () => {
    if (frame !== undefined) cancelAnimationFrame(frame)
    frame = undefined
  }

  const tick = (now: number) => {
    frame = undefined
    painted = now
    if (!course) return
    course.start ??= now
    const next = sample(course, now)
    at = next.at
    write(at)
    if (next.done) {
      course = undefined
      options.onRest?.()
    } else frame = requestAnimationFrame(tick)
  }

  // A running course is where its last painted frame showed it; before that frame
  // (a course handed a speed between frames) it is where it is now.
  const time = () =>
    course?.start !== undefined && painted !== undefined && painted >= course.start
      ? painted
      : performance.now()

  const state = () => {
    if (!course) return { at, speed: 0 }
    const now = sample(course, time())
    return { at: now.at, speed: now.speed }
  }

  return {
    to(target, { from, velocity } = {}) {
      const now = state()
      const position = from ?? now.at
      const speed = velocity ?? now.speed
      const span = target - position
      if (prefersReducedMotion() || Math.abs(span) < 0.25) {
        course = undefined
        cancelFrame()
        at = target
        write(at)
        options.onRest?.()
        return
      }
      let v0 = speed / span
      if (spring.damping >= 1) v0 = Math.min(v0, omega)
      course = {
        // A moving value carries on from where it is shown; one from rest starts on
        // the next frame.
        start: course?.start !== undefined || speed ? time() : undefined,
        from: position,
        to: target,
        v0,
        duration: springDuration(spring, v0, Math.min(0.001, 0.25 / Math.abs(span))),
      }
      frame ??= requestAnimationFrame(tick)
    },
    state,
    stop() {
      if (course) at = state().at
      course = undefined
      cancelFrame()
    },
    get running() {
      return !!course
    },
  }
}
