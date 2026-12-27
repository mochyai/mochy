import type { Message, TodoMeta } from '../types'
import { displaySources, type DisplayMessage } from '../groupToolCallMessages'
import { isTodoWriteToolName, isToolCallFailed } from './toolClassification'

export type TodoChapterStatus =
  | 'in_progress'
  | 'completed'
  | 'cancelled'
  | 'blocked'
  | 'failed'
  | 'aborted'

export type ChapterDividerState = 'compacting' | 'completed'

export interface RowDivider {
  state: ChapterDividerState
  summary?: string
  source: DisplayMessage
}

export interface TodoChapterSummary {
  id: string
  aliases: string[]
  isPartialTail: boolean
  title: string
  status: TodoChapterStatus
  stepCount: number
  startedAt?: number
  finishedAt?: number
  expanded: boolean
  forceExpanded: boolean
  lastMessageId: string
  memberMessageIds: string[]
}

export type ChatVirtualRow =
  | {
      kind: 'chapter'
      id: string
      chapter: TodoChapterSummary
      labelSource: DisplayMessage
      divider?: RowDivider
    }
  | {
      kind: 'message'
      id: string
      msg: DisplayMessage
      displayIdx: number
      chapterId?: string
      divider?: RowDivider
    }

export interface TodoChapterProjection {
  rows: ChatVirtualRow[]
  chapters: Map<string, TodoChapterSummary>
  chapterIdByMessageId: Map<string, string>
}

export interface ProjectTodoChaptersOptions {
  displayMessages: readonly DisplayMessage[]
  superseded?: ReadonlySet<Message>
  overrides?: ReadonlyMap<string, boolean>
  runActive: boolean
  lastRunStatus?: string
  dividerStateOf: (msg: Message) => ChapterDividerState | undefined
}

/**
 * Atomic update_plan boundary message emitted by sessionMappers / agUiStreamHandler.
 * Multi-tool showcase messages (such as demoConversation) carry other tools or body text
 * and therefore stay untouched.
 */
export function isTodoWriteMessage(msg: Message | undefined): boolean {
  return (
    !!msg &&
    msg.role === 'assistant' &&
    !msg.hidden &&
    !msg.content.trim() &&
    !msg.images?.length &&
    !msg.imageItems?.length &&
    msg.tool_calls?.length === 1 &&
    msg.tool_calls[0] !== undefined &&
    isTodoWriteToolName(msg.tool_calls[0].name)
  )
}

export function hasPendingAskUser(msg: Message): boolean {
  return displaySources(msg).members.some((member) =>
    member.tool_calls?.some((tc) => tc.meta?.askUser?.status === 'pending')
  )
}

/** True when the chapter contains an error message or its latest work tool (or failed update_plan) failed without later recovery. */
function hasUnresolvedFailure(innerMessages: readonly DisplayMessage[]): boolean {
  const members = innerMessages.flatMap((msg) => displaySources(msg).members)
  if (members.some((m) => m.status === 'error')) return true
  for (let i = members.length - 1; i >= 0; i--) {
    const member = members[i]
    if (!member) continue
    const relevantTools = (member.tool_calls ?? []).filter(
      (tc) => !isTodoWriteToolName(tc.name) || isToolCallFailed(tc)
    )
    if (relevantTools.length > 0) return relevantTools.some(isToolCallFailed)
  }
  return false
}

/**
 * Counts work steps spent inside a chapter, invariant between friendly and classic merged modes.
 * Excludes update_plan plan bookkeeping calls; falls back to assistant prose turns when no tools ran.
 */
export function countChapterSteps(innerMessages: readonly DisplayMessage[]): number {
  let toolSteps = 0
  let proseSteps = 0

  for (const msg of innerMessages) {
    for (const member of displaySources(msg).members) {
      for (const tc of member.tool_calls ?? []) {
        if (!isTodoWriteToolName(tc.name)) toolSteps++
      }
      if (!member.hidden && member.role === 'assistant' && member.content.trim()) {
        proseSteps++
      }
    }
  }

  return toolSteps > 0 ? toolSteps : proseSteps
}

interface InnerRowDraft {
  msg: DisplayMessage
  displayIdx: number
  dividerClaimed?: boolean
}

interface OpenChapterDraft {
  id: string
  aliases: string[]
  isPartialTail: boolean
  step: number
  title: string
  labelSource: DisplayMessage
  lastMessageId: string
  inner: InnerRowDraft[]
  divider?: RowDivider
  hasInteriorDivider: boolean
  hasInteriorFork: boolean
}

function lookupOverride(
  overrides: ReadonlyMap<string, boolean> | undefined,
  id: string,
  aliases: readonly string[]
): boolean | undefined {
  if (!overrides) return undefined
  if (overrides.has(id)) return overrides.get(id)
  for (const alias of aliases) {
    if (overrides.has(alias)) return overrides.get(alias)
  }
  return undefined
}

const isSupersededMessage = (msg: DisplayMessage, superseded?: ReadonlySet<Message>) =>
  !!superseded && displaySources(msg).members.every((m) => superseded.has(m))

const isRealTurnBoundary = (msg: DisplayMessage) =>
  msg.role !== 'assistant' && !(msg.hidden && msg.continuesRun)

const isInteriorFork = (msg: DisplayMessage) => !!msg.startsBranch || (msg.branch?.total ?? 1) > 1

function isClosedStepCompleted(draft: OpenChapterDraft, meta: TodoMeta): boolean {
  if (meta.action === 'advance') return true
  if (meta.action === 'clear') return false
  if (meta.action === 'replace' || meta.action === 'complete' || meta.action === 'init') {
    return (
      !!meta.completed?.some((c) => c.content === draft.title) ||
      meta.todos.some((t) => t.content === draft.title && t.status === 'completed')
    )
  }
  return (
    !!meta.completed?.some((c) => c.step === draft.step || c.content === draft.title) ||
    meta.todos[draft.step - 1]?.status === 'completed'
  )
}

export function projectTodoChapters(options: ProjectTodoChaptersOptions): TodoChapterProjection {
  const { displayMessages, superseded, overrides, runActive, lastRunStatus, dividerStateOf } =
    options

  const rows: ChatVirtualRow[] = []
  const chapters = new Map<string, TodoChapterSummary>()
  const chapterIdByMessageId = new Map<string, string>()

  let openChapter: OpenChapterDraft | null = null
  let seenAnyPlanInWindow = false
  let closingUpdate: DisplayMessage | undefined
  let unclaimedWork: Array<{ msg: DisplayMessage; displayIdx: number }> = []
  let pendingInFlightTodos: Array<{ msg: DisplayMessage; displayIdx: number }> = []

  const dividerOf = (msg: DisplayMessage): RowDivider | undefined => {
    const state = dividerStateOf(msg)
    return state
      ? { state, summary: state === 'completed' ? msg.compactionSummary : undefined, source: msg }
      : undefined
  }

  const emitMessageRow = (
    msg: DisplayMessage,
    displayIdx: number,
    extra: { chapterId?: string; dividerClaimed?: boolean } = {}
  ) => {
    const divider = extra.dividerClaimed ? undefined : dividerOf(msg)
    rows.push({
      kind: 'message',
      id: msg.id,
      msg,
      displayIdx,
      ...(extra.chapterId ? { chapterId: extra.chapterId } : {}),
      ...(divider ? { divider } : {}),
    })
  }

  const flushUnclaimedAsMessages = () => {
    for (const item of unclaimedWork) emitMessageRow(item.msg, item.displayIdx)
    unclaimedWork = []
  }

  const appendToOpenChapter = (
    draft: OpenChapterDraft,
    msg: DisplayMessage,
    displayIdx: number,
    msgDivider: RowDivider | undefined
  ) => {
    if (msgDivider) draft.hasInteriorDivider = true
    if (isInteriorFork(msg)) draft.hasInteriorFork = true
    draft.inner.push({ msg, displayIdx })
    if (msg.role === 'assistant') draft.lastMessageId = msg.id
  }

  const flushPendingInFlightIntoStream = () => {
    if (pendingInFlightTodos.length === 0) return
    const items = pendingInFlightTodos
    pendingInFlightTodos = []
    for (const item of items) {
      const msgDivider = dividerOf(item.msg)
      if (openChapter) appendToOpenChapter(openChapter, item.msg, item.displayIdx, msgDivider)
      else {
        flushUnclaimedAsMessages()
        emitMessageRow(item.msg, item.displayIdx)
      }
    }
  }

  const flushChapter = (
    draft: OpenChapterDraft,
    status: TodoChapterStatus,
    defaultExpanded: boolean,
    extraForceExpanded: boolean,
    boundary?: DisplayMessage
  ) => {
    const innerMessages = draft.inner.map((entry) => entry.msg)
    const forceExpanded =
      extraForceExpanded ||
      draft.hasInteriorDivider ||
      draft.hasInteriorFork ||
      innerMessages.some(hasPendingAskUser)

    const expanded = forceExpanded
      ? true
      : (lookupOverride(overrides, draft.id, draft.aliases) ?? defaultExpanded)

    const memberMessageIds = innerMessages.map((m) => m.id)
    // 相邻两段共用同一条计划更新的时间。历史截断时不知道真正的开始时间。
    const startedAt = draft.labelSource.contentEnd ?? draft.labelSource.timestamp
    const end = boundary ?? innerMessages.at(-1)
    const running = !boundary && runActive && (status === 'in_progress' || status === 'blocked')
    const chapterSummary: TodoChapterSummary = {
      id: draft.id,
      aliases: draft.aliases,
      isPartialTail: draft.isPartialTail,
      title: draft.title,
      status,
      stepCount: countChapterSteps(innerMessages),
      startedAt: !draft.isPartialTail && startedAt > 0 ? startedAt : undefined,
      finishedAt: running ? undefined : (end?.contentEnd ?? end?.timestamp),
      expanded,
      forceExpanded,
      lastMessageId: draft.lastMessageId,
      memberMessageIds,
    }

    chapters.set(draft.id, chapterSummary)
    for (const id of memberMessageIds) chapterIdByMessageId.set(id, draft.id)

    rows.push({
      kind: 'chapter',
      id: draft.id,
      chapter: chapterSummary,
      labelSource: draft.labelSource,
      ...(draft.divider ? { divider: draft.divider } : {}),
    })

    if (expanded) {
      for (const entry of draft.inner) {
        emitMessageRow(entry.msg, entry.displayIdx, {
          chapterId: draft.id,
          dividerClaimed: entry.dividerClaimed,
        })
      }
    }
  }

  const closeOpenChapterAsCancelled = () => {
    if (!openChapter) return
    flushChapter(openChapter, 'cancelled', false, false)
    openChapter = null
  }

  for (let displayIdx = 0; displayIdx < displayMessages.length; displayIdx++) {
    const msg = displayMessages[displayIdx]
    if (!msg) continue

    if (isSupersededMessage(msg, superseded)) {
      flushPendingInFlightIntoStream()
      closeOpenChapterAsCancelled()
      flushUnclaimedAsMessages()
      emitMessageRow(msg, displayIdx)
      continue
    }

    if (isRealTurnBoundary(msg)) {
      flushPendingInFlightIntoStream()
      closeOpenChapterAsCancelled()
      flushUnclaimedAsMessages()
      emitMessageRow(msg, displayIdx)
      continue
    }

    if (isTodoWriteMessage(msg)) {
      const tc = msg.tool_calls?.[0]
      if (!tc) continue
      const msgDivider = dividerOf(msg)
      const meta = !tc.notExecuted && !isToolCallFailed(tc) ? tc.meta?.todo : undefined
      const isInFlight =
        !meta && !tc.notExecuted && !isToolCallFailed(tc) && tc.result === undefined && runActive

      // 收尾更新没有新章节可以承接。等下一条消息真正显示或流结束后，再随上一段归档。
      const closingTail =
        runActive &&
        displayIdx === displayMessages.length - 1 &&
        (meta?.action === 'complete' || meta?.action === 'clear')
      if (closingTail) closingUpdate = msg
      if (isInFlight || closingTail) {
        pendingInFlightTodos.push({ msg, displayIdx })
        continue
      }

      flushPendingInFlightIntoStream()

      if (!meta) {
        // Failed, aborted, or non-TodoMeta update_plan renders as an ordinary tool card.
        if (openChapter) {
          appendToOpenChapter(openChapter, msg, displayIdx, msgDivider)
        } else {
          flushUnclaimedAsMessages()
          emitMessageRow(msg, displayIdx)
        }
        continue
      }

      // Reverse-claim buffered orphan leading work rows when the initial tail page cut mid-chapter.
      let boundaryConsumed = false
      const completedRef = meta.completed?.at(-1)
      const firstClaimed = unclaimedWork[0]
      const lastClaimed = unclaimedWork.at(-1)
      if (!openChapter && !seenAnyPlanInWindow && completedRef && firstClaimed && lastClaimed) {
        const claimed = unclaimedWork
        unclaimedWork = []
        const partialDraft: OpenChapterDraft = {
          id: `todo-ch-close:${tc.id}`,
          aliases: [],
          isPartialTail: true,
          step: completedRef.step,
          title: completedRef.content,
          labelSource: firstClaimed.msg,
          lastMessageId: lastClaimed.msg.id,
          inner: claimed.map((c) => ({ msg: c.msg, displayIdx: c.displayIdx })),
          hasInteriorDivider: false,
          hasInteriorFork: false,
        }
        if (!meta.started) {
          appendToOpenChapter(partialDraft, msg, displayIdx, msgDivider)
          boundaryConsumed = true
        }
        flushChapter(partialDraft, 'completed', false, false)
        seenAnyPlanInWindow = true
      } else {
        flushUnclaimedAsMessages()
      }

      const activeMeta = meta.active
      const continuesSameChapter =
        !!openChapter &&
        meta.action !== 'complete' &&
        meta.action !== 'clear' &&
        !!activeMeta &&
        (activeMeta.content === openChapter.title ||
          (!meta.started && activeMeta.step === openChapter.step))

      if (continuesSameChapter && openChapter && activeMeta) {
        openChapter.step = activeMeta.step
        openChapter.title = activeMeta.content
        appendToOpenChapter(openChapter, msg, displayIdx, msgDivider)
      } else {
        if (openChapter) {
          const completed = isClosedStepCompleted(openChapter, meta)
          openChapter.aliases.push(`todo-ch-close:${tc.id}`)
          if (!meta.started) {
            appendToOpenChapter(openChapter, msg, displayIdx, msgDivider)
            boundaryConsumed = true
          }
          flushChapter(openChapter, completed ? 'completed' : 'cancelled', false, false, msg)
          openChapter = null
        }

        if (meta.started) {
          seenAnyPlanInWindow = true
          openChapter = {
            id: `todo-ch:${tc.id}`,
            aliases: [],
            isPartialTail: false,
            step: meta.started.step,
            title: meta.started.content,
            labelSource: msg,
            lastMessageId: msg.id,
            inner: [{ msg, displayIdx, dividerClaimed: !!msgDivider }],
            divider: msgDivider,
            hasInteriorDivider: false,
            hasInteriorFork: false,
          }
        } else {
          seenAnyPlanInWindow = true
          if (!boundaryConsumed) {
            emitMessageRow(msg, displayIdx)
          }
        }
      }
      continue
    }

    flushPendingInFlightIntoStream()
    const msgDivider = dividerOf(msg)
    if (openChapter) {
      appendToOpenChapter(openChapter, msg, displayIdx, msgDivider)
    } else if (
      !seenAnyPlanInWindow &&
      !msgDivider &&
      !isInteriorFork(msg) &&
      (msg.role === 'assistant' || (msg.hidden && msg.continuesRun))
    ) {
      unclaimedWork.push({ msg, displayIdx })
    } else {
      flushUnclaimedAsMessages()
      emitMessageRow(msg, displayIdx)
    }
  }

  flushUnclaimedAsMessages()

  if (openChapter) {
    const innerMessages = openChapter.inner.map((entry) => entry.msg)
    const hasBlocked = innerMessages.some(hasPendingAskUser)
    const unresolvedFail = hasUnresolvedFailure(innerMessages)

    if (hasBlocked) {
      flushChapter(openChapter, 'blocked', true, true, closingUpdate)
    } else if (!runActive) {
      if (lastRunStatus === 'failed' || unresolvedFail) {
        flushChapter(openChapter, 'failed', true, true)
      } else {
        flushChapter(openChapter, 'aborted', true, false)
      }
    } else {
      flushChapter(openChapter, 'in_progress', true, unresolvedFail, closingUpdate)
    }
    openChapter = null
  }

  // Trailing in-flight update_plan renders live right below the active chapter while streaming.
  for (const item of pendingInFlightTodos) emitMessageRow(item.msg, item.displayIdx)

  return { rows, chapters, chapterIdByMessageId }
}
