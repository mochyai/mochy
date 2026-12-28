import type { Ref } from 'vue'
import { streamSessionEvents } from '@/features/chat/api/chatApi'
import { announceQuestion } from '@/features/chat/attentionNotification'
import type { StreamHandler } from '@/features/chat/composables/streamHandlerContract'
import {
  isAbortLikeError,
  isCleanStreamEndError,
  isRetryableDrop,
  isStreamResetError,
} from '@/features/chat/composables/chatRunHelpers'
import {
  createStreamCursor,
  cursorSignature,
  hasCursorGap,
  hasLiveBacklog,
  hasRoundGap,
  nextResumeFrom,
  recordStreamCursor,
  resetStreamCursor,
  type ResumeFrom,
} from '@/features/chat/composables/streamCursor'
import { MAX_RECONNECT_DELAY_MS } from '@/features/chat/composables/useConversationActivity'
import type { LocalRunTiming, Message } from '@/features/chat/types'
import { isApiClientError } from '@/shared/api/errors'
import { sleep } from '@/shared/api/request'
import { mochyName, runInfo } from '@/shared/api/sse/mochyProfile'
import type { AguiEvent } from '@/shared/types'

export type ReconnectOutcome = 'reconnected' | 'reloaded' | 'still_running' | 'aborted' | 'failed'

export type RunStatusCheck = 'ended' | 'running' | 'unknown'

export type FollowerHistoryLoad = 'loaded' | 'unreachable' | 'discarded'

interface RunFollowerStore {
  activities: Record<string, { latest_run?: { status: string } } | undefined>
  setRunStartedAt: (requestId: number, startedAt: number) => void
  bindRunId: (requestId: number, runId: string) => void
  endRun: (conversationId: string, runId: string) => void
  setRunReconnecting: (requestId: number, reconnecting: boolean) => void
  setRunPhase: (requestId: number, phase: LocalRunTiming['phase']) => void
  holdReplay: (conversationId: string) => symbol
  releaseReplay: (token: symbol | undefined) => void
}

export interface RunFollowerDeps {
  chatStore: RunFollowerStore
  messages: Ref<Record<string, Message[]>>
  reconcileInbox: (conversationId: string) => unknown
  loadSessionMessages: (
    conversationId: string,
    opts: { force?: boolean; streamSignal?: AbortSignal }
  ) => Promise<FollowerHistoryLoad>
  checkRunStatus: (conversationId: string) => Promise<RunStatusCheck>
}

// Max consecutive premature clean EOFs without cursor or duration progress
// before giving up on a broken stream/proxy.
const MAX_STALE_STREAM_EOF = 3
// A connection that stayed open at least this long before closing was alive
// (e.g. waiting on a long tool call until a server-side lifetime reset), not
// a tight instant-EOF loop.
const PROGRESS_STREAM_MS = 5000

const reconnectDelay = (ms: number, signal: AbortSignal) => sleep(ms, signal).catch(() => {})

// Follows one run's SSE stream across connection drops — shared by a live send and a
// page-load resume, so both keep the screen continuous through an outage.
export const createRunFollower = (
  deps: RunFollowerDeps,
  handler: StreamHandler,
  getConversationId: () => string,
  // The streaming request it follows for; null until one owns the run.
  getRequestId: () => number | null,
  onApply?: () => void
) => {
  const { chatStore, messages, reconcileInbox, loadSessionMessages, checkRunStatus } = deps
  // Resume cursor: opaque native "gen.offset" (Last-Event-ID, exclusive).
  const cursor = createStreamCursor()
  let bound = false
  let boundRunId: string | undefined
  // Backend kernel.RunID from 202 accepted.run (distinct from RUN_STARTED.runId / AdmitKey).
  let serverRunId: string | undefined
  let dbHoldsEarlierRounds = false

  const bindServerRunId = (id: string | undefined) => {
    if (id) serverRunId = id
  }

  const applyEvent = (event: AguiEvent, id?: string) => {
    onApply?.()
    if (event.type === 'RUN_STARTED') {
      bound = true
      boundRunId ??= event.runId
      const requestId = getRequestId()
      const startedAt = Date.parse(runInfo(event).startedAt ?? '')
      if (requestId !== null) chatStore.setRunStartedAt(requestId, startedAt)
      if (requestId !== null && boundRunId) chatStore.bindRunId(requestId, boundRunId)
    }
    handler.handleEvent(event)
    announceQuestion(getConversationId(), event, handler)
    // The server ends the stream only once the run is over; the feed says so later.
    if ((event.type === 'RUN_FINISHED' || event.type === 'RUN_ERROR') && boundRunId)
      chatStore.endRun(getConversationId(), boundRunId)
    recordStreamCursor(cursor, id)
  }

  const setReconnecting = (on: boolean) => {
    const requestId = getRequestId()
    if (requestId !== null) chatStore.setRunReconnecting(requestId, on)
  }

  let replayHold: symbol | undefined
  const holdReplay = () => {
    replayHold = chatStore.holdReplay(getConversationId())
  }
  const releaseReplay = () => {
    chatStore.releaseReplay(replayHold)
    replayHold = undefined
  }

  const resumeOnce = async (
    threadId: string,
    signal: AbortSignal,
    from: ResumeFrom,
    onOpen?: () => void
  ): Promise<'done' | 'gap' | 'ended'> => {
    const attempt = new AbortController()
    const abortAttempt = () => {
      handler.setStreamConnected(false)
      attempt.abort()
    }
    signal.addEventListener('abort', abortAttempt, { once: true })
    const replay = from === 'round'
    if (replay) dbHoldsEarlierRounds = true
    holdReplay()
    let gap = false
    let ended = false
    try {
      await streamSessionEvents(
        threadId,
        {
          onOpen: () => {
            handler.setStreamConnected(true)
            setReconnecting(false)
            void reconcileInbox(getConversationId())
            onOpen?.()
          },
          onEvent: (event, id) => {
            // Abort cannot retract events already parsed from the same read.
            if (attempt.signal.aborted) return
            if (event.type === 'CUSTOM' && mochyName(event) === 'replay_end') {
              releaseReplay()
              return
            }
            if (event.type === 'RUN_STARTED') {
              if (boundRunId && event.runId && event.runId !== boundRunId) {
                ended = true
                attempt.abort()
                return
              }
              const run = runInfo(event)
              const held = messages.value[getConversationId()]
              if (hasRoundGap(from, run, held) || hasCursorGap(bound, from, run)) {
                gap = true
                attempt.abort()
                return
              }
              if (!hasLiveBacklog(run)) releaseReplay()
              if (bound) {
                if (run.runKind === 'compact') {
                  const reqId = getRequestId()
                  if (reqId !== null) chatStore.setRunPhase(reqId, 'compacting')
                }
                return
              }
            }
            applyEvent(event, id)
          },
          onDone: () => {
            if (!attempt.signal.aborted) handler.handleDone()
          },
        },
        attempt.signal,
        from,
        ...(serverRunId ? ([serverRunId] as const) : ([] as const))
      )
    } catch (err) {
      if (!gap && !ended) throw err
    } finally {
      handler.setStreamConnected(false)
      signal.removeEventListener('abort', abortAttempt)
      if (!gap) releaseReplay()
    }
    return gap ? 'gap' : ended ? 'ended' : 'done'
  }

  const reconnect = async (
    threadId: string,
    signal: AbortSignal,
    opts?: { silent?: boolean }
  ): Promise<ReconnectOutcome> => {
    if (!opts?.silent) setReconnecting(true)
    try {
      return await follow(threadId, signal)
    } finally {
      setReconnecting(false)
      releaseReplay()
    }
  }

  const follow = async (threadId: string, signal: AbortSignal): Promise<ReconnectOutcome> => {
    let failures = 0
    let staleEofs = 0
    while (!signal.aborted) {
      const from = nextResumeFrom(cursor, dbHoldsEarlierRounds)
      const before = cursorSignature(cursor)
      let openedAt = 0
      try {
        const result = await resumeOnce(threadId, signal, from, () => {
          openedAt = Date.now()
        })
        if (result === 'done') return 'reconnected'
        if (result === 'ended') break
        const load = await loadSessionMessages(getConversationId(), {
          force: true,
          streamSignal: signal,
        })
        if (load !== 'loaded') {
          releaseReplay()
          throw new Error('DB resync after stream gap failed')
        }
        const reqId = getRequestId()
        if (reqId !== null) chatStore.setRunPhase(reqId, undefined)
        handler.resetForNewStream('')
        resetStreamCursor(cursor)
        dbHoldsEarlierRounds = true
        staleEofs = 0
      } catch (retryError) {
        if (isAbortLikeError(retryError)) {
          handler.settleTrouble(false)
          return 'aborted'
        }
        if (!isRetryableDrop(retryError)) {
          if (isApiClientError(retryError) && retryError.status === 404) break
          handler.settleTrouble(false)
          return 'failed'
        }
        const cursorAdvanced = before !== cursorSignature(cursor)
        const stable = openedAt > 0 && Date.now() - openedAt >= PROGRESS_STREAM_MS
        const progressed = cursorAdvanced || stable
        if (isCleanStreamEndError(retryError)) {
          if (isStreamResetError(retryError) && progressed) {
            staleEofs = 0
            failures = 0
            continue
          }
          staleEofs = cursorAdvanced ? 0 : staleEofs + 1
          if (staleEofs >= MAX_STALE_STREAM_EOF) {
            const status = await checkRunStatus(getConversationId())
            if (status === 'ended') break
            handler.settleTrouble(false)
            return status === 'running' ? 'still_running' : 'failed'
          }
        } else {
          staleEofs = 0
        }
        setReconnecting(true)
        failures = progressed ? 1 : failures + 1
        console.warn(`SSE reconnect attempt ${failures} failed:`, retryError)
        await reconnectDelay(Math.min(500 * 2 ** (failures - 1), MAX_RECONNECT_DELAY_MS), signal)
      }
    }
    if (signal.aborted) {
      handler.settleTrouble(false)
      return 'aborted'
    }
    // loadSessionMessages reconciles in place and keeps the displayed list when it
    // fails, so the screen never blanks.
    const load = await loadSessionMessages(getConversationId(), {
      force: true,
      streamSignal: signal,
    })
    // The run ended without its last events: it finished unless the feed says otherwise.
    const run = chatStore.activities[getConversationId()]?.latest_run
    const failed = !!run && ['failed', 'cancelled', 'interrupted'].includes(run.status)
    handler.settleTrouble(load === 'loaded' && !failed)
    return load === 'loaded' ? 'reloaded' : 'failed'
  }

  return { applyEvent, bindServerRunId, resumeOnce, reconnect }
}
