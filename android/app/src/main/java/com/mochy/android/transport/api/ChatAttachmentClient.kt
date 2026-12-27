package com.mochy.android.transport.api

import com.mochy.android.domain.chat.UploadedAttachmentResult
import com.mochy.android.transport.http.ApiError
import com.mochy.android.transport.http.AuthSnapshot
import com.mochy.android.transport.http.HTTPClient
import com.mochy.android.transport.http.HttpRequestSpec
import java.security.MessageDigest
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.encodeToString

/**
 * L1 client for chat composer attachment uploads (`POST /api/files/presign-upload` -> PUT ->
 * `POST /api/files/commit`) and signed download URL resolution (`GET /api/files/download-url`).
 */
class ChatAttachmentClient(
    private val httpClient: HTTPClient,
) {
    suspend fun uploadAttachment(
        fileName: String,
        mimeType: String,
        bytes: ByteArray,
        idemKey: String,
        authSnapshot: AuthSnapshot? = null,
    ): UploadedAttachmentResult {
        val pinnedSnapshot = authSnapshot?.let {
            it.copy(
                serverUrl = it.serverUrl.trim().trimEnd('/'),
                token = it.token?.trim()?.ifEmpty { null },
            )
        } ?: httpClient.readAuthSnapshot(includeToken = true)
        val cleanName = fileName.trim().ifEmpty { "attachment" }
        val normalizedMime = mimeType.trim().ifEmpty { "application/octet-stream" }
        val sha256 = sha256Hex(bytes)

        val presignBody = httpClient.json.encodeToString(
            PresignAttachmentRequestWire(
                filename = cleanName,
                name = cleanName,
                contentType = normalizedMime,
                mime = normalizedMime,
                size = bytes.size.toLong(),
                sha256 = sha256,
                idemKey = idemKey,
            ),
        )
        val presignRaw = httpClient.executeRawWithSnapshot(
            snapshot = pinnedSnapshot,
            spec = HttpRequestSpec(
                method = "POST",
                path = "/api/files/presign-upload",
                jsonBody = presignBody,
                requiresAuth = true,
            ),
        ).bodyText
        val presign = httpClient.decodeJson<PresignAttachmentResponseWire>(
            presignRaw,
            "attachment presign upload",
        )
        val targetUrl = presign.uploadUrl.ifBlank { presign.signedUrl }.trim()
        if (targetUrl.isEmpty()) {
            throw ApiError.Serialization("Presign upload response missing upload_url")
        }

        if (targetUrl.startsWith("http://", ignoreCase = true) ||
            targetUrl.startsWith("https://", ignoreCase = true)
        ) {
            httpClient.putAbsoluteUrlBytes(
                absoluteUrl = targetUrl,
                bytes = bytes,
                contentType = normalizedMime,
                headers = presign.headers,
            )
        } else {
            httpClient.executeRawWithSnapshot(
                snapshot = pinnedSnapshot,
                spec = HttpRequestSpec(
                    method = "PUT",
                    path = targetUrl,
                    rawBody = bytes,
                    contentType = normalizedMime,
                    headers = presign.headers,
                    requiresAuth = true,
                ),
            )
        }

        val objectId = presign.objectId.ifBlank { presign.uploadId }.trim()
        if (objectId.isNotEmpty()) {
            val commitRaw = httpClient.executeRawWithSnapshot(
                snapshot = pinnedSnapshot,
                spec = HttpRequestSpec(
                    method = "POST",
                    path = "/api/files/commit",
                    jsonBody = httpClient.json.encodeToString(
                        CommitAttachmentRequestWire(objectId = objectId, uploadId = objectId),
                    ),
                    requiresAuth = true,
                ),
            ).bodyText
            val committed = httpClient.decodeJson<CommitAttachmentResponseWire>(
                commitRaw,
                "attachment commit upload",
            )
            val resolvedKey = committed.s3Key.ifBlank { presign.s3Key }
            if (resolvedKey.isBlank()) {
                throw ApiError.Serialization("Commit upload response missing s3_key")
            }
            return UploadedAttachmentResult(
                objectId = committed.objectId.ifBlank { objectId },
                s3Key = resolvedKey,
                name = committed.name.ifBlank { cleanName },
                mimeType = committed.mime.ifBlank { normalizedMime },
                sizeBytes = committed.size.takeIf { it > 0L } ?: bytes.size.toLong(),
            )
        }

        if (presign.s3Key.isBlank()) {
            throw ApiError.Serialization("Presign upload response missing s3_key")
        }
        return UploadedAttachmentResult(
            objectId = "",
            s3Key = presign.s3Key,
            name = cleanName,
            mimeType = normalizedMime,
            sizeBytes = bytes.size.toLong(),
        )
    }

    suspend fun resolveDownloadUrl(
        s3Key: String,
        authSnapshot: AuthSnapshot? = null,
    ): String {
        val raw = if (authSnapshot != null) {
            val pinned = authSnapshot.copy(
                serverUrl = authSnapshot.serverUrl.trim().trimEnd('/'),
                token = authSnapshot.token?.trim()?.ifEmpty { null },
            )
            httpClient.executeRawWithSnapshot(
                snapshot = pinned,
                spec = HttpRequestSpec(
                    method = "GET",
                    path = "/api/files/download-url",
                    query = mapOf("s3_key" to s3Key.trim()),
                    requiresAuth = true,
                ),
            ).bodyText
        } else {
            httpClient.getText(
                path = "/api/files/download-url",
                query = mapOf("s3_key" to s3Key.trim()),
            )
        }
        val wire = httpClient.decodeJson<AttachmentDownloadUrlWire>(raw, "attachment download url")
        val url = wire.url.trim()
        if (url.isEmpty()) {
            throw ApiError.Serialization("Attachment download-url response missing url")
        }
        return url
    }

    private fun sha256Hex(bytes: ByteArray): String {
        val digest = MessageDigest.getInstance("SHA-256").digest(bytes)
        return buildString(digest.size * 2) {
            for (b in digest) {
                val hex = (b.toInt() and 0xFF).toString(16)
                if (hex.length == 1) append('0')
                append(hex)
            }
        }
    }
}

@Serializable
private data class PresignAttachmentRequestWire(
    val filename: String,
    val name: String,
    @SerialName("content_type") val contentType: String,
    val mime: String,
    val size: Long,
    val sha256: String,
    @SerialName("idem_key") val idemKey: String,
)

@Serializable
private data class PresignAttachmentResponseWire(
    @SerialName("upload_url") val uploadUrl: String = "",
    @SerialName("signed_url") val signedUrl: String = "",
    @SerialName("upload_id") val uploadId: String = "",
    @SerialName("object_id") val objectId: String = "",
    @SerialName("s3_key") val s3Key: String = "",
    val headers: Map<String, String> = emptyMap(),
)

@Serializable
private data class CommitAttachmentRequestWire(
    @SerialName("object_id") val objectId: String,
    @SerialName("upload_id") val uploadId: String,
)

@Serializable
private data class CommitAttachmentResponseWire(
    @SerialName("object_id") val objectId: String = "",
    @SerialName("s3_key") val s3Key: String = "",
    val name: String = "",
    val mime: String = "",
    val size: Long = 0L,
)

@Serializable
private data class AttachmentDownloadUrlWire(
    val url: String = "",
)
