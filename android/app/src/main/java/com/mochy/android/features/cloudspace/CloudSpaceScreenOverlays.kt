package com.mochy.android.features.cloudspace

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyConfirmDialog
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.CloudSpaceEntry
import com.mochy.android.domain.workspace.CloudSpacePathRules
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.media.MediaShareSaver
import com.mochy.android.stores.CloudSpaceStore
import com.mochy.android.stores.state.CloudSpaceModalDraft
import com.mochy.android.stores.state.CloudSpaceUiState

internal data class CloudSpaceModalState(
    val actionMenuEntry: CloudSpaceEntry? = null,
)

@Composable
internal fun CloudSpaceScreenOverlays(
    state: CloudSpaceUiState,
    modals: CloudSpaceModalState,
    store: CloudSpaceStore,
    onUpdateModals: ((CloudSpaceModalState) -> CloudSpaceModalState) -> Unit,
    onEnterSelectionMode: () -> Unit,
    onExitSelectionMode: () -> Unit,
    onInspectEntryReferences: (CloudSpaceEntry) -> Unit,
    onOpenFilePreview: (CloudSpaceEntry) -> Unit,
    onQuotePathsToChat: (List<String>) -> Unit,
    onSubmitUploadDraft: (suspend (String) -> Result<ByteArray>) -> Unit,
) {
    val context = LocalContext.current
    val tactile = LocalTactileEngine.current
    val pendingDraft = state.pendingModalDraft

    CloudSpaceEntryActionSheet(
        entry = modals.actionMenuEntry,
        onOpen = { entry ->
            if (entry.isDir) {
                store.loadDirectory(entry.path)
            } else {
                onInspectEntryReferences(entry)
                onOpenFilePreview(entry)
            }
        },
        onQuoteToChat = { entry ->
            val spaceRef = CloudSpacePathRules.toSpaceColonReference(entry.path) ?: entry.path
            tactile?.trigger(TactileBoundary.MODE_TOGGLE)
            onQuotePathsToChat(listOf(spaceRef))
        },
        onCopyPath = { entry ->
            val spaceRef = CloudSpacePathRules.toSpaceColonReference(entry.path) ?: entry.path
            MediaShareSaver.copyTextToClipboard(context, entry.name, spaceRef)
                .onSuccess { tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK) }
        },
        onInspectReferences = onInspectEntryReferences,
        onRename = { entry ->
            store.setPendingModalDraft(CloudSpaceModalDraft.Rename(entry = entry, nameInput = entry.name))
        },
        onMove = { entry ->
            store.setPendingModalDraft(
                CloudSpaceModalDraft.Move(entryIds = setOf(entry.id), destDirInput = state.currentPath),
            )
        },
        onStartMultiSelect = { entry ->
            onEnterSelectionMode()
            if (entry.id !in state.selectedEntryIds) {
                store.toggleSelection(entry.id)
            }
        },
        onDelete = { entry -> store.requestDelete(entry) },
        onDismiss = { onUpdateModals { it.copy(actionMenuEntry = null) } },
    )

    CloudSpaceCreateFolderDialog(
        draft = pendingDraft as? CloudSpaceModalDraft.NewFolder,
        currentPath = state.currentPath,
        onUpdateDraft = { next -> store.setPendingModalDraft(next) },
        onCreate = { folderName -> store.createFolder(folderName) },
        onDismiss = { store.clearPendingModalDraft() },
    )

    CloudSpaceRenameDialog(
        draft = pendingDraft as? CloudSpaceModalDraft.Rename,
        onUpdateDraft = { next -> store.setPendingModalDraft(next) },
        onRename = { entry, newName -> store.renameEntry(entry, newName) },
        onDismiss = { store.clearPendingModalDraft() },
    )

    val moveDraft = pendingDraft as? CloudSpaceModalDraft.Move
    val singleMoveEntry = moveDraft?.entryIds?.singleOrNull()?.let { id ->
        state.entries.firstOrNull { it.id == id }
    }
    CloudSpaceMoveSheet(
        draft = moveDraft,
        singleEntryName = if (moveDraft != null && moveDraft.entryIds.size == 1 && !state.isSelectionMode) {
            singleMoveEntry?.name
        } else {
            null
        },
        candidateSubfolders = state.entries.filter { entry ->
            entry.isDir && moveDraft?.entryIds?.contains(entry.id) != true
        },
        onUpdateDraft = { next -> store.setPendingModalDraft(next) },
        onConfirmMove = { entryIds, destDir ->
            if (store.state.value.selectedEntryIds != entryIds) {
                store.clearSelection()
                entryIds.forEach { store.toggleSelection(it) }
            }
            store.batchMoveSelected(destDir)
            onExitSelectionMode()
        },
        onDismiss = { store.clearPendingModalDraft() },
    )

    CloudSpaceUploadSheet(
        draft = pendingDraft as? CloudSpaceModalDraft.Upload,
        currentPath = state.currentPath,
        isUploading = state.isUploading,
        isReadingLocalBytes = state.isReadingUploadBytes,
        uploadProgressText = state.uploadProgressText,
        onUpdateDraft = { next -> store.setPendingModalDraft(next) },
        onSubmitUploadDraft = onSubmitUploadDraft,
        onDismiss = { store.clearPendingModalDraft() },
    )

    val batchDeleteDraft = (pendingDraft as? CloudSpaceModalDraft.Delete)
        ?.takeIf { it.batchEntryIds.isNotEmpty() && state.pendingDeleteTarget == null }
    val batchDeleteBody = buildString {
        append("系统将逐项检查会话引用并执行删除；若任一项的引用状态发生变更，将暂停并弹出最新影响供你重新确认。")
        if (!batchDeleteDraft?.errorMessage.isNullOrBlank()) {
            append("\n\n")
            append(batchDeleteDraft?.errorMessage)
        }
    }
    MochyConfirmDialog(
        visible = batchDeleteDraft != null,
        title = "删除已选中的 ${batchDeleteDraft?.batchEntryIds?.size ?: 0} 项？",
        body = batchDeleteBody,
        confirmLabel = if (batchDeleteDraft?.isSubmitting == true) "删除中…" else "批量删除",
        isDanger = true,
        confirmEnabled = batchDeleteDraft != null &&
            !batchDeleteDraft.isSubmitting &&
            !state.isLoading &&
            batchDeleteDraft.batchEntryIds.isNotEmpty(),
        onConfirm = {
            val targetIds = batchDeleteDraft?.batchEntryIds.orEmpty()
            if (targetIds.isNotEmpty()) {
                if (store.state.value.selectedEntryIds != targetIds) {
                    store.clearSelection()
                    targetIds.forEach { store.toggleSelection(it) }
                }
                onExitSelectionMode()
                store.batchDeleteSelected(force = true)
            }
        },
        onDismissRequest = {
            if (batchDeleteDraft?.isSubmitting != true) store.clearPendingModalDraft()
        },
    )

    CloudSpaceDeleteConfirmDialog(
        target = state.pendingDeleteTarget,
        impact = state.pendingDeleteImpact,
        deleteImpactRefreshed = state.deleteImpactRefreshed,
        isLoading = state.isLoading,
        onConfirmDelete = { force -> store.confirmDelete(force = force) },
        onDismiss = { store.dismissDeleteDialog() },
    )
}

@Composable
internal fun CloudSpaceErrorBanner(
    message: String,
    onRetry: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val shape = RoundedCornerShape(MochyRadius.Md)

    Row(
        modifier = modifier
            .fillMaxWidth()
            .clip(shape)
            .background(tokens.dangerSoft, shape)
            .padding(start = 10.dp, end = 6.dp, top = 6.dp, bottom = 6.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(name = MochyIconName.AlertCircle, tint = tokens.dangerInk, size = 16.dp)
        MochyText(
            text = message,
            style = typography.caption,
            color = tokens.dangerInk,
            modifier = Modifier.weight(1f),
        )
        MochyButton(
            text = "重试",
            onClick = onRetry,
            variant = MochyButtonVariant.GhostDanger,
            size = MochyButtonSize.Sm,
        )
    }
}

@Composable
internal fun CloudSpaceEmptyState(
    isSearching: Boolean,
    onCreateFolder: () -> Unit,
    onOpenUpload: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography

    Column(
        modifier = modifier.padding(24.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(12.dp, Alignment.CenterVertically),
    ) {
        MochyHugeicon(
            name = if (isSearching) MochyIconName.Search else MochyIconName.Folder,
            tint = tokens.ink3,
            size = 28.dp,
        )
        MochyText(
            text = if (isSearching) "未找到匹配文件" else "当前目录为空",
            style = typography.bodyMedium,
            color = tokens.ink2,
        )
        if (!isSearching) {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                MochyButton(
                    text = "新建文件夹",
                    onClick = onCreateFolder,
                    variant = MochyButtonVariant.Quiet,
                    size = MochyButtonSize.Md,
                )
                MochyButton(
                    text = "上传文件",
                    onClick = onOpenUpload,
                    variant = MochyButtonVariant.Primary,
                    size = MochyButtonSize.Md,
                )
            }
        }
    }
}
