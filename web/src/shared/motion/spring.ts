/**
 * Damped springs: the one model behind the chat's motion.
 *
 * Motion that follows a spring is continuous in position and in speed from start to
 * rest. No stretch ends at a standstill and starts again, which is what reads as a
 * stutter at full speed (and hides when slowed down). An overshoot is the motion
 * carrying on past its target, smaller each swing, never a separate move.
 *
 * A spring is given by `response`, the period (ms) it would swing at undamped, and
 * `damping`, the damping ratio: 1 settles without overshoot; below 1 it overshoots
 * once, less the closer to 1. Progress runs from 0 at the start to 1 at rest; a
 * start velocity is in progress per ms.
 */
export interface Spring {
  response: number
  damping: number
}

const omega = (spring: Spring) => (2 * Math.PI) / spring.response

/** Offset from rest (progress − 1) and its velocity at `t` ms. */
function offset(spring: Spring, t: number, v0: number): [number, number] {
  const w = omega(spring)
  const z = Math.min(spring.damping, 1)
  if (z >= 1) {
    const b = v0 - w
    const e = Math.exp(-w * t)
    return [(-1 + b * t) * e, (b + w - w * b * t) * e]
  }
  const wd = w * Math.sqrt(1 - z * z)
  const b = (v0 - z * w) / wd
  const e = Math.exp(-z * w * t)
  const cos = Math.cos(wd * t)
  const sin = Math.sin(wd * t)
  return [e * (-cos + b * sin), e * ((z * w + wd * b) * cos + (wd - z * w * b) * sin)]
}

/** Progress at `t` ms. */
export const springProgress = (spring: Spring, t: number, v0 = 0) => 1 + offset(spring, t, v0)[0]
/** Progress per ms at `t` ms. */
export const springVelocity = (spring: Spring, t: number, v0 = 0) => offset(spring, t, v0)[1]

/**
 * One step of a critically damped spring (period `response` ms) chasing `target`,
 * exact for any `dt` ms: the position and velocity (per ms) after it. A moved target
 * bends the motion without touching its speed, so a follower driven frame by frame
 * never restarts its ease. A step that would cross the target, or end within `rest`
 * of it, lands on it at rest.
 */
export function followCritically(
  response: number,
  position: number,
  velocity: number,
  target: number,
  dt: number,
  rest = 0
): [number, number] {
  const w = (2 * Math.PI) / response
  const offset = position - target
  const drift = velocity + w * offset
  const decay = Math.exp(-w * dt)
  const next = (offset + drift * dt) * decay
  if (offset * next <= 0 || Math.abs(next) < rest) return [target, 0]
  return [target + next, (velocity - w * drift * dt) * decay]
}

/** Whether the host environment asks for reduced motion. */
export const prefersReducedMotion = (): boolean =>
  typeof window !== 'undefined' &&
  typeof window.matchMedia === 'function' &&
  window.matchMedia('(prefers-reduced-motion: reduce)').matches

/**
 * How long until the spring stays within `tolerance` (a share of the travel) of rest.
 * A motion over a known distance passes `px / distance` to end once it is sub-pixel.
 * Uses the analytical decay envelope to bound the search window tightly before
 * refining backwards, avoiding a fixed 5,001-step scan on every retarget.
 */
export function springDuration(spring: Spring, v0 = 0, tolerance = 0.001): number {
  const maxT = 5000
  if (spring.response <= 0 || tolerance <= 0) return 1
  const w = omega(spring)
  const z = Math.min(spring.damping, 1)
  let hi = maxT
  if (z >= 1) {
    const b = v0 - w
    const absB = Math.abs(b)
    const absBW = Math.abs(b + w)
    const envelope = (t: number) =>
      Math.max(1 + absB * t, 16 * (absBW + w * absB * t)) * Math.exp(-w * t)
    // Beyond t = 1/w the critically damped envelope is strictly decreasing.
    let lo = Math.ceil(1 / w)
    let bound = Math.min(maxT, Math.max(lo, 1))
    while (bound < maxT && envelope(bound) >= tolerance) {
      lo = bound
      bound = Math.min(maxT, bound * 2)
    }
    if (envelope(bound) < tolerance) {
      let r = bound
      while (lo < r) {
        const mid = (lo + r) >> 1
        if (envelope(mid) < tolerance) r = mid
        else lo = mid + 1
      }
      hi = r
    }
  } else if (z > 0) {
    const wd = w * Math.sqrt(1 - z * z)
    const b = (v0 - z * w) / wd
    const ax = Math.hypot(1, b)
    const av = Math.hypot(z * w + wd * b, wd - z * w * b)
    const amp = Math.max(ax, 16 * av)
    hi = amp <= tolerance ? 0 : Math.min(maxT, Math.ceil(Math.log(amp / tolerance) / (z * w)))
  }
  for (let t = hi; t >= 0; t--) {
    const [x, v] = offset(spring, t, v0)
    if (Math.abs(x) >= tolerance || Math.abs(v) * 16 >= tolerance) return t + 1
  }
  return 1
}

/**
 * The spring as a CSS easing over `duration` ms: `linear()` through its progress,
 * keeping only the points needed to stay within `error` of the curve.
 */
export function springEasing(
  spring: Spring,
  duration = springDuration(spring),
  v0 = 0,
  error = 0.002
): string {
  const steps = Math.max(2, Math.ceil(duration / 2))
  const points: [number, number][] = []
  for (let i = 0; i <= steps; i++) {
    const t = (i / steps) * duration
    points.push([i / steps, i === steps ? 1 : springProgress(spring, t, v0)])
  }
  const kept = simplify(points, error)
  return `linear(${kept
    .map(([x, y], i) =>
      i === 0 || i === kept.length - 1 ? fixed(y, 4) : `${fixed(y, 4)} ${fixed(x * 100, 2)}%`
    )
    .join(', ')})`
}

const fixed = (n: number, digits: number) => String(+n.toFixed(digits))

// Ramer–Douglas–Peucker on the progress curve, measured on progress (vertical) error.
function simplify(points: [number, number][], error: number): [number, number][] {
  const keep = new Array(points.length).fill(false)
  keep[0] = keep[points.length - 1] = true
  const stack: [number, number][] = [[0, points.length - 1]]
  while (stack.length) {
    const pair = stack.pop()
    if (!pair) break
    const [a, b] = pair
    const pa = points[a]
    const pb = points[b]
    if (!pa || !pb) continue
    const [ax, ay] = pa
    const [bx, by] = pb
    let worst = -1
    let at = -1
    for (let i = a + 1; i < b; i++) {
      const pt = points[i]
      if (!pt) continue
      const [x, y] = pt
      const d = Math.abs(y - (ay + ((by - ay) * (x - ax)) / (bx - ax)))
      if (d > worst) {
        worst = d
        at = i
      }
    }
    if (worst > error) {
      keep[at] = true
      stack.push([a, at], [at, b])
    }
  }
  return points.filter((_, i) => keep[i])
}
