import {
  prefersReducedMotion,
  springDuration,
  springProgress,
  springVelocity,
  type Spring,
} from './spring'
import { MOTION, type MotionName } from './tokens'

/** Pixel lengths by name (width, height, marginTop, ...). */
export type Lengths = Record<string, number>

/** Where a motion is at a frame, how fast each length moves there (px/ms), and that frame's time. */
export interface SpringState {
  at: Lengths
  speed: Lengths
  time: number
}

/**
 * Lengths moving on a spring, driven frame by frame. A new target bends the motion
 * from where it is on screen, keeping its speed: the new course starts at the last
 * painted frame, so the next frame carries on from it whether the target changed in
 * a frame callback, an observer or a task between frames. (A Web Animation started
 * between frames holds its first frame until the next one, which stops a motion
 * whose target keeps changing.)
 */
export interface SpringDriver {
  /**
   * Head for `target`, carrying on from the current position and speed. `start` says
   * where lengths are that are not moving now: at rest it replaces the last written
   * position (the element may have been laid out since); mid-flight it only adds
   * lengths the running motion does not move.
   */
  to(target: Lengths, start?: Lengths): void
  /** The motion at the last painted frame (or now, before any frame). */
  state(): SpringState
  /** Stops where it is; the last written values stay. */
  stop(): void
  readonly running: boolean
}

/** One length's way to its target: its own start speed, so every length keeps its speed. */
interface Track {
  from: number
  to: number
  spring: Spring
  /** Start velocity, in progress per ms. */
  v0: number
}

interface Course {
  /** Its first painted frame; unset until then, so a motion from rest starts on screen at its start. */
  start?: number
  tracks: Record<string, Track>
  duration: number
}

/**
 * The spring a length rides from start velocity `v0`. A critically damped spring
 * started toward its target faster than its rate (ω, per ms of its share of the way)
 * passes it and comes back; such a length rides one as stiff as its speed instead
 * (ω = v0), which reaches the target without passing it and keeps position and speed.
 */
function trackSpring(spring: Spring, v0: number): Spring {
  const omega = (2 * Math.PI) / spring.response
  if (spring.damping < 1 || v0 <= omega) return spring
  return { response: (2 * Math.PI) / v0, damping: spring.damping }
}

/**
 * `write` puts each frame's lengths on the element; `onRest` runs once the motion
 * has reached its target (within a quarter pixel). Starts at rest at `from`.
 * `motion` is a token, or the spring for a course of a given distance (layoutSpring):
 * every length of a course rides the one its farthest length needs, so they stay in step.
 */
export function springDriver(
  write: (values: Lengths) => void,
  options: {
    motion: MotionName | ((distance: number) => Spring)
    from: Lengths
    onRest?: () => void
  }
): SpringDriver {
  const { motion } = options
  const springFor = typeof motion === 'function' ? motion : () => MOTION[motion].spring
  let course: Course | undefined
  let at: Lengths = { ...options.from }
  let painted: number | undefined
  let frame: number | undefined

  const sample = (c: Course, t: number) => {
    const elapsed = c.start === undefined ? 0 : Math.min(Math.max(0, t - c.start), c.duration)
    const done = elapsed >= c.duration
    const values: Lengths = {}
    const speed: Lengths = {}
    for (const [k, track] of Object.entries(c.tracks)) {
      const span = track.to - track.from
      values[k] = done
        ? track.to
        : track.from + span * springProgress(track.spring, elapsed, track.v0)
      speed[k] = done ? 0 : span * springVelocity(track.spring, elapsed, track.v0)
    }
    return { values, speed, done }
  }
  const finalValues = (c: Course) =>
    Object.fromEntries(Object.entries(c.tracks).map(([k, track]) => [k, track.to]))

  const tick = (now: number) => {
    frame = undefined
    painted = now
    if (!course) return
    course.start ??= now
    const { values, done } = sample(course, now)
    at = done ? finalValues(course) : values
    write(at)
    if (done) {
      course = undefined
      options.onRest?.()
    } else frame = requestAnimationFrame(tick)
  }

  const state = (): SpringState => {
    const time = painted ?? performance.now()
    if (!course) return { at: { ...at }, speed: {}, time }
    const { values, speed } = sample(course, time)
    return { at: values, speed, time }
  }

  return {
    to(target, start) {
      const now = state()
      if (start) now.at = course ? { ...start, ...now.at } : { ...now.at, ...start }
      if (prefersReducedMotion()) {
        course = undefined
        if (frame !== undefined) cancelAnimationFrame(frame)
        frame = undefined
        at = { ...now.at, ...target }
        write(at)
        options.onRest?.()
        return
      }
      const tracks: Record<string, Track> = {}
      let duration = 0
      const farthest = Math.max(
        0,
        ...Object.entries(target).map(([k, to]) => Math.abs(to - (now.at[k] ?? to)))
      )
      const spring = springFor(farthest)
      for (const [k, to] of Object.entries(target)) {
        const from = now.at[k] ?? to
        const span = to - from
        // Each length carries on at its own speed, as a share of its own way.
        const v0 = Math.abs(span) < 1e-6 ? 0 : (now.speed[k] ?? 0) / span
        const track = { from, to, spring: trackSpring(spring, v0), v0 }
        tracks[k] = track
        if (Math.abs(span) >= 0.25)
          duration = Math.max(
            duration,
            springDuration(track.spring, v0, Math.min(0.001, 0.25 / Math.abs(span)))
          )
      }
      if (!duration) {
        course = undefined
        if (frame !== undefined) cancelAnimationFrame(frame)
        frame = undefined
        at = { ...now.at, ...target }
        write(at)
        options.onRest?.()
        return
      }
      course = {
        // A running motion carries on from its last painted frame; one from rest
        // starts on the next frame, as an animation started now would.
        start: course?.start === undefined ? undefined : now.time,
        tracks,
        duration,
      }
      frame ??= requestAnimationFrame(tick)
    },
    state,
    stop() {
      if (course) at = state().at
      course = undefined
      if (frame !== undefined) cancelAnimationFrame(frame)
      frame = undefined
    },
    get running() {
      return !!course
    },
  }
}

/** Writes lengths as inline `px` styles. */
export const writeLengths = (element: HTMLElement) => (values: Lengths) => {
  for (const [k, v] of Object.entries(values))
    element.style.setProperty(
      k.replace(/[A-Z]/g, (c) => '-' + c.toLowerCase()),
      `${v}px`
    )
}
