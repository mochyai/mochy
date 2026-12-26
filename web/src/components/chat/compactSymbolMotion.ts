// "Compacting context" choreography, one 2.6s loop. The arrow below leads and the three
// text lines give way one after another, so every gap visibly narrows under the push; the
// press slows under the strain without stopping, then the lines give way into the first.
// Then the page scrolls down: the merged line slides to the bottom and shortens into the
// last line while two fresh lines come in above it, ready for the next press.

export const COMPACT_CYCLE_MS = 2600
export type CompactTrack = 'arrow' | 'top' | 'middle' | 'bottom'

const RELEASE = 'cubic-bezier(.2,.8,.3,1.2)'

type Frame = [ms: number, props: Keyframe, easing?: string]
const timeline = (frames: Frame[]): Keyframe[] =>
  frames.map(([t, props, easing]) => ({
    ...props,
    offset: t / COMPACT_CYCLE_MS,
    easing: easing ?? 'linear',
  }))

// Lines 3 apart with a 1.5 stroke. The last line is a full line cut to 70% by dashoffset
// (pathLength=1), so it can shorten with round caps; it keeps its length while it moves.
const PITCH = 3
const SHORT = 0.3
const shift = (d: number) => `translateY(${-d}px)`

// A monotone cubic through [ms, upward displacement] knots (Fritsch-Carlson): velocity
// stays continuous through every knot, so the strained stretch slows without a stop.
type Knot = [t: number, d: number]
function smoothPath(knots: Knot[]): (t: number) => number {
  const n = knots.length
  const knotAt = (idx: number): Knot => knots[idx] ?? [0, 0]
  const slope = (i: number) => {
    const [t0, d0] = knotAt(i)
    const [t1, d1] = knotAt(i + 1)
    return (d1 - d0) / (t1 - t0)
  }
  const m = knots.map((_, i) => {
    if (i === 0 || i === n - 1) return 0
    const [a, b] = [slope(i - 1), slope(i)]
    if (a * b <= 0) return 0
    const [h0, h1] = [knotAt(i)[0] - knotAt(i - 1)[0], knotAt(i + 1)[0] - knotAt(i)[0]]
    const [w1, w2] = [2 * h1 + h0, h1 + 2 * h0]
    return (w1 + w2) / (w1 / a + w2 / b)
  })
  return (t) => {
    const first = knotAt(0)
    if (t <= first[0]) return first[1]
    const i = knots.findIndex((_, j) => j < n - 1 && t < knotAt(j + 1)[0])
    if (i < 0) return knotAt(n - 1)[1]
    const [t0, d0] = knotAt(i)
    const [t1, d1] = knotAt(i + 1)
    const h = t1 - t0
    const x = (t - t0) / h
    const mi = m[i] ?? 0
    const mNext = m[i + 1] ?? 0
    return (
      (2 * x ** 3 - 3 * x ** 2 + 1) * d0 +
      (x ** 3 - 2 * x ** 2 + x) * h * mi +
      (-2 * x ** 3 + 3 * x ** 2) * d1 +
      (x ** 3 - x ** 2) * h * mNext
    )
  }
}

// A line fades only by its distance to the line above: opaque above 2.1, gone at 1.2,
// so strokes vanish just as their edges would meet instead of fusing into one.
export const visibleAt = (gap: number) => Math.min(1, Math.max(0, (gap - 1.2) / 0.9))

// Arrow tip to the last line is 3.5 at rest; the gaps close to about 2.1 before the merge.
export const PRESS = {
  arrow: smoothPath([
    [280, 0],
    [740, 2.45],
    [900, 3],
    [1300, 6.9],
  ]),
  bottom: smoothPath([
    [340, 0],
    [780, 1.55],
    [940, 1.95],
    [1320, 6],
  ]),
  middle: smoothPath([
    [400, 0],
    [800, 0.72],
    [960, 0.92],
    [1340, 3],
  ]),
}
// The merged top line hands over to the last-line track while they coincide.
const SWAP = 1440
const SETTLED = 1940
const SAMPLE_MS = 16

function buildMotion(): Record<CompactTrack, Keyframe[]> {
  const arrow: Frame[] = []
  const middle: Frame[] = []
  const bottom: Frame[] = []
  for (let t = 0; t < SWAP; t += SAMPLE_MS) {
    const m = PRESS.middle(t)
    const b = PRESS.bottom(t)
    arrow.push([t, { transform: shift(PRESS.arrow(t)) }])
    middle.push([t, { transform: shift(m), opacity: visibleAt(PITCH - m) }])
    bottom.push([
      t,
      { transform: shift(b), opacity: visibleAt(PITCH - (b - m)), strokeDashoffset: SHORT },
    ])
  }
  arrow.push(
    [SWAP, { transform: shift(PRESS.arrow(SWAP)) }, RELEASE],
    [SETTLED, { transform: shift(0) }],
    [COMPACT_CYCLE_MS, { transform: shift(0) }]
  )
  middle.push(
    [SWAP, { transform: shift(PITCH), opacity: 0 }],
    [SWAP + 1, { transform: shift(2 * PITCH), opacity: 0 }, RELEASE],
    [SETTLED, { transform: shift(0), opacity: 1 }],
    [COMPACT_CYCLE_MS, { transform: shift(0), opacity: 1 }]
  )
  const merged = { transform: shift(2 * PITCH), strokeDashoffset: 0 }
  const rest = { transform: shift(0), opacity: 1, strokeDashoffset: SHORT }
  bottom.push(
    [SWAP, { ...merged, opacity: 0 }],
    [SWAP + 1, { ...merged, opacity: 1 }, RELEASE],
    [SETTLED, rest],
    [COMPACT_CYCLE_MS, rest]
  )
  const top: Frame[] = [
    [0, { transform: shift(0), opacity: 1 }],
    [SWAP, { transform: shift(0), opacity: 1 }],
    [SWAP + 1, { transform: shift(2 * PITCH), opacity: 0 }, RELEASE],
    [SETTLED, { transform: shift(0), opacity: 1 }],
    [COMPACT_CYCLE_MS, { transform: shift(0), opacity: 1 }],
  ]
  return {
    arrow: timeline(arrow),
    top: timeline(top),
    middle: timeline(middle),
    bottom: timeline(bottom),
  }
}

export const COMPACT_MOTION = buildMotion()
