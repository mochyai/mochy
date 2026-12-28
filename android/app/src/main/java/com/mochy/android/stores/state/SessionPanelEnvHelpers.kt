package com.mochy.android.stores.state

import android.util.Log
import com.mochy.android.domain.chat.BranchRunActivity
import com.mochy.android.domain.chat.BranchSummary
import com.mochy.android.domain.chat.RunPhase
import com.mochy.android.domain.chat.SubagentOrigin
import com.mochy.android.domain.workspace.BranchEnvironmentState
import com.mochy.android.domain.workspace.BranchFocusTarget
import com.mochy.android.domain.workspace.BranchMachineMount
import com.mochy.android.domain.workspace.BranchWorldMount
import com.mochy.android.domain.workspace.DraftBranchEnvironment
import com.mochy.android.domain.workspace.PairedMachine
import com.mochy.android.domain.workspace.RemoteFileEntry
import com.mochy.android.domain.workspace.SandboxEnvironment
import com.mochy.android.domain.workspace.StreamEnvironmentFocus
import com.mochy.android.domain.workspace.hasActiveFocus
import com.mochy.android.domain.workspace.isImplicitBaseSandboxFocus
import com.mochy.android.stores.ScopedCoroutineOwner
import com.mochy.android.stores.SessionPanelUiState
import com.mochy.android.transport.api.BranchEnvironmentClient
import com.mochy.android.transport.api.BranchWorkspaceFile
import com.mochy.android.transport.api.SessionSubagentRecord
import com.mochy.android.transport.http.ApiError
import java.time.Instant
import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.update

internal fun SessionSubagentRecord.toBranchSummary(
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

internal fun BranchWorkspaceFile.toRemoteFileEntry(): RemoteFileEntry = RemoteFileEntry(
    name = name,
    path = path.ifBlank { ref ?: id },
    isDir = false,
    sizeBytes = sizeBytes,
    modTime = if (createdAtMs > 0L) Instant.ofEpochMilli(createdAtMs).toString() else "",
)

internal class SessionPanelEnvironmentOps(
    private val branchEnvClient: BranchEnvironmentClient?,
    private val scopeOwner: ScopedCoroutineOwner,
    private val stateFlow: MutableStateFlow<SessionPanelUiState>,
) {
    private val loadGeneration = AtomicLong(0L)
    private val mutationGeneration = AtomicLong(0L)
    private var activeLoadJob: Job? = null
    private var activeMutationJob: Job? = null

    fun currentEnvMutationGeneration(): Long = mutationGeneration.get()

    suspend fun awaitActiveMutation() {
        activeMutationJob?.join()
    }

    fun cancelActive() {
        loadGeneration.incrementAndGet()
        mutationGeneration.incrementAndGet()
        activeLoadJob?.cancel()
        activeLoadJob = null
        activeMutationJob?.cancel()
        activeMutationJob = null
        stateFlow.update { if (it.isEnvironmentMutating) it.copy(isEnvironmentMutating = false) else it }
    }

    fun loadDefaultEnvironmentAsync(): Job? {
        val api = branchEnvClient ?: return null
        return scopeOwner.launchGuarded { isCurrent ->
            try {
                val info = api.fetchDefaultEnvironment()
                if (!isCurrent()) return@launchGuarded
                stateFlow.update {
                    it.copy(defaultMachineId = info.machineId, defaultSandboxAvailable = info.sandbox)
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: ApiError) {
                Log.w(TAG, "Failed fetching default environment", e)
            }
        }
    }

    fun loadBranchEnvironmentAsync(branchId: String): Job? {
        val api = branchEnvClient ?: return null
        val trimmed = branchId.trim()
        if (trimmed.isEmpty()) return null
        val gen = loadGeneration.incrementAndGet()
        val mutAtStart = mutationGeneration.get()
        activeLoadJob?.cancel()
        val job = scopeOwner.launchGuarded { isCurrent ->
            try {
                val env = api.fetchBranchEnvironment(trimmed)
                if (!isCurrent() || loadGeneration.get() != gen || mutationGeneration.get() != mutAtStart) return@launchGuarded
                stateFlow.update { it.copy(branchEnvironment = env, environmentErrorMessage = null) }
            } catch (e: CancellationException) {
                throw e
            } catch (e: ApiError) {
                Log.w(TAG, "Failed fetching branch environment for $trimmed", e)
            }
        }
        activeLoadJob = job
        return job
    }

    fun mountMachine(
        branchId: String?,
        machineId: String,
        online: Boolean,
        hasSandbox: Boolean,
        envLocked: Boolean,
    ): Job? {
        val cur = stateFlow.value
        val effectiveSandbox = hasSandbox || cur.defaultSandboxAvailable
        if (branchId.isNullOrBlank()) {
            stateFlow.update { s ->
                s.copy(
                    draftEnvironment = s.draftEnvironment.mountMachine(
                        machineId, online, s.defaultMachineId, effectiveSandbox, envLocked,
                    ),
                    environmentErrorMessage = null,
                )
            }
            return null
        }
        val api = branchEnvClient ?: return null
        return runMutation(branchId) {
            val mounted = api.mountMachine(branchId, machineId)
            val hadFocus = hasActiveFocus(mounted.mountedMachineIds, mounted.mountedWorlds, mounted.focus, effectiveSandbox)
            if (!hadFocus && online) api.putFocus(branchId, BranchFocusTarget.Machine(machineId)) else mounted
        }
    }

    fun unmountMachine(branchId: String?, machineId: String, onlineMachineIds: Set<String>, envLocked: Boolean): Job? {
        if (branchId.isNullOrBlank()) {
            stateFlow.update { s ->
                s.copy(
                    draftEnvironment = s.draftEnvironment.unmountMachine(
                        machineId, onlineMachineIds, s.defaultMachineId, envLocked,
                    ),
                    environmentErrorMessage = null,
                )
            }
            return null
        }
        val api = branchEnvClient ?: return null
        return runMutation(branchId) { api.unmountMachine(branchId, machineId) }
    }

    fun mountWorld(
        branchId: String?,
        world: BranchWorldMount,
        hasSandbox: Boolean,
        envLocked: Boolean,
    ): Job? {
        val cur = stateFlow.value
        val effectiveSandbox = hasSandbox || cur.defaultSandboxAvailable
        if (branchId.isNullOrBlank()) {
            stateFlow.update { s ->
                s.copy(
                    draftEnvironment = s.draftEnvironment.mountWorld(
                        world, s.defaultMachineId, effectiveSandbox, envLocked,
                    ),
                    environmentErrorMessage = null,
                )
            }
            return null
        }
        val api = branchEnvClient ?: return null
        return runMutation(branchId) {
            val mounted = api.mountWorld(branchId, world.worldId)
            val hadFocus = hasActiveFocus(mounted.mountedMachineIds, mounted.mountedWorlds, mounted.focus, effectiveSandbox)
            val replacingBaseSandbox = mounted.mountedWorlds.size == 1 &&
                mounted.mountedWorlds.first().worldId == world.worldId &&
                isImplicitBaseSandboxFocus(mounted.focus)
            if (!hadFocus || replacingBaseSandbox) {
                api.putFocus(branchId, BranchFocusTarget.Sandbox(world.worldId, world.name))
            } else {
                mounted
            }
        }
    }

    fun unmountWorld(branchId: String?, worldId: String, onlineMachineIds: Set<String>, envLocked: Boolean): Job? {
        if (branchId.isNullOrBlank()) {
            stateFlow.update { s ->
                s.copy(
                    draftEnvironment = s.draftEnvironment.unmountWorld(
                        worldId, onlineMachineIds, s.defaultMachineId, envLocked,
                    ),
                    environmentErrorMessage = null,
                )
            }
            return null
        }
        val api = branchEnvClient ?: return null
        return runMutation(branchId) { api.unmountWorld(branchId, worldId) }
    }

    fun switchFocus(branchId: String?, target: BranchFocusTarget, envLocked: Boolean): Job? {
        if (branchId.isNullOrBlank()) {
            stateFlow.update { s ->
                s.copy(
                    draftEnvironment = s.draftEnvironment.switchFocus(target, s.defaultMachineId, envLocked),
                    environmentErrorMessage = null,
                )
            }
            return null
        }
        val api = branchEnvClient ?: return null
        return runMutation(branchId) { api.putFocus(branchId, target) }
    }

    fun selectQuickEnvironment(
        branchId: String?,
        envId: String?,
        machines: List<PairedMachine>,
        sandboxes: List<SandboxEnvironment>,
        envLocked: Boolean,
    ): Job? {
        val hasSandbox = sandboxes.isNotEmpty() || stateFlow.value.defaultSandboxAvailable
        if (envId.isNullOrBlank()) return switchFocus(branchId, BranchFocusTarget.None, envLocked)
        val machine = machines.firstOrNull { it.id == envId }
        if (machine != null) {
            if (branchId.isNullOrBlank()) {
                stateFlow.update { s ->
                    var next = s.draftEnvironment.mountMachine(machine.id, machine.online, s.defaultMachineId, hasSandbox, envLocked)
                    if (machine.online) next = next.switchFocus(BranchFocusTarget.Machine(machine.id), s.defaultMachineId, envLocked)
                    s.copy(draftEnvironment = next, environmentErrorMessage = null)
                }
                return null
            }
            val api = branchEnvClient ?: return null
            val alreadyMounted = machine.id in stateFlow.value.effectiveEnvironment(branchId, envLocked).mountedMachineIds
            return runMutation(branchId) {
                val base = if (alreadyMounted) stateFlow.value.branchEnvironment else api.mountMachine(branchId, machine.id)
                if (machine.online) api.putFocus(branchId, BranchFocusTarget.Machine(machine.id))
                else base ?: api.fetchBranchEnvironment(branchId)
            }
        }
        val sb = sandboxes.firstOrNull { it.id == envId }
        val world = BranchWorldMount(envId, sb?.effectiveDisplayName, if (sb?.isEphemeral == true) "ephemeral_sandbox" else "persistent_workspace")
        if (branchId.isNullOrBlank()) {
            stateFlow.update { s ->
                var next = if (sb != null && !sb.isEphemeral) s.draftEnvironment.mountWorld(world, s.defaultMachineId, hasSandbox, envLocked) else s.draftEnvironment
                next = next.switchFocus(BranchFocusTarget.Sandbox(envId, sb?.effectiveDisplayName), s.defaultMachineId, envLocked)
                s.copy(draftEnvironment = next, environmentErrorMessage = null)
            }
            return null
        }
        val api = branchEnvClient ?: return null
        val alreadyMounted = stateFlow.value.effectiveEnvironment(branchId, envLocked).mountedWorlds.any { it.worldId == envId }
        return runMutation(branchId) {
            if (sb != null && !sb.isEphemeral && !alreadyMounted) api.mountWorld(branchId, envId)
            api.putFocus(branchId, BranchFocusTarget.Sandbox(envId, sb?.effectiveDisplayName))
        }
    }

    fun setBranchEnvLocked(branchId: String, locked: Boolean): Job? {
        val api = branchEnvClient ?: return null
        return runMutation(branchId) { api.putEnvLock(branchId, locked) }
    }

    fun applyStreamEnvironmentFocus(branchId: String, focus: StreamEnvironmentFocus) {
        mutationGeneration.incrementAndGet()
        var needsRefresh = false
        stateFlow.update { cur ->
            val (nextEnv, unknownWorld) = applyLiveFocusToBranchEnv(cur.branchEnvironment, branchId, focus)
            needsRefresh = unknownWorld
            cur.copy(branchEnvironment = nextEnv, environmentErrorMessage = null)
        }
        if (needsRefresh) loadBranchEnvironmentAsync(branchId)
    }

    private fun runMutation(branchId: String, action: suspend () -> BranchEnvironmentState): Job {
        val gen = mutationGeneration.incrementAndGet()
        activeMutationJob?.cancel()
        stateFlow.update { it.copy(isEnvironmentMutating = true, environmentErrorMessage = null) }
        val job = scopeOwner.launchGuarded { isCurrent ->
            try {
                val updated = action()
                if (!isCurrent() || mutationGeneration.get() != gen) return@launchGuarded
                stateFlow.update { it.copy(branchEnvironment = updated, isEnvironmentMutating = false, environmentErrorMessage = null) }
            } catch (e: CancellationException) {
                throw e
            } catch (e: ApiError) {
                Log.w(TAG, "Branch environment mutation failed for $branchId", e)
                if (isCurrent() && mutationGeneration.get() == gen) {
                    stateFlow.update { it.copy(isEnvironmentMutating = false, environmentErrorMessage = e.message) }
                }
            } finally {
                if (mutationGeneration.get() == gen) {
                    stateFlow.update { if (it.isEnvironmentMutating) it.copy(isEnvironmentMutating = false) else it }
                }
            }
        }
        activeMutationJob = job
        return job
    }

    private companion object {
        const val TAG = "SessionPanelEnvOps"
    }
}

internal fun applyLiveFocusToBranchEnv(
    existing: BranchEnvironmentState?,
    branchId: String,
    focus: StreamEnvironmentFocus,
): Pair<BranchEnvironmentState, Boolean> {
    val base = existing?.takeIf { it.branchId.isBlank() || it.branchId == branchId }
        ?: BranchEnvironmentState(branchId = branchId)
    return when (focus) {
        is StreamEnvironmentFocus.Machine -> {
            val nextMounts = if (base.mounts.any { it.machineId == focus.machineId }) base.mounts
            else base.mounts + BranchMachineMount(focus.machineId)
            base.copy(
                branchId = branchId,
                mounts = nextMounts,
                unmountedMachines = base.unmountedMachines.filterNot { it == focus.machineId },
                focus = BranchFocusTarget.Machine(focus.machineId),
            ) to false
        }
        is StreamEnvironmentFocus.Sandbox -> {
            val hadWorld = base.mountedWorlds.any { it.worldId == focus.worldId }
            val nextWorlds = when {
                focus.worldId.isBlank() -> base.mountedWorlds
                hadWorld -> base.mountedWorlds.map { w ->
                    if (w.worldId == focus.worldId && !focus.name.isNullOrBlank()) w.copy(name = focus.name) else w
                }
                else -> base.mountedWorlds + BranchWorldMount(worldId = focus.worldId, name = focus.name)
            }
            base.copy(
                branchId = branchId,
                mountedWorlds = nextWorlds,
                focus = BranchFocusTarget.Sandbox(worldId = focus.worldId, name = focus.name),
            ) to (focus.worldId.isNotBlank() && !hadWorld)
        }
    }
}
