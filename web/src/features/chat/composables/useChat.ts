import { t } from '@/shared/i18n'
import { useAgentStore } from '@/features/agent/stores/agentStore'
import { useModelCatalogStore } from '@/features/provider/stores/modelCatalogStore'
import {
  buildQueueOptions,
  buildRunInputContent,
  createCompactionHooks,
  createOptimisticUserMessage,
  detachStreamingAssistants,
  isAbortLikeError,
  isRetryableDrop,
  isStreamResetError,
  runActivityKindForModel,
  selectionMode,
  selectionModel,
  selectionPresetId,
} from '@/features/chat/composables/chatRunHelpers'
import { machineMountHooks } from '@/features/chat/composables/machineMountHooks'
import { parseContextState } from '@/features/chat/composables/agUiCustomGuards'
import { createCompactRunner } from '@/features/chat/composables/useCompactRun'
import { isEphemeralConversationId } from '@/shared/utils/conversationId'
import { randomUUID } from '@/shared/utils/randomUUID'
import { runActorName } from '@/features/chat/utils/runActorName'
import type { ConversationTreeTarget } from '@/features/chat/utils/conversationTree'
import { watch, onScopeDispose } from 'vue'
import { storeToRefs } from 'pinia'
import {
  streamChatMessage,
  fetchBranchLeaf,
  setSessionPinned,
  deleteSession,
  fetchSessionMessages,
  cancelRun,
  cancelRunAdmission,
} from '@/features/chat/api/chatApi'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { useDraftStore, type Draft } from '@/features/chat/stores/draftStore'
import { heldOn, shownMessages } from '@/features/chat/shownKey'
import type { AdmittedTurn } from '@/features/chat/api/chatApi'
import type {
  ChatSend,
  ContinueOptions,
  Conversation,
  EntryView,
  HeldSend,
  ImageAttachment,
  LocalRunTiming,
  Message,
  RunAdmission,
  ToolCallState,
  User,
} from '@/features/chat/types'
import { mapBranchHistoryMessages } from '@/features/chat/mappers/sessionMappers'
import { startsTurn } from '@/features/chat/utils/turns'
import { MESSAGE_PAGE_LIMIT, mergeTailMessages } from '../utils/messagePagination'
import { createChatPagination } from '@/features/chat/composables/useChatPagination'
import { fetchActivityTree, setConversationRead } from '@/features/chat/api/activityApi'
import { readFollowedEntries, writeFollowedEntries } from '@/features/chat/followedEntriesStorage'
import {
  readLastConversationMessages,
  writeLastConversationMessages,
} from '@/features/chat/lastConversationCache'
import { restorePendingQuestionsFor } from '@/features/chat/composables/restorePendingQuestions'
import { forgetSettledQuestion } from '@/features/chat/questionRecoveryStorage'
import { normalizeApiError, isApiClientError } from '@/shared/api/errors'
import { useConversationListCache } from '@/features/chat/composables/useConversationListCache'
import { extractConversationAvatars } from '@/features/chat/utils/responders'
import { lastTextPreview, previewMessage } from '@/features/chat/utils/conversationPreview'
import type { NativeAgentSelection } from '@/shared/types'
import type { ActivityRun, TurnInput } from '@/features/chat/wire'
import { runInfo } from '@/shared/api/sse/mochyProfile'
import { attachRunStop } from '@/features/chat/utils/runStop'
import { createAgUiStreamHandler } from '@/features/chat/composables/agUiStreamHandler'
import type { StreamHandler } from '@/features/chat/composables/streamHandlerContract'
import { createRunFollower as makeRunFollower } from '@/features/chat/composables/runFollower'
import { useSessionInbox } from '@/features/chat/composables/sessionInbox'
import { createLocalDemoConversations } from '@/features/chat/demoConversation'

export type { Conversation, ImageAttachment, Message, ToolCallState, User }

// A history load: `loaded` shows the authoritative list (a skipped load counts);
// `unreachable` failed in transport, a retry may succeed; `discarded` does not apply
// (superseded, the entry deleted or refused), a retry changes nothing.
type HistoryLoad = 'loaded' | 'unreachable' | 'discarded'

// Re-exported for existing callers; the definition is shared so other features
// can use it without importing chat.
export { isEphemeralConversationId }

const currentUser: User = {
  id: 'u1',
  name: 'Me',
  avatar: 'https://api.dicebear.com/7.x/avataaars/svg?seed=Felix',
}

export function useChat() {
  const chatStore = useChatStore()
  const agentStore = useAgentStore()
  const modelCatalogStore = useModelCatalogStore()
  // A run carries machineId only when the mount chip changed since the last
  // load/send, or for a new conversation, its owner's default; omitted means
  // "keep the conversation's current mount".
  const withMachineMount = (id: string, isNew = false): Pick<TurnInput, 'machineId'> => {
    const machineId = machineMountHooks()?.pendingMount(id, isNew)
    return machineId === undefined ? {} : { machineId }
  }
  const actorName = (actor: Pick<Message, 'mode' | 'agent' | 'agent_name' | 'model'>) =>
    runActorName(actor, agentStore.agents, modelCatalogStore.models)
  const drafts = useDraftStore()
  const needsHistoryReload = chatStore.needsHistoryReload
  let selectVersion = 0
  const {
    conversations,
    activities,
    messages,
    activeConversationId,
    isLoadingSessions,
    isLoadingMessages,
    isStreaming,
  } = storeToRefs(chatStore)
  const inbox = useSessionInbox()
  const refreshInbox = () => {
    const id = activeConversationId.value
    if (id && !isEphemeralConversationId(id)) void inbox.reconcile(id)
  }
  watch(activeConversationId, refreshInbox, { immediate: true })
  watch(
    () =>
      activeConversationId.value
        ? chatStore.activities[activeConversationId.value]?.version
        : undefined,
    refreshInbox
  )
  if (typeof window !== 'undefined') {
    window.addEventListener('online', refreshInbox)
    window.addEventListener('focus', refreshInbox)
    onScopeDispose(() => {
      window.removeEventListener('online', refreshInbox)
      window.removeEventListener('focus', refreshInbox)
    }, true)
  }

  const { flushConversationCache } = useConversationListCache(chatStore)

  // Resume probes per entry: each entry follows its own run.
  const resumeControllers = new Map<string, AbortController>()
  const cancelResume = (id: string) => {
    resumeControllers.get(id)?.abort()
    resumeControllers.delete(id)
  }
  // A stream replaced by a newer one of the same entry: its abort is not an error.
  const detachedStreams = new WeakSet<AbortSignal>()

  const deletedConversationIds = chatStore.deletedConversationIds
  let disposed = false
  onScopeDispose(() => {
    disposed = true
    for (const controller of resumeControllers.values()) controller.abort()
    resumeControllers.clear()
  }, true)
  const pinConversation = (id: string, pinned: boolean) =>
    chatStore.pinEntry(id, pinned, () => setSessionPinned(id, pinned))

  const markConversationRead = async (id: string, read: boolean) => {
    const version = chatStore.activities[id]?.version
    const upTo = chatStore.activities[id]?.read_up_to ?? 0
    await setConversationRead(id, read, upTo)
    if (chatStore.activities[id]?.version === version) chatStore.setEntryRead(id, read)
  }

  // Opening an entry reads one the user marked unread.
  const readOpened = async (id: string) => {
    if (!chatStore.activities[id]?.marked_unread) return
    try {
      await markConversationRead(id, true)
    } catch (error) {
      console.warn(`Failed to mark conversation ${id} read:`, error)
    }
  }

  // Deleting an entry removes only that branch; the server stops its run.
  const deleteConversation = async (id: string) => {
    await deleteSession(id)
    cancelResume(id)
    chatStore.removeConversation(id)
    // Persist immediately so a reload cannot resurrect the deleted row from cache.
    flushConversationCache()
  }

  // 从后端加载条目列表：一次 activity 快照，按树带出全部条目。它与 activity feed 走同一条
  // 合并路径（按树版本单调），所以 feed 里更新的数据不会被这次较旧的响应覆盖。
  // Entries followed before a reload are followed again once the list shows they
  // still run; the open one is resumed by opening it.
  const followAgain = new Set(readFollowedEntries())
  watch(
    () => chatStore.streamingIds,
    (ids) => writeFollowedEntries([...new Set([...ids, ...followAgain])])
  )
  const resumeFollowed = () => {
    const ids = [...followAgain]
    followAgain.clear()
    for (const id of ids) {
      if (!chatStore.activities[id]?.running || id === activeConversationId.value) continue
      void loadSessionMessages(id, { force: true }).then((load) => {
        if (load === 'loaded') void resumeSessionStream(id)
      })
    }
  }

  const { loadMoreSessions, loadOlderMessages, hydrateTree } = createChatPagination(
    chatStore,
    () => disposed
  )
  const ensureLocalDemos = () => {
    const existingIds = new Set(conversations.value.map((c) => c.id))
    const missing = createLocalDemoConversations().filter((c) => !existingIds.has(c.id))
    if (missing.length) conversations.value.push(...missing)
  }
  const onActivityReady = () => {
    resumeFollowed()
    ensureLocalDemos()
    // One opened by the URL (a cold start, a link) was selected before its activity was known.
    const active = activeConversationId.value
    if (active && !historyLoadsInFlight.get(active) && !needsHistoryReload.has(active)) {
      void readOpened(active)
    }
  }
  watch(
    () => chatStore.activityPageCount,
    (count, prev) => {
      if (count > 0 && !prev) onActivityReady()
    }
  )
  // The activity SSE stream delivers the first page (50 trees); avoid a redundant cold-start GET.
  const loadSessions = async () => {
    ensureLocalDemos()
  }

  const historyVersions = new Map<string, number>()
  // Run state (read before the request) of the active entry's last applied load; one slot, so a cached entry left behind refetches.
  let activitySignature = ''
  const runSignature = (id: string, run?: ActivityRun) =>
    run ? `${id}:${run.run_id}:${run.status}:${run.session_id}` : ''
  // Loads overlap (opening a conversation also syncs its latest run). Loading lasts
  // until the last one settles: a superseded load must not end it while the newer
  // one is still out, or its history lands as freshly arrived messages. Only the
  // open entry's loads show: a background entry reloading must not flash its spinner.
  const historyLoadsInFlight = new Map<string, number>()
  const showHistoryLoading = () => {
    const id = activeConversationId.value
    isLoadingMessages.value = !!id && (historyLoadsInFlight.get(id) ?? 0) > 0
  }
  watch(activeConversationId, showHistoryLoading)
  const countHistoryLoad = (id: string, delta: number) => {
    const count = (historyLoadsInFlight.get(id) ?? 0) + delta
    if (count > 0) historyLoadsInFlight.set(id, count)
    else historyLoadsInFlight.delete(id)
    showHistoryLoading()
  }

  // 从后端加载指定会话的消息。
  const loadSessionMessages = async (
    conversationId: string,
    opts: {
      force?: boolean
      sessionId?: string
      isCurrent?: () => boolean
      streamSignal?: AbortSignal
    } = {}
  ): Promise<HistoryLoad> => {
    // 找到对应的 conversation 获取 sessionId
    const conv = conversations.value.find((c) => c.id === conversationId)
    const sessionId = opts.sessionId || conv?.sessionId || conversationId

    // 跳过演示会话、或无 sessionId 的会话。
    if (!sessionId || isEphemeralConversationId(conversationId)) return 'loaded'

    // 如果已经加载过，不再重复加载
    const existingMessages = messages.value[conversationId]
    if (!opts.force && existingMessages && existingMessages.length > 0) return 'loaded'

    // The entry's stream owns its in-progress content; a DB snapshot cannot replace it.
    const ownsSnapshot = () =>
      !chatStore.isConversationStreaming(conversationId) ||
      chatStore.streamSignal(conversationId) === opts.streamSignal
    if (!ownsSnapshot()) return 'discarded'
    const streamVersion = chatStore.getConversationStreamVersion(conversationId)
    const version = (historyVersions.get(conversationId) ?? 0) + 1
    historyVersions.set(conversationId, version)
    const selectedSession = conv?.sessionId
    const signature = runSignature(conversationId, chatStore.activities[conversationId]?.latest_run)
    const isCurrent = () =>
      !disposed &&
      historyVersions.get(conversationId) === version &&
      !deletedConversationIds.has(conversationId) &&
      ownsSnapshot() &&
      !opts.streamSignal?.aborted &&
      chatStore.getConversationStreamVersion(conversationId) === streamVersion &&
      conv?.sessionId === selectedSession &&
      (opts.isCurrent?.() ?? true)
    // A stream catching up on its own run (a resync after a gap) is no history load:
    // its new rows enter as the run's, with the replay batch, not as hydrated history.
    const hydrating = !opts.streamSignal
    if (hydrating) countHistoryLoad(conversationId, 1)
    try {
      const response = await fetchSessionMessages(sessionId, { limit: MESSAGE_PAGE_LIMIT })
      if (!isCurrent()) return 'discarded'
      needsHistoryReload.delete(conversationId)
      if (response.tree_id) {
        chatStore.recordBranchTree(conversationId, response.tree_id)
        if (sessionId !== conversationId) chatStore.recordBranchTree(sessionId, response.tree_id)
        const currentConv = conv ?? conversations.value.find((c) => c.id === conversationId)
        if (currentConv) currentConv.treeId = response.tree_id
      }
      chatStore.setContextState(conversationId, parseContextState(response))
      inbox.settleFromHistory(conversationId, response.messages)
      void inbox.reconcile(conversationId)
      const loaded = mapBranchHistoryMessages(response, conversationId)
      // A question in history carries its stored outcome. Read here, not from what the
      // reconcile changes: a reload equal to the shown list changes nothing.
      for (const tc of loaded.flatMap((m) => m.tool_calls ?? []))
        forgetSettledQuestion(conversationId, tc.id, tc.meta?.askUser?.status)
      // Merge only the tail suffix when response.more is true and loaded[0] is already present;
      // complete history (!response.more) reconciles the whole list so stale local prefixes drop.
      const hasMore = Boolean(response.more)
      const merged = mergeTailMessages(
        messages.value[conversationId] || [],
        loaded,
        sessionId,
        hasMore,
        response.context_start
      )
      messages.value[conversationId] = merged.messages
      chatStore.usageBefore[conversationId] = response.usage_before
      if (
        merged.replacedAll ||
        merged.anchorIndex === 0 ||
        chatStore.hasMoreMessages[conversationId] === undefined
      ) {
        chatStore.hasMoreMessages[conversationId] = hasMore
      }
      if (activeConversationId.value === conversationId) activitySignature = signature
      // While a run streams here the feed's last run is an earlier one.
      const convMessages = messages.value[conversationId]
      if (!chatStore.isConversationStreaming(conversationId) && convMessages)
        attachRunStop(
          convMessages,
          chatStore.activities[conversationId]?.latest_run,
          sessionId,
          conversationId
        )
      if (conv) {
        // The requested branch, even when its own messages are still empty.
        conv.sessionId = sessionId
        // The kept error follows the branch the reload resolved to.
        const kept = messages.value[conversationId]?.at(-1)?.runError
        if (kept) kept.sessionId = conv.sessionId
      }
      // What a cold start reopens shows from here before its own history load returns.
      if (activeConversationId.value === conversationId)
        writeLastConversationMessages(conversationId, sessionId, loaded)
      return 'loaded'
    } catch (error) {
      if (!isCurrent()) return 'discarded'
      console.error(`Failed to load messages for session ${sessionId}:`, error)
      if (isApiClientError(error) && error.kind === 'forbidden') {
        messages.value[conversationId] = [
          {
            id: `forbidden-${conversationId}`,
            conversationId,
            role: 'assistant',
            content: '',
            errorText: t('chat.error.noConversationAccess'),
            timestamp: Date.now(),
            status: 'error',
          },
        ]
      } else if (isApiClientError(error) && error.status === 404 && sessionId === conversationId) {
        // The entry itself was deleted elsewhere: drop it as a delete here does. The open
        // one goes back to the list. (Only its own branch: a historical node's branch can
        // be deleted on its own.)
        chatStore.removeConversation(conversationId)
      } else {
        // Keep what is displayed: a failed refresh must not blank the conversation.
        messages.value[conversationId] ??= []
      }
      const retryable = isRetryableDrop(error)
      if (retryable) needsHistoryReload.add(conversationId)
      else needsHistoryReload.delete(conversationId)
      return retryable ? 'unreachable' : 'discarded'
    } finally {
      if (hydrating) countHistoryLoad(conversationId, -1)
    }
  }

  // Binds a live error to the branch on screen so a history reload keeps it there only.
  // The first tag wins: a transport failure after RUN_ERROR stays settled.
  const tagRunError = (conversationId: string, message: Message, settled: boolean) => {
    const conv = conversations.value.find((c) => c.id === conversationId)
    message.runError ??= { sessionId: conv?.sessionId || conversationId, settled }
  }

  // A transport failure ends the turn but keeps what it produced. The first reason wins.
  const failMessage = (conversationId: string, message: Message, errorText: string) => {
    message.status = 'error'
    message.errorText ||= errorText
    tagRunError(conversationId, message, false)
  }

  const checkRunStatus = async (
    conversationId: string
  ): Promise<'ended' | 'running' | 'unknown'> => {
    const treeId = chatStore.treeIdOf(conversationId)
    if (!treeId) return 'unknown'
    try {
      const snapshot = await fetchActivityTree(treeId)
      chatStore.applyActivities(snapshot)
      const entry = chatStore.activities[conversationId]
      if (!entry) return 'unknown'
      return entry.running || entry.latest_run?.status === 'running' ? 'running' : 'ended'
    } catch {
      return 'unknown'
    }
  }

  const createRunFollower = (
    handler: StreamHandler,
    getConversationId: () => string,
    getRequestId: () => number | null,
    onApply?: () => void
  ) =>
    makeRunFollower(
      {
        chatStore,
        messages,
        reconcileInbox: (id) => inbox.reconcile(id),
        loadSessionMessages: (id, opts) => loadSessionMessages(id, opts),
        checkRunStatus,
      },
      handler,
      getConversationId,
      getRequestId,
      onApply
    )

  // 尝试续接仍在运行的 SSE 流（页面刷新后恢复）
  // Follows the run an entry's branch is writing. Each entry follows its own: an
  // entry left for another keeps its stream, so returning to it shows it live.
  // Resolves true when the probe failed in transport before any stream opened: only
  // a retry can tell whether the run is still there.
  const resumeSessionStream = async (conversationId: string): Promise<boolean> => {
    const owned = () => chatStore.isConversationStreaming(conversationId)
    if (owned() || disposed || deletedConversationIds.has(conversationId)) return false
    // 取消这个条目之前的 resume 探测
    cancelResume(conversationId)
    if (isEphemeralConversationId(conversationId)) return false

    // 使用本地 controller，仅在 onOpen（HTTP 200 收到）后才提升到 store，
    // 避免"正在探测是否有活跃流"时就把条目标成流式中导致停止按钮闪烁
    const controller = new AbortController()
    resumeControllers.set(conversationId, controller)
    let requestId: number | null = null
    const finalize = () => {
      if (requestId !== null) chatStore.completeStreamingRequest(requestId)
    }
    // A run known to be in progress shows as working while its stream is probed.
    const lastAssistant = () =>
      [...(messages.value[conversationId] ?? [])].reverse().find((m) => m.role === 'assistant')
    const probeTiming = chatStore.activities[conversationId]?.running
      ? chatStore.beginRunProbe(conversationId, actorName(lastAssistant() ?? {}))
      : null

    const finalizeConv = () => {
      const conv = conversations.value.find((c) => c.id === conversationId)
      if (!conv) return
      const list = messages.value[conversationId]
      if (handler.findMsg()) {
        conv.lastMessage = (list && lastTextPreview(list)) ?? conv.lastMessage
        conv.updatedAt = Date.now()
      }
    }

    const handler = createAgUiStreamHandler({
      getConversationId: () => conversationId,
      messagesMap: messages,
      onRunError: (msg) => tagRunError(conversationId, msg, true),
      onInboxDelivered: (entry, msg) => inbox.onDelivered(conversationId, entry, msg),
      onInboxWithdrawn: (entries) => inbox.onWithdrawn(conversationId, entries),
      onMachineMount: (machineId) =>
        machineMountHooks()?.applyServerMount(conversationId, machineId),
      onEnvironmentFocus: (focus) => machineMountHooks()?.applyServerFocus?.(conversationId, focus),
      onContextState: (state) => chatStore.setContextState(conversationId, state),
      ...createCompactionHooks(chatStore, (fn) => requestId !== null && fn(requestId)),
      onRunStarted: (event) => {
        if (requestId !== null) {
          if (runInfo(event).runKind === 'compact') chatStore.setRunPhase(requestId, 'compacting')
          chatStore.setRunActorName(
            requestId,
            actorName({
              model: handler.state.streamModel,
              agent: handler.state.streamAgent,
              agent_name: handler.state.streamAgentName,
              mode: handler.state.streamMode,
            })
          )
          chatStore.setRunActivityKind(requestId, runActivityKind(handler.state.streamModel))
        }
      },
      onRunComplete: () => {
        finalizeConv()
        finalize()
        // Swap the streamed bubbles for their persisted versions (DB ids power
        // edit/branch actions); reconcile keeps everything else in place.
        void loadSessionMessages(conversationId, { force: true })
      },
    })

    const follower = createRunFollower(
      handler,
      () => conversationId,
      () => requestId
    )
    const adopt = () => {
      // A round streamed again after a resync reopens the stream it already owns.
      if (requestId !== null) return
      if (controller.signal.aborted || owned()) {
        controller.abort()
        return
      }
      requestId = chatStore.adoptStreamingRequest(
        controller,
        conversationId,
        actorName(lastAssistant() ?? {}),
        probeTiming ? { probe: probeTiming } : undefined
      ).requestId
    }
    // Only a drop of a stream that did open is an outage to follow through; a failed
    // probe (no active run, network down on load) keeps the loaded history as-is.
    const follow = async () => {
      try {
        // The DB history was just loaded and holds every round before the one in
        // progress, so only that round is streamed — nothing is shown twice. A round
        // that ended after that read is not in it yet: read again, then stream.
        while (
          (await follower.resumeOnce(conversationId, controller.signal, 'round', adopt)) === 'gap'
        ) {
          const load = await loadSessionMessages(conversationId, {
            force: true,
            streamSignal: controller.signal,
          })
          if (load !== 'loaded') throw new Error('DB resync before the round failed')
        }
      } catch (err) {
        if (requestId === null || handler.state.runClosed || !isRetryableDrop(err)) throw err
        if (
          (await follower.reconnect(conversationId, controller.signal, {
            silent: isStreamResetError(err),
          })) === 'failed'
        )
          throw err
      }
    }

    let unopened = false
    try {
      await follow()
    } catch (err) {
      unopened = requestId === null && isRetryableDrop(err)
      // abort 由这个条目的新请求或删除触发，新的流会接管消息，跳过清理
      if (!isAbortLikeError(err)) {
        console.warn('resumeSessionStream: no active run or network error', err)
        detachStreamingAssistants(messages.value[conversationId])
      }
    } finally {
      if (resumeControllers.get(conversationId) === controller)
        resumeControllers.delete(conversationId)
      if (probeTiming) chatStore.endRunProbe(probeTiming)
      if (!handler.state.runClosed) finalize()
    }
    return unopened
  }

  const restorePendingQuestions = (conversationId: string) =>
    restorePendingQuestionsFor(
      conversationId,
      (id) => messages.value[id],
      () => disposed || deletedConversationIds.has(conversationId)
    )

  // Shows the entry for sessionId, creating its row from the entry it was reached
  // from until the activity feed fills it in.
  const ensureEntry = (sessionId: string, fromId: string) => {
    if (conversations.value.some((c) => c.id === sessionId)) return
    const from: Partial<Conversation> = conversations.value.find((c) => c.id === fromId) ?? {}
    const treeId = from.treeId || chatStore.treeIdOf(fromId)
    if (treeId) chatStore.recordBranchTree(sessionId, treeId)
    conversations.value.unshift({
      id: sessionId,
      treeId,
      sessionId,
      title: from.title ?? 'New Chat',
      updatedAt: Date.now(),
      unreadCount: 0,
    })
  }

  // Selecting an entry that streams here reuses its stream and displayed messages;
  // other entries keep streaming. A branch reached from another entry (`fromId`: a
  // branch switch) opens the entry the server resolves it to.
  const selectConversation = async (requested: string, fromId?: string) => {
    const selection = ++selectVersion
    let id = requested
    if (fromId) {
      try {
        id = await fetchBranchLeaf(requested)
      } catch (error) {
        console.warn(`Failed to open conversation ${requested}:`, error)
        return
      }
      // The user moved on, or a view opened over the entry, while it was being resolved.
      if (selection !== selectVersion || activeConversationId.value !== fromId) return
      ensureEntry(id, fromId)
    }
    if (deletedConversationIds.has(id)) return
    // A view over the entry left gives way, as one over this entry does when it is opened
    // again (a row, a branch switch that resolves to it): it shows its own branch, reloaded.
    chatStore.setActiveConversation(id)
    if (isEphemeralConversationId(id)) return
    // Switching back to an entry already in memory must make it the disk snapshot
    // too; it will not fetch history again unless a reload is pending.
    const displayed = messages.value[id]
    if (displayed && !needsHistoryReload.has(id)) {
      const conv = conversations.value.find((c) => c.id === id)
      writeLastConversationMessages(id, conv?.sessionId || id, displayed)
    }
    if (!chatStore.isConversationStreaming(id)) {
      const knownTree = chatStore.treeIdOf(id)
      const treeHydration = !chatStore.activities[id] && knownTree ? hydrateTree(knownTree) : null
      if (!messages.value[id] || needsHistoryReload.has(id)) {
        // A cold start shows the last loaded history while it reloads.
        if (!messages.value[id]) {
          const conv = conversations.value.find((c) => c.id === id)
          const cached = readLastConversationMessages(id, conv?.sessionId || id)
          if (cached) {
            messages.value[id] = cached
            needsHistoryReload.add(id)
          }
        }
        const load = await loadSessionMessages(id, { force: true })
        if (load !== 'loaded' || activeConversationId.value !== id) return
        // Hydrate an entry opened by URL / search whose tree is not yet in the window.
        if (!chatStore.activities[id]) {
          if (treeHydration) await treeHydration
          else await hydrateTree(chatStore.treeIdOf(id))
        }
        if (activeConversationId.value !== id) return
        if (chatStore.activities[id]?.running !== false) void resumeSessionStream(id)
        void restorePendingQuestions(id)
      } else {
        if (treeHydration) {
          await treeHydration
          if (activeConversationId.value !== id) return
        }
        void restorePendingQuestions(id)
      }
    }
    await readOpened(id)
  }

  let syncingActivity = false
  let activitySync: Promise<boolean> = Promise.resolve(false)
  let activitySyncPending = false
  // Brings the open entry's history up to its latest run, and follows a run still
  // in progress. Resolves whether a request failed in transport (a history load, or
  // the probe of the run's stream); a pass that found nothing to do is no failure.
  // Notifications received during a pass are coalesced into it, never dropped: every
  // caller shares the pass and its result. A newer run state invalidates the old
  // response.
  const syncActiveActivity = (): Promise<boolean> => {
    activitySyncPending = true
    if (!syncingActivity) activitySync = reconcileActiveActivity()
    return activitySync
  }
  const reconcileActiveActivity = async (): Promise<boolean> => {
    let failed = false
    let probe: Promise<boolean> | undefined
    // The pass ends with the loop, synchronously: a call after it starts another.
    syncingActivity = true
    try {
      while (activitySyncPending && !disposed) {
        activitySyncPending = false
        failed = false
        probe = undefined
        const id = activeConversationId.value
        if (!id || deletedConversationIds.has(id)) continue
        const activity = chatStore.activities[id]
        const run = activity?.latest_run
        if (!run || chatStore.isConversationStreaming(id)) continue
        if (
          !activity.running &&
          runSignature(id, run) === activitySignature &&
          !needsHistoryReload.has(id)
        )
          continue
        const conv = conversations.value.find((c) => c.id === id)
        if (conv?.sessionId && conv.sessionId !== run.session_id && messages.value[id]?.length)
          continue
        const isCurrent = () => {
          const current = chatStore.activities[id]?.latest_run
          return (
            activeConversationId.value === id &&
            current?.run_id === run.run_id &&
            current.status === run.status &&
            current.session_id === run.session_id
          )
        }
        const load = await loadSessionMessages(id, {
          force: true,
          sessionId: run.session_id,
          isCurrent,
        })
        if (!isCurrent()) {
          activitySyncPending = true
          continue
        }
        failed = load === 'unreachable'
        // The stream it opens, or its end, is the next event; a probe the server
        // refuses (no such run) waits for the activity to change.
        if (load === 'loaded' && activity.running && !chatStore.isConversationStreaming(id)) {
          probe = resumeSessionStream(id)
          void restorePendingQuestions(id)
        }
      }
    } finally {
      syncingActivity = false
    }
    return failed || ((await probe) ?? false)
  }

  const pendingAdmissions = new Map<number, RunAdmission>()

  // Cancels a run sent and not started yet by its key and ends its transport; its working
  // bar says the cancel retries while it does. The run's end waits for the receipt.
  const stopAdmission = (admission: RunAdmission, timing?: LocalRunTiming) => {
    chatStore.setReconnecting(timing, false)
    admission.cancellation = cancelRunAdmission(admission.runId, () =>
      chatStore.setReconnecting(timing, true)
    ).then(
      () => ({}),
      (error: unknown) => ({ error })
    )
    // End only the transport here. The indicator stays active until the durable receipt.
    admission.controller.abort()
  }

  // Where a run starts: on an entry's branch, or from a new conversation's draft or the view
  // over an entry, which hold it (no entry does) until the server's 202 names its branch.
  type HeldTarget = { draft: Draft } | { view: EntryView }
  type RunTarget = { entry: string } | HeldTarget
  // What a held send is held by, and the key its composer and rows go by until its 202: a
  // draft and its key, or the view and the entry it shows over.
  const holderOf = (target: HeldTarget): { held: HeldSend; key: string } =>
    'draft' in target
      ? { held: target.draft, key: target.draft.key }
      : { held: target.view, key: target.view.sourceId }

  // 公共流式内核：beginStreamingRequest → handler → SSE 流式 → 错误/重连处理。
  // sendMessage 与 regenerateMessage 共用，差异只在调用前如何构造 runInput / 占位消息。
  // 普通发送不预建 assistant 占位；首个 SSE 事件到达后由 handler 创建，避免 Phase A
  // 里同时显示 user 送达中转圈和 assistant 三点等待态。regenerate 仍可传入已有占位。
  const executeStream = async (opts: {
    target: RunTarget
    aiMessageId?: string
    anchorUserMsgId?: string // 本轮发送的 user 消息，首个 SSE 事件到达时翻为 'sent'
    runInput: TurnInput
    model?: string
    agent?: string
    titleSeed?: string // 仅当会话标题仍是 'New Chat' 时用于生成标题
    // A plain turn the server refuses because the branch is running (another tab, a
    // wake): it joins that run's inbox instead, as a send seen running here does.
    whenBusy?: () => Promise<void>
    // runInput fields still being read; the request goes out with them merged in. The
    // send already runs meanwhile, so a stop ends the wait; nothing reached the server
    // yet, so there is no admission to cancel.
    lateInput?: Promise<Pick<TurnInput, 'machineId' | 'initialEnvironment'>>
    // Runs when aborted before streamChatMessage dispatches (e.g. stopped during lateInput).
    onPreDispatchAbort?: () => void
    // Runs when a non-chat control run (e.g. manual compact) is rejected before starting,
    // suppressing fallback assistant error bubbles.
    onRejected?: (message: string) => void
  }) => {
    const { target, aiMessageId, anchorUserMsgId, model, agent, titleSeed } = opts
    let { runInput } = opts
    const actor = actorName({
      model,
      agent,
      mode: selectionMode(runInput.agent),
    })
    const draft = 'draft' in target ? target.draft : undefined
    const view = 'view' in target ? target.view : undefined
    const holder = 'entry' in target ? undefined : holderOf(target)
    const held = holder?.held
    // The branch the run writes once the server named it: an entry's at once, a held
    // send's from its 202, when the run becomes that branch's.
    let streamConversationId = 'entry' in target ? target.entry : ''
    if ('entry' in target) {
      const replaced = chatStore.streamSignal(target.entry)
      if (replaced) detachedStreams.add(replaced)
    }
    const started =
      'entry' in target ? chatStore.beginStreamingRequest(target.entry, actor) : undefined
    let streamRequestId = started?.requestId ?? null
    const abortController = started?.controller ?? new AbortController()
    // The run's working bar, one object throughout: a held send's carries on as the
    // branch's run's from the 202.
    const timing = started?.timing ?? chatStore.newRunTiming(actor)
    if (model) chatStore.setActivityKind(timing, runActivityKind(model))
    if (runInput.compact) timing.phase = 'compacting'
    if (held) {
      if (held.pending) {
        chatStore.unadmittedSends.delete(held.pending.controller)
      }
      held.pending = { controller: abortController }
      held.timing = timing
      chatStore.unadmittedSends.add(abortController)
    }
    // The run's record here: an entry's at once, a held send's from its 202. Nothing it
    // takes comes before that: the run's events follow the 202.
    const onRun = (act: (requestId: number) => void) => {
      if (streamRequestId !== null) act(streamRequestId)
    }
    const admission: RunAdmission | undefined = runInput.runId
      ? { runId: runInput.runId, controller: abortController }
      : undefined
    // The run ended: its record here, or the send it holds if no 202 named a branch for it.
    // That send's holder keeps the outcome, its working bar stopped. A view no longer shown
    // gives its user turn back to its entry's composer; one shown does once it is left.
    const finalizeStreamRequest = () => {
      onRun(chatStore.completeStreamingRequest)
      chatStore.unadmittedSends.delete(abortController)
      if (streamRequestId !== null || held?.pending?.controller !== abortController) return
      held.pending = undefined
      timing.finishedAt ??= Date.now()
      timing.phase = timing.compactingTarget = timing.stopping = undefined
      if (view && chatStore.viewOf(view.sourceId) !== view) chatStore.giveBackTurn(view)
    }
    // The rows the run writes, under the id they go by: a held send's own until its 202,
    // then its branch's. The handler and every outcome below write through these.
    const heldId = holder?.key ?? ''
    const writeId = () => streamConversationId || heldId
    const rows = held
      ? {
          get value() {
            return streamConversationId ? messages.value : { [heldId]: held.messages }
          },
        }
      : messages
    const turnList = (): Message[] | undefined => rows.value[writeId()]

    // Only a branch the server named can be followed again after a drop.
    let reconnectThreadId: string | undefined = streamConversationId || undefined

    // A held send's 202 named its branch (an entry's run has one already): the run becomes
    // that branch's entry now, before any of its events: its rows (a view's path and
    // exchange), stream, run record, working bar and admission, and for a draft what was typed
    // meanwhile. Shown, it is open, its address replacing a draft's or pushed over its source's.
    const adopt = ({ tree, branch }: AdmittedTurn) => {
      if (!held) return
      held.branch = branch
      // The row takes the name and faces of the entry a view came from.
      const source = view && conversations.value.find((c) => c.id === view.sourceId)
      chatStore.recordBranchTree(branch, tree)
      const list = view ? [...view.path, ...view.messages] : held.messages
      for (const message of list) message.conversationId = branch
      const preview = lastTextPreview(list)
      const listed = conversations.value.find((c) => c.id === branch)
      if (listed) {
        // The feed listed it first: the server's title, pin and grouping stay, as in
        // applyTree; only what this tab's stream writes is local.
        listed.lastMessage = preview ?? listed.lastMessage
        listed.avatars ??= source?.avatars
      } else {
        conversations.value.unshift({
          id: branch,
          treeId: tree,
          sessionId: branch,
          title: source?.title ?? 'New Chat',
          lastMessage: preview,
          updatedAt: Date.now(),
          unreadCount: 0,
          avatars: source?.avatars,
        })
      }
      // A send from the demo opens a conversation of its own, which takes the demo's row.
      if (view && isEphemeralConversationId(view.sourceId))
        conversations.value = conversations.value.filter((c) => c.id !== view.sourceId)
      messages.value[branch] = list
      const previous = chatStore.streamSignal(branch)
      if (previous) detachedStreams.add(previous)
      const { requestId } = chatStore.adoptStreamingRequest(abortController, branch, actor, {
        held: timing,
      })
      // Its branch's stream holds it now: no moment passes with neither holding it.
      chatStore.unadmittedSends.delete(abortController)
      streamRequestId = requestId
      // A stop before RUN_STARTED still cancels the admission by its key.
      if (held.pending?.admission) pendingAdmissions.set(requestId, held.pending.admission)
      streamConversationId = reconnectThreadId = branch
      if (draft) {
        const { key } = draft
        chatStore.moveComposer(key, branch)
        const shown = drafts.openKey === key
        drafts.adopt(key, branch)
        if (shown) chatStore.setActiveConversation(branch)
      } else if (view && chatStore.viewOf(activeConversationId.value) === view) {
        chatStore.setActiveConversation(branch)
      }
    }

    const finalizeConversation = () => {
      const convIdx = conversations.value.findIndex((c) => c.id === streamConversationId)
      if (convIdx === -1) return
      const conv = conversations.value[convIdx]
      if (!conv) return

      const msgList = messages.value[streamConversationId]
      if (handler.findMsg()) {
        conv.lastMessage = (msgList && lastTextPreview(msgList)) ?? conv.lastMessage
        conv.updatedAt = Date.now()
      }

      if (msgList && !conv.avatars?.length) {
        const extracted = extractConversationAvatars(msgList)
        if (extracted.length) conv.avatars = extracted
      }

      if (conv.title === 'New Chat' && titleSeed) {
        conv.title = titleSeed.length > 30 ? titleSeed.substring(0, 30) + '...' : titleSeed
      }
    }

    const handler = createAgUiStreamHandler({
      getConversationId: writeId,
      messagesMap: rows,
      model,
      agent,
      mode: selectionMode(runInput.agent),
      initialAssistantMsgId: aiMessageId,
      onInboxDelivered: (entry, msg) => inbox.onDelivered(streamConversationId, entry, msg),
      onInboxWithdrawn: (entries) => inbox.onWithdrawn(streamConversationId, entries),
      onMachineMount: (machineId) =>
        machineMountHooks()?.applyServerMount(streamConversationId, machineId),
      onEnvironmentFocus: (focus) =>
        machineMountHooks()?.applyServerFocus?.(streamConversationId, focus),
      onContextState: (state) => chatStore.setContextState(streamConversationId, state),
      ...createCompactionHooks(chatStore, onRun),
      // The run is the one the 202 admitted: a stop from here on cancels the run, not
      // the admission.
      onRunStarted: (event) =>
        onRun((requestId) => {
          pendingAdmissions.delete(requestId)
          chatStore.setReconnecting(timing, false)
          if (runInfo(event).runKind === 'compact') chatStore.setRunPhase(requestId, 'compacting')
          chatStore.setRunActorName(
            requestId,
            actorName({
              model,
              agent: handler.state.streamAgent,
              agent_name: handler.state.streamAgentName,
              mode: handler.state.streamMode,
            })
          )
          chatStore.setActivityKind(timing, runActivityKind(handler.state.streamModel ?? model))
        }),
      onRunComplete: () => {
        clearCancelTimeout(streamConversationId)
        finalizeConversation()
        finalizeStreamRequest()
      },
      onRunError: (msg) => tagRunError(streamConversationId, msg, true),
    })

    // Phase A 结束：收到后端首个 SSE 事件(或任何终止)时，把锚定的 user 消息从
    // 'sending' 翻为 'sent'，收起气泡上的"送达中"转圈。一次性，且在所有出口兜底调用，
    // 确保转圈不会因流提前夭折而悬挂。
    const markUserSent = () => {
      const userMsg = turnList()?.find((m) => m.id === anchorUserMsgId)
      if (userMsg && userMsg.status === 'sending') userMsg.status = 'sent'
    }

    const follower = createRunFollower(
      handler,
      () => streamConversationId,
      () => streamRequestId,
      markUserSent
    )
    const { applyEvent } = follower

    let assistantFailureHandled = false
    // Set when the server refused the turn for a run on its branch: it joins that run.
    let joinBusy: (() => Promise<void>) | undefined
    let runStarted = false

    // The turn's assistant row: the streamed one, else an empty row so the outcome has a home.
    const assistantRow = (): Message | undefined => {
      const msg = handler.findMsg()
      if (msg) return msg
      const msgList = turnList()
      if (!msgList) return undefined
      msgList.push({
        id: `stream-fallback-${Date.now()}`,
        conversationId: writeId(),
        role: 'assistant',
        content: '',
        timestamp: Date.now(),
        model: handler.state.streamModel,
        agent: handler.state.streamAgent,
        agent_name: handler.state.streamAgentName,
        mode: handler.state.streamMode,
      })
      return msgList[msgList.length - 1]
    }

    const failAssistant = (errorText: string) => {
      const msg = assistantRow()
      if (!msg) return
      assistantFailureHandled = true
      failMessage(streamConversationId, msg, errorText)
    }

    // A held send the server never named a branch for has nothing stored to read back.
    const refreshPersistedBranch = async () => {
      if (!streamConversationId) return
      const conv = conversations.value.find((c) => c.id === streamConversationId)
      const sessionId = conv?.sessionId || runInput.sessionId
      if (!sessionId) return
      await loadSessionMessages(streamConversationId, { force: true, sessionId })
    }

    let dispatched = false
    try {
      if (opts.lateInput) {
        const { signal } = abortController
        let onAbort: (() => void) | undefined
        const aborted = new Promise<never>((_, reject) => {
          onAbort = () => reject(new DOMException('The operation was aborted.', 'AbortError'))
          if (signal.aborted) {
            onAbort()
            return
          }
          signal.addEventListener('abort', onAbort, { once: true })
        })
        try {
          runInput = { ...runInput, ...(await Promise.race([opts.lateInput, aborted])) }
        } finally {
          if (onAbort) signal.removeEventListener('abort', onAbort)
        }
      }
      dispatched = true
      if (admission && held?.pending) held.pending.admission = admission
      else if (admission) onRun((requestId) => pendingAdmissions.set(requestId, admission))
      // 使用流式 API
      await streamChatMessage(
        runInput,
        {
          onAccepted: (accepted) => {
            adopt(accepted)
            if (!accepted.queued && accepted.run) {
              follower.bindServerRunId(accepted.run)
              if (accepted.branch) agentStore.recordAcceptedRun(accepted.branch, accepted.run)
            }
            // The hook's contract: the server took a run carrying this environment, machine, or isolated boundary.
            const acceptedIsolated =
              runInput.lockEnv === true ||
              (runInput.lockEnv !== false && runInput.envPolicy === 'isolated')
            const originDraftKey = draft?.key ?? view?.sourceId ?? ''
            if (!accepted.queued && runInput.initialEnvironment) {
              machineMountHooks()?.commitInitialEnvironment?.(
                originDraftKey,
                streamConversationId,
                acceptedIsolated,
                runInput.initialEnvironment
              )
            } else if (!accepted.queued && acceptedIsolated) {
              machineMountHooks()?.markIsolated?.(streamConversationId)
            } else if (!accepted.queued && runInput.machineId !== undefined) {
              machineMountHooks()?.markSynced(streamConversationId, runInput.machineId)
            }
          },
          onEvent: (event, id) => {
            if (
              opts.whenBusy &&
              !runStarted &&
              event.type === 'RUN_ERROR' &&
              event.code === 'RUN_ACTIVE'
            ) {
              joinBusy = opts.whenBusy
              return
            }
            if (event.type === 'RUN_STARTED') runStarted = true
            applyEvent(event, id)
          },
          onQueued: (turn) => {
            const list = turnList()
            const anchor = list?.findIndex((m) => m.id === anchorUserMsgId) ?? -1
            if (anchor >= 0) list?.splice(anchor, 1)
            inbox.accept(streamConversationId, turn)
            chatStore.setReconnecting(timing, false)
            handler.forceClose()
            finalizeStreamRequest()
          },
          onDone: handler.handleDone,
          onRetry: () => chatStore.setReconnecting(timing, true),
          onError: (error: string) => {
            handler.setStreamConnected(false)
            markUserSent()
            if (abortController.signal.aborted) return
            // May be recoverable: the outer catch decides whether to reconnect.
            if (reconnectThreadId && !handler.state.runClosed) return
            failAssistant(error)
            handler.forceClose()
            finalizeStreamRequest()
          },
        },
        abortController.signal
      )
      if (joinBusy) {
        // Nothing was written: the turn leaves the list and joins the queue.
        const list = turnList()
        const anchor = list?.findIndex((m) => m.id === anchorUserMsgId) ?? -1
        if (anchor >= 0) list?.splice(anchor, 1)
        handler.forceClose()
        finalizeStreamRequest()
        await joinBusy()
        return
      }
      if (handler.state.runClosed) {
        await refreshPersistedBranch()
      }
    } catch (error) {
      handler.setStreamConnected(false)
      if (admission?.cancellation) {
        const result = await admission.cancellation
        if (detachedStreams.has(abortController.signal)) return
        if (result.error) {
          const reason = normalizeApiError(result.error).message
          failAssistant(t('chat.error.stopUnconfirmed', { reason }))
          handler.forceClose()
        } else {
          handler.closeStopped()
        }
        markUserSent()
        finalizeStreamRequest()
        return
      }
      // Attempt SSE reconnection only for recoverable (retryable) errors.
      // Non-retryable errors (4xx client errors like 400) should surface immediately.
      if (
        isRetryableDrop(error) &&
        reconnectThreadId &&
        !handler.state.runClosed &&
        !abortController.signal.aborted
      ) {
        const outcome = await follower.reconnect(reconnectThreadId, abortController.signal, {
          silent: isStreamResetError(error),
        })
        if (outcome === 'reconnected') {
          await refreshPersistedBranch()
          return
        }
        if (outcome === 'reloaded' || outcome === 'aborted' || outcome === 'still_running') {
          if (outcome === 'still_running') {
            detachStreamingAssistants(turnList())
            handler.forceClose()
          }
          markUserSent()
          finalizeStreamRequest()
          return
        }
        // outcome === 'failed': the run is gone and the DB reload failed → surface the error.
      }

      if (isAbortLikeError(error) && detachedStreams.has(abortController.signal)) return
      if (isAbortLikeError(error) && !dispatched) {
        opts.onPreDispatchAbort?.()
        finalizeStreamRequest()
        return
      }

      console.error('Error sending message:', error)

      // 兜底：流在收到任何事件前就夭折/被中止，收起 user 气泡的"送达中"转圈
      markUserSent()

      // 更新所有未完成 AI 消息状态
      const msgList = turnList()
      const isAbort = isAbortLikeError(error)
      // Race guard: if abort was triggered by cancel API and stream handler
      // already processed RUN_ERROR(cancelled), skip client-side fallback
      const raced = isAbort && handler.state.runClosed
      if (msgList && !raced && isAbort) {
        // A client-side stop ends the same way as a cancelled run.
        handler.closeStopped()
      } else if (msgList && !raced) {
        const isForbidden = isApiClientError(error) && error.kind === 'forbidden'
        const errorText = isForbidden
          ? t('chat.error.forbiddenAction')
          : isApiClientError(error) && error.message
            ? error.message
            : t('chat.error.unknown')

        let handledAssistant = assistantFailureHandled
        for (const m of msgList) {
          if (m.role !== 'assistant' || m.status !== 'streaming') continue
          handledAssistant = true
          failMessage(streamConversationId, m, errorText)
        }

        if (!handledAssistant) {
          if (!runStarted && opts.onRejected) opts.onRejected(errorText)
          else failAssistant(errorText)
        }
        // Nothing runs on, as on onError: thinking, tools, a pending question and a
        // line still retrying all end here.
        handler.forceClose()
      }
      // 清理 AbortController
      finalizeStreamRequest()

      // 中止后以库为准（_incomplete 只来自历史），按钮由重载带出
      if (isAbort) await refreshPersistedBranch()
    } finally {
      onRun((requestId) => pendingAdmissions.delete(requestId))
    }
  }

  // What the run's working bar says it is doing, by the model it runs on.
  const runActivityKind = (modelId?: string) =>
    runActivityKindForModel(modelId ? modelCatalogStore.getModelById(modelId) : undefined)

  const newRunId = () => `run_${randomUUID()}`

  // The tree and branch a run of this entry names (on its own branch unless given one).
  const runBranch = (id: string, branch?: string): { tree?: string; session?: string } => {
    const conv = conversations.value.find((c) => c.id === id)
    const session = branch || conv?.sessionId || id
    return {
      tree: conv?.treeId || chatStore.treeIdOf(id) || chatStore.treeIdOf(session),
      session,
    }
  }
  // Shows a view over the entry, in place of any; a branch switch resolving meanwhile no
  // longer moves the screen.
  const showView = (view: EntryView): EntryView => {
    selectVersion++
    return chatStore.showView({ ...view, path: view.path.map((message) => ({ ...message })) })
  }
  // A branch run (an edit, a retry, a send or continue from the demo) goes from a view over
  // the entry it came from until its 202, the entry keeping its own branch and run. The view
  // continues the branch the entry shows (the view's own, for a run from inside one) at the
  // message it branches from, so a resend after a rejected or stopped start branches there
  // again. The demo, which nothing on the server backs, starts a new tree.
  const openView = (source: string, path: Message[], anchor?: number | null): EntryView => {
    const session = isEphemeralConversationId(source)
      ? undefined
      : (chatStore.viewOf(source)?.session ?? runBranch(source).session)
    return showView({ sourceId: source, session, anchor, path, messages: [] })
  }
  // What a held send names: the branch its view continues, in its entry's tree as known when
  // sent, and where it branches from it, with the machine choice its entry has as it is
  // sent; else a new tree (a draft's, or a view of the demo's), which starts on the owner's
  // default machine. A read of that still in flight is waited for inside the run, so a fast
  // first send still mounts it.
  const heldRun = (view?: EntryView, isolated = false, lockEnv?: boolean, draftKey?: string) => {
    if (view?.session) {
      return {
        fields: {
          threadId: runBranch(view.sourceId, view.session).tree,
          sessionId: view.session,
          branchParentMessageId: view.anchor ?? undefined,
          branchFromRoot: view.anchor === null,
          ...(isolated ? {} : withMachineMount(view.sourceId)),
        },
      }
    }
    const draftId = draftKey ?? view?.sourceId ?? ''
    const defaultRead = machineMountHooks()?.ensureDefaultLoaded?.()
    const resolveNewTreeEnv = (): Pick<TurnInput, 'machineId' | 'initialEnvironment'> => {
      const hooks = machineMountHooks()
      if (hooks?.pendingInitialEnvironment) {
        const env = hooks.pendingInitialEnvironment(draftId, isolated)
        return env ? { initialEnvironment: env } : {}
      }
      return isolated ? {} : withMachineMount('', true)
    }
    const lockField = {
      ...(isolated ? { envPolicy: 'isolated' as const } : {}),
      ...(lockEnv !== undefined ? { lockEnv } : {}),
    }
    return {
      fields: defaultRead ? lockField : { ...lockField, ...resolveNewTreeEnv() },
      lateInput: defaultRead?.then(resolveNewTreeEnv),
    }
  }

  /** What shows under a key: a draft's exchange, the view over an entry, else its messages. */
  const displayMessages = shownMessages
  // A node on the map is the view over the entry: its path, on the node's branch, without
  // touching the entry's canonical branch or instructions hash; a run from it branches there.
  const selectMapTarget = (conversationId: string, target: ConversationTreeTarget) => {
    if (!conversations.value.some((c) => c.id === conversationId)) return
    showView({
      sourceId: conversationId,
      session: runBranch(conversationId, target.sessionId).session,
      anchor: target.anchor ?? null,
      path: target.messages,
      messages: [],
    })
  }

  // The demo, which nothing on the server backs, is never run on: a run from it goes from a
  // view of its messages, which starts a new tree.
  const demoView = (id: string) =>
    isEphemeralConversationId(id) ? openView(id, messages.value[id] ?? []) : undefined

  // A message never stored goes again in full from where it was sent: its draft, whose
  // next send starts the exchange over; the view shown, cut back to before it (a message on
  // the demo's path included); the demo, from a view showing it up to there; or its entry,
  // cut back to before it.
  const reopenForResend = (id: string, list: Message[], index: number) => {
    if (drafts.get(id)) return drafts.open(id)
    const view = chatStore.viewOf(id)
    if (view) return void view.path.splice(index)
    if (isEphemeralConversationId(id)) return void openView(id, list.slice(0, index))
    cancelResume(id)
    list.splice(index)
    chatStore.setActiveConversation(id)
  }

  // A send from the composer: from the draft on screen, else from the open entry: from the
  // view over it (a map node's, or one whose send failed or stopped, again from where it
  // branches), from a new view when the entry is the demo, else on its own branch.
  const sendMessage = async ({ text, attachments, selection, envPolicy, lockEnv }: ChatSend) => {
    const model = selectionModel(selection)
    const agent = selectionPresetId(selection)
    const source = activeConversationId.value
    const draft = source ? undefined : drafts.get(drafts.openKey)
    const view = source ? (chatStore.viewOf(source) ?? demoView(source)) : undefined
    if (!draft && !source) return
    const normalizedText = text.trim()
    const attachmentCopies = (attachments ?? []).map((attachment) => ({ ...attachment }))
    const runInputContent = buildRunInputContent(normalizedText, attachmentCopies)
    const { agent: runAgent, queueOpts } = buildQueueOptions(
      selection,
      model ? modelCatalogStore.getModelById(model) : undefined
    )
    // 用户消息保持 'sending'：从"发出"到"后端回传首个 SSE 事件"这段(Phase A，消息在路上 /
    // 后端预处理)用气泡上的淡灰转圈表达。executeStream 在收到首个事件时翻为 'sent'(并在
    // 终止/错误路径兜底翻转，避免转圈悬挂)。
    const newMessage = createOptimisticUserMessage(
      source ?? '',
      normalizedText,
      attachmentCopies,
      model
    )
    const runInput = (fields: Partial<TurnInput>): TurnInput => ({
      ...fields,
      runId: newRunId(),
      messages: [{ id: newMessage.id, role: 'user', content: runInputContent }],
      ...(runAgent ? { agent: runAgent } : {}),
    })

    // A held send, one at a time: there is no branch yet to queue another on. A send from
    // a failed or stopped one starts its exchange over. The composer is the draft's, or the
    // entry's under its view.
    const sendHeld = async (target: HeldTarget) => {
      const { held: from, key: composer } = holderOf(target)
      if (from.pending) return chatStore.restoreToComposer(composer, text, attachments)
      from.messages.splice(0, from.messages.length, newMessage)
      const effectiveIsolated = lockEnv === true || (lockEnv !== false && envPolicy === 'isolated')
      const { fields, lateInput } = heldRun(
        'view' in target ? target.view : undefined,
        effectiveIsolated,
        lockEnv,
        composer
      )
      await executeStream({
        target,
        anchorUserMsgId: newMessage.id,
        runInput: runInput(fields),
        lateInput,
        onPreDispatchAbort: () => {
          const index = from.messages.findIndex((m) => m.id === newMessage.id)
          if (index >= 0) from.messages.splice(index, 1)
          chatStore.restoreToComposer(composer, text, newMessage.attachments)
          // Taken back, a view holds nothing: its entry shows itself, the text in its composer.
          if ('view' in target && chatStore.viewOf(composer) === target.view) chatStore.leaveView()
        },
        model,
        agent,
        titleSeed: normalizedText,
      })
    }
    if (view) return sendHeld({ view })
    if (draft) return sendHeld({ draft })
    if (!source) return

    // A running conversation takes the turn at its next step instead of a new
    // run, and the stream (or resume probe) following that run keeps going.
    const queue = () =>
      inbox.queue(source, source, normalizedText, attachmentCopies, runInputContent, queueOpts)
    if (chatStore.isConversationRunning(source)) return queue()

    // 取消可能存在的 resume 流，避免其 catch 清理误删 send 的占位消息
    cancelResume(source)
    if (!messages.value[source]) messages.value[source] = []
    messages.value[source].push(newMessage)
    // 更新会话最后一条消息，移到顶部
    const convIndex = conversations.value.findIndex((c) => c.id === source)
    const conv = conversations.value[convIndex]
    if (conv) {
      conv.lastMessage = previewMessage(newMessage)
      conv.updatedAt = Date.now()
      conversations.value.splice(convIndex, 1)
      conversations.value.unshift(conv)
    }
    const branch = runBranch(source)
    await executeStream({
      target: { entry: source },
      anchorUserMsgId: newMessage.id,
      runInput: runInput({
        threadId: branch.tree,
        sessionId: branch.session,
        ...(envPolicy === 'isolated' ? {} : withMachineMount(source)),
      }),
      model,
      agent,
      titleSeed: normalizedText,
      whenBusy: queue,
    })
  }

  // 重新生成：对一段 assistant run 用「当前设置」创建新分支。调用方（ChatCard）负责读取
  // 当前选中的 model/agent/thinking/systemPrompt 并传入，本函数不感知 UI 状态。
  // conversationId names an entry (the view over it included), or a draft.
  const regenerateMessage = async (
    conversationId: string,
    assistantMsgId: string,
    selection?: NativeAgentSelection
  ) => {
    const msgList = displayMessages(conversationId)
    if (!msgList) return

    const assistantIdx = msgList.findIndex((m) => m.id === assistantMsgId)
    if (assistantIdx < 0) return

    // 向上找最近的一条起轮消息作为重生成锚点（跳过续轮系统通知）
    let userIdx = -1
    for (let i = assistantIdx; i >= 0; i--) {
      const candidate = msgList[i]
      if (candidate && startsTurn(candidate)) {
        userIdx = i
        break
      }
    }
    const userMsg = userIdx >= 0 ? msgList[userIdx] : undefined
    if (!userMsg) return // 没有可继续的用户消息，放弃

    const model = selectionModel(selection)
    const agent = selectionPresetId(selection)

    if (isEphemeralConversationId(conversationId) || !userMsg.dbId) {
      // 未落库的消息（演示会话、草稿或视图里的、发送失败的）无法走后端 regenerate：回到这条
      // user 之前，用原内容走完整重发（sendMessage 会重新追加 user 消息 + 占位）。
      const text = userMsg.inputText ?? userMsg.content
      const attachments = userMsg.attachments?.map((a) => ({ ...a }))
      reopenForResend(conversationId, msgList, userIdx)
      await sendMessage({ selection, text, attachments })
      return
    }

    // 后端消息：重新生成写出一条新枝，从显示在原条目上的视图发出；原条目保持原样（在跑就继续跑）。
    const view = openView(conversationId, msgList.slice(0, userIdx + 1), userMsg.dbId)
    const aiMessageId = (Date.now() + 1).toString()
    view.messages.push({
      id: aiMessageId,
      conversationId,
      role: 'assistant',
      content: '',
      reasoning_content: '',
      images: [],
      timestamp: Date.now(),
      status: 'streaming',
      model,
      agent,
    })

    await executeStream({
      target: { view },
      aiMessageId,
      anchorUserMsgId: userMsg.id,
      runInput: {
        ...heldRun(view).fields,
        runId: newRunId(),
        regenerate: true,
        // 后端会忽略此消息的落库，但 buildChatRequestFromRunInput 要求 messages 非空。
        messages: [
          {
            id: userMsg.id,
            role: 'user',
            content: [{ type: 'text' as const, text: userMsg.content }],
          },
        ],
        ...(selection ? { agent: selection } : {}),
      },
      model,
      agent,
    })
  }

  // 继续：不追加用户轮，后端从当前分支的历史直接发起下一次模型调用。
  // options: go on on another channel than the branch's last run called.
  const continueRun = async (
    conversationId: string,
    selection?: NativeAgentSelection,
    { switchChannel, channel }: ContinueOptions = {}
  ) => {
    // From the view shown (a map node's), else from a view of the demo, else on the entry.
    const view = chatStore.viewOf(conversationId) ?? demoView(conversationId)
    const msgList = view ? view.messages : messages.value[conversationId]
    if (!msgList) return
    const model = selectionModel(selection)
    const agent = selectionPresetId(selection)

    if (!view) cancelResume(conversationId)

    const aiMessageId = Date.now().toString()
    msgList.push({
      id: aiMessageId,
      conversationId,
      role: 'assistant',
      content: '',
      reasoning_content: '',
      images: [],
      timestamp: Date.now(),
      status: 'streaming',
      model,
      agent,
    })

    const branch = runBranch(conversationId)
    await executeStream({
      target: view ? { view } : { entry: conversationId },
      aiMessageId,
      // Continues the branch on screen: the view's, or the entry's own.
      runInput: {
        ...(view
          ? heldRun(view).fields
          : {
              threadId: branch.tree,
              sessionId: branch.session,
              ...withMachineMount(conversationId),
            }),
        runId: newRunId(),
        continue: true,
        ...(switchChannel ? { switchChannel: true, ...(channel ? { channel } : {}) } : {}),
        messages: [],
        ...(selection ? { agent: selection } : {}),
      },
      model,
      agent,
    })
  }

  const compactRun = createCompactRunner({
    resolveView: (id) => chatStore.viewOf(id) ?? demoView(id),
    messagesOf: (id) => messages.value[id],
    cancelResume,
    heldFields: (view) => heldRun(view).fields,
    branchFields: runBranch,
    newRunId,
    runStream: executeStream,
  })

  // conversationId names an entry (the view over it included), or a draft.
  const editMessage = async (
    conversationId: string,
    userMsgId: string,
    nextText: string,
    selection?: NativeAgentSelection,
    nextAttachments?: ImageAttachment[]
  ) => {
    const msgList = displayMessages(conversationId)
    if (!msgList) return
    const userIdx = msgList.findIndex((m) => m.id === userMsgId && m.role === 'user')
    if (userIdx < 0) return
    const original = msgList[userIdx]
    if (!original) return
    const attachments = (nextAttachments ?? original.attachments)?.map((a) => ({ ...a })) ?? []
    const normalizedText = nextText.trim()
    if (!normalizedText && attachments.length === 0) return

    if (
      isEphemeralConversationId(conversationId) ||
      (!original.dbId && original.parentDbId === undefined)
    ) {
      reopenForResend(conversationId, msgList, userIdx)
      await sendMessage({ selection, text: normalizedText, attachments })
      return
    }

    const previousBranchOptions = original.branch?.options ?? []
    const optimisticBranchTotal = Math.max(
      original.branch?.total ?? 1,
      previousBranchOptions.length
    )
    const optimisticBranch = {
      current: optimisticBranchTotal + 1,
      total: optimisticBranchTotal + 1,
      options: [
        ...previousBranchOptions,
        {
          messageId: 0,
          sessionId: '',
        },
      ],
    }
    // 编辑写出一条新枝，从显示在原条目上的视图发出；原条目保持原样（在跑就继续跑）。
    const view = openView(conversationId, msgList.slice(0, userIdx), original.parentDbId ?? null)
    const newMessage: Message = {
      id: `edit-${Date.now()}`,
      conversationId,
      role: 'user',
      content: normalizedText,
      inputText: normalizedText,
      attachments: attachments.length > 0 ? attachments : undefined,
      timestamp: Date.now(),
      status: 'sending',
      model: selectionModel(selection),
      branch: optimisticBranch,
    }
    view.messages.push(newMessage)

    await executeStream({
      target: { view },
      anchorUserMsgId: newMessage.id,
      runInput: {
        ...heldRun(view).fields,
        runId: newRunId(),
        messages: [
          {
            id: newMessage.id,
            role: 'user',
            content: buildRunInputContent(normalizedText, attachments),
          },
        ],
        ...(selection ? { agent: selection } : {}),
      },
      model: selectionModel(selection),
      agent: selectionPresetId(selection),
      titleSeed: normalizedText,
    })
  }

  // Switching to another branch opens its entry: the branch itself when it is one,
  // else the newest entry continuing it.
  const switchMessageBranch = (conversationId: string, sessionId: string) =>
    selectConversation(sessionId, conversationId)

  // 每个条目各自的 cancel 超时句柄，流结束时清除
  const cancelTimeouts = new Map<string, ReturnType<typeof setTimeout>>()

  const clearCancelTimeout = (conversationId: string) => {
    const timeout = cancelTimeouts.get(conversationId)
    if (timeout !== undefined) clearTimeout(timeout)
    cancelTimeouts.delete(conversationId)
  }

  // Stops what is shown: a conversation's run (under a map node's view too), or the send of
  // a draft or of the view a send went from, which the server has not named a branch for
  // (the open one by default). Only that send runs on screen then. Other entries keep running.
  const stopStreaming = (shown?: string | null) => {
    const target = shown ?? activeConversationId.value ?? drafts.openKey
    if (!target) return
    const held = heldOn(target)
    if (held) {
      // One still held back (a machine read) is taken back into the composer; one sent is
      // cancelled by its key, its holder showing the outcome once the receipt is in.
      const { pending, timing } = held
      if (!pending || timing?.stopping) return
      if (!pending.admission) return pending.controller.abort()
      if (timing) timing.stopping = true
      return stopAdmission(pending.admission, timing)
    }
    const conversationId = target
    // A stop already sent stands: pressing again neither resends it nor pushes
    // its fallback back.
    if (chatStore.runTiming(conversationId)?.stopping) return
    const stopped = chatStore.streamRequestId(conversationId)
    const admission = stopped === undefined ? undefined : pendingAdmissions.get(stopped)
    // The run shows as stopping at once, owned here or not (another device's, or one a
    // page load is still probing).
    chatStore.setRunStopping(conversationId, true)
    if (admission) return stopAdmission(admission, chatStore.runTiming(conversationId))
    // Fire cancel API; a stream owned here falls back to client abort on failure or if the
    // SSE does not close within 5s. Both act only on the stream being stopped: a run started
    // on the entry meanwhile is not cut off.
    const abortStopped = () => {
      if (stopped !== undefined) chatStore.abortRequest(stopped)
    }
    cancelRun(conversationId).catch(() => {
      // Not stopped: the run goes on showing as it was (followed again, it is no
      // longer stopping); a stream owned here ends now.
      chatStore.setRunStopping(conversationId, false)
      abortStopped()
    })
    if (stopped === undefined) return
    clearCancelTimeout(conversationId)
    cancelTimeouts.set(
      conversationId,
      setTimeout(() => {
        cancelTimeouts.delete(conversationId)
        abortStopped()
      }, 5000)
    )
  }

  return {
    conversations,
    activities,
    messages,
    activeConversationId,
    currentUser,
    isLoadingSessions,
    isLoadingMessages,
    sendMessage,
    regenerateMessage,
    continueRun,
    compactRun,
    editMessage,
    switchMessageBranch,
    selectMapTarget,
    displayMessages,
    selectConversation,
    syncActiveActivity,
    loadSessions,
    loadMoreSessions,
    pinConversation,
    markConversationRead,
    deleteConversation,
    loadSessionMessages,
    loadOlderMessages,
    isStreaming,
    // Per-conversation streaming flag: the stop button must reflect what the user is
    // *viewing* (a conversation, or a draft by its key), not whichever one last
    // triggered a stream; under a held send, only that send.
    isConversationRunning: (shown: string | null) => {
      const held = heldOn(shown)
      return held ? !!held.pending : chatStore.isConversationRunning(shown)
    },
    isConversationStreaming: (shown: string | null) => {
      const held = heldOn(shown)
      return held ? !!held.pending : chatStore.isConversationStreaming(shown)
    },
    stopStreaming,
    withdrawQueuedMessage: inbox.withdraw,
  }
}
