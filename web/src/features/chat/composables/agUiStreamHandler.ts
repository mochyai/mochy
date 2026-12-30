import { usePreviewRevocations } from '@/shared/stores/previewRevocations'
import { machineMountHooks } from './machineMountHooks'
import { touchContent, separatesToolPrelude } from '../utils/contentTiming'
import { ROUND_REMNANT_EVENT, reconcileRoundRemnant } from './roundRemnant'
import { restoreBodyThinking } from '../utils/streamBody'
import {
  applyAskUserState,
  displayMeta,
  parseAskUserEvent,
  parseToolImageItems,
} from '../mappers/displayMetadata'
import * as imageEvents from './agUiImageEvents'
import { normalizeRunStartedImageParams } from '@/shared/models/imageCapabilities'
import type { MessageImageItem } from '@/shared/models/imageCapabilities'
import { toRaw } from 'vue'
import { t } from '@/shared/i18n'
import type { AguiEvent } from '@/shared/types'
import type { InboxEntry, RunStop } from '@/features/chat/wire'
import type {
  StreamHandler,
  StreamHandlerConfig,
  StreamHandlerState,
} from './streamHandlerContract'
import { contentText, isCancelled } from '@/shared/api/sse/agui'
import {
  mochyName,
  previousContentAt,
  runInfo,
  toolResultDisplay,
} from '@/shared/api/sse/mochyProfile'
import type { Message, RunTrouble, ToolCallState } from '@/features/chat/types'
import * as customGuards from './agUiCustomGuards'
import { hasMessageBody, toolMessageId } from '@/features/chat/messageIdentity'
import { supersedeMessage } from '@/features/chat/utils/runContinuation'
import { parseRunStop } from '@/features/chat/utils/runStop'
import {
  inboxNoticeToMessage,
  insertLiveContextNotice,
  markContextStart,
  sessionMessageToMessage,
} from '@/features/chat/mappers/sessionMappers'
import { isInboxEntry, normalizeInboxEntry } from '@/features/chat/mappers/inboxEntry'
import { parseTokenUsage } from '../usage'
import { forgetSettledQuestion } from '../questionRecoveryStorage'
import {
  findTroubleHome,
  findTroubleTarget,
  formatRetryHint,
  isActiveTrouble,
  isProviderFallbackInfo,
  isPureSlowTtft,
  messageShowsContent,
  nextFallbackTrouble,
  nextRetryTrouble,
  placeTrouble,
  recoveredTrouble,
  settleActiveTrouble,
  stoppedTroubleOf,
  type RetryInfo,
} from './runTroubleState'

/**
 * CUSTOM event withdrawing the round in progress (`{ message_id }`): an attempt that
 * died left part of it, and the run generates it again as a new message.
 */
export const ROUND_DISCARD_EVENT = 'round_discard'
export { ROUND_REMNANT_EVENT }

// Segment types that the state machine tracks
type SegmentKind = 'idle' | 'reasoning' | 'text' | 'tool_call'

const clearRetry = (message: Message) => {
  message.retryHint = undefined
  message.retryInfo = undefined
}

let nextStreamMsgSeq = 0
const nextStreamMsgId = () => `stream-${Date.now()}-${++nextStreamMsgSeq}`

export function createAgUiStreamHandler(config: StreamHandlerConfig): StreamHandler {
  const state: StreamHandlerState = {
    runClosed: false,
    assistantMsgId: config.initialAssistantMsgId || '',
    streamModel: config.model,
    streamAgent: config.agent,
    streamAgentName: config.agentName,
    streamMode: config.mode,
    streamImageParams: undefined,
  }

  // Internal segment state
  let activeMsg: Message | null = null
  let activeKind: SegmentKind = 'idle'
  let reasoningOwnerId: string | undefined
  let reasoningMessageId: string | undefined

  // Bind to pre-existing streaming message at init time
  if (config.initialAssistantMsgId) {
    const list = config.messagesMap.value[config.getConversationId()]
    const found = list?.find((m) => m.id === config.initialAssistantMsgId)
    if (found?.status === 'streaming') activeMsg = found
  }

  const syncAssistantMsgId = () => {
    state.assistantMsgId = activeMsg?.id || ''
  }

  // List helpers
  const getList = (): Message[] | undefined => config.messagesMap.value[config.getConversationId()]

  const ensureList = (): Message[] => {
    const id = config.getConversationId()
    if (!config.messagesMap.value[id]) config.messagesMap.value[id] = []
    return config.messagesMap.value[id]
  }

  const removeFromList = (msg: Message) => {
    const list = getList()
    if (!list) return
    const idx = list.indexOf(msg)
    if (idx >= 0) list.splice(idx, 1)
  }

  // Message helpers
  let replyRun: string | undefined
  let streamConnected = false
  const setStreamConnected = (connected: boolean) => {
    streamConnected = connected && !state.runClosed
    for (const msg of getList() ?? []) {
      if (msg.role === 'assistant' && msg.status === 'streaming') {
        msg.streamConnected = streamConnected
      }
    }
  }

  const makeAssistantMsg = (id: string, extra?: Partial<Message>): Message => ({
    id,
    conversationId: config.getConversationId(),
    role: 'assistant',
    content: '',
    timestamp: 0,
    replyRun,
    status: 'streaming',
    streamConnected,
    model: state.streamModel,
    speakerModel: state.streamModel,
    agent: state.streamAgent,
    agent_name: state.streamAgentName,
    mode: state.streamMode,
    ...(state.streamImageParams ? { runImageParams: state.streamImageParams } : {}),
    ...extra,
  })

  const sealMsg = (msg: Message) => {
    msg.streamConnected = false
    msg.status = 'sent'
    if (msg.reasoningStatus === 'thinking') msg.reasoningStatus = 'done'
  }

  // ---------------------------------------------------------------------------
  // Segment state machine
  // ---------------------------------------------------------------------------

  /**
   * Determines whether the incoming event kind requires a new message container.
   *
   * Decision table (order matters — first match wins):
   *  eventKind === 'tool_call'                           → true  (TC always new)
   *  activeMsg null or not streaming                     → true  (nothing to append to)
   *  activeKind === 'idle'                               → false (unclaimed placeholder, claim it)
   *  activeKind === 'tool_call'                          → true  (TC segment, non-TC must split)
   *  activeKind === eventKind                            → false (same kind, append)
   *  activeKind === 'reasoning' && eventKind === 'text'  → false (prelude, share container)
   *  else                                                → true
   */
  const needsNewSegment = (kind: SegmentKind): boolean => {
    if (kind === 'tool_call') return true
    if (!activeMsg || activeMsg.status !== 'streaming') return true
    if (activeKind === 'idle') return false
    if (activeKind === 'tool_call') return true
    if (activeKind === kind) return false
    if (activeKind === 'reasoning' && kind === 'text') return false
    return true
  }

  /** Seal the active message and clear tracking. */
  const sealActive = () => {
    if (activeMsg) sealMsg(activeMsg)
    activeMsg = null
    activeKind = 'idle'
    reasoningOwnerId = undefined
    reasoningMessageId = undefined
  }

  /**
   * Core routing function — replaces findMsg + ensurePlaceholder + prepareForContent + detachFromActiveTC.
   *
   * Returns the message to write into.
   */
  const ensureSegment = (kind: SegmentKind): Message => {
    if (activeMsg && !needsNewSegment(kind)) {
      // Claim idle placeholder or continue appending to same segment
      if (activeKind === 'idle') activeKind = kind
      if (activeKind === 'reasoning' && kind === 'text') activeKind = 'text'
      return activeMsg
    }

    // --- Need a new segment. Handle the outgoing activeMsg. ---

    if (kind === 'tool_call' && activeMsg?.status === 'streaming') {
      const hasPayload =
        hasMessageBody(activeMsg.content, activeMsg.images, activeMsg.imageItems) ||
        activeMsg.tool_calls?.length
      if (!hasPayload) {
        // TC claims the empty placeholder like text does: the waiting row on screen
        // (dots, reasoning) stays the row its tool call opens in, reasoning included.
        clearRetry(activeMsg)
        activeKind = kind
        return activeMsg
      }
      sealActive()
    } else if (activeKind === 'tool_call') {
      // Detach from TC without sealing — TC may still have a running tool call
      activeMsg = null
      activeKind = 'idle'
    } else {
      sealActive()
    }

    // --- Create new message ---

    const msg =
      kind === 'tool_call'
        ? makeAssistantMsg(nextStreamMsgId())
        : makeAssistantMsg(nextStreamMsgId(), { reasoning_content: '', images: [] })

    // Push into reactive list, then re-read from the array to capture the Vue Proxy
    // reference (plain objects pushed into a reactive array are only proxied on read-back).
    const list = ensureList()
    list.push(msg)
    activeMsg = list[list.length - 1] ?? msg
    activeKind = kind
    syncAssistantMsgId()
    return activeMsg
  }

  // ---------------------------------------------------------------------------
  // Lookup helpers
  // ---------------------------------------------------------------------------

  /**
   * External API: returns the currently active streaming message.
   * Falls back to list search for backward compatibility (pre-existing messages
   * not yet claimed by the segment state machine).
   */
  const findMsg = (): Message | undefined => {
    const list = getList()
    if (activeMsg && list?.includes(activeMsg)) return activeMsg
    // Fallback: search the list (handles initialAssistantMsgId and external callers)
    if (!list) return undefined
    for (let i = list.length - 1; i >= 0; i--) {
      const m = list[i]
      if (m && m.status === 'streaming' && m.role === 'assistant') {
        const hasRunningTC = m.tool_calls?.some((tc) => tc.status === 'running')
        if (!hasRunningTC) return m
      }
    }
    for (let i = list.length - 1; i >= 0; i--) {
      const m = list[i]
      if (m && m.id === state.assistantMsgId) return m
    }
    return undefined
  }

  const findTC = (id: string): { msg: Message; tc: ToolCallState } | undefined => {
    const list = getList()
    if (!list) return undefined
    for (let i = list.length - 1; i >= 0; i--) {
      const m = list[i]
      if (!m || m.superseded) continue
      const tc = m.tool_calls?.find((t) => t.id === id)
      if (tc) return { msg: m, tc }
    }
    return undefined
  }

  // A tool result's images and display metadata, whether in the result's own frame or in
  // the tool_result_metadata after it. A settled question is forgotten even with no card
  // here.
  const showToolResult = (toolCallId: string, display: unknown, images: MessageImageItem[]) => {
    const meta = displayMeta(display)
    if (meta?.askUser)
      forgetSettledQuestion(config.getConversationId(), toolCallId, meta.askUser.status)
    const found = findTC(toolCallId)
    if (!found) return
    if (meta?.sandboxLocked && !found.tc.meta?.sandboxLocked) machineMountHooks()?.sandboxDenied?.()
    imageEvents.applyToolImages(found.tc, images)
    if (meta) found.tc.meta = { ...found.tc.meta, ...meta }
  }

  // ---------------------------------------------------------------------------
  // Terminal helpers
  // ---------------------------------------------------------------------------

  // finished: the run ended cleanly; else it was stopped or cut off.
  const closeAllStreaming = (finished = false) => {
    settleTrouble(finished)
    setStreamConnected(false)
    const list = getList()
    if (!list) return
    for (const m of list) {
      if (m.role !== 'assistant') continue
      clearRetry(m)
      if (m.status === 'streaming') {
        // Preserve the live text-channel boundary for a bubble that has not
        // painted yet. MessageBubble uses it to animate a complete late burst
        // from the shared waiting dots instead of treating it as history.
        if (m.content?.trim()) m.contentStreamEnded = true
        m.status = 'sent'
      }
      if (m.reasoningStatus === 'thinking') m.reasoningStatus = 'done'
      if (m.tool_calls) {
        for (const tc of m.tool_calls) {
          tc.awaitingResult = false
          if (tc.status === 'running') tc.status = 'done'
          // A question still open when the stream closes can no longer be answered here.
          if (tc.meta?.askUser?.status === 'pending' && tc.result === undefined) {
            const { kind, prompt } = tc.meta.askUser
            tc.meta = {
              ...tc.meta,
              askUser: {
                status: 'cancelled',
                ...(kind ? { kind } : {}),
                ...(prompt ? { prompt } : {}),
              },
            }
          }
        }
      }
    }
    activeMsg = null
    activeKind = 'idle'
    reasoningOwnerId = undefined
    reasoningMessageId = undefined
  }

  // A stop is the user's own act, not a failure: streaming closes as on
  // RUN_FINISHED and the run-level notice says it stopped. A reply that never
  // produced anything is not persisted, so it is dropped, unless it holds the
  // run's trouble line: then it stays, as a stopped entry.
  const closeStopped = () => {
    const stopped = activeMsg?.status === 'streaming' ? activeMsg : null
    closeAllStreaming()
    if (!stopped || !isEmptySegment(stopped)) return
    if (stopped.trouble) stopped.incomplete = true
    else removeFromList(stopped)
  }

  const handleDone = () => {
    if (state.runClosed) return
    closeAllStreaming(true)
    state.runClosed = true
    config.onRunComplete()
  }

  // A text/reasoning/image event identifies its message, even when tool events
  // were interleaved. Reuse that row instead of splitting on arrival order.
  const ensureBody = (
    messageId: string | undefined,
    kind: 'text' | 'reasoning'
  ): Message | null => {
    if (state.assistantMsgId && !getList()) return null
    const existing = messageId ? getList()?.find((m) => m.id === messageId) : undefined
    if (existing) {
      if (
        activeMsg &&
        activeMsg !== existing &&
        !activeMsg.sourceMessageId &&
        isEmptySegment(activeMsg)
      ) {
        removeFromList(activeMsg)
      }
      if (activeMsg !== existing && activeKind !== 'tool_call') sealActive()
      activeMsg = existing
      activeKind = kind
      existing.status = 'streaming'
      existing.streamConnected = streamConnected
      syncAssistantMsgId()
      return existing
    }
    if (messageId && activeMsg?.sourceMessageId && activeMsg.sourceMessageId !== messageId) {
      if (activeKind === 'tool_call') {
        activeMsg = null
        activeKind = 'idle'
      } else sealActive()
    }
    const msg = ensureSegment(kind)
    if (messageId) {
      msg.id = messageId
      msg.sourceMessageId = messageId
      const list = getList()
      if (list) restoreBodyThinking(list, msg, messageId)
      syncAssistantMsgId()
    }
    return msg
  }

  const isEmptySegment = (msg: Message) =>
    !hasMessageBody(msg.content, msg.images, msg.imageItems) &&
    !msg.reasoning_content &&
    !msg.tool_calls?.length

  // A delivered inbox turn joins between rounds (or before a wake run's first
  // round). Replays and DB snapshots already hold it under the same id.
  const deliverInbox = (entry: InboxEntry): Message | undefined => {
    if (!entry.message) return undefined
    const list = ensureList()
    const existing = entry.message_id ? list.find((m) => m.id === entry.message_id) : undefined
    if (existing) return existing
    // Notifications (e.g. a tool moved to the background finishing) render as
    // collapsed system context, not as the user's own bubble.
    const toMessage = entry.kind === 'user_message' ? sessionMessageToMessage : inboxNoticeToMessage
    const msg = toMessage(entry.message, config.getConversationId(), list.length)
    if (entry.message_id) {
      msg.id = entry.message_id
      msg.sourceMessageId = entry.message_id
    }
    msg.timestamp = entry.content_at ?? msg.timestamp
    msg.contentEnd = msg.timestamp
    msg.inboxId = entry.seq
    // The next round waits below the delivered turn, even before its first event.
    let placeholder: Message | undefined
    if (
      activeMsg?.status === 'streaming' &&
      activeKind !== 'tool_call' &&
      isEmptySegment(activeMsg)
    ) {
      placeholder = activeMsg
      removeFromList(activeMsg)
    } else if (activeKind !== 'tool_call') {
      sealActive()
    }
    list.push(msg)
    const inserted = list[list.length - 1] ?? msg
    activeMsg = null
    activeKind = 'idle'
    const nextPlaceholder = placeholder ?? makeAssistantMsg(`stream-inbox-${entry.seq}`)
    list.push(nextPlaceholder)
    activeMsg = list[list.length - 1] ?? nextPlaceholder
    syncAssistantMsgId()
    return inserted
  }

  // What went wrong on the run's request path: one record for the run, shown
  // under the last row of the reply that has something on screen (an empty
  // placeholder is not shown; nor an earlier run's interrupted row, which folds
  // away under the continue), or on the run's own row while it has none.
  let trouble: RunTrouble | undefined
  // The row the record is on, and the run's stop as the server said it (run_stopped).
  let troubleRow: Message | undefined
  let runStop: RunStop | undefined
  const troubleTarget = () => findTroubleTarget(getList() ?? [], activeMsg) ?? ensureSegment('text')
  // The line stays where it happened: under what its row showed by then, or, on a
  // row that showed nothing yet, above what the row goes on to show. A recovery
  // is the same line, where it was.
  const showTrouble = (next: RunTrouble, on?: Message) => {
    const list = getList() ?? []
    const msg = on ?? troubleTarget()
    const earlier = msg === lineRow() ? trouble : undefined
    trouble = placeTrouble(next, !messageShowsContent(msg), earlier)
    for (const m of list) if (m !== msg && m.trouble) m.trouble = undefined
    msg.trouble = trouble
    troubleRow = msg
  }
  // The row the line is on, while it is still in the list.
  const lineRow = () => (troubleRow && getList()?.includes(troubleRow) ? troubleRow : undefined)
  const clearTroubleLine = (row?: Message) => {
    const target = row ?? lineRow()
    if (target && toRaw(target.trouble) === toRaw(trouble)) target.trouble = undefined
    trouble = undefined
    troubleRow = undefined
  }
  // A run_retry put its hint on some row: the dock says the run retries.
  let retryShown = false
  const clearRetries = () => {
    retryShown = false
    for (const m of getList() ?? []) clearRetry(m)
  }
  // The run puts out something again: the dock no longer says it retries, and
  // retries that were under way served. A pure slow-TTFT notice clears instead
  // of turning into "0 次重试后恢复".
  const outputAgain = (msg: Message) => {
    if (retryShown) clearRetries()
    if (!trouble) return
    const row = lineRow() ?? msg
    if (isPureSlowTtft(trouble)) {
      clearTroubleLine(row)
      return
    }
    if (isActiveTrouble(trouble)) showTrouble(recoveredTrouble(trouble), row)
    else if (row !== troubleRow) showTrouble(trouble, row)
  }
  // The run ended: an active line settles (pure slow-TTFT clears; overlaid
  // slow-TTFT restores its switched/recovered state; retrying settles).
  const settleTrouble = (finished: boolean) => {
    if (!trouble || !isActiveTrouble(trouble)) return
    const row = lineRow()
    if (
      row &&
      (row.superseded || (row.trouble !== undefined && toRaw(row.trouble) !== toRaw(trouble)))
    ) {
      trouble = undefined
      troubleRow = undefined
      return
    }
    const next = settleActiveTrouble(trouble, finished, runStop)
    if (!next) {
      clearTroubleLine(row)
      return
    }
    const home = row ?? (finished ? findTroubleHome(getList() ?? []) : undefined)
    if (home) showTrouble(next, home)
    else trouble = next
  }

  const discardRound = (messageId: string, preserved: boolean) => {
    const list = ensureList()
    // The run's retry hint and trouble line outlive the round; its retry notice
    // may arrive before or after the discard.
    let retryHint = activeMsg?.retryHint
    let retryInfo = activeMsg?.retryInfo
    for (let i = list.length - 1; messageId && i >= 0; i--) {
      const m = list[i]
      if (!m || m.sourceMessageId !== messageId) continue
      retryHint ??= m.retryHint
      retryInfo ??= m.retryInfo
      if (preserved) supersedeMessage(m)
      else list.splice(i, 1)
    }
    reasoningOwnerId = undefined
    reasoningMessageId = undefined
    if (!activeMsg || activeMsg.status !== 'streaming' || !list.includes(activeMsg)) {
      const replacement = makeAssistantMsg(nextStreamMsgId(), { reasoning_content: '', images: [] })
      list.push(replacement)
      activeMsg = list[list.length - 1] ?? replacement
    } else imageEvents.clearMessageImageFields(activeMsg)
    if (retryHint) activeMsg.retryHint = retryHint
    if (retryInfo) activeMsg.retryInfo = retryInfo
    // A removed or folded row hands the run's trouble line to its replacement.
    if (trouble && (!lineRow() || troubleRow?.superseded)) showTrouble(trouble, activeMsg)
    activeKind = 'idle'
    syncAssistantMsgId()
  }

  const applyRoundRemnant = (raw: unknown) => {
    if (
      reconcileRoundRemnant(raw, {
        list: ensureList(),
        isPersisted,
        makeAssistantMsg,
      })
    ) {
      activeMsg = null
      activeKind = 'idle'
      reasoningOwnerId = undefined
      reasoningMessageId = undefined
      syncAssistantMsgId()
    }
  }

  // Event handler

  // A DB snapshot can overtake the round boundary while reconnecting. These
  // assistant payloads are complete; tool results can still arrive afterwards.
  const isPersisted = (id: string | undefined): boolean =>
    !!id && !!getList()?.some((m) => m.sourceMessageId === id && m.dbId !== undefined)

  const handleEvent = (event: AguiEvent) => {
    if (!streamConnected) setStreamConnected(true)
    switch (event.type) {
      case 'RUN_STARTED': {
        const run = runInfo(event)
        replyRun = run.execId || event.runId
        if (run.model) state.streamModel = run.model
        if (run.mode) state.streamMode = run.mode
        if (run.mode || run.agentId) state.streamAgent = run.agentId
        if (run.mode || run.agentName !== undefined) state.streamAgentName = run.agentName
        state.streamImageParams = normalizeRunStartedImageParams(run.imageParams)
        config.onRunStarted?.(event)

        // Bind to existing streaming msg or create a placeholder (skipped for compact-only runs).
        if (run.runKind !== 'compact' && (!activeMsg || activeMsg.status !== 'streaming')) {
          const existing = getList()?.findLast(
            (m) => m.role === 'assistant' && m.status === 'streaming'
          )
          if (existing) {
            activeMsg = existing
          } else {
            const l = ensureList()
            const created = makeAssistantMsg(nextStreamMsgId(), {
              reasoning_content: '',
              images: [],
            })
            l.push(created)
            activeMsg = l[l.length - 1] ?? created // re-read Proxy from reactive array
          }
          activeKind = 'idle'
          syncAssistantMsgId()
        }

        if (activeMsg) {
          activeMsg.replyRun = replyRun
          if (run.model) {
            activeMsg.model = run.model
            activeMsg.speakerModel = run.model
          }
          if (run.mode) activeMsg.mode = run.mode
          if (run.mode || run.agentId) activeMsg.agent = run.agentId
          if (run.mode || run.agentName !== undefined) activeMsg.agent_name = run.agentName
          if (state.streamImageParams) activeMsg.runImageParams = state.streamImageParams
        }
        break
      }

      case 'TEXT_MESSAGE_START': {
        if (isPersisted(event.messageId)) break
        const msg = ensureBody(event.messageId, 'text')
        if (msg) msg.contentStreamEnded = false
        break
      }

      case 'REASONING_START': {
        reasoningOwnerId = event.messageId
        reasoningMessageId = undefined
        if (isPersisted(reasoningOwnerId)) break
        const msg = ensureBody(reasoningOwnerId, 'reasoning')
        if (msg) msg.reasoningStatus = 'thinking'
        break
      }
      case 'REASONING_MESSAGE_START': {
        if (isPersisted(reasoningOwnerId)) break
        reasoningMessageId = event.messageId
        const msg = ensureBody(reasoningOwnerId, 'reasoning')
        if (msg) msg.reasoningStatus = 'thinking'
        break
      }
      case 'REASONING_MESSAGE_CONTENT': {
        if (isPersisted(reasoningOwnerId)) break
        if (event.messageId) reasoningMessageId = event.messageId
        const msg = ensureBody(reasoningOwnerId, 'reasoning')
        if (msg) {
          outputAgain(msg)
          if (event.delta) touchContent(msg, event, replyRun)
          msg.reasoning_content = (msg.reasoning_content || '') + event.delta
          msg.reasoningStatus = 'thinking'
        }
        break
      }
      case 'REASONING_MESSAGE_END': {
        if (
          event.messageId &&
          (reasoningMessageId
            ? event.messageId !== reasoningMessageId
            : !reasoningOwnerId && (!activeMsg || activeMsg.id !== event.messageId))
        ) {
          break
        }
        const target =
          (reasoningOwnerId ? getList()?.find((m) => m.id === reasoningOwnerId) : undefined) ??
          activeMsg
        if (target && target.reasoningStatus === 'thinking') {
          target.reasoningStatus = 'done'
        }
        reasoningMessageId = undefined
        break
      }
      case 'REASONING_END': {
        const endId = event.messageId
        if (reasoningOwnerId && endId && endId !== reasoningOwnerId) {
          // Stale or foreign REASONING_END: close only its own message if present,
          // never the currently active reasoning owner.
          const own = getList()?.find((m) => m.id === endId)
          if (own && own.reasoningStatus === 'thinking') own.reasoningStatus = 'done'
          break
        }
        const target =
          (endId ? getList()?.find((m) => m.id === endId) : undefined) ??
          (activeMsg && (!endId || activeMsg.id === endId) ? activeMsg : undefined)
        if (target && target.reasoningStatus === 'thinking') {
          target.reasoningStatus = 'done'
        }
        reasoningOwnerId = undefined
        reasoningMessageId = undefined
        break
      }

      case 'TEXT_MESSAGE_CONTENT': {
        if (isPersisted(event.messageId)) break
        const msg = ensureBody(event.messageId, 'text')
        if (msg) {
          outputAgain(msg)
          msg.contentStreamEnded = false
          msg.streamConnected = streamConnected
          if (event.delta) touchContent(msg, event, replyRun)
          msg.content += event.delta
          if (msg.reasoningStatus === 'thinking') msg.reasoningStatus = 'done'
        }
        break
      }
      case 'TEXT_MESSAGE_END': {
        // End reception without sealing the tail row: kind transitions still own segmentation.
        const list = getList()
        const msg = list?.find((item) => item.id === event.messageId)
        if (!msg) break
        msg.contentStreamEnded = true
        // Text that arrived after its round's tools reclaimed the row above them. The round
        // is over, so what the run says next (a retry, the next round) belongs below them.
        if (msg === activeMsg && list?.at(-1) !== msg) sealActive()
        break
      }

      case 'TOOL_CALL_START': {
        if (
          event.parentMessageId &&
          activeMsg?.sourceMessageId &&
          event.parentMessageId !== activeMsg.sourceMessageId &&
          activeKind !== 'tool_call'
        ) {
          sealActive()
        }
        const id = toolMessageId(event.parentMessageId, event.toolCallId)
        const existing = getList()?.find((m) => m.id === id)
        if (existing) {
          activeMsg = existing
          activeKind = 'tool_call'
          syncAssistantMsgId()
          break
        }
        if (isPersisted(event.parentMessageId)) break
        if (activeMsg && separatesToolPrelude(activeMsg, event)) sealActive()
        const msg = ensureSegment('tool_call')
        touchContent(msg, event, replyRun)
        msg.id = id
        msg.sourceMessageId = event.parentMessageId
        msg.tool_calls = [
          {
            contentAt: event.timestamp ?? msg.contentEnd,
            previousContentAt: previousContentAt(event),
            id: event.toolCallId,
            name: event.toolCallName || 'tool_call',
            status: 'running',
          },
        ]
        syncAssistantMsgId()
        outputAgain(msg)
        break
      }

      case 'TOOL_CALL_ARGS': {
        const found = findTC(event.toolCallId)
        if (isPersisted(found?.msg.sourceMessageId)) break
        if (found) {
          const prev = typeof found.tc.args === 'string' ? found.tc.args : ''
          found.tc.args = prev + event.delta
        }
        break
      }
      case 'TOOL_CALL_END': {
        // END = args streaming finished. NOT tool completion (that's RESULT).
        const found = findTC(event.toolCallId)
        if (!found || isPersisted(found.msg.sourceMessageId)) break
        // Seal args for typewriter ordering, but keep execution visibly running.
        found.tc.awaitingResult = found.tc.result === undefined && found.tc.status !== 'error'
        if (found.tc.status === 'running') found.tc.status = 'done'
        sealMsg(found.msg)
        if (found.msg === activeMsg) {
          activeMsg = null
          activeKind = 'idle'
          syncAssistantMsgId()
        }
        break
      }
      case 'TOOL_CALL_RESULT': {
        const found = findTC(event.toolCallId)
        if (found) {
          found.tc.awaitingResult = false
          found.tc.result = contentText(event.content)
          if (found.tc.name === 'Preview') recordPreviewClose(found.tc.result)
          const envFocus = customGuards.parseEnvironmentToolFocus(found.tc.name, found.tc.result)
          if (envFocus) config.onEnvironmentFocus?.(envFocus)
          found.tc.status = 'done'
        }
        showToolResult(
          event.toolCallId,
          toolResultDisplay(event),
          imageEvents.resultImageItems(event)
        )
        break
      }

      case 'CUSTOM': {
        const name = mochyName(event)
        if (name === 'image_content' && event.value) {
          const value = event.value as Record<string, string>
          if (isPersisted(value.message_id)) break
          const msg = ensureBody(value.message_id, 'text')
          if (msg) {
            outputAgain(msg)
            if (imageEvents.applyImageContentEvent(msg, event.value))
              touchContent(msg, event, replyRun)
          }
        } else if (name === 'run_retry' && event.value) {
          const v = event.value as RetryInfo
          // A recovery can follow a completed tool row. Clear the previous hint
          // across segments without creating an empty reply for the clear event.
          clearRetries()
          if (v.phase === 'recovered') {
            // The computer came back and its request went through.
            if (trouble?.state === 'retrying' && trouble.machine)
              showTrouble(recoveredTrouble(trouble), lineRow())
            break
          }
          // The dock's run row says it retries; the reply's line says the rest.
          const row = troubleTarget()
          row.retryInfo = { ...v }
          row.retryHint = formatRetryHint(v)
          retryShown = true
          const next = nextRetryTrouble(v, trouble, Date.now())
          if (next) showTrouble(next, row)
        } else if (name === 'provider_fallback' && isProviderFallbackInfo(event.value)) {
          clearRetries()
          showTrouble(nextFallbackTrouble(event.value, trouble, Date.now()))
        } else if (name === 'run_stopped') {
          // How the run stopped on its channels; its RUN_ERROR follows.
          runStop = parseRunStop(event.value)
        } else if (name === 'tool_progress' && customGuards.isToolProgressEvent(event.value)) {
          // 工具进度（仅 live）：传输进度，或子 agent 的轮次。结果已到就不再回退，避免迟到的进度覆盖终态
          const { tool_call_id, done, total, bytes, total_bytes, round } = event.value
          const found = findTC(tool_call_id)
          if (found && found.tc.result === undefined) {
            const progress = { done, total, bytes, total_bytes }
            found.tc.meta = {
              ...found.tc.meta,
              progress: Number.isFinite(round) ? { ...progress, round } : progress,
            }
          }
        } else if (name === 'ask_user_question') {
          // Live state only; the settled answers arrive with tool_result_metadata.
          const parsed = parseAskUserEvent(event.value)
          if (parsed)
            forgetSettledQuestion(config.getConversationId(), parsed.toolCallId, parsed.meta.status)
          const found = parsed && findTC(parsed.toolCallId)
          if (found) applyAskUserState(found.tc, parsed.meta)
        } else if (name === 'inbox_delivered' && isInboxEntry(event.value)) {
          const entry = normalizeInboxEntry(event.value)
          // Insert first: an optional call would skip evaluating its arguments.
          const inserted = deliverInbox(entry)
          config.onInboxDelivered?.(entry, inserted)
        } else if (name === 'message_usage' && event.value) {
          // A round's tokens, sent as it ends; history carries the same value.
          const v = event.value as { message_id?: unknown; usage?: unknown }
          const usage = parseTokenUsage(v.usage)
          const id = typeof v.message_id === 'string' ? v.message_id : undefined
          const entry = id && getList()?.find((m) => (m.sourceMessageId ?? m.id) === id)
          if (entry && usage) entry.usage = usage
        } else if (name === 'reasoning_duration' && event.value) {
          // A thought's time, sent as it ends; history carries the same value.
          const v = event.value as { message_id?: unknown; duration_ms?: unknown }
          const id = typeof v.message_id === 'string' ? v.message_id : undefined
          const entry =
            id &&
            getList()?.find((m) => (m.sourceMessageId ?? m.id) === id && !!m.reasoning_content)
          if (entry && typeof v.duration_ms === 'number') entry.reasoningMs = v.duration_ms
        } else if (name === ROUND_DISCARD_EVENT) {
          const value = event.value as { message_id?: unknown; preserved?: unknown } | null
          if (typeof value?.message_id === 'string')
            discardRound(value.message_id, value.preserved === true)
        } else if (name === ROUND_REMNANT_EVENT) {
          applyRoundRemnant(event.value)
        } else if (name === 'machine_mount') {
          const machineId = (event.value as { machine_id?: unknown } | null)?.machine_id
          if (typeof machineId === 'string') config.onMachineMount?.(machineId)
        } else if (name === 'context_state') {
          const contextState = customGuards.parseContextState(event.value)
          if (contextState) config.onContextState?.(contextState)
        } else if (name === 'inbox_withdrawn' && Array.isArray(event.value)) {
          const entries = event.value.filter(isInboxEntry).map(normalizeInboxEntry)
          if (entries.length > 0) config.onInboxWithdrawn?.(entries)
        } else if (name === 'message_display' && event.value) {
          imageEvents.applyMessageDisplayEvent(getList(), activeMsg, event.value)
        } else if (name === 'tool_result_metadata' && event.value) {
          // A result's metadata when the result's own frame did not carry it.
          const v = event.value as { tool_call_id?: string; images?: unknown }
          if (v.tool_call_id) showToolResult(v.tool_call_id, v, parseToolImageItems(v.images))
        } else if (name === 'compaction_started') {
          const target = customGuards.parseContextCompaction(event.value)
          if (target) config.onCompactionStarted?.(target)
        } else if (name === 'context_notice') {
          const notice = customGuards.parseContextNotice(event.value)
          if (notice)
            insertLiveContextNotice(ensureList(), notice, config.getConversationId(), activeMsg)
        }
        break
      }

      case 'STEP_STARTED':
      case 'STEP_FINISHED':
        config.onStep?.(event.stepName, event.type === 'STEP_STARTED')
        break

      case 'ACTIVITY_SNAPSHOT': {
        const start =
          event.activityType === 'context_compaction'
            ? customGuards.parseContextCompaction(event.content)
            : undefined
        const list = start ? getList() : undefined
        if (start && list) {
          markContextStart(list, start)
          config.onCompactionCompleted?.(start)
        }
        break
      }

      case 'RUN_FINISHED':
        // Stopped, maybe while it retried: nothing waits any more, the line ends there.
        if (isCancelled(event)) closeStopped()
        else closeAllStreaming(true)
        state.runClosed = true
        config.onRunComplete()
        break

      case 'RUN_ERROR': {
        // Ensure we have a message to attach the error to
        if (!activeMsg || activeMsg.status !== 'streaming') {
          const placeholder = makeAssistantMsg(nextStreamMsgId(), {
            reasoning_content: '',
            images: [],
          })
          const l = ensureList()
          l.push(placeholder)
          activeMsg = l[l.length - 1] ?? placeholder // re-read Proxy from reactive array
          activeKind = 'idle'
          syncAssistantMsgId()
        }
        const errored = activeMsg
        errored.status = 'error'
        const errorMessage =
          event.message ||
          (event.code === 'image_undeliverable' ? t('chat.error.imageUndeliverable') : '')
        // The reply's line already says the request failed: the error as the server wrote it.
        errored.errorText = errorMessage
        // A run that ends in error shows it as its trouble's last attempt, on the
        // row the error is on; how it stopped is what run_stopped said, if anything.
        const last = stoppedTroubleOf(trouble, runStop)
        showTrouble(
          {
            ...last,
            ...(event.code ? { failureKind: event.code } : {}),
            attempts: [
              ...last.attempts,
              { at: Date.now(), channel: last.channel, error: errorMessage },
            ],
          },
          errored
        )
        closeAllStreaming()
        config.onRunError?.(errored)

        state.runClosed = true
        config.onRunComplete()
        break
      }
    }
  }

  // The same run streamed again after a resync: its replay rebuilds the record.
  const resetForNewStream = (assistantMsgId: string) => {
    reasoningOwnerId = undefined
    reasoningMessageId = undefined
    trouble = undefined
    troubleRow = undefined
    runStop = undefined
    const list = getList()
    activeMsg = list?.find((m) => m.id === assistantMsgId) ?? null
    activeKind = 'idle'
    state.assistantMsgId = assistantMsgId
    state.runClosed = false
  }

  const forceClose = () => {
    closeAllStreaming()
    state.runClosed = true
  }

  return {
    handleEvent,
    handleDone,
    setStreamConnected,
    findMsg,
    findTC,
    closeAllStreaming: () => closeAllStreaming(),
    closeStopped,
    settleTrouble,
    state,
    resetForNewStream,
    forceClose,
  }
}

// Failed calls may return plain text. A close result also identifies an
// already inactive preview (closed: false).
function recordPreviewClose(content: string) {
  let result
  try {
    result = JSON.parse(content)
  } catch {
    return
  }
  if (
    typeof result?.closed === 'boolean' &&
    typeof result.preview_id === 'string' &&
    result.preview_id
  ) {
    usePreviewRevocations().markInactive(result.preview_id)
  }
}
