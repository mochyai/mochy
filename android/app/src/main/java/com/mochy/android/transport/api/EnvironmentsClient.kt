package com.mochy.android.transport.api

import com.mochy.android.domain.workspace.MachinePairingPreview
import com.mochy.android.domain.workspace.PairedMachine
import com.mochy.android.domain.workspace.PortPreviewEntry
import com.mochy.android.domain.workspace.RemoteFileEntry
import com.mochy.android.domain.workspace.SandboxEnvironment
import com.mochy.android.domain.workspace.WorldBusyConflict
import com.mochy.android.transport.http.ApiError
import com.mochy.android.transport.http.HTTPClient
import com.mochy.android.transport.http.HttpRequestSpec
import java.io.ByteArrayOutputStream
import java.nio.charset.StandardCharsets
import java.util.UUID
import kotlinx.serialization.encodeToString

data class EnvironmentsCatalog(
    val sandboxes: List<SandboxEnvironment>,
    val machines: List<PairedMachine>,
)

sealed interface EnvironmentLifecycleResult {
    data class Success(val environment: SandboxEnvironment? = null) : EnvironmentLifecycleResult

    data class Busy(val conflict: WorldBusyConflict) : EnvironmentLifecycleResult
}

data class RemoteFileListPage(
    val currentPath: String,
    val parentPath: String,
    val entries: List<RemoteFileEntry>,
    val nextCursor: String? = null,
    val truncated: Boolean = false,
)

data class PreviewOpenTicket(
    val url: String,
    val expiresAt: String,
)

/**
 * Sandboxes, paired machines, lifecycle actions (with HTTP 409 `world_busy` conflict decoding),
 * machine pairing, remote filesystem browsing/transfers, and port preview open-tickets client.
 */
class EnvironmentsClient(
    private val httpClient: HTTPClient,
) {
    suspend fun fetchEnvironmentsCatalog(): EnvironmentsCatalog {
        val raw = httpClient.getText(path = "/api/environments")
        val items = httpClient.decodeJson<List<EnvDetailWire>>(raw, "environments list")
        val sandboxes = mutableListOf<SandboxEnvironment>()
        val machines = mutableListOf<PairedMachine>()
        for (item in items) {
            if (item.kind == "user_machine") {
                machines += item.toPairedMachine()
            } else {
                sandboxes += item.toSandboxEnvironment()
            }
        }
        return EnvironmentsCatalog(sandboxes = sandboxes, machines = machines)
    }

    suspend fun listSandboxes(): List<SandboxEnvironment> =
        fetchEnvironmentsCatalog().sandboxes

    suspend fun listPairedMachines(): List<PairedMachine> {
        val raw = httpClient.getText(path = "/api/machines")
        val wire = httpClient.decodeJson<MachinesListWire>(raw, "paired machines")
        return wire.machines.map { it.toDomain() }
    }

    suspend fun wakeEnvironment(envId: String): EnvironmentLifecycleResult = runLifecycleCall {
        val raw = httpClient.postJsonText("/api/environments/${encodePathSegment(envId)}/wake", "{}")
        httpClient.decodeJson<EnvDetailWire>(raw, "wake environment").toSandboxEnvironment()
    }

    suspend fun sleepEnvironment(envId: String): EnvironmentLifecycleResult = runLifecycleCall {
        val raw = httpClient.postJsonText("/api/environments/${encodePathSegment(envId)}/sleep", "{}")
        httpClient.decodeJson<EnvDetailWire>(raw, "sleep environment").toSandboxEnvironment()
    }

    suspend fun resetOrDeleteEnvironment(envId: String, confirm: Boolean = true): EnvironmentLifecycleResult =
        runLifecycleCall {
            httpClient.deleteText(
                path = "/api/environments/${encodePathSegment(envId)}",
                query = mapOf("confirm" to if (confirm) "true" else null),
            )
            null
        }

    suspend fun renameEnvironment(envId: String, name: String): SandboxEnvironment {
        val body = httpClient.json.encodeToString(NamePatchWire(name = name.trim()))
        val raw = httpClient.patchJsonText(
            path = "/api/environments/${encodePathSegment(envId)}",
            jsonBody = body,
        )
        return httpClient.decodeJson<EnvDetailWire>(raw, "rename environment").toSandboxEnvironment()
    }

    suspend fun renameMachine(machineId: String, name: String): PairedMachine {
        val body = httpClient.json.encodeToString(NamePatchWire(name = name.trim()))
        val raw = httpClient.patchJsonText(
            path = "/api/machines/${encodePathSegment(machineId)}",
            jsonBody = body,
        )
        return httpClient.decodeJson<MachineViewWire>(raw, "rename machine").toDomain()
    }

    suspend fun unpairMachine(machineId: String) {
        httpClient.deleteText(path = "/api/machines/${encodePathSegment(machineId)}")
    }

    suspend fun fetchInstallDownloadUrl(): String {
        val raw = httpClient.getText(path = "/api/machines/install")
        return httpClient.decodeJson<InstallUrlWire>(raw, "machine install url").downloadUrl
    }

    suspend fun previewMachinePairing(
        code: String? = null,
        token: String? = null,
    ): MachinePairingPreview {
        val trimmedCode = code?.trim().orEmpty()
        val path = if (trimmedCode.isNotEmpty()) {
            "/api/machines/pair/${encodePathSegment(trimmedCode)}"
        } else {
            "/api/machines/pair"
        }
        val raw = httpClient.getText(
            path = path,
            query = mapOf("token" to token?.takeIf { it.isNotBlank() }),
        )
        val wire = httpClient.decodeJson<PairPreviewWire>(raw, "machine pairing preview")
        return MachinePairingPreview(
            code = wire.code,
            hostname = wire.hostname,
            os = wire.os,
            arch = wire.arch,
            fingerprint = wire.fingerprint,
            clientVersion = wire.clientVersion,
            expiresAt = wire.expiresAt,
            command = wire.command,
        )
    }

    suspend fun confirmMachinePairing(
        code: String? = null,
        token: String? = null,
        name: String = "",
    ) {
        val body = httpClient.json.encodeToString(
            PairConfirmWire(
                code = code?.trim().orEmpty(),
                token = token?.trim().orEmpty(),
                name = name.trim(),
            ),
        )
        httpClient.postJsonText(path = "/api/machines/pair/confirm", jsonBody = body)
    }

    suspend fun browseFiles(
        envId: String,
        path: String = "/",
        limit: Int = 100,
        cursor: String? = null,
    ): RemoteFileListPage {
        val raw = httpClient.getText(
            path = "/api/environments/${encodePathSegment(envId)}/files",
            query = mapOf(
                "path" to path,
                "limit" to limit.toString(),
                "cursor" to cursor?.takeIf { it.isNotBlank() },
            ),
        )
        val wire = httpClient.decodeJson<EnvFileListWire>(raw, "environment file list")
        return RemoteFileListPage(
            currentPath = wire.currentPath,
            parentPath = wire.parentPath,
            entries = wire.entries.map { e ->
                RemoteFileEntry(
                    name = e.name,
                    path = e.path,
                    isDir = e.isDir,
                    sizeBytes = e.size,
                    modTime = e.modifiedAt,
                )
            },
            nextCursor = wire.nextCursor.takeIf { it.isNotBlank() },
            truncated = wire.truncated,
        )
    }

    suspend fun readFileBytes(
        envId: String,
        path: String,
        download: Boolean = false,
        rangeHeader: String? = null,
    ): ByteArray {
        val resp = httpClient.executeRaw(
            HttpRequestSpec(
                method = "GET",
                path = "/api/environments/${encodePathSegment(envId)}/files/content",
                query = mapOf("path" to path, "download" to if (download) "1" else null),
                headers = if (rangeHeader != null) mapOf("Range" to rangeHeader) else emptyMap(),
                requiresAuth = true,
            ),
        )
        return resp.bytes
    }

    suspend fun writeFileBytes(
        envId: String,
        filename: String,
        bytes: ByteArray,
        contentType: String = "application/octet-stream",
    ): RemoteFileEntry {
        val boundary = "MochyBoundary-${UUID.randomUUID()}"
        val safeName = filename.replace("\"", "_")
        val out = ByteArrayOutputStream()
        val header = "--$boundary\r\n" +
            "Content-Disposition: form-data; name=\"file\"; filename=\"$safeName\"\r\n" +
            "Content-Type: $contentType\r\n\r\n"
        out.write(header.toByteArray(StandardCharsets.UTF_8))
        out.write(bytes)
        out.write("\r\n--$boundary--\r\n".toByteArray(StandardCharsets.UTF_8))
        val resp = httpClient.executeRaw(
            HttpRequestSpec(
                method = "POST",
                path = "/api/environments/${encodePathSegment(envId)}/files",
                rawBody = out.toByteArray(),
                contentType = "multipart/form-data; boundary=$boundary",
                requiresAuth = true,
            ),
        )
        val wire = httpClient.decodeJson<EnvUploadResponseWire>(resp.bodyText, "environment upload")
        return RemoteFileEntry(
            name = wire.meta.name.ifBlank { filename },
            path = wire.meta.path,
            isDir = false,
            sizeBytes = wire.meta.size,
        )
    }

    suspend fun deleteRemoteFile(envId: String, path: String) {
        httpClient.deleteText(
            path = "/api/environments/${encodePathSegment(envId)}/files",
            query = mapOf("path" to path),
        )
    }

    suspend fun listPortPreviews(
        envId: String? = null,
        isLocalHost: Boolean = false,
    ): List<PortPreviewEntry> {
        val path = if (envId.isNullOrBlank()) {
            "/api/environments/previews"
        } else {
            "/api/environments/${encodePathSegment(envId)}/previews"
        }
        val raw = httpClient.getText(
            path = path,
            query = mapOf("target_kind" to if (isLocalHost) "local_host" else null),
        )
        val items = httpClient.decodeJson<List<PreviewWire>>(raw, "port previews")
        return items.map { it.toDomain() }
    }

    suspend fun createPortPreview(
        envId: String,
        port: Int,
        initialPath: String = "/",
        title: String = "",
        targetKind: String = "sandbox",
    ): PortPreviewEntry {
        val body = httpClient.json.encodeToString(
            CreatePreviewWire(targetKind = targetKind, port = port, initialPath = initialPath, title = title),
        )
        val raw = httpClient.postJsonText(
            path = "/api/environments/${encodePathSegment(envId)}/previews",
            jsonBody = body,
        )
        return httpClient.decodeJson<PreviewWire>(raw, "created port preview").toDomain()
    }

    suspend fun revokePortPreview(previewId: String) {
        httpClient.deleteText(path = "/api/environments/previews/${encodePathSegment(previewId)}")
    }

    suspend fun resolvePreviewOpenTicket(previewId: String): PreviewOpenTicket {
        val raw = httpClient.postJsonText(
            path = "/api/environments/previews/${encodePathSegment(previewId)}/open-ticket",
            jsonBody = "{}",
        )
        val wire = httpClient.decodeJson<OpenTicketWire>(raw, "preview open ticket")
        return PreviewOpenTicket(url = wire.url, expiresAt = wire.expiresAt)
    }

    private suspend fun runLifecycleCall(
        block: suspend () -> SandboxEnvironment?,
    ): EnvironmentLifecycleResult = try {
        EnvironmentLifecycleResult.Success(block())
    } catch (e: ApiError.Http) {
        val conflict = httpClient.parseWorldBusyConflict(e)
        if (conflict != null) EnvironmentLifecycleResult.Busy(conflict) else throw e
    }
}
