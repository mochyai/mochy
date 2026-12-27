import { onScopeDispose, ref, type Ref } from 'vue'
import { followCritically } from '@/shared/motion/spring'

export const STREAM_CURSOR_MOVE_DURATION = 90
// Critically damped spring (ω·90ms = 9.6, residual < 0.1%): velocity carries
// across retargets, so a cursor chasing streamed glyphs never restarts its ease.
const RESPONSE = (2 * Math.PI * STREAM_CURSOR_MOVE_DURATION) / 9.6
const REST = 0.1 // px

export type CaretPoint = { x: number; y: number }

/** How far along `path` (px from its start) the point nearest to `p` lies. */
export function arcAt(path: readonly CaretPoint[], p: CaretPoint): number {
  let best = Infinity
  let arc = 0
  let walked = 0
  for (let i = 1; i < path.length; i++) {
    const a = path[i - 1]
    const b = path[i]
    if (!a || !b) continue
    const dx = b.x - a.x
    const dy = b.y - a.y
    const length = Math.hypot(dx, dy)
    const t = length
      ? Math.min(1, Math.max(0, ((p.x - a.x) * dx + (p.y - a.y) * dy) / length ** 2))
      : 0
    const d = Math.hypot(a.x + dx * t - p.x, a.y + dy * t - p.y)
    if (d < best) {
      best = d
      arc = walked + length * t
    }
    walked += length
  }
  return arc
}

/**
 * Moves `el` by writing its transform directly: a travelling cursor costs one
 * style write per frame and never re-renders the owning component. It travels a path
 * in reading order (to the end of its line, across to the start of the next, along
 * it) on one spring over the distance along it, so a retarget bends it at its speed.
 */
export function useCursorFollowMotion(
  el: Ref<HTMLElement | null | undefined>,
  /** Each painted position, and how far along the current path it is (px). */
  onPaint?: (x: number, y: number, along: number) => void
) {
  const moving = ref(false)
  let x = 0
  let y = 0
  let path: CaretPoint[] = [{ x: 0, y: 0 }]
  let lengths = [0]
  let along = 0
  let speed = 0
  let frame: number | undefined
  let last = 0

  const total = () => lengths[lengths.length - 1] ?? 0
  const pointAt = (s: number): CaretPoint => {
    let i = 1
    while (i < path.length - 1 && s > (lengths[i] ?? 0)) i++
    const a = path[i - 1] ?? { x: 0, y: 0 }
    const b = path[i] ?? a
    const prevLen = lengths[i - 1] ?? 0
    const span = (lengths[i] ?? prevLen) - prevLen
    const t = span ? Math.min(1, Math.max(0, (s - prevLen) / span)) : 1
    return { x: a.x + (b.x - a.x) * t, y: a.y + (b.y - a.y) * t }
  }
  const paint = () => {
    if (el.value) el.value.style.transform = `translate3d(${x}px, ${y}px, 0)`
    onPaint?.(x, y, along)
  }
  // Rest on whole device pixels so the idle caret blinks crisp, not blurred.
  const snap = (value: number) => {
    const dpr = globalThis.devicePixelRatio || 1
    return Math.round(value * dpr) / dpr
  }
  const settle = () => {
    if (frame !== undefined) cancelAnimationFrame(frame)
    frame = undefined
    const end = path[path.length - 1]
    if (end) {
      x = snap(end.x)
      y = snap(end.y)
    }
    along = total()
    speed = 0
    moving.value = false
    paint()
  }
  const tick = (now: number) => {
    const dt = Math.max(0, now - last)
    last = now
    ;[along, speed] = followCritically(RESPONSE, along, speed, total(), dt)
    if (total() - along < REST) return settle()
    ;({ x, y } = pointAt(along))
    paint()
    frame = requestAnimationFrame(tick)
  }

  /**
   * Heads for (nextX, nextY) from where it is painted, by way of `via` in order.
   * Returns the path it travels, from its painted place.
   */
  const place = (nextX: number, nextY: number, instant = false, via: CaretPoint[] = []) => {
    path = [{ x, y }, ...via, { x: nextX, y: nextY }]
    lengths = [0]
    for (let i = 1; i < path.length; i++) {
      const prev = path[i - 1]
      const curr = path[i]
      if (!prev || !curr) continue
      lengths.push((lengths[i - 1] ?? 0) + Math.hypot(curr.x - prev.x, curr.y - prev.y))
    }
    along = 0
    if (instant || typeof requestAnimationFrame !== 'function') {
      settle()
      return path
    }
    // Sub-pixel re-measures of a resting caret must not restart its blink.
    if (frame === undefined && snap(nextX) === x && snap(nextY) === y) {
      along = total()
      return path
    }
    if (frame === undefined) {
      moving.value = true
      last = performance.now()
      frame = requestAnimationFrame(tick)
    }
    return path
  }
  onScopeDispose(() => {
    if (frame !== undefined) cancelAnimationFrame(frame)
  })
  /** Where it is painted now. */
  const position = (): CaretPoint => ({ x, y })
  /** Stand at (x, y) without moving there: the next placement sets off from it. */
  const standAt = (nextX: number, nextY: number) => {
    x = nextX
    y = nextY
    onPaint?.(x, y, 0)
  }
  return { moving, place, position, standAt }
}
