<script setup lang="ts">
// One message row's content in the conversation. The list re-renders whenever the
// virtualizer moves or measures a row (several times a send); as its own component, a
// row whose props are unchanged is skipped then instead of rebuilt and diffed. Props
// are plain values ChatCard derives for this row, so they change only when its content
// does; everything it does to the card goes out as an event.
//
// The list item around it (measured, entering, chosen for a share) stays in ChatCard:
// EnterGroup gives each item transition hooks, and Vue always updates a component that
// carries them, so the item must be an element for the row inside it to be skipped.
import { useTemplateRef, watch } from 'vue'
import { t } from '@/shared/i18n'
import { ChevronDown, ChevronUp } from '@/shared/icons'
import type { ComposerLimits, ImageAttachment, Message, MessageBranchInfo } from '@/features/chat'
import ChatInput from './ChatInput.vue'
import type { CompactionDividerState } from './compaction/useCompactionDividerState'
import MessageBubble from './MessageBubble.vue'
import RowTopChrome from './messageBubble/RowTopChrome.vue'
import { USER_BUBBLE_WIDTH_CLASS } from './messageBubble/bubbleWidth'

const props = defineProps<{
  message: Message
  rowKey: string
  /**
   * The share preview: the row is shown as it will be exported, in `shareTheme`, without
   * its controls, and dimmed until `chosen`.
   */
  sharing?: boolean
  chosen?: boolean
  shareTheme?: 'light' | 'dark'
  showTimeSeparator?: boolean
  /** The row is entering live: its time separator opens its space instead of snapping in. */
  animateTimeSeparator?: boolean
  /** This row starts a run of superseded output: it carries the run's toggle. */
  headsSuperseded?: boolean
  folded?: boolean
  /** The message is being edited: the composer opens in its place, holding it. */
  editing?: boolean
  /** The chosen model's limits, which the edited message is sent under; given only while editing. */
  editLimits?: ComposerLimits
  sendDisabled?: boolean
  // The bubble's own, as ChatCard derives them for this row.
  isNew?: boolean
  autoExpandedToolIds?: ReadonlySet<string>
  hideLabel?: boolean
  followedByTool?: boolean
  branchInfo?: MessageBranchInfo
  stalled?: boolean
  stallHandedOff?: boolean
  fromPill?: boolean
  holdRoom?: number
  hideRetries?: boolean
  hideWaitingDots?: boolean
  dividerState?: CompactionDividerState
  dividerSummary?: string
  animateDivider?: boolean
}>()

const emit = defineEmits<{
  'toggle-superseded': [messageId: string]
  'divider-entered': []
  /** The composer open in this row's place, for what is dropped on the card (null once closed). */
  editor: [messageId: string, composer: InstanceType<typeof ChatInput> | null]
  'confirm-edit': [payload: { text: string; attachments?: ImageAttachment[] }]
  'cancel-edit': []
  'render-state': [state: { units: string[]; pending: boolean }]
  branch: [sessionId: string]
}>()

// The composer opens holding the message, once it is mounted (a ref is set before the
// child's own mounted hooks, which would write its empty render over the text). It is
// handed back when it closes or the row goes.
const composer = useTemplateRef<InstanceType<typeof ChatInput>>('composer-input')
watch(composer, (opened, _, onCleanup) => {
  if (!opened) return
  const { id, inputText, content, attachments } = props.message
  opened.setText(inputText ?? content, attachments ?? [])
  opened.focus()
  emit('editor', id, opened)
  onCleanup(() => emit('editor', id, null))
})

// Constant style object used in place of v-show so MessageBubble's VNode carries no
// dirs (v-show forces shouldUpdateComponent to bail out never). Display:none has the
// same DOM effect as v-show=false.
const FOLDED_STYLE = { display: 'none' } as const
</script>

<template>
  <div class="flow-root" :class="sharing && !chosen ? 'opacity-45' : ''">
    <RowTopChrome
      :row-key="rowKey"
      :timestamp="message.timestamp"
      :sharing="sharing"
      :show-time-separator="showTimeSeparator"
      :animate-time-separator="animateTimeSeparator"
      :divider-state="dividerState"
      :divider-summary="dividerSummary ?? message.compactionSummary"
      :animate-divider="animateDivider"
      @divider-entered="emit('divider-entered')"
    />
    <RouterLink
      v-if="message.fromSessionId && !folded"
      :to="{ name: 'conversation', params: { id: message.fromSessionId } }"
      class="block text-right text-xs text-primary"
      @click.stop
      >{{ t('chatUi.row.fromSession', { id: message.fromSessionId }) }}</RouterLink
    >
    <button
      v-if="headsSuperseded"
      type="button"
      class="mb-2 flex items-center gap-0.5 text-xs text-ink-3 select-none"
      :aria-expanded="!folded"
      data-testid="superseded-toggle"
      @click="emit('toggle-superseded', message.id)"
    >
      <ChevronDown v-if="folded" class="w-3 h-3" />
      <ChevronUp v-else class="w-3 h-3" />
      <span>{{ folded ? t('chatUi.row.interruptedOutput') : t('chatUi.row.collapse') }}</span>
    </button>
    <div v-if="editing && !sharing" class="flex w-full justify-end">
      <ChatInput
        ref="composer-input"
        v-bind="editLimits"
        editing
        integrated
        show-upload-button
        resize-immediately
        :class="['min-w-0 w-full', USER_BUBBLE_WIDTH_CLASS]"
        :send-disabled="sendDisabled"
        :enable-drop-zone="false"
        @send="emit('confirm-edit', $event)"
        @cancel="emit('cancel-edit')"
      />
    </div>

    <MessageBubble
      v-else
      :style="folded ? FOLDED_STYLE : undefined"
      :message="message"
      :retain-key="rowKey"
      :is-new="isNew"
      :auto-expanded-tool-ids="sharing ? undefined : autoExpandedToolIds"
      :hide-label="hideLabel"
      :followed-by-tool="followedByTool"
      :branch-info="sharing ? undefined : branchInfo"
      :hide-actions="sharing"
      :theme-override="sharing ? shareTheme : undefined"
      :stalled="stalled"
      :stall-handed-off="stallHandedOff"
      :from-pill="fromPill"
      :hold-room="holdRoom"
      :hide-retries="hideRetries"
      :hide-waiting-dots="hideWaitingDots"
      @render-state="emit('render-state', $event)"
      @branch="emit('branch', $event)"
    />
  </div>
</template>
