package com.mochy.android.domain.workspace

import java.util.Locale
import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull

data class BranchMachineMount(
    val machineId: String,
    val attachedAt: String? = null,
)

data class BranchWorldMount(
    val worldId: String,
    val name: String? = null,
    val lifecycle: String? = null,
)

sealed interface BranchFocusTarget {
    data object None : BranchFocusTarget

    data class Machine(val machineId: String) : BranchFocusTarget

    data class Sandbox(
        val worldId: String = "",
        val name: String? = null,
    ) : BranchFocusTarget
}

data class BranchEnvironmentState(
    val branchId: String = "",
    val treeId: String = "",
    val trust: String = "personal",
    val envLocked: Boolean = false,
    val focus: BranchFocusTarget = BranchFocusTarget.None,
    val mounts: List<BranchMachineMount> = emptyList(),
    val mountedWorlds: List<BranchWorldMount> = emptyList(),
    val unmountedMachines: List<String> = emptyList(),
) {
    val focusMachineId: String?
        get() = (focus as? BranchFocusTarget.Machine)?.machineId?.takeIf { it.isNotBlank() }

    val focusWorldId: String?
        get() = (focus as? BranchFocusTarget.Sandbox)?.worldId?.takeIf { it.isNotBlank() }

    val mountedMachineIds: List<String>
        get() = mounts.map { it.machineId }
}

data class InitialBranchFocus(
    val kind: String,
    val machineId: String? = null,
    val worldId: String? = null,
)

data class InitialBranchEnvironment(
    val machineIds: List<String> = emptyList(),
    val worldIds: List<String> = emptyList(),
    val unmountedMachineIds: List<String> = emptyList(),
    val focus: InitialBranchFocus? = null,
)

sealed interface StreamEnvironmentFocus {
    data class Machine(val machineId: String) : StreamEnvironmentFocus

    data class Sandbox(
        val worldId: String,
        val name: String? = null,
    ) : StreamEnvironmentFocus
}

data class DraftBranchEnvironment(
    val edited: Boolean = false,
    val mountedMachineIds: List<String> = emptyList(),
    val mountedWorlds: List<BranchWorldMount> = emptyList(),
    val unmountedMachineIds: List<String> = emptyList(),
    val focus: BranchFocusTarget = BranchFocusTarget.None,
) {
    fun resolveEffective(
        defaultMachineId: String,
        envLocked: Boolean,
        onlineMachineIds: Set<String>? = null,
    ): BranchEnvironmentState {
        if (edited) {
            return BranchEnvironmentState(
                trust = if (envLocked) "isolated" else "personal",
                envLocked = envLocked,
                focus = focus,
                mounts = mountedMachineIds.map { BranchMachineMount(it) },
                mountedWorlds = mountedWorlds,
                unmountedMachines = unmountedMachineIds,
            )
        }
        if (envLocked || defaultMachineId.isBlank()) {
            return BranchEnvironmentState(
                trust = if (envLocked) "isolated" else "personal",
                envLocked = envLocked,
                focus = BranchFocusTarget.None,
            )
        }
        val defOnline = onlineMachineIds == null || defaultMachineId in onlineMachineIds
        return BranchEnvironmentState(
            trust = "personal",
            envLocked = false,
            focus = if (defOnline) BranchFocusTarget.Machine(defaultMachineId) else BranchFocusTarget.None,
            mounts = listOf(BranchMachineMount(defaultMachineId)),
        )
    }

    private fun materialize(defaultMachineId: String, envLocked: Boolean): DraftBranchEnvironment {
        if (edited) return this
        val seed = resolveEffective(defaultMachineId, envLocked)
        return DraftBranchEnvironment(
            edited = true,
            mountedMachineIds = seed.mountedMachineIds,
            mountedWorlds = seed.mountedWorlds,
            unmountedMachineIds = emptyList(),
            focus = seed.focus,
        )
    }

    fun mountMachine(
        machineId: String,
        online: Boolean,
        defaultMachineId: String,
        hasSandbox: Boolean,
        envLocked: Boolean,
    ): DraftBranchEnvironment {
        val cur = materialize(defaultMachineId, envLocked)
        val hadFocus = hasActiveFocus(cur.mountedMachineIds, cur.mountedWorlds, cur.focus, hasSandbox)
        val nextIds = (cur.mountedMachineIds + machineId).distinct()
        val nextUnmounted = cur.unmountedMachineIds.filterNot { it == machineId }
        val nextFocus = if (!hadFocus && online) BranchFocusTarget.Machine(machineId) else cur.focus
        return cur.copy(
            mountedMachineIds = nextIds,
            unmountedMachineIds = nextUnmounted,
            focus = nextFocus,
        )
    }

    fun unmountMachine(
        machineId: String,
        onlineMachineIds: Set<String>,
        defaultMachineId: String,
        envLocked: Boolean,
    ): DraftBranchEnvironment {
        val cur = materialize(defaultMachineId, envLocked)
        val nextIds = cur.mountedMachineIds.filterNot { it == machineId }
        val nextUnmounted = (cur.unmountedMachineIds + machineId).distinct()
        val nextFocus = if ((cur.focus as? BranchFocusTarget.Machine)?.machineId == machineId) {
            fallbackFocus(nextIds, onlineMachineIds, cur.mountedWorlds)
        } else {
            cur.focus
        }
        return cur.copy(
            mountedMachineIds = nextIds,
            unmountedMachineIds = nextUnmounted,
            focus = nextFocus,
        )
    }

    fun mountWorld(
        world: BranchWorldMount,
        defaultMachineId: String,
        hasSandbox: Boolean,
        envLocked: Boolean,
    ): DraftBranchEnvironment {
        val cur = materialize(defaultMachineId, envLocked)
        if (cur.mountedWorlds.any { it.worldId == world.worldId }) return cur
        val hadFocus = hasActiveFocus(cur.mountedMachineIds, cur.mountedWorlds, cur.focus, hasSandbox)
        val replacingBaseSandbox = cur.mountedWorlds.isEmpty() && isImplicitBaseSandboxFocus(cur.focus)
        val nextFocus = if (!hadFocus || replacingBaseSandbox) {
            BranchFocusTarget.Sandbox(worldId = world.worldId, name = world.name)
        } else {
            cur.focus
        }
        return cur.copy(
            mountedWorlds = cur.mountedWorlds + world,
            focus = nextFocus,
        )
    }

    fun unmountWorld(
        worldId: String,
        onlineMachineIds: Set<String>,
        defaultMachineId: String,
        envLocked: Boolean,
    ): DraftBranchEnvironment {
        val cur = materialize(defaultMachineId, envLocked)
        val nextWorlds = cur.mountedWorlds.filterNot { it.worldId == worldId }
        val nextFocus = if ((cur.focus as? BranchFocusTarget.Sandbox)?.worldId == worldId) {
            fallbackFocus(cur.mountedMachineIds, onlineMachineIds, nextWorlds)
        } else {
            cur.focus
        }
        return cur.copy(
            mountedWorlds = nextWorlds,
            focus = nextFocus,
        )
    }

    fun switchFocus(
        target: BranchFocusTarget,
        defaultMachineId: String,
        envLocked: Boolean,
    ): DraftBranchEnvironment {
        val cur = materialize(defaultMachineId, envLocked)
        if (target is BranchFocusTarget.Machine && target.machineId !in cur.mountedMachineIds) {
            return cur
        }
        return cur.copy(focus = target)
    }

    fun toInitialEnvironment(
        defaultMachineId: String,
        envLocked: Boolean,
        onlineMachineIds: Set<String>? = null,
    ): InitialBranchEnvironment? {
        if (!edited) {
            if (envLocked || defaultMachineId.isBlank()) return null
            val defOnline = onlineMachineIds == null || defaultMachineId in onlineMachineIds
            return InitialBranchEnvironment(
                machineIds = listOf(defaultMachineId),
                focus = if (defOnline) InitialBranchFocus(kind = "machine", machineId = defaultMachineId) else InitialBranchFocus(kind = "none"),
            )
        }
        val focusReq = when (val f = focus) {
            is BranchFocusTarget.Machine -> if (f.machineId in mountedMachineIds) {
                InitialBranchFocus(kind = "machine", machineId = f.machineId)
            } else {
                InitialBranchFocus(kind = "none")
            }
            is BranchFocusTarget.Sandbox -> if (f.worldId.isNotBlank()) {
                InitialBranchFocus(kind = "sandbox", worldId = f.worldId)
            } else {
                InitialBranchFocus(kind = "none")
            }
            BranchFocusTarget.None -> InitialBranchFocus(kind = "none")
        }
        return InitialBranchEnvironment(
            machineIds = mountedMachineIds,
            worldIds = mountedWorlds.map { it.worldId },
            unmountedMachineIds = unmountedMachineIds,
            focus = focusReq,
        )
    }

    fun toCommittedBranchEnv(
        branchId: String,
        treeId: String,
        envLocked: Boolean,
        env: InitialBranchEnvironment?,
    ): BranchEnvironmentState {
        val worldMeta = mountedWorlds.associateBy { it.worldId }
        val committedWorlds = (env?.worldIds ?: emptyList()).map { wid ->
            worldMeta[wid] ?: BranchWorldMount(worldId = wid, lifecycle = "persistent_workspace")
        }
        val committedFocus = when (env?.focus?.kind) {
            "machine" -> env.focus.machineId?.takeIf { it.isNotBlank() }?.let { BranchFocusTarget.Machine(it) }
                ?: BranchFocusTarget.None
            "sandbox" -> {
                val wid = env.focus.worldId.orEmpty()
                BranchFocusTarget.Sandbox(worldId = wid, name = worldMeta[wid]?.name)
            }
            else -> BranchFocusTarget.None
        }
        return BranchEnvironmentState(
            branchId = branchId,
            treeId = treeId,
            trust = if (envLocked) "isolated" else "personal",
            envLocked = envLocked,
            focus = committedFocus,
            mounts = (env?.machineIds ?: emptyList()).map { BranchMachineMount(it) },
            mountedWorlds = committedWorlds,
            unmountedMachines = env?.unmountedMachineIds ?: emptyList(),
        )
    }

    private fun fallbackFocus(
        machines: List<String>,
        onlineMachineIds: Set<String>,
        worlds: List<BranchWorldMount>,
    ): BranchFocusTarget {
        val onlineMachine = machines.firstOrNull { it in onlineMachineIds }
        return when {
            onlineMachine != null -> BranchFocusTarget.Machine(onlineMachine)
            worlds.isNotEmpty() -> BranchFocusTarget.Sandbox(worlds.first().worldId, worlds.first().name)
            else -> BranchFocusTarget.None
        }
    }
}

fun isImplicitBaseSandboxFocus(focus: BranchFocusTarget): Boolean = when (focus) {
    BranchFocusTarget.None -> true
    is BranchFocusTarget.Sandbox -> focus.worldId.isBlank()
    is BranchFocusTarget.Machine -> false
}

fun hasActiveFocus(
    mountedMachineIds: List<String>,
    mountedWorlds: List<BranchWorldMount>,
    focus: BranchFocusTarget,
    hasSandbox: Boolean,
): Boolean = when (focus) {
    is BranchFocusTarget.Machine -> focus.machineId.isNotBlank() && focus.machineId in mountedMachineIds
    is BranchFocusTarget.Sandbox -> focus.worldId.isNotBlank() || (hasSandbox && mountedWorlds.isEmpty())
    BranchFocusTarget.None -> hasSandbox && mountedWorlds.isEmpty()
}

private val envFocusJson = Json { ignoreUnknownKeys = true; isLenient = true }

fun parseEnvironmentToolFocus(toolName: String, content: String): StreamEnvironmentFocus? {
    val normalized = toolName.replace(Regex("\\s+"), "").lowercase(Locale.ROOT)
    if (normalized != "environment" && normalized != "use_environment") return null
    val trimmed = content.trim()
    if (!trimmed.startsWith("{") || !trimmed.endsWith("}")) return null
    val obj = try {
        envFocusJson.parseToJsonElement(trimmed) as? JsonObject
    } catch (e: SerializationException) {
        null
    } catch (e: IllegalArgumentException) {
        null
    } ?: return null
    if (obj["error"] != null && (obj["error"] as? JsonPrimitive)?.contentOrNull?.isNotBlank() == true) {
        return null
    }
    val envId = (obj["environment_id"] as? JsonPrimitive)?.contentOrNull?.trim().orEmpty()
    if (envId.isEmpty()) return null
    val info = obj["info"] as? JsonObject ?: return null
    val infoType = (info["type"] as? JsonPrimitive)?.contentOrNull.orEmpty()
    if (infoType == "user_machine") {
        return StreamEnvironmentFocus.Machine(envId)
    }
    val meta = info["meta"] as? JsonObject
    val name = (meta?.get("name") as? JsonPrimitive)?.contentOrNull?.trim()?.takeIf { it.isNotEmpty() }
    return StreamEnvironmentFocus.Sandbox(worldId = envId, name = name)
}
