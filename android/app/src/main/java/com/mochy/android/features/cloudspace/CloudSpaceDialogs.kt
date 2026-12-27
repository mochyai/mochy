package com.mochy.android.features.cloudspace

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyInputDialog
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochySheetScaffold
import com.mochy.android.designsystem.components.MochySurfaceInput
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.CloudSpaceEntry
import com.mochy.android.domain.workspace.CloudSpacePathRules
import com.mochy.android.stores.state.CloudSpaceModalDraft

private const val MAX_ENTRY_NAME_LENGTH = 128
private const val MAX_DEST_PATH_LENGTH = 256

/**
 * Modal dialog for creating a subfolder in the active Cloud Space directory, backed by
 * store-owned [CloudSpaceModalDraft.NewFolder] so input survives layout breakpoint transitions.
 */
@Composable
internal fun CloudSpaceCreateFolderDialog(
    draft: CloudSpaceModalDraft.NewFolder?,
    currentPath: String,
    onUpdateDraft: (CloudSpaceModalDraft.NewFolder) -> Unit,
    onCreate: (String) -> Unit,
    onDismiss: () -> Unit,
) {
    val name = draft?.nameInput.orEmpty()
    val isSubmitting = draft?.isSubmitting == true
    val localError = remember(name) { validateSingleEntryName(name) }
    val error = draft?.errorMessage ?: if (name.isEmpty()) null else localError
    val parentLabel = remember(currentPath) {
        CloudSpacePathRules.toSpaceColonReference(currentPath)
            ?: CloudSpacePathRules.SPACE_COLON_PREFIX
    }

    MochyInputDialog(
        visible = draft != null,
        title = "新建文件夹",
        body = "位置：$parentLabel",
        value = name,
        onValueChange = { next ->
            if (draft != null && !isSubmitting && next.length <= MAX_ENTRY_NAME_LENGTH) {
                onUpdateDraft(draft.copy(nameInput = next, errorMessage = null))
            }
        },
        placeholder = "输入文件夹名称",
        errorMessage = error,
        confirmLabel = if (isSubmitting) "创建中…" else "创建",
        confirmEnabled = draft != null && !isSubmitting && name.isNotBlank() && localError == null,
        onConfirm = {
            if (draft != null && !isSubmitting && localError == null && name.isNotBlank()) {
                onCreate(name.trim())
            }
        },
        onDismissRequest = { if (!isSubmitting) onDismiss() },
    )
}

/**
 * Modal dialog for renaming a single file or folder in place, backed by store-owned
 * [CloudSpaceModalDraft.Rename] so input survives layout breakpoint transitions.
 */
@Composable
internal fun CloudSpaceRenameDialog(
    draft: CloudSpaceModalDraft.Rename?,
    onUpdateDraft: (CloudSpaceModalDraft.Rename) -> Unit,
    onRename: (CloudSpaceEntry, String) -> Unit,
    onDismiss: () -> Unit,
) {
    val entry = draft?.entry
    val name = draft?.nameInput.orEmpty()
    val isSubmitting = draft?.isSubmitting == true
    val localError = remember(name) { validateSingleEntryName(name) }
    val error = draft?.errorMessage ?: if (name.isEmpty()) null else localError
    val unchanged = entry != null && name.trim() == entry.name

    MochyInputDialog(
        visible = draft != null,
        title = if (entry?.isDir == true) "重命名文件夹" else "重命名文件",
        value = name,
        onValueChange = { next ->
            if (draft != null && !isSubmitting && next.length <= MAX_ENTRY_NAME_LENGTH) {
                onUpdateDraft(draft.copy(nameInput = next, errorMessage = null))
            }
        },
        placeholder = "输入新名称",
        errorMessage = error,
        confirmLabel = if (isSubmitting) "保存中…" else "保存",
        confirmEnabled = entry != null && !isSubmitting && name.isNotBlank() && localError == null && !unchanged,
        onConfirm = {
            if (entry != null && !isSubmitting && localError == null && name.isNotBlank() && !unchanged) {
                onRename(entry, name.trim())
            }
        },
        onDismissRequest = { if (!isSubmitting) onDismiss() },
    )
}

/**
 * Destination path picker sheet for moving either one entry or the current multi-selection,
 * backed by store-owned [CloudSpaceModalDraft.Move] so destination input survives resizes.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun CloudSpaceMoveSheet(
    draft: CloudSpaceModalDraft.Move?,
    singleEntryName: String?,
    candidateSubfolders: List<CloudSpaceEntry>,
    onUpdateDraft: (CloudSpaceModalDraft.Move) -> Unit,
    onConfirmMove: (entryIds: Set<String>, destDir: String) -> Unit,
    onDismiss: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val destInput = draft?.destDirInput.orEmpty()
    val isSubmitting = draft?.isSubmitting == true
    val itemCount = draft?.entryIds?.size ?: 0
    val normalizedDest = remember(destInput) { CloudSpacePathRules.normalizePath(destInput) }
    val pathError = draft?.errorMessage ?: if (normalizedDest == null) "目标路径不能包含 .. 或非法字符" else null

    val quickTargets = remember(candidateSubfolders) {
        val list = ArrayList<Pair<String, String>>()
        list.add("根目录" to "")
        CloudSpacePathRules.PINNED_ROOT_FOLDERS.forEach { folder ->
            list.add("$folder/" to folder)
        }
        candidateSubfolders
            .filter { it.isDir && it.path !in CloudSpacePathRules.PINNED_ROOT_FOLDERS }
            .take(6)
            .forEach { sub ->
                list.add(sub.name to sub.path)
            }
        list
    }

    val title = if (singleEntryName != null) {
        "移动「$singleEntryName」"
    } else {
        "移动已选 $itemCount 项"
    }

    MochySheetScaffold(
        visible = draft != null,
        onDismissRequest = { if (!isSubmitting) onDismiss() },
        sheetTitle = title,
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 16.dp, end = 16.dp, top = 4.dp, bottom = 16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            MochyText(
                text = title,
                style = typography.heading,
                color = tokens.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )

            MochySurfaceInput(
                value = destInput,
                onValueChange = { next ->
                    if (draft != null && !isSubmitting && next.length <= MAX_DEST_PATH_LENGTH) {
                        onUpdateDraft(draft.copy(destDirInput = next, errorMessage = null))
                    }
                },
                placeholder = "目标目录（留空表示根目录，如 Documents）",
                enabled = !isSubmitting,
                isError = pathError != null,
                singleLine = true,
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Done),
                keyboardActions = KeyboardActions(
                    onDone = {
                        if (draft != null && !isSubmitting && normalizedDest != null) {
                            onConfirmMove(draft.entryIds, normalizedDest)
                        }
                    },
                ),
            )

            if (pathError != null) {
                MochyText(text = pathError, style = typography.caption, color = tokens.dangerInk)
            }

            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                MochyText(text = "快捷目标目录", style = typography.meta, color = tokens.ink3)
                FlowRow(
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    quickTargets.forEach { (label, path) ->
                        val active = normalizedDest == path
                        val chipShape = RoundedCornerShape(MochyRadius.Sm)
                        Row(
                            modifier = Modifier
                                .clip(chipShape)
                                .background(
                                    if (active) tokens.accentFill1 else tokens.fill1,
                                    chipShape,
                                )
                                .mochyClickable(
                                    enabled = !isSubmitting,
                                    role = Role.Button,
                                    feedback = MochyPressFeedback.NeutralFill,
                                    shape = chipShape,
                                    onClick = {
                                        if (draft != null) onUpdateDraft(draft.copy(destDirInput = path, errorMessage = null))
                                    },
                                )
                                .padding(horizontal = 8.dp, vertical = 5.dp),
                            horizontalArrangement = Arrangement.spacedBy(4.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            MochyHugeicon(
                                name = if (path.isEmpty()) MochyIconName.Home else MochyIconName.Folder,
                                tint = if (active) tokens.accentInk else tokens.ink3,
                                size = 13.dp,
                            )
                            MochyText(
                                text = label,
                                style = typography.captionMedium,
                                color = if (active) tokens.accentInk else tokens.ink2,
                            )
                        }
                    }
                }
            }

            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                MochyButton(
                    text = "取消",
                    onClick = { if (!isSubmitting) onDismiss() },
                    variant = MochyButtonVariant.Quiet,
                    size = MochyButtonSize.Md,
                    enabled = !isSubmitting,
                    modifier = Modifier.weight(1f),
                )
                MochyButton(
                    text = if (isSubmitting) "移动中…" else "移动到此处",
                    onClick = {
                        if (draft != null && !isSubmitting && normalizedDest != null) {
                            onConfirmMove(draft.entryIds, normalizedDest)
                        }
                    },
                    variant = MochyButtonVariant.Primary,
                    size = MochyButtonSize.Md,
                    enabled = draft != null && !isSubmitting && normalizedDest != null,
                    modifier = Modifier.weight(1f),
                )
            }
        }
    }
}
