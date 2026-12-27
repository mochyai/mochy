package com.mochy.android.features.environments

import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsHoveredAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyConfirmDialog
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.components.mochyCombinedClickable
import com.mochy.android.designsystem.components.mochySecondaryClick
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.RemoteFileEntry
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.media.MediaShareSaver
import com.mochy.android.shared.media.readAttachmentBytes
import com.mochy.android.shared.media.rememberDocumentPicker
import java.util.Locale
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

private data class PendingRemoteDelete(
    val envId: String,
    val detailGeneration: Long,
    val entry: RemoteFileEntry,
)

/**
 * Remote environment file browser with path breadcrumbs, SAF multi-document upload,
 * file preview delegation, and explicit delete confirmation scoped to [envId].
 */
@Composable
fun EnvironmentFilesTab(
    envId: String,
    currentPath: String,
    entries: List<RemoteFileEntry>,
    isLoading: Boolean,
    isSleeping: Boolean,
    isOffline: Boolean,
    onBrowsePath: (String) -> Unit,
    onRefresh: () -> Unit,
    onOpenRemoteFilePreview: (RemoteFileEntry) -> Unit,
    onUploadFile: (targetPath: String, bytes: ByteArray) -> Unit,
    onDeleteFile: (envId: String, path: String) -> Unit,
    onWakeEnvironment: (() -> Unit)? = null,
    selectedEnvironmentId: String? = envId,
    detailGeneration: Long = 0L,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val isSelectionMatched = selectedEnvironmentId == envId

    var pendingDelete by remember(envId, detailGeneration) { mutableStateOf<PendingRemoteDelete?>(null) }
    var actionMenuEntry by remember(envId, detailGeneration) { mutableStateOf<RemoteFileEntry?>(null) }
    var uploadError by remember(envId, detailGeneration) { mutableStateOf<String?>(null) }
    var pathCopied by remember(envId, detailGeneration) { mutableStateOf(false) }

    LaunchedEffect(pathCopied) {
        if (pathCopied) {
            delay(1_800L)
            pathCopied = false
        }
    }

    val documentPicker = rememberDocumentPicker(
        onPicked = { attachments ->
            uploadError = null
            scope.launch {
                for (item in attachments) {
                    val bytesResult = withContext(Dispatchers.IO) {
                        readAttachmentBytes(context, item.uriString)
                    }
                    bytesResult
                        .onSuccess { bytes -> onUploadFile(joinRemoteFilePath(currentPath, item.displayName), bytes) }
                        .onFailure { err -> uploadError = err.message ?: "无法读取所选文件 ${item.displayName}" }
                }
            }
        },
        onError = { msg -> uploadError = msg },
    )

    if (isSleeping) {
        EnvironmentCenteredStateCard(
            icon = MochyIconName.Moon,
            title = "环境已休眠",
            body = "唤醒环境后即可浏览、预览和上传远端文件。",
            actionLabel = if (onWakeEnvironment != null) "唤醒并浏览文件" else null,
            onAction = onWakeEnvironment,
            modifier = modifier,
        )
        return
    }
    if (isOffline) {
        EnvironmentCenteredStateCard(
            icon = MochyIconName.WifiOff,
            title = "电脑已离线",
            body = "重新连接该电脑后即可浏览远端文件。",
            modifier = modifier,
        )
        return
    }

    val sortedEntries = remember(entries, isSelectionMatched) {
        if (!isSelectionMatched) {
            emptyList()
        } else {
            entries.sortedWith(
                compareByDescending<RemoteFileEntry> { it.isDir }
                    .thenBy { it.name.lowercase(Locale.ROOT) },
            )
        }
    }

    Box(modifier = modifier.fillMaxSize()) {
        Column(modifier = Modifier.fillMaxSize()) {
            FilesBreadcrumbToolbar(
                currentPath = currentPath,
                pathCopied = pathCopied,
                onBrowsePath = onBrowsePath,
                onCopyPath = {
                    val copied = MediaShareSaver.copyTextToClipboard(context, "Remote Path", currentPath)
                    if (copied.isSuccess) {
                        pathCopied = true
                    } else {
                        uploadError = copied.exceptionOrNull()?.message ?: "无法复制路径到剪贴板"
                    }
                },
                onUploadClick = { documentPicker.launch() },
                onRefreshClick = onRefresh,
            )

            EnvironmentErrorBanner(message = uploadError, onDismiss = { uploadError = null })

            if (sortedEntries.isEmpty()) {
                Box(
                    modifier = Modifier.fillMaxWidth().weight(1f),
                    contentAlignment = Alignment.Center,
                ) {
                    MochyText(
                        text = if (isLoading) "正在加载远端目录…" else "此目录为空",
                        style = MochyTheme.typography.caption,
                        color = tokens.ink3,
                    )
                }
            } else {
                LazyColumn(
                    modifier = Modifier.fillMaxWidth().weight(1f),
                    contentPadding = PaddingValues(horizontal = 12.dp, vertical = 6.dp),
                    verticalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    items(sortedEntries, key = { it.path }) { entry ->
                        RemoteFileRow(
                            entry = entry,
                            onClick = {
                                if (entry.isDir) onBrowsePath(entry.path) else onOpenRemoteFilePreview(entry)
                            },
                            onOpenActions = { if (isSelectionMatched) actionMenuEntry = entry },
                            onRequestDelete = {
                                if (isSelectionMatched) {
                                    pendingDelete = PendingRemoteDelete(envId, detailGeneration, entry)
                                }
                            },
                        )
                    }
                }
            }
        }

        RemoteFileActionSheet(
            entry = actionMenuEntry?.takeIf { isSelectionMatched },
            onOpen = { entry -> if (entry.isDir) onBrowsePath(entry.path) else onOpenRemoteFilePreview(entry) },
            onCopyPath = { entry ->
                val copied = MediaShareSaver.copyTextToClipboard(context, "Remote Path", entry.path)
                if (copied.isSuccess) {
                    pathCopied = true
                } else {
                    uploadError = copied.exceptionOrNull()?.message ?: "无法复制路径到剪贴板"
                }
            },
            onRequestDelete = { entry ->
                if (isSelectionMatched) {
                    pendingDelete = PendingRemoteDelete(envId, detailGeneration, entry)
                }
            },
            onDismiss = { actionMenuEntry = null },
        )

        val target = pendingDelete?.takeIf {
            isSelectionMatched && it.envId == envId && it.detailGeneration == detailGeneration
        }
        MochyConfirmDialog(
            visible = target != null,
            title = if (target?.entry?.isDir == true) "删除文件夹「${target.entry.name}」？" else "删除文件「${target?.entry?.name.orEmpty()}」？",
            body = "将从远端环境中删除 ${target?.entry?.path.orEmpty()}，此操作不可撤销。",
            confirmLabel = "删除",
            isDanger = true,
            onConfirm = {
                val confirmed = pendingDelete
                pendingDelete = null
                if (isSelectionMatched &&
                    confirmed != null &&
                    confirmed.envId == envId &&
                    confirmed.detailGeneration == detailGeneration &&
                    confirmed.entry.path.isNotBlank()
                ) {
                    onDeleteFile(confirmed.envId, confirmed.entry.path)
                }
            },
            onDismissRequest = { pendingDelete = null },
        )
    }
}

@Composable
private fun FilesBreadcrumbToolbar(
    currentPath: String,
    pathCopied: Boolean,
    onBrowsePath: (String) -> Unit,
    onCopyPath: () -> Unit,
    onUploadClick: () -> Unit,
    onRefreshClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val segments = remember(currentPath) { buildRemotePathSegments(currentPath) }

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 12.dp, vertical = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Row(
            modifier = Modifier.weight(1f).horizontalScroll(rememberScrollState()),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            segments.forEachIndexed { idx, segment ->
                if (idx > 0) {
                    MochyHugeicon(name = MochyIconName.ChevronRight, tint = tokens.ink3, size = 13.dp)
                }
                val isLast = idx == segments.lastIndex
                Box(
                    modifier = Modifier
                        .mochyClickable(
                            role = Role.Button,
                            feedback = MochyPressFeedback.NeutralFill,
                            shape = RoundedCornerShape(MochyRadius.Sm),
                            onClick = { onBrowsePath(segment.fullPath) },
                        )
                        .padding(horizontal = 6.dp, vertical = 6.dp),
                ) {
                    MochyText(
                        text = segment.label,
                        style = if (isLast) typography.captionMedium else typography.caption,
                        color = if (isLast) tokens.ink else tokens.ink2,
                        maxLines = 1,
                    )
                }
            }
        }
        MochyIconButton(onClick = onCopyPath, contentDescription = "复制当前路径", size = MochyIconButtonSize.Sm) {
            MochyHugeicon(
                name = if (pathCopied) MochyIconName.Check else MochyIconName.Copy,
                tint = if (pathCopied) tokens.okInk else tokens.ink2,
                size = 16.dp,
            )
        }
        MochyIconButton(onClick = onUploadClick, contentDescription = "上传文件", size = MochyIconButtonSize.Sm) {
            MochyHugeicon(name = MochyIconName.Upload, tint = tokens.ink2, size = 16.dp)
        }
        MochyIconButton(onClick = onRefreshClick, contentDescription = "刷新目录", size = MochyIconButtonSize.Sm) {
            MochyHugeicon(name = MochyIconName.RefreshCw, tint = tokens.ink2, size = 16.dp)
        }
    }
}

@Composable
private fun RemoteFileRow(
    entry: RemoteFileEntry,
    onClick: () -> Unit,
    onOpenActions: () -> Unit,
    onRequestDelete: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val tactile = LocalTactileEngine.current
    val rowShape = RoundedCornerShape(MochyRadius.Md)
    val hoverInteraction = remember(entry.path) { MutableInteractionSource() }
    val isHovered by hoverInteraction.collectIsHoveredAsState()
    val (iconName, iconTint) = resolveRemoteEntryIcon(entry, tokens.accentInk, tokens.okInk, tokens.runInk, tokens.ink2)

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = 48.dp)
            .clip(rowShape)
            .background(if (isHovered) tokens.fill1 else Color.Transparent, rowShape)
            .mochySecondaryClick(interactionSource = hoverInteraction) {
                tactile?.trigger(TactileBoundary.CONTEXT_MENU_LIFT)
                onOpenActions()
            }
            .mochyCombinedClickable(
                role = Role.Button,
                feedback = MochyPressFeedback.NeutralFill,
                shape = rowShape,
                onLongClickLabel = "更多操作",
                onLongClick = {
                    tactile?.trigger(TactileBoundary.CONTEXT_MENU_LIFT)
                    onOpenActions()
                },
                onClick = onClick,
            )
            .padding(start = 10.dp, end = 4.dp, top = 6.dp, bottom = 6.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(name = iconName, tint = iconTint, size = 17.dp)
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            MochyText(
                text = entry.name,
                style = typography.body,
                color = tokens.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            val meta = listOfNotNull(
                if (entry.isDir) null else formatByteSize(entry.sizeBytes),
                entry.modTime.takeIf { it.isNotBlank() },
            ).joinToString(" · ")
            if (meta.isNotEmpty()) {
                MochyText(
                    text = meta,
                    style = typography.meta,
                    color = tokens.ink3,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    tabularNums = true,
                )
            }
        }
        MochyIconButton(
            onClick = onRequestDelete,
            contentDescription = "删除 ${entry.name}",
            size = MochyIconButtonSize.Sm,
            variant = MochyButtonVariant.GhostDanger,
        ) {
            MochyHugeicon(name = MochyIconName.Trash2, tint = tokens.ink3, size = 15.dp)
        }
    }
}
