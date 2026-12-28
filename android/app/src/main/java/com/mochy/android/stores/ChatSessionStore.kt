package com.mochy.android.stores

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.chat.AdmittedRunResult
import com.mochy.android.domain.chat.AgentSelectionPayload
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.NEW_CONVERSATION_DRAFT_KEY
import com.mochy.android.domain.chat.QueuedDeliveryMode
import com.mochy.android.domain.chat.QueuedTurn
import com.mochy.android.domain.chat.RunPhase
import com.mochy.android.domain.session.BranchAgentSelection
import com.mochy.android.domain.workspace.InitialBranchEnvironment
import com.mochy.android.stores.chat.ChatInboxReconciler
import com.mochy.android.stores.chat.ChatSendAttemptTracker
import com.mochy.android.stores.state.BranchSelectionSyncCoordinator
import com.mochy.android.stores.state.ChatSessionReducers
import com.mochy.android.stores.state.ChatSessionUiState
import com.mochy.android.transport.api.ChatBranchClient
import com.mochy.android.transport.api.SendTurnRequest
import com.mochy.android.transport.http.AuthSnapshot
import java.util.UUID
import java.util.concurrent.atomic.AtomicLong
import java.util.concurrent.atomic.AtomicReference
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update

/**
 * Owns active conversation branch history, optimistic turn submission, AG-UI 1.0 resumable
 * streaming (`?profile=3&remnant=1`), inbox queue management with recall tombstones, and
 * interactive questions/gates with 10s presence heartbeats.
 */
class ChatSessionStore(
    private val chatClient: ChatBranchClient,
    dispatcher: CoroutineDispatcher = Dispatchers.Default,
    private val clientIdProvider: () -> String = { "android-${UUID.randomUUID()}" },
    private val clockMs: () -> Long = System::currentTimeMillis,
    private val onVisibleMessagesAppended: ((branchId: String, messageIds: List<String>) -> Unit)? = null,
    private val isShareSelectionActive: ((branchId: String) -> Boolean)? = null,
    queuedFilePersistence: QueuedFileCachePersistence? = null,
) {
    private val scopeOwner = ScopedCoroutineOwner(dispatcher)
    private val branchGeneration = AtomicLong(0L)
    private val accountScopeEpoch = AtomicLong(0L)
    private val inboxStateLock = Any()
    private val openBranchJob = AtomicReference<Job?>(null)
    private val sendTracker = ChatSendAttemptTracker()
    private val inboxReconciler = ChatInboxReconciler(queuedFilePersistence)
    private val selectionSync = BranchSelectionSyncCoordinator()
    @Volatile
    private var activeExecId: String? = null
    private val localClientId: String = clientIdProvider()

    private val _state = MutableStateFlow(ChatSessionUiState())
    val state: StateFlow<ChatSessionUiState> = _state.asStateFlow()

    private val _sendInFlight = MutableStateFlow(false)
    val sendInFlight: StateFlow<Boolean> = _sendInFlight.asStateFlow()
    private val _isForkSubmitting = MutableStateFlow(false)
    val isForkSubmitting: StateFlow<Boolean> = _isForkSubmitting.asStateFlow()
    private val _forkSubmittingBranchKeys = MutableStateFlow<Set<String>>(emptySet())
    val forkSubmittingBranchKeys: StateFlow<Set<String>> = _forkSubmittingBranchKeys.asStateFlow()
    private val _sendCompletionSeq = MutableStateFlow(0L)
    val sendCompletionSeq: StateFlow<Long> = _sendCompletionSeq.asStateFlow()
    private val _sendFailureSeq = MutableStateFlow(0L)
    val sendFailureSeq: StateFlow<Long> = _sendFailureSeq.asStateFlow()
    private val _sendSettledSeq = MutableStateFlow(0L)
    val sendSettledSeq: StateFlow<Long> = _sendSettledSeq.asStateFlow()

    fun isForkSubmitting(branchKey: String): Boolean = sendTracker.isForkSubmitting(branchKey)
    fun recordSendSettled() { _sendSettledSeq.update { it + 1L } }
    fun recordSendFailure() { _sendFailureSeq.update { it + 1L }; _sendSettledSeq.update { it + 1L } }

    private fun syncSendFlagsForActiveBranch() {
        val (inFlight, forkActive) = sendTracker.snapshotForBranch(_state.value.branchId ?: NEW_CONVERSATION_DRAFT_KEY)
        _sendInFlight.value = inFlight; _isForkSubmitting.value = forkActive
        _forkSubmittingBranchKeys.value = sendTracker.forkSubmittingBranchKeys()
    }

    data class BranchTargetPin(val branchKey: String, val generation: Long, val newDraftEpoch: Long = 0L) {
        val branchId: String? get() = branchKey.takeIf { it != NEW_CONVERSATION_DRAFT_KEY }
    }

    fun captureBranchTarget(): BranchTargetPin {
        while (true) {
            val g1 = branchGeneration.get()
            val bid = _state.value.branchId ?: NEW_CONVERSATION_DRAFT_KEY
            val epoch = if (bid == NEW_CONVERSATION_DRAFT_KEY) sendTracker.currentNewDraftEpoch() else 0L
            if (g1 == branchGeneration.get()) return BranchTargetPin(bid, g1, epoch)
        }
    }

    internal fun beginNewDraftHandoff(): Long = sendTracker.beginNewDraftHandoff()
    internal fun endNewDraftHandoff(handoffId: Long) = sendTracker.endNewDraftHandoff(handoffId)

    fun isBranchTargetCurrent(pin: BranchTargetPin): Boolean =
        branchGeneration.get() == pin.generation && (_state.value.branchId ?: NEW_CONVERSATION_DRAFT_KEY) == pin.branchKey

    private lateinit var branchOps: ChatSessionBranchOps
    private val streaming = ChatSessionStreaming(
        chatClient = chatClient, scopeOwner = scopeOwner, state = _state,
        localClientId = localClientId, clockMs = clockMs,
        isBranchCurrent = { bid, gen -> branchGeneration.get() == gen && _state.value.branchId == bid },
        onResyncRequested = { bid, gen -> branchOps.resyncMessagesFromServer(bid, gen) },
        reconcileQueuedTurns = ::reconcileQueuedTurns,
        onVisibleMessagesAppended = onVisibleMessagesAppended,
        isShareSelectionActive = isShareSelectionActive,
    )

    init {
        branchOps = ChatSessionBranchOps(
            chatClient = chatClient, state = _state, branchGeneration = branchGeneration,
            accountScopeEpoch = accountScopeEpoch, inboxStateLock = inboxStateLock,
            inboxReconciler = inboxReconciler, onActiveExecId = { activeExecId = it },
            onSyncHeartbeats = { streaming.syncPresenceHeartbeats(_state.value.pendingQuestions, _state.value.pendingGates) },
            onStartStream = { bid, gen, runId -> streaming.startEventStream(bid, gen, runId) },
            onResetStreamForFork = {
                openBranchJob.getAndSet(null)?.cancel()
                streaming.stopEventStream(updateUi = false); streaming.clearPresenceHeartbeats()
            },
            isStreamActive = { streaming.isStreamActive }, selectionSync = selectionSync,
        )
    }

    /** Clears active branch presentation without resetting account-scoped caches/tombstones or advancing new-draft epoch. */
    fun openNewDraft(clearedDeletedBranchId: String? = null) {
        resetToNewDraftView(clearedDeletedBranchId)
    }

    /**
     * Clears active branch presentation and, if a first-turn [NEW_CONVERSATION_DRAFT_KEY] send is
     * in flight or awaiting draft handoff, advances the new-draft epoch and returns the detached
     * epoch so callers can pair it with `draftStore.detachNewDraftSlot`.
     */
    internal fun openNewDraftDetachingInFlight(clearedDeletedBranchId: String? = null): Long? {
        val detachedEpoch = sendTracker.advanceNewDraftEpochIfInFlight()
        resetToNewDraftView(clearedDeletedBranchId)
        return detachedEpoch
    }

    private fun resetToNewDraftView(clearedDeletedBranchId: String? = null) {
        branchGeneration.incrementAndGet(); openBranchJob.getAndSet(null)?.cancel()
        streaming.stopEventStream(updateUi = false); streaming.clearPresenceHeartbeats()
        activeExecId = null
        clearedDeletedBranchId?.trim()?.takeIf { it.isNotEmpty() }?.let { selectionSync.clearBranch(it) }
        _state.value = ChatSessionUiState()
        syncSendFlagsForActiveBranch()
    }

    suspend fun openBranch(branchId: String, branchTitle: String = "", treeId: String? = null, isKnownRunning: Boolean = false): Boolean {
        val gen = branchGeneration.incrementAndGet()
        val callerJob = currentCoroutineContext()[Job]
        val previousOpen = openBranchJob.getAndSet(callerJob)
        if (previousOpen != null && previousOpen !== callerJob) previousOpen.cancel()
        streaming.stopEventStream(updateUi = false); streaming.clearPresenceHeartbeats()
        _state.value = ChatSessionUiState(treeId = treeId, branchId = branchId, branchTitle = branchTitle, isLoadingHistory = true)
        syncSendFlagsForActiveBranch()
        return try {
            branchOps.runApiBoolean("Failed opening branch $branchId", branchGen = gen) {
                branchOps.loadBranchSnapshot(branchId, gen, isKnownRunning)
            } && branchGeneration.get() == gen
        } finally {
            openBranchJob.compareAndSet(callerJob, null)
        }
    }

    suspend fun loadOlderMessages(): Boolean {
        val current = _state.value
        val branchId = current.branchId ?: return false
        val gen = branchGeneration.get()
        if (!current.hasMoreHistory || current.isLoadingHistory) return false
        val oldestSeq = current.messages.mapNotNull { it.seqNo.takeIf { s -> s > 0L } }.minOrNull()
        _state.update { it.copy(isLoadingHistory = true) }
        return branchOps.runApiBoolean("Failed loading older messages for $branchId", branchGen = gen) {
            val window = chatClient.loadMessages(branchId = branchId, before = oldestSeq)
            _state.update { cur ->
                if (branchGeneration.get() != gen || cur.branchId != branchId) cur
                else ChatSessionReducers.prependOlderMessages(cur, window.messages, window.hasMore)
            }
        }
    }

    suspend fun sendMessage(
        content: String, parts: List<MessagePart> = emptyList(), agent: AgentSelectionPayload? = null,
        mount: String? = null, environment: InitialBranchEnvironment? = null, queue: Boolean = false,
        deliver: QueuedDeliveryMode? = null, envPolicy: String? = null, lockEnv: Boolean? = null,
        idempotencyKey: String = "run_${UUID.randomUUID()}", authSnapshot: AuthSnapshot? = null,
    ): AdmittedRunResult? = (sendMessageWithOutcome(
        content, parts, agent, mount, environment, queue, deliver, envPolicy, lockEnv, idempotencyKey, authSnapshot = authSnapshot,
    ) as? RunAdmissionOutcome.Accepted)?.result

    suspend fun sendMessageWithOutcome(
        content: String, parts: List<MessagePart> = emptyList(), agent: AgentSelectionPayload? = null,
        mount: String? = null, environment: InitialBranchEnvironment? = null, queue: Boolean = false,
        deliver: QueuedDeliveryMode? = null, envPolicy: String? = null, lockEnv: Boolean? = null,
        idempotencyKey: String = "run_${UUID.randomUUID()}", shouldDispatch: () -> Boolean = { true },
        expectedBranch: BranchTargetPin? = null, authSnapshot: AuthSnapshot? = null,
    ): RunAdmissionOutcome {
        if (!shouldDispatch() || (expectedBranch != null && !isBranchTargetCurrent(expectedBranch))) {
            recordSendSettled(); return RunAdmissionOutcome.Aborted
        }
        val currentBranch = _state.value.branchId
        val branchKey = currentBranch ?: NEW_CONVERSATION_DRAFT_KEY
        val gen = branchGeneration.get()
        if (expectedBranch != null && (branchKey != expectedBranch.branchKey || gen != expectedBranch.generation)) {
            recordSendSettled(); return RunAdmissionOutcome.Aborted
        }
        val attemptId = acquireSendAttempt(branchKey, queue, idempotencyKey)
            ?: run { recordSendSettled(); return RunAdmissionOutcome.Duplicate }
        val req = SendTurnRequest(idempotencyKey, content, parts, localClientId, agent, mount, environment, queue, deliver, false, envPolicy, lockEnv)
        val optimisticId = if (!queue && (parts.isNotEmpty() || content.isNotEmpty())) "local-${UUID.randomUUID()}" else null
        try {
            if (!shouldDispatch() || (expectedBranch != null && !isBranchTargetCurrent(expectedBranch))) {
                recordSendSettled(); return RunAdmissionOutcome.Aborted
            }
            if (optimisticId != null) {
                _state.update { ChatSessionReducers.appendOptimisticUserMessage(it, currentBranch.orEmpty(), content, parts, clockMs(), optimisticId) }
            }
            val outcome = branchOps.executeAdmissionOutcome(branchGen = gen, idempotencyKey = idempotencyKey) {
                if (!shouldDispatch() || (expectedBranch != null && !isBranchTargetCurrent(expectedBranch))) throw SendAbortedException()
                if (currentBranch == null) chatClient.createTreeAndSend(req, authSnapshot)
                else chatClient.sendMessage(currentBranch, req, authSnapshot)
            }
            if ((outcome !is RunAdmissionOutcome.Accepted || outcome.result.queued) && optimisticId != null) {
                _state.update { cur -> ChatSessionReducers.removeMessageById(cur, optimisticId) }
            }
            when (outcome) {
                is RunAdmissionOutcome.Accepted -> { _sendCompletionSeq.update { it + 1L }; recordSendSettled() }
                is RunAdmissionOutcome.Failed -> recordSendFailure()
                is RunAdmissionOutcome.Stale, RunAdmissionOutcome.Duplicate, RunAdmissionOutcome.Aborted -> recordSendSettled()
            }
            return outcome
        } catch (aborted: SendAbortedException) {
            if (optimisticId != null) _state.update { cur -> ChatSessionReducers.removeMessageById(cur, optimisticId) }
            recordSendSettled(); return RunAdmissionOutcome.Aborted
        } finally {
            releaseSendAttempt(attemptId)
        }
    }

    private fun acquireSendAttempt(branchKey: String, queue: Boolean, idempotencyKey: String, isFork: Boolean = false): Long? =
        sendTracker.acquire(branchKey, queue, idempotencyKey, isFork)?.also { syncSendFlagsForActiveBranch() }

    private fun releaseSendAttempt(attemptId: Long) { sendTracker.release(attemptId); syncSendFlagsForActiveBranch() }

    private class SendAbortedException : RuntimeException()

    suspend fun sendNow(
        content: String, parts: List<MessagePart> = emptyList(), agent: AgentSelectionPayload? = null,
        mount: String? = null, idempotencyKey: String = "run_${UUID.randomUUID()}",
        authSnapshot: AuthSnapshot? = null,
    ): AdmittedRunResult? = _state.value.branchId?.let { branchId ->
        branchOps.executeAdmission(branchGeneration.get()) {
            chatClient.sendNow(branchId, SendTurnRequest(idempotencyKey, content, parts, localClientId, agent, mount, null), authSnapshot)
        }
    }

    fun startEventStream(branchId: String, runId: String? = null, fromRound: Boolean = false): Job {
        val gen = if (_state.value.branchId == branchId) branchGeneration.get() else branchGeneration.incrementAndGet()
        _state.update { if (it.branchId == branchId) it else it.copy(branchId = branchId) }
        return streaming.startEventStream(branchId, gen, runId, fromRound)
    }

    fun stopEventStream() = streaming.stopEventStream(updateUi = true)

    fun handleForeground(): Job = scopeOwner.launchGuarded { isCurrent -> branchOps.resyncActiveBranchAndReconnect(isCurrent) }
    fun onNetworkRecovered(): Job = scopeOwner.launchGuarded { isCurrent -> branchOps.resyncActiveBranchAndReconnect(isCurrent) }

    suspend fun stopRun(): Boolean {
        val branchId = _state.value.branchId ?: return false
        val gen = branchGeneration.get()
        return branchOps.runApiBoolean("Failed stopping branch run on $branchId", branchGen = gen) {
            chatClient.stopBranchRun(branchId, activeExecId)
            if (branchGeneration.get() != gen) return@runApiBoolean
            stopEventStream()
            _state.update { cur -> if (cur.branchId == branchId) cur.copy(runPhase = RunPhase.CANCELLED, isStreaming = false, errorMessage = null) else cur }
        }
    }

    suspend fun continueRun(
        agent: AgentSelectionPayload? = null, mount: String? = null, switchChannel: Boolean = false,
        channel: String? = null, idempotencyKey: String = "run_${UUID.randomUUID()}",
        shouldDispatch: () -> Boolean = { true }, expectedBranch: BranchTargetPin? = null,
        authSnapshot: AuthSnapshot? = null,
    ): AdmittedRunResult? = _state.value.branchId?.let { bid ->
        val gen = branchGeneration.get()
        if (!shouldDispatch() || (expectedBranch != null && (bid != expectedBranch.branchKey || gen != expectedBranch.generation))) return@let null
        branchOps.executeAdmission(gen) {
            chatClient.continueRun(bid, idempotencyKey, agent, mount, switchChannel, channel, authSnapshot)
        }
    }

    suspend fun regenerate(
        atNo: Long? = null, agent: AgentSelectionPayload? = null, mount: String? = null,
        idempotencyKey: String = "run_${UUID.randomUUID()}", shouldDispatch: () -> Boolean = { true },
        expectedBranch: BranchTargetPin? = null, authSnapshot: AuthSnapshot? = null,
    ): String? = _state.value.branchId?.let { bid ->
        val gen = branchGeneration.get()
        if (!shouldDispatch() || (expectedBranch != null && (bid != expectedBranch.branchKey || gen != expectedBranch.generation))) return@let null
        branchOps.executeAdmission(gen, isForkTakeover = true) {
            chatClient.regenerate(bid, idempotencyKey, _state.value.treeId, atNo, agent, mount, authSnapshot)
        }?.branchId?.takeIf { it.isNotBlank() }
    }

    suspend fun forkAndSend(
        content: String, parts: List<MessagePart> = emptyList(), fromNodeId: String? = null,
        fromNo: Long? = null, fromRoot: Boolean = false, agent: AgentSelectionPayload? = null,
        mount: String? = null, idempotencyKey: String = "run_${UUID.randomUUID()}",
        shouldDispatch: () -> Boolean = { true }, expectedBranch: BranchTargetPin? = null,
        authSnapshot: AuthSnapshot? = null,
    ): AdmittedRunResult? = (forkAndSendWithOutcome(
        content, parts, fromNodeId, fromNo, fromRoot, agent, mount, idempotencyKey, shouldDispatch, expectedBranch, authSnapshot,
    ) as? RunAdmissionOutcome.Accepted)?.result

    internal suspend fun forkAndSendWithOutcome(
        content: String, parts: List<MessagePart> = emptyList(), fromNodeId: String? = null,
        fromNo: Long? = null, fromRoot: Boolean = false, agent: AgentSelectionPayload? = null,
        mount: String? = null, idempotencyKey: String = "run_${UUID.randomUUID()}",
        shouldDispatch: () -> Boolean = { true }, expectedBranch: BranchTargetPin? = null,
        authSnapshot: AuthSnapshot? = null,
    ): RunAdmissionOutcome {
        val tid = _state.value.treeId ?: return RunAdmissionOutcome.Aborted
        val branchKey = _state.value.branchId ?: NEW_CONVERSATION_DRAFT_KEY
        val gen = branchGeneration.get()
        if (!shouldDispatch() || (expectedBranch != null && !isBranchTargetCurrent(expectedBranch))) return RunAdmissionOutcome.Aborted
        val attemptId = acquireSendAttempt(branchKey, queue = false, idempotencyKey = idempotencyKey, isFork = true) ?: return RunAdmissionOutcome.Duplicate
        return try {
            if (!shouldDispatch() || (expectedBranch != null && !isBranchTargetCurrent(expectedBranch))) return RunAdmissionOutcome.Aborted
            branchOps.executeAdmissionOutcome(gen, isForkTakeover = true) {
                if (!shouldDispatch() || (expectedBranch != null && !isBranchTargetCurrent(expectedBranch))) throw SendAbortedException()
                chatClient.forkAndSend(tid, SendTurnRequest(idempotencyKey, content, parts, localClientId, agent, mount), fromNodeId, fromNo, fromRoot, authSnapshot)
            }
        } catch (aborted: SendAbortedException) { RunAdmissionOutcome.Aborted } finally { releaseSendAttempt(attemptId) }
    }

    suspend fun compactBranch(
        agent: AgentSelectionPayload? = null, idempotencyKey: String = "run_${UUID.randomUUID()}",
        authSnapshot: AuthSnapshot? = null,
    ): AdmittedRunResult? = _state.value.branchId?.let { bid ->
        branchOps.executeAdmission(branchGeneration.get()) { chatClient.compactBranch(bid, idempotencyKey, agent, authSnapshot) }
    }

    fun updateBranchAgentSelection(selection: BranchAgentSelection) =
        branchOps.enqueueBranchSelectionUpdate(selection, scopeOwner)

    fun cacheQueuedFileAttachments(
        idempotencyKey: String, itemId: String? = null, fileAttachments: List<DraftAttachment>, branchId: String? = null,
    ) = inboxReconciler.cacheFiles(idempotencyKey, itemId, fileAttachments, branchId)
    fun clearQueuedFileAttachments(idempotencyKey: String, itemId: String? = null) = inboxReconciler.clearFiles(idempotencyKey, itemId)
    internal fun markQueuedFileAttachmentsUncertain(idempotencyKey: String) = inboxReconciler.markUncertain(idempotencyKey)
    fun cachedQueuedFileAttachments(itemId: String?, submissionKey: String?): List<DraftAttachment> = inboxReconciler.cachedFiles(itemId, submissionKey)
    fun isQueuedTurnRecalled(itemId: String?, submissionKey: String? = null): Boolean = inboxReconciler.isTurnRecalled(itemId, submissionKey)
    fun reconcileQueuedTurn(turn: QueuedTurn): QueuedTurn? = inboxReconciler.reconcileTurn(turn)
    internal fun reconcileQueuedTurns(turns: List<QueuedTurn>): List<QueuedTurn> = inboxReconciler.reconcile(turns)

    suspend fun refreshQueuedTurns(): Boolean = branchOps.refreshQueuedTurns()

    suspend fun updateQueuedTurnDelivery(itemId: String, mode: QueuedDeliveryMode): Boolean =
        branchOps.updateQueuedTurnDelivery(itemId, mode)

    suspend fun withdrawQueuedTurn(itemId: String, submissionKey: String? = null): Boolean =
        branchOps.withdrawQueuedTurn(itemId, submissionKey)

    suspend fun answerQuestion(questionId: String, selectedLabels: List<String> = emptyList(), customAnswer: String? = null): Boolean =
        branchOps.runApiBoolean("Failed answering question $questionId") {
            chatClient.answerQuestion(questionId, selectedLabels, customAnswer)
            streaming.cancelPresenceHeartbeat(questionId)
            _state.update { ChatSessionReducers.markQuestionAnswered(it, questionId) }
        }

    suspend fun respondToGateApproval(gateId: String, approve: Boolean, scope: String? = null): Boolean =
        branchOps.runApiBoolean("Failed responding to gate approval $gateId") {
            chatClient.respondToGateApproval(gateId, approve, scope)
            streaming.cancelPresenceHeartbeat(gateId)
            _state.update { ChatSessionReducers.markGateResponded(it, gateId, approve) }
        }

    fun setQuestionEngaged(questionId: String, engaged: Boolean) = streaming.setQuestionEngaged(questionId, engaged)
    fun showNotice(message: String?) = _state.update { it.copy(noticeBanner = message?.takeIf { m -> m.isNotBlank() }) }

    private fun tearDownSession(nextScope: ServerIdentityScope? = null) {
        accountScopeEpoch.incrementAndGet()
        branchGeneration.incrementAndGet(); openBranchJob.getAndSet(null)?.cancel()
        streaming.reset(); activeExecId = null; inboxReconciler.activateScope(nextScope); selectionSync.clearAll()
        sendTracker.clear(); _sendInFlight.value = false; _isForkSubmitting.value = false; _forkSubmittingBranchKeys.value = emptySet()
    }

    fun resetForScope(scope: ServerIdentityScope?) { tearDownSession(scope); scopeOwner.reset(); _state.value = ChatSessionUiState() }
    fun close() { tearDownSession(null); scopeOwner.close() }
}
