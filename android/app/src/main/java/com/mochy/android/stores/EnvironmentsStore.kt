package com.mochy.android.stores

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.workspace.PairedMachine
import com.mochy.android.domain.workspace.PairingCodeFormatter
import com.mochy.android.domain.workspace.SandboxEnvironment
import com.mochy.android.stores.state.EnvironmentsUiState
import com.mochy.android.stores.state.PairingStatusUiState
import com.mochy.android.transport.api.EnvironmentLifecycleResult
import com.mochy.android.transport.api.EnvironmentsClient
import java.util.concurrent.atomic.AtomicLong
import java.util.concurrent.atomic.AtomicReference
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update

/**
 * Domain store for cloud sandboxes, paired machines, lifecycle actions (including HTTP 409
 * `world_busy` hold conflicts), remote filesystem browsing, port previews, and pairing.
 * All manual and automatic selection transitions flow through [applySelectedEnvironmentTransition].
 */
class EnvironmentsStore(
    private val environmentsClient: EnvironmentsClient,
    dispatcher: CoroutineDispatcher = Dispatchers.Default,
    onEnvironmentRemoved: ((envId: String) -> Unit)? = null,
) {
    private val scopeOwner = ScopedCoroutineOwner(dispatcher)
    private val selectionLock = Any()
    private val catalogJob = AtomicReference<Job?>(null)
    private val detailGeneration = AtomicLong(0L)
    private val browseJob = AtomicReference<Job?>(null)
    private val activeBrowseEnvId = AtomicReference<String?>(null)
    private val removedCallback = AtomicReference<((String) -> Unit)?>(onEnvironmentRemoved)
    @Volatile
    private var activeScope: ServerIdentityScope? = null

    private val _state = MutableStateFlow(EnvironmentsUiState())
    val state: StateFlow<EnvironmentsUiState> = _state.asStateFlow()

    fun setOnEnvironmentRemoved(callback: ((envId: String) -> Unit)?) {
        removedCallback.set(callback)
    }

    fun refreshCatalog(): Job {
        catalogJob.getAndSet(null)?.cancel()
        val job = launchMutation("Failed to load environments", { environmentsClient.fetchEnvironmentsCatalog() }) { s, cat ->
            val validIds = cat.sandboxes.map { it.id }.toSet() + cat.machines.map { it.id }.toSet()
            val selected = s.selectedEnvironmentId?.takeIf { it in validIds }
                ?: cat.machines.firstOrNull()?.id
                ?: cat.sandboxes.firstOrNull()?.id
            applySelectedEnvironmentTransition(
                state = s.copy(errorMessage = null),
                nextSelectedId = selected,
                sandboxes = cat.sandboxes,
                machines = cat.machines,
            )
        }
        catalogJob.set(job)
        return job
    }

    fun selectEnvironment(id: String?) {
        synchronized(selectionLock) {
            _state.update { s -> applySelectedEnvironmentTransitionLocked(s, nextSelectedId = id) }
        }
    }

    /**
     * Persists the active environment detail work tab (`TERMINAL` / `FILES` / `PORTS`) per
     * environment ID across compact <-> regular layout switches within the active scope.
     */
    fun setSelectedWorkTab(envId: String, tabKey: String) {
        val normalizedId = envId.trim()
        val normalizedTab = tabKey.trim()
        if (normalizedId.isEmpty() || normalizedTab.isEmpty()) return
        _state.update { s ->
            if (s.selectedWorkTabByEnvId[normalizedId] == normalizedTab) s
            else s.copy(selectedWorkTabByEnvId = s.selectedWorkTabByEnvId + (normalizedId to normalizedTab))
        }
    }

    fun wake(id: String): Job = runLifecycle("Failed to wake environment") { environmentsClient.wakeEnvironment(id) }

    fun sleep(id: String): Job = runLifecycle("Failed to sleep environment") { environmentsClient.sleepEnvironment(id) }

    fun resetOrDelete(id: String): Job = launchMutation(
        defaultError = "Failed to remove environment",
        fetch = { environmentsClient.resetOrDeleteEnvironment(id, confirm = true) },
        onApplied = { if (it is EnvironmentLifecycleResult.Success) removedCallback.get()?.invoke(id) },
    ) { s, result ->
        when (result) {
            is EnvironmentLifecycleResult.Success -> {
                val (remaining, nextSelected) = s.nextSelectedAfterRemovingSandbox(id)
                applySelectedEnvironmentTransition(
                    state = s.copy(selectedWorkTabByEnvId = s.selectedWorkTabByEnvId - id, worldBusyConflict = null),
                    nextSelectedId = nextSelected,
                    sandboxes = remaining,
                )
            }
            is EnvironmentLifecycleResult.Busy -> s.copy(worldBusyConflict = result.conflict)
        }
    }

    fun dismissWorldBusy() = _state.update { it.copy(worldBusyConflict = null) }

    fun renameEnvironment(id: String, name: String): Job =
        launchMutation("Failed to rename environment", { environmentsClient.renameEnvironment(id, name) }) { s, updated ->
            s.withUpsertedSandbox(updated)
        }

    fun renameMachine(id: String, name: String): Job =
        launchMutation("Failed to rename machine", { environmentsClient.renameMachine(id, name) }) { s, updated ->
            s.copy(pairedMachines = s.pairedMachines.map { if (it.id == updated.id) updated else it })
        }

    fun unpairMachine(id: String): Job = launchMutation(
        defaultError = "Failed to unpair machine",
        fetch = { environmentsClient.unpairMachine(id) },
        onApplied = { removedCallback.get()?.invoke(id) },
    ) { s, _ ->
        val (remaining, nextSelected) = s.nextSelectedAfterRemovingMachine(id)
        applySelectedEnvironmentTransition(
            state = s.copy(selectedWorkTabByEnvId = s.selectedWorkTabByEnvId - id),
            nextSelectedId = nextSelected,
            machines = remaining,
        )
    }

    /**
     * Reconciles a paired machine revoked from Settings -> Devices: removes the machine from the
     * catalog and clears the active selection when it pointed at the revoked machine.
     */
    fun handleDeviceRevoked(machineId: String) {
        val targetId = machineId.trim()
        if (targetId.isEmpty()) return
        synchronized(selectionLock) {
            _state.update { s ->
                val hasMachine = s.pairedMachines.any { it.id == targetId }
                val matchesSelection = s.selectedEnvironmentId == targetId
                if (!hasMachine && !matchesSelection) return@update s
                val remaining = s.pairedMachines.filterNot { it.id == targetId }
                val nextSelected = if (matchesSelection) null else s.selectedEnvironmentId
                applySelectedEnvironmentTransitionLocked(
                    state = s.copy(selectedWorkTabByEnvId = s.selectedWorkTabByEnvId - targetId),
                    nextSelectedId = nextSelected,
                    machines = remaining,
                )
            }
        }
    }

    fun browseRemoteFiles(envId: String, path: String = _state.value.remotePath): Job {
        val reqGen: Long
        synchronized(selectionLock) {
            reqGen = detailGeneration.incrementAndGet()
            browseJob.getAndSet(null)?.cancel()
            activeBrowseEnvId.set(envId)
        }
        val job = scopeOwner.launchGuarded { isCurrent ->
            if (!isCurrent() || detailGeneration.get() != reqGen || activeBrowseEnvId.get() != envId) return@launchGuarded
            _state.update { it.copy(isLoading = true, errorMessage = null) }
            try {
                val page = environmentsClient.browseFiles(envId = envId, path = path)
                if (!isCurrent() || detailGeneration.get() != reqGen || activeBrowseEnvId.get() != envId) return@launchGuarded
                _state.update { s ->
                    if (detailGeneration.get() != reqGen) s
                    else s.copy(remotePath = page.currentPath, remoteFiles = page.entries, isLoading = false)
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (!isCurrent() || detailGeneration.get() != reqGen || activeBrowseEnvId.get() != envId) return@launchGuarded
                _state.update { s ->
                    s.copy(isLoading = false, errorMessage = e.message ?: "Failed to list remote files")
                }
            }
        }
        browseJob.set(job)
        return job
    }

    suspend fun readRemoteFile(envId: String, path: String): ByteArray? {
        val gen = scopeOwner.currentGeneration
        return try {
            environmentsClient.readFileBytes(envId, path)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            if (scopeOwner.isCurrent(gen)) _state.update { it.copy(errorMessage = e.message ?: "Failed to read remote file") }
            null
        }
    }

    fun writeRemoteFile(envId: String, path: String, bytes: ByteArray): Job {
        val filename = path.substringAfterLast('/').ifBlank { path }
        val capturedGen = detailGeneration.get()
        return launchMutation("Failed to upload remote file", { environmentsClient.writeFileBytes(envId, filename, bytes) }) { s, entry ->
            if (detailGeneration.get() != capturedGen || !matchesActiveTarget(s, envId)) s
            else s.copy(remoteFiles = s.remoteFiles.filterNot { it.path == entry.path } + entry)
        }
    }

    fun deleteRemoteFile(envId: String, path: String): Job {
        val capturedGen = detailGeneration.get()
        return launchMutation("Failed to delete remote file", { environmentsClient.deleteRemoteFile(envId, path) }) { s, _ ->
            if (detailGeneration.get() != capturedGen || !matchesActiveTarget(s, envId)) s
            else s.copy(remoteFiles = s.remoteFiles.filterNot { it.path == path })
        }
    }

    fun refreshPortPreviews(envId: String): Job {
        val isLocal = _state.value.pairedMachines.any { it.id == envId && it.isLocalHost }
        val capturedGen = detailGeneration.get()
        return launchMutation("Failed to load port previews", { environmentsClient.listPortPreviews(envId, isLocal) }) { s, previews ->
            if (detailGeneration.get() != capturedGen || !matchesActiveTarget(s, envId)) s
            else s.copy(portPreviews = previews)
        }
    }

    fun createPortPreview(envId: String, port: Int, label: String = "", initialPath: String = "/"): Job {
        val isLocal = _state.value.pairedMachines.any { it.id == envId && it.isLocalHost }
        val targetKind = if (isLocal) "local_host" else "sandbox"
        val capturedGen = detailGeneration.get()
        return launchMutation("Failed to create port preview", { environmentsClient.createPortPreview(envId, port, initialPath, label, targetKind) }) { s, created ->
            if (detailGeneration.get() != capturedGen || !matchesActiveTarget(s, envId)) s
            else s.copy(portPreviews = s.portPreviews.filterNot { it.id == created.id } + created)
        }
    }

    fun revokePortPreview(envId: String, previewId: String): Job {
        val capturedGen = detailGeneration.get()
        return launchMutation("Failed to revoke port preview", { environmentsClient.revokePortPreview(previewId) }) { s, _ ->
            if (detailGeneration.get() != capturedGen || !matchesActiveTarget(s, envId)) s
            else s.copy(portPreviews = s.portPreviews.filterNot { it.id == previewId && (it.targetId.isBlank() || it.targetId == envId) })
        }
    }

    suspend fun resolvePortOpenUrl(envId: String, previewId: String): String? {
        val gen = scopeOwner.currentGeneration
        return try {
            environmentsClient.resolvePreviewOpenTicket(previewId).url
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            if (scopeOwner.isCurrent(gen)) {
                _state.update { it.copy(errorMessage = e.message ?: "Failed to resolve preview ticket for $envId") }
            }
            null
        }
    }

    fun verifyPairingCode(code: String): Job {
        val formatted = PairingCodeFormatter.normalizeAndFormat(code)
        return scopeOwner.launchGuarded { isCurrent ->
            if (!isCurrent()) return@launchGuarded
            _state.update { it.copy(pairingCode = formatted, pairingStatus = PairingStatusUiState.Verifying, errorMessage = null) }
            try {
                val preview = environmentsClient.previewMachinePairing(code = formatted)
                if (!isCurrent()) return@launchGuarded
                _state.update {
                    it.copy(
                        pairingCode = formatted,
                        pairingCommand = preview.command.orEmpty(),
                        pairingPreview = preview,
                        pairingStatus = PairingStatusUiState.PreviewReady(preview),
                    )
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (!isCurrent()) return@launchGuarded
                val msg = e.message ?: "Failed to verify pairing code"
                _state.update { it.copy(pairingStatus = PairingStatusUiState.Failed(msg), errorMessage = msg) }
            }
        }
    }

    fun confirmPairing(code: String, displayName: String = ""): Job {
        val formatted = PairingCodeFormatter.normalizeAndFormat(code)
        return scopeOwner.launchGuarded { isCurrent ->
            if (!isCurrent()) return@launchGuarded
            _state.update { it.copy(pairingStatus = PairingStatusUiState.Confirming, errorMessage = null) }
            try {
                environmentsClient.confirmMachinePairing(code = formatted, name = displayName)
                if (!isCurrent()) return@launchGuarded
                val machines = environmentsClient.listPairedMachines()
                if (!isCurrent()) return@launchGuarded
                val label = displayName.ifBlank { _state.value.pairingPreview?.hostname.orEmpty() }
                _state.update { it.copy(pairedMachines = machines, pairingStatus = PairingStatusUiState.Paired(label)) }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (!isCurrent()) return@launchGuarded
                val msg = e.message ?: "Failed to confirm pairing"
                _state.update { it.copy(pairingStatus = PairingStatusUiState.Failed(msg), errorMessage = msg) }
            }
        }
    }

    fun resetForScope(scope: ServerIdentityScope?) {
        clearActiveOperations(scope)
        scopeOwner.reset()
        _state.value = EnvironmentsUiState()
    }

    fun close() {
        clearActiveOperations(null)
        scopeOwner.close()
    }

    private fun clearActiveOperations(nextScope: ServerIdentityScope?) = synchronized(selectionLock) {
        detailGeneration.incrementAndGet()
        browseJob.getAndSet(null)?.cancel()
        activeBrowseEnvId.set(null)
        catalogJob.getAndSet(null)?.cancel()
        activeScope = nextScope
    }

    private fun applySelectedEnvironmentTransition(
        state: EnvironmentsUiState,
        nextSelectedId: String?,
        sandboxes: List<SandboxEnvironment> = state.sandboxes,
        machines: List<PairedMachine> = state.pairedMachines,
    ): EnvironmentsUiState = synchronized(selectionLock) {
        applySelectedEnvironmentTransitionLocked(state, nextSelectedId, sandboxes, machines)
    }

    /**
     * Single atomic transition helper for manual and automatic environment selection changes:
     * same-ID re-selection is non-destructive; switching IDs clears remote files/previews and bumps [detailGeneration].
     */
    private fun applySelectedEnvironmentTransitionLocked(
        state: EnvironmentsUiState,
        nextSelectedId: String?,
        sandboxes: List<SandboxEnvironment> = state.sandboxes,
        machines: List<PairedMachine> = state.pairedMachines,
    ): EnvironmentsUiState {
        if (state.selectedEnvironmentId == nextSelectedId) {
            return state.copy(sandboxes = sandboxes, pairedMachines = machines)
        }
        val nextGen = detailGeneration.incrementAndGet()
        browseJob.getAndSet(null)?.cancel()
        activeBrowseEnvId.set(nextSelectedId)
        return state.withSwitchedSelection(nextSelectedId, nextGen, sandboxes, machines)
    }

    private fun matchesActiveTarget(state: EnvironmentsUiState, envId: String): Boolean {
        val activeBrowse = activeBrowseEnvId.get()
        if (activeBrowse != null) return activeBrowse == envId
        val selected = state.selectedEnvironmentId ?: return true
        return selected == envId
    }

    private fun runLifecycle(
        defaultError: String,
        call: suspend () -> EnvironmentLifecycleResult,
    ): Job = launchMutation(defaultError, call) { s, result ->
        when (result) {
            is EnvironmentLifecycleResult.Success ->
                (result.environment?.let(s::withUpsertedSandbox) ?: s).copy(worldBusyConflict = null)
            is EnvironmentLifecycleResult.Busy -> s.copy(worldBusyConflict = result.conflict)
        }
    }

    private fun <T> launchMutation(
        defaultError: String,
        fetch: suspend () -> T,
        onApplied: ((T) -> Unit)? = null,
        reduce: (EnvironmentsUiState, T) -> EnvironmentsUiState,
    ): Job = scopeOwner.launchGuarded { isCurrent ->
        if (!isCurrent()) return@launchGuarded
        _state.update { it.copy(isLoading = true, errorMessage = null) }
        try {
            val result = fetch()
            if (!isCurrent()) return@launchGuarded
            _state.update { reduce(it, result).copy(isLoading = false) }
            onApplied?.invoke(result)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            if (!isCurrent()) return@launchGuarded
            _state.update { it.copy(isLoading = false, errorMessage = e.message ?: defaultError) }
        }
    }
}
