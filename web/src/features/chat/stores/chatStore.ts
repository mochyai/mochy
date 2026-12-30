import {
  computed,
  markRaw,
  reactive,
  ref,
  shallowReactive,
  watch,
  onScopeDispose,
  type Ref,
} from 'vue'
import { defineStore } from 'pinia'
import { t } from '@/shared/i18n'
import { onAccountReset } from '@/shared/lib/accountReset'
import type {
  Conversation,
  ComposerImageAttachment,
  EntryView,
  ImageAttachment,
  Message,
  LocalRunTiming,
  QueuedInput,
} from '@/features/chat/types'

import type { ContextStart, ConversationActivity, TreeActivity, UsageBefore } from '../wire'
import type { ParsedContextState } from '../composables/agUiCustomGuards'
import {
  buildActivityStreamParams,
  hydrateLedgerFromCache,
  isBranchOutsideWindow,
  projectTreeBranches,
  reconcileActivityPageLedger,
  removeBranchFromLedger,
  type ActivityPageOptions,
  type ProjectedTree,
  type TreeSortKey,
} from './activityWindow'
import { clearInboxRecovery, readInboxRecovery, writeInboxRecovery } from '../inboxRecoveryStorage'
import { clearQuestionRecovery } from '../questionRecoveryStorage'
import { clearFollowedEntries } from '../followedEntriesStorage'
import {
  clearComposerDrafts,
  readComposerDrafts,
  writeComposerDrafts,
} from '../composerDraftStorage'

export const useChatStore = defineStore('chat', () => {
  const conversations = ref<Conversation[]>([])
  const deletedConversationIds = new Set<string>()
  // Activity arrives per tree; `treeActivities` is the monotonic ledger holding every
  // known tree regardless of window, while `conversations` projects only trees within
  // `[top .. activityWindowTail]` plus open/streaming entries (`keepsEntry`).
  const treeActivities = ref<Record<string, TreeActivity>>({})
  const activities = ref<Record<string, ConversationActivity>>({})
  const activityNextCursor = ref<string | undefined>(undefined)
  const hasMoreActivities = ref(false)
  const activityWindowTail = ref<TreeSortKey | null>(null)
  const isLoadingMoreActivities = ref(false)
  const activityPageCount = ref(0)
  const hasMoreMessages = ref<Record<string, boolean>>({})
  const usageBefore = ref<Record<string, UsageBefore | undefined>>({})
  const loadingOlderMessages = ref<Record<string, boolean>>({})
  // Maps branch/conversation id -> tree id learned from history or activity before conv rows exist.
  const branchTreeIds = ref<Record<string, string>>({})
  const recordBranchTree = (branchId: string, treeId: string | undefined): void => {
    if (branchId && treeId) branchTreeIds.value[branchId] = treeId
  }
  const treeIdOf = (conversationId: string | null | undefined): string | undefined => {
    if (!conversationId) return undefined
    return (
      conversations.value.find((c) => c.id === conversationId)?.treeId ||
      branchTreeIds.value[conversationId]
    )
  }
  // The last run each entry's own stream saw end. The feed reports the same end a
  // moment later; until then an entry naming that run as active is not running.
  const endedRuns = new Map<string, string>()
  // The run of an entry the user stopped, by its server id, until it ends.
  const stoppedRuns = new Map<string, string>()
  const settleEnded = (id: string, activity: ConversationActivity): ConversationActivity =>
    activity.running && activity.active_run?.run_id === endedRuns.get(id)
      ? { ...activity, running: false, active_run: undefined }
      : activity
  /** The entry's stream saw `runId` end: the entry is not running it any more. */
  const endRun = (id: string, runId: string) => {
    endedRuns.set(id, runId)
    if (stoppedRuns.get(id) === runId) stoppedRuns.delete(id)
    const activity = activities.value[id]
    if (!activity) return
    const settled = settleEnded(id, activity)
    if (settled === activity) return
    activities.value[id] = settled
  }
  // Pins still saving: an update cannot flip them back before the save settles.
  const pendingPins = new Set<string>()
  // Pins an entry at once and saves it; a failed save puts the pin back.
  const pinEntry = async (id: string, pinned: boolean, save: () => Promise<void>) => {
    if (pendingPins.has(id)) return
    const previous = conversations.value.find((c) => c.id === id)?.pinned
    pendingPins.add(id)
    const set = (value: boolean | undefined) => {
      const conversation = conversations.value.find((c) => c.id === id)
      if (conversation) conversation.pinned = value
    }
    set(pinned)
    try {
      await save()
    } catch (error) {
      set(previous)
      throw error
    } finally {
      pendingPins.delete(id)
    }
  }
  // An entry the server no longer lists stopped being a leaf (another branch grew
  // from its tail), or was deleted. The open or streaming one stays until left.
  const keepsEntry = (id: string) => activeConversationId.value === id || !!runs.get(id)?.stream
  const projectTrees = (trees: ProjectedTree[], isGone?: (c: Conversation) => boolean) =>
    projectTreeBranches(trees, {
      conversations,
      activities,
      windowTail: activityWindowTail.value,
      deletedConversationIds,
      pendingPins,
      recordBranchTree,
      settleEnded,
      keepsEntry,
      isStreaming: (id) => !!runs.get(id)?.stream,
      isGone,
    })
  // An entry that left the list because its data went (deleted, or no longer a leaf of
  // its tree), not because it left the loaded window: its tree still holds it there, or
  // the tree itself fell out of the window.
  const leftData = (conversation: Conversation) => {
    if (deletedConversationIds.has(conversation.id) || !conversation.treeId) return true
    const tree = treeActivities.value[conversation.treeId]
    if (!tree) return false
    return tree.deleted || !tree.branches.some((b) => b.session_id === conversation.id)
  }
  // Deleted trees have already left the ledger. Clear their per-entry state here,
  // and remove their rows in the same write as the rest of the frame.
  const clearDeleted = (deleted: Set<string>) => {
    if (!deleted.size) return
    for (const c of conversations.value) {
      if (c.treeId && deleted.has(c.treeId)) clearConversation(c.id)
    }
  }
  const setEntryRead = (id: string, read: boolean) => {
    const current = activities.value[id]
    if (!current) return
    activities.value[id] = read
      ? { ...current, has_unread: false, marked_unread: false, unread_runs: [] }
      : { ...current, has_unread: true, marked_unread: true }
  }
  // Changed trees: newer versions only. Trees outside `activityWindowTail` update the
  // ledger without entering `conversations` unless `keepsEntry` holds them.
  const applyActivities = (delta: Record<string, TreeActivity>) => {
    const changed: ProjectedTree[] = []
    const deleted = new Set<string>()
    for (const [treeId, tree] of Object.entries(delta)) {
      if (tree.unchanged || tree.version <= (treeActivities.value[treeId]?.version ?? -1)) continue
      treeActivities.value[treeId] = tree
      if (tree.deleted) deleted.add(treeId)
      else changed.push({ treeId, tree, updateExisting: true })
    }
    if (!changed.length && !deleted.size) return
    clearDeleted(deleted)
    projectTrees(changed, (c) => !!c.treeId && deleted.has(c.treeId))
  }
  // Another server: its trees are another set, at versions of their own.
  const forgetActivity = () => {
    treeActivities.value = {}
    activities.value = {}
    activityNextCursor.value = undefined
    hasMoreActivities.value = false
    activityWindowTail.value = null
    isLoadingMoreActivities.value = false
    activityPageCount.value = 0
  }
  const treeVersions = () =>
    new Map(Object.entries(treeActivities.value).map(([id, a]) => [id, a.version]))
  // Reconciles one authoritative page of the anchored window (head snapshot from SSE or a
  // paged continuation from GET /api/activity/list?after=). `unchanged: true` trees keep
  // their ledger data intact while counting as present in the returned range.
  const applyActivityPage = (
    pageTrees: Record<string, TreeActivity>,
    opts: ActivityPageOptions = {},
    base: Map<string, number> = treeVersions()
  ) => {
    const isHead = opts.isHead ?? false
    const result = reconcileActivityPageLedger(
      treeActivities.value,
      pageTrees,
      opts,
      activityWindowTail.value,
      base
    )
    const deleted = new Set(result.deletedTrees)
    for (const { treeId, old } of result.tombstonedTrees) {
      treeActivities.value[treeId] = { ...old, deleted: true, branches: [] }
      deleted.add(treeId)
    }
    clearDeleted(deleted)
    const forgotten = new Set<string>()
    for (const { treeId, old } of result.forgottenTrees) {
      forgotten.add(treeId)
      for (const branch of old.branches) {
        if (!keepsEntry(branch.session_id)) delete activities.value[branch.session_id]
      }
    }
    activityNextCursor.value = result.nextCursor
    hasMoreActivities.value = Boolean(result.nextCursor)
    activityWindowTail.value = result.pageTail
    // A row whose tree left the ledger goes unless kept: on a head page every such row,
    // on a continuation the rows of the trees it forgot.
    projectTrees(
      Object.entries(treeActivities.value)
        .filter(([, tree]) => !tree.deleted)
        .map(([treeId, tree]) => ({
          treeId,
          tree,
          updateExisting: result.updatedTrees.has(treeId),
        })),
      (c) =>
        !!c.treeId &&
        (deleted.has(c.treeId) ||
          (!treeActivities.value[c.treeId] &&
            !keepsEntry(c.id) &&
            (isHead || forgotten.has(c.treeId))))
    )
    if (isHead) activityPageCount.value++
  }
  // Complete snapshot: full-range head page with no cursor.
  const applySnapshot = (
    snapshot: Record<string, TreeActivity>,
    base: Map<string, number> = treeVersions()
  ) => applyActivityPage(snapshot, { isHead: true }, base)
  const activityStreamParams = () =>
    buildActivityStreamParams(treeActivities.value, activityWindowTail.value)
  const messages = ref<Record<string, Message[]>>({})
  // Active epoch/delta context state per conversation (absent if unknown).
  const contextStates = ref<Record<string, ParsedContextState>>({})
  const setContextState = (conversationId: string, state: ParsedContextState | undefined): void => {
    if (state?.instructionsHash) {
      contextStates.value = { ...contextStates.value, [conversationId]: state }
    } else if (conversationId in contextStates.value) {
      const { [conversationId]: _, ...rest } = contextStates.value
      contextStates.value = rest
    }
  }
  const activeConversationId = ref<string | null>(null)
  // Entries whose history is read again when next shown: a load failed in transport, or it
  // was left at a map node while it does not stream here.
  const needsHistoryReload = new Set<string>()
  // The view over the open entry (see EntryView). Opening anything, that entry itself
  // included, lets it go; a send of it still in flight runs on unseen.
  const view = ref(null) as Ref<EntryView | null>
  const viewOf = (id: string | null | undefined): EntryView | undefined =>
    id && view.value?.sourceId === id ? view.value : undefined
  /** The entry shows a view over itself in place of its branch. */
  const showsView = (id: string) => !!viewOf(id)
  // Until a send goes from it, a view is a map node's: it holds no run of its own, so its
  // entry's run shows (and stops) under it.
  const sentFrom = (shown: EntryView) => !!shown.timing
  /** The view over the entry once a send went from it, which then shows its own run. */
  const heldView = (id: string | null | undefined): EntryView | undefined => {
    const shown = viewOf(id)
    return shown && sentFrom(shown) ? shown : undefined
  }
  /** What an entry shows while a view is over it: the path, then the view's own exchange. */
  const viewMessages = (id: string | null | undefined): Message[] | undefined => {
    const shown = viewOf(id)
    return shown && [...shown.path, ...shown.messages]
  }
  // What a view's user turn said goes back to its source's composer once its send ended
  // without a 202, which nothing else keeps (a retry has no user turn). Not into a source
  // that is gone.
  const giveBackTurn = (left: EntryView) => {
    const turn = left.messages.find((m) => m.role === 'user')
    if (turn && conversations.value.some((c) => c.id === left.sourceId))
      restoreToComposer(left.sourceId, turn.inputText ?? turn.content, turn.attachments)
  }
  const dropView = (): EntryView | undefined => {
    const left = view.value ?? undefined
    view.value = null
    // A send ended without its 202 leaves its turn to the composer; one still out keeps it.
    if (left && !left.pending) giveBackTurn(left)
    return left
  }
  /** Shows a view over its entry in place of any shown; returns the reactive view. */
  const showView = (next: EntryView): EntryView => {
    dropView()
    view.value = next
    return view.value
  }
  /** The open entry shows itself again; left at a map node, it reads its history again. */
  const leaveView = () => {
    const left = dropView()
    if (left && !sentFrom(left) && !isConversationStreaming(left.sourceId))
      needsHistoryReload.add(left.sourceId)
  }
  // Every send the server has not admitted yet (a draft's, a view's, shown or not): no
  // entry holds one, so an account reset aborts them here, and an update waits for them.
  const unadmittedSends = shallowReactive(new Set<AbortController>())
  const isLoadingSessions = ref(false)
  const isLoadingMessages = ref(false)
  const isHydrated = ref(false)
  // Everything a run of an entry keeps locally, in one record per entry: its stream
  // (several entries stream at once; the open one is only the one on screen), the
  // run timing the working bar shows, the replay hold and the resume probe.
  // Removing an entry drops the whole record.
  interface EntryRun {
    stream?: { controller: AbortController; requestId: number }
    timing?: LocalRunTiming
    // The replay hold: a resumed round's backlog shows once complete. Owned by a
    // token so only the follower that set it can clear it.
    hold?: symbol
    // A page-load resume shows the run as working while it probes; the probe
    // gives the indicator back to what it replaced when it finds no stream.
    probe?: { timing: LocalRunTiming; previous?: LocalRunTiming }
    // Bumped whenever the entry's stream changes owner, so a load started
    // before can tell its snapshot is stale.
    version: number
  }
  const runs = reactive(new Map<string, EntryRun>())
  const entryRun = (id: string): EntryRun => {
    const existing = runs.get(id)
    if (existing) return existing
    const created: EntryRun = { version: 0 }
    runs.set(id, created)
    return runs.get(id) ?? created
  }
  let lastRequestId = 0
  const getConversationStreamVersion = (id: string) => runs.get(id)?.version ?? 0
  const runTiming = (id: string | null): LocalRunTiming | undefined =>
    id ? runs.get(id)?.timing : undefined
  const finishLocalRun = (conversationId: string) => {
    for (const message of messages.value[conversationId] ?? []) {
      message.retryHint = undefined
      message.retryInfo = undefined
      if (message.role === 'assistant') message.streamConnected = false
      for (const tool of message.tool_calls ?? []) {
        tool.awaitingResult = false
        if (tool.status === 'running') tool.status = 'done'
      }
    }
    const timing = runTiming(conversationId)
    if (timing && timing.finishedAt === undefined) {
      timing.finishedAt = Date.now()
      // A phase is a step of the run in progress (compacting).
      timing.phase = undefined
      timing.compactingTarget = undefined
      timing.stopping = undefined
    }
  }
  let lastRunId = 0
  // Reactive from the start: the one object an indicator is, wherever it is held.
  const createRunTiming = (
    requestId: number,
    conversationId: string | null,
    actorName?: string
  ): LocalRunTiming =>
    reactive({
      runId: ++lastRunId,
      requestId,
      conversationId,
      startedAt: Date.now(),
      ...(actorName ? { actorName } : {}),
    })
  /** The indicator of a send no entry holds yet (before its 202). */
  const newRunTiming = (actorName?: string) => createRunTiming(0, null, actorName)
  const startRunTiming = (conversationId: string, requestId: number, actorName?: string) => {
    const run = entryRun(conversationId)
    run.version++
    const timing = createRunTiming(requestId, conversationId, actorName)
    run.timing = timing
    return timing
  }
  const beginRunProbe = (conversationId: string, actorName?: string): LocalRunTiming => {
    const run = entryRun(conversationId)
    // A probe replacing a shown one gives back what that one replaced.
    const previous = run.probe && run.probe.timing === run.timing ? run.probe.previous : run.timing
    run.timing = createRunTiming(0, conversationId, actorName)
    // The stored (reactive) object is the identity callers hand back.
    const timing = run.timing
    run.probe = { timing, previous }
    return timing
  }
  /** A probe that found no stream gives the indicator back to what it showed before. */
  const endRunProbe = (timing: LocalRunTiming): void => {
    const run = timing.conversationId ? runs.get(timing.conversationId) : undefined
    if (!run || run.probe?.timing !== timing) return
    if (run.timing === timing) run.timing = run.probe.previous
    run.probe = undefined
  }
  const drafts = ref<Record<string, string>>(readComposerDrafts())
  // Drafts change only by replacement, so the watch sees every change; a
  // failed write leaves the draft in memory for this page.
  watch(drafts, (value) => writeComposerDrafts(value), { flush: 'post' })
  // File objects cannot be serialized in inbox recovery JSON. Keep unsent images
  // here so switching conversations or remounting the composer preserves retries.
  const composerImageDrafts = shallowReactive(new Map<string, ComposerImageAttachment[]>())
  // Turns queued into a running conversation's inbox, in send order.
  const recovery = readInboxRecovery()
  const queuedInputs = ref<Record<string, QueuedInput[]>>(recovery?.queued ?? {})
  // Undelivered input handed back to the composer (withdrawn or failed to queue);
  // the composer of that conversation consumes it when shown.
  const composerRestores = ref<Record<string, { text: string; attachments?: ImageAttachment[] }[]>>(
    recovery?.restores ?? {}
  )
  // Inbox outcomes that raced ahead of their POST response, by conversation.
  const settledInbox = new Map<string, Map<number, 'delivered' | 'withdrawn'>>(
    recovery?.settled.map(([id, entries]) => [id, new Map(entries)])
  )
  const inboxRevision = ref(0)
  const inboxComposerDrafts = ref<
    Record<string, { text: string; attachments?: ImageAttachment[] }>
  >(recovery?.drafts ?? {})
  const saveInboxComposerDraft = (id: string, text: string, attachments?: ImageAttachment[]) => {
    inboxComposerDrafts.value[id] = { text, attachments }
  }
  const clearInboxComposerDraft = (id: string) => {
    delete inboxComposerDrafts.value[id]
  }
  const inboxErrors = ref<Record<string, string>>({})
  const inboxVersions = new Map<string, number>()
  const inboxSnapshotRequests = new Map<string, number>()
  const inboxGeneration = ref(0)
  const touchInbox = (id: string) => inboxVersions.set(id, (inboxVersions.get(id) ?? 0) + 1)
  const settleInbox = (conversationId: string, id: number, status: 'delivered' | 'withdrawn') => {
    let settled = settledInbox.get(conversationId)
    if (!settled) settledInbox.set(conversationId, (settled = new Map()))
    const first = !settled.has(id)
    settled.set(id, status)
    while (settled.size > 512) {
      const oldest = settled.keys().next().value
      if (oldest === undefined) break
      settled.delete(oldest)
    }
    inboxRevision.value++
    touchInbox(conversationId)
    return first
  }
  const flushInboxRecovery = () => {
    if (
      !writeInboxRecovery({
        queued: queuedInputs.value,
        restores: composerRestores.value,
        settled: Array.from(settledInbox, ([id, entries]) => [id, Array.from(entries)]),
        drafts: inboxComposerDrafts.value,
      })
    ) {
      for (const id of new Set([
        ...Object.keys(queuedInputs.value),
        ...Object.keys(composerRestores.value),
        ...Object.keys(inboxComposerDrafts.value),
      ])) {
        inboxErrors.value[id] = t('chat.error.storageFullInbox')
      }
    }
  }
  watch([queuedInputs, composerRestores, inboxRevision, inboxComposerDrafts], flushInboxRecovery, {
    deep: true,
    flush: 'post',
  })
  if (typeof window !== 'undefined') {
    window.addEventListener('pagehide', flushInboxRecovery)
    onScopeDispose(() => window.removeEventListener('pagehide', flushInboxRecovery))
  }

  const addQueuedInput = (conversationId: string, item: QueuedInput): void => {
    queuedInputs.value[conversationId] = [...(queuedInputs.value[conversationId] ?? []), item]
  }

  const findQueuedInput = (conversationId: string, localId: string): QueuedInput | undefined =>
    queuedInputs.value[conversationId]?.find((item) => item.localId === localId)

  // Delivered turns whose real turn is still held back with a replay: they stay
  // shown in the queue until the replay shows that turn, in the same update.
  const heldQueued = ref<Record<string, QueuedInput[]>>({})
  const removeQueuedInput = (conversationId: string, localId: string): QueuedInput | undefined => {
    const list = queuedInputs.value[conversationId]
    const item = list?.find((entry) => entry.localId === localId)
    if (!list || !item) return undefined
    const rest = list.filter((entry) => entry !== item)
    if (rest.length) queuedInputs.value[conversationId] = rest
    else delete queuedInputs.value[conversationId]
    return item
  }
  /** A delivered turn leaves the queue; while a replay holds its real turn back, it stays shown. */
  const handOffQueuedInput = (conversationId: string, localId: string): void => {
    const item = removeQueuedInput(conversationId, localId)
    if (item && isReplayHeld(conversationId))
      heldQueued.value[conversationId] = [...(heldQueued.value[conversationId] ?? []), item]
  }
  /** The queue as it shows: what is queued, plus delivered turns not shown yet. */
  const shownQueuedInputs = (conversationId: string): QueuedInput[] => {
    const queued = queuedInputs.value[conversationId] ?? []
    const held = heldQueued.value[conversationId]
    return held ? [...held, ...queued] : queued
  }

  const takeQueuedByInboxId = (
    conversationId: string,
    inboxId: number
  ): QueuedInput | undefined => {
    const item = queuedInputs.value[conversationId]?.find((entry) => entry.inboxId === inboxId)
    return item ? removeQueuedInput(conversationId, item.localId) : undefined
  }

  const restoreToComposer = (
    conversationId: string,
    text: string,
    attachments?: ImageAttachment[]
  ): void => {
    if (!text.trim() && !attachments?.length) return
    composerRestores.value[conversationId] = [
      ...(composerRestores.value[conversationId] ?? []),
      { text, attachments },
    ]
  }

  const takeComposerRestores = (
    conversationId: string,
    maxImages = Infinity,
    maxFiles = Infinity
  ) => {
    const restores = composerRestores.value[conversationId] ?? []
    let imageRoom = Math.max(0, maxImages)
    let fileRoom = Math.max(0, maxFiles)
    const taken: typeof restores = []
    const remaining: typeof restores = []
    for (const item of restores) {
      const kept: ImageAttachment[] = []
      const overflow: ImageAttachment[] = []
      for (const att of item.attachments ?? []) {
        const isFile = att.kind === 'file'
        if (isFile) {
          if (fileRoom > 0) {
            kept.push(att)
            fileRoom -= 1
          } else {
            overflow.push(att)
          }
        } else if (imageRoom > 0) {
          kept.push(att)
          imageRoom -= 1
        } else {
          overflow.push(att)
        }
      }
      const attachments = item.attachments ? kept : undefined
      if (item.text || attachments?.length) taken.push({ ...item, attachments })
      if (overflow.length) remaining.push({ text: '', attachments: overflow })
    }
    if (!taken.length) return taken
    const draft = inboxComposerDrafts.value[conversationId]
    saveInboxComposerDraft(
      conversationId,
      [...taken.map((item) => item.text).filter(Boolean), draft?.text].filter(Boolean).join('\n'),
      [...taken.flatMap((item) => item.attachments ?? []), ...(draft?.attachments ?? [])]
    )
    if (remaining.length) composerRestores.value[conversationId] = remaining
    else delete composerRestores.value[conversationId]
    return taken
  }
  // Is anything streaming, a send no entry holds yet included (e.g. defer an app update
  // until nothing does).
  const isStreaming = computed(
    () => unadmittedSends.size > 0 || [...runs.values()].some((run) => !!run.stream)
  )
  // The entries a stream runs here for.
  const streamingIds = computed(() =>
    [...runs.entries()].filter(([, run]) => !!run.stream).map(([id]) => id)
  )

  // Does this entry's own stream run here. Reactive inside a computed/effect.
  const isConversationStreaming = (conversationId: string | null): boolean =>
    conversationId !== null && !!runs.get(conversationId)?.stream

  const isConversationRunning = (conversationId: string | null): boolean =>
    isConversationStreaming(conversationId) ||
    (conversationId !== null && activities.value[conversationId]?.running === true)

  const streamSignal = (conversationId: string): AbortSignal | undefined =>
    runs.get(conversationId)?.stream?.controller.signal

  const removeConversation = (id: string) => {
    const treeId = treeIdOf(id)
    conversations.value = conversations.value.filter((conversation) => conversation.id !== id)
    removeBranchFromLedger(treeActivities.value, id, treeId)
    clearConversation(id)
  }
  const clearConversation = (id: string) => {
    deletedConversationIds.add(id)
    abortStreamingRequest(id)
    runs.delete(id)
    delete messages.value[id]
    delete hasMoreMessages.value[id]
    delete usageBefore.value[id]
    delete loadingOlderMessages.value[id]
    setContextState(id, undefined)
    delete activities.value[id]
    delete branchTreeIds.value[id]
    endedRuns.delete(id)
    stoppedRuns.delete(id)
    needsHistoryReload.delete(id)
    // Its view goes with it, giving nothing back.
    if (view.value?.sourceId === id) view.value = null
    clearDraft(id)
    composerImageDrafts.delete(id)
    delete queuedInputs.value[id]
    delete heldQueued.value[id]
    delete composerRestores.value[id]
    settledInbox.delete(id)
    clearInboxComposerDraft(id)
    delete inboxErrors.value[id]
    touchInbox(id)
    if (activeConversationId.value === id) activeConversationId.value = null
  }

  const hydrate = (
    initialConversations: Conversation[],
    initialMessages: Record<string, Message[]>,
    initialActivity?: { trees: Record<string, TreeActivity>; windowTail?: TreeSortKey | null }
  ): void => {
    if (isHydrated.value) return
    conversations.value = initialConversations
    messages.value = initialMessages
    if (initialActivity) {
      activityWindowTail.value = initialActivity.windowTail ?? null
      hydrateLedgerFromCache(
        initialActivity.trees,
        treeActivities.value,
        activities.value,
        recordBranchTree,
        settleEnded
      )
    }
    isHydrated.value = true
  }

  const setConversations = (nextConversations: Conversation[]): void => {
    conversations.value = nextConversations
  }

  const setConversationMessages = (conversationId: string, nextMessages: Message[]): void => {
    messages.value = {
      ...messages.value,
      [conversationId]: nextMessages,
    }
  }

  // Opening anything lets the view over the entry left go, or over the entry itself when
  // it is opened again: it then shows itself. Leaving an out-of-window entry prunes it
  // from the projection once nothing keeps it; reopening one projects it back in.
  const setActiveConversation = (conversationId: string | null): void => {
    const previous = activeConversationId.value
    leaveView()
    activeConversationId.value = conversationId
    if (
      previous &&
      previous !== conversationId &&
      isBranchOutsideWindow(
        previous,
        treeIdOf(previous),
        treeActivities.value,
        activityWindowTail.value
      ) &&
      !keepsEntry(previous)
    ) {
      conversations.value = conversations.value.filter((c) => c.id !== previous)
    }
    if (conversationId) {
      const treeId = treeIdOf(conversationId)
      const tree = treeId ? treeActivities.value[treeId] : undefined
      if (treeId && tree && !tree.deleted) projectTrees([{ treeId, tree, updateExisting: false }])
    }
  }

  const setLoadingSessions = (loading: boolean): void => {
    isLoadingSessions.value = loading
  }

  const setLoadingMessages = (loading: boolean): void => {
    isLoadingMessages.value = loading
  }

  // A new stream of an entry replaces that entry's previous one only.
  const replaceStream = (conversationId: string) => {
    const previous = runs.get(conversationId)?.stream
    if (!previous) return
    finishLocalRun(conversationId)
    previous.controller.abort()
  }
  const ownStream = (conversationId: string, controller: AbortController) => {
    const requestId = ++lastRequestId
    entryRun(conversationId).stream = { controller: markRaw(controller), requestId }
    return requestId
  }

  const beginStreamingRequest = (
    conversationId: string,
    actorName?: string
  ): { requestId: number; controller: AbortController; timing: LocalRunTiming } => {
    replaceStream(conversationId)
    const controller = new AbortController()
    const requestId = ownStream(conversationId, controller)
    const timing = startRunTiming(conversationId, requestId, actorName)
    return { requestId, controller, timing }
  }

  const adoptStreamingRequest = (
    controller: AbortController,
    conversationId: string,
    actorName?: string,
    /** What the run showed until this stream was the entry's, which carries on as its
     * run's: the probe that found the stream, or the working bar of a send no entry held
     * until its 202. */
    shown?: { probe: LocalRunTiming } | { held: LocalRunTiming }
  ): { requestId: number } => {
    replaceStream(conversationId)
    const requestId = ownStream(conversationId, controller)
    const run = entryRun(conversationId)
    const probe = shown && 'probe' in shown ? shown.probe : undefined
    const probed = !!probe && run.probe?.timing === probe
    if (probed) run.probe = undefined
    // A probe the indicator moved past (replaced, or stopped) cannot carry on.
    const carried =
      shown && 'held' in shown ? shown.held : probed && run.timing === probe ? probe : undefined
    if (carried && carried.finishedAt === undefined) {
      run.version++
      carried.requestId = requestId
      carried.conversationId = conversationId
      if (actorName) carried.actorName = actorName
      run.timing = carried
    } else {
      startRunTiming(conversationId, requestId, actorName)
    }
    return { requestId }
  }

  const ownerOf = (requestId: number): string | undefined => {
    for (const [id, run] of runs) if (run.stream?.requestId === requestId) return id
    return undefined
  }

  const liveTiming = (requestId: number): LocalRunTiming | undefined => {
    const timing = runTiming(ownerOf(requestId) ?? null)
    return timing?.requestId === requestId && timing.finishedAt === undefined ? timing : undefined
  }

  const setRunStartedAt = (requestId: number, startedAt: number): void => {
    const timing = liveTiming(requestId)
    if (timing && Number.isFinite(startedAt)) timing.startedAt = startedAt
  }

  const setRunActorName = (requestId: number, actorName: string): void => {
    const timing = liveTiming(requestId)
    if (timing) timing.actorName = actorName
  }

  const setRunPhase = (requestId: number, phase: LocalRunTiming['phase']): void => {
    const timing = liveTiming(requestId)
    if (!timing) return
    timing.phase = phase
    if (phase !== 'compacting') timing.compactingTarget = undefined
  }

  const setCompactingTarget = (requestId: number, target: ContextStart | undefined): void => {
    const timing = liveTiming(requestId)
    if (timing) timing.compactingTarget = target
  }

  const setActivityKind = (
    timing: LocalRunTiming | undefined,
    activityKind: LocalRunTiming['activityKind']
  ): void => {
    if (timing && timing.finishedAt === undefined) timing.activityKind = activityKind
  }
  const setRunActivityKind = (
    requestId: number,
    activityKind: LocalRunTiming['activityKind']
  ): void => setActivityKind(liveTiming(requestId), activityKind)

  // Marks the run the entry shows, owned or still probed, as stopping. The stop is
  // kept by the server's run id, so the same run followed again (after a client
  // fallback, or a page load) still shows as stopping; a newer run does not.
  const setRunStopping = (conversationId: string, on: boolean): void => {
    const timing = runTiming(conversationId)
    const live = timing && timing.finishedAt === undefined ? timing : undefined
    if (live) live.stopping = on || undefined
    // An ended run's timing still shows its duration: the run stopped is the feed's.
    const runId = live?.serverRunId ?? activities.value[conversationId]?.active_run?.run_id
    if (on && runId) stoppedRuns.set(conversationId, runId)
    if (!on) stoppedRuns.delete(conversationId)
  }

  // The stream names the run it follows: one the user stopped shows as stopping.
  const bindRunId = (requestId: number, runId: string): void => {
    const timing = liveTiming(requestId)
    if (!timing) return
    timing.serverRunId = runId
    if (timing.conversationId && stoppedRuns.get(timing.conversationId) === runId)
      timing.stopping = true
  }

  // The one writer of a run's reconnecting flag: on a working bar (a held send's before its
  // 202), or on the live run of a stream.
  const setReconnecting = (timing: LocalRunTiming | undefined, on: boolean): void => {
    if (timing && timing.finishedAt === undefined) timing.reconnecting = on || undefined
  }
  const setRunReconnecting = (requestId: number, on: boolean): void =>
    setReconnecting(liveTiming(requestId), on)

  const holdReplay = (conversationId: string): symbol => {
    const token = Symbol('replayHold')
    entryRun(conversationId).hold = token
    return token
  }
  const releaseReplay = (token: symbol | undefined): void => {
    if (!token) return
    for (const [id, run] of runs) {
      if (run.hold !== token) continue
      run.hold = undefined
      delete heldQueued.value[id]
    }
  }
  const isReplayHeld = (conversationId: string | null): boolean =>
    !!conversationId && !!runs.get(conversationId)?.hold

  const completeStreamingRequest = (requestId: number): void => {
    const id = ownerOf(requestId)
    if (!id) return
    finishLocalRun(id)
    entryRun(id).stream = undefined
  }

  const streamRequestId = (conversationId: string): number | undefined =>
    runs.get(conversationId)?.stream?.requestId
  // Aborts one stream, if it is still some entry's.
  const abortRequest = (requestId: number): void => {
    const id = ownerOf(requestId)
    if (id) abortStreamingRequest(id)
  }

  const abortStreamingRequest = (conversationId: string): void => {
    const stream = runs.get(conversationId)?.stream
    if (!stream) return
    finishLocalRun(conversationId)
    stream.controller.abort()
    entryRun(conversationId).stream = undefined
  }

  // The composer is keyed by its conversation, or by its draft until the draft becomes
  // the branch it opened: what it holds then moves to the branch's key.
  const moveComposer = (from: string, to: string): void => {
    const text = drafts.value[from]
    clearDraft(from)
    if (text && !drafts.value[to]) setDraft(to, text)
    const images = composerImageDrafts.get(from)
    composerImageDrafts.delete(from)
    if (images && !composerImageDrafts.has(to)) composerImageDrafts.set(to, images)
    const restores = composerRestores.value[from]
    delete composerRestores.value[from]
    if (restores) composerRestores.value[to] = [...(composerRestores.value[to] ?? []), ...restores]
    const inboxDraft = inboxComposerDrafts.value[from]
    clearInboxComposerDraft(from)
    if (inboxDraft && !inboxComposerDrafts.value[to]) inboxComposerDrafts.value[to] = inboxDraft
  }

  const setDraft = (conversationId: string, text: string): void => {
    if (text.trim()) {
      drafts.value = { ...drafts.value, [conversationId]: text }
    } else {
      clearDraft(conversationId)
    }
  }

  const clearDraft = (conversationId: string): void => {
    if (conversationId in drafts.value) {
      const { [conversationId]: _, ...rest } = drafts.value
      drafts.value = rest
    }
  }

  const reset = (): void => {
    for (const run of runs.values()) run.stream?.controller.abort()
    runs.clear()
    for (const controller of unadmittedSends) controller.abort()
    unadmittedSends.clear()
    view.value = null
    needsHistoryReload.clear()
    conversations.value = []
    forgetActivity()
    branchTreeIds.value = {}
    endedRuns.clear()
    stoppedRuns.clear()
    deletedConversationIds.clear()
    messages.value = {}
    hasMoreMessages.value = {}
    usageBefore.value = {}
    loadingOlderMessages.value = {}
    contextStates.value = {}
    activeConversationId.value = null
    isLoadingSessions.value = false
    isLoadingMessages.value = false
    isHydrated.value = false
    drafts.value = {}
    composerImageDrafts.clear()
    queuedInputs.value = {}
    heldQueued.value = {}
    composerRestores.value = {}
    inboxComposerDrafts.value = {}
    settledInbox.clear()
    inboxRevision.value++
    inboxErrors.value = {}
    inboxVersions.clear()
    inboxSnapshotRequests.clear()
    inboxGeneration.value++
    clearInboxRecovery()
    clearComposerDrafts()
    clearQuestionRecovery()
    clearFollowedEntries()
  }
  onScopeDispose(onAccountReset(reset), true)

  return {
    activities,
    treeActivities,
    activityNextCursor,
    hasMoreActivities,
    activityWindowTail,
    isLoadingMoreActivities,
    activityPageCount,
    hasMoreMessages,
    usageBefore,
    loadingOlderMessages,
    branchTreeIds,
    recordBranchTree,
    treeIdOf,
    deletedConversationIds,
    removeConversation,
    leftData,
    applyActivities,
    applyActivityPage,
    applySnapshot,
    activityStreamParams,
    setEntryRead,
    endRun,
    treeVersions,
    forgetActivity,
    pinEntry,
    conversations,
    messages,
    contextStates,
    setContextState,
    activeConversationId,
    needsHistoryReload,
    viewOf,
    heldView,
    showView,
    leaveView,
    viewMessages,
    showsView,
    giveBackTurn,
    unadmittedSends,
    isLoadingSessions,
    isLoadingMessages,
    getConversationStreamVersion,
    runTiming,
    isStreaming,
    streamingIds,
    isConversationStreaming,
    isConversationRunning,
    streamSignal,
    isReplayHeld,
    drafts,
    composerImageDrafts,
    queuedInputs,
    composerRestores,
    addQueuedInput,
    findQueuedInput,
    removeQueuedInput,
    handOffQueuedInput,
    shownQueuedInputs,
    takeQueuedByInboxId,
    settledInbox,
    settleInbox,
    inboxErrors,
    inboxComposerDrafts,
    saveInboxComposerDraft,
    clearInboxComposerDraft,
    flushInboxRecovery,
    inboxVersions,
    inboxSnapshotRequests,
    inboxGeneration,
    touchInbox,
    restoreToComposer,
    takeComposerRestores,
    hydrate,
    setConversations,
    setConversationMessages,
    setActiveConversation,
    setLoadingSessions,
    setLoadingMessages,
    holdReplay,
    releaseReplay,
    setRunStartedAt,
    setRunActorName,
    setRunPhase,
    setCompactingTarget,
    setActivityKind,
    setRunActivityKind,
    setRunStopping,
    bindRunId,
    setReconnecting,
    setRunReconnecting,
    newRunTiming,
    beginStreamingRequest,
    adoptStreamingRequest,
    beginRunProbe,
    endRunProbe,
    completeStreamingRequest,
    abortStreamingRequest,
    streamRequestId,
    abortRequest,
    setDraft,
    clearDraft,
    moveComposer,
    reset,
  }
})
