import type { AgentState } from './agentState'

// AgentSymbol's states. Each is a pose: one glyph in the wrench's corner slot (wrench, …,
// ✓, ✕), one set of eyes, and for waiting a ? in a second opening the outline makes from its
// top corner down the right side: it has something to say and something to ask.
// Every state but rest keeps moving, each at its own pace: "working" is two fast wrench
// twists, a rest, two slow ratchet pulls, a rest, with blinks and glances on top (11.2s);
// "waiting" murmurs its …, looks up at the ? with a cocked head as it bobs; done sways and
// hops a little with ^^ eyes; failed sighs with v v eyes. Reaching done or failed from the
// work plays one beat first: a hop, or a >< wince and shake that sinks into v v.
// Transforms, opacity and the outline's drawn length only.

export type SlotGlyph = 'wrench' | 'dots' | 'check' | 'cross'
/** The eye sets: plain (the pill eyes), ^^, v v, and >< (only inside the failure beat). */
export type EyeSet = 'lids' | 'joy' | 'sad' | 'wince'
export interface Pose {
  glyph: SlotGlyph
  eyes: EyeSet
  /** The ? in the outline's top-right opening. */
  asks: boolean
}
/** How much of the outline is drawn while the ? sits in its opening (pathLength 1). */
export const ASK_OPENING = 0.798
export const POSES: Record<AgentState, Pose> = {
  rest: { glyph: 'wrench', eyes: 'lids', asks: false },
  working: { glyph: 'wrench', eyes: 'lids', asks: false },
  waiting: { glyph: 'dots', eyes: 'lids', asks: true },
  done: { glyph: 'check', eyes: 'joy', asks: false },
  failed: { glyph: 'cross', eyes: 'sad', asks: false },
}
const GLYPHS: readonly SlotGlyph[] = ['wrench', 'dots', 'check', 'cross']
export const EYE_SETS: readonly EyeSet[] = ['lids', 'joy', 'sad', 'wince']
/** The parts a pose shows or hides; every other part is always there. */
export const TOGGLED: readonly MotionTrack[] = [...GLYPHS, ...EYE_SETS, 'question']
export const shownBy = (pose: Pose): MotionTrack[] =>
  pose.asks ? [pose.glyph, pose.eyes, 'question'] : [pose.glyph, pose.eyes]

export const MOTION_CYCLE_MS = 11200
export const MOTION_SETTLE_MS = 260
export const MOTION_SETTLE_EASE = 'cubic-bezier(.2,.8,.2,1)'

const E = {
  snap: 'cubic-bezier(.2,.9,.3,1)',
  swing: 'cubic-bezier(.45,0,.3,1)',
  settle: 'cubic-bezier(.3,0,.25,1)',
  whip: 'cubic-bezier(.2,.85,.35,1)',
  ease: 'cubic-bezier(.4,0,.4,1)',
  strain: 'cubic-bezier(.55,0,.85,.45)',
  breakaway: 'cubic-bezier(.25,.55,.4,1)',
  slip: 'cubic-bezier(.35,.45,.5,.9)',
  seat: 'cubic-bezier(.3,.11,.3,1)',
  saccade: 'cubic-bezier(.3,0,.15,1)',
  head: 'cubic-bezier(.4,0,.2,1)',
  close: 'cubic-bezier(.4,0,1,1)',
  open: 'cubic-bezier(0,0,.2,1)',
}

type Point<V> = [ms: number, value: V, easing?: string]
type Vec = [number, number]
type Head = { x: number; y: number; r: number }
/** Each animated part: the slot glyphs and the …'s dots, the ? and the outline it opens, the
 * head, the gaze, the eye sets. */
export type MotionTrack =
  | SlotGlyph
  | EyeSet
  | 'question'
  | 'outline'
  | 'head'
  | 'eyes'
  | 'dot0'
  | 'dot1'
  | 'dot2'

const at = <V>(t0: number, steps: Point<V>[]): Point<V>[] =>
  steps.map(([dt, v, e]) => [t0 + dt, v, e])

// Positive angle = clockwise = tightening = handle swings toward the face.
// Loose bolt: light stroke, free return overshoots; stroke 2 launches from the overshoot.
const fastPair = (t0: number) =>
  at<number>(t0, [
    [0, 0, E.snap],
    [150, 22],
    [190, 22, E.swing],
    [370, -7, E.swing],
    [540, 22],
    [580, 22, E.swing],
    [760, -7, E.settle],
    [960, 0],
  ])

// Tight bolt on a ratchet: quick free stroke out, then a loaded pull with stick-slip, no overshoot.
const slowStroke = (t0: number) =>
  at<number>(t0, [
    [0, 0, E.whip],
    [170, -21.5, E.ease],
    [280, -20],
    [300, -20, E.strain],
    [440, -18.6, E.breakaway],
    [640, -10.2],
    [720, -9.5, E.slip],
    [920, -2.6, E.seat],
    [1060, 0],
  ])

const SLOW_PAIRS = [2300, 8100]
const SLOW_PAIR_MS = 2180

function wrenchPoints(): Point<number>[] {
  return [
    ...fastPair(0),
    ...slowStroke(2300),
    ...slowStroke(3420),
    ...fastPair(5400),
    ...slowStroke(8100),
    ...slowStroke(9220),
    [MOTION_CYCLE_MS, 0],
  ]
}

type Gaze = 'C' | 'UL' | 'UR'
const GAZE_DIR: Record<Gaze, Vec> = { C: [0, 0], UL: [-1.3, -1.15], UR: [1.3, -1.15] }
const GAZE_TILT: Record<Gaze, number> = { C: 0, UL: -2, UR: 2 }
const GAZES: [number, Gaze][] = [
  [1260, 'UL'],
  [1860, 'C'],
  [6460, 'UR'],
  [7060, 'UL'],
  [7680, 'C'],
]
const HEAD_FOLLOW = 0.4

// Eyes land on the target first; the head then follows part-way while the eyes counter-move,
// so the gaze stays on target and the whole head reads as turning.
function gazePoints() {
  const eyes: Point<Vec>[] = [[0, [0, 0]]]
  const head: Point<Head>[] = [[0, { x: 0, y: 0, r: 0 }]]
  let h: Head = { x: 0, y: 0, r: 0 }
  let rel: Vec = [0, 0]
  let prev: Gaze = 'C'
  for (const [t, to] of GAZES) {
    const [gx, gy] = GAZE_DIR[to]
    const sac = to === 'C' ? 150 : 130
    const turn = to === 'C' ? 240 : prev === 'C' ? 300 : 340
    const next: Head = { x: gx * HEAD_FOLLOW, y: gy * HEAD_FOLLOW, r: GAZE_TILT[to] }
    const landed: Vec = [gx - h.x, gy - h.y]
    const held: Vec = [gx - next.x, gy - next.y]
    eyes.push([t, rel, E.saccade], [t + sac, landed, E.head], [t + sac + turn, held])
    head.push([t + sac, h, E.head], [t + sac + turn, next])
    h = next
    rel = held
    prev = to
  }
  eyes.push([MOTION_CYCLE_MS, rel])
  head.push([MOTION_CYCLE_MS, h])
  return { eyes, head }
}

// Blink at 7040 rides the big right-to-left gaze shift; 4700 / 10500 exhale after a tight pull.
const BLINKS = [1030, 4700, 7040, 10500, 10760]

// One blink: shut fast, a breath closed, open. Every blink in every loop, and every change of
// eye shape (buildEyeChange), runs on these.
export const SHUT = 0.1
export const BLINK_CLOSE_MS = 70
export const BLINK_OPEN_MS = 90
const BLINK_HOLD_MS = 30
const blinkAt = (b: number): Point<number>[] => [
  [b, 1, E.close],
  [b + BLINK_CLOSE_MS, SHUT],
  [b + BLINK_CLOSE_MS + BLINK_HOLD_MS, SHUT, E.open],
  [b + BLINK_CLOSE_MS + BLINK_HOLD_MS + BLINK_OPEN_MS, 1],
]

function lidPoints(): Point<number>[] {
  // Squint while straining through the slow pair.
  const squint = (from: number): Point<number>[] => [
    [from + 300, 1, E.ease],
    [from + 460, 0.8],
    [from + SLOW_PAIR_MS, 0.8, E.ease],
    [from + SLOW_PAIR_MS + 160, 1],
  ]
  const events = [
    ...BLINKS.map((b) => [b, blinkAt(b)] as const),
    ...SLOW_PAIRS.map((f) => [f + 300, squint(f)] as const),
  ]
  events.sort((a, b) => a[0] - b[0])
  return [[0, 1], ...events.flatMap(([, points]) => points), [MOTION_CYCLE_MS, 1]]
}

const toKeyframes = <V>(
  points: Point<V>[],
  fmt: (v: V) => Keyframe,
  cycle = MOTION_CYCLE_MS
): Keyframe[] =>
  points.map(([t, v, easing]) => ({ offset: t / cycle, ...fmt(v), easing: easing ?? 'linear' }))
const turn = (deg: number): Keyframe => ({ transform: `rotate(${deg}deg)` })
const shift = ([x, y]: Vec): Keyframe => ({ transform: `translate(${x}px, ${y}px)` })
const pose = (p: Head): Keyframe => ({
  transform: `translate(${p.x}px, ${p.y}px) rotate(${p.r}deg)`,
})
const lid = (s: number): Keyframe => ({ transform: `scaleY(${s})` })

export function buildAgentMotion(): Record<'wrench' | 'head' | 'eyes' | 'lids', Keyframe[]> {
  const { eyes, head } = gazePoints()
  return {
    wrench: toKeyframes(wrenchPoints(), turn),
    head: toKeyframes(head, pose),
    eyes: toKeyframes(eyes, shift),
    lids: toKeyframes(lidPoints(), lid),
  }
}

// Waiting: the … murmurs, the eyes look up at the ? and the head cocks toward it as it bobs,
// then a long still hold.
export const WAITING_CYCLE_MS = 4800
const REST: Head = { x: 0, y: 0, r: 0 }
const COCKED: Head = { x: 0.1, y: -0.15, r: 3 }
// One dot's hop in the murmur; the three follow each other left to right.
const hop = (t0: number): Point<number>[] => [
  [0, 0],
  [t0, 0, E.whip],
  [t0 + 110, -0.7, E.settle],
  [t0 + 260, 0],
]
const lift = (y: number): Keyframe => ({ transform: `translateY(${y}px)` })

function waitingMotion(): Partial<Record<MotionTrack, Keyframe[]>> {
  const C = WAITING_CYCLE_MS
  const up: Vec = [0.55, -0.6]
  const eyes: Point<Vec>[] = [
    [0, [0, 0]],
    [1200, [0, 0], E.saccade],
    [1330, up],
    [2300, up, E.saccade],
    [2450, [0, 0]],
    [C, [0, 0]],
  ]
  const head: Point<Head>[] = [
    [0, REST],
    [1330, REST, E.head],
    [1630, COCKED],
    [2500, COCKED, E.head],
    [2840, REST],
    [C, REST],
  ]
  // On a spring on its dot, mostly away from the outline's cut end: it lags behind the head
  // as it cocks and springs back, then again, lighter, as the head straightens.
  const question: Point<number>[] = [
    [0, 0],
    [1450, 0, E.snap],
    [1570, 10, E.swing],
    [1750, -3, E.swing],
    [1910, 2, E.settle],
    [2070, 0],
    [2580, 0, E.snap],
    [2690, 6, E.swing],
    [2850, -2, E.swing],
    [2990, 1, E.settle],
    [3130, 0],
    [C, 0],
  ]
  const dot = (i: number) => toKeyframes([...hop(500 + i * 90), [C, 0]], lift, C)
  return {
    eyes: toKeyframes(eyes, shift, C),
    head: toKeyframes(head, pose, C),
    question: toKeyframes(question, turn, C),
    lids: toKeyframes([[0, 1], ...blinkAt(3100), ...blinkAt(4300), [C, 1]], lid, C),
    dot0: dot(0),
    dot1: dot(1),
    dot2: dot(2),
  }
}

// Done: content. Now and then a small sway with the ^^ squeezing; later two light hops, the
// ^^ squashing as each lands. Still for most of the loop.
export const DONE_CYCLE_MS = 7600
function doneMotion(): Partial<Record<MotionTrack, Keyframe[]>> {
  const C = DONE_CYCLE_MS
  const up = (y: number): Head => ({ x: 0, y, r: 0 })
  const head: Point<Head>[] = [
    [0, REST],
    [2000, REST, E.swing],
    [2300, { x: 0, y: -0.25, r: -2.5 }, E.swing],
    [2650, { x: 0, y: -0.1, r: 2 }, E.settle],
    [3000, REST],
    [5000, REST, E.ease],
    [5080, up(0.12), E.whip],
    [5220, up(-0.38), E.swing],
    [5340, up(0.08), E.whip],
    [5460, up(-0.28), E.swing],
    [5580, up(0.06), E.settle],
    [5720, REST],
    [C, REST],
  ]
  const land = (t: number): Point<number>[] => [
    [t - 40, 1, E.close],
    [t, 0.85, E.open],
    [t + 90, 1],
  ]
  const squeeze: Point<number>[] = [
    [0, 1],
    [2000, 1, E.ease],
    [2250, 0.82, E.ease],
    [2800, 0.82, E.ease],
    [3050, 1],
    ...land(5080),
    ...land(5340),
    ...land(5580),
    [C, 1],
  ]
  return { head: toKeyframes(head, pose, C), joy: toKeyframes(squeeze, lid, C) }
}

// Failed: a sigh now and then, the head sinking while the v v drop aside, then a slow blink.
export const FAILED_CYCLE_MS = 7200
function failedMotion(): Partial<Record<MotionTrack, Keyframe[]>> {
  const C = FAILED_CYCLE_MS
  const sunk: Head = { x: 0, y: 0.35, r: 1.5 }
  const head: Point<Head>[] = [
    [0, REST],
    [2400, REST, E.ease],
    [3100, sunk],
    [4000, sunk, E.ease],
    [4700, REST],
    [C, REST],
  ]
  const eyes: Point<Vec>[] = [
    [0, [0, 0]],
    [2500, [0, 0], E.ease],
    [3100, [-0.4, 0.25]],
    [4000, [-0.4, 0.25], E.ease],
    [4600, [0, 0]],
    [C, [0, 0]],
  ]
  // Slower than a blink: tired.
  const slowBlink: Point<number>[] = [
    [0, 1],
    [5400, 1, E.close],
    [5520, SHUT],
    [5600, SHUT, E.open],
    [5800, 1],
    [C, 1],
  ]
  return {
    head: toKeyframes(head, pose, C),
    eyes: toKeyframes(eyes, shift, C),
    sad: toKeyframes(slowBlink, lid, C),
  }
}

export interface MotionLoop {
  cycle: number
  tracks: Partial<Record<MotionTrack, Keyframe[]>>
}
export type LoopState = Exclude<AgentState, 'rest'>
export function buildLoops(): Record<LoopState, MotionLoop> {
  return {
    working: { cycle: MOTION_CYCLE_MS, tracks: buildAgentMotion() },
    waiting: { cycle: WAITING_CYCLE_MS, tracks: waitingMotion() },
    done: { cycle: DONE_CYCLE_MS, tracks: doneMotion() },
    failed: { cycle: FAILED_CYCLE_MS, tracks: failedMotion() },
  }
}

// Eyes change shape inside a blink: the leaving set closes, the next opens from closed.
// Reaching done or failed from the work, the head also moves: a hop, or a shake while
// >< holds before closing into v v.
export type BeatState = 'done' | 'failed'
type Face = [scale: number, opacity: number]
const face = ([s, o]: Face): Keyframe => ({ transform: `scaleY(${s})`, opacity: o })

interface Beat {
  /** An expression the eyes pass through, held this long before closing into the pose's. */
  via?: { eyes: EyeSet; hold: number }
  head: Point<Head>[]
}
const BEATS: Record<BeatState, Beat> = {
  done: {
    head: [
      [0, REST],
      [60, REST, E.whip],
      [200, { x: 0, y: -0.7, r: 0 }, E.swing],
      [380, { x: 0, y: 0.12, r: 0 }, E.settle],
      [520, REST],
    ],
  },
  failed: {
    via: { eyes: 'wince', hold: 760 },
    head: [
      [0, REST],
      [60, REST, E.snap],
      [140, { x: 0, y: 0, r: -4 }, E.swing],
      [240, { x: 0, y: 0, r: 3.5 }, E.swing],
      [340, { x: 0, y: 0, r: -2 }, E.swing],
      [440, { x: 0, y: 0, r: 0.8 }, E.settle],
      [560, REST],
    ],
  },
}

export interface EyeChange {
  duration: number
  tracks: Partial<Record<MotionTrack, Keyframe[]>>
}
// The leaving sets close and vanish once shut, a passed-through expression opens, holds and
// closes, and the arriving set opens. Every track spans the whole change, so they line up.
export function buildEyeChange(leaving: EyeSet[], arriving: EyeSet, beat?: BeatState): EyeChange {
  const via = beat ? BEATS[beat].via : undefined
  const shut = BLINK_CLOSE_MS
  const reopen = via ? shut + BLINK_OPEN_MS + via.hold : 0
  const opened = reopen + shut + BLINK_OPEN_MS
  const head = beat ? BEATS[beat].head : undefined
  const end = Math.max(opened, head?.at(-1)?.[0] ?? 0)
  // Each track ends on its settled value, held to the end of the change.
  const fmt = (points: Point<Face>[], last: Face) =>
    toKeyframes([...points, [end, last]], face, end)
  const tracks: Partial<Record<MotionTrack, Keyframe[]>> = {}
  for (const set of leaving)
    tracks[set] = fmt(
      [
        [0, [1, 1], E.close],
        [shut, [SHUT, 1]],
        [shut + 1, [SHUT, 0]],
      ],
      [SHUT, 0]
    )
  if (via)
    tracks[via.eyes] = fmt(
      [
        [0, [SHUT, 0]],
        [shut, [SHUT, 0]],
        [shut + 1, [SHUT, 1], E.open],
        [shut + BLINK_OPEN_MS, [1, 1]],
        [reopen, [1, 1], E.close],
        [reopen + shut, [SHUT, 1]],
        [reopen + shut + 1, [SHUT, 0]],
      ],
      [SHUT, 0]
    )
  tracks[arriving] = fmt(
    [
      [0, [SHUT, 0]],
      [reopen + shut, [SHUT, 0]],
      [reopen + shut + 1, [SHUT, 1], E.open],
      [opened, [1, 1]],
    ],
    [1, 1]
  )
  if (head) tracks.head = toKeyframes([...head, [end, REST]], pose, end)
  return { duration: end, tracks }
}

// The slot holds one glyph at a time: the old one counter-twists into the nut and fades,
// then the new one pops in from it (a stroked one also draws itself). The outline opens its
// top corner as the … comes in and the ? pops in once it has; the ? goes with the … and the
// outline closes after it.
export const SWAP_OUT_MS = 140
export const SWAP_IN_MS = 220
export const SWAP_OUT_EASE = E.close
export const SWAP_IN_EASE = 'cubic-bezier(.3,1.35,.5,1)'
export const SWAP_DRAW_EASE = 'cubic-bezier(.2,.8,.2,1)'
export const swapOut = (from: Keyframe): Keyframe[] => [
  from,
  { opacity: 0, transform: 'rotate(-30deg) scale(0.4)' },
]
// A glyph still on its way out arrives from where it is; otherwise from the nut.
export const swapIn = (from: { transform: string; opacity: number }): Keyframe[] => [
  from.opacity > 0 ? from : { opacity: 0, transform: 'scale(0.4)' },
  { opacity: 1, transform: 'none' },
]
export const DRAW: Keyframe[] = [
  { strokeDasharray: '1 1', strokeDashoffset: 1 },
  { strokeDasharray: '1 1', strokeDashoffset: 0 },
]
