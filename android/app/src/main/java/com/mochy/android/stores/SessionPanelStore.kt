package com.mochy.android.stores

import android.util.Log
import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.chat.BranchRunActivity
import com.mochy.android.domain.chat.BranchSummary
import com.mochy.android.domain.chat.RunPhase
import com.mochy.android.domain.chat.SubagentOrigin
import com.mochy.android.domain.session.BackgroundTaskRecord
import com.mochy.android.domain.session.MonitorRecord
import com.mochy.android.domain.workspace.RemoteFileEntry
import com.mochy.android.transport.api.BranchWorkspaceFile
import com.mochy.android.transport.api.ConversationTreeClient
import com.mochy.android.transport.api.SessionResourcesClient
import com.mochy.android.transport.api.SessionSubagentRecord
import com.mochy.android.transport.http.ApiError
import java.time.Instant
import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update

data class SessionPanelUiState(
    val isOpen: Boolean = false,
    val boundTreeId: String? = null,
    val boundBranchId: String? = null,
    val branches: List<BranchSummary> = emptyList(),
    val subagents: List<BranchSummary> = emptyList(),
    val backgroundTasks: List<BackgroundTaskRecord> = emptyList(),
    val workspaceFiles: List<RemoteFileEntry> = emptyList(),
    val monitors: List<MonitorRecord> = emptyList(),
    val isLoading: Boolean = false,
    val errorMessage: String? = null,
)

/**
 * Owns on-demand session panel data (tree branches, foreground subagents, background tasks,
 * branch workspace files, and root-tree Monitors). Fetches only while open and cancels in-flight
 * work deterministically on [close] or [resetForScope].
 */
class SessionPanelStore(
    private val resourcesClient: SessionResourcesClient,
    private val treeClient: ConversationTreeClient,
    private val dispatcher: CoroutineDispatcher = Dispatchers.Default,
) {
    private val scopeOwner = ScopedCoroutineOwner(dispatcher)
    private val panelGeneration = AtomicLong(0L)
    private var activeRefreshJob: Job? = null

    private val _state = MutableStateFlow(SessionPanelUiState())
    val state: StateFlow<SessionPanelUiState> = _state.asStateFlow()

    fun openAsync(treeId: String, branchId: String): Job {
        markPanelOpen(treeId, branchId)
        return launchRefreshOnStoreScope(treeId = treeId, branchId = branchId).first
    }

    suspend fun open(treeId: String, branchId: String): Boolean {
        markPanelOpen(treeId, branchId)
        return launchRefreshOnStoreScope(treeId = treeId, branchId = branchId).second.await()
    }

    fun refreshAsync(treeId: String, branchId: String): Job =
        launchRefreshOnStoreScope(treeId = treeId, branchId = branchId).first

    suspend fun refresh(treeId: String, branchId: String): Boolean =
        launchRefreshOnStoreScope(treeId = treeId, branchId = branchId).second.await()

    private fun markPanelOpen(treeId: String, branchId: String) {
        _state.update { cur ->
            val targetChanged = cur.boundTreeId != treeId || cur.boundBranchId != branchId
            if (targetChanged) {
                SessionPanelUiState(isOpen = true, boundTreeId = treeId, boundBranchId = branchId)
            } else {
                cur.copy(isOpen = true, errorMessage = null)
            }
        }
    }

    private fun launchRefreshOnStoreScope(
        treeId: String,
        branchId: String,
    ): Pair<Job, CompletableDeferred<Boolean>> {
        val gen = panelGeneration.incrementAndGet()
        activeRefreshJob?.cancel()
        val deferred = CompletableDeferred<Boolean>()
        _state.update { cur ->
            val targetChanged = cur.boundTreeId != treeId || cur.boundBranchId != branchId
            if (targetChanged) {
                SessionPanelUiState(
                    isOpen = cur.isOpen,
                    boundTreeId = treeId,
                    boundBranchId = branchId,
                    isLoading = true,
                )
            } else {
                cur.copy(isLoading = true, errorMessage = null)
            }
        }
        val launched = scopeOwner.launchGuarded { isCurrent ->
            val ok = try {
                executeRefresh(treeId = treeId, branchId = branchId, gen = gen, isCurrent = isCurrent)
            } catch (e: CancellationException) {
                deferred.complete(false)
                throw e
            } catch (e: ApiError) {
                Log.w(TAG, "Session panel refresh failed", e)
                if (isCurrent() && panelGeneration.get() == gen) {
                    _state.update { it.copy(isLoading = false, errorMessage = e.message) }
                }
                false
            }
            deferred.complete(ok)
        }
        launched.invokeOnCompletion { cause ->
            if (!deferred.isCompleted) {
                if (cause != null && cause !is CancellationException) deferred.completeExceptionally(cause)
                else deferred.complete(false)
            }
        }
        activeRefreshJob = launched
        return launched to deferred
    }

    private suspend fun executeRefresh(
        treeId: String,
        branchId: String,
        gen: Long,
        isCurrent: () -> Boolean,
    ): Boolean = coroutineScope {
        val treeDeferred = async {
            try {
                treeClient.fetchConversationTree(treeId, preferredActiveBranchId = branchId)
            } catch (e: CancellationException) {
                throw e
            } catch (e: ApiError) {
                Log.w(TAG, "Failed fetching tree branches for session panel", e)
                null
            }
        }
        val tasksDeferred = async {
            try {
                resourcesClient.fetchTasksAndSubagents(treeId, includeAgents = true)
            } catch (e: CancellationException) {
                throw e
            } catch (e: ApiError) {
                Log.w(TAG, "Failed fetching tasks/subagents for session panel", e)
                null
            }
        }
        val filesDeferred = async {
            try {
                resourcesClient.fetchWorkspaceFiles(branchId)
            } catch (e: CancellationException) {
                throw e
            } catch (e: ApiError) {
                Log.w(TAG, "Failed fetching workspace files for session panel", e)
                null
            }
        }
        val monitorsDeferred = async {
            try {
                resourcesClient.fetchMonitors(treeId)
            } catch (e: CancellationException) {
                throw e
            } catch (e: ApiError) {
                Log.w(TAG, "Failed fetching monitors for session panel", e)
                null
            }
        }

        val treeSnapshot = treeDeferred.await()
        val tasksSnapshot = tasksDeferred.await()
        val files = filesDeferred.await()
        val monitors = monitorsDeferred.await()
        if (!isCurrent() || panelGeneration.get() != gen) return@coroutineScope false
        val allFailed = treeSnapshot == null && tasksSnapshot == null && files == null && monitors == null
        val branches = treeSnapshot?.branches ?: _state.value.branches
        val mappedSubagents = tasksSnapshot?.subagents?.map { rec ->
            rec.toBranchSummary(treeId = treeId, existingBranches = branches)
        } ?: _state.value.subagents
        val mappedFiles = files?.map { it.toRemoteFileEntry() } ?: _state.value.workspaceFiles

        _state.update { current ->
            if (!isCurrent() || panelGeneration.get() != gen) return@update current
            current.copy(
                boundTreeId = treeId,
                boundBranchId = branchId,
                branches = branches,
                subagents = mappedSubagents,
                backgroundTasks = tasksSnapshot?.tasks ?: current.backgroundTasks,
                workspaceFiles = mappedFiles,
                monitors = monitors ?: current.monitors,
                isLoading = false,
                errorMessage = if (allFailed) "会话资源加载失败，请重试" else null,
            )
        }
        !allFailed
    }

    /** Collapses the session panel UI and cancels any in-flight panel refresh. */
    fun dismiss() {
        panelGeneration.incrementAndGet()
        activeRefreshJob?.cancel()
        activeRefreshJob = null
        _state.update { it.copy(isOpen = false, isLoading = false) }
    }

    /**
     * Dismisses the panel, cancels in-flight fetches, and clears all bound branch resources so
     * switching or deleting conversations can never surface the previous branch's tasks or files.
     */
    fun dismissAndClear() {
        panelGeneration.incrementAndGet()
        activeRefreshJob?.cancel()
        activeRefreshJob = null
        _state.value = SessionPanelUiState()
    }

    suspend fun cancelBackgroundTask(treeId: String, taskId: String): Boolean {
        return try {
            resourcesClient.cancelBackgroundTask(treeId, taskId)
            _state.update { current ->
                current.copy(
                    backgroundTasks = current.backgroundTasks.map { task ->
                        if (task.id == taskId) task.copy(cancelRequested = true) else task
                    },
                    errorMessage = null,
                )
            }
            true
        } catch (e: CancellationException) {
            throw e
        } catch (e: ApiError) {
            Log.w(TAG, "Failed cancelling background task $taskId", e)
            _state.update { it.copy(errorMessage = e.message) }
            false
        }
    }

    suspend fun pauseMonitor(treeId: String, monitorId: String): MonitorRecord? =
        mutateMonitor(monitorId) { resourcesClient.pauseMonitor(treeId, monitorId) }

    suspend fun resumeMonitor(treeId: String, monitorId: String): MonitorRecord? =
        mutateMonitor(monitorId) { resourcesClient.resumeMonitor(treeId, monitorId) }

    suspend fun deleteMonitor(treeId: String, monitorId: String): Boolean {
        return try {
            resourcesClient.deleteMonitor(treeId, monitorId)
            _state.update { current ->
                current.copy(
                    monitors = current.monitors.filterNot { it.id == monitorId },
                    errorMessage = null,
                )
            }
            true
        } catch (e: CancellationException) {
            throw e
        } catch (e: ApiError) {
            Log.w(TAG, "Failed deleting monitor $monitorId", e)
            _state.update { it.copy(errorMessage = e.message) }
            false
        }
    }

    fun resetForScope(scope: ServerIdentityScope?) {
        panelGeneration.incrementAndGet()
        activeRefreshJob?.cancel()
        activeRefreshJob = null
        scopeOwner.reset()
        _state.value = SessionPanelUiState()
        if (scope == null) {
            return
        }
    }

    /** Permanently tears down the store's coroutine scope on application shutdown. */
    fun close() {
        panelGeneration.incrementAndGet()
        activeRefreshJob?.cancel()
        activeRefreshJob = null
        scopeOwner.close()
        _state.value = SessionPanelUiState()
    }

    private suspend fun mutateMonitor(
        monitorId: String,
        action: suspend () -> MonitorRecord,
    ): MonitorRecord? {
        return try {
            val updated = action()
            _state.update { current ->
                current.copy(
                    monitors = current.monitors.map { if (it.id == monitorId) updated else it },
                    errorMessage = null,
                )
            }
            updated
        } catch (e: CancellationException) {
            throw e
        } catch (e: ApiError) {
            Log.w(TAG, "Failed updating monitor $monitorId", e)
            _state.update { it.copy(errorMessage = e.message) }
            null
        }
    }

    private fun SessionSubagentRecord.toBranchSummary(
        treeId: String,
        existingBranches: List<BranchSummary>,
    ): BranchSummary {
        val existing = existingBranches.firstOrNull { it.id == branchId }
        val activeRun = activeExecId?.let { execId ->
            BranchRunActivity(runId = execId, phase = RunPhase.STREAMING, startedAtMs = startedAtMs)
        }
        return BranchSummary(
            id = branchId,
            treeId = existing?.treeId ?: treeId,
            title = existing?.title.orEmpty(),
            isPrimary = false,
            updatedAtMs = existing?.updatedAtMs?.takeIf { it > 0L } ?: startedAtMs,
            origin = SubagentOrigin(
                parentTreeId = treeId,
                parentBranchId = parentBranchId,
                spawnedByToolCallId = toolCallId,
            ),
            activeRun = activeRun ?: existing?.activeRun,
            latestRun = existing?.latestRun,
        )
    }

    private fun BranchWorkspaceFile.toRemoteFileEntry(): RemoteFileEntry = RemoteFileEntry(
        name = name,
        path = path.ifBlank { ref ?: id },
        isDir = false,
        sizeBytes = sizeBytes,
        modTime = if (createdAtMs > 0L) Instant.ofEpochMilli(createdAtMs).toString() else "",
    )

    companion object {
        private const val TAG = "SessionPanelStore"
    }
}
