package com.mochy.android.transport.api

import com.mochy.android.domain.workspace.BranchEnvironmentState
import com.mochy.android.domain.workspace.BranchFocusTarget
import com.mochy.android.domain.workspace.BranchMachineMount
import com.mochy.android.domain.workspace.BranchWorldMount
import com.mochy.android.transport.http.ApiError
import com.mochy.android.transport.http.HTTPClient
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull

data class DefaultEnvironmentInfo(
    val machineId: String = "",
    val sandbox: Boolean = false,
)

/**
 * REST client for per-branch multi-mount / single-focus execution environments
 * (`/api/branches/{id}/environment`, `/mounts`, `/worlds`, `/focus`, `/lock`)
 * and default environment lookup (`GET /api/environment/default`).
 */
class BranchEnvironmentClient(
    private val httpClient: HTTPClient,
) {
    suspend fun fetchDefaultEnvironment(): DefaultEnvironmentInfo {
        val raw = try {
            httpClient.getText(path = "/api/environment/default")
        } catch (e: ApiError.Http) {
            if (e.isNotFound) return DefaultEnvironmentInfo()
            throw e
        }
        val wire = httpClient.decodeJson<DefaultEnvWire>(raw, "default environment")
        return DefaultEnvironmentInfo(
            machineId = wire.machineId.trim(),
            sandbox = wire.sandbox,
        )
    }

    suspend fun fetchBranchEnvironment(branchId: String): BranchEnvironmentState {
        val raw = httpClient.getText(path = "/api/branches/${encodePathSegment(branchId)}/environment")
        return parseBranchEnvironment(raw, branchId)
    }

    suspend fun mountMachine(branchId: String, machineId: String): BranchEnvironmentState {
        val body = httpClient.json.encodeToString(MountMachineBodyWire(machineId = machineId))
        val raw = httpClient.postJsonText(
            path = "/api/branches/${encodePathSegment(branchId)}/environment/mounts",
            jsonBody = body,
        )
        return resolveMutationSnapshot(raw, branchId)
    }

    suspend fun mountWorld(branchId: String, worldId: String): BranchEnvironmentState {
        val body = httpClient.json.encodeToString(MountWorldBodyWire(worldId = worldId))
        val raw = httpClient.postJsonText(
            path = "/api/branches/${encodePathSegment(branchId)}/environment/mounts",
            jsonBody = body,
        )
        return resolveMutationSnapshot(raw, branchId)
    }

    suspend fun unmountMachine(branchId: String, machineId: String): BranchEnvironmentState {
        val raw = httpClient.deleteText(
            path = "/api/branches/${encodePathSegment(branchId)}/environment/mounts/${encodePathSegment(machineId)}",
        )
        return resolveMutationSnapshot(raw, branchId)
    }

    suspend fun unmountWorld(branchId: String, worldId: String): BranchEnvironmentState {
        val raw = httpClient.deleteText(
            path = "/api/branches/${encodePathSegment(branchId)}/environment/world-mounts/${encodePathSegment(worldId)}",
        )
        return resolveMutationSnapshot(raw, branchId)
    }

    suspend fun putFocus(branchId: String, focus: BranchFocusTarget): BranchEnvironmentState {
        val wire = when (focus) {
            BranchFocusTarget.None -> PutFocusBodyWire(kind = "none")
            is BranchFocusTarget.Machine -> PutFocusBodyWire(kind = "machine", machineId = focus.machineId)
            is BranchFocusTarget.Sandbox -> PutFocusBodyWire(
                kind = "sandbox",
                worldId = focus.worldId.takeIf { it.isNotBlank() },
            )
        }
        val body = httpClient.json.encodeToString(wire)
        val raw = httpClient.putJsonText(
            path = "/api/branches/${encodePathSegment(branchId)}/environment/focus",
            jsonBody = body,
        )
        return resolveMutationSnapshot(raw, branchId)
    }

    suspend fun putEnvLock(branchId: String, locked: Boolean): BranchEnvironmentState {
        val body = httpClient.json.encodeToString(PutEnvLockBodyWire(locked = locked))
        val raw = httpClient.putJsonText(
            path = "/api/branches/${encodePathSegment(branchId)}/environment/lock",
            jsonBody = body,
        )
        return resolveMutationSnapshot(raw, branchId)
    }

    private suspend fun resolveMutationSnapshot(raw: String, branchId: String): BranchEnvironmentState =
        if (raw.isBlank()) fetchBranchEnvironment(branchId) else parseBranchEnvironment(raw, branchId)

    private fun parseBranchEnvironment(raw: String, fallbackBranchId: String): BranchEnvironmentState {
        val wire = httpClient.decodeJson<BranchEnvResponseWire>(raw, "branch environment")
        val worlds = wire.mountedWorlds.mapNotNull(::parseWorldMount)
        val focus = when (wire.focus?.kind) {
            "machine" -> wire.focus.machineId?.trim()?.takeIf { it.isNotEmpty() }
                ?.let { BranchFocusTarget.Machine(it) }
                ?: BranchFocusTarget.None
            "sandbox" -> BranchFocusTarget.Sandbox(
                worldId = wire.focus.worldId?.trim().orEmpty(),
                name = wire.focus.name?.trim()?.takeIf { it.isNotEmpty() },
            )
            else -> BranchFocusTarget.None
        }
        val locked = wire.envLocked ?: (wire.trust == "isolated")
        return BranchEnvironmentState(
            branchId = wire.branchId.ifBlank { fallbackBranchId },
            treeId = wire.treeId,
            trust = wire.trust.ifBlank { if (locked) "isolated" else "personal" },
            envLocked = locked,
            focus = focus,
            mounts = wire.mounts.mapNotNull { m ->
                m.machineId.trim().takeIf { it.isNotEmpty() }?.let {
                    BranchMachineMount(machineId = it, attachedAt = m.attachedAt)
                }
            },
            mountedWorlds = worlds,
            unmountedMachines = wire.unmountedMachines.filter { it.isNotBlank() },
        )
    }

    private fun parseWorldMount(element: JsonElement): BranchWorldMount? = when (element) {
        is JsonPrimitive -> element.contentOrNull?.trim()?.takeIf { it.isNotEmpty() }?.let {
            BranchWorldMount(worldId = it)
        }
        is JsonObject -> {
            val wid = element.str("world_id")?.trim().orEmpty()
            if (wid.isEmpty()) null
            else BranchWorldMount(
                worldId = wid,
                name = element.str("name")?.trim()?.takeIf { it.isNotEmpty() },
                lifecycle = element.str("lifecycle")?.trim()?.takeIf { it.isNotEmpty() },
            )
        }
        else -> null
    }
}

@Serializable
private data class DefaultEnvWire(
    @SerialName("machine_id") val machineId: String = "",
    val sandbox: Boolean = false,
)

@Serializable
private data class MountMachineBodyWire(
    @SerialName("machine_id") val machineId: String,
)

@Serializable
private data class MountWorldBodyWire(
    @SerialName("world_id") val worldId: String,
)

@Serializable
private data class PutFocusBodyWire(
    val kind: String,
    @SerialName("machine_id") val machineId: String? = null,
    @SerialName("world_id") val worldId: String? = null,
)

@Serializable
private data class PutEnvLockBodyWire(
    val locked: Boolean,
)

@Serializable
private data class BranchEnvMountWire(
    @SerialName("machine_id") val machineId: String = "",
    @SerialName("attached_at") val attachedAt: String? = null,
)

@Serializable
private data class BranchEnvFocusWire(
    val kind: String? = null,
    @SerialName("machine_id") val machineId: String? = null,
    @SerialName("world_id") val worldId: String? = null,
    val name: String? = null,
)

@Serializable
private data class BranchEnvResponseWire(
    @SerialName("branch_id") val branchId: String = "",
    @SerialName("tree_id") val treeId: String = "",
    val trust: String = "",
    @SerialName("env_locked") val envLocked: Boolean? = null,
    val focus: BranchEnvFocusWire? = null,
    val mounts: List<BranchEnvMountWire> = emptyList(),
    @SerialName("mounted_worlds") val mountedWorlds: List<JsonElement> = emptyList(),
    @SerialName("unmounted_machines") val unmountedMachines: List<String> = emptyList(),
)
