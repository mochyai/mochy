package com.mochy.android.stores

import android.util.Log
import com.mochy.android.domain.chat.AGUIStreamState
import com.mochy.android.domain.chat.AdmittedRunResult
import com.mochy.android.domain.chat.AgentSelectionPayload
import com.mochy.android.domain.chat.QueuedDeliveryMode
import com.mochy.android.domain.chat.QueuedTurn
import com.mochy.android.domain.session.BranchAgentSelection
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.stores.chat.ChatInboxReconciler
import com.mochy.android.stores.state.BranchSelectionSyncCoordinator
import com.mochy.android.stores.state.ChatSessionUiState
import com.mochy.android.transport.api.ChatBranchClient
import com.mochy.android.transport.http.ApiError
import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.update

/**
 * Distinct outcome of a run admission request so callers never clear drafts on stale or failed runs.
 */
sealed interface RunAdmissionOutcome {
    data class Accepted(val result: AdmittedRunResult) : RunAdmissionOutcome
    data class Stale(val result: AdmittedRunResult, val admitted: Boolean = true) : RunAdmissionOutcome
    data object Duplicate : RunAdmissionOutcome
    data object Aborted : RunAdmissionOutcome
    data class Failed(val definitiveRejection: Boolean = false) : RunAdmissionOutcome
}

internal fun isDefinitiveClientRejection(error: ApiError): Boolean =
    error is ApiError.Http && error.statusCode in 400..499 && error.statusCode != 408 && error.statusCode != 429

/**
 * Coordinates branch history loading, parallel supplemental state hydration, inbox mutations,
 * sequence-gap resync, and admission/error handling for [ChatSessionStore].
 */
internal class ChatSessionBranchOps(
    private val chatClient: ChatBranchClient,
    private val state: MutableStateFlow<ChatSessionUiState>,
    private val branchGeneration: AtomicLong,
    private val accountScopeEpoch: AtomicLong,
    private val inboxStateLock: Any,
    private val inboxReconciler: ChatInboxReconciler,
    private val onActiveExecId: (String?) -> Unit,
    private val onSyncHeartbeats: () -> Unit,
    private val onStartStream: (branchId: String, branchGen: Long, runId: String?) -> Unit,
    private val onResetStreamForFork: () -> Unit = {},
    private val isStreamActive: () -> Boolean,
    private val selectionSync: BranchSelectionSyncCoordinator = BranchSelectionSyncCoordinator(),
) {
    private data class DeliveryOverride(val branchId: String, val mode: QueuedDeliveryMode, val afterSeq: Long)
    private val inboxRefreshSeqLock = Any()
    private val nextInboxRefreshSeq = HashMap<String, Long>()
    private val appliedInboxRefreshSeq = HashMap<String, Long>()
    private val deliveryOverrides = HashMap<String, DeliveryOverride>()
    private var inboxSeqEpoch: Long = -1L

    private fun resetInboxSeqIfEpochChanged(scopeEpoch: Long) {
        if (inboxSeqEpoch != scopeEpoch) {
            nextInboxRefreshSeq.clear(); appliedInboxRefreshSeq.clear(); deliveryOverrides.clear(); inboxSeqEpoch = scopeEpoch
        }
    }

    private fun issueInboxRefreshSeq(branchId: String, scopeEpoch: Long): Long = synchronized(inboxRefreshSeqLock) {
        resetInboxSeqIfEpochChanged(scopeEpoch)
        ((nextInboxRefreshSeq[branchId] ?: 0L) + 1L).also { nextInboxRefreshSeq[branchId] = it }
    }

    private fun tryAdvanceInboxRefreshSeq(branchId: String, scopeEpoch: Long, seq: Long): Boolean = synchronized(inboxRefreshSeqLock) {
        if (inboxSeqEpoch != scopeEpoch || seq <= (appliedInboxRefreshSeq[branchId] ?: 0L)) return@synchronized false
        appliedInboxRefreshSeq[branchId] = seq; true
    }

    private fun recordDeliveryOverride(branchId: String, itemId: String, mode: QueuedDeliveryMode, scopeEpoch: Long) =
        synchronized(inboxRefreshSeqLock) {
            resetInboxSeqIfEpochChanged(scopeEpoch)
            val patchSeq = (nextInboxRefreshSeq[branchId] ?: 0L) + 1L
            nextInboxRefreshSeq[branchId] = patchSeq
            deliveryOverrides[itemId] = DeliveryOverride(branchId, mode, patchSeq)
        }

    private fun applyDeliveryOverrides(branchId: String, scopeEpoch: Long, fetchSeq: Long, turns: List<QueuedTurn>): List<QueuedTurn> =
        synchronized(inboxRefreshSeqLock) {
            if (inboxSeqEpoch != scopeEpoch || deliveryOverrides.isEmpty()) return@synchronized turns
            val presentIds = turns.mapTo(HashSet()) { it.id }
            deliveryOverrides.entries.removeAll { (id, ov) -> ov.branchId == branchId && fetchSeq > ov.afterSeq && id !in presentIds }
            turns.map { turn ->
                val ov = deliveryOverrides[turn.id]
                when {
                    ov == null || ov.branchId != branchId -> turn
                    fetchSeq < ov.afterSeq -> turn.copy(mode = ov.mode)
                    else -> { deliveryOverrides.remove(turn.id); turn }
                }
            }
        }

    suspend fun loadBranchSnapshot(branchId: String, branchGen: Long, isKnownRunning: Boolean) {
        val window = chatClient.loadMessages(branchId = branchId)
        if (branchGeneration.get() != branchGen) return
        val initialAgui = AGUIStreamState(branchId = window.branchId, messages = window.messages)
        state.update { cur ->
            if (branchGeneration.get() != branchGen) cur
            else cur.copy(
                treeId = window.treeId.ifBlank { cur.treeId }, branchId = window.branchId,
                messages = window.messages, aguiState = initialAgui,
                hasMoreHistory = window.hasMore, isLoadingHistory = false, errorMessage = null,
            )
        }
        loadSupplementalBranchState(window.branchId, branchGen)
        if (branchGeneration.get() != branchGen) return
        val activeRunId = runOptional("active run lookup") { chatClient.findActiveRunId(window.branchId) }
        if (branchGeneration.get() != branchGen) return
        val hasPendingPrompt = state.value.pendingQuestions.any { it.isPending } || state.value.pendingGates.any { it.isPending }
        if (isKnownRunning || activeRunId != null || hasPendingPrompt) {
            onStartStream(window.branchId, branchGen, activeRunId?.takeIf { it.isNotBlank() })
        }
    }

    suspend fun resyncActiveBranchAndReconnect(isScopeCurrent: () -> Boolean) {
        val branchId = state.value.branchId ?: return
        val gen = branchGeneration.get()
        resyncMessagesFromServer(branchId, gen)
        if (!isScopeCurrent() || branchGeneration.get() != gen) return
        loadSupplementalBranchState(branchId, gen)
        if (!isScopeCurrent() || branchGeneration.get() != gen) return
        val activeRunId = runOptional("active run lookup") { chatClient.findActiveRunId(branchId) }
        if (!isScopeCurrent() || branchGeneration.get() != gen) return
        val snap = state.value
        val hasPendingPrompt = snap.pendingQuestions.any { it.isPending } || snap.pendingGates.any { it.isPending }
        if ((snap.runPhase.isActive || activeRunId != null || hasPendingPrompt) && !isStreamActive()) {
            onStartStream(branchId, gen, activeRunId?.takeIf { it.isNotBlank() })
        }
    }

    suspend fun executeAdmissionOutcome(
        branchGen: Long,
        isForkTakeover: Boolean = false,
        idempotencyKey: String? = null,
        block: suspend () -> AdmittedRunResult,
    ): RunAdmissionOutcome {
        val scopeEpoch = accountScopeEpoch.get()
        return try {
            val admitted = block()
            if (accountScopeEpoch.get() != scopeEpoch || branchGeneration.get() != branchGen) {
                return RunAdmissionOutcome.Stale(admitted)
            }
            val prevBranch = state.value.branchId
            val targetBranch = admitted.branchId.ifBlank { prevBranch.orEmpty() }
            val switchedByFork = isForkTakeover && targetBranch.isNotEmpty() && targetBranch != prevBranch
            val streamGen: Long
            if (switchedByFork) {
                streamGen = branchGen + 1L
                if (!branchGeneration.compareAndSet(branchGen, streamGen)) return RunAdmissionOutcome.Stale(admitted)
                onResetStreamForFork()
            } else {
                streamGen = branchGen
            }
            var committed = false
            state.update { cur ->
                if (accountScopeEpoch.get() != scopeEpoch || branchGeneration.get() != streamGen) {
                    committed = false; cur
                } else {
                    committed = true
                    if (switchedByFork) {
                        ChatSessionUiState(
                            treeId = admitted.treeId.ifBlank { cur.treeId },
                            branchId = targetBranch,
                            aguiState = AGUIStreamState(branchId = targetBranch),
                        )
                    } else {
                        cur.copy(
                            treeId = admitted.treeId.ifBlank { cur.treeId },
                            branchId = admitted.branchId.ifBlank { cur.branchId },
                            errorMessage = null,
                        )
                    }
                }
            }
            if (!committed || accountScopeEpoch.get() != scopeEpoch || branchGeneration.get() != streamGen) {
                return RunAdmissionOutcome.Stale(admitted)
            }
            onActiveExecId(admitted.execId)
            if (admitted.queued) {
                if (!inboxReconciler.isTurnRecalled(admitted.itemId, idempotencyKey)) refreshQueuedTurns()
            } else if (targetBranch.isNotEmpty()) {
                onStartStream(targetBranch, streamGen, admitted.runId)
            }
            RunAdmissionOutcome.Accepted(admitted)
        } catch (e: CancellationException) {
            throw e
        } catch (e: ApiError) {
            Log.w(TAG, "Run admission request failed", e)
            state.update { cur ->
                if (accountScopeEpoch.get() == scopeEpoch && branchGeneration.get() == branchGen) {
                    cur.copy(errorMessage = e.message, isStreaming = false)
                } else cur
            }
            RunAdmissionOutcome.Failed(definitiveRejection = isDefinitiveClientRejection(e))
        }
    }

    suspend fun executeAdmission(
        branchGen: Long, isForkTakeover: Boolean = false, idempotencyKey: String? = null,
        block: suspend () -> AdmittedRunResult,
    ): AdmittedRunResult? = (executeAdmissionOutcome(branchGen, isForkTakeover, idempotencyKey, block) as? RunAdmissionOutcome.Accepted)?.result

    suspend fun runApiBoolean(
        logMsg: String, branchGen: Long? = null, scopeEpoch: Long = accountScopeEpoch.get(), block: suspend () -> Unit,
    ): Boolean = try {
        block()
        accountScopeEpoch.get() == scopeEpoch
    } catch (e: CancellationException) {
        throw e
    } catch (e: ApiError) {
        Log.w(TAG, logMsg, e)
        if (accountScopeEpoch.get() == scopeEpoch && (branchGen == null || branchGeneration.get() == branchGen)) {
            state.update { it.copy(isLoadingHistory = false, errorMessage = e.message) }
        }
        false
    }

    suspend fun loadSupplementalBranchState(branchId: String, branchGen: Long) {
        val scopeEpoch = accountScopeEpoch.get()
        val inboxSeq = issueInboxRefreshSeq(branchId, scopeEpoch)
        val fetchStartCacheSeq = inboxReconciler.currentMutationSeq()
        val (fetchedTurns, interactions, selection) = coroutineScope {
            val turnsDef = async { runOptional("inbox load") { chatClient.listQueuedTurns(branchId) } }
            val interactionsDef = async { runOptional("pending questions load") { chatClient.listPendingInteractions(branchId) } }
            val selectionDef = async { runOptional("agent selection load") { chatClient.getBranchAgentSelection(branchId) } }
            Triple(turnsDef.await(), interactionsDef.await(), selectionDef.await())
        }
        if (accountScopeEpoch.get() != scopeEpoch || branchGeneration.get() != branchGen) return
        synchronized(inboxStateLock) {
            if (accountScopeEpoch.get() != scopeEpoch || branchGeneration.get() != branchGen) return@synchronized
            val applyInbox = fetchedTurns != null && tryAdvanceInboxRefreshSeq(branchId, scopeEpoch, inboxSeq)
            if (applyInbox) inboxReconciler.pruneDeliveredOrMissing(branchId, fetchedTurns!!, fetchStartCacheSeq)
            val reconciledTurns = if (applyInbox) applyDeliveryOverrides(branchId, scopeEpoch, inboxSeq, inboxReconciler.reconcile(fetchedTurns!!)) else null
            state.update { cur ->
                if (cur.branchId != branchId || branchGeneration.get() != branchGen) return@update cur
                val nextTurns = reconciledTurns ?: cur.queuedTurns
                val questions = interactions?.questions ?: cur.pendingQuestions
                val gates = interactions?.gateApprovals ?: cur.pendingGates
                val resolvedSelection = selectionSync.reconcileServerSelection(branchId, selection, cur.activeSelection)
                cur.copy(
                    queuedTurns = nextTurns,
                    pendingQuestions = questions,
                    pendingGates = gates,
                    aguiState = cur.aguiState.copy(inbox = nextTurns, pendingQuestions = questions, pendingGates = gates),
                    activeSelection = resolvedSelection,
                )
            }
        }
        onSyncHeartbeats()
    }

    suspend fun refreshQueuedTurns(): Boolean {
        val branchId = state.value.branchId ?: return false
        val gen = branchGeneration.get()
        val epoch = accountScopeEpoch.get()
        val inboxSeq = issueInboxRefreshSeq(branchId, epoch)
        val fetchStartCacheSeq = inboxReconciler.currentMutationSeq()
        return runApiBoolean("Failed refreshing inbox turns for $branchId", branchGen = gen, scopeEpoch = epoch) {
            val rawTurns = chatClient.listQueuedTurns(branchId)
            if (accountScopeEpoch.get() != epoch || branchGeneration.get() != gen) return@runApiBoolean
            synchronized(inboxStateLock) {
                if (accountScopeEpoch.get() != epoch || branchGeneration.get() != gen) return@synchronized
                if (!tryAdvanceInboxRefreshSeq(branchId, epoch, inboxSeq)) return@synchronized
                inboxReconciler.pruneDeliveredOrMissing(branchId, rawTurns, fetchStartCacheSeq)
                val turns = applyDeliveryOverrides(branchId, epoch, inboxSeq, inboxReconciler.reconcile(rawTurns))
                state.update { cur ->
                    if (cur.branchId != branchId || branchGeneration.get() != gen) cur
                    else cur.copy(queuedTurns = turns, aguiState = cur.aguiState.copy(inbox = turns), errorMessage = null)
                }
            }
        }
    }

    suspend fun updateQueuedTurnDelivery(itemId: String, mode: QueuedDeliveryMode): Boolean {
        val epoch = accountScopeEpoch.get()
        return runApiBoolean("Failed updating queued turn delivery $itemId", scopeEpoch = epoch) {
            val rawUpdated = chatClient.updateQueuedTurnDelivery(itemId, mode)
            if (accountScopeEpoch.get() != epoch) return@runApiBoolean
            synchronized(inboxStateLock) {
                if (accountScopeEpoch.get() != epoch) return@synchronized
                val targetBranchId = rawUpdated.branchId.takeIf { it.isNotBlank() } ?: state.value.branchId
                if (!targetBranchId.isNullOrBlank()) {
                    recordDeliveryOverride(targetBranchId, itemId, rawUpdated.mode, epoch)
                }
                state.update { cur ->
                    val updated = inboxReconciler.reconcileTurn(rawUpdated)
                    val next = (if (updated == null) cur.queuedTurns.filterNot { it.id == itemId } else cur.queuedTurns.map { if (it.id == itemId) updated else it })
                        .filterNot { inboxReconciler.isTurnRecalled(it.id, it.submissionKey) }
                    cur.copy(queuedTurns = next, aguiState = cur.aguiState.copy(inbox = next))
                }
            }
        }
    }

    suspend fun withdrawQueuedTurn(itemId: String, submissionKey: String? = null): Boolean {
        val trimmed = itemId.trim().takeIf { it.isNotEmpty() } ?: return false
        val epoch = accountScopeEpoch.get()
        if (inboxReconciler.isRecalled(trimmed)) return false
        var newlyRecalled = false
        val ok = runApiBoolean("Failed withdrawing queued turn $trimmed", scopeEpoch = epoch) {
            chatClient.withdrawQueuedTurn(trimmed)
            if (accountScopeEpoch.get() != epoch) return@runApiBoolean
            synchronized(inboxStateLock) {
                if (accountScopeEpoch.get() != epoch) return@synchronized
                newlyRecalled = inboxReconciler.markRecalled(trimmed, submissionKey)
                state.update { cur ->
                    val next = cur.queuedTurns.filterNot { inboxReconciler.isTurnRecalled(it.id, it.submissionKey) }
                    cur.copy(queuedTurns = next, aguiState = cur.aguiState.copy(inbox = next))
                }
            }
        }
        return ok && newlyRecalled
    }

    fun enqueueBranchSelectionUpdate(selection: BranchAgentSelection, scopeOwner: ScopedCoroutineOwner) {
        val fallbackVersion = state.value.activeSelection?.version ?: selection.version
        val branchId = state.value.branchId ?: run {
            state.update { it.copy(activeSelection = selection.copy(version = fallbackVersion, hasUnsavedOverrides = true)) }
            return
        }
        val enqueued = selectionSync.enqueueLocalUpdate(branchId, selection, fallbackVersion)
        state.update { cur ->
            if (cur.branchId == branchId) cur.copy(activeSelection = selectionSync.currentDirtyOrFallback(branchId, enqueued.optimistic)) else cur
        }
        enqueued.workerId?.let { launchSelectionWorker(branchId, it, scopeOwner) }
    }

    private fun launchSelectionWorker(branchId: String, workerId: Long, scopeOwner: ScopedCoroutineOwner) {
        val job = scopeOwner.launchGuarded { isCurrent ->
            var handledRevision = 0L
            try {
                while (isCurrent()) {
                    val pending = selectionSync.nextPendingPut(branchId, workerId) ?: break
                    handledRevision = pending.revision
                    val presetId = pending.selection.agentId?.takeIf { it.isNotBlank() }
                    val allowOverrides = pending.selection.mode == WorkMode.AGENT && presetId != null
                    val payload = AgentSelectionPayload(
                        presetId = presetId,
                        model = pending.selection.modelId.takeIf { it.isNotBlank() },
                        thinking = pending.selection.thinkingTier.takeIf { it.isNotBlank() },
                        tools = if (allowOverrides) pending.selection.tools else null,
                        skills = if (allowOverrides) pending.selection.skills else null,
                        chat = pending.selection.mode == WorkMode.CHAT,
                    )
                    val saved = runOptional("agent selection update") {
                        chatClient.putBranchAgentSelection(branchId, payload, expectedVersion = pending.expectedVersion)
                    }
                    if (!isCurrent()) break
                    if (saved != null) {
                        val hasMore = selectionSync.onPutSucceeded(branchId, workerId, pending.revision, saved)
                        state.update { cur ->
                            if (cur.branchId == branchId) cur.copy(activeSelection = selectionSync.reconcileServerSelection(branchId, saved, cur.activeSelection)) else cur
                        }
                        if (!hasMore) break
                    } else if (!selectionSync.onPutFailed(branchId, workerId, pending.revision)) break
                }
            } finally {
                if (selectionSync.onWorkerExited(branchId, workerId) && isCurrent()) {
                    selectionSync.claimWorkerIfNewerDirty(branchId, handledRevision)?.let { launchSelectionWorker(branchId, it, scopeOwner) }
                }
            }
        }
        job.invokeOnCompletion { selectionSync.onWorkerExited(branchId, workerId) }
    }

    suspend fun resyncMessagesFromServer(branchId: String, branchGen: Long) {
        if (branchGeneration.get() != branchGen || state.value.branchId != branchId) return
        val window = runOptional("sequence gap resync") { chatClient.loadMessages(branchId) } ?: return
        state.update { cur ->
            if (cur.branchId != branchId || branchGeneration.get() != branchGen) cur
            else cur.copy(
                messages = window.messages, hasMoreHistory = window.hasMore,
                aguiState = cur.aguiState.copy(messages = window.messages, needsResync = false),
            )
        }
    }

    suspend fun <T> runOptional(label: String, block: suspend () -> T): T? = try {
        block()
    } catch (e: CancellationException) {
        throw e
    } catch (e: ApiError) {
        Log.w(TAG, "Optional $label skipped", e); null
    }

    private companion object {
        const val TAG = "ChatSessionBranchOps"
    }
}
