import { mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import AgentSymbol from './AgentSymbol.vue'
import {
  ASK_OPENING,
  BLINK_CLOSE_MS,
  BLINK_OPEN_MS,
  buildEyeChange,
  DONE_CYCLE_MS,
  FAILED_CYCLE_MS,
  MOTION_CYCLE_MS,
  MOTION_SETTLE_MS,
  SWAP_IN_MS,
  SWAP_OUT_MS,
  WAITING_CYCLE_MS,
} from './agentSymbolMotion'
import type { AgentState } from './agentState'

type FakeAnimation = {
  target: Element
  keyframes: Keyframe[]
  options: KeyframeAnimationOptions
  playState: AnimationPlayState
  cancel: ReturnType<typeof vi.fn>
  pause: ReturnType<typeof vi.fn>
  play: ReturnType<typeof vi.fn>
}

let created: FakeAnimation[] = []
const live = () => created.filter((a) => !a.cancel.mock.calls.length)
const loops = () => live().filter((a) => a.options.iterations === Infinity)
const settles = () => live().filter((a) => a.options.duration === MOTION_SETTLE_MS)
const trackOf = (a: FakeAnimation) => (a.target as SVGElement).dataset.track
const tracks = (list: FakeAnimation[]) => [...new Set(list.map(trackOf))].sort()
const GLYPH_TRACKS = ['wrench', 'dots', 'check', 'cross']
const SWAPPED = [...GLYPH_TRACKS, 'question']
const swapsOut = () =>
  live().filter((a) => a.options.duration === SWAP_OUT_MS && SWAPPED.includes(trackOf(a)!))
// The pop of each arrival; a stroked glyph also runs a draw alongside.
const swapsIn = () =>
  live().filter(
    (a) =>
      a.options.duration === SWAP_IN_MS &&
      SWAPPED.includes(trackOf(a)!) &&
      !('strokeDashoffset' in (a.keyframes[0] ?? {}))
  )
const draws = () => live().filter((a) => 'strokeDashoffset' in (a.keyframes[0] ?? {}))
const outlineChanges = () => live().filter((a) => trackOf(a) === 'outline')
const drawnOf = (wrapper: ReturnType<typeof mount>) =>
  wrapper.get('[data-track="outline"]').attributes('style')
// The eye change: one span shared by the eye sets and, in a beat, the head.
const PLAIN_BLINK_MS = BLINK_CLOSE_MS + BLINK_OPEN_MS
const eyeChanges = (duration: number) =>
  live().filter((a) => a.options.duration === duration && !a.options.iterations)
const oneShotEnd = () =>
  Math.max(
    0,
    ...live()
      .filter((a) => !a.options.iterations)
      .map((a) => Number(a.options.delay ?? 0) + Number(a.options.duration))
  )
const opacityOf = (wrapper: ReturnType<typeof mount>, name: string) =>
  wrapper.get(`[data-track="${name}"]`).attributes('style')

// A part mid-animation reads as moved; once its animations are cancelled it reads at rest.
const MOVED = 'matrix(0.9, 0.3, -0.3, 0.9, 0, 0)'
function fakeStyle(el: Element) {
  const animated = live().some((a) => a.target === el)
  const style = (el as SVGElement).style
  const inline = style?.opacity
  return {
    transform: animated ? MOVED : 'none',
    opacity: inline !== undefined && inline !== '' ? inline : '1',
    strokeDasharray: style?.strokeDasharray ?? '',
  } as CSSStyleDeclaration
}

function setReducedMotion(reduce: boolean) {
  const listeners: (() => void)[] = []
  const media = {
    get matches() {
      return reduce
    },
    addEventListener: (_: string, cb: () => void) => listeners.push(cb),
    removeEventListener: vi.fn(),
  }
  window.matchMedia = vi.fn().mockReturnValue(media) as unknown as typeof window.matchMedia
  return (next: boolean) => {
    reduce = next
    listeners.forEach((cb) => cb())
  }
}

function setHidden(hidden: boolean) {
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden })
  document.dispatchEvent(new Event('visibilitychange'))
}

beforeEach(() => {
  created = []
  setReducedMotion(false)
  Element.prototype.animate = function (keyframes, options) {
    const anim: FakeAnimation = {
      target: this,
      keyframes: keyframes as Keyframe[],
      options: options as KeyframeAnimationOptions,
      playState: 'running',
      cancel: vi.fn(),
      pause: vi.fn(),
      play: vi.fn(),
    }
    created.push(anim)
    return anim as unknown as Animation
  }
  vi.spyOn(window, 'getComputedStyle').mockImplementation(fakeStyle)
})

afterEach(() => {
  vi.restoreAllMocks()
  setHidden(false)
  delete (Element.prototype as Partial<Element>).animate
})

const mountIn = (state: AgentState, props: Record<string, unknown> = {}) =>
  mount(AgentSymbol, { props: { size: 19, state, ...props } })

describe('AgentSymbol poses', () => {
  it('renders the rebalanced static glyph with the wrench in its slot by default', () => {
    const wrapper = mount(AgentSymbol, { props: { size: 19 } })
    expect(wrapper.get('[data-agent-tool="wrench"]').attributes('d')).toMatch(/^M15\.84 21\.56/)
    expect(wrapper.findAll('rect')).toHaveLength(2)
    expect(opacityOf(wrapper, 'wrench')).toContain('opacity: 1')
    for (const other of ['dots', 'question', 'check', 'cross', 'joy', 'sad', 'wince'])
      expect(opacityOf(wrapper, other)).toContain('opacity: 0')
    expect(created).toHaveLength(0)
    wrapper.unmount()
  })

  it.each([
    ['rest', 'wrench', 'lids', false],
    ['working', 'wrench', 'lids', false],
    ['waiting', 'dots', 'lids', true],
    ['done', 'check', 'joy', false],
    ['failed', 'cross', 'sad', false],
  ] as const)('%s shows the %s, %s eyes, the ? %s', (state, seated, eyes, asks) => {
    const wrapper = mountIn(state)
    for (const name of GLYPH_TRACKS)
      expect(opacityOf(wrapper, name)).toContain(`opacity: ${name === seated ? 1 : 0}`)
    // >< only ever shows inside the failure beat.
    for (const name of ['lids', 'joy', 'sad', 'wince'])
      wrapper
        .findAll(`[data-track="${name}"]`)
        .forEach((el) =>
          expect(el.attributes('style')).toContain(`opacity: ${name === eyes ? 1 : 0}`)
        )
    expect(opacityOf(wrapper, 'question')).toContain(`opacity: ${asks ? 1 : 0}`)
    // The outline opens its top corner only for the ?.
    expect(drawnOf(wrapper)).toContain(`stroke-dasharray: ${asks ? ASK_OPENING : 1} 1`)
    expect(wrapper.attributes('data-agent-state')).toBe(state)
    wrapper.unmount()
  })

  it('draws waiting’s … as three dots in the slot, and its ? in the outline’s opening', () => {
    const wrapper = mountIn('waiting')
    expect(wrapper.findAll('[data-track="dots"] circle')).toHaveLength(3)
    // Inside the head: tilting, it carries the opening and the ? together.
    expect(wrapper.find('[data-track="head"] [data-track="question"]').exists()).toBe(true)
    expect(wrapper.find('[data-track="head"] [data-track="outline"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('marks the failure glyph as the symbol’s one accent', () => {
    const wrapper = mountIn('failed')
    expect(wrapper.get('[data-track="cross"]').classes()).toContain('agent-cross')
    expect(wrapper.get('[data-track="check"]').classes()).not.toContain('agent-cross')
    wrapper.unmount()
  })
})

describe('AgentSymbol loops', () => {
  it('rests still: no loop', () => {
    const wrapper = mountIn('rest')
    expect(created).toHaveLength(0)
    wrapper.unmount()
  })

  it('loops the wrench, head, gaze and both eyes on one shared cycle while working', () => {
    const wrapper = mountIn('working')
    expect(loops()).toHaveLength(5)
    loops().forEach((a) => expect(a.options.duration).toBe(MOTION_CYCLE_MS))
    expect(tracks(loops())).toEqual(['eyes', 'head', 'lids', 'wrench'])
    wrapper.unmount()
  })

  it('loops the …’s dots, the ?, head, gaze and eyes while waiting, never the wrench', () => {
    const wrapper = mountIn('waiting')
    loops().forEach((a) => expect(a.options.duration).toBe(WAITING_CYCLE_MS))
    expect(tracks(loops())).toEqual(['dot0', 'dot1', 'dot2', 'eyes', 'head', 'lids', 'question'])
    wrapper.unmount()
  })

  it.each([
    ['done', DONE_CYCLE_MS, ['head', 'joy']],
    ['failed', FAILED_CYCLE_MS, ['eyes', 'head', 'sad']],
  ] as const)(
    'keeps %s moving a little, even when it just loaded: no beat, only its loop',
    (state, cycle, moving) => {
      const wrapper = mountIn(state)
      expect(created.every((a) => a.options.iterations === Infinity)).toBe(true)
      loops().forEach((a) => {
        expect(a.options.duration).toBe(cycle)
        expect(a.options.delay).toBe(0)
      })
      expect(tracks(loops())).toEqual(moving)
      wrapper.unmount()
    }
  )

  it.each([8, 10])('still moves at the %spx avatar-corner size', (size) => {
    const wrapper = mountIn('working', { size })
    expect(loops()).toHaveLength(5)
    wrapper.unmount()
  })

  it('keeps a single loop when only the size changes', async () => {
    const wrapper = mountIn('working')
    await wrapper.setProps({ size: 10 })
    expect(loops()).toHaveLength(5)
    wrapper.unmount()
  })
})

describe('AgentSymbol transitions', () => {
  it('eases every moved part back to rest when work stops, keeping the wrench seated', async () => {
    const wrapper = mountIn('working')
    const before = [...loops()]
    await wrapper.setProps({ state: 'rest' })
    before.forEach((a) => expect(a.cancel).toHaveBeenCalled())
    expect(settles()).toHaveLength(5)
    settles().forEach((a) =>
      expect(a.keyframes).toEqual([
        { transform: MOVED, opacity: '1' },
        { transform: 'none', opacity: '1' },
      ])
    )
    expect(swapsOut()).toHaveLength(0)
    expect(eyeChanges(PLAIN_BLINK_MS)).toHaveLength(0)
    expect(loops()).toHaveLength(0)
    wrapper.unmount()
  })

  it.each([
    ['done', 'check', 'joy', ['head', 'joy', 'lids']],
    ['failed', 'cross', 'sad', ['head', 'lids', 'sad', 'wince']],
  ] as const)(
    'working → %s: settles, swaps in the %s, plays the beat into %s eyes, then loops',
    async (state, seated, eyes, beatTracks) => {
      const wrapper = mountIn('working')
      await wrapper.setProps({ state })
      expect(opacityOf(wrapper, seated)).toContain('opacity: 1')
      expect(opacityOf(wrapper, 'wrench')).toContain('opacity: 0')
      // Everything settles first; the wrench and the plain eyes only straighten, still visible.
      expect(tracks(settles())).toEqual(['eyes', 'head', 'lids', 'wrench'])
      settles()
        .filter((a) => trackOf(a) === 'wrench')
        .forEach((a) =>
          expect(a.keyframes).toEqual([
            { transform: MOVED, opacity: '1' },
            { transform: 'none', opacity: '1' },
          ])
        )
      // Then the wrench leaves from rest, and only once it is gone does the new glyph arrive.
      expect(tracks(swapsOut())).toEqual(['wrench'])
      swapsOut().forEach((a) => {
        expect(a.options.delay).toBe(MOTION_SETTLE_MS)
        expect(a.keyframes[0]).toMatchObject({ transform: 'none' })
      })
      expect(tracks(swapsIn())).toEqual([seated])
      swapsIn().forEach((a) => {
        expect(a.options.fill).toBe('backwards')
        expect(a.options.delay).toBe(MOTION_SETTLE_MS + SWAP_OUT_MS)
      })
      expect(tracks(draws())).toEqual([seated])
      // The beat changes the eyes after the settle; the arriving set stays hidden until then.
      const change = buildEyeChange(['lids'], eyes, state)
      const beat = eyeChanges(change.duration)
      expect(tracks(beat)).toEqual([...beatTracks])
      beat.forEach((a) => {
        expect(a.options.delay).toBe(MOTION_SETTLE_MS)
        // Only a set that starts hidden holds its first frame through the settle; the plain
        // eyes and the head settle first, so they go on from wherever they were.
        expect(a.options.fill).toBe(['head', 'lids'].includes(trackOf(a)!) ? 'none' : 'backwards')
      })
      beat
        .filter((a) => trackOf(a) === eyes)
        .forEach((a) => expect(a.keyframes[0]).toMatchObject({ opacity: 0 }))
      // The state's own loop starts once all of that has finished.
      expect(oneShotEnd()).toBe(MOTION_SETTLE_MS + change.duration)
      expect(loops().length).toBeGreaterThan(0)
      loops().forEach((a) => expect(a.options.delay).toBe(oneShotEnd()))
      wrapper.unmount()
    }
  )

  it('waiting → done: the … and the ? leave together, and the beat plays: the work was watched to its end', async () => {
    const wrapper = mountIn('waiting')
    await wrapper.setProps({ state: 'done' })
    expect(tracks(swapsOut())).toEqual(['dots', 'question'])
    swapsOut().forEach((a) => {
      expect(a.options.delay).toBe(MOTION_SETTLE_MS)
      expect(a.keyframes.at(-1)).toMatchObject({ opacity: 0 })
    })
    expect(opacityOf(wrapper, 'question')).toContain('opacity: 0')
    expect(tracks(eyeChanges(buildEyeChange(['lids'], 'joy', 'done').duration))).toContain('head')
    wrapper.unmount()
  })

  it('leaves the outline closed between states that do not ask', async () => {
    const wrapper = mountIn('working')
    await wrapper.setProps({ state: 'done' })
    await wrapper.setProps({ state: 'failed' })
    expect(outlineChanges()).toHaveLength(0)
    wrapper.unmount()
  })

  it('rest → done (an ending that just loaded) swaps the glyph and blinks into ^^ at once, without the beat', async () => {
    const wrapper = mountIn('rest')
    await wrapper.setProps({ state: 'done' })
    expect(settles()).toHaveLength(0)
    expect(tracks(swapsOut())).toEqual(['wrench'])
    swapsOut().forEach((a) => expect(a.options.delay).toBe(0))
    swapsIn().forEach((a) => expect(a.options.delay).toBe(SWAP_OUT_MS))
    const blink = eyeChanges(PLAIN_BLINK_MS)
    expect(tracks(blink)).toEqual(['joy', 'lids'])
    blink.forEach((a) => expect(a.options.delay).toBe(0))
    loops().forEach((a) => expect(a.options.delay).toBe(SWAP_OUT_MS + SWAP_IN_MS))
    wrapper.unmount()
  })

  it.each([
    [8, 'done', ['head', 'joy', 'lids']],
    [19, 'done', ['head', 'joy', 'lids']],
    [8, 'failed', ['head', 'lids', 'sad', 'wince']],
    [19, 'failed', ['head', 'lids', 'sad', 'wince']],
  ] as const)(
    'at %spx too, working → %s plays the whole beat: %j',
    async (size, state, changed) => {
      const wrapper = mountIn('working', { size })
      await wrapper.setProps({ state })
      const eyes = state === 'done' ? 'joy' : 'sad'
      const change = buildEyeChange(['lids'], eyes, state)
      expect(tracks(eyeChanges(change.duration))).toEqual([...changed])
      expect(tracks(swapsIn())).toEqual([state === 'done' ? 'check' : 'cross'])
      expect(loops().length).toBeGreaterThan(0)
      wrapper.unmount()
    }
  )

  it('working → waiting: the … arrives in the slot, then the ? pops out, and the loop waits for it', async () => {
    const wrapper = mountIn('working')
    await wrapper.setProps({ state: 'waiting' })
    expect(tracks(swapsOut())).toEqual(['wrench'])
    expect(tracks(swapsIn())).toEqual(['dots', 'question'])
    const at = (name: string) => swapsIn().find((a) => trackOf(a) === name)!.options.delay
    expect(at('dots')).toBe(MOTION_SETTLE_MS + SWAP_OUT_MS)
    expect(at('question')).toBe(MOTION_SETTLE_MS + SWAP_OUT_MS + SWAP_IN_MS)
    swapsIn().forEach((a) => expect(a.options.fill).toBe('backwards'))
    // The ? is stroked: it draws itself. The … is filled: it only pops.
    expect(tracks(draws())).toEqual(['question'])
    // The outline opens as the … comes in, so the opening is there when the ? pops in.
    const [opening] = outlineChanges()
    expect(opening?.keyframes).toEqual([
      { strokeDasharray: '1 1' },
      { strokeDasharray: `${ASK_OPENING} 1` },
    ])
    expect(opening?.options).toMatchObject({
      delay: MOTION_SETTLE_MS + SWAP_OUT_MS,
      duration: SWAP_IN_MS,
      fill: 'backwards',
    })
    // The plain eyes stay: no blink.
    expect(eyeChanges(PLAIN_BLINK_MS)).toHaveLength(0)
    loops().forEach((a) =>
      expect(a.options.delay).toBe(MOTION_SETTLE_MS + SWAP_OUT_MS + 2 * SWAP_IN_MS)
    )
    wrapper.unmount()
  })

  it('waiting → working: the … and the ? go, the outline closes after them, and the wrench comes back', async () => {
    const wrapper = mountIn('waiting')
    await wrapper.setProps({ state: 'working' })
    expect(tracks(swapsOut())).toEqual(['dots', 'question'])
    expect(tracks(swapsIn())).toEqual(['wrench'])
    const [closing] = outlineChanges()
    expect(closing?.keyframes).toEqual([
      { strokeDasharray: `${ASK_OPENING} 1` },
      { strokeDasharray: '1 1' },
    ])
    // Holding open until the ? has left.
    expect(closing?.options).toMatchObject({
      delay: MOTION_SETTLE_MS + SWAP_OUT_MS,
      fill: 'backwards',
    })
    expect(drawnOf(wrapper)).toContain('stroke-dasharray: 1 1')
    expect(tracks(loops())).toEqual(['eyes', 'head', 'lids', 'wrench'])
    wrapper.unmount()
  })

  it('a new run from done blinks back to plain eyes, brings the wrench back and restarts work', async () => {
    const wrapper = mountIn('working')
    await wrapper.setProps({ state: 'done' })
    const before = live()
    await wrapper.setProps({ state: 'working' })
    before.forEach((a) => expect(a.cancel).toHaveBeenCalled())
    expect(tracks(swapsOut())).toEqual(['check'])
    expect(tracks(swapsIn())).toEqual(['wrench'])
    // The wrench is filled: it pops in without drawing.
    expect(draws()).toHaveLength(0)
    expect(tracks(eyeChanges(PLAIN_BLINK_MS))).toEqual(['joy', 'lids'])
    expect(tracks(loops())).toEqual(['eyes', 'head', 'lids', 'wrench'])
    wrapper.unmount()
  })

  it('a change mid-blink settles the eyes from where they are before they close', async () => {
    const wrapper = mountIn('working')
    await wrapper.setProps({ state: 'done' })
    // The plain eyes, still settling and not yet closed: no frame of the change covers that.
    const lids = live().filter((a) => trackOf(a) === 'lids')
    const settle = lids.find((a) => a.options.duration === MOTION_SETTLE_MS)
    const close = lids.find((a) => a.options.duration !== MOTION_SETTLE_MS)
    expect(settle?.keyframes[0]).toMatchObject({ transform: MOVED })
    expect(close?.options.fill).toBe('none')
    expect(close?.options.delay).toBe(MOTION_SETTLE_MS)
    wrapper.unmount()
  })

  it('a change while the outline is opening closes it from where it is', async () => {
    const wrapper = mountIn('working')
    await wrapper.setProps({ state: 'waiting' })
    // Read the outline half-way open.
    vi.mocked(window.getComputedStyle).mockImplementation((el) =>
      (el as SVGElement).dataset.track === 'outline'
        ? ({
            transform: 'none',
            opacity: '1',
            strokeDasharray: '0.9px, 1px',
          } as CSSStyleDeclaration)
        : fakeStyle(el)
    )
    await wrapper.setProps({ state: 'working' })
    expect(outlineChanges()[0]?.keyframes[0]).toEqual({ strokeDasharray: '0.9 1' })
    wrapper.unmount()
  })

  it('a change mid-swap continues from where each glyph is', async () => {
    const wrapper = mountIn('working')
    await wrapper.setProps({ state: 'done' })
    await wrapper.setProps({ state: 'rest' })
    // The check, still arriving, straightens from its current pose and keeps its opacity.
    const [hold] = settles().filter((a) => trackOf(a) === 'check')
    expect(hold?.keyframes).toEqual([
      { transform: MOVED, opacity: '1' },
      { transform: 'none', opacity: '1' },
    ])
    expect(swapsOut().map(trackOf)).toEqual(['check'])
    wrapper.unmount()
  })

  it('a glyph called back while still leaving returns from where it is', async () => {
    const wrapper = mountIn('working')
    await wrapper.setProps({ state: 'done' })
    // Read the wrench mid-exit: half faded, part-way into the nut.
    vi.mocked(window.getComputedStyle).mockImplementation((el) =>
      (el as SVGElement).dataset.track === 'wrench'
        ? ({ transform: MOVED, opacity: '0.5' } as CSSStyleDeclaration)
        : fakeStyle(el)
    )
    await wrapper.setProps({ state: 'working' })
    const [back] = swapsIn()
    expect(trackOf(back!)).toBe('wrench')
    expect(back!.keyframes[0]).toEqual({ transform: MOVED, opacity: 0.5 })
    wrapper.unmount()
  })
})

describe('AgentSymbol playback', () => {
  it('shows each state statically under reduced motion and reacts when the preference changes', async () => {
    const change = setReducedMotion(true)
    const wrapper = mountIn('working')
    expect(created).toHaveLength(0)
    await wrapper.setProps({ state: 'done' })
    expect(created).toHaveLength(0)
    expect(opacityOf(wrapper, 'check')).toContain('opacity: 1')
    expect(opacityOf(wrapper, 'joy')).toContain('opacity: 1')
    await wrapper.setProps({ state: 'working' })
    change(false)
    expect(loops()).toHaveLength(5)
    const running = [...loops()]
    change(true)
    running.forEach((a) => expect(a.cancel).toHaveBeenCalled())
    wrapper.unmount()
  })

  it('holds everything while paused and resumes it, including a change made while paused', async () => {
    const wrapper = mountIn('working', { paused: true })
    loops().forEach((a) => expect(a.pause).toHaveBeenCalled())
    await wrapper.setProps({ state: 'done' })
    const beat = eyeChanges(buildEyeChange(['lids'], 'joy', 'done').duration)
    expect(beat.length).toBeGreaterThan(0)
    beat.forEach((a) => expect(a.pause).toHaveBeenCalled())
    await wrapper.setProps({ paused: false })
    beat.forEach((a) => expect(a.play).toHaveBeenCalled())
    wrapper.unmount()
  })

  it('pauses while the tab is hidden and resumes when shown', () => {
    const wrapper = mountIn('working')
    setHidden(true)
    loops().forEach((a) => expect(a.pause).toHaveBeenCalled())
    setHidden(false)
    loops().forEach((a) => expect(a.play).toHaveBeenCalled())
    wrapper.unmount()
  })

  it('does not replay a finished beat or swap when the tab comes back', async () => {
    const wrapper = mountIn('working')
    await wrapper.setProps({ state: 'done' })
    const oneShots = live().filter((a) => !a.options.iterations)
    oneShots.forEach((a) => (a.playState = 'finished'))
    setHidden(true)
    setHidden(false)
    oneShots.forEach((a) => expect(a.play).not.toHaveBeenCalled())
    wrapper.unmount()
  })

  it('cancels everything on unmount and ignores later visibility changes', () => {
    const wrapper = mountIn('working')
    const running = [...loops()]
    wrapper.unmount()
    running.forEach((a) => expect(a.cancel).toHaveBeenCalled())
    const pauses = running.map((a) => a.pause.mock.calls.length)
    setHidden(true)
    expect(running.map((a) => a.pause.mock.calls.length)).toEqual(pauses)
  })

  it('renders statically where the Web Animations API is missing', async () => {
    delete (Element.prototype as Partial<Element>).animate
    const wrapper = mountIn('working')
    await wrapper.setProps({ state: 'failed' })
    expect(opacityOf(wrapper, 'cross')).toContain('opacity: 1')
    expect(opacityOf(wrapper, 'sad')).toContain('opacity: 1')
    wrapper.unmount()
  })
})
