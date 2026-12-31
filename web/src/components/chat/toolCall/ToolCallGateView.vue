<script setup lang="ts">
import { computed, nextTick, ref, useId, watch } from 'vue'
import { t } from '@/shared/i18n'
import { ShieldCheck, ShieldQuestion, ShieldX } from '@/shared/icons'
import type { AskUserPrompt } from '@/features/chat/types'
import { localizeApprovalPrompt } from './localizeApprovalPrompt'
import {
  ASK_USER_WARN_SECONDS,
  type AskUserCard,
  type AskUserLifecycle,
} from '@/features/chat/composables/useAskUserCard'
import AskUserCountdown from './AskUserCountdown.vue'
import ToolCallDetailsTransition from './ToolCallDetailsTransition.vue'
import ToolCallPanel from './toolShell/ToolCallPanel.vue'

// A server-written prompt gating a tool call (e.g. mount approval), under the
// call's own view. Open, it is a decision: the question, one detail line on
// what each answer leads to, and one button per option, the default (what
// silence settles on) leading as the quiet one. Settled, it folds to one line,
// the outcome alone, so the call is again what the transcript shows. The
// default is the cautious answer: only another option lets the call go ahead.
// The decision's wording comes from the server prompt. The protocol (`card`)
// is owned by the tool call, so it runs from the moment the prompt arrives,
// not from when this view opens.
const props = defineProps<{ prompt: AskUserPrompt; card: AskUserCard }>()

const detailId = useId()
const statusEl = ref<HTMLElement>()

const {
  status,
  lifecycle,
  expired,
  engaged,
  pending,
  phase,
  failed,
  interactive,
  submit,
  drafts,
  answered,
  seconds,
  progress,
  counting,
  warning,
  settled,
} = props.card

const localized = computed(() => localizeApprovalPrompt(props.prompt))
const header = computed(() => localized.value.header || t('tools.gate.defaultHeader'))
const defaultDisplayLabel = computed(
  () =>
    localized.value.options.find((o) => o.value === localized.value.defaultValue)?.displayLabel ??
    localized.value.defaultValue
)
const defaultText = computed(() =>
  t('tools.gate.defaultLabel', { label: defaultDisplayLabel.value })
)
// The default leads, then the rest in server order. One primary action at most:
// the lone alternative to the default. With several alternatives none is
// singled out; which one matters is not ours to say.
const buttons = computed(() => {
  const options = localized.value.options.map((o) => ({
    ...o,
    isDefault: o.value === localized.value.defaultValue,
  }))
  const others = options.filter((o) => !o.isDefault).length
  return [...options.filter((o) => o.isDefault), ...options.filter((o) => !o.isDefault)].map(
    (o) => ({ ...o, primary: !o.isDefault && others === 1 })
  )
})

// The answer pressed (or replayed) until the server settles it; then the server's.
const chosen = computed(() =>
  settled.value ? settled.value[0]?.selected[0] : drafts[0]?.selected[0]
)
const chosenDisplayLabel = computed(() => {
  const raw = chosen.value
  if (!raw) return ''
  return localized.value.options.find((o) => o.value === raw)?.displayLabel ?? raw
})

// The buttons go away under the user: keep focus on the line saying what
// happened, without scrolling (that would move the conversation and break
// following the bottom).
const focusStatus = async () => {
  await nextTick()
  statusEl.value?.focus({ preventScroll: true })
}
const decide = (label: string) => {
  if (interactive.value) void submit([{ selected: [label] }])
}
// An answer landing (clicked or replayed) takes the buttons away.
watch(answered, focusStatus)
// Folding moves that line into the header row.
watch(pending, (open) => {
  if (!open && drafts[0]) void focusStatus()
})

// Announce only at the warning threshold and on expiry, not every second.
const announcement = computed(() => {
  if (!pending.value || engaged.value) return ''
  if (expired.value) return t('tools.gate.expiredDefault', { defaultText: defaultText.value })
  return warning.value
    ? t('tools.gate.warnDefault', {
        seconds: ASK_USER_WARN_SECONDS,
        defaultText: defaultText.value,
      })
    : ''
})

const mark = computed(() => {
  if (pending.value) return 'ask'
  const allowed =
    lifecycle.value === 'answered' && !!chosen.value && chosen.value !== props.prompt.default
  return allowed ? 'allow' : 'deny'
})
const markIcon = { ask: ShieldQuestion, allow: ShieldCheck, deny: ShieldX }

const statusText = computed(() => {
  const text: Record<AskUserLifecycle, string> = {
    open: '',
    expiring: t('tools.gate.expiringDefault', { defaultText: defaultText.value }),
    awaiting: t('tools.ask.awaiting'),
    answered: chosenDisplayLabel.value
      ? t('tools.gate.answeredChosen', { choice: chosenDisplayLabel.value })
      : t('tools.ask.answered'),
    timed_out: t('tools.gate.timedOut'),
    cancelled: t('tools.ask.cancelled'),
    superseded: t('tools.ask.superseded'),
    unknown: '',
  }
  return text[lifecycle.value]
})
</script>

<template>
  <ToolCallPanel
    as="section"
    :padding="pending ? 'default' : 'bar'"
    class="gate"
    :aria-label="t('tools.gate.aria', { header })"
    :data-status="status"
    data-testid="ask-user"
  >
    <div class="gate-head">
      <component :is="markIcon[mark]" class="gate-icon" :data-mark="mark" aria-hidden="true" />
      <template v-if="pending">
        <span class="gate-header">{{ header }}</span>
        <span class="gate-badge" data-testid="tool-gate-badge">{{ t('tools.gate.badge') }}</span>
      </template>
      <p
        v-if="!pending && statusText"
        ref="statusEl"
        class="gate-outcome"
        role="status"
        tabindex="-1"
        data-testid="ask-user-status"
      >
        {{ statusText }}
      </p>
    </div>
    <!-- The divider and decision fold away together on the layout spring. -->
    <ToolCallDetailsTransition flow>
      <div v-if="pending" class="gate-body-pane">
        <div class="gate-rule tool-well-divider" />
        <fieldset
          class="gate-body"
          :disabled="!interactive"
          :aria-describedby="localized.detail ? detailId : undefined"
        >
          <legend class="gate-title">{{ localized.question }}</legend>
          <p v-if="localized.detail" :id="detailId" class="gate-detail">{{ localized.detail }}</p>
          <div class="gate-footer">
            <div class="gate-note">
              <Transition name="gate-swap">
                <AskUserCountdown
                  v-if="counting"
                  :seconds="seconds"
                  :progress="progress"
                  :warning="warning"
                >
                  {{ t('tools.gate.countdownDefault', { defaultText }) }}
                </AskUserCountdown>
                <p
                  v-else-if="statusText"
                  ref="statusEl"
                  class="gate-status"
                  role="status"
                  tabindex="-1"
                  data-testid="ask-user-status"
                >
                  {{ statusText }}
                </p>
              </Transition>
            </div>
            <div class="gate-buttons">
              <button
                v-for="(opt, i) in buttons"
                :key="opt.value"
                type="button"
                class="gate-button"
                :class="{
                  'is-primary': opt.primary,
                  'is-chosen': phase !== 'idle' && chosen === opt.value,
                }"
                :data-testid="opt.isDefault ? 'ask-user-fallback' : 'ask-user-action'"
                :aria-describedby="opt.description ? `${detailId}-${i}` : undefined"
                @click="decide(opt.value)"
              >
                {{ opt.displayLabel }}
              </button>
            </div>
            <!-- Each answer's own effect, for a screen reader moving between buttons. -->
            <span
              v-for="(opt, i) in buttons"
              v-show="false"
              :id="`${detailId}-${i}`"
              :key="opt.value"
              >{{ opt.description }}</span
            >
          </div>
          <p v-if="failed" role="alert" class="gate-error">{{ t('tools.ask.submitFailed') }}</p>
        </fieldset>
      </div>
    </ToolCallDetailsTransition>
    <p class="sr-only" aria-live="polite">{{ announcement }}</p>
  </ToolCallPanel>
</template>

<style scoped>
/* Under the call's own view: the concentric inset panel frames the decision.
 * Open, a hairline rule divides the header from the decision; settled, the
 * outcome sits cleanly on one compact bar. Type steps on the project scale:
 * title 14, the rest 12, badge 10; hierarchy by weight and tone. */
.gate {
  display: flow-root;
  min-width: 0;
}
.gate-rule {
  margin: 6px 0 8px;
}
.gate-head {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  font-size: var(--text-xs);
  line-height: var(--text-xs--line-height);
}
.gate-icon {
  width: 14px;
  height: 14px;
  flex: none;
  color: var(--accent-ink);
}
.gate-icon[data-mark='allow'] {
  color: var(--ok-ink);
}
.gate-icon[data-mark='deny'] {
  color: var(--danger-ink);
}
.gate-header {
  flex: none;
  font-weight: 500;
  color: var(--ink-2);
}
.gate-badge {
  flex: none;
  border-radius: var(--radius-sm);
  padding: 2px 6px;
  font-size: var(--text-meta);
  font-weight: 400;
  line-height: 12px;
  background: var(--accent-fill-1);
  color: var(--accent-ink);
}
/* Settled: the outcome is the one remaining line. */
.gate-outcome {
  min-width: 0;
  outline: none;
  color: var(--ink-2);
  overflow-wrap: anywhere;
}
.gate-body-pane {
  display: flow-root;
  min-width: 0;
}
.gate-body {
  min-width: 0;
  border: 0;
  margin: 0;
  padding: 0;
}
.gate-title {
  float: left;
  width: 100%;
  margin-top: 0;
  padding: 0;
  font-size: var(--text-sm);
  font-weight: 500;
  line-height: var(--text-sm--line-height);
  color: var(--ink);
  overflow-wrap: anywhere;
}
.gate-detail {
  clear: left;
  padding-top: 4px;
  font-size: var(--text-xs);
  line-height: 1.25rem;
  color: var(--ink-3);
  overflow-wrap: anywhere;
}
.gate-footer {
  clear: left;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px 12px;
  padding-top: 12px;
}
/* Countdown and status share one cell so swapping them does not shift the row. */
.gate-note {
  display: grid;
  flex: 1 1 160px;
  min-width: 0;
}
.gate-note > * {
  grid-area: 1 / 1;
  align-self: center;
}
.gate-status {
  outline: none;
  font-size: var(--text-meta);
  color: var(--ink-2);
  line-height: var(--text-meta--line-height);
}
.gate-buttons {
  display: flex;
  gap: 8px;
  margin-left: auto;
}
.gate-button {
  min-width: 72px;
  height: 32px;
  border-radius: var(--radius-md);
  border: 1px solid transparent;
  padding: 0 16px;
  font-size: var(--text-xs);
  font-weight: 500;
  background: var(--tool-option-bg);
  color: var(--ink);
  transition:
    background-color var(--motion-fade-duration) var(--motion-fade),
    border-color var(--motion-fade-duration) var(--motion-fade),
    opacity var(--motion-fade-duration) var(--motion-fade);
}
.gate-button:hover:not(:disabled) {
  background: var(--tool-option-hover);
}
.gate-button.is-primary {
  border-color: transparent;
  background: var(--accent-color);
  color: var(--on-accent);
}
.gate-button.is-primary:hover:not(:disabled) {
  background: var(--accent-hover);
}
.gate-button:disabled {
  cursor: default;
  opacity: 0.45;
}
.gate-button.is-chosen:disabled {
  opacity: 1;
}
.gate-error {
  padding-top: 8px;
  font-size: var(--text-xs);
  color: var(--danger-ink);
}
.gate-swap-enter-active,
.gate-swap-leave-active {
  transition: opacity var(--motion-fade-duration) var(--motion-fade);
}
.gate-swap-enter-from,
.gate-swap-leave-to {
  opacity: 0;
}
@media (prefers-reduced-motion: reduce) {
  .gate-button,
  .gate-swap-enter-active,
  .gate-swap-leave-active {
    transition: none;
  }
}
</style>
