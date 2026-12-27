<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { AgentState } from './agentState'
import {
  ASK_OPENING,
  buildEyeChange,
  buildLoops,
  DRAW,
  EYE_SETS,
  MOTION_SETTLE_EASE,
  MOTION_SETTLE_MS,
  POSES,
  shownBy,
  SWAP_DRAW_EASE,
  SWAP_IN_EASE,
  SWAP_IN_MS,
  SWAP_OUT_EASE,
  SWAP_OUT_MS,
  swapIn,
  swapOut,
  TOGGLED,
  type BeatState,
  type EyeSet,
  type MotionTrack,
  type Pose,
} from './agentSymbolMotion'

const props = withDefaults(
  defineProps<{
    size?: number
    state?: AgentState
    /** Holds every animation where it is, e.g. while the symbol is faded out. */
    paused?: boolean
  }>(),
  { size: 18, state: 'rest', paused: false }
)

const glyphStroke = computed(() => (props.size <= 12 ? 2.1 : 1.6))
const faceStroke = computed(() => (props.size <= 12 ? 2.1 : 1.8))
const dotRadius = computed(() => (props.size <= 12 ? 1.05 : 0.9))
const askStroke = computed(() => (props.size <= 12 ? 1.8 : 1.3))

// Stroked glyphs draw themselves in; the filled wrench and … only pop.
const DRAWN: readonly MotionTrack[] = ['check', 'cross', 'question']
const isEyeSet = (name: MotionTrack): name is EyeSet => EYE_SETS.includes(name as EyeSet)
const showsIn = (pose: Pose, name: MotionTrack) =>
  !TOGGLED.includes(name) || shownBy(pose).includes(name)
const shows = (name: MotionTrack) => (showsIn(POSES[props.state], name) ? 1 : 0)

const root = ref<SVGSVGElement>()
let loops: ReturnType<typeof buildLoops> | null = null
let running: Animation[] = []
let reduceMotion: MediaQueryList | null = null

const parts = () => [...(root.value?.querySelectorAll<SVGElement>('[data-track]') ?? [])]
const track = (el: Element) => (el as SVGElement).dataset.track as MotionTrack
const capture = () =>
  parts().map((el) => {
    const style = getComputedStyle(el)
    const drawn = style.strokeDasharray
    return { el, transform: style.transform || 'none', opacity: style.opacity || '1', drawn }
  })
type Pos = ReturnType<typeof capture>[number]
type Role = 'leave' | 'arrive' | 'stay'

function stop() {
  running.forEach((a) => a.cancel())
  running = []
}
function start(el: Element, ...args: Parameters<Element['animate']>) {
  if (!el.animate) return
  const animation = el.animate(...args)
  if (props.paused || document.hidden) animation.pause()
  running.push(animation)
}
// A finished one-shot (a swap, a blink, a beat) must not replay on resume.
function syncPlayback() {
  const hold = props.paused || document.hidden
  running = running.filter((a) => a.playState !== 'finished')
  running.forEach((a) => (hold ? a.pause() : a.play()))
}

// Read off what is on screen, so a change mid-way goes on from there: a part the next
// pose shows that is not fully there arrives; one it hides that still shows leaves.
function roleOf({ el, opacity }: Pos, next: Pose): Role {
  const name = track(el)
  const shown = Number(opacity)
  if (!showsIn(next, name)) return shown > 0 ? 'leave' : 'stay'
  return shown < 1 && TOGGLED.includes(name) ? 'arrive' : 'stay'
}

// Every part but the arriving ones eases from where it was to where the next pose holds it
// still; a leaving one only straightens, keeping its opacity until it leaves. Returns how
// long that takes.
function settle(before: Pos[], roles: Map<Element, Role>): number {
  const moves = before
    .filter((p) => roles.get(p.el) !== 'arrive')
    .map(({ el, transform, opacity }) => {
      const rest = getComputedStyle(el)
      const leaving = roles.get(el) === 'leave'
      const to = {
        transform: rest.transform || 'none',
        opacity: leaving ? opacity : rest.opacity || '1',
      }
      return {
        el,
        leaving,
        from: { transform, opacity },
        to,
        moved: transform !== to.transform || opacity !== to.opacity,
      }
    })
  if (!moves.some((m) => m.moved)) return 0
  // A leaving part is held through the settle even when still, so it never blinks out.
  for (const { el, leaving, from, to, moved } of moves)
    if (moved || leaving)
      start(el, [from, to], { duration: MOTION_SETTLE_MS, easing: MOTION_SETTLE_EASE })
  return MOTION_SETTLE_MS
}

// The old glyph counter-twists into the nut; once it is gone the new one arrives. The ?
// goes with the old glyph and pops out once the new one is in.
function swapGlyphs(before: Pos[], roles: Map<Element, Role>, delay: number): number {
  let end = 0
  for (const { el, transform, opacity } of before) {
    const name = track(el)
    if (!TOGGLED.includes(name) || isEyeSet(name)) continue
    if (roles.get(el) === 'leave') {
      start(el, swapOut({ transform: delay ? 'none' : transform, opacity: Number(opacity) }), {
        duration: SWAP_OUT_MS,
        delay,
        easing: SWAP_OUT_EASE,
      })
      end = Math.max(end, delay + SWAP_OUT_MS)
    } else if (roles.get(el) === 'arrive') {
      const after = name === 'question' ? SWAP_OUT_MS + SWAP_IN_MS : SWAP_OUT_MS
      const timing = { duration: SWAP_IN_MS, delay: delay + after, fill: 'backwards' as const }
      start(el, swapIn({ transform, opacity: Number(opacity) }), {
        ...timing,
        easing: SWAP_IN_EASE,
      })
      if (DRAWN.includes(name)) start(el, DRAW, { ...timing, easing: SWAP_DRAW_EASE })
      end = Math.max(end, timing.delay + SWAP_IN_MS)
    }
  }
  return end
}

// The eyes change inside a blink; a watched ending also moves the head.
function changeEyes(
  before: Pos[],
  roles: Map<Element, Role>,
  next: Pose,
  delay: number,
  beat?: BeatState
): number {
  const sets = (role: Role) => [
    ...new Set(
      before
        .filter((p) => isEyeSet(track(p.el)) && roles.get(p.el) === role)
        .map((p) => track(p.el) as EyeSet)
    ),
  ]
  const leaving = sets('leave')
  if (!leaving.length && !sets('arrive').length) return 0
  const change = buildEyeChange(leaving, next.eyes, beat)
  // A set that starts hidden (arriving, or passed through) stays hidden through the
  // settle; one that starts shown, like the head, is left to its settle, so it goes on
  // from where it was.
  for (const el of parts()) {
    const keyframes = change.tracks[track(el)]
    const fill = keyframes?.[0]?.opacity === 0 ? 'backwards' : 'none'
    if (keyframes) start(el, keyframes, { duration: change.duration, delay, fill })
  }
  return delay + change.duration
}

// The outline opens its top corner for the ?. Either way it moves once the old slot glyph
// (and a leaving ?) is gone: opening while the … comes in, so the ? pops into the opening;
// closing once the ? has left.
const drawnIn = (pose: Pose) => (pose.asks ? ASK_OPENING : 1)
function changeOutline(before: Pos[], next: Pose, delay: number): number {
  const outline = before.find((p) => track(p.el) === 'outline')
  if (!outline) return 0
  // Read off the screen, so a change mid-way goes on from where it is.
  const from = parseFloat(outline.drawn)
  const to = drawnIn(next)
  if (from === to) return 0
  const timing = { duration: SWAP_IN_MS, delay: delay + SWAP_OUT_MS }
  start(outline.el, [{ strokeDasharray: `${from} 1` }, { strokeDasharray: `${to} 1` }], {
    ...timing,
    fill: 'backwards',
    easing: MOTION_SETTLE_EASE,
  })
  return timing.delay + SWAP_IN_MS
}

// A state's loop starts once everything the change set off has finished, so it never
// overrides an arrival or a blink.
function loop(state: AgentState, delay: number) {
  if (state === 'rest') return
  const { cycle, tracks } = (loops ??= buildLoops())[state]
  for (const el of parts()) {
    const keyframes = tracks[track(el)]
    if (keyframes) start(el, keyframes, { duration: cycle, delay, iterations: Infinity })
  }
}

// Mounting shows the state as it is; a change plays from wherever each part is. The beat
// reacts to watching the work end, not to an ending that just loaded.
function enter(state: AgentState, from?: AgentState) {
  const before = from ? capture() : []
  stop()
  if (reduceMotion?.matches) return
  const next = POSES[state]
  const roles = new Map(before.map((p) => [p.el, roleOf(p, next)]))
  const watched = from === 'working' || from === 'waiting'
  const beat = watched && (state === 'done' || state === 'failed') ? state : undefined
  const settled = settle(before, roles)
  const end = Math.max(
    settled,
    swapGlyphs(before, roles, settled),
    changeEyes(before, roles, next, settled, beat),
    changeOutline(before, next, settled)
  )
  loop(state, end)
}

const onReduceMotion = () => enter(props.state)

onMounted(() => {
  reduceMotion = window.matchMedia?.('(prefers-reduced-motion: reduce)') ?? null
  reduceMotion?.addEventListener?.('change', onReduceMotion)
  document.addEventListener('visibilitychange', syncPlayback)
  enter(props.state)
})
// Runs before the patch, so poses are read off the old state; the parts' static
// opacities then flip in the frame the change starts.
watch(
  () => props.state,
  (state, prev) => enter(state, prev)
)
watch(() => props.paused, syncPlayback)
onBeforeUnmount(() => {
  reduceMotion?.removeEventListener?.('change', onReduceMotion)
  document.removeEventListener('visibilitychange', syncPlayback)
  stop()
})
</script>

<template>
  <svg
    ref="root"
    xmlns="http://www.w3.org/2000/svg"
    :width="size"
    :height="size"
    viewBox="0 0 24 24"
    fill="none"
    aria-hidden="true"
    data-agent-symbol="pill-bot"
    :data-agent-state="state"
    class="agent-symbol"
  >
    <g data-track="head" class="agent-head">
      <path
        data-track="outline"
        d="M11.5 21H10.5C5.5 21 2.5 17.8 2.5 13V11C2.5 6.2 5.5 3 10.5 3H13.5C18.5 3 21.5 6.2 21.5 11"
        stroke="currentColor"
        :stroke-width="size <= 12 ? 1.8 : 1.4"
        stroke-linecap="round"
        pathLength="1"
        :style="{ strokeDasharray: `${drawnIn(POSES[state])} 1` }"
      />
      <g data-track="eyes">
        <rect
          v-for="x in [8.1, 13.7]"
          :key="x"
          data-track="lids"
          class="agent-eye"
          :style="{ opacity: shows('lids') }"
          :x="x"
          y="8.75"
          width="2.2"
          height="5.5"
          rx="1.1"
          fill="currentColor"
        />
        <g
          stroke="currentColor"
          :stroke-width="faceStroke"
          stroke-linecap="round"
          stroke-linejoin="round"
        >
          <path
            data-track="joy"
            class="agent-face"
            :style="{ opacity: shows('joy') }"
            d="M7.7 12.7Q9.2 8.9 10.7 12.7M13.3 12.7Q14.8 8.9 16.3 12.7"
          />
          <path
            data-track="sad"
            class="agent-face"
            :style="{ opacity: shows('sad') }"
            d="M7.8 10.9L9.2 12.7L10.6 10.9M13.4 10.9L14.8 12.7L16.2 10.9"
          />
          <path
            data-track="wince"
            class="agent-face"
            :style="{ opacity: shows('wince') }"
            d="M7.9 9.6L10.4 11.5L7.9 13.4M16.1 9.6L13.6 11.5L16.1 13.4"
          />
        </g>
      </g>
      <!-- …and something to ask, in the opening the outline makes for it. It tilts with the
           head, so the opening and the ? stay together. -->
      <path
        data-track="question"
        class="agent-ask"
        :style="{ opacity: shows('question') }"
        stroke="currentColor"
        :stroke-width="askStroke"
        stroke-linecap="round"
        stroke-linejoin="round"
        pathLength="1"
        d="M20.2 2.01C20.5 1.1 21.35 0.79 22.19 1.06C23.03 1.33 23.54 2.09 23.29 2.85C22.97 3.84 21.47 3.52 21.1 4.66M20.49 6.56L20.49 6.56"
      />
    </g>
    <path
      data-track="wrench"
      class="agent-wrench"
      data-agent-tool="wrench"
      :style="{ opacity: shows('wrench') }"
      d="M15.84 21.56L18.57 18.89C20.83 19.83 22.76 18.18 22.81 16.39Q22.77 16.2 22.59 16.06L22.29 15.72Q22.16 15.57 22.01 15.7L20.66 16.92Q20.51 17.05 20.38 16.91L19.08 15.46Q18.95 15.31 19.09 15.18L20.44 13.96Q20.59 13.83 20.46 13.69L20.15 13.35Q20.02 13.2 19.84 13.2C17.78 13.04 16.36 15.45 17.53 17.73L14.53 20.11A0.975 0.975 0 0 0 15.84 21.56Z"
      fill="currentColor"
    />
    <!-- Waiting's …: it has something to say. -->
    <g
      data-track="dots"
      class="agent-glyph"
      fill="currentColor"
      :style="{ opacity: shows('dots') }"
    >
      <circle
        v-for="(x, i) in [16.4, 19, 21.6]"
        :key="x"
        :data-track="`dot${i}`"
        class="agent-dot"
        :cx="x"
        cy="18.6"
        :r="dotRadius"
      />
    </g>
    <g
      stroke="currentColor"
      :stroke-width="glyphStroke"
      stroke-linecap="round"
      stroke-linejoin="round"
    >
      <path
        data-track="check"
        class="agent-glyph"
        :style="{ opacity: shows('check') }"
        pathLength="1"
        d="M15.3 17.7L17.4 19.8L21.3 15.7"
      />
      <path
        data-track="cross"
        class="agent-glyph agent-cross"
        :style="{ opacity: shows('cross') }"
        pathLength="1"
        d="M17.55 16.85L21.25 20.55M21.25 16.85L17.55 20.55"
      />
    </g>
  </svg>
</template>

<style scoped>
/* The ? reaches a hair past the viewBox's right edge as it rocks. */
.agent-symbol {
  overflow: visible;
}
.agent-head {
  transform-box: view-box;
  transform-origin: 12px 12px;
}
.agent-eye,
.agent-face,
.agent-dot {
  transform-box: fill-box;
  transform-origin: 50% 50%;
}
/* Every slot glyph turns and shrinks about the nut centre inside the wrench's jaw. */
.agent-wrench,
.agent-glyph {
  transform-box: view-box;
  transform-origin: 20.6px 15.4px;
}
/* The ? rocks on its dot, and pops out from it. */
.agent-ask {
  transform-box: view-box;
  transform-origin: 20.49px 6.56px;
}
/* Failure is the symbol's one accent. */
.agent-cross {
  stroke: hsl(var(--destructive));
}
</style>
