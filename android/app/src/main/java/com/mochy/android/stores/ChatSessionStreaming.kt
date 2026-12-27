package com.mochy.android.stores

import android.util.Log
import com.mochy.android.domain.chat.AGUIEvent
import com.mochy.android.domain.chat.AGUIStreamReducer
import com.mochy.android.domain.chat.AGUIStreamState
import com.mochy.android.domain.chat.GateApproval
import com.mochy.android.domain.chat.PendingQuestion
import com.mochy.android.domain.chat.QueuedTurn
import com.mochy.android.domain.chat.RunPhase
import com.mochy.android.stores.state.ChatSessionReducers
import com.mochy.android.stores.state.ChatSessionUiState
import com.mochy.android.transport.api.ChatBranchClient
import com.mochy.android.transport.http.ApiError
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicLong
import java.util.concurrent.atomic.AtomicReference
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.isActive

/**
 * Owns AG-UI SSE stream lifecycle, generation fencing, bounded exponential-backoff reconnection,
 * and concurrent-safe 10s question/gate presence heartbeats for [ChatSessionStore].
 */
internal class ChatSessionStreaming(
    private val chatClient: ChatBranchClient,
    private val scopeOwner: ScopedCoroutineOwner,
    private val state: MutableStateFlow<ChatSessionUiState>,
    private val localClientId: String,
    private val clockMs: () -> Long,
    private val isBranchCurrent: (branchId: String, branchGen: Long) -> Boolean,
    private val onResyncRequested: suspend (branchId: String, branchGen: Long) -> Unit,
    private val reconcileQueuedTurns: (List<QueuedTurn>) -> List<QueuedTurn> = { it },
    private val onVisibleMessagesAppended: ((branchId: String, messageIds: List<String>) -> Unit)? = null,
    private val isShareSelectionActive: ((branchId: String) -> Boolean)? = null,
) {
    private val streamGeneration = AtomicLong(0L)
    private val streamJob = AtomicReference<Job?>(null)
    private val heartbeatJobs = ConcurrentHashMap<String, Job>()
    private val engagedQuestionIds = ConcurrentHashMap.newKeySet<String>()

    val isStreamActive: Boolean
        get() = streamJob.get()?.isActive == true

    fun startEventStream(
        branchId: String,
        branchGen: Long,
        runId: String? = null,
        fromRound: Boolean = false,
    ): Job {
        val streamGen = streamGeneration.incrementAndGet()
        streamJob.getAndSet(null)?.cancel()
        val launched = scopeOwner.launch {
            runReconnectLoop(branchId, branchGen, streamGen, runId, fromRound)
        }
        streamJob.set(launched)
        return launched
    }

    fun stopEventStream(updateUi: Boolean = true) {
        streamGeneration.incrementAndGet()
        streamJob.getAndSet(null)?.cancel()
        if (updateUi) {
            state.update { it.copy(isStreaming = false) }
        }
    }

    fun syncPresenceHeartbeats(questions: List<PendingQuestion>, gates: List<GateApproval>) {
        val activeIds = LinkedHashSet<String>()
        questions.filter { it.isPending }.forEach { activeIds.add(it.questionId) }
        gates.filter { it.isPending }.forEach { activeIds.add(it.gateId) }
        val staleIds = heartbeatJobs.keys.filter { it !in activeIds }
        for (staleId in staleIds) {
            heartbeatJobs.remove(staleId)?.cancel()
            engagedQuestionIds.remove(staleId)
        }
        for (id in activeIds) {
            heartbeatJobs.computeIfAbsent(id) {
                scopeOwner.launch {
                    val innerJob = chatClient.startPresenceHeartbeat(
                        questionId = id,
                        clientId = localClientId,
                        engagedProvider = { id in engagedQuestionIds },
                        scope = this,
                        onError = { err -> Log.w(TAG, "Question presence heartbeat failed for $id", err) },
                    )
                    innerJob.join()
                }
            }
        }
    }

    fun cancelPresenceHeartbeat(interactionId: String) {
        engagedQuestionIds.remove(interactionId)
        heartbeatJobs.remove(interactionId)?.cancel()
    }

    fun setQuestionEngaged(questionId: String, engaged: Boolean) {
        if (engaged) engagedQuestionIds.add(questionId) else engagedQuestionIds.remove(questionId)
    }

    fun clearPresenceHeartbeats() {
        val snapshot = heartbeatJobs.values.toList()
        heartbeatJobs.clear()
        snapshot.forEach { it.cancel() }
        engagedQuestionIds.clear()
    }

    fun reset() {
        streamGeneration.incrementAndGet()
        streamJob.getAndSet(null)?.cancel()
        clearPresenceHeartbeats()
    }

    private suspend fun runReconnectLoop(
        branchId: String,
        branchGen: Long,
        streamGen: Long,
        runId: String?,
        fromRound: Boolean,
    ) {
        state.update { cur ->
            if (!isCurrentStream(branchId, branchGen, streamGen)) cur
            else cur.copy(branchId = branchId, isStreaming = true, errorMessage = null)
        }
        var lastEventId = state.value.aguiState.cursor.chunkId.ifEmpty { null }
        var attempt = 0
        while (currentCoroutineContext().isActive && isCurrentStream(branchId, branchGen, streamGen)) {
            var resetRequested = false
            try {
                val cursor = state.value.aguiState.cursor.chunkId.ifEmpty { lastEventId }
                chatClient.streamBranchEvents(
                    branchId = branchId,
                    runId = runId,
                    cursor = cursor,
                    fromRound = fromRound,
                    lastEventId = lastEventId,
                ).collect { frame ->
                    if (!isCurrentStream(branchId, branchGen, streamGen)) return@collect
                    frame.eventId?.takeIf { it.isNotBlank() }?.let { lastEventId = it }
                    val folded = foldFrameAtomically(branchId, branchGen, streamGen, frame.event, frame.eventId)
                        ?: return@collect
                    if (!folded.streamResetRequested && isBusinessProgressEvent(frame.event)) {
                        attempt = 0
                    }
                    syncPresenceHeartbeats(folded.pendingQuestions, folded.pendingGates)
                    if (folded.needsResync) onResyncRequested(branchId, branchGen)
                    if (folded.streamResetRequested) {
                        resetRequested = true
                        prepareStateForReconnect(branchId, branchGen, streamGen)
                    }
                }
                if (!isCurrentStream(branchId, branchGen, streamGen)) return
                val phase = state.value.runPhase
                if (resetRequested) {
                    attempt++
                    if (attempt > MAX_RECONNECT_ATTEMPTS) {
                        state.update { cur ->
                            if (isCurrentStream(branchId, branchGen, streamGen)) cur.copy(isStreaming = false) else cur
                        }
                        return
                    }
                    delay(backoffDelayMs(attempt))
                    continue
                }
                if (phase == RunPhase.WAITING_QUESTION) {
                    state.update { cur ->
                        if (isCurrentStream(branchId, branchGen, streamGen)) cur.copy(isStreaming = true) else cur
                    }
                    return
                }
                if (!phase.isActive) {
                    state.update { cur ->
                        if (isCurrentStream(branchId, branchGen, streamGen)) cur.copy(isStreaming = false) else cur
                    }
                    return
                }
                attempt++
                if (attempt > MAX_RECONNECT_ATTEMPTS) {
                    state.update { cur ->
                        if (isCurrentStream(branchId, branchGen, streamGen)) cur.copy(isStreaming = false) else cur
                    }
                    return
                }
                prepareStateForReconnect(branchId, branchGen, streamGen)
                delay(backoffDelayMs(attempt))
            } catch (e: CancellationException) {
                throw e
            } catch (e: ApiError.Http) {
                if (e.statusCode == 401 || e.statusCode == 403) {
                    Log.w(TAG, "AG-UI stream unauthorized (${e.statusCode}) on branch $branchId; stopping reconnect", e)
                    state.update { cur ->
                        if (isCurrentStream(branchId, branchGen, streamGen)) {
                            cur.copy(isStreaming = false, errorMessage = e.message)
                        } else {
                            cur
                        }
                    }
                    return
                }
                if (!handleTransientError(branchId, branchGen, streamGen, ++attempt, e)) return
            } catch (e: ApiError) {
                if (!handleTransientError(branchId, branchGen, streamGen, ++attempt, e)) return
            }
        }
    }

    private suspend fun handleTransientError(
        branchId: String,
        branchGen: Long,
        streamGen: Long,
        attempt: Int,
        error: ApiError,
    ): Boolean {
        if (!isCurrentStream(branchId, branchGen, streamGen)) return false
        if (attempt > MAX_RECONNECT_ATTEMPTS) {
            Log.w(TAG, "AG-UI stream exhausted reconnect attempts on branch $branchId", error)
            state.update { cur ->
                if (isCurrentStream(branchId, branchGen, streamGen)) {
                    cur.copy(isStreaming = false, errorMessage = error.message)
                } else {
                    cur
                }
            }
            return false
        }
        val waitMs = backoffDelayMs(attempt)
        Log.w(TAG, "AG-UI stream transient error on branch $branchId; reconnecting in ${waitMs}ms (attempt $attempt)", error)
        prepareStateForReconnect(branchId, branchGen, streamGen)
        delay(waitMs)
        return true
    }

    private fun foldFrameAtomically(
        branchId: String,
        branchGen: Long,
        streamGen: Long,
        event: com.mochy.android.domain.chat.AGUIEvent,
        eventId: String?,
    ): AGUIStreamState? {
        var folded: AGUIStreamState? = null
        var newlyArrivedVisibleIds: List<String> = emptyList()
        val trackVisibleAppends = onVisibleMessagesAppended != null &&
            (isShareSelectionActive == null || isShareSelectionActive.invoke(branchId))
        state.update { cur ->
            if (!isCurrentStream(branchId, branchGen, streamGen) || cur.branchId != branchId) {
                folded = null
                newlyArrivedVisibleIds = emptyList()
                return@update cur
            }
            val prevIds = if (trackVisibleAppends) cur.messages.mapTo(HashSet()) { it.id } else null
            val nextAgui = AGUIStreamReducer.reduce(
                cur.aguiState.copy(branchId = branchId),
                event,
                sseEventId = eventId,
            )
            newlyArrivedVisibleIds = if (prevIds != null) {
                nextAgui.messages.filter { !it.hidden && it.id !in prevIds }.map { it.id }
            } else {
                emptyList()
            }
            val updated = ChatSessionReducers.applyFoldedAguiState(cur, nextAgui, clockMs(), reconcileQueuedTurns)
            folded = updated.aguiState
            updated
        }
        if (newlyArrivedVisibleIds.isNotEmpty()) {
            onVisibleMessagesAppended?.invoke(branchId, newlyArrivedVisibleIds)
        }
        return folded
    }

    private fun prepareStateForReconnect(branchId: String, branchGen: Long, streamGen: Long) {
        state.update { cur ->
            if (!isCurrentStream(branchId, branchGen, streamGen) || cur.branchId != branchId) {
                cur
            } else {
                cur.copy(aguiState = AGUIStreamReducer.prepareForReconnect(cur.aguiState))
            }
        }
    }

    private fun isCurrentStream(branchId: String, branchGen: Long, streamGen: Long): Boolean =
        streamGeneration.get() == streamGen &&
            isBranchCurrent(branchId, branchGen)

    private fun backoffDelayMs(attempt: Int): Long {
        val shift = (attempt - 1).coerceIn(0, 10)
        return (INITIAL_RECONNECT_DELAY_MS * (1L shl shift)).coerceAtMost(MAX_RECONNECT_DELAY_MS)
    }

    internal fun isBusinessProgressEvent(event: AGUIEvent): Boolean = when (event) {
        is AGUIEvent.TextMessageContent -> event.delta.isNotEmpty()
        is AGUIEvent.ReasoningContent -> event.delta.isNotEmpty()
        is AGUIEvent.ToolCallStart -> true
        is AGUIEvent.ToolCallArgs -> event.delta.isNotEmpty()
        is AGUIEvent.ToolCallResult -> true
        is AGUIEvent.MessagesSnapshot -> event.messages.isNotEmpty()
        else -> false
    }

    companion object {
        private const val TAG = "ChatSessionStreaming"
        const val INITIAL_RECONNECT_DELAY_MS: Long = 500L
        const val MAX_RECONNECT_DELAY_MS: Long = 30_000L
        const val MAX_RECONNECT_ATTEMPTS: Int = 8
    }
}
