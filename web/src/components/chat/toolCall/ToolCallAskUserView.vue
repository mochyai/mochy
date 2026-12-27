<script setup lang="ts">
import { computed, nextTick, ref, useId, watch } from 'vue'
import { t, type PlainMessageKey } from '@/shared/i18n'
import {
  ASK_USER_WARN_SECONDS,
  type AskUserCard,
  type AskUserLifecycle,
} from '@/features/chat/composables/useAskUserCard'
import type { FriendlyAskUserView } from './toolCallFriendly'
import AskUserCountdown from './AskUserCountdown.vue'
import ToolCallDetailsTransition from './ToolCallDetailsTransition.vue'
import ToolCallPanel from './toolShell/ToolCallPanel.vue'
import ToolStreamText from '../toolStream/ToolStreamText.vue'

// Renders the model's AskUserQuestion card; the protocol lives in useAskUserCard.
// A server-written prompt is a different thing (a decision) and renders in
// ToolCallGateView instead; ToolCallBubble never routes one here.
// The protocol (`card`) is owned by the tool call, so it outlives this view.
const props = defineProps<{
  view: FriendlyAskUserView
  card: AskUserCard
  argsStreaming?: boolean
}>()

const groupId = useId()
const statusEl = ref<HTMLElement>()

const {
  status,
  lifecycle,
  expired,
  engaged,
  pending,
  failed,
  engage,
  interactive,
  drafts,
  submit: send,
  answered,
  seconds,
  progress,
  counting,
  warning,
  settled,
} = props.card

const questions = computed(() => props.view.questions)
const closed = computed(() => status.value === 'cancelled' || status.value === 'superseded')

watch(
  () => questions.value.length,
  (n) => {
    while (drafts.length < n) drafts.push({ selected: [], otherChosen: false, other: '' })
  },
  { immediate: true }
)

const showCountdown = counting
// Announce only at the warning threshold and on expiry, not every second.
const announcement = computed(() => {
  if (!pending.value || engaged.value) return ''
  if (expired.value) return t('tools.ask.expiredSkipped')
  return warning.value ? t('tools.ask.warnSkip', { seconds: ASK_USER_WARN_SECONDS }) : ''
})

const payload = () =>
  drafts.slice(0, questions.value.length).map((d) => {
    const other = d.otherChosen ? d.other.trim() : ''
    return { selected: [...d.selected], ...(other ? { other } : {}) }
  })

const complete = computed(() =>
  questions.value.every((_, i) => {
    const d = drafts[i]
    return !!d && (d.selected.length > 0 || (d.otherChosen && d.other.trim() !== ''))
  })
)

const submit = () => {
  if (complete.value) void send(payload())
}
// Once an answer (clicked or replayed) lands the options are disabled; move focus
// to the line announcing the result. It sits where the user just clicked;
// scrolling it into view would move the conversation under them and break
// following the bottom.
watch(answered, async () => {
  await nextTick()
  statusEl.value?.focus({ preventScroll: true })
})

// Selection only; submitting is the submit button (or Enter).
const choose = (qi: number, label: string) => {
  const q = questions.value[qi]
  const d = drafts[qi]
  if (!q || !d || !interactive.value) return
  if (q.multiSelect) {
    d.selected = d.selected.includes(label)
      ? d.selected.filter((l) => l !== label)
      : [...d.selected, label]
  } else {
    d.selected = [label]
    d.otherChosen = false
  }
  engage()
}

// Enter on an option: pick it (radios) and submit once every question has an answer.
const onOptionEnter = (qi: number, label: string, multiSelect: boolean) => {
  if (!multiSelect) choose(qi, label)
  submit()
}

// Picking "其他" (its mark, or typing a free answer) replaces a single-select pick.
const setOther = (qi: number, on: boolean) => {
  const q = questions.value[qi]
  const d = drafts[qi]
  if (!q || !d || !interactive.value) return
  d.otherChosen = on
  if (on && !q.multiSelect) d.selected = []
  engage()
}

// 输入法组合态：按当前输入框维护 compositionstart/end，作为 keyCode 229 / isComposing 之外的兜底
let composingTarget: EventTarget | null = null

const onOtherCompositionStart = (e: CompositionEvent) => {
  composingTarget = e.currentTarget
}

const onOtherCompositionEnd = (e: CompositionEvent) => {
  if (composingTarget === e.currentTarget) composingTarget = null
}

const onOtherKeydown = (e: KeyboardEvent) => {
  if (e.key !== 'Enter') return
  if (e.isComposing || e.keyCode === 229 || composingTarget === e.currentTarget) return
  e.preventDefault()
  submit()
}

// Settled view reads from the server's answers; live view from the local draft.
const isSelected = (qi: number, label: string) =>
  settled.value
    ? !!settled.value[qi]?.selected.includes(label)
    : !!drafts[qi]?.selected.includes(label)
const otherSelected = (qi: number) =>
  settled.value ? !!settled.value[qi]?.other : !!drafts[qi]?.otherChosen

const previewFor = (qi: number) => {
  const q = questions.value[qi]
  if (!q || q.multiSelect) return undefined
  const picked = settled.value ? settled.value[qi]?.selected[0] : drafts[qi]?.selected[0]
  return q.options.find((o) => o.label === picked)?.preview
}

const STATUS_TEXT_KEYS: Partial<Record<AskUserLifecycle, PlainMessageKey>> = {
  expiring: 'tools.ask.expiring',
  awaiting: 'tools.ask.awaiting',
  answered: 'tools.ask.answered',
  timed_out: 'tools.ask.timedOut',
  cancelled: 'tools.ask.cancelled',
  superseded: 'tools.ask.superseded',
}
const statusText = computed(() => {
  const key = STATUS_TEXT_KEYS[lifecycle.value]
  return key ? t(key) : ''
})
</script>

<template>
  <ToolCallPanel
    class="ask-user"
    :class="{ 'ask-user--readonly': !interactive, 'ask-user--closed': closed }"
    :data-status="status"
    data-testid="ask-user"
  >
    <!-- The countdown and status lines open and fold on the pane's layout spring. -->
    <div class="ask-user-reveals">
      <ToolCallDetailsTransition flow>
        <div v-if="showCountdown" class="ask-user-reveal">
          <AskUserCountdown :seconds="seconds" :progress="progress" :warning="warning">
            {{ t('tools.ask.countdownHint') }}
          </AskUserCountdown>
        </div>
      </ToolCallDetailsTransition>
      <ToolCallDetailsTransition flow>
        <div v-if="statusText && !showCountdown" class="ask-user-reveal">
          <p
            ref="statusEl"
            class="ask-user-status"
            role="status"
            tabindex="-1"
            data-testid="ask-user-status"
          >
            {{ statusText }}
          </p>
        </div>
      </ToolCallDetailsTransition>
    </div>
    <p class="sr-only" aria-live="polite">{{ announcement }}</p>

    <fieldset
      v-for="(q, qi) in questions"
      :key="qi"
      class="ask-user-question"
      :disabled="!interactive"
    >
      <legend class="ask-user-legend">
        <span v-if="q.header" class="ask-user-chip"
          ><ToolStreamText :text="q.header" :streaming="argsStreaming"
        /></span>
        <span class="ask-user-text"
          ><ToolStreamText :text="q.question" :streaming="argsStreaming"
        /></span>
        <span v-if="q.multiSelect" class="ask-user-hint">{{ t('tools.ask.multiSelect') }}</span>
      </legend>
      <div class="ask-user-options">
        <label
          v-for="(opt, oi) in q.options"
          :key="oi"
          class="ask-user-option"
          :class="{ 'is-selected': isSelected(qi, opt.label) }"
        >
          <input
            class="sr-only"
            :type="q.multiSelect ? 'checkbox' : 'radio'"
            :name="`${groupId}-${qi}`"
            :value="opt.label"
            :checked="isSelected(qi, opt.label)"
            @change="choose(qi, opt.label)"
            @keydown.enter.prevent="onOptionEnter(qi, opt.label, q.multiSelect)"
          />
          <span
            class="ask-user-mark"
            :class="q.multiSelect ? 'is-box' : 'is-dot'"
            aria-hidden="true"
          />
          <span class="min-w-0 flex-1">
            <span class="ask-user-label">
              <ToolStreamText :text="opt.label" :streaming="argsStreaming" />
            </span>
            <span v-if="opt.description" class="ask-user-desc"
              ><ToolStreamText :text="opt.description" :streaming="argsStreaming"
            /></span>
          </span>
        </label>
        <label
          v-if="interactive || otherSelected(qi)"
          class="ask-user-option"
          :class="{ 'is-selected': otherSelected(qi), 'ask-user-option--field': interactive }"
        >
          <input
            class="sr-only"
            :type="q.multiSelect ? 'checkbox' : 'radio'"
            :name="`${groupId}-${qi}`"
            value="__other__"
            :checked="otherSelected(qi)"
            :aria-label="t('tools.ask.other')"
            @change="setOther(qi, ($event.target as HTMLInputElement).checked)"
            @keydown.enter.prevent="submit"
          />
          <span
            class="ask-user-mark"
            :class="q.multiSelect ? 'is-box' : 'is-dot'"
            aria-hidden="true"
          />
          <!-- Open, the row is the text field itself; clicking into it does not toggle the mark. -->
          <input
            v-if="interactive"
            v-model="drafts[qi]!.other"
            class="ask-user-input"
            type="text"
            maxlength="2000"
            :aria-label="t('tools.ask.otherAnswerAria', { question: q.question })"
            :placeholder="t('tools.ask.otherPlaceholder')"
            @input="setOther(qi, true)"
            @keydown="onOtherKeydown"
            @compositionstart="onOtherCompositionStart"
            @compositionend="onOtherCompositionEnd"
          />
          <span v-else class="min-w-0 flex-1">
            <span class="ask-user-label">{{ t('tools.ask.other') }}</span>
            <span v-if="settled" class="ask-user-desc">{{ settled[qi]?.other }}</span>
          </span>
        </label>
      </div>
      <pre
        v-if="previewFor(qi)"
        class="ask-user-preview"
      ><ToolStreamText :text="previewFor(qi)!" :streaming="argsStreaming"
      /></pre>
    </fieldset>

    <div v-if="interactive" class="ask-user-actions">
      <button type="button" class="ask-user-submit" :disabled="!complete" @click="submit">
        {{ t('tools.ask.submit') }}
      </button>
    </div>
    <p v-if="failed" role="alert" class="ask-user-error">{{ t('tools.ask.submitFailed') }}</p>
  </ToolCallPanel>
</template>

<style scoped>
.ask-user {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
/* The countdown/status lines sit in one flex item, so the parent's 12px gap
   applies once and a folded line takes no space. Each line's own 12px below is
   its padding, which the pane spring folds with it. */
.ask-user-reveals {
  display: flow-root;
  margin-bottom: -12px;
}
.ask-user-reveal {
  display: flow-root;
  padding-bottom: 12px;
}
/* The line fades with the height it opens or folds on. */
.ask-user-reveal[data-tool-details-motion='enter'] {
  animation: ask-user-reveal-in var(--motion-fade-duration) var(--motion-fade);
}
.ask-user-reveal[data-tool-details-motion='leave'] {
  animation: ask-user-reveal-out var(--motion-fade-duration) var(--motion-fade) forwards;
}
@keyframes ask-user-reveal-in {
  from {
    opacity: 0;
  }
}
@keyframes ask-user-reveal-out {
  to {
    opacity: 0;
  }
}
.ask-user-status {
  outline: none;
  font-size: var(--text-meta);
  color: var(--ink-2);
  line-height: var(--text-meta--line-height);
}
.ask-user-question {
  min-width: 0;
  border: 0;
  margin: 0;
  padding: 0;
}
.ask-user-legend {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 8px;
  margin-bottom: 8px;
  padding: 0;
  font-size: var(--text-sm);
  line-height: var(--text-sm--line-height);
}
.ask-user-chip {
  border-radius: var(--radius-sm);
  padding: 2px 6px;
  font-size: var(--text-meta);
  font-weight: 400;
  line-height: 1;
  background: var(--accent-fill-1);
  color: var(--accent-ink);
}
.ask-user-text {
  font-weight: 500;
  color: var(--ink);
}
.ask-user-hint {
  font-size: var(--text-meta);
  color: var(--ink-3);
  line-height: var(--text-meta--line-height);
}
.ask-user-options {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.ask-user-option {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  border-radius: var(--radius-md);
  padding: 8px;
  background: var(--tool-option-bg);
  cursor: pointer;
  transition: background-color var(--motion-fade-duration) var(--motion-fade);
}
.ask-user-option:hover {
  background: var(--tool-option-hover);
}
.ask-user-option.is-selected {
  background: var(--accent-fill-1);
  box-shadow: inset 0 0 0 1px color-mix(in oklch, var(--accent-color) 45%, transparent);
}
.ask-user:not(.ask-user--readonly) .ask-user-option.is-selected:hover {
  background: var(--accent-fill-2);
}
.ask-user-option:has(input.sr-only:focus-visible) {
  outline: 2px solid var(--mark);
  outline-offset: 2px;
}
.ask-user--readonly .ask-user-option {
  cursor: default;
}
.ask-user--readonly .ask-user-option:not(.is-selected) {
  opacity: 0.6;
}
.ask-user--readonly .ask-user-option:hover:not(.is-selected) {
  background: var(--tool-option-bg);
}
.ask-user--closed {
  opacity: 0.7;
}
.ask-user-mark {
  flex: none;
  width: 12px;
  height: 12px;
  margin-top: 2px;
  border: 1.5px solid var(--line-strong);
  background: transparent;
}
.ask-user-mark.is-dot {
  border-radius: 999px;
}
.ask-user-mark.is-box {
  border-radius: var(--radius-sm);
}
.is-selected .ask-user-mark {
  border-color: var(--accent-color);
  background: var(--accent-color);
  box-shadow: inset 0 0 0 2px var(--surface);
}
.ask-user-label {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: var(--text-xs);
  line-height: var(--text-xs--line-height);
  font-weight: 500;
  color: var(--ink);
}
.ask-user-desc {
  display: block;
  margin-top: 2px;
  font-size: var(--text-meta);
  line-height: 1.25rem;
  color: var(--ink-3);
  overflow-wrap: anywhere;
}
.ask-user-option--field {
  align-items: center;
  padding-block: 4px;
}
.ask-user-option--field .ask-user-mark {
  margin-top: 0;
}
.ask-user-input {
  flex: 1;
  min-width: 0;
  border-radius: var(--radius-md);
  border: 1px solid var(--line);
  background: var(--surface);
  padding: 6px 8px;
  font-size: var(--text-xs);
  line-height: var(--text-xs--line-height);
  color: var(--ink);
}
.ask-user-input:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: 1px;
}
.ask-user-preview {
  margin-top: 8px;
  max-height: 240px;
  overflow: auto;
  border-radius: var(--radius-md);
  background: var(--fill-1);
  padding: 8px 10px;
  font-size: var(--text-xs);
  line-height: 1.25rem;
  white-space: pre;
}
.ask-user-actions {
  display: flex;
  justify-content: flex-end;
}
.ask-user-submit {
  min-width: 72px;
  height: 32px;
  border-radius: var(--radius-md);
  padding: 0 16px;
  font-size: var(--text-xs);
  font-weight: 500;
  background: var(--accent-color);
  color: var(--on-accent);
  transition:
    background-color var(--motion-fade-duration) var(--motion-fade),
    opacity var(--motion-fade-duration) var(--motion-fade);
}
.ask-user-submit:hover:not(:disabled) {
  background: var(--accent-hover);
}
.ask-user-submit:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}
.ask-user-error {
  font-size: var(--text-xs);
  color: var(--danger-ink);
}
@media (prefers-reduced-motion: reduce) {
  .ask-user-option,
  .ask-user-submit {
    transition: none;
  }
}
</style>
