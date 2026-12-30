<template>
  <!-- A model's thinking ladder on the chat slider's groove, with no thumb: there is no
       value to pick here. Each tier is a raised stud on the groove, evenly spaced, weakest
       left: tap one to edit it, drag it along the groove to move it. Null follows the
       official ladder; any change makes it the user's own. -->
  <section :class="embedded ? 'ladder-embedded' : 'ms-group'" aria-labelledby="ladder-title">
    <div class="ms-group-head flex-wrap gap-y-1">
      <h3 id="ladder-title" class="ms-group-title flex items-center gap-2">
        {{ t('settings.models.ladderTitle') }}
        <span v-if="model === null && official" class="ms-chip">{{
          t('settings.models.ladderDefaultBadge')
        }}</span>
        <span v-else-if="model !== null" class="ms-chip">{{
          t('settings.models.ladderCustomBadge')
        }}</span>
      </h3>
      <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
        <button
          v-if="model !== null && official"
          type="button"
          class="ms-link whitespace-nowrap"
          @click="followOfficial"
        >
          {{ t('settings.models.restoreDefault') }}
        </button>
        <button
          v-if="words.length && !words.includes(OFF)"
          type="button"
          class="ms-link whitespace-nowrap"
          :disabled="words.length >= MAX_LEVELS"
          :title="t('settings.models.ladderAddOffTitle')"
          @click="addOff"
        >
          {{ t('settings.models.ladderAddOff') }}
        </button>
        <button
          v-if="words.length"
          type="button"
          class="ms-link whitespace-nowrap"
          :disabled="words.length >= MAX_LEVELS"
          :title="
            words.length >= MAX_LEVELS
              ? t('settings.models.ladderMaxLevels', { max: MAX_LEVELS })
              : ''
          "
          @click="addTier"
        >
          {{ t('settings.models.ladderAddTier') }}
        </button>
      </div>
    </div>

    <div v-if="!words.length" class="px-2">
      <p class="ms-hint">{{ t('settings.models.ladderEmpty') }}</p>
      <button type="button" class="ms-btn ms-btn-quiet mt-2" @click="startOwn">
        <Plus :size="14" />{{ t('settings.models.ladderStartCustom') }}
      </button>
    </div>

    <div v-else class="ladder-card">
      <!-- The tier being edited; none until one is chosen -->
      <div v-if="!current" class="ladder-head ladder-head-empty">
        <span class="ladder-sub">{{ t('settings.models.ladderSelectPrompt') }}</span>
      </div>
      <div v-else class="ladder-head">
        <span class="ladder-step tabular-nums" aria-hidden="true">{{
          current.word === OFF ? '—' : current.index + 1 - floor()
        }}</span>
        <div class="ladder-title">
          <div class="ladder-name-row">
            <button
              v-if="current.word !== OFF"
              type="button"
              class="ladder-icon"
              :aria-disabled="current.index <= floor() || undefined"
              :aria-label="t('settings.models.ladderMoveLeftAria', { step: current.index + 1 })"
              :title="t('settings.models.ladderMoveLeftTitle')"
              @click="moveCurrent(-1)"
            >
              <ChevronLeft :size="14" />
            </button>
            <input
              v-if="renaming"
              ref="nameInput"
              v-model="nameDraft"
              class="ladder-name ladder-name-input"
              autocomplete="off"
              spellcheck="false"
              enterkeyhint="done"
              :aria-label="t('settings.models.ladderValueAria', { step: current.index + 1 })"
              :aria-invalid="!!nameProblem || undefined"
              @keydown.enter.prevent="commitName(true)"
              @keydown.esc.prevent="cancelName"
              @blur="commitName(false)"
            />
            <span
              v-else
              class="ladder-name"
              :class="{ 'is-off': current.word === OFF }"
              @click="current.word !== OFF && startRename()"
              >{{ current.word }}</span
            >
            <button
              v-if="current.word !== OFF && !renaming"
              ref="renameButton"
              type="button"
              class="ladder-icon"
              :aria-label="t('settings.models.ladderRenameAria', { step: current.index + 1 })"
              :title="t('settings.models.ladderRenameTitle')"
              @click="startRename"
            >
              <PencilLine :size="13" />
            </button>
            <button
              v-if="current.word !== OFF"
              type="button"
              class="ladder-icon"
              :aria-disabled="current.index >= words.length - 1 || undefined"
              :aria-label="t('settings.models.ladderMoveRightAria', { step: current.index + 1 })"
              :title="t('settings.models.ladderMoveRightTitle')"
              @click="moveCurrent(1)"
            >
              <ChevronRight :size="14" />
            </button>
          </div>
          <span
            data-testid="ladder-sub"
            class="ladder-sub"
            :class="(nameProblem || problemOf(current.index)) && 'is-problem'"
            >{{ subtitle }}</span
          >
        </div>
        <button
          type="button"
          class="ladder-delete"
          :disabled="words.length <= MIN_LEVELS"
          :aria-label="t('settings.models.ladderDeleteAria', { step: current.index + 1 })"
          :title="
            words.length <= MIN_LEVELS
              ? t('settings.models.ladderDeleteMinTitle', { min: MIN_LEVELS })
              : t('settings.models.ladderDeleteTitle')
          "
          @click="removeTier(current.index)"
        >
          <Trash2 :size="14" />
        </button>
      </div>

      <!-- The groove and its studs, each tier's name under its stud -->
      <div ref="track" class="ladder-track" :class="{ 'is-dragging': dragging !== null }">
        <div class="ladder-groove" aria-hidden="true" />
        <div
          v-for="id in stable"
          :key="id"
          data-testid="ladder-tier"
          :data-word="wordOf(id) || t('settings.models.ladderUnfilled')"
          class="ladder-tier"
          :class="{
            'is-current': id === currentId,
            'is-dragging': id === dragging,
            'is-off': wordOf(id) === OFF,
            'is-invalid': !!problemOf(at(id)),
            'is-start': at(id) === 0,
            'is-end': at(id) === words.length - 1 && words.length > 1,
          }"
          :style="{ '--notch': id === dragging ? dragAt : place(at(id)) }"
        >
          <button
            :ref="(el) => (studs[id] = el as HTMLElement)"
            type="button"
            class="ladder-stud"
            :class="wordOf(id) === OFF && 'is-fixed'"
            :tabindex="id === tabStop ? 0 : -1"
            :aria-pressed="id === currentId"
            :aria-label="
              t('settings.models.ladderStudAria', {
                step: at(id) + 1,
                word: wordOf(id) || t('settings.models.ladderUnfilled'),
              })
            "
            @click="pick(id)"
            @pointerdown="press($event, id)"
            @pointermove="drag"
            @pointerup="release"
            @pointercancel="release"
            @lostpointercapture="release"
            @keydown="key($event, at(id))"
          />
          <span class="ladder-mark">{{ wordOf(id) || t('settings.models.ladderUnfilled') }}</span>
        </div>
      </div>
    </div>
    <p v-if="words.length" class="ms-group-note">{{ t('settings.models.ladderNote') }}</p>
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { ChevronLeft, ChevronRight, PencilLine, Plus, Trash2 } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import {
  MAX_LEVELS,
  MIN_LEVELS,
  OFF,
  floorOf,
  insertAt,
  ladderProblem,
  levelProblem,
  moveItem,
  moveTarget,
  nextLevel,
  removeAt,
  renameLevel,
  sameLadder,
  supersetLadder,
} from '@/features/settings/models/thinkingLadder'

const props = defineProps<{
  /** The family's official ladder; unset for a family the server does not know. */
  official?: readonly string[] | null
  /** Embedded inside an indented disclosure (no outer horizontal margin). */
  embedded?: boolean
}>()
const { t } = useI18n()
/** The user's ladder; null follows the official one. */
const model = defineModel<string[] | null>({ required: true })

const words = computed<readonly string[]>(() => model.value ?? props.official ?? [])

// Each tier keeps an id while it moves, so its stud glides to the new place. An edit here
// moves the ids with the words; a ladder from outside (another model, restore default) gets new ones.
let seq = 0
const ids = ref<number[]>([])
let emitted: readonly string[] | null = null
watch(
  words,
  (w) => {
    if (!sameLadder(w, emitted)) ids.value = w.map(() => seq++)
  },
  { immediate: true }
)
// Rendered in the order they were made: moving a node mid-drag would drop its capture.
const stable = computed(() => [...ids.value].sort((a, b) => a - b))
const at = (id: number) => ids.value.indexOf(id)
const wordOf = (id: number) => words.value[at(id)] ?? ''

/** An edit: the next ladder, and the ids in the same places. The official one becomes theirs. */
const commit = (next: string[], nextIds: number[]) => {
  emitted = next
  ids.value = nextIds
  model.value = next
}
const followOfficial = () => {
  model.value = null
  renaming.value = false
}
const startOwn = () => {
  model.value = [...supersetLadder]
}

// --- The tier being edited: none until the user picks one ---
const currentId = ref<number | null>(null)
const current = computed(() => {
  const index = ids.value.indexOf(currentId.value ?? -1)
  return index < 0 ? null : { index, word: words.value[index] ?? '' }
})
// Tab lands on the tier being edited, else the first.
const tabStop = computed(() => (current.value ? currentId.value : ids.value[0]))
const pick = (id: number) => {
  if (renaming.value) commitName(false)
  currentId.value = id
}

// --- Rename in place: the title becomes its own editor ---
const renaming = ref(false)
const nameDraft = ref('')
const nameInput = ref<HTMLInputElement | null>(null)
const renameButton = ref<HTMLButtonElement | null>(null)
const startRename = () => {
  if (!current.value) return
  nameDraft.value = current.value.word
  renaming.value = true
  nextTick(() => {
    nameInput.value?.focus()
    nameInput.value?.select()
  })
}
const normalized = () => nameDraft.value.trim().toLowerCase()
const nameProblem = computed(() =>
  renaming.value && current.value ? problemOfWord(normalized(), current.value.index) : ''
)
/** refocus: the editor closes from the keyboard, so focus goes back to its button. */
const commitName = (refocus: boolean) => {
  if (!renaming.value || !current.value) return
  renaming.value = false
  if (refocus) nextTick(() => renameButton.value?.focus())
  const word = normalized()
  if (word === current.value.word || problemOfWord(word, current.value.index)) return
  commit(renameLevel(words.value, current.value.index, word), ids.value)
}
const cancelName = () => {
  renaming.value = false
  nextTick(() => renameButton.value?.focus())
}
const subtitle = computed(() => {
  if (!current.value) return ''
  const { index, word } = current.value
  if (nameProblem.value) return nameProblem.value
  if (problemOf(index)) return problemOf(index)
  if (renaming.value) return t('settings.models.ladderRenameHint')
  if (word === OFF) return t('settings.models.ladderOffSub')
  return t('settings.models.ladderTierSub', { step: index + 1 - floor() })
})

// --- Add, remove, move ---
// The next superset word goes where the superset puts it: after the last tier weaker than it.
const insertTier = (index: number, word: string) => {
  const id = seq++
  commit(insertAt(words.value, index, word), insertAt(ids.value, index, id))
  currentId.value = id
}
const addTier = () => {
  const { word, at } = nextLevel(words.value)
  insertTier(at, word)
}
const addOff = () => insertTier(0, OFF)
const removeTier = (index: number) => {
  if (words.value.length <= MIN_LEVELS) return
  const nextIds = removeAt(ids.value, index)
  commit(removeAt(words.value, index), nextIds)
  currentId.value = nextIds[Math.min(index, nextIds.length - 1)] ?? null
}
// "off" is the floor of every ladder: it stays leftmost and nothing moves past it.
const floor = () => floorOf(words.value)
const moveTo = (from: number, to: number) => {
  const target = moveTarget(words.value, from, to)
  if (target === from) return
  commit(moveItem(words.value, from, target), moveItem(ids.value, from, target))
}

// --- Studs: evenly spaced, centred at 14px + f · (100% - 28px) like the slider's notches ---
const place = (index: number) => (words.value.length < 2 ? 1 : index / (words.value.length - 1))
const track = ref<HTMLElement | null>(null)
const studs: Record<number, HTMLElement> = {}
const dragging = ref<number | null>(null)
const dragAt = ref(0)
let pressed: { x: number; id: number; rect: DOMRect } | null = null
const fractionAt = (clientX: number, rect: DOMRect) =>
  Math.min(Math.max((clientX - rect.left - 14) / (rect.width - 28), 0), 1)
const press = (e: PointerEvent, id: number) => {
  if (!track.value || e.button > 0) return
  ;(e.currentTarget as HTMLElement).setPointerCapture(e.pointerId)
  pressed = { x: e.clientX, id, rect: track.value.getBoundingClientRect() }
  pick(id)
}
const drag = (e: PointerEvent) => {
  if (!pressed || wordOf(pressed.id) === OFF) return
  if (dragging.value === null && Math.abs(e.clientX - pressed.x) < 4) return
  dragging.value = pressed.id
  // A dragged tier stops short of off's place.
  const n = words.value.length
  dragAt.value = Math.max(fractionAt(e.clientX, pressed.rect), n > 1 ? floor() / (n - 1) : 0)
  const to = Math.round(dragAt.value * (words.value.length - 1))
  const from = at(pressed.id)
  if (to !== from) moveTo(from, to)
}
// pointerup, or the capture lost first (Chrome sends lostpointercapture before pointerup).
const release = () => {
  pressed = null
  dragging.value = null
}
/** The head's move buttons: the tier being edited one place weaker or stronger. */
const moveCurrent = (step: number) => {
  if (!current.value) return
  const to = current.value.index + step
  if (to < floor() || to >= words.value.length) return
  moveTo(current.value.index, to)
}
const key = (e: KeyboardEvent, index: number) => {
  if (renaming.value) return
  const id = ids.value[index]
  if (id === undefined) return
  const step = e.key === 'ArrowLeft' ? -1 : e.key === 'ArrowRight' ? 1 : 0
  if (step) {
    const to = index + step
    if (to < 0 || to >= words.value.length) return
    e.preventDefault()
    if (e.altKey) moveTo(index, to)
    const focus = e.altKey ? id : ids.value[to]
    if (focus === undefined) return
    currentId.value = focus
    nextTick(() => studs[focus]?.focus())
  } else if (id !== currentId.value) {
    // Focused but not chosen yet: Enter and Space choose it through the button's click.
    return
  } else if (e.key === 'Delete' || e.key === 'Backspace') {
    e.preventDefault()
    removeTier(index)
    nextTick(() => studs[currentId.value ?? -1]?.focus())
  } else if (e.key === 'Enter' && words.value[index] !== OFF) {
    e.preventDefault()
    startRename()
  }
}

/** Why a word cannot stand at index; '' when it can. */
const problemOfWord = (word: string, index: number) => levelProblem(words.value, word, index)
const problemOf = (index: number) => problemOfWord(words.value[index] ?? '', index)
defineExpose({ valid: () => !ladderProblem(words.value) })
</script>

<style scoped>
.ladder-card {
  margin: 0 8px;
  padding: 12px;
  border-radius: 12px;
  background: var(--fill-1);
}
.ladder-embedded .ladder-card {
  margin: 0;
}
.ladder-embedded .ms-group-head {
  margin: 0 0 6px;
  min-height: 20px;
}
.ladder-embedded .ms-group-note {
  margin: 4px 0 0;
}
.ladder-head {
  display: grid;
  grid-template-columns: 28px minmax(0, 1fr) 28px;
  align-items: center;
  margin-bottom: 14px;
}
.ladder-step {
  display: grid;
  place-items: center;
  justify-self: center;
  width: 20px;
  height: 20px;
  border-radius: 999px;
  font-size: var(--text-meta);
  font-weight: 600;
  color: var(--ink-2);
  background: var(--fill-2);
}
.ladder-title {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 2px;
  min-width: 0;
}
/* Nothing chosen: the head keeps its height and says what to do. */
.ladder-head-empty {
  display: flex;
  justify-content: center;
  min-height: 46px;
}
/* The tier's word, the card's title, between its move buttons; the pencil (or the word)
   turns that same line into its editor. */
.ladder-name-row {
  display: flex;
  align-items: center;
  gap: 2px;
  max-width: 100%;
  min-height: 28px;
}
.ladder-name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-height: 22px;
  padding: 0 6px;
  border-radius: 6px;
  font-family: var(--font-mono);
  font-size: var(--text-code);
  font-weight: 500;
  line-height: 22px;
  color: var(--ink);
  cursor: text;
}
.ladder-name.is-off {
  color: var(--ink-2);
  cursor: default;
}
.ladder-icon {
  display: grid;
  place-items: center;
  flex-shrink: 0;
  width: 28px;
  height: 28px;
  border-radius: 999px;
  color: var(--ink-2);
  transition:
    color 150ms,
    background-color 150ms,
    opacity 150ms;
}
.ladder-icon:not([aria-disabled]):hover {
  background: var(--fill-2);
  color: var(--ink);
}
.ladder-icon[aria-disabled] {
  opacity: 0.35;
  cursor: default;
}
.ladder-icon:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: -2px;
}
.ladder-name-input {
  width: min(100%, 16ch);
  text-align: center;
  background: var(--fill-2);
  box-shadow: inset 0 0 0 0.5px var(--line-strong);
  border-radius: var(--radius-sm);
  outline: none;
}
.ladder-name-input[aria-invalid='true'] {
  box-shadow: inset 0 0 0 1px var(--danger);
}
.ladder-sub {
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--text-xs);
  line-height: 16px;
  color: var(--ink-3);
}
.ladder-sub.is-problem {
  color: var(--danger-ink);
}
.ladder-delete {
  display: grid;
  place-items: center;
  justify-self: center;
  width: 28px;
  height: 28px;
  border-radius: 999px;
  color: var(--ink-2);
  transition:
    color 200ms ease,
    background-color 200ms ease,
    opacity 200ms ease;
}
.ladder-delete:hover:not(:disabled) {
  background: var(--danger-soft);
  color: var(--danger-ink);
}
.ladder-delete:disabled {
  opacity: 0.35;
  cursor: default;
}

/* The chat slider's groove, empty. */
.ladder-track {
  position: relative;
  height: 56px;
  user-select: none;
}
.ladder-groove {
  position: absolute;
  inset: 0 0 auto;
  height: 28px;
  border-radius: 999px;
  background: var(--track);
  box-shadow: var(--elev-well);
}
.ladder-tier {
  position: absolute;
  top: 0;
  left: calc(14px + var(--notch) * (100% - 28px));
  display: flex;
  flex-direction: column;
  align-items: center;
  translate: -50% 0;
  transition: left var(--motion-pop-duration) var(--motion-pop);
}
.ladder-tier.is-dragging {
  z-index: 2;
  transition: none;
}
/* A stud: raised out of the groove like a key cap, so it reads as something to take hold of. */
.ladder-stud {
  position: relative;
  width: 28px;
  height: 28px;
  display: grid;
  place-items: center;
  cursor: grab;
  touch-action: none;
}
.ladder-stud::before {
  content: '';
  width: 14px;
  height: 14px;
  border-radius: 999px;
  background: var(--raised-solid);
  box-shadow:
    var(--elev-contact),
    0 0 0 0.5px var(--line-strong);
  transition:
    width var(--motion-pop-duration) var(--motion-pop),
    height var(--motion-pop-duration) var(--motion-pop),
    background-color 150ms,
    box-shadow 150ms;
}
.ladder-stud:hover::before {
  width: 16px;
  height: 16px;
}
.ladder-stud.is-fixed {
  cursor: pointer;
}
.ladder-tier.is-off .ladder-stud::before {
  background: transparent;
  box-shadow: inset 0 0 0 1.5px var(--ink-3);
}
/* The tier being edited: a size up and outlined in ink. Not the slider's blue: that would
   read as the level the model is set to, and there is no such level here. */
.ladder-tier.is-current .ladder-stud::before {
  width: 18px;
  height: 18px;
  box-shadow:
    0 0 0 2px var(--raised-solid),
    0 0 0 3.5px var(--ink-2),
    var(--elev-contact);
}
.ladder-tier.is-current.is-off .ladder-stud::before {
  background: var(--raised-solid);
  box-shadow:
    inset 0 0 0 2px var(--ink-2),
    0 0 0 3.5px color-mix(in oklch, var(--ink-3) 35%, transparent);
}
.ladder-tier.is-dragging .ladder-stud {
  cursor: grabbing;
}
.ladder-tier.is-dragging .ladder-stud::before {
  width: 22px;
  height: 22px;
  box-shadow:
    0 0 0 2px var(--raised-solid),
    var(--elev-2);
}
.ladder-tier.is-invalid .ladder-stud::before {
  box-shadow:
    0 0 0 2px var(--raised-solid),
    0 0 0 3.5px var(--danger);
}
.ladder-stud:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: -2px;
  border-radius: 999px;
}
/* The name hangs under its stud: centred, or kept inside the card at the two ends. */
.ladder-mark {
  position: absolute;
  top: 34px;
  left: 50%;
  translate: -50% 0;
  max-width: 64px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: var(--font-mono);
  font-size: var(--text-xs);
  line-height: 16px;
  color: var(--ink-2);
  pointer-events: none;
}
.ladder-tier.is-current .ladder-mark {
  color: var(--ink);
  font-weight: 600;
}
.ladder-tier.is-invalid .ladder-mark {
  color: var(--danger-ink);
}
/* The end names keep inside the card: the first starts at its stud, the last ends at it. */
.ladder-tier.is-start .ladder-mark {
  left: 0;
  translate: 0 0;
}
.ladder-tier.is-end .ladder-mark {
  left: auto;
  right: 0;
  translate: 0 0;
}
@media (prefers-reduced-motion: reduce) {
  .ladder-tier,
  .ladder-stud::before {
    transition: none;
  }
}
</style>
