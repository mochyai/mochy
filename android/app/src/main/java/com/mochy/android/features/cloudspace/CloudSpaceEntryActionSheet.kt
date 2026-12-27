package com.mochy.android.features.cloudspace

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochySheetScaffold
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.CloudSpaceEntry
import com.mochy.android.domain.workspace.CloudSpacePathRules

/**
 * Overflow / long-press action sheet for a single Cloud Space entry (open, quote into chat,
 * copy path, inspect references, rename, move, multi-select, and delete).
 */
@Composable
internal fun CloudSpaceEntryActionSheet(
    entry: CloudSpaceEntry?,
    onOpen: (CloudSpaceEntry) -> Unit,
    onQuoteToChat: (CloudSpaceEntry) -> Unit,
    onCopyPath: (CloudSpaceEntry) -> Unit,
    onInspectReferences: (CloudSpaceEntry) -> Unit,
    onRename: (CloudSpaceEntry) -> Unit,
    onMove: (CloudSpaceEntry) -> Unit,
    onStartMultiSelect: (CloudSpaceEntry) -> Unit,
    onDelete: (CloudSpaceEntry) -> Unit,
    onDismiss: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography

    MochySheetScaffold(
        visible = entry != null,
        onDismissRequest = onDismiss,
        sheetTitle = entry?.name ?: "操作",
    ) {
        if (entry != null) {
            val spaceRef = CloudSpacePathRules.toSpaceColonReference(entry.path) ?: entry.path
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(start = 12.dp, end = 12.dp, top = 2.dp, bottom = 14.dp),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                Column(
                    modifier = Modifier.padding(horizontal = 8.dp, vertical = 6.dp),
                    verticalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    MochyText(
                        text = entry.name,
                        style = typography.heading,
                        color = tokens.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    MochyText(
                        text = spaceRef,
                        style = typography.metaMono,
                        color = tokens.ink3,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }

                ActionSheetRow(
                    icon = if (entry.isDir) MochyIconName.FolderOpen else MochyIconName.Eye,
                    label = if (entry.isDir) "打开文件夹" else "预览文件",
                    onClick = {
                        onDismiss()
                        onOpen(entry)
                    },
                )
                ActionSheetRow(
                    icon = MochyIconName.Quote,
                    label = "引用到对话 (@space)",
                    accent = true,
                    onClick = {
                        onDismiss()
                        onQuoteToChat(entry)
                    },
                )
                ActionSheetRow(
                    icon = MochyIconName.Copy,
                    label = "复制路径",
                    onClick = {
                        onDismiss()
                        onCopyPath(entry)
                    },
                )
                if (!entry.isDir) {
                    ActionSheetRow(
                        icon = MochyIconName.MessageSquare,
                        label = "查看引用会话",
                        onClick = {
                            onDismiss()
                            onInspectReferences(entry)
                        },
                    )
                }
                ActionSheetRow(
                    icon = MochyIconName.Pencil,
                    label = "重命名",
                    onClick = {
                        onDismiss()
                        onRename(entry)
                    },
                )
                ActionSheetRow(
                    icon = MochyIconName.FolderUp,
                    label = "移动到…",
                    onClick = {
                        onDismiss()
                        onMove(entry)
                    },
                )
                ActionSheetRow(
                    icon = MochyIconName.CheckSquare,
                    label = "多选",
                    onClick = {
                        onDismiss()
                        onStartMultiSelect(entry)
                    },
                )

                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(vertical = 4.dp, horizontal = 8.dp)
                        .height(0.5.dp)
                        .background(tokens.line),
                )

                ActionSheetRow(
                    icon = MochyIconName.Trash2,
                    label = "删除",
                    danger = true,
                    onClick = {
                        onDismiss()
                        onDelete(entry)
                    },
                )
            }
        }
    }
}

@Composable
private fun ActionSheetRow(
    icon: MochyIconName,
    label: String,
    onClick: () -> Unit,
    accent: Boolean = false,
    danger: Boolean = false,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val fg = when {
        danger -> tokens.dangerInk
        accent -> tokens.accentInk
        else -> tokens.ink
    }
    val iconTint = when {
        danger -> tokens.dangerInk
        accent -> tokens.accentInk
        else -> tokens.ink2
    }

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 44.dp)
            .mochyClickable(
                role = Role.Button,
                feedback = MochyPressFeedback.NeutralFill,
                shape = RoundedCornerShape(MochyRadius.Md),
                onClick = onClick,
            )
            .padding(horizontal = 10.dp, vertical = 10.dp),
        horizontalArrangement = Arrangement.spacedBy(12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(name = icon, tint = iconTint, size = 18.dp)
        MochyText(
            text = label,
            style = typography.body,
            color = fg,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}
