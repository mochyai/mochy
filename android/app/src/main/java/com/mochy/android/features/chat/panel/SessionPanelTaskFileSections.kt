package com.mochy.android.features.chat.panel

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.BackgroundTaskRecord
import com.mochy.android.domain.workspace.RemoteFileEntry

@Composable
internal fun SessionTasksSection(
    tasks: List<BackgroundTaskRecord>,
    onCancelTask: (String) -> Unit,
) {
    var showFinished by remember { mutableStateOf(false) }
    val runningTasks = remember(tasks) { tasks.filter { it.isRunning } }
    val finishedTasks = remember(tasks) { tasks.filterNot { it.isRunning } }

    if (tasks.isEmpty()) {
        EmptySectionPlaceholder("没有运行中的后台任务。")
        return
    }

    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        if (runningTasks.isEmpty()) {
            EmptySectionPlaceholder("没有运行中的后台任务。")
        } else {
            runningTasks.forEach { task ->
                TaskRowCard(task = task, onCancel = { onCancelTask(task.id) })
            }
        }
        if (finishedTasks.isNotEmpty()) {
            CollapsibleFinishedHeader(
                count = finishedTasks.size,
                expanded = showFinished,
                onToggle = { showFinished = !showFinished },
            )
            if (showFinished) {
                finishedTasks.forEach { task ->
                    TaskRowCard(
                        task = task,
                        onCancel = null,
                        modifier = Modifier.graphicsLayer { alpha = 0.60f },
                    )
                }
            }
        }
    }
}

@Composable
private fun TaskRowCard(
    task: BackgroundTaskRecord,
    onCancel: (() -> Unit)?,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val rowShape = RoundedCornerShape(MochyRadius.Md)
    Row(
        modifier = modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 44.dp)
            .clip(rowShape)
            .background(tokens.fill1, rowShape)
            .padding(horizontal = 12.dp, vertical = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(
            modifier = Modifier
                .size(28.dp)
                .clip(RoundedCornerShape(MochyRadius.Md))
                .background(if (task.isRunning) tokens.runSoft else tokens.fill2),
            contentAlignment = Alignment.Center,
        ) {
            MochyHugeicon(
                name = MochyIconName.TerminalSquare,
                tint = if (task.isRunning) tokens.runInk else tokens.ink2,
                size = 15.dp,
            )
        }
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            MochyText(
                text = task.toolName.ifBlank { task.id },
                style = typography.captionMedium,
                color = tokens.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            val subtitle = when {
                !task.failureReason.isNullOrBlank() -> task.failureReason
                task.cancelRequested -> "正在停止…"
                task.isRunning && task.rounds > 0 -> "运行中 · 第 ${task.rounds} 轮"
                task.isRunning -> "运行中"
                else -> task.status
            }
            MochyText(
                text = subtitle,
                style = typography.meta,
                color = if (!task.failureReason.isNullOrBlank()) tokens.dangerInk else tokens.ink2,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                tabularNums = true,
            )
        }
        if (onCancel != null && task.isRunning) {
            MochyButton(
                text = if (task.cancelRequested) "停止中" else "停止",
                onClick = onCancel,
                variant = MochyButtonVariant.GhostDanger,
                size = MochyButtonSize.Sm,
                enabled = !task.cancelRequested,
            )
        }
    }
}

@Composable
internal fun SessionFilesSection(
    files: List<RemoteFileEntry>,
    onOpenFilePreview: (RemoteFileEntry) -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    if (files.isEmpty()) {
        EmptySectionPlaceholder("本会话还没有相关文件。")
        return
    }
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        files.forEach { file ->
            val icon = resolveFileIcon(file)
            val rowShape = RoundedCornerShape(MochyRadius.Md)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .defaultMinSize(minHeight = 44.dp)
                    .clip(rowShape)
                    .background(tokens.fill1, rowShape)
                    .mochyClickable(
                        role = Role.Button,
                        feedback = MochyPressFeedback.RaisedNeutralFill,
                        shape = rowShape,
                        onClick = { onOpenFilePreview(file) },
                    )
                    .padding(horizontal = 12.dp, vertical = 8.dp),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyHugeicon(name = icon, tint = tokens.ink2, size = 16.dp)
                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    MochyText(
                        text = file.name.ifBlank { file.path },
                        style = typography.captionMedium,
                        color = tokens.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    val meta = buildString {
                        if (file.path.isNotBlank() && file.path != file.name) {
                            append(file.path)
                            append(" · ")
                        }
                        append(formatSessionFileSize(file.sizeBytes))
                    }
                    MochyText(
                        text = meta,
                        style = typography.meta,
                        color = tokens.ink3,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        tabularNums = true,
                    )
                }
                MochyHugeicon(name = MochyIconName.ChevronRight, tint = tokens.ink3, size = 14.dp)
            }
        }
    }
}

private fun resolveFileIcon(file: RemoteFileEntry): MochyIconName {
    if (file.isDir) return MochyIconName.Folder
    val ext = file.name.substringAfterLast('.', "").lowercase()
    return when (ext) {
        "png", "jpg", "jpeg", "webp", "gif", "svg" -> MochyIconName.Image
        "md", "txt", "pdf", "csv" -> MochyIconName.FileText
        "kt", "java", "ts", "tsx", "js", "py", "go", "rs", "json", "yaml", "yml" -> MochyIconName.Code2
        else -> MochyIconName.File
    }
}
