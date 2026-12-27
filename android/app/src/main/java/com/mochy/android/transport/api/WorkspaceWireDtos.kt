package com.mochy.android.transport.api

import com.mochy.android.domain.workspace.CloudSpaceEntry
import com.mochy.android.domain.workspace.CloudSpaceSessionTreeRef
import com.mochy.android.domain.workspace.EnvironmentKind
import com.mochy.android.domain.workspace.PairedMachine
import com.mochy.android.domain.workspace.PortPreviewEntry
import com.mochy.android.domain.workspace.SandboxEnvironment
import com.mochy.android.domain.workspace.SandboxRuntimeState
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Serializable
internal data class CloudSpaceFileWire(
    val id: String = "",
    @SerialName("file_id") val fileId: String? = null,
    val name: String = "",
    val path: String = "",
    @SerialName("is_dir") val isDir: Boolean = false,
    val size: Long = 0L,
    @SerialName("size_bytes") val sizeBytes: Long? = null,
    @SerialName("content_type") val contentType: String = "",
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("updated_at") val updatedAt: String? = null,
    @SerialName("session_tree") val sessionTree: String? = null,
    @SerialName("session_title") val sessionTitle: String? = null,
) {
    fun toDomain(): CloudSpaceEntry = CloudSpaceEntry(
        id = id,
        name = name,
        path = path,
        isDir = isDir,
        sizeBytes = sizeBytes ?: size,
        contentType = contentType,
        updatedAt = updatedAt ?: createdAt,
        sessionTree = sessionTree?.takeIf { it.isNotBlank() }?.let { treeId ->
            CloudSpaceSessionTreeRef(treeId = treeId, title = sessionTitle.orEmpty())
        },
    )
}

@Serializable
internal data class CloudSpaceListWire(
    val files: List<CloudSpaceFileWire> = emptyList(),
    val total: Int = 0,
    val limit: Int = 20,
    val offset: Int = 0,
    @SerialName("current_path") val currentPath: String = "",
)

@Serializable
internal data class FolderCreateWire(val path: String)

@Serializable
internal data class MoveEntryWire(@SerialName("dest_path") val destPath: String)

@Serializable
internal data class MoveFolderResponseWire(val folder: CloudSpaceFileWire = CloudSpaceFileWire())

@Serializable
internal data class UploadPlanItemWire(
    val rel: String = "",
    val status: String = "",
    @SerialName("object_id") val objectId: String? = null,
    @SerialName("upload_url") val uploadUrl: String? = null,
    val headers: Map<String, String> = emptyMap(),
)

@Serializable
internal data class UploadPlanResponseWire(
    val files: List<UploadPlanItemWire> = emptyList(),
    val items: List<UploadPlanItemWire> = emptyList(),
)

@Serializable
internal data class CommitResponseWire(val files: List<CloudSpaceFileWire> = emptyList())

@Serializable
internal data class DownloadUrlWire(
    val url: String = "",
    @SerialName("expires_in") val expiresIn: Int = 0,
    val mode: String = "proxy",
    val size: Long = 0L,
    @SerialName("content_type") val contentType: String = "application/octet-stream",
)

@Serializable
internal data class SessionReferenceWire(
    @SerialName("branch_id") val branchId: String = "",
    val title: String = "",
)

@Serializable
internal data class SessionReferencesWire(val references: List<SessionReferenceWire> = emptyList())

@Serializable
internal data class EnvDetailWire(
    val id: String = "",
    @SerialName("world_id") val worldId: String = "",
    val kind: String = "container",
    val persistent: Boolean = false,
    @SerialName("is_default") val isDefault: Boolean = false,
    val profile: String = "default",
    @SerialName("capability_tier") val capabilityTier: String = "standard",
    @SerialName("cpu_cores") val cpuCores: Double? = null,
    @SerialName("memory_bytes") val memoryBytes: Long? = null,
    @SerialName("startup_cmd") val startupCmd: String = "",
    val state: String = "running",
    @SerialName("work_dir") val workDir: String = "",
    @SerialName("machine_preview") val machinePreview: Boolean = false,
    @SerialName("source_branch_id") val sourceBranchId: String? = null,
    @SerialName("source_title") val sourceTitle: String? = null,
    @SerialName("idle_sleep_at") val idleSleepAt: Long? = null,
    @SerialName("auto_destroy_at") val autoDestroyAt: Long? = null,
    @SerialName("active_holds") val activeHolds: List<String> = emptyList(),
    val name: String = "",
    val os: String = "",
    val arch: String = "",
    val hostname: String = "",
) {
    fun toSandboxEnvironment(): SandboxEnvironment = SandboxEnvironment(
        id = worldId.ifBlank { id },
        name = name,
        kind = if (persistent) EnvironmentKind.WORKSPACE else EnvironmentKind.EPHEMERAL,
        state = when (state.lowercase()) {
            "running" -> SandboxRuntimeState.RUNNING
            "sleeping", "stopped", "exited" -> SandboxRuntimeState.SLEEPING
            "starting", "waking" -> SandboxRuntimeState.STARTING
            "stopping" -> SandboxRuntimeState.STOPPING
            else -> SandboxRuntimeState.DESTROYED
        },
        isDefault = isDefault,
        capabilityTier = capabilityTier,
        profile = profile,
        cpuCores = cpuCores?.toInt()?.takeIf { it > 0 },
        memoryMib = memoryBytes?.takeIf { it > 0L }?.let { (it / (1024L * 1024L)).toInt() },
        startupCmd = startupCmd,
        sleepAtMs = parseEpochSecondsOrMs(idleSleepAt),
        cleanupAtMs = parseEpochSecondsOrMs(autoDestroyAt),
        sourceBranchId = sourceBranchId,
        sourceTitle = sourceTitle,
        activeHolds = activeHolds,
    )

    fun toPairedMachine(): PairedMachine = PairedMachine(
        id = id,
        name = name,
        hostname = hostname,
        os = os,
        arch = arch,
        online = state.equals("running", ignoreCase = true),
        workDir = workDir,
        machinePreview = machinePreview,
    )
}

@Serializable
internal data class MachineViewWire(
    val id: String = "",
    val name: String = "",
    val hostname: String = "",
    val os: String = "",
    val arch: String = "",
    val online: Boolean = false,
    @SerialName("last_seen_at") val lastSeenAt: String? = null,
    val fingerprint: String = "",
) {
    fun toDomain(): PairedMachine = PairedMachine(
        id = id,
        name = name,
        hostname = hostname,
        os = os,
        arch = arch,
        online = online,
        lastSeenAtMs = parseIso8601ToEpochMs(lastSeenAt),
        fingerprint = fingerprint,
    )
}

@Serializable
internal data class MachinesListWire(val machines: List<MachineViewWire> = emptyList())

@Serializable
internal data class NamePatchWire(val name: String)

@Serializable
internal data class InstallUrlWire(@SerialName("download_url") val downloadUrl: String = "")

@Serializable
internal data class PairPreviewWire(
    val code: String = "",
    val hostname: String = "",
    val os: String = "",
    val arch: String = "",
    val fingerprint: String = "",
    @SerialName("client_version") val clientVersion: String = "",
    @SerialName("expires_at") val expiresAt: String = "",
    val command: String? = null,
)

@Serializable
internal data class PairConfirmWire(val code: String = "", val token: String = "", val name: String = "")

@Serializable
internal data class EnvFileEntryWire(
    val name: String = "",
    val path: String = "",
    @SerialName("is_dir") val isDir: Boolean = false,
    val size: Long = 0L,
    @SerialName("modified_at") val modifiedAt: String = "",
)

@Serializable
internal data class EnvFileListWire(
    @SerialName("current_path") val currentPath: String = "/",
    @SerialName("parent_path") val parentPath: String = "",
    val entries: List<EnvFileEntryWire> = emptyList(),
    @SerialName("next_cursor") val nextCursor: String = "",
    val truncated: Boolean = false,
)

@Serializable
internal data class EnvUploadMetaWire(val name: String = "", val path: String = "", val size: Long = 0L)

@Serializable
internal data class EnvUploadResponseWire(val meta: EnvUploadMetaWire = EnvUploadMetaWire())

@Serializable
internal data class PreviewWire(
    val id: String = "",
    @SerialName("target_kind") val targetKind: String = "sandbox",
    @SerialName("world_id") val worldId: String = "",
    @SerialName("machine_id") val machineId: String = "",
    val port: Int = 0,
    @SerialName("initial_path") val initialPath: String = "/",
    val title: String = "",
    @SerialName("expires_at") val expiresAt: String = "",
) {
    fun toDomain(): PortPreviewEntry = PortPreviewEntry(
        id = id,
        targetId = worldId.ifBlank { machineId },
        targetKind = targetKind,
        port = port,
        initialPath = initialPath,
        title = title,
        expiresAtMs = parseIso8601ToEpochMs(expiresAt),
    )
}

@Serializable
internal data class CreatePreviewWire(
    @SerialName("target_kind") val targetKind: String,
    val port: Int,
    @SerialName("initial_path") val initialPath: String = "/",
    val title: String = "",
)

@Serializable
internal data class OpenTicketWire(
    val url: String = "",
    @SerialName("expires_at") val expiresAt: String = "",
)
