package com.mochy.android.domain.workspace

import java.util.Locale
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Serializable
enum class EnvironmentKind {
    @SerialName("machine")
    MACHINE,

    @SerialName("workspace")
    WORKSPACE,

    @SerialName("ephemeral")
    EPHEMERAL,
}

@Serializable
enum class SandboxRuntimeState {
    @SerialName("running")
    RUNNING,

    @SerialName("sleeping")
    SLEEPING,

    @SerialName("starting")
    STARTING,

    @SerialName("stopping")
    STOPPING,

    @SerialName("destroyed")
    DESTROYED,
}

enum class DeviceOsFamily {
    MACOS,
    WINDOWS,
    LINUX,
    DOCKER,
    UNKNOWN,
}

/**
 * Active hold reason returned in `409 world_busy` responses or sandbox `active_holds` (`ENV-01`, `ENV-04`).
 */
@Serializable
data class WorldBusyHoldInfo(
    val kind: String,
    val detail: String = "",
) {
    val chineseLabel: String
        get() = mapHoldKindToChinese(kind)

    companion object {
        fun mapHoldKindToChinese(kind: String): String = when (kind.trim().lowercase(Locale.ROOT)) {
            "run" -> "对话运行中"
            "bg_exec" -> "后台命令"
            "monitor_stream", "monitor_clock", "monitor" -> "Monitor 巡检"
            "terminal" -> "终端会话"
            "preview_ws", "preview" -> "端口预览"
            "io" -> "文件读写"
            else -> kind.ifBlank { "任务占用中" }
        }

        fun formatHoldSummary(holdKinds: List<String>): String =
            holdKinds.map { mapHoldKindToChinese(it) }.distinct().joinToString("、")
    }
}

/**
 * `409 world_busy` error envelope returned when sleeping a sandbox that still has active holds.
 */
@Serializable
data class WorldBusyConflict(
    val error: String = "world_busy",
    @SerialName("active_holds")
    val activeHolds: List<String> = emptyList(),
) {
    val chineseSummary: String
        get() = WorldBusyHoldInfo.formatHoldSummary(activeHolds)
}

/**
 * Paired desktop computer or deployment local host (`/api/machines`, `/api/environments`).
 */
@Serializable
data class PairedMachine(
    val id: String,
    val name: String = "",
    val hostname: String = "",
    val os: String = "",
    val arch: String = "",
    @SerialName("cpu_cores")
    val cpuCores: Int? = null,
    @SerialName("ram_bytes")
    val ramBytes: Long? = null,
    val online: Boolean = false,
    @SerialName("is_local_host")
    val isLocalHost: Boolean = false,
    @SerialName("is_default")
    val isDefault: Boolean = false,
    @SerialName("work_dir")
    val workDir: String = "",
    @SerialName("machine_preview")
    val machinePreview: Boolean = false,
    @SerialName("last_seen_at_ms")
    val lastSeenAtMs: Long? = null,
    val fingerprint: String = "",
) {
    val effectiveDisplayName: String
        get() = name.ifBlank { hostname.ifBlank { id } }

    val initialBrowseRoot: String
        get() = workDir.ifBlank { "/" }

    val osFamily: DeviceOsFamily
        get() = when (os.trim().lowercase(Locale.ROOT)) {
            "darwin", "macos", "mac", "osx" -> DeviceOsFamily.MACOS
            "windows", "win32", "win64" -> DeviceOsFamily.WINDOWS
            "linux", "ubuntu", "debian", "arch", "fedora" -> DeviceOsFamily.LINUX
            "docker", "container" -> DeviceOsFamily.DOCKER
            else -> DeviceOsFamily.UNKNOWN
        }

    val osArchBadgeLabel: String
        get() {
            val osLabel = when (osFamily) {
                DeviceOsFamily.MACOS -> "macOS"
                DeviceOsFamily.WINDOWS -> "Windows"
                DeviceOsFamily.LINUX -> "Linux"
                DeviceOsFamily.DOCKER -> "Docker"
                DeviceOsFamily.UNKNOWN -> os
            }
            return listOf(osLabel, arch).filter { it.isNotBlank() }.joinToString(" · ")
        }

    val hardwareSummary: String?
        get() {
            val cpuPart = cpuCores?.takeIf { it > 0 }?.let { "$it 核 CPU" }
            val ramPart = ramBytes?.takeIf { it > 0L }?.let { bytes ->
                val gib = bytes / (1024L * 1024L * 1024L)
                if (gib >= 1L) "$gib GiB 内存" else "${bytes / (1024L * 1024L)} MiB 内存"
            }
            return listOfNotNull(cpuPart, ramPart).takeIf { it.isNotEmpty() }?.joinToString(" · ")
        }
}

/**
 * Persistent cloud workspace or ephemeral conversation sandbox (`/api/environments`).
 */
@Serializable
data class SandboxEnvironment(
    val id: String,
    val name: String = "",
    val kind: EnvironmentKind = EnvironmentKind.WORKSPACE,
    val state: SandboxRuntimeState = SandboxRuntimeState.RUNNING,
    @SerialName("is_default")
    val isDefault: Boolean = false,
    @SerialName("capability_tier")
    val capabilityTier: String = "standard",
    val profile: String = "default",
    @SerialName("cpu_cores")
    val cpuCores: Int? = null,
    @SerialName("memory_mib")
    val memoryMib: Int? = null,
    @SerialName("startup_cmd")
    val startupCmd: String = "",
    @SerialName("sleep_at_ms")
    val sleepAtMs: Long? = null,
    @SerialName("cleanup_at_ms")
    val cleanupAtMs: Long? = null,
    @SerialName("source_branch_id")
    val sourceBranchId: String? = null,
    @SerialName("source_title")
    val sourceTitle: String? = null,
    @SerialName("active_holds")
    val activeHolds: List<String> = emptyList(),
) {
    val isEphemeral: Boolean
        get() = kind == EnvironmentKind.EPHEMERAL

    val hasActiveHolds: Boolean
        get() = activeHolds.isNotEmpty()

    val effectiveDisplayName: String
        get() = when {
            name.isNotBlank() -> name
            isEphemeral && !sourceTitle.isNullOrBlank() -> "临时沙箱 · $sourceTitle"
            isEphemeral -> "临时沙箱"
            id.length > 6 -> "工作区 · ${id.take(6)}"
            else -> "工作区"
        }

    val initialBrowseRoot: String
        get() = if (isEphemeral) "/tmp/work" else "/workspace"

    val quotaSummary: String?
        get() {
            val cpuPart = cpuCores?.takeIf { it > 0 }?.let { "$it 核 CPU" }
            val memPart = memoryMib?.takeIf { it > 0 }?.let { mib ->
                if (mib >= 1024 && mib % 1024 == 0) "${mib / 1024} GiB 内存" else "$mib MiB 内存"
            }
            return listOfNotNull(cpuPart, memPart).takeIf { it.isNotEmpty() }?.joinToString(" · ")
        }

    val activeHoldsChineseSummary: String
        get() = WorldBusyHoldInfo.formatHoldSummary(activeHolds)
}

/**
 * Remote file entry inside a sandbox or paired machine (`GET /api/environments/{id}/files`).
 */
@Serializable
data class RemoteFileEntry(
    val name: String,
    val path: String,
    @SerialName("is_dir")
    val isDir: Boolean = false,
    @SerialName("size_bytes")
    val sizeBytes: Long = 0L,
    @SerialName("mod_time")
    val modTime: String = "",
)

/**
 * Exposed HTTP port preview entry (`GET /api/environments/{id}/previews`).
 */
@Serializable
data class PortPreviewEntry(
    val id: String,
    @SerialName("target_id")
    val targetId: String,
    @SerialName("target_kind")
    val targetKind: String = "sandbox",
    val port: Int,
    @SerialName("initial_path")
    val initialPath: String = "/",
    val title: String = "",
    @SerialName("expires_at_ms")
    val expiresAtMs: Long? = null,
    val expired: Boolean = false,
) {
    val portPathChipLabel: String
        get() = ":$port${initialPath.ifBlank { "/" }}"
}

/**
 * Pure `ABCD-EFGH` 8-character machine pairing code formatter (`ENV-02`).
 */
object PairingCodeFormatter {
    const val RAW_CODE_LENGTH: Int = 8

    fun normalizeAndFormat(rawInput: String): String {
        val cleaned = buildString(RAW_CODE_LENGTH) {
            for (ch in rawInput) {
                val upper = ch.uppercaseChar()
                if (upper in 'A'..'Z' || upper in '0'..'9') {
                    append(upper)
                    if (length == RAW_CODE_LENGTH) break
                }
            }
        }
        return if (cleaned.length <= 4) {
            cleaned
        } else {
            cleaned.substring(0, 4) + "-" + cleaned.substring(4)
        }
    }

    fun isCompleteCode(rawOrFormatted: String): Boolean =
        normalizeAndFormat(rawOrFormatted).length == RAW_CODE_LENGTH + 1
}

/**
 * Verified remote computer preview returned by `GET /api/machines/pair/{code}` before confirmation.
 */
data class MachinePairingPreview(
    val code: String = "",
    val hostname: String,
    val os: String = "",
    val arch: String = "",
    val fingerprint: String = "",
    val clientVersion: String = "",
    val expiresAt: String = "",
    val command: String? = null,
)
