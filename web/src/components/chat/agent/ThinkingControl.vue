<script setup lang="ts">
// How hard the next reply thinks: a lightbulb whose colour reads the level, opening a slider
// over the levels the chosen model takes. The card's bulb switches to auto, where the model
// decides, and back to the level the thumb rests on. Inline, the card stands in the page by
// itself (an Agent's settings), with no button and no popover.
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { t } from '@/shared/i18n'
import { Lightbulb, LightbulbAuto, LightbulbOff, RotateCcw } from '@/shared/icons'
import ThinkingSparks from './ThinkingSparks.vue'
import {
  AUTO,
  OFF,
  defaultThinking,
  thinkingLevels,
  thinkingWithin,
  type ThinkingLevel,
} from '@/features/agent/thinking'

const thinking = defineModel<ThinkingLevel>({ required: true })
const open = defineModel<boolean>('open', { default: false })
const props = defineProps<{
  /** The levels the chosen model takes; undefined while unknown, when every level is offered. */
  supported?: readonly ThinkingLevel[]
  /** The chosen model's name, under the level. */
  modelName?: string
  /** The card alone, laid in the page, always open. */
  inline?: boolean
}>()

const root = ref<HTMLElement>()
const button = ref<HTMLButtonElement>()
const slider = ref<HTMLElement>()
const card = ref<HTMLElement>()
const offered = computed(() => props.supported ?? thinkingLevels)
const isAuto = computed(() => thinking.value === AUTO && !!offered.value.length)
// Under auto the thumb rests on the last level chosen, which the bulb switches back to.
const remembered = ref(thinking.value === AUTO ? defaultThinking : thinking.value)
watch(thinking, (t) => {
  if (t !== AUTO) remembered.value = t
})
// What the model answers the choice with, as the request will be moved to it.
const shown = computed(() => thinkingWithin(remembered.value, offered.value))
// The track holds the model's own levels, evenly from end to end: its strongest always at the
// right, whatever it is called. A model with none keeps the whole ladder, out of reach.
const ladder = computed(() => (offered.value.length ? offered.value : thinkingLevels))
const notch = (level: ThinkingLevel) => ladder.value.indexOf(level)
const lastNotch = computed(() => ladder.value.length - 1)
const place = (level: ThinkingLevel) => (lastNotch.value ? notch(level) / lastNotch.value : 1)
const notchAt = (fraction: number) =>
  ladder.value[Math.round(fraction * lastNotch.value)] ?? shown.value
const isOff = computed(() => !isAuto.value && shown.value === OFF)
// Sparks stream back from the thumb, more and faster the further along it is. None when off,
// under auto, or for a model with no levels.
const sparking = computed(() => !isOff.value && !isAuto.value && !!offered.value.length)
// Violet at the right end only: any model's strongest level, whatever it is called.
const atTop = computed(
  () => !!offered.value.length && !isAuto.value && !isOff.value && place(shown.value) === 1
)
// The level by the word that is sent.
const title = computed(() => (isAuto.value ? AUTO : shown.value))
const spoken = computed(() =>
  offered.value.length
    ? t('chatUi.thinking.titleWithLevel', { level: title.value })
    : t('chatUi.thinking.titleFixed')
)
const bulbLabel = computed(() =>
  isAuto.value
    ? t('chatUi.thinking.toggleFromAuto', { level: shown.value })
    : t('chatUi.thinking.toggleToAuto', { level: shown.value })
)

// A click toggles the slider; from the keyboard it opens with the track focused, for its arrows.
// The parent may hold `open`, so it reads the new state only after it renders.
function toggle(event: MouseEvent) {
  const opening = !open.value
  open.value = opening
  if (opening && event.detail === 0) nextTick(() => slider.value?.focus())
}

// Reaching Ultra says what it costs for a moment, where the model name sits.
const ultraNote = ref(false)
let ultraTimer: ReturnType<typeof setTimeout> | undefined
function choose(level: ThinkingLevel) {
  if (level === 'max' && (shown.value !== 'max' || isAuto.value)) {
    clearTimeout(ultraTimer)
    ultraNote.value = true
    ultraTimer = setTimeout(() => (ultraNote.value = false), 2400)
  }
  if (level !== 'max') ultraNote.value = false
  thinking.value = level
}
// The bulb: auto, or back to the level the thumb rests on.
function toggleAuto() {
  if (isAuto.value) choose(shown.value)
  else {
    ultraNote.value = false
    thinking.value = AUTO
  }
}
let sliding = false
function slideTo(event: PointerEvent) {
  const box = slider.value?.getBoundingClientRect()
  if (!box?.width || !offered.value.length) return
  // The thumb's centre runs between the track's ends, inset by half the track's height.
  const inset = box.height / 2
  choose(
    notchAt(Math.min(1, Math.max(0, (event.clientX - box.left - inset) / (box.width - 2 * inset))))
  )
}
// A press on the track is a drag, never the start of a text selection, which would otherwise
// sweep up the page as the pointer leaves it, even on a track it cannot move; a track that
// can move takes focus.
function startSlide(event: PointerEvent) {
  if (event.button !== 0) return
  event.preventDefault()
  if (!offered.value.length) return
  pointerFocus.value = true
  slider.value?.focus({ preventScroll: true })
  sliding = true
  ;(event.currentTarget as HTMLElement).setPointerCapture(event.pointerId)
  slideTo(event)
}
function moveSlide(event: PointerEvent) {
  if (sliding) slideTo(event)
}
function endSlide() {
  sliding = false
}
// Focus a press gave shows no ring; the first key brings it back.
const pointerFocus = ref(false)
// Arrows step through the model's levels.
function stepThinking(event: KeyboardEvent) {
  pointerFocus.value = false
  const levels = offered.value
  if (!levels.length) return
  const at = levels.indexOf(shown.value)
  const to = {
    ArrowLeft: Math.max(0, at - 1),
    ArrowDown: Math.max(0, at - 1),
    ArrowRight: Math.min(levels.length - 1, at + 1),
    ArrowUp: Math.min(levels.length - 1, at + 1),
    Home: 0,
    End: levels.length - 1,
  }[event.key]
  if (to === undefined) return
  event.preventDefault()
  const nextLevel = levels[to]
  if (nextLevel !== undefined) choose(nextLevel)
}

// Back to the level used where none was chosen, as the model takes it: high, else its nearest.
const resetTo = computed(() => thinkingWithin(defaultThinking, offered.value))
function resetThinking() {
  ultraNote.value = false
  thinking.value = resetTo.value
}
const atDefault = computed(() => !isAuto.value && shown.value === resetTo.value)

// The card stands centred over the button, unless that would cross the screen's edge: then it
// keeps a gutter from that edge. Its offset is from the control's left, where it is anchored.
const gutter = 14
function placeCard() {
  const el = card.value
  const at = root.value?.getBoundingClientRect()
  const from = button.value?.getBoundingClientRect()
  if (!el || !at || !from) return
  const width = el.getBoundingClientRect().width
  const centred = from.left + from.width / 2 - width / 2
  const left = Math.max(gutter, Math.min(centred, window.innerWidth - gutter - width))
  el.style.left = `${left - at.left}px`
}
// The popover's own listeners; the inline card has nothing to place or close.
if (!props.inline) {
  watch(card, placeCard, { flush: 'post' })
  window.addEventListener('resize', placeCard)
  document.addEventListener('click', outside)
  document.addEventListener('keydown', escape)
  document.addEventListener('pointerdown', pressed, true)
}

// A click closes the card only if its press was outside too: a drag released past the card
// ends in a click out there.
let pressInside = false
function pressed(e: PointerEvent) {
  pressInside = !!root.value?.contains(e.target as Node)
}
function outside(e: MouseEvent) {
  const inside = pressInside
  pressInside = false
  if (!inside && !root.value?.contains(e.target as Node)) open.value = false
}
// Escape closes it, handing focus back to the button if it was inside.
function escape(e: KeyboardEvent) {
  if (e.key !== 'Escape' || !open.value) return
  // Consumed: closing this is not the first press of the double-Esc stop.
  e.preventDefault()
  const inside = root.value?.contains(document.activeElement)
  open.value = false
  if (inside) button.value?.focus()
}
onBeforeUnmount(() => {
  clearTimeout(ultraTimer)
  document.removeEventListener('click', outside)
  document.removeEventListener('keydown', escape)
  document.removeEventListener('pointerdown', pressed, true)
  window.removeEventListener('resize', placeCard)
})
</script>
<template>
  <div ref="root" class="thinking-control">
    <button
      v-if="!inline"
      ref="button"
      type="button"
      data-testid="thinking"
      class="thinking-button"
      :class="{
        'is-off': isOff,
        'is-top': atTop,
        'is-unsupported': !offered.length,
      }"
      :aria-expanded="open"
      aria-haspopup="true"
      :aria-label="spoken"
      :title="spoken"
      @click="toggle"
    >
      <component
        :is="isAuto ? LightbulbAuto : isOff && offered.length ? LightbulbOff : Lightbulb"
        :size="16"
      />
    </button>
    <Transition name="agent-popover" :css="!inline">
      <div
        v-if="open || inline"
        ref="card"
        :class="inline ? 'thinking-inline' : 'thinking-popover workspace-popover'"
        data-testid="thinking-section"
        role="group"
        :aria-label="t('chatUi.thinking.aria')"
      >
        <div class="thinking-head">
          <button
            type="button"
            class="thinking-icon"
            data-testid="thinking-auto"
            :class="{
              'is-off': isOff || !offered.length,
              'is-ultra': atTop,
              'is-auto': isAuto,
            }"
            :aria-pressed="isAuto"
            :aria-label="bulbLabel"
            :title="bulbLabel"
            :disabled="!offered.length"
            @click="toggleAuto"
          >
            <component :is="isAuto ? LightbulbAuto : isOff ? LightbulbOff : Lightbulb" :size="16" />
          </button>
          <div class="thinking-title">
            <strong
              data-testid="thinking-title"
              :class="{ 'is-ultra': atTop, 'is-off': isOff || !offered.length }"
              aria-live="polite"
              >{{ title }}</strong
            >
            <span v-if="ultraNote" class="thinking-sub" data-testid="thinking-ultra-note">{{
              t('chatUi.thinking.quotaHint')
            }}</span>
            <span v-else-if="isAuto" class="thinking-sub truncate" data-testid="thinking-model">{{
              modelName
                ? t('chatUi.thinking.autoByModel', { model: modelName })
                : t('chatUi.thinking.autoByGenericModel')
            }}</span>
            <span v-else class="thinking-sub truncate" data-testid="thinking-model">{{
              modelName || '--'
            }}</span>
          </div>
          <button
            type="button"
            class="thinking-reset"
            data-testid="thinking-reset"
            :aria-label="t('chatUi.thinking.resetDefault', { level: resetTo })"
            :title="t('chatUi.thinking.resetDefault', { level: resetTo })"
            :disabled="atDefault || !offered.length"
            @click="resetThinking"
          >
            <RotateCcw :size="14" />
          </button>
        </div>
        <!-- One control for the whole track: a press or drag lands on the nearest notch,
             arrows step between them. -->
        <div
          ref="slider"
          class="thinking-track"
          :class="{ 'is-off': isOff, 'is-top': atTop, 'is-auto': isAuto }"
          role="slider"
          data-testid="thinking-slider"
          :tabindex="offered.length ? 0 : -1"
          :aria-label="offered.length ? t('chatUi.thinking.aria') : t('chatUi.thinking.ariaFixed')"
          :aria-disabled="!offered.length"
          :aria-valuemin="0"
          :aria-valuemax="lastNotch"
          :aria-valuenow="notch(shown)"
          :aria-valuetext="
            isAuto ? t('chatUi.thinking.autoValueText', { auto: AUTO, level: shown }) : shown
          "
          :data-pointer="pointerFocus || undefined"
          :style="{ '--thinking-at': place(shown) }"
          @pointerdown="startSlide"
          @pointermove="moveSlide"
          @pointerup="endSlide"
          @lostpointercapture="endSlide"
          @pointercancel="endSlide"
          @keydown="stepThinking"
          @blur="pointerFocus = false"
        >
          <span
            v-for="level in ladder"
            :key="level"
            class="thinking-notch"
            :data-level="level"
            :style="{ '--notch': place(level) }"
            aria-hidden="true"
          ></span>
          <span class="thinking-fill" aria-hidden="true">
            <ThinkingSparks :at="place(shown)" :active="sparking" />
          </span>
          <span class="thinking-thumb" aria-hidden="true"></span>
        </div>
        <p v-if="!offered.length" class="thinking-note">{{ t('chatUi.thinking.unsupported') }}</p>
      </div>
    </Transition>
  </div>
</template>
<style scoped>
/* A number, so the track can animate it: the thumb's place, 0 at the left end to 1 at the right. */
@property --thinking-at {
  syntax: '<number>';
  inherits: true;
  initial-value: 0;
}
.thinking-control {
  position: relative;
}
/* The lightbulb reads the level: grey and struck through when off, the slider's blue while it
   thinks, its violet at the model's strongest. */
.thinking-button {
  display: grid;
  place-items: center;
  padding: 6px;
  border-radius: 50%;
  cursor: pointer;
  color: var(--thinking-ink);
  background: color-mix(in oklch, var(--thinking) 12%, transparent);
  transition:
    color 200ms ease,
    background-color 200ms ease;
}
.thinking-button.is-top {
  color: var(--thinking-ultra-ink);
  background: color-mix(in oklch, var(--thinking-ultra-mid) 14%, transparent);
}
.thinking-button.is-off,
.thinking-button.is-unsupported {
  color: var(--ink-2);
  background: hsl(var(--background) / 0.4);
}
.thinking-button:disabled {
  cursor: default;
  opacity: 0.5;
}
.thinking-popover {
  position: absolute;
  bottom: 100%;
  left: 0;
  z-index: 120;
  width: 256px;
  max-width: calc(100vw - 28px);
  margin-bottom: 12px;
  padding: 12px;
  overflow: hidden;
  border-radius: 12px;
}
/* Laid in a settings page: the popover's card, flat on the page's fill. */
.thinking-inline {
  padding: 12px;
  border-radius: 12px;
  background: var(--fill-1);
}
.thinking-inline .thinking-icon:hover:not(:disabled),
.thinking-inline .thinking-reset:hover:not(:disabled) {
  background: var(--fill-2);
}
.thinking-head {
  display: grid;
  grid-template-columns: 28px minmax(0, 1fr) 28px;
  align-items: center;
  margin-bottom: 12px;
}
/* The bulb heads the card and is the auto switch: auto's A, tinted, while the model decides. */
.thinking-icon {
  display: grid;
  place-items: center;
  justify-self: center;
  width: 28px;
  height: 28px;
  border-radius: 999px;
  color: var(--thinking-ink);
  cursor: pointer;
  transition:
    color 200ms ease,
    background-color 200ms ease;
}
.thinking-icon:hover:not(:disabled) {
  background: var(--fill-1);
}
.thinking-icon:disabled {
  cursor: default;
}
.thinking-icon:focus-visible {
  outline: 2px solid var(--mark);
}
.thinking-icon.is-auto {
  background: color-mix(in oklch, var(--thinking) 14%, transparent);
}
.thinking-icon.is-off {
  color: var(--ink-2);
}
.thinking-icon.is-ultra {
  color: var(--thinking-ultra-ink);
}
.thinking-title {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 2px;
  min-width: 0;
}
.thinking-title strong {
  font-family: var(--font-mono);
  font-size: var(--text-sm);
  font-weight: 500;
  line-height: var(--text-sm--line-height);
  color: var(--thinking-ink);
}
.thinking-title strong.is-ultra {
  background: linear-gradient(90deg, var(--thinking-ink), var(--thinking-ultra-ink));
  -webkit-background-clip: text;
  background-clip: text;
  color: transparent;
}
/* Grey when off, as the bulb, and for a model with no levels. */
.thinking-title strong.is-off {
  color: var(--ink-2);
}
.thinking-sub {
  max-width: 100%;
  font-size: 11px;
  line-height: 16px;
  color: var(--ink-2);
}
.thinking-reset {
  display: grid;
  place-items: center;
  justify-self: center;
  width: 28px;
  height: 28px;
  border-radius: 999px;
  color: var(--ink-2);
  cursor: pointer;
  transition:
    color 200ms ease,
    background-color 200ms ease,
    opacity 200ms ease;
}
.thinking-reset:hover:not(:disabled) {
  background: var(--fill-1);
  color: var(--ink);
}
.thinking-reset:disabled {
  opacity: 0.35;
  cursor: default;
}
.thinking-note {
  margin-top: 8px;
  font-size: 11px;
  text-align: center;
  color: var(--ink-2);
}
/* The pill's groove, with a 24px thumb inset 2px: the thumb's left edge runs over
   [2px, 100% - 26px], so a notch's centre sits at 14px + f · (100% - 28px). */
.thinking-track {
  position: relative;
  /* The sparks' canvas and the fill's gradient are the track's width (cqw). */
  container-type: inline-size;
  height: 28px;
  border-radius: 999px;
  background: var(--track);
  box-shadow: var(--elev-well);
  cursor: pointer;
  touch-action: none;
  user-select: none;
  outline: none;
  /* The thumb, the fill's end and the sparks all follow this one place as it animates, so they
     move as one and settle together. */
  transition: --thinking-at var(--motion-pop-duration) var(--motion-pop);
}
/* A model with no thinking setting: the choice stays where it was, out of reach. */
.thinking-track[aria-disabled='true'] {
  cursor: default;
  opacity: 0.45;
  filter: saturate(0.3);
}
/* Focus rings only for the keyboard: a press focuses the track for its arrows, and the ring
   then waits for the first key. Drawn here rather than left to :focus-visible, which a key on
   a track focused by a press does not bring back. */
.thinking-track:focus:not([data-pointer]) {
  outline: 2px solid var(--mark);
  outline-offset: 2px;
}
.thinking-track[data-pointer] {
  outline: none;
}
.thinking-notch {
  position: absolute;
  top: 50%;
  left: calc(14px + var(--notch) * (100% - 28px));
  width: 4px;
  height: 4px;
  margin: -2px 0 0 -2px;
  border-radius: 50%;
  background: hsl(var(--muted-foreground) / 0.45);
  /* Another model's notches move to their places with the thumb. */
  transition: left var(--motion-pop-duration) var(--motion-pop);
}
/* Filled up to the thumb in the slider's blue, none for off. */
.thinking-fill {
  position: absolute;
  inset: 0 auto 0 0;
  width: calc(28px + var(--thinking-at) * (100% - 28px));
  overflow: hidden;
  border-radius: inherit;
  background: var(--thinking);
  transition: opacity var(--motion-fade-duration) var(--motion-fade);
}
/* At the model's strongest level deep blue runs into violet, laid the track's width so it is
   the same gradient however far the fill has moved; it fades in there and out elsewhere. */
.thinking-fill::before {
  content: '';
  position: absolute;
  inset: 0 auto 0 0;
  width: 100cqw;
  background: linear-gradient(
    90deg,
    var(--thinking-ultra-from),
    var(--thinking-ultra-mid) 70%,
    var(--thinking-ultra-to)
  );
  opacity: 0;
  transition: opacity var(--motion-fade-duration) var(--motion-fade);
}
.thinking-track.is-top .thinking-fill::before {
  opacity: 1;
}
.thinking-track.is-off .thinking-fill {
  opacity: 0;
}
/* Under auto the slider rests: the fill thins to a trace, the thumb keeps the last level. */
.thinking-track.is-auto .thinking-fill {
  opacity: 0.18;
}
.thinking-track.is-auto .thinking-thumb {
  opacity: 0.55;
}
.thinking-thumb {
  position: absolute;
  top: 2px;
  left: calc(2px + var(--thinking-at) * (100% - 28px));
  width: 24px;
  height: 24px;
  border-radius: 50%;
  background: #fff;
  box-shadow:
    var(--elev-contact),
    0 0 0 0.5px var(--line);
  transition: opacity var(--motion-fade-duration) var(--motion-fade);
}
@media (prefers-reduced-motion: reduce) {
  .thinking-button,
  .thinking-icon,
  .thinking-thumb,
  .thinking-track,
  .thinking-fill,
  .thinking-fill::before,
  .thinking-notch {
    transition: none;
  }
}
</style>
