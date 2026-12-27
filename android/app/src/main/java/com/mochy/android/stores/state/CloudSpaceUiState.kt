package com.mochy.android.stores.state

import com.mochy.android.domain.workspace.CloudSpaceBreadcrumb
import com.mochy.android.domain.workspace.CloudSpaceDeleteImpact
import com.mochy.android.domain.workspace.CloudSpaceEntry
import com.mochy.android.domain.workspace.CloudSpacePathRules
import com.mochy.android.domain.workspace.CloudSpaceSessionReference
import com.mochy.android.domain.workspace.CloudSpaceUploadInput
import java.security.MessageDigest
import java.security.NoSuchAlgorithmException
import kotlinx.coroutines.CancellationException

const val MAX_CLOUD_SPACE_UPLOAD_BYTES: Long = 50L * 1024L * 1024L

internal data class PreparedCloudSpaceUploadBatch(
    val prepared: List<Pair<CloudSpaceUploadDraftItem, CloudSpaceUploadInput>>,
    val readFailed: List<CloudSpaceUploadDraftItem>,
)

/**
 * Pure JVM descriptor for a local file queued inside [CloudSpaceModalDraft.Upload] so upload
 * selections survive tab switches and Compact <-> Regular layout transitions in [CloudSpaceUiState].
 */
data class CloudSpaceUploadDraftItem(
    val uriString: String,
    val displayName: String,
    val mimeType: String = "application/octet-stream",
    val sizeBytes: Long = 0L,
)

/**
 * In-memory modal draft held on [CloudSpaceUiState] so Cloud Space New Folder, Rename, Move,
 * Delete, and Upload dialogs survive `600dp` / `700dp` layout transitions and clear on scope switch.
 */
sealed interface CloudSpaceModalDraft {
    val isSubmitting: Boolean
    val errorMessage: String?

    fun withSubmissionState(submitting: Boolean, error: String? = null): CloudSpaceModalDraft

    data class NewFolder(
        val nameInput: String = "",
        override val isSubmitting: Boolean = false,
        override val errorMessage: String? = null,
    ) : CloudSpaceModalDraft {
        override fun withSubmissionState(submitting: Boolean, error: String?): NewFolder =
            copy(isSubmitting = submitting, errorMessage = error)
    }

    data class Rename(
        val entry: CloudSpaceEntry,
        val nameInput: String = entry.name,
        override val isSubmitting: Boolean = false,
        override val errorMessage: String? = null,
    ) : CloudSpaceModalDraft {
        override fun withSubmissionState(submitting: Boolean, error: String?): Rename =
            copy(isSubmitting = submitting, errorMessage = error)
    }

    data class Move(
        val entryIds: Set<String>,
        val destDirInput: String = "",
        override val isSubmitting: Boolean = false,
        override val errorMessage: String? = null,
    ) : CloudSpaceModalDraft {
        override fun withSubmissionState(submitting: Boolean, error: String?): Move =
            copy(isSubmitting = submitting, errorMessage = error)
    }

    data class Delete(
        val entry: CloudSpaceEntry? = null,
        val batchEntryIds: Set<String> = emptySet(),
        override val isSubmitting: Boolean = false,
        override val errorMessage: String? = null,
    ) : CloudSpaceModalDraft {
        override fun withSubmissionState(submitting: Boolean, error: String?): Delete =
            copy(isSubmitting = submitting, errorMessage = error)
    }

    data class Upload(
        val targetDirectory: String = "",
        val files: List<CloudSpaceUploadDraftItem> = emptyList(),
        override val isSubmitting: Boolean = false,
        override val errorMessage: String? = null,
    ) : CloudSpaceModalDraft {
        override fun withSubmissionState(submitting: Boolean, error: String?): Upload =
            copy(isSubmitting = submitting, errorMessage = error)
    }
}

/**
 * Immutable UI snapshot for Cloud Space directory navigation, selection, uploads,
 * impact-checked deletion, cross-conversation references, and layout-surviving modal drafts.
 */
data class CloudSpaceUiState(
    val currentPath: String = "",
    val breadcrumbs: List<String> = listOf("~"),
    val breadcrumbItems: List<CloudSpaceBreadcrumb> = listOf(CloudSpaceBreadcrumb(label = "~", normalizedPath = "")),
    val entries: List<CloudSpaceEntry> = emptyList(),
    val totalEntries: Int = 0,
    val searchQuery: String = "",
    val showHidden: Boolean = false,
    val selectedEntryIds: Set<String> = emptySet(),
    val isSelectionMode: Boolean = false,
    val pendingDeleteImpact: CloudSpaceDeleteImpact? = null,
    val pendingDeleteTarget: CloudSpaceEntry? = null,
    val deleteImpactRefreshed: Boolean = false,
    val pendingModalDraft: CloudSpaceModalDraft? = null,
    val sessionReferences: List<CloudSpaceSessionReference> = emptyList(),
    val isLoading: Boolean = false,
    val isUploading: Boolean = false,
    val isReadingUploadBytes: Boolean = false,
    val uploadProgressText: String? = null,
    val errorMessage: String? = null,
) {
    fun withSortedEntries(nextEntries: List<CloudSpaceEntry>, nextTotal: Int = totalEntries): CloudSpaceUiState =
        copy(
            entries = CloudSpacePathRules.sortEntries(nextEntries, isRootDirectory = currentPath.isEmpty()),
            totalEntries = nextTotal,
        )

    fun withRemovedEntryIds(removedIds: Set<String>, clearAllSelection: Boolean = false): CloudSpaceUiState {
        val nextSelected = if (clearAllSelection) emptySet() else selectedEntryIds - removedIds
        return copy(
            entries = entries.filterNot { it.id in removedIds },
            totalEntries = (totalEntries - removedIds.size).coerceAtLeast(0),
            selectedEntryIds = nextSelected,
            isSelectionMode = nextSelected.isNotEmpty(),
        )
    }

    fun withDeleteDialogCleared(): CloudSpaceUiState = copy(
        pendingDeleteTarget = null,
        pendingDeleteImpact = null,
        deleteImpactRefreshed = false,
        pendingModalDraft = if (pendingModalDraft is CloudSpaceModalDraft.Delete) null else pendingModalDraft,
    )

    fun withDeleteConflict(
        target: CloudSpaceEntry,
        impact: CloudSpaceDeleteImpact,
    ): CloudSpaceUiState = copy(
        pendingDeleteTarget = target,
        pendingDeleteImpact = impact,
        deleteImpactRefreshed = true,
        pendingModalDraft = (pendingModalDraft as? CloudSpaceModalDraft.Delete)?.withSubmissionState(false, null)
            ?: pendingModalDraft,
    )

    fun withClearedModalIfMatches(predicate: (CloudSpaceModalDraft) -> Boolean): CloudSpaceUiState =
        if (pendingModalDraft != null && predicate(pendingModalDraft)) copy(pendingModalDraft = null) else this

    fun withModalFailure(error: String): CloudSpaceUiState =
        if (pendingModalDraft?.isSubmitting == true) {
            copy(pendingModalDraft = pendingModalDraft.withSubmissionState(submitting = false, error = error))
        } else {
            this
        }

    fun withShowHidden(nextShowHidden: Boolean): CloudSpaceUiState {
        if (showHidden == nextShowHidden) return this
        if (nextShowHidden) return copy(showHidden = true)
        val hiddenIds = entries.asSequence().filter { it.isHidden }.map { it.id }.toSet()
        val nextSelected = selectedEntryIds.filterNot { id ->
            id in hiddenIds || id.substringAfterLast('/').startsWith(".")
        }.toSet()
        return copy(
            showHidden = false,
            selectedEntryIds = nextSelected,
            isSelectionMode = nextSelected.isNotEmpty(),
        )
    }

    fun withUploadStarted(totalCount: Int, isReadingLocalBytes: Boolean = false): CloudSpaceUiState = copy(
        isUploading = true,
        isReadingUploadBytes = isReadingLocalBytes,
        uploadProgressText = if (isReadingLocalBytes) null else "0/$totalCount",
        errorMessage = null,
        pendingModalDraft = (pendingModalDraft as? CloudSpaceModalDraft.Upload)
            ?.withSubmissionState(submitting = true, error = null)
            ?: pendingModalDraft,
    )

    fun withUploadCompleted(
        targetPath: String,
        uploadedEntries: List<CloudSpaceEntry>,
        totalCount: Int,
        rejectedMsg: String?,
        failedFiles: List<CloudSpaceUploadDraftItem>? = null,
    ): CloudSpaceUiState {
        val uploadedById = uploadedEntries.associateBy { it.id }
        val merged = if (currentPath == targetPath) {
            CloudSpacePathRules.sortEntries(
                entries = entries.filterNot { it.id in uploadedById } + uploadedEntries,
                isRootDirectory = currentPath.isEmpty(),
            )
        } else {
            entries
        }
        val hasFailures = rejectedMsg != null || !failedFiles.isNullOrEmpty()
        val nextModal = when (val cur = pendingModalDraft) {
            is CloudSpaceModalDraft.Upload ->
                if (!hasFailures) null
                else cur.copy(
                    files = failedFiles ?: cur.files,
                    isSubmitting = false,
                    errorMessage = rejectedMsg ?: "部分文件上传失败",
                )
            else -> cur
        }
        return copy(
            entries = merged,
            totalEntries = if (currentPath == targetPath) merged.size else totalEntries,
            isUploading = false,
            isReadingUploadBytes = false,
            uploadProgressText = "$totalCount/$totalCount",
            errorMessage = rejectedMsg,
            pendingModalDraft = nextModal,
        )
    }

    fun withUploadFailed(
        message: String,
        remainingFiles: List<CloudSpaceUploadDraftItem>? = null,
    ): CloudSpaceUiState = copy(
        isUploading = false,
        isReadingUploadBytes = false,
        uploadProgressText = null,
        errorMessage = message,
        pendingModalDraft = (pendingModalDraft as? CloudSpaceModalDraft.Upload)
            ?.let { cur -> cur.copy(files = remainingFiles ?: cur.files, isSubmitting = false, errorMessage = message) }
            ?: pendingModalDraft,
    )
}

internal fun sanitizeCloudSpaceUploadName(rawName: String): String {
    val cleaned = rawName.trim().replace('/', '_').replace('\\', '_')
    return if (cleaned.isEmpty() || cleaned == "." || cleaned == "..") "upload_file" else cleaned
}

internal fun computeCloudSpaceUploadSha256Hex(bytes: ByteArray): String? = try {
    val digest = MessageDigest.getInstance("SHA-256").digest(bytes)
    buildString(digest.size * 2) {
        for (b in digest) {
            val hex = (b.toInt() and 0xFF).toString(16)
            if (hex.length == 1) append('0')
            append(hex)
        }
    }
} catch (e: NoSuchAlgorithmException) {
    null
}

internal fun formatCloudSpaceUploadError(readFailedCount: Int, rejectedCount: Int): String? = when {
    readFailedCount > 0 && rejectedCount > 0 ->
        "有 $readFailedCount 个文件读取失败或超过 50 MiB，$rejectedCount 个文件上传被拒绝"
    readFailedCount > 0 -> "有 $readFailedCount 个文件读取失败或超过 50 MiB"
    rejectedCount > 0 -> "$rejectedCount file(s) rejected"
    else -> null
}

internal suspend fun prepareCloudSpaceUploadBatch(
    queued: List<CloudSpaceUploadDraftItem>,
    isCurrent: () -> Boolean,
    byteReader: suspend (uriString: String) -> Result<ByteArray>,
): PreparedCloudSpaceUploadBatch {
    val prepared = ArrayList<Pair<CloudSpaceUploadDraftItem, CloudSpaceUploadInput>>(queued.size)
    val readFailed = ArrayList<CloudSpaceUploadDraftItem>()
    val seenNames = HashSet<String>()
    for (item in queued) {
        if (!isCurrent()) break
        if (item.sizeBytes > MAX_CLOUD_SPACE_UPLOAD_BYTES) {
            readFailed += item
            continue
        }
        val bytesResult = try {
            byteReader(item.uriString)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            Result.failure(e)
        }
        val bytes = bytesResult.getOrNull()
        if (bytes == null || bytes.size.toLong() > MAX_CLOUD_SPACE_UPLOAD_BYTES) {
            readFailed += item
        } else {
            val uniqueName = CloudSpacePathRules.resolveConflictAutoRename(
                desiredName = sanitizeCloudSpaceUploadName(item.displayName),
                existingNames = seenNames,
            )
            seenNames.add(uniqueName)
            prepared += item to CloudSpaceUploadInput(
                relativePath = uniqueName,
                bytes = bytes,
                contentType = item.mimeType.ifBlank { "application/octet-stream" },
                sha256 = computeCloudSpaceUploadSha256Hex(bytes),
            )
        }
    }
    return PreparedCloudSpaceUploadBatch(prepared = prepared, readFailed = readFailed)
}
