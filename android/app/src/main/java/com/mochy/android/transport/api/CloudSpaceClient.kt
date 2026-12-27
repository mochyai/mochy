package com.mochy.android.transport.api

import com.mochy.android.domain.workspace.BatchUploadCandidate
import com.mochy.android.domain.workspace.BatchUploadCommitRequest
import com.mochy.android.domain.workspace.BatchUploadPlanItem
import com.mochy.android.domain.workspace.BatchUploadPlanRequest
import com.mochy.android.domain.workspace.BatchUploadPlanResponse
import com.mochy.android.domain.workspace.CloudSpaceDeleteImpact
import com.mochy.android.domain.workspace.CloudSpaceEntry
import com.mochy.android.domain.workspace.CloudSpaceSessionReference
import com.mochy.android.domain.workspace.CloudSpaceUploadInput
import com.mochy.android.transport.http.ApiError
import com.mochy.android.transport.http.HTTPClient
import com.mochy.android.transport.http.HttpRequestSpec
import kotlinx.serialization.encodeToString

data class CloudSpaceDirectoryPage(
    val entries: List<CloudSpaceEntry>,
    val total: Int,
    val limit: Int,
    val offset: Int,
    val currentPath: String,
)

sealed interface CloudSpaceDeleteResult {
    data object Deleted : CloudSpaceDeleteResult

    data class ConflictImpactChanged(
        val impact: CloudSpaceDeleteImpact,
    ) : CloudSpaceDeleteResult
}

data class CloudSpaceDownloadUrl(
    val url: String,
    val expiresInSeconds: Int,
    val mode: String,
    val sizeBytes: Long,
    val contentType: String,
)

data class CloudSpaceUploadOutcome(
    val uploadedEntries: List<CloudSpaceEntry>,
    val deduplicatedPaths: List<String>,
    val rejectedErrors: Map<String, String>,
)

/**
 * Cloud Space file browser, folder & move operations, impact-checked deletion (handling
 * HTTP 409 `delete_impact_changed`), 3-step presigned batch upload, preview downloads,
 * and cross-conversation reference lookup (`/api/cloud-space/...`).
 */
class CloudSpaceClient(
    private val httpClient: HTTPClient,
) {
    suspend fun listDirectory(
        path: String = "",
        query: String? = null,
        limit: Int = 50,
        offset: Int = 0,
    ): CloudSpaceDirectoryPage {
        val raw = httpClient.getText(
            path = "/api/cloud-space/files",
            query = mapOf(
                "path" to path.trim('/'),
                "q" to query?.trim()?.takeIf { it.isNotEmpty() },
                "limit" to limit.toString(),
                "offset" to offset.toString(),
            ),
        )
        val wire = httpClient.decodeJson<CloudSpaceListWire>(raw, "cloud space directory")
        return CloudSpaceDirectoryPage(
            entries = wire.files.map { it.toDomain() },
            total = wire.total,
            limit = wire.limit,
            offset = wire.offset,
            currentPath = wire.currentPath,
        )
    }

    suspend fun createFolder(path: String): CloudSpaceEntry {
        val body = httpClient.json.encodeToString(FolderCreateWire(path = path))
        val raw = httpClient.postJsonText(path = "/api/cloud-space/folders", jsonBody = body)
        return httpClient.decodeJson<CloudSpaceFileWire>(raw, "created folder").toDomain()
    }

    suspend fun renameOrMove(
        entryId: String,
        destPath: String,
        isDir: Boolean = false,
    ): CloudSpaceEntry {
        val segment = if (isDir) "folders" else "entries"
        val body = httpClient.json.encodeToString(MoveEntryWire(destPath = destPath))
        val raw = httpClient.postJsonText(
            path = "/api/cloud-space/$segment/${encodePathSegment(entryId)}/move",
            jsonBody = body,
        )
        return if (isDir) {
            httpClient.decodeJson<MoveFolderResponseWire>(raw, "moved folder").folder.toDomain()
        } else {
            httpClient.decodeJson<CloudSpaceFileWire>(raw, "moved entry").toDomain()
        }
    }

    suspend fun batchMove(moves: List<Pair<CloudSpaceEntry, String>>): List<CloudSpaceEntry> =
        moves.map { (entry, destPath) ->
            renameOrMove(entryId = entry.id, destPath = destPath, isDir = entry.isDir)
        }

    suspend fun fetchDeleteImpact(
        entryId: String,
        isDir: Boolean = false,
    ): CloudSpaceDeleteImpact {
        val segment = if (isDir) "folders" else "entries"
        val raw = httpClient.getText(
            path = "/api/cloud-space/$segment/${encodePathSegment(entryId)}/delete-impact",
        )
        return httpClient.decodeJson<CloudSpaceDeleteImpact>(raw, "cloud space delete impact")
    }

    /**
     * Deletes a file or folder. When the server responds with HTTP 409 `delete_impact_changed`
     * (or `delete_confirmation_required`), returns [CloudSpaceDeleteResult.ConflictImpactChanged]
     * carrying the refreshed [CloudSpaceDeleteImpact] instead of throwing.
     */
    suspend fun deleteEntry(
        entryId: String,
        isDir: Boolean = false,
        force: Boolean = false,
        impactToken: String? = null,
    ): CloudSpaceDeleteResult {
        val segment = if (isDir) "folders" else "entries"
        return try {
            httpClient.deleteText(
                path = "/api/cloud-space/$segment/${encodePathSegment(entryId)}",
                query = mapOf(
                    "force" to if (force) "true" else null,
                    "impact_token" to impactToken?.takeIf { it.isNotBlank() },
                ),
            )
            CloudSpaceDeleteResult.Deleted
        } catch (e: ApiError.Http) {
            val impact = httpClient.parseDeleteImpactConflict(e)
            if (impact != null) {
                CloudSpaceDeleteResult.ConflictImpactChanged(impact)
            } else {
                throw e
            }
        }
    }

    suspend fun createUploadPlan(request: BatchUploadPlanRequest): BatchUploadPlanResponse {
        val body = httpClient.json.encodeToString(request)
        val raw = httpClient.postJsonText(
            path = "/api/cloud-space/upload-plan",
            jsonBody = body,
        )
        val wire = httpClient.decodeJson<UploadPlanResponseWire>(raw, "cloud space upload plan")
        val resolvedItems = wire.files.ifEmpty { wire.items }.map { item ->
            BatchUploadPlanItem(
                rel = item.rel,
                status = item.status,
                objectId = item.objectId?.takeIf { it.isNotBlank() },
                uploadUrl = item.uploadUrl?.takeIf { it.isNotBlank() },
                headers = item.headers,
            )
        }
        return BatchUploadPlanResponse(items = resolvedItems)
    }

    suspend fun commitUploads(objectIds: List<String>): List<CloudSpaceEntry> {
        if (objectIds.isEmpty()) return emptyList()
        val body = httpClient.json.encodeToString(BatchUploadCommitRequest(objectIds = objectIds))
        val raw = httpClient.postJsonText(path = "/api/cloud-space/commit", jsonBody = body)
        val wire = httpClient.decodeJson<CommitResponseWire>(raw, "cloud space upload commit")
        return wire.files.map { it.toDomain() }
    }

    /**
     * Executes the 3-step presigned batch upload flow:
     * `POST /api/cloud-space/upload-plan` -> `HTTPClient.putAbsoluteUrlBytes` -> `POST /api/cloud-space/commit`.
     */
    suspend fun uploadBatch(
        targetDirPath: String,
        files: List<CloudSpaceUploadInput>,
    ): CloudSpaceUploadOutcome {
        if (files.isEmpty()) {
            return CloudSpaceUploadOutcome(emptyList(), emptyList(), emptyMap())
        }
        val byRel = files.associateBy { it.relativePath }
        val plan = createUploadPlan(
            BatchUploadPlanRequest(
                path = targetDirPath.trim('/'),
                files = files.map { f ->
                    BatchUploadCandidate(
                        rel = f.relativePath,
                        size = f.bytes.size.toLong(),
                        md5 = f.md5,
                        sha256 = f.sha256,
                        contentType = f.contentType,
                    )
                },
            ),
        )
        val deduplicated = mutableListOf<String>()
        val rejected = mutableMapOf<String, String>()
        val objectIdsToCommit = mutableListOf<String>()

        for (item in plan.items) {
            when {
                item.isInstantDeduplicated -> deduplicated += item.rel
                item.requiresDirectPut -> {
                    val input = byRel[item.rel] ?: continue
                    val targetUrl = resolveUploadUrl(item.uploadUrl.orEmpty())
                    httpClient.putAbsoluteUrlBytes(
                        absoluteUrl = targetUrl,
                        bytes = input.bytes,
                        contentType = input.contentType,
                        headers = item.headers,
                    )
                    item.objectId?.takeIf { it.isNotBlank() }?.let { objectIdsToCommit += it }
                }
                else -> rejected[item.rel] = "rejected"
            }
        }
        val committed = commitUploads(objectIdsToCommit)
        return CloudSpaceUploadOutcome(
            uploadedEntries = committed,
            deduplicatedPaths = deduplicated,
            rejectedErrors = rejected,
        )
    }

    suspend fun fetchDownloadUrl(fileId: String): CloudSpaceDownloadUrl {
        val raw = httpClient.getText(
            path = "/api/cloud-space/files/${encodePathSegment(fileId)}/download-url",
        )
        val wire = httpClient.decodeJson<DownloadUrlWire>(raw, "cloud space download url")
        return CloudSpaceDownloadUrl(
            url = wire.url,
            expiresInSeconds = wire.expiresIn,
            mode = wire.mode,
            sizeBytes = wire.size,
            contentType = wire.contentType,
        )
    }

    suspend fun downloadFileBytes(
        fileId: String,
        download: Boolean = false,
        rangeHeader: String? = null,
    ): ByteArray {
        val response = httpClient.executeRaw(
            HttpRequestSpec(
                method = "GET",
                path = "/api/cloud-space/files/${encodePathSegment(fileId)}/content",
                query = mapOf("download" to if (download) "1" else null),
                headers = if (rangeHeader != null) mapOf("Range" to rangeHeader) else emptyMap(),
                requiresAuth = true,
            ),
        )
        return response.bytes
    }

    suspend fun fetchSessionReferences(entryId: String): List<CloudSpaceSessionReference> {
        val raw = httpClient.getText(
            path = "/api/cloud-space/entries/${encodePathSegment(entryId)}/references",
        )
        val wire = httpClient.decodeJson<SessionReferencesWire>(raw, "cloud space references")
        return wire.references.map { ref ->
            CloudSpaceSessionReference(branchId = ref.branchId, title = ref.title)
        }
    }

    private fun resolveUploadUrl(rawUrl: String): String {
        if (rawUrl.startsWith("http://", ignoreCase = true) ||
            rawUrl.startsWith("https://", ignoreCase = true)
        ) {
            return rawUrl
        }
        val base = httpClient.baseUrlProvider().trimEnd('/')
        val suffix = if (rawUrl.startsWith("/")) rawUrl else "/$rawUrl"
        return "$base$suffix"
    }
}
