package com.mochy.android.domain.workspace

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

/**
 * Rich preview renderer category chosen for a file in `FilePreviewPane` (`CS-06`).
 */
@Serializable
enum class FilePreviewKind {
    MARKDOWN,
    CODE,
    IMAGE,
    PDF,
    CSV,
    JSON,
    TEXT,
    BINARY,
}

/**
 * Linked conversation tree metadata attached to session folders under `Uploads/` (`CS-03`).
 */
@Serializable
data class CloudSpaceSessionTreeRef(
    @SerialName("tree_id")
    val treeId: String,
    @SerialName("branch_id")
    val branchId: String = "",
    val title: String = "",
)

/**
 * Single file or folder entry in Cloud Space (`/api/cloud-space/files`).
 */
@Serializable
data class CloudSpaceEntry(
    val id: String,
    val name: String,
    val path: String,
    @SerialName("is_dir")
    val isDir: Boolean = false,
    @SerialName("size_bytes")
    val sizeBytes: Long = 0L,
    @SerialName("content_type")
    val contentType: String = "",
    @SerialName("updated_at")
    val updatedAt: String = "",
    @SerialName("session_tree")
    val sessionTree: CloudSpaceSessionTreeRef? = null,
) {
    val isHidden: Boolean
        get() = name.startsWith(".")

    val hasDistinctSessionTitle: Boolean
        get() {
            val sessionTitle = sessionTree?.title?.trim().orEmpty()
            return sessionTitle.isNotEmpty() && sessionTitle != name
        }

    val previewKind: FilePreviewKind
        get() = CloudSpacePathRules.classifyPreviewKind(name, contentType)
}

/**
 * Pre-deletion reference impact check returned by `GET /api/cloud-space/{folders|entries}/{id}/delete-impact`.
 */
@Serializable
data class CloudSpaceDeleteImpact(
    @SerialName("affected_files")
    val affectedFiles: Int = 0,
    @SerialName("session_count")
    val sessionCount: Int = 0,
    @SerialName("total_refs")
    val totalRefs: Int = 0,
    @SerialName("sibling_copies")
    val siblingCopies: Int = 0,
    @SerialName("impact_token")
    val impactToken: String = "",
) {
    val requiresForceConfirmation: Boolean
        get() = totalRefs > 0
}

/**
 * Cross-conversation reference entry returned by `GET /api/cloud-space/entries/{id}/references`.
 */
@Serializable
data class CloudSpaceSessionReference(
    @SerialName("branch_id")
    val branchId: String,
    val title: String = "",
) {
    val displayTitle: String
        get() = title.ifBlank { "未命名会话" }
}

@Serializable
data class BatchUploadCandidate(
    val rel: String,
    val size: Long,
    val md5: String? = null,
    val sha256: String? = null,
    @SerialName("content_type")
    val contentType: String? = null,
)

@Serializable
data class BatchUploadPlanRequest(
    val path: String,
    val files: List<BatchUploadCandidate>,
)

@Serializable
data class BatchUploadPlanItem(
    val rel: String,
    val status: String,
    @SerialName("object_id")
    val objectId: String? = null,
    @SerialName("upload_url")
    val uploadUrl: String? = null,
    val headers: Map<String, String> = emptyMap(),
) {
    val requiresDirectPut: Boolean
        get() = status == "upload" && !uploadUrl.isNullOrBlank()

    val isInstantDeduplicated: Boolean
        get() = status == "unchanged"
}

@Serializable
data class BatchUploadPlanResponse(
    val items: List<BatchUploadPlanItem> = emptyList(),
)

@Serializable
data class BatchUploadCommitRequest(
    @SerialName("object_ids")
    val objectIds: List<String>,
)

/**
 * Pure domain file upload payload for Cloud Space presigned batch uploads.
 */
data class CloudSpaceUploadInput(
    val relativePath: String,
    val bytes: ByteArray,
    val contentType: String = "application/octet-stream",
    val md5: String? = null,
    val sha256: String? = null,
) {
    override fun equals(other: Any?): Boolean {
        if (this === other) return true
        if (other !is CloudSpaceUploadInput) return false
        return relativePath == other.relativePath &&
            bytes.contentEquals(other.bytes) &&
            contentType == other.contentType &&
            md5 == other.md5 &&
            sha256 == other.sha256
    }

    override fun hashCode(): Int {
        var result = relativePath.hashCode()
        result = 31 * result + bytes.contentHashCode()
        result = 31 * result + contentType.hashCode()
        result = 31 * result + (md5?.hashCode() ?: 0)
        result = 31 * result + (sha256?.hashCode() ?: 0)
        return result
    }
}
