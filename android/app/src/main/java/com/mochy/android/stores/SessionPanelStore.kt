package com.mochy.android.stores

import android.util.Log
import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.chat.BranchSummary
import com.mochy.android.domain.session.BackgroundTaskRecord
import com.mochy.android.domain.session.MonitorRecord
import com.mochy.android.domain.workspace.BranchEnvironmentState
import com.mochy.android.domain.workspace.BranchFocusTarget
import com.mochy.android.domain.workspace.BranchWorldMount
import com.mochy.android.domain.workspace.DraftBranchEnvironment
import com.mochy.android.domain.workspace.InitialBranchEnvironment
import com.mochy.android.domain.workspace.PairedMachine
import com.mochy.android.domain.workspace.RemoteFileEntry
import com.mochy.android.domain.workspace.SandboxEnvironment
import com.mochy.android.domain.workspace.StreamEnvironmentFocus
import com.mochy.android.stores.state.SessionPanelEnvironmentOps
import com.mochy.android.stores.state.toBranchSummary
import com.mochy.android.stores.state.toRemoteFileEntry
import com.mochy.android.transport.api.BranchEnvironmentClient
import com.mochy.android.transport.api.ConversationTreeClient
import com.mochy.android.transport.api.SessionResourcesClient
import com.mochy.android.transport.http.ApiError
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
    val branchEnvironment: BranchEnvironmentState? = null,
    val draftEnvironment: DraftBranchEnvironment = DraftBranchEnvironment(),
    val defaultMachineId: String = "",
    val defaultSandboxAvailable: Boolean = false,
    val isEnvironmentMutating: Boolean = false,
    val environmentErrorMessage: String? = null,
    val isLoading: Boolean = false,
    val errorMessage: String? = null,
) {
    fun effectiveEnvironment(
        branchId: String?,
        envLocked: Boolean,
        onlineMachineIds: Set<String>? = null,
    ): BranchEnvironmentState {
        if (!branchId.isNullOrBlank()) {
            val env = branchEnvironment?.takeIf { it.branchId.isBlank() || it.branchId == branchId }
            return env ?: BranchEnvironmentState(branchId = branchId, envLocked = envLocked)
        }
        return draftEnvironment.resolveEffective(defaultMachineId, envLocked, onlineMachineIds)
    }
}

/**
 * Owns on-demand session panel data (tree branches, foreground subagents, background tasks,
 * branch workspace files, root-tree Monitors) and per-session multi-mount/single-focus
 * execution environment state for both persisted branches and new-conversation drafts.
 */
class SessionPanelStore(
    private val resourcesClient: SessionResourcesClient,
    private val treeClient: ConversationTreeClient,
    private val dispatcher: CoroutineDispatcher = Dispatchers.Default,
    private val branchEnvClient: BranchEnvironmentClient? = null,
) {
    private val scopeOwner = ScopedCoroutineOwner(dispatcher)
    private val panelGeneration = AtomicLong(0L)
    private var activeRefreshJob: Job? = null

    private val _state = MutableStateFlow(SessionPanelUiState())
    val state: StateFlow<SessionPanelUiState> = _state.asStateFlow()

    private val envOps = SessionPanelEnvironmentOps(branchEnvClient, scopeOwner, _state)

    fun openDraftPanel() {
        _state.update { it.copy(isOpen = true, errorMessage = null, environmentErrorMessage = null) }
        envOps.loadDefaultEnvironmentAsync()
    }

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

    fun loadDefaultEnvironmentAsync(): Job? = envOps.loadDefaultEnvironmentAsync()

    fun loadBranchEnvironmentAsync(branchId: String): Job? = envOps.loadBranchEnvironmentAsync(branchId)

    suspend fun awaitPendingEnvironmentMutation() = envOps.awaitActiveMutation()

    fun mountMachine(branchId: String?, machineId: String, online: Boolean, hasSandbox: Boolean, envLocked: Boolean): Job? =
        envOps.mountMachine(branchId, machineId, online, hasSandbox, envLocked)

    fun unmountMachine(branchId: String?, machineId: String, onlineMachineIds: Set<String>, envLocked: Boolean): Job? =
        envOps.unmountMachine(branchId, machineId, onlineMachineIds, envLocked)

    fun mountWorld(branchId: String?, world: BranchWorldMount, hasSandbox: Boolean, envLocked: Boolean): Job? =
        envOps.mountWorld(branchId, world, hasSandbox, envLocked)

    fun unmountWorld(branchId: String?, worldId: String, onlineMachineIds: Set<String>, envLocked: Boolean): Job? =
        envOps.unmountWorld(branchId, worldId, onlineMachineIds, envLocked)

    fun switchFocus(branchId: String?, target: BranchFocusTarget, envLocked: Boolean): Job? =
        envOps.switchFocus(branchId, target, envLocked)

    fun selectQuickEnvironment(
        branchId: String?,
        envId: String?,
        machines: List<PairedMachine>,
        sandboxes: List<SandboxEnvironment>,
        envLocked: Boolean,
    ): Job? = envOps.selectQuickEnvironment(branchId, envId, machines, sandboxes, envLocked)

    fun setBranchEnvLocked(branchId: String, locked: Boolean): Job? = envOps.setBranchEnvLocked(branchId, locked)

    fun applyStreamEnvironmentFocus(branchId: String, focus: StreamEnvironmentFocus) =
        envOps.applyStreamEnvironmentFocus(branchId, focus)

    fun buildInitialEnvironmentForNewTree(
        envLocked: Boolean,
        onlineMachineIds: Set<String>? = null,
    ): InitialBranchEnvironment? =
        _state.value.draftEnvironment.toInitialEnvironment(_state.value.defaultMachineId, envLocked, onlineMachineIds)

    fun commitNewTreeEnvironment(
        branchId: String,
        treeId: String,
        envLocked: Boolean,
        env: InitialBranchEnvironment?,
    ) {
        envOps.cancelActive()
        _state.update { cur ->
            cur.copy(
                boundTreeId = treeId,
                boundBranchId = branchId,
                branchEnvironment = cur.draftEnvironment.toCommittedBranchEnv(branchId, treeId, envLocked, env),
                draftEnvironment = DraftBranchEnvironment(),
                environmentErrorMessage = null,
            )
        }
    }

    fun resetDraftEnvironment() {
        _state.update { it.copy(draftEnvironment = DraftBranchEnvironment(), environmentErrorMessage = null) }
    }

    private fun markPanelOpen(treeId: String, branchId: String) {
        _state.update { cur ->
            val targetChanged = cur.boundTreeId != treeId || cur.boundBranchId != branchId
            if (targetChanged) {
                SessionPanelUiState(
                    isOpen = true, boundTreeId = treeId, boundBranchId = branchId,
                    branchEnvironment = cur.branchEnvironment?.takeIf { it.branchId == branchId },
                    draftEnvironment = cur.draftEnvironment,
                    defaultMachineId = cur.defaultMachineId,
                    defaultSandboxAvailable = cur.defaultSandboxAvailable,
                )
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
                    isOpen = cur.isOpen, boundTreeId = treeId, boundBranchId = branchId,
                    branchEnvironment = cur.branchEnvironment?.takeIf { it.branchId == branchId },
                    draftEnvironment = cur.draftEnvironment,
                    defaultMachineId = cur.defaultMachineId,
                    defaultSandboxAvailable = cur.defaultSandboxAvailable,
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
        val envMutAtStart = envOps.currentEnvMutationGeneration()
        val treeDeferred = async { fetchOrNull("tree branches") { treeClient.fetchConversationTree(treeId, branchId) } }
        val tasksDeferred = async { fetchOrNull("tasks/subagents") { resourcesClient.fetchTasksAndSubagents(treeId, true) } }
        val filesDeferred = async { fetchOrNull("workspace files") { resourcesClient.fetchWorkspaceFiles(branchId) } }
        val monitorsDeferred = async { fetchOrNull("monitors") { resourcesClient.fetchMonitors(treeId) } }
        val envDeferred = async {
            branchEnvClient?.let { client -> fetchOrNull("branch env") { client.fetchBranchEnvironment(branchId) } }
        }
        val treeSnapshot = treeDeferred.await()
        val tasksSnapshot = tasksDeferred.await()
        val files = filesDeferred.await()
        val monitors = monitorsDeferred.await()
        val branchEnv = envDeferred.await()
        if (!isCurrent() || panelGeneration.get() != gen) return@coroutineScope false
        val allFailed = treeSnapshot == null && tasksSnapshot == null && files == null && monitors == null
        val branches = treeSnapshot?.branches ?: _state.value.branches
        val mappedSubagents = tasksSnapshot?.subagents?.map { it.toBranchSummary(treeId, branches) } ?: _state.value.subagents
        val mappedFiles = files?.map { it.toRemoteFileEntry() } ?: _state.value.workspaceFiles
        val envStillFresh = envOps.currentEnvMutationGeneration() == envMutAtStart
        _state.update { current ->
            if (!isCurrent() || panelGeneration.get() != gen) return@update current
            current.copy(
                boundTreeId = treeId, boundBranchId = branchId, branches = branches, subagents = mappedSubagents,
                backgroundTasks = tasksSnapshot?.tasks ?: current.backgroundTasks,
                workspaceFiles = mappedFiles, monitors = monitors ?: current.monitors,
                branchEnvironment = if (envStillFresh && branchEnv != null) branchEnv else current.branchEnvironment,
                isLoading = false, errorMessage = if (allFailed) "会话资源加载失败，请重试" else null,
            )
        }
        !allFailed
    }

    private suspend fun <T> fetchOrNull(label: String, block: suspend () -> T): T? = try {
        block()
    } catch (e: CancellationException) {
        throw e
    } catch (e: ApiError) {
        Log.w(TAG, "Failed fetching $label for session panel", e)
        null
    }

    fun dismiss() {
        panelGeneration.incrementAndGet()
        activeRefreshJob?.cancel(); activeRefreshJob = null
        _state.update { it.copy(isOpen = false, isLoading = false) }
    }

    fun dismissAndClear() {
        panelGeneration.incrementAndGet()
        envOps.cancelActive()
        activeRefreshJob?.cancel(); activeRefreshJob = null
        _state.update { cur ->
            SessionPanelUiState(
                draftEnvironment = cur.draftEnvironment,
                defaultMachineId = cur.defaultMachineId,
                defaultSandboxAvailable = cur.defaultSandboxAvailable,
            )
        }
    }

    suspend fun cancelBackgroundTask(treeId: String, taskId: String): Boolean = try {
        resourcesClient.cancelBackgroundTask(treeId, taskId)
        _state.update { cur ->
            cur.copy(
                backgroundTasks = cur.backgroundTasks.map { if (it.id == taskId) it.copy(cancelRequested = true) else it },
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

    suspend fun pauseMonitor(treeId: String, monitorId: String): MonitorRecord? =
        mutateMonitor(monitorId) { resourcesClient.pauseMonitor(treeId, monitorId) }

    suspend fun resumeMonitor(treeId: String, monitorId: String): MonitorRecord? =
        mutateMonitor(monitorId) { resourcesClient.resumeMonitor(treeId, monitorId) }

    suspend fun deleteMonitor(treeId: String, monitorId: String): Boolean = try {
        resourcesClient.deleteMonitor(treeId, monitorId)
        _state.update { cur ->
            cur.copy(monitors = cur.monitors.filterNot { it.id == monitorId }, errorMessage = null)
        }
        true
    } catch (e: CancellationException) {
        throw e
    } catch (e: ApiError) {
        Log.w(TAG, "Failed deleting monitor $monitorId", e)
        _state.update { it.copy(errorMessage = e.message) }
        false
    }

    fun resetForScope(scope: ServerIdentityScope?) {
        panelGeneration.incrementAndGet()
        envOps.cancelActive()
        activeRefreshJob?.cancel(); activeRefreshJob = null
        scopeOwner.reset()
        _state.value = SessionPanelUiState()
        if (scope == null) return
    }

    fun close() {
        panelGeneration.incrementAndGet()
        envOps.cancelActive()
        activeRefreshJob?.cancel(); activeRefreshJob = null
        scopeOwner.close()
        _state.value = SessionPanelUiState()
    }

    private suspend fun mutateMonitor(monitorId: String, action: suspend () -> MonitorRecord): MonitorRecord? = try {
        val updated = action()
        _state.update { cur ->
            cur.copy(monitors = cur.monitors.map { if (it.id == monitorId) updated else it }, errorMessage = null)
        }
        updated
    } catch (e: CancellationException) {
        throw e
    } catch (e: ApiError) {
        Log.w(TAG, "Failed updating monitor $monitorId", e)
        _state.update { it.copy(errorMessage = e.message) }
        null
    }

    companion object {
        private const val TAG = "SessionPanelStore"
    }
}
