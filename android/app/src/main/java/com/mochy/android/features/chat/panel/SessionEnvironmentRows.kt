package com.mochy.android.features.chat.panel

import com.mochy.android.designsystem.components.StatusLampState
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.domain.workspace.BranchEnvironmentState
import com.mochy.android.domain.workspace.BranchFocusTarget
import com.mochy.android.domain.workspace.PairedMachine
import com.mochy.android.domain.workspace.SandboxEnvironment
import com.mochy.android.domain.workspace.SandboxRuntimeState

internal enum class EnvRowKind { MACHINE, WORLD, BASE_SANDBOX }

internal data class EnvRowModel(
    val key: String,
    val id: String,
    val kind: EnvRowKind,
    val icon: MochyIconName,
    val title: String,
    val lampState: StatusLampState?,
    val os: String,
    val arch: String,
    val subtitle: String,
    val online: Boolean,
    val focused: Boolean,
    val removable: Boolean,
)

internal fun buildMountedEnvRows(
    sandboxes: List<SandboxEnvironment>,
    pairedMachines: List<PairedMachine>,
    branchEnv: BranchEnvironmentState,
    hasSandbox: Boolean,
    envLocked: Boolean,
): List<EnvRowModel> = buildList {
    val focusMachine = branchEnv.focusMachineId
    val focusWorld = branchEnv.focusWorldId
    val machineById = pairedMachines.associateBy { it.id }
    val sandboxById = sandboxes.associateBy { it.id }
    for (mid in branchEnv.mountedMachineIds) {
        val m = machineById[mid]
        add(
            EnvRowModel(
                key = "machine:$mid", id = mid, kind = EnvRowKind.MACHINE, icon = MochyIconName.Laptop,
                title = m?.effectiveDisplayName ?: mid,
                lampState = if (m?.online == true) StatusLampState.Ok else StatusLampState.Offline,
                os = m?.os.orEmpty(), arch = m?.arch.orEmpty(),
                subtitle = when {
                    m?.isLocalHost == true -> "本机"
                    m == null -> "个人电脑"
                    m.online -> "在线"
                    else -> "离线"
                },
                online = m?.online == true, focused = focusMachine == mid, removable = true,
            ),
        )
    }
    for (w in branchEnv.mountedWorlds) {
        val sb = sandboxById[w.worldId]
        val isEphemeral = w.lifecycle == "ephemeral_sandbox" || sb?.isEphemeral == true
        val title = w.name?.takeIf { it.isNotBlank() } ?: sb?.effectiveDisplayName ?: if (isEphemeral) "独立沙箱" else "工作区"
        add(
            EnvRowModel(
                key = "world:${w.worldId}", id = w.worldId, kind = EnvRowKind.WORLD, icon = MochyIconName.Server,
                title = title, lampState = sb?.let { sandboxStatusLamp(it.state) },
                os = "", arch = "", subtitle = if (isEphemeral) "临时环境" else "虚拟环境",
                online = true, focused = focusMachine == null && focusWorld == w.worldId, removable = true,
            ),
        )
    }
    if (hasSandbox && branchEnv.mountedWorlds.isEmpty()) {
        add(
            EnvRowModel(
                key = "base_sandbox", id = "", kind = EnvRowKind.BASE_SANDBOX, icon = MochyIconName.Cloud,
                title = if (envLocked) "独立沙箱" else "工作区", lampState = null, os = "", arch = "",
                subtitle = if (envLocked) "临时环境" else "云端虚拟环境",
                online = true, focused = focusMachine == null && focusWorld == null, removable = false,
            ),
        )
    }
}

internal fun buildAvailableEnvRows(
    sandboxes: List<SandboxEnvironment>,
    pairedMachines: List<PairedMachine>,
    branchEnv: BranchEnvironmentState,
): List<EnvRowModel> = buildList {
    val mountedMachines = branchEnv.mountedMachineIds.toSet()
    val mountedWorlds = branchEnv.mountedWorlds.mapTo(HashSet()) { it.worldId }
    for (m in pairedMachines) {
        if (m.id in mountedMachines) continue
        add(
            EnvRowModel(
                key = "add:machine:${m.id}", id = m.id, kind = EnvRowKind.MACHINE, icon = MochyIconName.Laptop,
                title = m.effectiveDisplayName, lampState = if (m.online) StatusLampState.Ok else StatusLampState.Offline,
                os = m.os, arch = m.arch, subtitle = if (m.isLocalHost) "本机" else if (m.online) "在线" else "离线",
                online = m.online, focused = false, removable = false,
            ),
        )
    }
    for (sb in sandboxes) {
        if (sb.isEphemeral || sb.id in mountedWorlds) continue
        add(
            EnvRowModel(
                key = "add:world:${sb.id}", id = sb.id, kind = EnvRowKind.WORLD, icon = MochyIconName.Server,
                title = sb.effectiveDisplayName, lampState = sandboxStatusLamp(sb.state),
                os = "", arch = "", subtitle = if (sb.isDefault) "默认虚拟环境" else "虚拟环境",
                online = true, focused = false, removable = false,
            ),
        )
    }
}

internal fun resolveEnvironmentTileSummary(
    sandboxes: List<SandboxEnvironment>,
    pairedMachines: List<PairedMachine>,
    branchEnv: BranchEnvironmentState,
    hasSandbox: Boolean,
): Pair<String, StatusLampState?> {
    branchEnv.focusMachineId?.let { mid ->
        val m = pairedMachines.firstOrNull { it.id == mid }
        val label = m?.effectiveDisplayName ?: mid
        val lamp = if (m?.online != false) StatusLampState.Ok else StatusLampState.Offline
        return label to lamp
    }
    branchEnv.focusWorldId?.let { wid ->
        val world = branchEnv.mountedWorlds.firstOrNull { it.worldId == wid }
        val sb = sandboxes.firstOrNull { it.id == wid }
        val focusName = (branchEnv.focus as? BranchFocusTarget.Sandbox)?.name
        val label = world?.name?.takeIf { it.isNotBlank() } ?: focusName?.takeIf { it.isNotBlank() } ?: sb?.effectiveDisplayName ?: "工作区"
        return label to sb?.let { sandboxStatusLamp(it.state) }
    }
    return if (hasSandbox) (if (branchEnv.envLocked) "独立沙箱" else "工作区") to null else "未挂载" to null
}

private fun sandboxStatusLamp(state: SandboxRuntimeState): StatusLampState = when (state) {
    SandboxRuntimeState.RUNNING -> StatusLampState.Ok
    SandboxRuntimeState.STARTING -> StatusLampState.Run
    SandboxRuntimeState.SLEEPING -> StatusLampState.Warn
    SandboxRuntimeState.STOPPING, SandboxRuntimeState.DESTROYED -> StatusLampState.Offline
}
