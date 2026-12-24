import { springDuration, springProgress, springVelocity, type Spring } from './spring'
import { MOTION } from './tokens'

/**
 * A surface whose layout moved in one step, painted where it was and carried to its
 * new place on the layout spring: relayout once, then let the compositor move it.
 * The keyboard opening (useVisualViewport) and a message row opening (ChatCard) both
 * move the conversation this way; one follower per element, so a second move bends
 * the first from where it is painted, at its speed, whichever caused it.
 *
 * A Web Animation of transform keyframes moves on the compositor: once started it
 * advances on every displayed frame, while a JS driver only moves on page frames,
 * which WebKit delays as the keyboard closes. The spring is sampled into keyframes
 * eased `linear`, not one `linear()` easing: WebKit runs `linear()` with points on
 * the main thread.
 *
 * The motion is the element's `transform`, which CSS applies after its own `rotate` and
 * `scale`: on a tilted or scaled element it would run along those axes (a -12deg tilt
 * sends a vertical move about a fifth of its length sideways). Give a follower neither;
 * put a tilt or scale on a child. Its own `translate` only adds to the motion.
 */

/** Where a follower paints its element now, relative to its layout when it started. */
export type Painted = { top: number; speed: number }

// A spring on the painted top and `layout`, the top it is laid out at, both measured
// from where it was laid out when it started. Its transform is the difference, so it
// reaches zero as the spring lands.
type Follower = {
  animation: Animation
  layout: number
  from: number
  spring: Spring
  v0: number
  duration: number
}
const followers = new Map<HTMLElement, Follower>()

// Where the running animation paints it now, and its speed (px per ms).
const sample = (f: Follower): Painted => {
  const elapsed = Math.min(Number(f.animation.currentTime ?? 0), f.duration)
  const span = f.layout - f.from
  return {
    top: f.from + span * springProgress(f.spring, elapsed, f.v0),
    speed: span * springVelocity(f.spring, elapsed, f.v0),
  }
}

/** Elements with a motion running. */
export const followedElements = () => [...followers.keys()]

export function releaseFollow(element: HTMLElement) {
  followers.get(element)?.animation.cancel()
  followers.delete(element)
  element.style.removeProperty('transform')
}

/**
 * Take the element's motion off to measure its layout alone: a surface still moving
 * extends the scroll range with its transform. Returns where it was painted; pass it
 * to followLayout in the same task, so nothing shows.
 */
export function holdFollow(element: HTMLElement): Painted | undefined {
  const follower = followers.get(element)
  if (!follower) return undefined
  const painted = sample(follower)
  follower.animation.cancel()
  return painted
}

/**
 * Its layout just moved by `moved` px: keep it painted where it was and carry it to
 * its new place. One already moving is held for the relayout (holdFollow) and carries
 * on from the `painted` place that returned, at its speed.
 */
export function followLayout(
  element: HTMLElement,
  moved: number,
  painted?: Painted,
  /**
   * The relayout's frame is a heavy one (a row mounted, measured, painted): a clock
   * started before it renders would run on while it does, and its first painted step
   * would cover much of the way. Hold the start until that frame has painted. Not for
   * the keyboard: WebKit delays page frames then, so a held start would stall instead.
   * `spring` gives the spring for the distance to go (layoutSpring); the keyboard keeps
   * the layout spring, in step with the system's own keyboard motion.
   */
  options: { afterPaint?: boolean; spring?: (distance: number) => Spring } = {}
) {
  if (typeof element.animate !== 'function') return
  const previous = followers.get(element)
  if (!previous && Math.abs(moved) < 0.5) return
  const state = painted ?? { top: 0, speed: 0 }
  const layout = (previous?.layout ?? 0) + moved
  const span = layout - state.top
  const v0 = Math.abs(span) < 1e-6 ? 0 : state.speed / span
  const base = options.spring?.(span) ?? MOTION.layout.spring
  const spring =
    v0 > (2 * Math.PI) / base.response ? { ...base, response: (2 * Math.PI) / v0 } : base
  const duration = springDuration(
    spring,
    v0,
    Math.min(0.001, 0.25 / Math.max(0.25, Math.abs(span)))
  )
  const count = Math.ceil(duration / 8)
  const keyframes = Array.from({ length: count + 1 }, (_, i) => ({
    offset: i / count,
    transform: `translate3d(0, ${i === count ? 0 : state.top + span * springProgress(spring, (duration * i) / count, v0) - layout}px, 0)`,
  }))
  const animation = element.animate(keyframes, { duration, easing: 'linear', fill: 'both' })
  const f: Follower = { animation, layout, from: state.top, spring, v0, duration }
  followers.set(element, f)
  // A new animation holds its first frame until the next one. Mid-flight that
  // stops a moving surface for a frame; start it now, where `painted` was taken.
  if (previous) animation.startTime = document.timeline.currentTime
  else if (options.afterPaint) {
    // The first callback runs as that frame begins; the second, once it has painted.
    animation.pause()
    requestAnimationFrame(() =>
      requestAnimationFrame(() => {
        if (followers.get(element) === f) animation.startTime = document.timeline.currentTime
      })
    )
  }
  animation.finished
    .then(() => {
      if (followers.get(element) === f) releaseFollow(element)
    })
    .catch(() => {})
}
