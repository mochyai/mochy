<script setup lang="ts">
import {
  computed,
  inject,
  nextTick,
  onMounted,
  onUnmounted,
  provide,
  ref,
  shallowRef,
  toRaw,
  toRef,
  useId,
  watch,
} from 'vue'
import { Lightbulb, ChevronRight, ChevronDown, ChevronUp } from '@/shared/icons'
import MessageSenderHeader from './messageBubble/MessageSenderHeader.vue'
import AssistantBranchPager from './messageBubble/AssistantBranchPager.vue'
import StallPill from './messageBubble/StallPill.vue'
import RunTrouble from './RunTrouble.vue'
import { RUN_TROUBLE } from './runTrouble'
import { keepsWaitingDots, shownTroubleOf } from '@/features/chat/composables/runTroubleState'
import { MdPreview } from 'md-editor-v3'
import { markdownIcons } from '@/shared/icons/markdownIcons'
import 'md-editor-v3/lib/preview.css'
import { storeToRefs } from 'pinia'
import type { Message, MessageBranchInfo } from '@/features/chat'
import { useTheme } from '@/shared/composables/useTheme'
import { cn } from '@/shared/lib/utils'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { useMediaQuery } from '@/shared/composables/useMediaQuery'
import type { MessageMenuSurface } from './messageMenu/types'
import ToolCallBubble from './toolCall/ToolCallBubble.vue'
import EnterLeaveGroup from './EnterLeaveGroup'
import SystemNoticePill from './SystemNoticePill.vue'
import { systemNoticeLabel } from '@/features/chat/utils/systemNotice'
import ToolCallFileGroupBubble from './toolCall/ToolCallFileGroupBubble.vue'
import { isEditToolName, isReadToolName, isWriteToolName } from './toolCall/toolCallFriendly'
import {
  groupToolCalls,
  singleToGroupRunIds,
  type ToolCallRenderItem,
  type ToolCallRunInput,
} from './messageBubble/toolCallRenderItems'
import type { ToolCallState } from '@/features/chat/types'
import { useBubbleResizeMotion } from './useBubbleResizeMotion'
import { useToolBubbleWidthMotion } from './useToolBubbleWidthMotion'
import { useToolBubbleMotion } from './useToolBubbleMotion'
import {
  ENTER_MS,
  useFlowEnterMotion,
  useFoldHeight,
  useReasoningHeightMotion,
} from './useFlowEnterMotion'
import { TEXT_LEAD_SPACE, useTextBubbleMotion } from './messageBubble/useTextBubbleMotion'
import { useAssistantHandoff } from './messageBubble/useAssistantHandoff'
import { reasoningLabel } from './messageBubble/reasoningLabel'
import {
  recordShownBody,
  recordShownReasoning,
  useMessageBubbleEffects,
} from './messageBubble/useMessageBubbleEffects'
import { displaySources } from '@/features/chat/groupToolCallMessages'
import { useStreamingText } from './messageBubble/useStreamingText'
import { heldLinkDestination, holdTrailingMarker } from './messageBubble/holdTrailingMarker'
import { CURSOR_EXIT_DURATION, useStreamCursor } from './messageBubble/useStreamCursor'
import { useSmoothStreamPresentation } from './messageBubble/useSmoothStreamPresentation'
import { useSendingIndicator } from './messageBubble/useSendingIndicator'
import { useDisplaySequence } from './messageBubble/useDisplaySequence'
import {
  ASSISTANT_BUBBLE_WIDTH_CLASS,
  USER_BUBBLE_WIDTH_CLASS,
  USER_WAITING_PILL_CLASS,
} from './messageBubble/bubbleWidth'
import { useModelManagement } from '@/features/chat/composables/useModelManagement'
import { sanitizeMarkdownHtml } from '@/shared/lib/markdownSanitizer'
import { provideRetainedRow, useRetainedRef } from './retainedState'
import { FLOW_EASING, MOTION, layoutDuration } from '@/shared/motion/tokens'
import { toolBubbleEnteringKey } from './toolCall/useToolAutoDisclosure'
import StreamWaitingDots from './StreamWaitingDots.vue'
import ChatImages from './image/ChatImages.vue'
import MessageUserImages from './image/MessageUserImages.vue'
import MessageFileAttachments from './image/MessageFileAttachments.vue'
import { isChatImageAttachment } from '@/features/chat/utils/chatImages'
import { provideMessageTurn } from './image/imageFold'
import { useMessageImages } from './image/useMessageImages'
import AssistantMarkdownSegments from './messageBubble/AssistantMarkdownSegments.vue'
import { useMarkdownAttachments } from './messageBubble/useMarkdownAttachments'
import { useReplySplit } from './messageBubble/replySplit'
import { useHiddenContextFold } from './messageBubble/useHiddenContextFold'

const { isDark } = useTheme()
const { getModelById } = useModelManagement()

const props = defineProps<{
  message: Message
  autoExpandedToolIds?: ReadonlySet<string>
  isNew?: boolean // 是否是新消息，用于控制动画
  hideLabel?: boolean // 隐藏 agent/model 标签行（连续 assistant 消息时）
  followedByTool?: boolean
  branchInfo?: MessageBranchInfo
  hideActions?: boolean
  themeOverride?: 'light' | 'dark'
  /** The row's stable render key: folds the reader set survive the row remounting. */
  retainKey?: string
  /** The run is still connected but nothing on screen moves: trail the reply with waiting dots. */
  stalled?: boolean
  /**
   * This row takes over waiting dots and opens from them: a reply, the dots trailing the
   * reply above; a sent turn, the draft's dots where it lands.
   */
  fromPill?: boolean
  /**
   * A sent turn opening from the draft's dots: the room the draft's line took. The row
   * holds it from the bubble's top down while the bubble opens, so the conversation does
   * not move for the opening (ChatCard re-pins the row once, at its held height).
   */
  holdRoom?: number
  /** Read when the dots go: the next row opens from them, so they leave with no motion. */
  stallHandedOff?: boolean
  /** Leave out the retries on the way (a screenshot); a stop still shows. */
  hideRetries?: boolean
  /** Suppress first-token waiting dots while context compaction is running. */
  hideWaitingDots?: boolean
}>()

if (props.retainKey) provideRetainedRow(props.retainKey)
provideMessageTurn(() => props.message.id)

const emit = defineEmits<{
  'render-state': [state: { units: string[]; pending: boolean }]
  branch: [sessionId: string]
}>()

// Display sequencing (docs/design/stream-display-sequencing.md): tools whose step
// is not revealed yet stay off this bubble; text channels follow their step view.
const sequence = useDisplaySequence()
// While the stall dots hold the display the bubble shows the message as it was when
// they paused it: text, a tool's status, result or output, an image landing meanwhile
// waits out their minimum. Updates replace fields (a tool's meta included), so copying
// the top level and each tool call is enough.
const pausedMessage = shallowRef<Message | undefined>()
watch(
  () => sequence?.paused.value === true,
  (paused) => {
    const live = props.message
    pausedMessage.value = paused
      ? {
          ...live,
          images: live.images && [...live.images],
          imageItems: live.imageItems && [...live.imageItems],
          tool_calls: live.tool_calls?.map((tc) => ({ ...tc })),
        }
      : undefined
  },
  { immediate: true, flush: 'sync' }
)
const message = computed(() => pausedMessage.value ?? props.message)
// Maps each tool call object (including paused clones) back to its originating message ID
// so merged bubbles keep duplicate toolCall.id entries disambiguated in tool-source lookups.
const toolCallMessageIds = computed(() => {
  const map = new Map<object, string>()
  for (const member of displaySources(props.message).members) {
    for (const tc of member.tool_calls ?? []) map.set(toRaw(tc), member.id)
  }
  const paused = pausedMessage.value?.tool_calls
  const live = props.message.tool_calls
  if (paused && live) {
    for (let i = 0; i < paused.length; i++) {
      const liveTc = live[i]
      const pausedTc = paused[i]
      const id = liveTc ? map.get(toRaw(liveTc)) : undefined
      if (id && pausedTc) map.set(toRaw(pausedTc), id)
    }
  }
  return map
})
const sourceMessageIdOf = (tc: ToolCallState) =>
  toolCallMessageIds.value.get(toRaw(tc)) ?? props.message.id
const visibleToolCalls = computed(() => {
  const all = message.value.tool_calls
  if (!sequence || !all?.some((tc) => !sequence.tool(tc.id).revealed)) return all
  return all.filter((tc) => sequence.tool(tc.id).revealed)
})
const isNew = toRef(props, 'isNew')
const resolvedTheme = computed(() => props.themeOverride ?? (isDark.value ? 'dark' : 'light'))
const markdownTheme = computed(() => resolvedTheme.value)
const showMessageActions = computed(() => !props.hideActions)
// What a message's menu opens on (ChatCard's, by right click, long press or the menu
// key): all it shows, user or assistant (text, tool cards, pictures). A bubble takes focus for the menu
// key only where there is a keyboard: on touch, a tap would take it from the composer.
const hasKeyboard = useMediaQuery('(pointer: fine)')
const surfaceAttrs = (kind: MessageMenuSurface) =>
  showMessageActions.value
    ? { 'data-message-surface': kind, tabindex: hasKeyboard.value ? 0 : undefined }
    : {}

// 判断是否正在流式接收
const isStreaming = computed(() => message.value.status === 'streaming')
const isBusy = computed(
  () => message.value.status === 'streaming' || message.value.status === 'sending'
)

// 错误消息：已产出的内容照常显示，报错原因在其下的请求失败行里
const isError = computed(() => message.value.status === 'error')
const troubleHost = inject(RUN_TROUBLE, undefined)
// The line as shown: a screenshot may leave out the retries (any line but how the
// reply stopped, which is its outcome).
const shownTrouble = computed(() => shownTroubleOf(message.value, props.hideRetries))
// Only the run's own record offers actions, and only while the page can act on it.
const troubleActionable = computed(
  () =>
    showMessageActions.value && !!message.value.trouble && !!troubleHost?.actionable(message.value)
)
const troubleChannels = () => troubleHost?.channels(message.value) ?? Promise.resolve([])
// A line that comes while the reply streams plays its entrance as its row opens.
const troubleEnter = (el: Element) => {
  ;(el as HTMLElement).dataset.troubleEnter = ''
  lateEntry.beforeEnter(el)
}

// MdPreview interpolates this ID into CSS selectors; message IDs can contain colons.
const markdownId = useId()
const previewId = `preview-${markdownId}`
const reasoningPreviewId = `reasoning-preview-${markdownId}`

// 思考内容相关
const hasReasoning = computed(() => !!message.value.reasoning_content)
const isThinking = computed(() => message.value.reasoningStatus === 'thinking')
const reasoningTitle = computed(() => reasoningLabel(message.value.reasoningMs))
const hasToolCalls = computed(() => !!visibleToolCalls.value && visibleToolCalls.value.length > 0)
// Keep the last tool's parent mounted until its leave hook finishes.
const retainingTools = ref(false)
watch(hasToolCalls, (hasTools, hadTools) => {
  if (hadTools && !hasTools) retainingTools.value = true
  if (hasTools) retainingTools.value = false
})
const hasBubbleContent = computed(
  () => !!bubbleText.value.trim() || hasToolCalls.value || retainingTools.value
)
// 思考区域是否折叠
const { secondaryLongContentAutoCollapse, reasoningShowHeader, toolCallCompact, mergeToolCalls } =
  storeToRefs(usePreferenceStore())

// Merged and standalone tools share the outer bubble surface. This flag only
// controls the container layout and timestamp placement, not an inner frame.
//
// In MERGE mode the bubble is a merged container BY INTENT — the user opted to
// collapse a run of tool calls + the first text reply into one bubble — so it
// must show the container style from the very first frame, even while it holds
// only one tool call. Keying on the *current* count (`length > 1 || content`)
// made the style flip false→true mid-stream as the 2nd tool call / body arrived
// (the "先独立气泡、后被纳入大气泡" jump). Whether more siblings follow depends
// on not-yet-arrived events, so any count-based guess flips when it guesses
// wrong. The mode flag is the stable signal.
//
// When merge is OFF the messages aren't grouped, so fall back to the count-based
// test for a data-layer message that happens to carry several tool calls / body.
const isMergedToolBubble = computed(() => {
  if (!hasToolCalls.value) return false
  if (mergeToolCalls.value) return true
  return (visibleToolCalls.value?.length ?? 0) > 1 || !!bubbleText.value.trim()
})
const isLoneCompactToolBubble = computed(
  () => hasToolCalls.value && toolCallCompact.value && !isMergedToolBubble.value
)
const isFriendlyGroupOnlyToolBubble = computed(() => {
  const toolCalls = visibleToolCalls.value ?? []
  const allEditTools = toolCalls.every((toolCall) => isEditToolName(toolCall.name))
  const allReadTools = toolCalls.every((toolCall) => isReadToolName(toolCall.name))
  const allWriteTools = toolCalls.every((toolCall) => isWriteToolName(toolCall.name))
  return (
    toolCallCompact.value &&
    toolCalls.length > 1 &&
    (allEditTools || allReadTools || allWriteTools) &&
    !bubbleText.value.trim()
  )
})

const isUser = computed(() => message.value.role === 'user')

// 用户消息"送达中"(Phase A：已发出、后端尚未回传首个 SSE 事件)。带防抖：快连接不闪、
// 慢连接才停留。见 useSendingIndicator。
const isUserSending = computed(() => isUser.value && message.value.status === 'sending')
const showSendingSpinner = useSendingIndicator(isUserSending)

// Without a sequence (demos, previews) every channel types as its data arrives.
const reasoningView = computed(() => sequence?.channel(props.message, 'reasoning'))
const contentView = computed(() => sequence?.channel(props.message, 'content'))

// A live response can finish before Vue gets its first paint. Keep that response
// in the same waiting-to-text path instead of treating it as historical baseline.
// Only on its first showing: the marker stays, and a row mounting again is history.
const bodyShownBefore = recordShownBody(displaySources(props.message).content)
// A reply merged into this row later is shown from then on too.
watch(() => displaySources(props.message).content, recordShownBody)
const animateInitialContent = computed(
  () =>
    !bodyShownBefore &&
    message.value.status !== 'streaming' &&
    message.value.contentStreamEnded === true &&
    !!message.value.content?.trim()
)
// A live row can mount with reasoning already revealed: one taking over the stall dots
// waits for them to leave, while its reasoning keeps arriving. It shows as it appears
// (lined in, see useSmoothStreamPresentation) and opens its section, as reasoning
// arriving after the row mounted does; what arrives after it types on.
const reasoningShownBefore = recordShownReasoning(displaySources(props.message).reasoning)
watch(() => displaySources(props.message).reasoning, recordShownReasoning)
const animateInitialReasoning =
  !reasoningShownBefore && (!!props.isNew || !!props.fromPill) && !!message.value.reasoning_content

// View-only smoothing: raw message.content / reasoning_content stay untouched
// (persistence, copy, reconnect-dedup depend on them); the streaming MdPreview
// instances bind to these smoothed refs instead.
const {
  displayContent: streamedContent,
  displayReasoning: streamedReasoning,
  contentActive,
  contentPending,
  reasoningPending,
} = useStreamingText({
  rawContent: computed(() => message.value.content),
  rawReasoning: computed(() => message.value.reasoning_content),
  isStreaming,
  reasoning: {
    ...(sequence && {
      gate: () => reasoningView.value?.revealed !== false,
      finish: () => reasoningView.value?.fastForward === true,
      rawSettled: () => message.value.reasoningStatus !== 'thinking',
    }),
    animateInitial: animateInitialReasoning,
    hidden: heldLinkDestination,
  },
  content: {
    gate: sequence ? () => contentView.value?.revealed !== false : undefined,
    finish: sequence ? () => contentView.value?.fastForward === true : undefined,
    rawSettled: () => !isStreaming.value,
    animateInitial: animateInitialContent.value,
    hidden: heldLinkDestination,
  },
  // Sequenced, a reply goes on from the reasoning before it (one stream).
  linked: !!sequence,
})
// More text may still arrive on the channel.
const contentLive = computed(() => isStreaming.value || contentPending.value)
const reasoningLive = computed(() => isStreaming.value || reasoningPending.value)
const displayContent = computed(() => holdTrailingMarker(streamedContent.value, contentLive.value))
// A reply showing attachment pictures at its top level splits around them: the first
// bubble keeps the tools and the text before the first picture, the rest follow it.
const {
  segments: contentSegments,
  imagesOf,
  sanitize: attachmentSanitize,
  textVersion: attachmentTextVersion,
  onTextImageEvent,
  failedTextImages,
  retryTextImages,
  live: picturesLive,
} = useMarkdownAttachments({
  // Only a reply shows its pictures: a turn or hidden context keeps its text as written.
  markdown: computed(() => (isUser.value || message.value.hidden ? '' : displayContent.value)),
  message,
})
const { tailSegments, bubbleText, bubbleMarkdown, leadIsLast } = useReplySplit({
  segments: contentSegments,
  markdown: displayContent,
  rawText: () => message.value.content ?? '',
})
const leadStreamRef = ref<HTMLElement>()
const tailStreamRef = ref<HTMLElement>()
const setTailStream = (el: unknown) =>
  (tailStreamRef.value = (el as HTMLElement | null) ?? undefined)
const contentStreamRef = computed(() =>
  leadIsLast.value ? leadStreamRef.value : tailStreamRef.value
)
const displayReasoning = computed(() =>
  holdTrailingMarker(streamedReasoning.value, reasoningLive.value)
)
const reasoningStreamRef = ref<HTMLElement>()
// Reasoning's caret element, and whether the reply's caret has taken over from it.
const reasoningCaretEl = ref<HTMLElement>()
const reasoningCaretHanded = ref(false)
// Set once the reasoning shell's motion exists (below); a caret moving before it is
// a caret with no shell to keep it inside.
let reasoningCaretMoved = () => {}
// Thinking again (a reply cut short by more reasoning in the same row): its caret is back.
watch(isThinking, (thinking) => thinking && (reasoningCaretHanded.value = false))
// A row new to the reader shows text it already has as appearing (lined in), not history.
const landsNew = !!props.isNew || !!props.fromPill
const contentPresentation = useSmoothStreamPresentation({
  root: contentStreamRef,
  displayed: displayContent,
  live: contentLive,
  land: !bodyShownBefore && landsNew,
  catchUp: () => contentView.value?.fastForward === true,
  // One caret: the reply's goes on from where reasoning's stands, and reasoning's leaves.
  takeOver: () =>
    reasoningCursor.visible.value && !reasoningCursor.exiting.value
      ? reasoningCaretEl.value
      : undefined,
  handOff: () => (reasoningCaretHanded.value = true),
  sanitize: attachmentSanitize,
})
const reasoningPresentation = useSmoothStreamPresentation({
  root: reasoningStreamRef,
  displayed: displayReasoning,
  live: reasoningLive,
  land: animateInitialReasoning,
  catchUp: () => reasoningView.value?.fastForward === true,
  // The shell keeps the caret's line inside it (useReasoningHeightMotion).
  onCaretMove: () => reasoningCaretMoved(),
})
// Typed out means on screen: released by the typewriter and reached by the caret (its
// last glyph has begun to fade in). Reasoning a successor cuts off types out what it
// has before the next step goes on (the sequencer waits on this), reported as it
// changes, before the list renders.
if (sequence) {
  watch(
    () => reasoningPending.value || reasoningPresentation.unreached.value,
    (typing) => sequence.reportTyping(props.message, typing),
    { immediate: true, flush: 'sync' }
  )
  // So does a reply: what comes after it waits until it is on screen.
  watch(
    () => contentPending.value || contentPresentation.unreached.value,
    (typing) => sequence.reportTyping(props.message, typing, 'content'),
    { immediate: true, flush: 'sync' }
  )
  onUnmounted(() => {
    sequence.reportTyping(props.message, false)
    sequence.reportTyping(props.message, false, 'content')
  })
}

// Sequenced: reasoning folds when its step completes — at once on a fast-forward,
// after the typewriter catches up on a natural end.
const reasoningEnded = computed(() => {
  const view = reasoningView.value
  if (view)
    return (
      view.ended &&
      (view.fastForward || !(reasoningPending.value || reasoningPresentation.unreached.value))
    )
  return !isThinking.value && !reasoningPending.value && (contentActive.value || !isStreaming.value)
})
const autoReasoningCollapsed = () =>
  secondaryLongContentAutoCollapse.value &&
  hasReasoning.value &&
  (reasoningView.value ? reasoningView.value.ended : !isThinking.value)

// A reader's own fold/unfold wins over the automatic one. Only that choice is kept
// across a remount; the automatic fold is re-derived, so a step that ended while
// the row was away still folds.
const reasoningReaderChoice = useRetainedRef<boolean | null>('reasoning:reader', () => null)
const reasoningAutoCollapsed = ref(autoReasoningCollapsed())
const isReasoningCollapsed = computed(
  () => reasoningReaderChoice.value ?? reasoningAutoCollapsed.value
)
const setReasoningCollapsed = (collapsed: boolean) => {
  reasoningReaderChoice.value = collapsed
}

// Auto-collapse when the reasoning step completes
// Typed out (its last glyph on screen) with the reply already going on, it folds a beat
// later: time to see how it ends. Skipped to its end, there is nothing left to see.
const REASONING_FOLD_BEAT_MS = 300
let foldTimer: ReturnType<typeof setTimeout> | undefined
watch(reasoningEnded, (ended) => {
  if (!(ended && hasReasoning.value && secondaryLongContentAutoCollapse.value)) return
  clearTimeout(foldTimer)
  if (reasoningView.value && !reasoningView.value.fastForward)
    foldTimer = setTimeout(() => (reasoningAutoCollapsed.value = true), REASONING_FOLD_BEAT_MS)
  else reasoningAutoCollapsed.value = true
})
onUnmounted(() => clearTimeout(foldTimer))

// Sync reasoning sections when user toggles the setting
watch(secondaryLongContentAutoCollapse, (autoCollapse) => {
  if (!hasReasoning.value || isThinking.value) return
  reasoningReaderChoice.value = null
  reasoningAutoCollapsed.value = autoCollapse
  if (isHidden.value) isHiddenCollapsed.value = autoCollapse
})

// "可见"负载：工具调用立即可见；正文必须等打字机吐出首字（contentActive）才算可见。
// 关键区别于 hasBubbleContent（看 raw message.content）：一个新气泡的 raw 正文可能
// 已整段到达，但被打字机编排器 gate 住（在等上一个气泡打完字），此时 displayContent
// 仍为空。若按 raw 判断，气泡会过早展开成一个空白方框 —— 正是"上个气泡结束、下个还没
// 吐字"的死寂空档。改看 contentActive 后，该空档自然落回等待态，继续呼吸。
const hasVisiblePayload = computed(() => {
  if (hasToolCalls.value || retainingTools.value) return true
  return !!message.value.content?.trim() && contentActive.value
})

const hasVisibleReasoning = computed(() => !!displayReasoning.value.trim())

// A row taking over the waiting dots mounts as them, then opens like a placeholder
// receiving its first token, tools included; a user turn, like a tool card: whole.
const holdingPill = ref(!!props.fromPill)
onMounted(() => (holdingPill.value = false))

// Transport can finish while reasoning/body text or tool calls are still queued for
// display. Keep the existing loader until that queue actually hands off to them.
const toolsQueued = computed(
  () => (message.value.tool_calls?.length ?? 0) > (visibleToolCalls.value?.length ?? 0)
)
const assistantImages = useMessageImages({ message, isUser, isStreaming, isError, getModelById })
const { showImageSkeletons, assistantPreviewImages, showAssistantImageGrid } = assistantImages
const isWaitingForFirstToken = computed(() => {
  if (showImageSkeletons.value) return false
  if (holdingPill.value) return true
  return (
    !hasVisiblePayload.value &&
    (isStreaming.value || reasoningPending.value || contentPending.value || toolsQueued.value)
  )
})

// A message can remain streaming after its text channel or transport has closed.
const streamConnected = computed(() => isStreaming.value && message.value.streamConnected === true)
const cursorExitStyle = { '--cursor-exit-duration': `${CURSOR_EXIT_DURATION}ms` }
const contentCursor = useStreamCursor({
  motionPending: contentPresentation.pending,
  receiving: computed(
    () => streamConnected.value && !isThinking.value && !message.value.contentStreamEnded
  ),
  pending: contentPending,
  displayed: displayContent,
  // A tool call (or any next step) right after the text: the reply goes on below. A
  // stop also fast-forwards, but the reply ends there: that keeps the full exit.
  handedOff: computed(
    () => contentView.value?.fastForward === true && sequence?.snapping.value !== true
  ),
})
const liveSanitize = (html: string) =>
  contentCursor.trackRenderedHtml(contentPresentation.renderHtml(html))
const restingSanitize = (html: string) => sanitizeMarkdownHtml(html, attachmentSanitize)
const contentCursorShown = computed(
  () => contentCursor.visible.value && contentPresentation.positioned.value
)
const contentCursorClass = computed(() => ({
  'is-typing': contentCursor.typing.value,
  'is-stalled': contentCursor.stalled.value,
  'is-exiting': contentCursor.exiting.value,
  'is-handing-off': contentCursor.handingOff.value,
}))
const contentPreviewProps = computed(() => ({
  theme: markdownTheme.value,
  language: 'zh-CN',
  showCodeRowNumber: true,
  codeTheme: 'github',
  previewTheme: 'default',
  customIcon: markdownIcons,
  codeFoldable: false,
}))
const reasoningCursor = useStreamCursor({
  motionPending: reasoningPresentation.pending,
  receiving: computed(() => streamConnected.value && isThinking.value),
  pending: reasoningPending,
  displayed: displayReasoning,
})

const assistantHandoffActive = ref(false)
const { active: toolDetailsMotionActive } = useToolBubbleMotion()
const layoutMotionActive = computed(
  () => assistantHandoffActive.value || toolDetailsMotionActive.value
)
const { markdownContentRef, bubbleRef, shouldAnimateAI, shouldAnimateUser } =
  useMessageBubbleEffects({
    message,
    toolCalls: visibleToolCalls,
    isStreaming: computed(() => isStreaming.value || (!isUser.value && contentPending.value)),
    hasDisplayablePayload: hasVisiblePayload,
    isNew,
    layoutTransitioning: layoutMotionActive,
    textLayoutManaged: true,
  })

const { active: handoffActive, releasedShape } = useAssistantHandoff({
  // Room for the text cursor; a tool shell has none.
  leadSpace: computed(() =>
    !hasToolCalls.value && (isStreaming.value || contentPending.value) ? TEXT_LEAD_SPACE : 0
  ),
  bubble: bubbleRef,
  content: markdownContentRef,
  waiting: isWaitingForFirstToken,
  whole: computed(() => isUser.value || hasToolCalls.value),
  // A user turn's tail is its bottom: grown past its row's room, it must not trail the pin.
  pinGrowth: isUser,
})
// Held from mount (before the row is measured for its opening) until the bubble opens.
// A line taller than the opened row (its words wrapped) closes the rest on the layout spring.
const rootRef = ref<HTMLElement | null>(null)
let heldRoom: number | undefined
const releaseRoom = () => {
  const row = rootRef.value
  if (heldRoom === undefined || !row) return
  const from = heldRoom
  heldRoom = undefined
  row.style.minHeight = ''
  row.animate?.([{ minHeight: `${from}px` }, { minHeight: '0px' }], {
    duration: layoutDuration(from),
    easing: FLOW_EASING.layout,
  })
}
onMounted(() => {
  const row = rootRef.value
  const bubble = bubbleRef.value
  if (!props.fromPill || !props.holdRoom || !row || !bubble) return
  if (matchMedia('(prefers-reduced-motion: reduce)').matches) return
  // From the bubble's top down, the room less what the row keeps below itself (its margin).
  const box = row.getBoundingClientRect()
  const below = parseFloat(getComputedStyle(row).marginBottom) || 0
  const room = props.holdRoom - below
  heldRoom = box.height + Math.max(0, room - (box.bottom - bubble.getBoundingClientRect().top))
  row.style.minHeight = `${heldRoom}px`
  // The morph starts in the next flush; one that never starts lets go then.
  void nextTick(() => !handoffActive.value && releaseRoom())
})
watch(handoffActive, (active) => !active && releaseRoom())
useTextBubbleMotion({
  initialShape: releasedShape,
  streaming: computed(() => isStreaming.value || contentPending.value),
  bubble: bubbleRef,
  content: markdownContentRef,
  enabled: computed(
    () =>
      !isUser.value && !hasToolCalls.value && !isWaitingForFirstToken.value && !handoffActive.value
  ),
})
// A tool card popping in opens its details once it has landed (useToolAutoDisclosure):
// at its entrance's beat (ENTER_MS, when the sequencer moves on too), after its own
// stagger, so cards entering a little apart open a little apart.
const toolCardEntering = ref(false)
provide(toolBubbleEnteringKey, toolCardEntering)
let toolEntranceTimer: ReturnType<typeof setTimeout> | undefined
watch(
  () => shouldAnimateAI.value && hasToolCalls.value && !isWaitingForFirstToken.value,
  (pops) => {
    clearTimeout(toolEntranceTimer)
    toolCardEntering.value = pops
    if (!pops) return
    // After its stagger (--entry-delay, set on the row when the bubbles enter together).
    void nextTick(() => {
      const bubble = bubbleRef.value
      const delay = bubble
        ? parseFloat(getComputedStyle(bubble).getPropertyValue('--entry-delay'))
        : 0
      toolEntranceTimer = setTimeout(
        () => (toolCardEntering.value = false),
        (delay || 0) + ENTER_MS
      )
    })
  },
  { immediate: true }
)
onUnmounted(() => clearTimeout(toolEntranceTimer))
const reasoningEntry = useFlowEnterMotion({ clip: true })
const toolEntry = useFlowEnterMotion({ leaveInPlace: true })
const actionsEntry = useFlowEnterMotion({ clip: true })
// An error or images landing on a row already shown open their space (they pop or
// rise in on their own, so they are not clipped).
const lateEntry = useFlowEnterMotion()
// The line's motion, wherever on its row it sits.
const troubleMotion = {
  css: false,
  onBeforeEnter: troubleEnter,
  onEnter: lateEntry.enter,
  onEnterCancelled: lateEntry.cancel,
  onLeave: lateEntry.leave,
}
const toolLayoutVersion = ref(0)
watch(
  () => visibleToolCalls.value?.map((tool) => tool.id) ?? [],
  (ids, previous) => {
    if (previous.some((id) => !ids.includes(id))) toolLayoutVersion.value++
  }
)
useBubbleResizeMotion(markdownContentRef, [toolLayoutVersion])
useToolBubbleWidthMotion({
  bubble: bubbleRef,
  enabled: computed(() => !isUser.value && hasToolCalls.value && !isWaitingForFirstToken.value),
  busy: layoutMotionActive,
})
// A shell opening from the dots morphs into its card: the card does not open again inside it.
const beforeEnterTool = (element: Element) => {
  if (!handoffActive.value) toolEntry.beforeEnter(element)
}
let leavingTools = 0
const leaveTool = (element: Element, done: () => void) => {
  const ids = (element as HTMLElement).dataset.toolIds?.split(' ') ?? []
  // A single file becoming a group is the same tool, not an outgoing call.
  if (ids.length && ids.every((id) => visibleToolCalls.value?.some((tool) => tool.id === id))) {
    done()
    return
  }
  leavingTools++
  toolEntry.leave(element, () => {
    done()
    leavingTools--
    if (leavingTools === 0) retainingTools.value = false
  })
}
const reasoningShell = ref<HTMLElement | null>(null)
const reasoningInner = ref<HTMLElement | null>(null)
const reasoningFoldBody = ref<HTMLElement | null>(null)
reasoningCaretMoved = useReasoningHeightMotion(reasoningShell, reasoningInner)
// The body folds on the layout spring over its height (useFoldHeight); the display
// sequencer plays on at REASONING_COLLAPSE_MS, when it reads as done, under its tail.
useFoldHeight(reasoningFoldBody, isReasoningCollapsed, reasoningShell)
// The compact header growing in over it runs the same curve for the same distance,
// taken before the patch that flips it (pre flush).
const reasoningFoldDuration = ref(MOTION.layout.duration)
watch(
  isReasoningCollapsed,
  () => (reasoningFoldDuration.value = layoutDuration(reasoningShell.value?.offsetHeight ?? 0)),
  { flush: 'pre' }
)
const reasoningFoldStyle = computed(() => ({
  transitionDuration: `${reasoningFoldDuration.value}ms`,
  transitionTimingFunction: 'var(--motion-layout)',
}))
watch(
  handoffActive,
  (active) => {
    assistantHandoffActive.value = active
  },
  { flush: 'sync' }
)

// Expose template refs to suppress TS6133 (used via ref="..." in template)
defineExpose({ markdownContentRef, bubbleRef })

const isHidden = computed(() => !!message.value.hidden)
const noticeLabel = computed(() => systemNoticeLabel(message.value))
// Unrecognized injected text renders as markdown, with its tags shown literally.
const hiddenMarkdown = computed(() =>
  (message.value.content || '').replace(/</g, '&lt;').replace(/>/g, '&gt;')
)
const hiddenContentRef = ref<HTMLElement>()
const { isCollapsed: isHiddenCollapsed, toggle: toggleHidden } = useHiddenContextFold(
  hiddenContentRef,
  () => secondaryLongContentAutoCollapse.value
)
// Recognized notices render as a pill; this fold only sees what was not recognized.
const hiddenNoticeLabel = computed(() => (message.value.notice ? '后台任务通知' : 'system context'))

const BUBBLE_BASE_CLASS = 'relative px-4 py-2 text-sm shadow-bubble'

// A text part after a picture: the reply's text bubble, holding its text alone.
const partBubbleClass = computed(() =>
  cn(
    BUBBLE_BASE_CLASS,
    ASSISTANT_BUBBLE_WIDTH_CLASS,
    'border text-ink rounded-lg rounded-tl-sm bubble-text',
    'message-bubble-surface message-bubble-surface--assistant',
    isStreaming.value && 'streaming-bubble'
  )
)

const assistantBubbleClass = computed(() => {
  return cn(
    BUBBLE_BASE_CLASS,
    ASSISTANT_BUBBLE_WIDTH_CLASS,
    'border text-ink',
    'rounded-lg rounded-tl-sm',
    !hasToolCalls.value && 'bubble-text',
    // A shared image takes the same surface: its theme class re-scopes the bubble tokens.
    'message-bubble-surface message-bubble-surface--assistant',
    // Tool headers share the outer bubble surface.
    (isLoneCompactToolBubble.value || isFriendlyGroupOnlyToolBubble.value) && 'tool-bubble',
    isStreaming.value && 'streaming-bubble',
    retainingTools.value && !hasToolCalls.value && !bubbleText.value.trim() && 'tool-bubble-leaving'
  )
})

const userBubbleClass = computed(() => {
  return cn(
    BUBBLE_BASE_CLASS,
    'bubble-text max-w-full border rounded-lg rounded-br-sm text-ink',
    'message-bubble-surface message-bubble-surface--user',
    isStreaming.value && 'streaming-bubble'
  )
})

const containerClass = computed(() => {
  if (isHidden.value) return cn('flex flex-col w-full mb-2 items-center')
  return cn(
    'flex flex-col w-full',
    props.followedByTool ? 'mb-1' : 'mb-2',
    props.stallHandedOff && 'stall-handing-off',
    isUser.value ? 'items-end' : 'items-start'
  )
})

// Times live in the centred separators now, so nothing trails a tool-only bubble.
const toolCallsSpacingClass = computed(() => (bubbleText.value.trim() ? 'mb-2' : 'mb-0'))

function autoToolDetails(toolCalls: ToolCallState[]): 'expanded' | 'collapsed' | undefined {
  if (!props.autoExpandedToolIds) return undefined
  return toolCalls.some((tool) => props.autoExpandedToolIds?.has(tool.id))
    ? 'expanded'
    : 'collapsed'
}

// A file tool run that was one card and became a group lists its files as appearing.
const singleToGroupFileListAppearIds = ref<ReadonlySet<string>>(new Set())
let previousToolCallRuns: ToolCallRunInput[] | undefined
watch(
  () => (visibleToolCalls.value ?? []).map(({ id, name, status }) => ({ id, name, status })),
  (toolCalls) => {
    singleToGroupFileListAppearIds.value = singleToGroupRunIds(
      toolCalls,
      previousToolCallRuns ?? toolCalls
    )
    previousToolCallRuns = toolCalls
  },
  { flush: 'sync', immediate: true }
)
const toolCallRenderItems = computed<ToolCallRenderItem[]>(() =>
  groupToolCalls(visibleToolCalls.value ?? []).map((item) =>
    item.kind === 'single'
      ? item
      : { ...item, animateInitialFileList: singleToGroupFileListAppearIds.value.has(item.id) }
  )
)

// Regrouping changes the contents of an existing row. Resize its shell without
// replaying the row's zero-height entrance (which also clips the status tick).
watch(toolCallRenderItems, (items, previous) => {
  if (items.some((item) => previous.some((old) => old.id === item.id && old.kind !== item.kind))) {
    toolLayoutVersion.value++
  }
})

const assistantFileAttachments = computed(() =>
  isUser.value
    ? []
    : (message.value.attachments ?? []).filter((item) => !isChatImageAttachment(item))
)
const hasBranches = computed(() => (props.branchInfo?.total ?? 0) > 1)
// Report visible units, not transport chunks or hidden tool details. The parent
// supplies stable source identity across stream IDs and database reconciliation.
watch(
  () => {
    const units: string[] = []
    if (message.value.role === 'assistant') {
      if (hasVisibleReasoning.value) units.push('reasoning')
      // The outer assistant surface survives a single tool growing into a
      // friendly group, and a merged group absorbing its textual reply.
      if (
        hasToolCalls.value ||
        displayContent.value.trim() ||
        message.value.images?.length ||
        message.value.imageItems?.length ||
        assistantFileAttachments.value.length ||
        showImageSkeletons.value ||
        isError.value
      )
        units.push('body')
    }
    return { units, pending: reasoningPending.value || contentPending.value }
  },
  (state) => emit('render-state', state),
  { immediate: true, flush: 'post' }
)
</script>

<template>
  <div ref="rootRef" :class="containerClass">
    <!-- Agent / Model Label (only for assistant messages) -->
    <MessageSenderHeader
      v-if="!isUser && !hideLabel"
      :message="message"
      :animate="shouldAnimateAI"
    />

    <Transition v-bind="troubleMotion" :appear="message.status === 'streaming'">
      <div v-if="shownTrouble?.above" class="run-trouble-row flow-root w-full mb-1">
        <RunTrouble
          :trouble="shownTrouble"
          :actionable="troubleActionable"
          :channels="troubleChannels"
          @action="(action, channel) => troubleHost?.act(action, message, channel)"
        />
      </div>
    </Transition>

    <!-- Reasoning/Thinking Section (only for assistant messages with reasoning) -->
    <!-- 思考区域独立于气泡，有思考内容时就显示 -->
    <Transition
      :css="false"
      @before-enter="reasoningEntry.beforeEnter"
      @enter="reasoningEntry.enter"
      @enter-cancelled="reasoningEntry.cancel"
    >
      <div
        v-if="!isUser && hasVisibleReasoning"
        data-message-chrome
        class="reasoning-section mb-1 ml-1"
      >
        <div class="flow-root">
          <!-- 带标题模式：header 始终可见 -->
          <div
            v-if="reasoningShowHeader"
            class="flex items-center gap-1.5 mb-1 cursor-pointer select-none"
            @click="setReasoningCollapsed(!isReasoningCollapsed)"
          >
            <Lightbulb
              class="w-4 h-4 -translate-y-px text-ink-3"
              :class="{ 'animate-pulse motion-reduce:animate-none': isThinking }"
            />
            <span class="text-xs text-ink-3">
              {{ isThinking ? '思考中' : reasoningTitle }}
            </span>
            <component
              :is="isReasoningCollapsed ? ChevronRight : ChevronDown"
              class="w-3 h-3 text-ink-3"
            />
          </div>

          <!-- Compact header grows in while the body folds away, without a header-height jump. -->
          <div
            v-else
            class="grid transition-[grid-template-rows,opacity] motion-reduce:transition-none"
            :style="reasoningFoldStyle"
            :class="
              isReasoningCollapsed ? 'grid-rows-[1fr] opacity-100' : 'grid-rows-[0fr] opacity-0'
            "
            :inert="!isReasoningCollapsed"
            :aria-hidden="!isReasoningCollapsed"
          >
            <div class="min-h-0 overflow-hidden">
              <div
                class="flex items-center gap-1.5 mb-1 cursor-pointer select-none"
                @click="setReasoningCollapsed(false)"
              >
                <Lightbulb class="w-4 h-4 -translate-y-px text-ink-3" />
                <span class="text-xs text-ink-3">{{ reasoningTitle }}</span>
                <ChevronRight class="w-3 h-3 text-ink-3" />
              </div>
            </div>
          </div>

          <!-- 内容区：grid 高度动画 -->
          <div
            ref="reasoningFoldBody"
            class="reasoning-collapse-wrapper grid"
            :class="isReasoningCollapsed ? 'grid-rows-[0fr]' : 'grid-rows-[1fr]'"
          >
            <div class="overflow-hidden">
              <div
                ref="reasoningShell"
                class="reasoning-content overflow-hidden border-l-2 border-muted-foreground/30 pl-3 ml-0.5"
              >
                <div
                  ref="reasoningInner"
                  class="reasoning-markdown-content flow-root text-xs text-ink-3"
                >
                  <div ref="reasoningStreamRef" class="smooth-stream-text">
                    <MdPreview
                      :editor-id="reasoningPreviewId"
                      :model-value="displayReasoning"
                      :sanitize="
                        (html) =>
                          reasoningCursor.trackRenderedHtml(reasoningPresentation.renderHtml(html))
                      "
                      :theme="markdownTheme"
                      language="zh-CN"
                      :show-code-row-number="false"
                      code-theme="github"
                      preview-theme="default"
                      :custom-icon="markdownIcons"
                      :code-foldable="false"
                    />
                    <span
                      v-show="
                        reasoningCursor.visible.value &&
                        reasoningPresentation.positioned.value &&
                        !reasoningCaretHanded
                      "
                      ref="reasoningCaretEl"
                      class="stream-cursor stream-cursor-muted"
                      :class="{
                        'is-typing': reasoningCursor.typing.value,
                        'is-stalled': reasoningCursor.stalled.value,
                        'is-exiting': reasoningCursor.exiting.value,
                      }"
                      :style="cursorExitStyle"
                      aria-hidden="true"
                      ><span class="stream-cursor-ink"
                    /></span>
                  </div>
                </div>
              </div>
            </div>
          </div>

          <!-- 简洁模式展开态：悬浮显示的收起按钮 -->
          <button
            v-if="!reasoningShowHeader && !isReasoningCollapsed && !isThinking"
            class="reasoning-collapse-btn"
            aria-label="收起思考过程"
            @click.stop="setReasoningCollapsed(true)"
          >
            <ChevronUp class="w-3.5 h-3.5" />
          </button>
        </div>
      </div>
    </Transition>

    <div
      v-if="isUser && message.attachments?.length"
      v-bind="surfaceAttrs('user')"
      :class="['images-container', shouldAnimateUser ? 'image-strip-animate' : '']"
    >
      <MessageUserImages
        :attachments="message.attachments"
        :conversation-id="message.conversationId"
      />
    </div>

    <div
      v-if="!isUser"
      class="message-surface-group flex w-full flex-col items-start"
      :class="{
        'message-surface-enter message-surface-enter--assistant':
          shouldAnimateAI && !hasToolCalls && !isError && !assistantImages.isPureImageMessage.value,
      }"
    >
      <div
        v-if="
          !isUser &&
          (hasBubbleContent ||
            (isWaitingForFirstToken && !hideWaitingDots && keepsWaitingDots(message)))
        "
        ref="bubbleRef"
        v-bind="isWaitingForFirstToken ? {} : surfaceAttrs('assistant')"
        :class="[
          'ai-bubble',
          isWaitingForFirstToken ? 'waiting-state' : 'expanded-state',
          assistantBubbleClass,
          // Text and its actions enter together on the surrounding group.
          shouldAnimateAI && hasToolCalls && !isWaitingForFirstToken ? 'ai-bubble-animate' : '',
        ]"
      >
        <StreamWaitingDots v-if="isWaitingForFirstToken && !hideWaitingDots" />
        <!-- Content Area: 等待时隐藏 -->
        <div
          v-show="!isWaitingForFirstToken"
          ref="markdownContentRef"
          :class="[
            'markdown-content',
            'assistant-content',
            !isWaitingForFirstToken && shouldAnimateAI && !hasToolCalls
              ? 'assistant-content-reveal'
              : '',
          ]"
        >
          <!-- Enter/leave only: TransitionGroup's move probe would force a style
                 read after every update of this bubble (each streamed delta). -->
          <EnterLeaveGroup
            :class="[hasToolCalls ? toolCallsSpacingClass : '', 'tool-call-list']"
            @before-enter="beforeEnterTool"
            @enter="toolEntry.enter"
            @enter-cancelled="toolEntry.cancel"
            @leave="leaveTool"
            @leave-cancelled="toolEntry.cancel"
          >
            <div
              v-for="item in toolCallRenderItems"
              :key="item.id"
              class="flow-root"
              :data-tool-ids="
                item.kind === 'single'
                  ? item.toolCall.id
                  : item.toolCalls.map((tool) => tool.id).join(' ')
              "
              :data-tool-message-id="
                item.kind === 'single' ? sourceMessageIdOf(item.toolCall) : undefined
              "
            >
              <div class="flow-root">
                <ToolCallBubble
                  v-if="item.kind === 'single'"
                  :tool-call="item.toolCall"
                  :auto-details="autoToolDetails([item.toolCall])"
                  :expand-details="!!themeOverride"
                  :animate-initial-file-list="!!isNew"
                />
                <ToolCallFileGroupBubble
                  v-else
                  :kind="item.kind"
                  :tool-calls="item.toolCalls"
                  :auto-details="autoToolDetails(item.toolCalls)"
                  :auto-expanded-tool-ids="autoExpandedToolIds"
                  :animate-initial-file-list="!!isNew || item.animateInitialFileList"
                  :source-message-id="sourceMessageIdOf"
                />
              </div>
            </div>
          </EnterLeaveGroup>

          <div
            v-if="bubbleText.trim()"
            ref="leadStreamRef"
            class="smooth-stream-text"
            data-message-text
            @load.capture="onTextImageEvent"
            @error.capture="onTextImageEvent"
          >
            <MdPreview
              :key="attachmentTextVersion"
              :editor-id="previewId"
              :model-value="bubbleMarkdown"
              :sanitize="leadIsLast ? liveSanitize : restingSanitize"
              v-bind="contentPreviewProps"
            />
            <span
              v-show="leadIsLast && contentCursorShown"
              class="stream-cursor"
              :class="contentCursorClass"
              :style="cursorExitStyle"
              aria-hidden="true"
              ><span class="stream-cursor-ink"
            /></span>
          </div>
        </div>
      </div>

      <!-- The rest of a reply split at its pictures: text bubbles and bare piles. -->
      <AssistantMarkdownSegments
        v-if="tailSegments.length"
        :segments="tailSegments"
        :images-of="imagesOf"
      >
        <template #text="{ markdown, partKey, last }">
          <div
            v-bind="surfaceAttrs('assistant')"
            :class="['ai-bubble expanded-state', partBubbleClass]"
          >
            <div class="markdown-content assistant-content">
              <div
                :ref="last ? setTailStream : undefined"
                class="smooth-stream-text"
                data-message-text
                @load.capture="onTextImageEvent"
                @error.capture="onTextImageEvent"
              >
                <MdPreview
                  :key="attachmentTextVersion"
                  :editor-id="`${previewId}-${partKey}`"
                  :model-value="markdown"
                  :sanitize="last ? liveSanitize : restingSanitize"
                  v-bind="contentPreviewProps"
                />
                <span
                  v-if="last"
                  v-show="contentCursorShown"
                  class="stream-cursor"
                  :class="contentCursorClass"
                  :style="cursorExitStyle"
                  aria-hidden="true"
                  ><span class="stream-cursor-ink"
                /></span>
              </div>
            </div>
          </div>
        </template>
        <template #images="{ items }">
          <div data-message-chrome v-bind="surfaceAttrs('assistant')" class="images-container">
            <ChatImages
              :items="items"
              source="assistant"
              :is-streaming="picturesLive"
              :conversation-id="message.conversationId"
            />
          </div>
        </template>
      </AssistantMarkdownSegments>

      <!-- Assistant images: part of the reply, right after its bubble and before any
           error or actions (the group's entrance carries it when the group pops). -->
      <Transition
        :css="false"
        @before-enter="lateEntry.beforeEnter"
        @enter="lateEntry.enter"
        @enter-cancelled="lateEntry.cancel"
      >
        <div v-if="showAssistantImageGrid" class="flow-root w-full">
          <div
            data-message-chrome
            v-bind="surfaceAttrs('assistant')"
            :class="[
              'images-container',
              shouldAnimateAI && (hasToolCalls || isError) ? 'image-strip-animate' : '',
            ]"
          >
            <ChatImages
              :items="assistantPreviewImages"
              source="assistant"
              :is-streaming="isStreaming"
              :expect-generating="showImageSkeletons"
              :generating-params="message.runImageParams"
              :image-gen="message.imageGen"
              :conversation-id="message.conversationId"
            />
          </div>
        </div>
      </Transition>

      <div
        v-if="assistantFileAttachments.length"
        data-message-chrome
        v-bind="surfaceAttrs('assistant')"
        class="images-container"
      >
        <MessageFileAttachments
          :attachments="assistantFileAttachments"
          :conversation-id="message.conversationId"
          align="start"
        />
      </div>

      <button
        v-if="failedTextImages.length"
        type="button"
        class="text-xs text-ink-2"
        data-testid="retry-markdown-images"
        data-share-ui="true"
        @click.stop="retryTextImages"
      >
        图片加载失败，点击重试
      </button>

      <!-- Stalled: the same waiting pill, trailing what is already shown. A placeholder
           still waiting for its first token shows its own. A row opening from it takes
           its place at once; any other way it goes, it folds into the bubble above. -->
      <StallPill
        :visible="!!stalled && !isWaitingForFirstToken && !isError"
        :handed-off="stallHandedOff"
      />

      <!-- Appears as a run ends, often while a new turn opens below: it opens too. -->
      <Transition
        :css="false"
        @before-enter="actionsEntry.beforeEnter"
        @enter="actionsEntry.enter"
        @enter-cancelled="actionsEntry.cancel"
        @leave="actionsEntry.leave"
      >
        <div v-if="showMessageActions && !isUser && hasBranches" class="flow-root w-full">
          <div class="ml-1 mt-1 flex max-w-[95%] items-center justify-start" data-share-ui="true">
            <AssistantBranchPager
              :branch-info="branchInfo"
              :disabled="isStreaming"
              @branch="emit('branch', $event)"
            />
          </div>
        </div>
      </Transition>
    </div>

    <!-- What went wrong on the way: it opens like the reply's late parts and
         closes the same way; it opens with a live reply's row too, never with
         history. Under what the row showed by then (or heading it, above). -->
    <Transition v-bind="troubleMotion" :appear="message.status === 'streaming'">
      <div v-if="shownTrouble && !shownTrouble.above" class="run-trouble-row flow-root w-full">
        <RunTrouble
          :trouble="shownTrouble"
          :actionable="troubleActionable"
          :channels="troubleChannels"
          @action="(action, channel) => troubleHost?.act(action, message, channel)"
        />
      </div>
    </Transition>

    <!-- Recognized system-injected message: one line, raw text on demand -->
    <SystemNoticePill v-if="noticeLabel" :label="noticeLabel" :raw="message.content" />

    <!-- Other hidden message: system-injected content, fade-truncated like CollapsibleContent -->
    <div
      v-else-if="isHidden"
      class="max-w-[95%] md:max-w-[85%] text-ink-3 text-sm cursor-pointer select-none"
      @click="toggleHidden"
    >
      <div
        ref="hiddenContentRef"
        class="hidden-context-fold markdown-content relative"
        :class="isHiddenCollapsed ? 'is-collapsed max-h-[3.5rem] overflow-hidden' : ''"
      >
        <MdPreview
          :editor-id="previewId"
          :model-value="hiddenMarkdown"
          :sanitize="sanitizeMarkdownHtml"
          :theme="markdownTheme"
          language="zh-CN"
          :show-code-row-number="false"
          code-theme="github"
          preview-theme="default"
          :custom-icon="markdownIcons"
          :code-foldable="false"
        />
      </div>
      <div v-if="isHiddenCollapsed" class="flex items-center gap-0.5 text-xs text-ink-3 mt-0.5">
        <ChevronDown class="w-3 h-3" />
        <span>{{ hiddenNoticeLabel }}</span>
      </div>
      <div v-else class="flex items-center gap-0.5 text-xs text-ink-3 mt-0.5">
        <ChevronUp class="w-3 h-3" />
        <span>收起</span>
      </div>
    </div>

    <!-- User Bubble -->
    <!-- Text and its actions pop together from the bubble's tail corner: the row's bottom
         right, which is just above the actions. -->
    <div v-else-if="isUser" class="message-surface-group flex w-full flex-col items-end">
      <div
        class="relative flex items-end justify-end gap-2"
        :class="[USER_BUBBLE_WIDTH_CLASS, { 'message-surface-enter': shouldAnimateUser }]"
      >
        <!-- 转圈挂在行外左侧槽位，不占行宽：出现/消失不挤压气泡、不触发文字重排 -->
        <span
          v-if="showSendingSpinner"
          class="sending-spinner absolute right-full bottom-1.5 mr-2"
          aria-label="送达中"
          role="status"
        ></span>
        <div
          v-if="message.content?.trim()"
          ref="bubbleRef"
          v-bind="isWaitingForFirstToken ? {} : surfaceAttrs('user')"
          class="user-bubble min-w-0"
          :class="[
            isWaitingForFirstToken ? USER_WAITING_PILL_CLASS : userBubbleClass,
            { 'is-morphing': handoffActive },
          ]"
        >
          <StreamWaitingDots v-if="isWaitingForFirstToken" />
          <div
            v-show="!isWaitingForFirstToken"
            ref="markdownContentRef"
            class="markdown-content user-content"
            data-message-text
          >
            <MdPreview
              :editor-id="previewId"
              :model-value="message.content"
              :sanitize="sanitizeMarkdownHtml"
              :theme="markdownTheme"
              language="zh-CN"
              :show-code-row-number="true"
              code-theme="github"
              preview-theme="default"
              :custom-icon="markdownIcons"
              :code-foldable="false"
            />
          </div>
        </div>
      </div>

      <div
        v-if="showMessageActions && isUser && hasBranches"
        class="mr-1 mt-1 flex items-center justify-end"
        :class="[
          USER_BUBBLE_WIDTH_CLASS,
          { 'message-surface-enter message-surface-enter--below-tail': shouldAnimateUser },
        ]"
        data-share-ui="true"
      >
        <AssistantBranchPager
          :branch-info="branchInfo"
          :disabled="isBusy"
          @branch="emit('branch', $event)"
        />
      </div>
    </div>
  </div>
</template>

<style scoped src="./messageBubble/styles/index.css"></style>

<style scoped>
/* A long press opens the message's menu, so on touch the bubble is not selected by
 * holding it: its menu's 选择文本 makes the text selectable while that selection lasts.
 * Links keep the platform's own long press. */
@media (pointer: coarse) {
  [data-message-surface]:not([data-selecting]) {
    -webkit-user-select: none;
    user-select: none;
    -webkit-touch-callout: none;
  }
  [data-message-surface] :deep(a[href]) {
    -webkit-touch-callout: default;
  }
}
/* A bubble held, or its pointer menu open, sinks into the list about where it was asked
 * for (messageMenu/sink.ts sets its scale, origin and, for a hold, its timing: at once,
 * on the stream spring). A tap or a scroll does not move it; a hold goes down as its
 * menu opens and stays down until the finger lifts; a right click or the ⋮ keeps it
 * down while its menu is open. It comes back up on the layout spring, never above
 * rest. The assistant's shell declares its transitions in animations.css, with the
 * same scale; the others take theirs here. */
[data-message-surface]:not(.ai-bubble) {
  transition:
    box-shadow var(--sink-duration, 0.3s) var(--sink-easing, ease-out),
    scale var(--sink-duration, var(--motion-layout-duration))
      var(--sink-easing, var(--motion-layout));
}
[data-message-surface][data-sunk] {
  scale: var(--sink-scale);
}
:global(html:not(.no-shadow)) [data-message-surface].shadow-bubble[data-sunk] {
  box-shadow: var(--elev-contact);
}
@media (prefers-reduced-motion: reduce) {
  [data-message-surface][data-sunk] {
    scale: none;
  }
}
[data-message-surface]:focus-visible {
  outline: 2px solid hsl(var(--ring));
  outline-offset: 2px;
}

/* Hidden context fades out over the bottom 2.45rem of its 3.5rem fold (black 30% →
 * transparent). Opened, the fade is pushed below the box, so it slides out with the
 * fold instead of switching off in the first frame. */
.hidden-context-fold {
  --hidden-fade: 2.45rem;
  mask-image: linear-gradient(to bottom, black calc(100% - var(--hidden-fade)), transparent 100%);
  -webkit-mask-image: linear-gradient(
    to bottom,
    black calc(100% - var(--hidden-fade)),
    transparent 100%
  );
  mask-repeat: no-repeat;
  -webkit-mask-repeat: no-repeat;
  mask-size: 100% calc(100% + var(--hidden-fade));
  -webkit-mask-size: 100% calc(100% + var(--hidden-fade));
}
.hidden-context-fold.is-collapsed {
  mask-size: 100% 100%;
  -webkit-mask-size: 100% 100%;
}
</style>
