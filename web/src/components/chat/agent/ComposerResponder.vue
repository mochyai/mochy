<script setup lang="ts">
// Who answers the next turn: one pill names it, sliding it switches Agent/Chat, and its
// menu shows the containment: Agent presets, then the model the current preset uses.
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { t } from '@/shared/i18n'
import { MessageSquare, ChevronUp, Loader2, RotateCcw } from '@/shared/icons'
import type { ModelCapabilityLike } from '@/shared/models/imageCapabilities'
import AgentSymbol from '@/shared/ui/AgentSymbol.vue'
import ModelAvatar from '../ModelAvatar.vue'
import ComposerResponderMenu from './ComposerResponderMenu.vue'
import {
  TEMPORARY_ID,
  willAgentSwitchAutoFallback,
} from '@/features/agent/composables/useAgentSession'
import type { WorkMode } from '@/features/agent/sessionTypes'
import { responderAvatars } from '@/features/chat/utils/responders'
import {
  layoutSize,
  sharedSpring,
  type SharedSpring,
  type SpringOwner,
} from '@/shared/motion/sharedSpring'
const model = defineModel<string>('model', { required: true })
const props = defineProps<{
  activeId: string
  currentName: string
  mode: WorkMode
  modified: boolean
  models: ({ id: string; name: string } & ModelCapabilityLike)[]
  instances: { id: string; name: string; status: string; model: string }[]
  /** Why the pill can't be used now; a frosted veil over it says so in place of text. */
  state?: 'loading' | 'failed'
  /** The settings entry's text: it names what it opens. */
  settingsLabel: string
}>()
const emit = defineEmits<{
  retry: []
  select: [id: string]
  save: []
  reset: []
  'mode-change': [mode: WorkMode]
  'open-settings': []
}>()
const open = ref(false)
const root = ref<HTMLElement>()
const thumb = ref<HTMLButtonElement>()
const menu = ref<InstanceType<typeof ComposerResponderMenu>>()
const chosen = computed(() => props.models.find((m) => m.id === model.value))
const agentTargetModel = computed(() => {
  if (props.activeId !== TEMPORARY_ID) {
    const saved = props.instances.find((i) => i.id === props.activeId)
    if (saved) return props.models.find((m) => m.id === saved.model)
  }
  return chosen.value
})
const agentAutoSwitch = computed(
  () => props.mode === 'chat' && willAgentSwitchAutoFallback(agentTargetModel.value, props.models)
)
// The pill's avatar is the next reply's sender, by the message sender's rule. With no model
// chosen there is no sender yet: an empty slot with the mode's icon in gray, like the label.
const avatars = computed(() =>
  responderAvatars([{ mode: props.mode, model: model.value, agent_id: props.activeId }])
)
// A saved preset is named by the preset; the temporary agent is just this model with
// default abilities, so the model name says more than "临时 Agent".
const label = computed(() => {
  if (!chosen.value) return ''
  return props.mode === 'agent' && props.activeId !== TEMPORARY_ID
    ? props.currentName
    : chosen.value.name
})
// Nothing chosen yet invites a choice; a model that is gone, or none to pick, reads "--".
const emptyLabel = computed(() =>
  props.models.length && !model.value ? t('chatUi.responder.selectModel') : '--'
)
const spokenLabel = computed(() => {
  if (label.value) return label.value
  if (!props.models.length) return t('chatUi.responder.noModels')
  return model.value
    ? t('chatUi.responder.modelUnavailable')
    : t('chatUi.responder.noModelSelected')
})
let pointerStart: number | null = null
let pointerX = 0
let dragged = false
const dragOffset = ref(0)
const slideDistance = 22
const dragProgress = computed(() => Math.abs(dragOffset.value) / slideDistance)
const dragPeekMode = computed<WorkMode>(() => (props.mode === 'agent' ? 'chat' : 'agent'))
const glass = ref<HTMLElement>()
const modeEffect = ref<{ mode: WorkMode; progress: number } | null>(null)
let effectTimer: ReturnType<typeof setTimeout> | undefined
function revealMode(mode: WorkMode, progress = 0) {
  clearTimeout(effectTimer)
  modeEffect.value = { mode, progress }
  // Repeated switches restart the effect without replacing the glass or its icon.
  nextTick(() =>
    glass.value?.getAnimations?.({ subtree: true }).forEach((effect) => {
      effect.currentTime = 0
    })
  )
  effectTimer = setTimeout(() => {
    modeEffect.value = null
  }, 650)
}
watch(
  () => props.mode,
  (mode) => {
    open.value = false
    if (modeEffect.value?.mode !== mode) revealMode(mode)
    dragOffset.value = 0
  }
)
// The pill eases to its label's width whenever what it shows changes (a pick, the mode, a
// rename on save, the unsaved-changes dot), on the layout spring: from the width on screen
// and its speed, so a change mid-motion bends it instead of restarting it. At rest the width
// is the natural one again.
const reduceMotion = window.matchMedia('(prefers-reduced-motion: reduce)')
const widthOwner: SpringOwner = {
  onRest: () => {
    if (thumb.value) thumb.value.style.width = ''
  },
}
// The width last laid out, read before a content change lays the pill out anew.
let paintedWidth: number | undefined
let sizes: ResizeObserver | undefined
let contents: MutationObserver | undefined
let widthSpring: SharedSpring | undefined
function followWidth(button: HTMLElement) {
  if (paintedWidth === undefined || reduceMotion.matches || props.state === 'loading') return
  const moving = button.style.width
  button.style.width = ''
  const to = layoutSize(button).width
  button.style.width = moving || `${paintedWidth}px`
  widthSpring = sharedSpring(button, 'width')
  widthSpring.to({ width: to }, widthOwner, { width: paintedWidth })
}
// Lifting the loading veil may hydrate the label in the same render tick; snap directly to
// the natural width without launching a spring so adjacent controls never shift under clicks.
watch(
  () => props.state,
  (next, prev) => {
    if (prev === 'loading' && next !== 'loading') {
      contents?.takeRecords()
      widthSpring?.release?.(widthOwner)
      const button = thumb.value
      if (button) {
        button.style.width = ''
        paintedWidth = layoutSize(button).width
      }
    } else if (next === 'loading') {
      contents?.takeRecords()
      widthSpring?.release?.(widthOwner)
      if (thumb.value) thumb.value.style.width = ''
    }
  },
  { flush: 'post' }
)
onMounted(() => {
  const button = thumb.value
  if (!button) return
  sizes = new ResizeObserver(() => {
    paintedWidth = layoutSize(button).width
  })
  sizes.observe(button)
  contents = new MutationObserver(() => followWidth(button))
  contents.observe(button, { childList: true, characterData: true, subtree: true })
})
function changeMode(mode: WorkMode) {
  open.value = false
  if (mode !== props.mode) emit('mode-change', mode)
}
function startDrag(event: PointerEvent) {
  if (event.button !== 0) return
  clearTimeout(effectTimer)
  modeEffect.value = null
  pointerStart = pointerX = event.clientX
  dragged = false
  ;(event.currentTarget as HTMLElement).setPointerCapture(event.pointerId)
}
function moveDrag(event: PointerEvent) {
  if (pointerStart === null) return
  pointerX = event.clientX
  const delta = pointerX - pointerStart
  if (Math.abs(delta) > 5) dragged = true
  dragOffset.value =
    props.mode === 'agent'
      ? Math.max(0, Math.min(slideDistance, delta))
      : Math.max(-slideDistance, Math.min(0, delta))
}
// Chrome can drop the capture before the release and hand pointerup to whatever lies under
// the pointer, so losing the capture ends the slide too, where the pointer last moved to.
function endDrag() {
  if (pointerStart === null) return
  const delta = pointerX - pointerStart
  pointerStart = null
  if (Math.abs(dragOffset.value) > 14) {
    const mode = delta > 0 ? 'chat' : 'agent'
    revealMode(mode, dragProgress.value)
    changeMode(mode)
  }
  dragOffset.value = 0
}
function cancelDrag() {
  pointerStart = null
  dragOffset.value = 0
  dragged = false
}
// Clicking the pill never changes mode; it opens the menu, as the model pill does. Only a
// pointer's click follows a slide; Enter or Space (detail 0) always opens it.
function clickThumb(event: MouseEvent) {
  if (event.detail === 0 || !dragged) open.value = !open.value
  dragged = false
}
function select(id: string) {
  open.value = false
  emit('select', id)
}
function chooseModel(id: string) {
  open.value = false
  model.value = id
}
function save() {
  open.value = false
  emit('save')
}
function reset() {
  open.value = false
  emit('reset')
}
function openSettings() {
  open.value = false
  emit('open-settings')
}
// A click closes the menu only if its press was outside too: a drag released past the
// popover ends in a click out there, and a page-switch button unmounts before document click.
let pressInside = false
function pressed(e: PointerEvent) {
  pressInside = !!root.value && e.composedPath().includes(root.value)
}
function outside(e: MouseEvent) {
  const inside = pressInside
  pressInside = false
  if (!inside && (!root.value || !e.composedPath().includes(root.value))) open.value = false
}
function escape(e: KeyboardEvent) {
  if (e.key !== 'Escape' || !open.value) return
  // Consumed: closing this is not the first press of the double-Esc stop.
  e.preventDefault()
  if (menu.value?.back()) return
  const hadFocus = !!root.value?.contains(document.activeElement)
  open.value = false
  if (hadFocus) thumb.value?.focus()
}
document.addEventListener('pointerdown', pressed, true)
document.addEventListener('click', outside)
document.addEventListener('keydown', escape)
onBeforeUnmount(() => {
  widthSpring?.release?.(widthOwner)
  sizes?.disconnect()
  contents?.disconnect()
  clearTimeout(effectTimer)
  document.removeEventListener('pointerdown', pressed, true)
  document.removeEventListener('click', outside)
  document.removeEventListener('keydown', escape)
})
</script>
<template>
  <div ref="root" class="composer-responder">
    <div
      class="responder-track"
      :class="{ 'is-chat': mode === 'chat', 'is-dragging': dragOffset !== 0 }"
    >
      <!-- Under a veil the pill itself is out of reach, keyboard included. -->
      <fieldset class="contents" :disabled="!!state">
        <button
          type="button"
          class="track-icon track-agent"
          :aria-label="t('chatUi.responder.switchToAgent')"
          :title="
            agentAutoSwitch
              ? t('chatUi.responder.switchToAgentAuto')
              : t('chatUi.responder.switchToAgent')
          "
          :tabindex="mode === 'chat' ? 0 : -1"
          @click="changeMode('agent')"
        >
          <AgentSymbol :size="14" aria-hidden="true" />
        </button>
        <button
          type="button"
          class="track-icon track-chat"
          :aria-label="t('chatUi.responder.switchToChat')"
          :title="t('chatUi.responder.switchToChat')"
          :tabindex="mode === 'agent' ? 0 : -1"
          @click="changeMode('chat')"
        >
          <MessageSquare :size="13" aria-hidden="true" />
        </button>
        <div
          class="responder-thumb-wrap glass-thumb"
          :style="{
            transform: `translateX(${(mode === 'chat' ? slideDistance : 0) + dragOffset}px)`,
          }"
        >
          <button
            ref="thumb"
            type="button"
            data-testid="responder"
            class="responder-thumb"
            :aria-expanded="open"
            aria-haspopup="listbox"
            :aria-label="
              t('chatUi.responder.selectResponderAria', {
                mode: mode === 'agent' ? 'Agent' : 'Chat',
                label: spokenLabel,
              })
            "
            :title="
              mode === 'agent'
                ? t('chatUi.responder.agentSwipeTitle')
                : t('chatUi.responder.chatSwipeTitle')
            "
            @click="clickThumb"
            @pointerdown="startDrag"
            @pointermove="moveDrag"
            @pointerup="endDrag"
            @lostpointercapture="endDrag"
            @pointercancel="cancelDrag"
            @keydown.left.prevent="changeMode('agent')"
            @keydown.right.prevent="changeMode('chat')"
          >
            <ModelAvatar
              v-if="chosen"
              :avatars="avatars"
              size="message"
              class="thumb-avatar shrink-0"
            />
            <span v-else class="thumb-avatar thumb-empty" data-testid="responder-empty">
              <component
                :is="mode === 'agent' ? AgentSymbol : MessageSquare"
                :size="mode === 'agent' ? 15 : 14"
              />
            </span>
            <span
              data-testid="responder-label"
              class="responder-label truncate"
              :class="{ 'is-empty': !label }"
              >{{ label || emptyLabel }}</span
            >
            <span
              v-if="mode === 'agent' && modified"
              class="modified-dot"
              :aria-label="t('chatUi.responder.unsavedDotAria')"
            ></span>
            <ChevronUp :size="14" class="chevron shrink-0" :class="{ 'rotate-180': !open }" />
          </button>
          <!-- One glass and icon carry the drag straight into the release animation. -->
          <span
            ref="glass"
            class="mode-transition-glass"
            :class="{
              'is-switching': !!modeEffect,
              'is-releasing': !!modeEffect?.progress,
            }"
            :style="{
              opacity: modeEffect ? undefined : dragProgress,
              '--mode-start-opacity': modeEffect?.progress ?? 0,
            }"
            :data-mode="modeEffect?.mode ?? dragPeekMode"
            aria-hidden="true"
            @animationend.self="modeEffect = null"
          >
            <span class="mode-transition-icon">
              <component
                :is="(modeEffect?.mode ?? dragPeekMode) === 'agent' ? AgentSymbol : MessageSquare"
                :size="16"
                class="mode-icon-sharp"
              />
              <component
                :is="(modeEffect?.mode ?? dragPeekMode) === 'agent' ? AgentSymbol : MessageSquare"
                :size="16"
                class="mode-icon-soft"
              />
            </span>
          </span>
        </div>
      </fieldset>
      <Transition name="responder-veil">
        <span
          v-if="state === 'loading'"
          class="responder-veil"
          role="status"
          :aria-label="t('chatUi.responder.loadingConfigAria')"
        >
          <Loader2 :size="14" class="motion-safe:animate-spin" />
        </span>
        <button
          v-else-if="state === 'failed'"
          type="button"
          class="responder-veil is-failed"
          :aria-label="t('chatUi.responder.retryConfigAria')"
          :title="t('chatUi.responder.retryConfigTitle')"
          @click="emit('retry')"
        >
          <RotateCcw :size="14" />
        </button>
      </Transition>
    </div>
    <!-- Geometry, rows and footer follow the composer model list it replaces. -->
    <Transition name="agent-popover">
      <div
        v-if="open"
        class="absolute bottom-full left-0 mb-3 w-64 workspace-popover rounded-xl overflow-hidden origin-bottom-left z-[120]"
      >
        <ComposerResponderMenu
          ref="menu"
          :model="model"
          :active-id="activeId"
          :current-name="currentName"
          :mode="mode"
          :modified="modified"
          :models="models"
          :instances="instances"
          :empty-label="emptyLabel"
          :settings-label="settingsLabel"
          @select="select"
          @choose-model="chooseModel"
          @save="save"
          @reset="reset"
          @open-settings="openSettings"
        />
      </div>
    </Transition>
  </div>
</template>
<style scoped>
.composer-responder {
  position: relative;
  min-width: 0;
  flex-shrink: 1;
}
.responder-track {
  position: relative;
  display: flex;
  min-width: 0;
  padding: 2px 24px 2px 2px;
  border-radius: 999px;
  background: var(--track);
  box-shadow: var(--elev-well);
}
/* Frosted over the whole pill: its shape shows through, its label does not. */
.responder-veil {
  position: absolute;
  inset: 0;
  z-index: 2;
  display: grid;
  place-items: center;
  border-radius: inherit;
  background: hsl(var(--background) / 0.45);
  -webkit-backdrop-filter: blur(3px);
  backdrop-filter: blur(3px);
  color: var(--ink-2);
}
.responder-veil-enter-active,
.responder-veil-leave-active {
  transition: opacity var(--motion-fade-duration) var(--motion-fade);
}
.responder-veil-enter-from,
.responder-veil-leave-to {
  opacity: 0;
}
/* The pill is usable once the state clears: a veil fading out lets presses through to it. */
.responder-veil-leave-active {
  pointer-events: none;
}
.responder-veil.is-failed {
  background:
    linear-gradient(var(--danger-soft), var(--danger-soft)), hsl(var(--background) / 0.45);
  color: var(--danger-ink);
}
button.responder-veil {
  cursor: pointer;
}
button.responder-veil:focus-visible {
  outline: 2px solid hsl(var(--ring));
  outline-offset: 1px;
}
@media (prefers-reduced-transparency: reduce), (forced-colors: active) {
  .responder-veil {
    background: hsl(var(--background) / 0.9);
    -webkit-backdrop-filter: none;
    backdrop-filter: none;
  }
  .responder-veil.is-failed {
    background:
      linear-gradient(var(--danger-soft), var(--danger-soft)), hsl(var(--background) / 0.9);
  }
}
.track-icon {
  position: absolute;
  top: 2px;
  display: grid;
  place-items: center;
  width: 22px;
  height: 28px;
  border-radius: 999px;
  color: var(--ink-3);
  transition: opacity 180ms ease;
  cursor: pointer;
}
.track-agent {
  left: 2px;
  opacity: 0;
  pointer-events: none;
}
.track-chat {
  right: 2px;
}
.is-chat .track-agent {
  opacity: 1;
  pointer-events: auto;
}
.is-chat .track-chat {
  opacity: 0;
  pointer-events: none;
}
/* Flex, so the thumb shrinks with the pill and truncates its label instead of keeping
   its nowrap min-content width and pushing the chevron past the pill's edge.
   Surface, chamfer rim, hover fill and fallbacks come from .glass-thumb. */
.responder-thumb-wrap {
  position: relative;
  display: flex;
  min-width: 0;
  border-radius: 999px;
  transition:
    transform var(--motion-layout-duration) var(--motion-layout),
    background-color var(--motion-fade-duration) var(--motion-fade);
}
.is-dragging .responder-thumb-wrap {
  transition: none;
}
/* Forced colours drop the fills and shadows that draw the groove: an outline drawn inside
 * keeps its shape without changing its size (.glass-thumb handles the thumb itself). */
@media (forced-colors: active) {
  .responder-track {
    outline: 1px solid CanvasText;
    outline-offset: -1px;
  }
}
.responder-thumb {
  display: flex;
  align-items: center;
  gap: 6px;
  height: 28px;
  min-width: 0;
  max-width: 220px;
  padding: 0 6px 0 4px;
  border-radius: 999px;
  font-size: 12px;
  font-weight: 500;
  letter-spacing: 0.025em;
  color: var(--ink-soft);
  cursor: pointer;
  touch-action: pan-y;
  user-select: none;
}
.responder-label.is-empty {
  color: var(--ink-2);
}
/* The whole pill is the button that opens the menu, so hovering anywhere on it lights the
   glass thumb (.glass-thumb:hover) along with its label, avatar and chevron. */
.thumb-avatar {
  transition: transform 300ms;
}
/* No sender yet: the avatar's 20px circle and its fallback symbol sizes, in the label's gray. */
.thumb-empty {
  display: grid;
  place-items: center;
  width: 20px;
  height: 20px;
  flex-shrink: 0;
  border-radius: 50%;
  background: var(--fill-1);
  color: var(--ink-3);
}
@media (hover: hover) {
  .responder-thumb:hover,
  .responder-thumb:hover > .responder-label {
    color: var(--ink);
  }
  .responder-thumb:hover > .thumb-avatar {
    transform: scale(1.05);
  }
  .responder-thumb:hover .chevron {
    color: var(--accent-ink);
  }
}
.modified-dot {
  width: 5px;
  height: 5px;
  flex-shrink: 0;
  border-radius: 50%;
  background: hsl(var(--primary));
}
/* Tailwind's rotate-180 sets the rotate property, not transform. */
.chevron {
  color: var(--ink-3);
  transition: rotate var(--motion-fade-duration) var(--motion-fade);
}
/* Keep the backdrop and sharp icon mounted: dragging changes only opacity;
   release starts at that opacity and grows the icon already on screen. */
.mode-transition-glass {
  position: absolute;
  inset: 0;
  z-index: 4;
  display: grid;
  place-items: center;
  overflow: hidden;
  border-radius: inherit;
  pointer-events: none;
  background: hsl(var(--background) / 0.12);
  -webkit-backdrop-filter: blur(3px) saturate(1.15);
  backdrop-filter: blur(3px) saturate(1.15);
  transition: opacity 200ms ease;
}
.is-dragging .mode-transition-glass,
.mode-transition-glass.is-switching {
  transition: none;
}
.mode-transition-glass.is-switching {
  animation: mode-glass-reveal 400ms ease both;
}
/* Keep blur radii constant; crossfade two cached icon layers while scaling. */
.mode-transition-icon {
  position: relative;
  width: 16px;
  height: 16px;
  will-change: transform, opacity;
  color: var(--ink-3);
}
/* One stroke in four stages: grow in to full size and opacity (22%), swell slowly to 1.2
   (48%), then burst to 3.8 as it fades. Each easing samples one monotone cubic spline through
   those stops, so the speed carries across them instead of stopping at each. */
.is-switching .mode-transition-icon {
  animation:
    mode-icon-scale 400ms
      linear(
        0,
        0.0197 5.75%,
        0.0764 17%,
        0.0951 21.5%,
        0.1115 27.5%,
        0.1399 41.25%,
        0.1613 48%,
        0.1744 50.75%,
        0.1918 53.5%,
        0.2134 56.25%,
        0.2389 59%,
        0.2921 63.75%,
        0.356 68.5%,
        0.43 73.25%,
        0.5179 78.25%,
        0.6205 83.5%,
        0.7325 88.75%,
        0.859 94.25%,
        1
      )
      both,
    mode-icon-fade 400ms
      linear(
        0,
        0.0267 1%,
        0.0705 2.25%,
        0.1241 3.5%,
        0.1861 4.75%,
        0.2547 6%,
        0.3283 7.25%,
        0.5936 11.5%,
        0.6989 13.25%,
        0.7822 14.75%,
        0.856 16.25%,
        0.9175 17.75%,
        0.9428 18.5%,
        0.9639 19.25%,
        0.9805 20%,
        0.9922 20.75%,
        1 22%,
        1 48%,
        0.997 50.5%,
        0.9855 53.5%,
        0.9658 56.5%,
        0.9384 59.5%,
        0.9036 62.5%,
        0.8462 66.5%,
        0.7727 70.75%,
        0.6818 75.25%,
        0.5788 79.75%,
        0.4584 84.5%,
        0.3274 89.25%,
        0.1722 94.5%,
        0
      )
      both;
}
.is-releasing .mode-transition-icon {
  animation: mode-icon-release 400ms cubic-bezier(0.4, 0, 0.8, 0.4) both;
}
.mode-icon-sharp,
.mode-icon-soft {
  position: absolute;
  inset: 0;
  will-change: opacity;
}
.is-switching .mode-icon-sharp {
  animation: mode-sharp-fade 400ms linear both;
}
.mode-icon-soft {
  opacity: 0;
  filter: blur(0.8px);
}
.is-switching .mode-icon-soft {
  animation: mode-soft-fade 400ms linear both;
}
@keyframes mode-sharp-fade {
  0%,
  35% {
    opacity: 1;
  }
  88%,
  100% {
    opacity: 0;
  }
}
@keyframes mode-soft-fade {
  0%,
  22% {
    opacity: 0;
  }
  48% {
    opacity: 0.15;
  }
  88%,
  100% {
    opacity: 1;
  }
}
@keyframes mode-glass-reveal {
  0% {
    opacity: var(--mode-start-opacity);
  }
  16%,
  55% {
    opacity: 1;
  }
  100% {
    opacity: 0;
  }
}
@keyframes mode-icon-release {
  from {
    opacity: 1;
    transform: scale(1);
  }
  to {
    opacity: 0;
    transform: scale(3.8);
  }
}
@keyframes mode-icon-scale {
  from {
    transform: scale(0.7);
  }
  to {
    transform: scale(3.8);
  }
}
/* Its easing goes 0 → 1 → 0: in, held, out. */
@keyframes mode-icon-fade {
  from {
    opacity: 0;
  }
  to {
    opacity: 1;
  }
}
button:focus-visible {
  outline: 2px solid hsl(var(--primary) / 0.45);
  outline-offset: 2px;
}
@media (max-width: 480px) {
  .responder-thumb {
    max-width: 150px;
  }
}
@media (prefers-reduced-motion: reduce) {
  .mode-transition-glass:not(.is-switching) {
    display: none;
  }
  .mode-transition-glass.is-switching {
    animation: mode-reduced-reveal 160ms ease both;
    -webkit-backdrop-filter: none;
    backdrop-filter: none;
  }
  .is-switching .mode-transition-icon,
  .is-switching .mode-icon-sharp,
  .is-switching .mode-icon-soft {
    animation: none;
    will-change: auto;
  }
  .mode-icon-soft {
    display: none;
  }
  @keyframes mode-reduced-reveal {
    from {
      opacity: 1;
    }
    to {
      opacity: 0;
    }
  }
  .responder-thumb-wrap,
  .track-icon,
  .chevron,
  .responder-veil-enter-active,
  .responder-veil-leave-active {
    transition: none;
  }
}
</style>
