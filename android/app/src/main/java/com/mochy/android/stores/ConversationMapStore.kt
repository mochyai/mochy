package com.mochy.android.stores

import android.util.Log
import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.chat.BranchSummary
import com.mochy.android.domain.chat.ConversationMapConstants
import com.mochy.android.domain.chat.ConversationMapLayout
import com.mochy.android.domain.chat.ConversationMapLayoutEngine
import com.mochy.android.domain.chat.ConversationTreeNode
import com.mochy.android.domain.chat.LiveRunNodeStatus
import com.mochy.android.domain.chat.ObservedRunHoldTracker
import com.mochy.android.transport.api.ConversationTreeClient
import com.mochy.android.transport.http.ApiError
import java.util.concurrent.atomic.AtomicLong
import java.util.concurrent.atomic.AtomicReference
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update

data class ConversationMapCameraSnapshot(
    val treeId: String?,
    val cameraX: Float,
    val cameraY: Float,
    val zoom: Float,
)

data class ConversationMapUiState(
    val isOpen: Boolean = false,
    val treeId: String? = null,
    val nodes: List<ConversationTreeNode> = emptyList(),
    val branches: List<BranchSummary> = emptyList(),
    val activeBranchId: String? = null,
    val layout: ConversationMapLayout? = null,
    val focusedNodeId: String? = null,
    val isLoading: Boolean = false,
    val errorMessage: String? = null,
)

/**
 * Owns 2D conversation tree map topology, pure layout calculation via [ConversationMapLayoutEngine],
 * node focus/preview paths, store-scoped open/load continuity across layout transitions, and the
 * `3000ms` observed-running placeholder hold tracker.
 */
class ConversationMapStore(
    private val treeClient: ConversationTreeClient,
    dispatcher: CoroutineDispatcher = Dispatchers.Default,
    private val clockMs: () -> Long = System::currentTimeMillis,
) {
    private val scopeOwner = ScopedCoroutineOwner(dispatcher)
    private val loadGeneration = AtomicLong(0L)
    private val loadJob = AtomicReference<Job?>(null)
    private val holdExpiryJob = AtomicReference<Job?>(null)
    @Volatile
    private var holdTracker: ObservedRunHoldTracker = ObservedRunHoldTracker()
    @Volatile
    private var rawNodes: List<ConversationTreeNode> = emptyList()
    @Volatile
    private var coalesceStacks: Boolean = false
    @Volatile
    private var cameraSnapshot: ConversationMapCameraSnapshot? = null

    private val _state = MutableStateFlow(ConversationMapUiState())
    val state: StateFlow<ConversationMapUiState> = _state.asStateFlow()

    fun cameraSnapshotFor(treeId: String?): ConversationMapCameraSnapshot? {
        val snap = cameraSnapshot ?: return null
        return if (treeId == null || snap.treeId == treeId) snap else null
    }

    fun updateCameraSnapshot(treeId: String?, cameraX: Float, cameraY: Float, zoom: Float) {
        if (!cameraX.isFinite() || !cameraY.isFinite() || !zoom.isFinite()) return
        cameraSnapshot = ConversationMapCameraSnapshot(
            treeId = treeId,
            cameraX = cameraX,
            cameraY = cameraY,
            zoom = zoom,
        )
    }

    /**
     * Opens the conversation map and loads the tree on the store's own coroutine scope so folding
     * or resizing across breakpoints never cancels an in-flight load or leaves `isLoading` stuck.
     */
    fun openMap(
        treeOrBranchId: String,
        preferredActiveBranchId: String? = null,
        coalesceToolStacks: Boolean = false,
    ): Job = startMapLoad(treeOrBranchId, preferredActiveBranchId, coalesceToolStacks).first

    suspend fun loadMap(
        treeOrBranchId: String,
        preferredActiveBranchId: String? = null,
        coalesceToolStacks: Boolean = false,
    ): Boolean = startMapLoad(treeOrBranchId, preferredActiveBranchId, coalesceToolStacks).second.await()

    private fun startMapLoad(
        treeOrBranchId: String,
        preferredActiveBranchId: String?,
        coalesceToolStacks: Boolean,
    ): Pair<Job, CompletableDeferred<Boolean>> {
        val myGen = loadGeneration.incrementAndGet()
        loadJob.getAndSet(null)?.cancel()
        val deferred = CompletableDeferred<Boolean>()
        val prev = _state.value
        val sameTree = prev.treeId == treeOrBranchId || prev.activeBranchId == treeOrBranchId
        if (!sameTree) {
            cameraSnapshot = null
            holdTracker = ObservedRunHoldTracker()
            rawNodes = emptyList()
        }
        _state.update { cur ->
            if (sameTree) {
                cur.copy(isOpen = true, isLoading = true, errorMessage = null)
            } else {
                ConversationMapUiState(isOpen = true, isLoading = true, errorMessage = null)
            }
        }
        val job = scopeOwner.launchGuarded { isCurrent ->
            var loaded = false
            try {
                val snapshot = treeClient.fetchConversationTree(
                    treeOrBranchId = treeOrBranchId,
                    preferredActiveBranchId = preferredActiveBranchId,
                )
                if (!isCurrent() || loadGeneration.get() != myGen) return@launchGuarded
                val nowMs = clockMs()
                var nextHoldTracker = holdTracker
                for (node in snapshot.nodes) {
                    val live = node.live ?: continue
                    nextHoldTracker = ConversationMapLayoutEngine.updateObservedRunHold(
                        tracker = nextHoldTracker,
                        runId = live.runId,
                        status = live.status,
                        nowEpochMs = nowMs,
                    )
                }
                val visibleNodes = filterAndCoalesceNodes(snapshot.nodes, nextHoldTracker, coalesceToolStacks, nowMs)
                val activeNodeId = resolveActiveNodeId(visibleNodes, snapshot.activeBranchId)
                val initialFocused = _state.value.focusedNodeId?.takeIf { id -> visibleNodes.any { it.id == id } }
                val computed = ConversationMapLayoutEngine.layout(
                    nodes = visibleNodes,
                    activeId = activeNodeId,
                    previewTargetId = initialFocused,
                )
                var committed = false
                _state.update { cur ->
                    if (!isCurrent() || loadGeneration.get() != myGen || !cur.isOpen) {
                        cur
                    } else {
                        committed = true
                        coalesceStacks = coalesceToolStacks
                        rawNodes = snapshot.nodes
                        holdTracker = nextHoldTracker
                        ConversationMapUiState(
                            isOpen = true,
                            treeId = snapshot.treeId,
                            nodes = visibleNodes,
                            branches = snapshot.branches,
                            activeBranchId = snapshot.activeBranchId,
                            layout = computed,
                            focusedNodeId = cur.focusedNodeId?.takeIf { id -> visibleNodes.any { it.id == id } },
                            isLoading = false,
                            errorMessage = null,
                        )
                    }
                }
                if (committed) {
                    scheduleNextHoldExpiry(nowMs)
                    loaded = true
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: ApiError) {
                Log.w(TAG, "Failed loading conversation map for $treeOrBranchId", e)
                if (isCurrent() && loadGeneration.get() == myGen) {
                    _state.update { cur ->
                        if (!cur.isOpen) cur else cur.copy(isLoading = false, errorMessage = e.message)
                    }
                }
            } finally {
                if (isCurrent() && loadGeneration.get() == myGen) {
                    _state.update { if (it.isLoading) it.copy(isLoading = false) else it }
                }
                deferred.complete(loaded)
            }
        }
        job.invokeOnCompletion { cause ->
            if (!deferred.isCompleted) {
                if (cause != null && cause !is CancellationException) deferred.completeExceptionally(cause)
                else deferred.complete(false)
            }
        }
        loadJob.set(job)
        return job to deferred
    }

    fun selectNode(nodeId: String?) {
        val current = _state.value
        val validTarget = nodeId?.takeIf { id -> current.nodes.any { it.id == id } }
        val activeNodeId = resolveActiveNodeId(current.nodes, current.activeBranchId)
        val recomputed = if (current.nodes.isEmpty()) {
            current.layout
        } else {
            ConversationMapLayoutEngine.layout(
                nodes = current.nodes,
                activeId = activeNodeId,
                previewTargetId = validTarget,
            )
        }
        _state.update { it.copy(focusedNodeId = validTarget, layout = recomputed) }
    }

    fun observeLiveRunStatus(runId: String, status: LiveRunNodeStatus) {
        val nowMs = clockMs()
        holdTracker = ConversationMapLayoutEngine.updateObservedRunHold(
            tracker = holdTracker,
            runId = runId,
            status = status,
            nowEpochMs = nowMs,
        )
        rawNodes = rawNodes.map { node ->
            val live = node.live
            if (live != null && live.runId == runId) node.copy(live = live.copy(status = status)) else node
        }
        recomputeLayoutForNow(nowMs)
        scheduleNextHoldExpiry(nowMs)
    }

    suspend fun resolveTargetBranch(branchId: String): String {
        val gen = scopeOwner.currentGeneration
        return try {
            treeClient.resolveTargetBranch(branchId)
        } catch (e: CancellationException) {
            throw e
        } catch (e: ApiError) {
            Log.w(TAG, "Failed resolving target branch leaf for $branchId", e)
            if (scopeOwner.isCurrent(gen)) _state.update { it.copy(errorMessage = e.message) }
            branchId
        }
    }

    fun closeMap() {
        loadGeneration.incrementAndGet()
        loadJob.getAndSet(null)?.cancel()
        holdExpiryJob.getAndSet(null)?.cancel()
        cameraSnapshot = null
        _state.update { cur ->
            cur.copy(
                isOpen = false,
                isLoading = false,
                errorMessage = null,
                focusedNodeId = null,
            )
        }
    }

    /**
     * Releases retained map topology after the close fade-out animation finishes, while guarding
     * against a rapid re-open so a freshly opened map is never cleared.
     */
    fun clearAfterCloseAnimation() {
        if (_state.value.isOpen) return
        holdTracker = ObservedRunHoldTracker()
        rawNodes = emptyList()
        cameraSnapshot = null
        _state.value = ConversationMapUiState()
    }

    fun resetForScope(scope: ServerIdentityScope?) {
        loadGeneration.incrementAndGet()
        loadJob.getAndSet(null)?.cancel()
        holdExpiryJob.getAndSet(null)?.cancel()
        scopeOwner.reset()
        holdTracker = ObservedRunHoldTracker()
        rawNodes = emptyList()
        cameraSnapshot = null
        _state.value = ConversationMapUiState()
        if (scope == null) return
    }

    fun close() {
        loadGeneration.incrementAndGet()
        loadJob.getAndSet(null)?.cancel()
        holdExpiryJob.getAndSet(null)?.cancel()
        scopeOwner.close()
    }

    private fun filterAndCoalesceNodes(
        nodes: List<ConversationTreeNode> = rawNodes,
        tracker: ObservedRunHoldTracker = holdTracker,
        coalesce: Boolean = coalesceStacks,
        nowMs: Long,
    ): List<ConversationTreeNode> {
        val filtered = nodes.filter { node ->
            val live = node.live ?: return@filter true
            ConversationMapLayoutEngine.isRunPlaceholderVisible(
                tracker = tracker,
                runId = live.runId,
                status = live.status,
                nowEpochMs = nowMs,
            )
        }
        return if (coalesce) {
            ConversationMapLayoutEngine.coalescePureToolStacks(filtered)
        } else {
            filtered
        }
    }

    private fun recomputeLayoutForNow(nowMs: Long) {
        val current = _state.value
        val visible = filterAndCoalesceNodes(nowMs = nowMs)
        val activeNodeId = resolveActiveNodeId(visible, current.activeBranchId)
        val computed = ConversationMapLayoutEngine.layout(
            nodes = visible,
            activeId = activeNodeId,
            previewTargetId = current.focusedNodeId,
        )
        _state.update { it.copy(nodes = visible, layout = computed) }
    }

    private fun scheduleNextHoldExpiry(nowMs: Long) {
        holdExpiryJob.getAndSet(null)?.cancel()
        val nextExpiry = holdTracker.holdUntilEpochMs.values.filter { it > nowMs }.minOrNull() ?: return
        val waitMs = (nextExpiry - nowMs).coerceAtLeast(1L).coerceAtMost(ConversationMapConstants.OBSERVED_RUNNING_HOLD_MS)
        val job = scopeOwner.launchGuarded { isCurrent ->
            delay(waitMs)
            if (!isCurrent()) return@launchGuarded
            val refreshedNow = clockMs()
            recomputeLayoutForNow(refreshedNow)
            scheduleNextHoldExpiry(refreshedNow)
        }
        holdExpiryJob.set(job)
    }

    private fun resolveActiveNodeId(nodes: List<ConversationTreeNode>, activeBranchId: String?): String {
        if (nodes.isEmpty()) return ""
        val byBranch = activeBranchId?.takeIf { it.isNotBlank() }?.let { bid ->
            nodes.lastOrNull { it.branchId == bid }?.id
        }
        return byBranch ?: nodes.last().id
    }

    companion object {
        private const val TAG = "ConversationMapStore"
    }
}
