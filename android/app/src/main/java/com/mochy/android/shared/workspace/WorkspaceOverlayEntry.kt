package com.mochy.android.shared.workspace

import androidx.compose.runtime.Immutable
import com.mochy.android.domain.chat.ToolCallStatus

/**
 * Origin of a file opened inside [FilePreviewPane] (`CS-06`).
 */
enum class FilePreviewSource(
    val labelZh: String,
) {
    CLOUD_SPACE("文件空间"),
    ATTACHMENT("会话附件"),
    ENVIRONMENT("工作区"),
}

/**
 * Layer-3 full-screen workspace overlay entry managed as a LIFO stack (`NAV-08`, `CS-06`).
 */
sealed interface WorkspaceOverlayEntry {
    val entryId: String

    @Immutable
    data class FilePreview(
        override val entryId: String,
        val fileName: String,
        val path: String,
        val source: FilePreviewSource = FilePreviewSource.CLOUD_SPACE,
        val mimeType: String = "",
        val sizeBytes: Long = 0L,
        val branchId: String? = null,
        val environmentId: String? = null,
        val cloudEntryId: String? = null,
    ) : WorkspaceOverlayEntry

    @Immutable
    data class ToolSource(
        override val entryId: String,
        val toolCallId: String,
        val toolName: String,
        val status: ToolCallStatus = ToolCallStatus.SUCCEEDED,
        val argumentsJson: String = "",
        val outputText: String = "",
        val elapsedMs: Long? = null,
        val isError: Boolean = false,
    ) : WorkspaceOverlayEntry
}

/**
 * Pure immutable LIFO stack of Layer-3 [WorkspaceOverlayEntry] panes.
 * Predictive back pops the top entry until the stack is empty.
 */
@Immutable
data class WorkspaceOverlayStack(
    val entries: List<WorkspaceOverlayEntry> = emptyList(),
) {
    val top: WorkspaceOverlayEntry?
        get() = entries.lastOrNull()

    val isEmpty: Boolean
        get() = entries.isEmpty()

    val isNotEmpty: Boolean
        get() = entries.isNotEmpty()

    val size: Int
        get() = entries.size

    fun push(entry: WorkspaceOverlayEntry): WorkspaceOverlayStack =
        copy(entries = entries + entry)

    fun pop(): WorkspaceOverlayStack =
        if (entries.isEmpty()) this else copy(entries = entries.dropLast(1))

    fun replaceTop(entry: WorkspaceOverlayEntry): WorkspaceOverlayStack =
        if (entries.isEmpty()) {
            copy(entries = listOf(entry))
        } else {
            copy(entries = entries.dropLast(1) + entry)
        }

    fun clear(): WorkspaceOverlayStack =
        if (entries.isEmpty()) this else WorkspaceOverlayStack()
}
