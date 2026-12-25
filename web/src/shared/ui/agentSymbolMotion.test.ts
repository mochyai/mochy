import { describe, expect, it } from 'vitest'
import {
  BLINK_CLOSE_MS,
  BLINK_OPEN_MS,
  buildAgentMotion,
  buildEyeChange,
  buildLoops,
  POSES,
  type EyeSet,
  type MotionTrack,
} from './agentSymbolMotion'
import { runStatusState } from '@/components/chat/agentState'

const motion = buildAgentMotion()
const tracks = Object.keys(motion) as (keyof typeof motion)[]
// Every number in a keyframe's transform, in order (angle; x, y; x, y, deg; scale).
const numbers = (kf: Keyframe | undefined) =>
  (String(kf?.transform).match(/-?\d+(\.\d+)?/g) ?? []).map(Number)
const first = (kf: Keyframe | undefined) => numbers(kf)[0] ?? NaN
// Scale tracks rest at 1, every other transform at 0.
const restOf = (track: string) => (['lids', 'joy', 'sad', 'wince'].includes(track) ? 1 : 0)
const spansInOrder = (frames: Keyframe[]) => {
  const offsets = frames.map((kf) => kf.offset as number)
  expect(offsets[0]).toBe(0)
  expect(offsets.at(-1)).toBe(1)
  offsets.slice(1).forEach((o, i) => expect(o).toBeGreaterThanOrEqual(offsets[i] ?? 0))
}

describe('agent symbol working motion', () => {
  it('builds all four transform tracks', () => {
    expect(tracks.sort()).toEqual(['eyes', 'head', 'lids', 'wrench'])
  })

  it.each(tracks)('%s keyframes span the whole loop in order', (track) => {
    spansInOrder(motion[track])
  })

  it.each(tracks)('%s starts and ends at rest so the loop is seamless', (track) => {
    const start = numbers(motion[track][0])
    expect(numbers(motion[track].at(-1))).toEqual(start)
    expect(start).toEqual(track === 'lids' ? [1] : start.map(() => 0))
  })

  it('keeps the wrench swing inside the measured collision-free range', () => {
    const angles = motion.wrench.map(first)
    expect(Math.max(...angles)).toBeLessThanOrEqual(24)
    expect(Math.min(...angles)).toBeGreaterThanOrEqual(-24)
    expect(Math.max(...angles)).toBeGreaterThan(0)
    expect(Math.min(...angles)).toBeLessThan(-15)
  })

  it('never closes or stretches the eyes beyond a blink', () => {
    const scales = motion.lids.map(first)
    expect(Math.min(...scales)).toBeGreaterThanOrEqual(0.1)
    expect(Math.max(...scales)).toBeLessThanOrEqual(1)
    expect(scales).toContain(0.1)
    expect(scales).toContain(0.8)
  })

  it('keeps eyes and head within the glyph', () => {
    // Eyes sit inside the head group: relative offset peaks at gaze 1.3 + head 0.52 when sweeping across.
    for (const kf of motion.eyes)
      numbers(kf).forEach((v) => expect(Math.abs(v)).toBeLessThanOrEqual(1.85))
    for (const kf of motion.head) {
      const [x = NaN, y = NaN, r = NaN] = numbers(kf)
      expect(Math.abs(x)).toBeLessThanOrEqual(0.6)
      expect(Math.abs(y)).toBeLessThanOrEqual(0.6)
      expect(Math.abs(r)).toBeLessThanOrEqual(2)
    }
  })

  it('gives every keyframe an easing', () => {
    for (const track of tracks) motion[track].forEach((kf) => expect(kf.easing).toBeTruthy())
  })
})

describe('agent symbol waiting motion', () => {
  const { waiting, working } = buildLoops()
  const entries = Object.entries(waiting.tracks) as [MotionTrack, Keyframe[]][]

  it('is the working loop for working, and moves the …, the ? but never the wrench for waiting', () => {
    expect(working.tracks).toEqual(motion)
    expect(Object.keys(waiting.tracks).sort()).toEqual([
      'dot0',
      'dot1',
      'dot2',
      'eyes',
      'head',
      'lids',
      'question',
    ])
  })

  it.each(entries)('%s spans the loop and starts and ends at rest', (track, frames) => {
    spansInOrder(frames)
    expect(numbers(frames[0])).toEqual(numbers(frames.at(-1)))
    numbers(frames[0]).forEach((v) => expect(v).toBe(restOf(track)))
    frames.forEach((kf) => expect(kf.easing).toBeTruthy())
  })

  it('looks up toward the ? within the head, and cocks the head a little toward it', () => {
    for (const kf of waiting.tracks.eyes!) {
      const [x = NaN, y = NaN] = numbers(kf)
      expect(x).toBeGreaterThanOrEqual(0)
      expect(y).toBeLessThanOrEqual(0)
      expect(Math.hypot(x, y)).toBeLessThanOrEqual(0.85)
    }
    expect(Math.max(...waiting.tracks.eyes!.map(first))).toBeGreaterThan(0)
    const tilts = waiting.tracks.head!.map((kf) => numbers(kf)[2] ?? NaN)
    expect(Math.max(...tilts)).toBeGreaterThan(0)
    expect(Math.max(...tilts.map(Math.abs))).toBeLessThanOrEqual(4)
    // Rocking on its dot, the ? keeps clear of the outline's cut end: measured 2.08 at rest,
    // 2.78 at +10° and 1.87 at −3° (the wrench sits 1.99 off it).
    const bob = waiting.tracks.question!.map(first)
    expect(Math.max(...bob)).toBeLessThanOrEqual(10)
    expect(Math.min(...bob)).toBeGreaterThanOrEqual(-3)
  })

  it('springs the ? on its dot as the head cocks, and again, lighter, as it straightens', () => {
    const head = waiting.tracks.head!
    const tilt = (kf: Keyframe) => numbers(kf)[2] ?? NaN
    // The head starts turning from its last level keyframe before the tilt, and starts
    // back from its last tilted one.
    const turns = head[head.findIndex((kf) => tilt(kf) !== 0) - 1]?.offset as number
    const straightens = head.findLast((kf) => tilt(kf) !== 0)?.offset as number
    const bob = waiting.tracks.question!
    // Swings of the ? as [offset, angle] peaks, split into the two springs.
    const peaks = bob.filter((kf) => first(kf) !== 0).map((kf) => [kf.offset as number, first(kf)])
    const firstSpring = peaks.filter(([o]) => o! <= straightens)
    const second = peaks.filter(([o]) => o! > straightens)
    expect(firstSpring.length).toBeGreaterThanOrEqual(3)
    expect(second.length).toBeGreaterThanOrEqual(3)
    // It lags: the head is already on its way when the ? starts to swing.
    expect(firstSpring[0]![0]).toBeGreaterThan(turns)
    const reach = (ps: number[][]) => Math.max(...ps.map(([, a]) => Math.abs(a!)))
    expect(reach(second)).toBeLessThan(reach(firstSpring))
    // Each spring rings down: every swing smaller than the one before, alternating side.
    for (const spring of [firstSpring, second])
      spring.slice(1).forEach(([, a], i) => {
        expect(Math.abs(a!)).toBeLessThan(Math.abs(spring[i]![1]!))
        expect(Math.sign(a!)).toBe(-Math.sign(spring[i]![1]!))
      })
  })

  it('murmurs its … left to right, then looks up at the ? as it bobs', () => {
    const start = (frames: Keyframe[]) => frames.find((kf) => first(kf) !== 0)?.offset as number
    const dots = [waiting.tracks.dot0!, waiting.tracks.dot1!, waiting.tracks.dot2!]
    const starts = dots.map(start)
    expect(starts).toEqual([...starts].sort((a, b) => a - b))
    expect(new Set(starts).size).toBe(3)
    const lookUp = start(waiting.tracks.eyes!)
    const lastHopEnds = dots[2]!.find((kf, i) => i > 1 && first(kf) === 0)?.offset as number
    expect(lookUp).toBeGreaterThanOrEqual(lastHopEnds)
    expect(start(waiting.tracks.question!)).toBeGreaterThan(lookUp)
    // A small hop, upward only.
    for (const frames of dots)
      frames.forEach((kf) => {
        expect(first(kf)).toBeLessThanOrEqual(0)
        expect(first(kf)).toBeGreaterThanOrEqual(-0.8)
      })
  })
})

describe('agent symbol done and failed loops', () => {
  const loops = buildLoops()
  it.each([
    ['done', ['head', 'joy']],
    ['failed', ['eyes', 'head', 'sad']],
  ] as const)('%s moves only %j', (state, moving) => {
    expect(Object.keys(loops[state].tracks).sort()).toEqual(moving)
  })

  it.each(['done', 'failed'] as const)(
    '%s spans its loop, starts and ends at rest, and only transforms',
    (state) => {
      for (const [track, frames] of Object.entries(loops[state].tracks)) {
        spansInOrder(frames)
        expect(numbers(frames[0])).toEqual(numbers(frames.at(-1)))
        numbers(frames[0]).forEach((v) => expect(v).toBe(restOf(track)))
        frames.forEach((kf) => {
          expect(kf.easing).toBeTruthy()
          // Opacity is the eye change's; a loop composited above it must not override it.
          expect(kf).not.toHaveProperty('opacity')
        })
      }
    }
  )

  it.each(['done', 'failed'] as const)(
    'keeps %s gentler than the work: smaller head moves, mostly still',
    (state) => {
      const { cycle, tracks } = loops[state]
      expect(cycle).toBeGreaterThan(buildLoops().waiting.cycle)
      for (const kf of tracks.head!) {
        const [x = NaN, y = NaN, r = NaN] = numbers(kf)
        expect(Math.abs(x)).toBeLessThanOrEqual(0.4)
        expect(Math.abs(y)).toBeLessThanOrEqual(0.4)
        expect(Math.abs(r)).toBeLessThanOrEqual(2.5)
      }
      // At rest for at least half of the loop.
      const offsets = tracks.head!.map((kf) => kf.offset as number)
      const still = offsets.reduce(
        (sum, o, i) =>
          i &&
          numbers(tracks.head![i]).every((v) => v === 0) &&
          numbers(tracks.head![i - 1]).every((v) => v === 0)
            ? sum + o - (offsets[i - 1] ?? 0)
            : sum,
        0
      )
      expect(still).toBeGreaterThanOrEqual(0.5)
    }
  )

  it('hops twice on done, the second lighter, the ^^ squashing as each lands', () => {
    const head = loops.done.tracks.head!
    // The hop is straight up and down; the sway tilts.
    const lifts = head
      .filter((kf) => numbers(kf)[2] === 0)
      .map((kf) => [kf.offset as number, numbers(kf)[1] ?? NaN] as const)
    const hops = lifts.filter(([, y]) => y < -0.2)
    expect(hops).toHaveLength(2)
    expect(Math.abs(hops[1]![1])).toBeLessThan(Math.abs(hops[0]![1]))
    // A small crouch before the first hop and after each.
    expect(lifts.filter(([, y]) => y > 0).length).toBeGreaterThanOrEqual(2)
    const squash = loops.done.tracks.joy!.filter((kf) => first(kf) < 0.9 && first(kf) > 0.8)
    expect(squash.length).toBeGreaterThanOrEqual(3)
  })

  it('droops the v v aside while failed sighs, never toward the ✕', () => {
    for (const kf of loops.failed.tracks.eyes!) {
      const [x = NaN, y = NaN] = numbers(kf)
      expect(x).toBeLessThanOrEqual(0)
      expect(y).toBeGreaterThanOrEqual(0)
      expect(Math.hypot(x, y)).toBeLessThanOrEqual(0.5)
    }
  })
})

describe('agent symbol eye changes', () => {
  const plain = BLINK_CLOSE_MS + BLINK_OPEN_MS
  const opacityAt = (frames: Keyframe[] | undefined, offset: number) =>
    Number([...(frames ?? [])].reverse().find((kf) => (kf.offset as number) <= offset)?.opacity)

  it('changes eyes inside one blink: the leaving set closes, then the next opens', () => {
    const { duration, tracks } = buildEyeChange(['lids'], 'joy')
    expect(duration).toBe(plain)
    expect(Object.keys(tracks).sort()).toEqual(['joy', 'lids'])
    expect(tracks.lids?.[0]).toMatchObject({ opacity: 1, transform: 'scaleY(1)' })
    expect(tracks.lids?.at(-1)).toMatchObject({ opacity: 0 })
    expect(tracks.joy?.[0]).toMatchObject({ opacity: 0 })
    expect(tracks.joy?.at(-1)).toMatchObject({ opacity: 1, transform: 'scaleY(1)' })
  })

  it.each([
    [['lids'], 'joy', undefined],
    [['lids'], 'joy', 'done'],
    [['lids'], 'sad', 'failed'],
    // A new run while the failure beat's >< shows.
    [['wince'], 'lids', undefined],
  ] as const)('%j → %s (beat %s): never two sets shown at once', (leaving, arriving, beat) => {
    const { tracks } = buildEyeChange([...leaving], arriving, beat)
    const sets = Object.keys(tracks).filter((k) => k !== 'head') as EyeSet[]
    const offsets = [...new Set(sets.flatMap((k) => tracks[k]!.map((kf) => kf.offset as number)))]
    for (const o of offsets)
      expect(sets.reduce((sum, k) => sum + opacityAt(tracks[k], o), 0)).toBeLessThanOrEqual(1)
    Object.values(tracks).forEach((frames) => spansInOrder(frames))
  })

  it('passes through >< on the way into v v when the work fails, and moves the head', () => {
    const { duration, tracks } = buildEyeChange(['lids'], 'sad', 'failed')
    expect(Object.keys(tracks).sort()).toEqual(['head', 'lids', 'sad', 'wince'])
    expect(tracks.wince?.some((kf) => kf.opacity === 1 && first(kf) === 1)).toBe(true)
    expect(tracks.wince?.at(-1)).toMatchObject({ opacity: 0 })
    // >< holds long enough to read before it closes into v v.
    const shown = tracks.wince!.filter((kf) => kf.opacity === 1).map((kf) => kf.offset as number)
    expect((Math.max(...shown) - Math.min(...shown)) * duration).toBeGreaterThanOrEqual(600)
    for (const kf of [tracks.head?.[0], tracks.head?.at(-1)])
      numbers(kf).forEach((v) => expect(v).toBe(0))
  })

  it('hops on done without passing through another expression', () => {
    const { tracks } = buildEyeChange(['lids'], 'joy', 'done')
    expect(Object.keys(tracks).sort()).toEqual(['head', 'joy', 'lids'])
    const lifts = tracks.head!.map((kf) => numbers(kf)[1] ?? NaN)
    expect(Math.min(...lifts)).toBeLessThan(0)
  })
})

describe('agent states', () => {
  it('gives each state its pose: one slot glyph, one set of eyes, a ? only to ask', () => {
    expect(POSES).toEqual({
      rest: { glyph: 'wrench', eyes: 'lids', asks: false },
      working: { glyph: 'wrench', eyes: 'lids', asks: false },
      waiting: { glyph: 'dots', eyes: 'lids', asks: true },
      done: { glyph: 'check', eyes: 'joy', asks: false },
      failed: { glyph: 'cross', eyes: 'sad', asks: false },
    })
  })

  it.each([
    ['running', 'working'],
    ['succeeded', 'done'],
    ['failed', 'failed'],
    ['interrupted', 'failed'],
    ['cancelled', 'rest'],
    [undefined, 'rest'],
  ] as const)('reads a %s run as %s', (status, state) => {
    expect(runStatusState(status)).toBe(state)
  })
})
