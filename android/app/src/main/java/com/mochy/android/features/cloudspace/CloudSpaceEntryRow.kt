package com.mochy.android.features.cloudspace

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.expandHorizontally
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkHorizontally
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsHoveredAsState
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
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyCombinedClickable
import com.mochy.android.designsystem.components.mochySecondaryClick
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.mochyElevation
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.designsystem.tokens.MochyTokens
import com.mochy.android.designsystem.tokens.ProvidePromotedQuietInk
import com.mochy.android.domain.workspace.CloudSpaceEntry
import com.mochy.android.domain.workspace.CloudSpacePathRules
import com.mochy.android.domain.workspace.FilePreviewKind
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

private enum class EntryIconTone {
    ACCENT,
    OK,
    RUN,
    INK2,
    INK3,
}

/**
 * Single directory or file row in the Cloud Space browser with file-type icon, size & modified
 * metadata, animated multi-select checkbox, tap navigation/preview, and long-press / overflow menu.
 */
@Composable
fun CloudSpaceEntryRow(
    entry: CloudSpaceEntry,
    isSelectionMode: Boolean,
    isSelected: Boolean,
    onOpenDirectory: (CloudSpaceEntry) -> Unit,
    onOpenFilePreview: (CloudSpaceEntry) -> Unit,
    onToggleSelect: (String) -> Unit,
    onOpenActions: (CloudSpaceEntry) -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val tactile = LocalTactileEngine.current
    val rowShape = RoundedCornerShape(MochyRadius.Md)
    val hoverInteraction = remember(entry.id) { MutableInteractionSource() }
    val isHovered by hoverInteraction.collectIsHoveredAsState()

    val rowBg by animateColorAsState(
        targetValue = when {
            isSelected -> tokens.fill2
            isHovered -> tokens.fill1
            else -> Color.Transparent
        },
        animationSpec = MochyMotion.fadeSpec(reducedMotion),
        label = "cloudspace_row_bg",
    )

    val rowContent: @Composable () -> Unit = {
        val activeTokens = MochyTheme.tokens
        val typography = MochyTheme.typography
        val (iconName, iconTone) = remember(entry.name, entry.isDir, entry.contentType) {
            resolveCloudSpaceEntryIcon(entry)
        }
        val iconTint = resolveEntryIconTint(activeTokens, iconTone)
        val metadataLine = remember(entry.isDir, entry.sizeBytes, entry.updatedAt) {
            buildEntryMetadataText(entry)
        }

        Row(
            modifier = modifier
                .fillMaxWidth()
                .defaultMinSize(minHeight = 52.dp)
                .graphicsLayer { alpha = if (entry.isHidden && !isSelected) 0.80f else 1f }
                .let { mod ->
                    if (isSelected) mod.mochyElevation(MochyElevation.Elev0, rowShape) else mod
                }
                .clip(rowShape)
                .background(rowBg, rowShape)
                .mochySecondaryClick(interactionSource = hoverInteraction) {
                    tactile?.trigger(TactileBoundary.CONTEXT_MENU_LIFT)
                    onOpenActions(entry)
                }
                .mochyCombinedClickable(
                    role = if (isSelectionMode) Role.Checkbox else Role.Button,
                    feedback = if (isSelected) MochyPressFeedback.None else MochyPressFeedback.NeutralFill,
                    shape = rowShape,
                    onClickLabel = if (entry.isDir) "打开文件夹" else "预览文件",
                    onLongClickLabel = "更多操作",
                    onLongClick = {
                        tactile?.trigger(TactileBoundary.CONTEXT_MENU_LIFT)
                        onOpenActions(entry)
                    },
                    onClick = {
                        when {
                            isSelectionMode -> {
                                tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                                onToggleSelect(entry.id)
                            }
                            entry.isDir -> {
                                tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                                onOpenDirectory(entry)
                            }
                            else -> onOpenFilePreview(entry)
                        }
                    },
                )
                .padding(start = 10.dp, end = 4.dp, top = 6.dp, bottom = 6.dp),
            horizontalArrangement = Arrangement.spacedBy(10.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            AnimatedVisibility(
                visible = isSelectionMode,
                enter = fadeIn(MochyMotion.fadeSpec(reducedMotion)) +
                    expandHorizontally(MochyMotion.layoutSpec(reducedMotion)),
                exit = fadeOut(MochyMotion.fadeSpec(reducedMotion)) +
                    shrinkHorizontally(MochyMotion.layoutSpec(reducedMotion)),
            ) {
                SelectionCheckbox(checked = isSelected)
            }

            Box(
                modifier = Modifier
                    .size(32.dp)
                    .clip(RoundedCornerShape(MochyRadius.Sm))
                    .background(activeTokens.fill1, RoundedCornerShape(MochyRadius.Sm)),
                contentAlignment = Alignment.Center,
            ) {
                MochyHugeicon(name = iconName, tint = iconTint, size = 18.dp)
            }

            Column(
                modifier = Modifier.weight(1f),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                if (entry.hasDistinctSessionTitle) {
                    MochyText(
                        text = entry.sessionTree?.title?.trim().orEmpty(),
                        style = typography.body,
                        color = activeTokens.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    MochyText(
                        text = CloudSpacePathRules.abbreviateSessionUuidMiddle(entry.name),
                        style = typography.metaMono,
                        color = activeTokens.ink3,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                } else {
                    MochyText(
                        text = entry.name,
                        style = typography.body,
                        color = activeTokens.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    if (metadataLine.isNotEmpty()) {
                        MochyText(
                            text = metadataLine,
                            style = typography.meta,
                            color = activeTokens.ink3,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            tabularNums = true,
                        )
                    }
                }
            }

            if (!isSelectionMode) {
                MochyIconButton(
                    onClick = {
                        tactile?.trigger(TactileBoundary.CONTEXT_MENU_LIFT)
                        onOpenActions(entry)
                    },
                    contentDescription = "更多操作：${entry.name}",
                    size = MochyIconButtonSize.Sm,
                ) {
                    MochyHugeicon(name = MochyIconName.MoreVertical, tint = activeTokens.ink3, size = 16.dp)
                }
            }
        }
    }

    if (isSelected) {
        ProvidePromotedQuietInk(content = rowContent)
    } else {
        rowContent()
    }
}

@Composable
private fun SelectionCheckbox(checked: Boolean) {
    val tokens = MochyTheme.tokens
    val shape = RoundedCornerShape(MochyRadius.Sm)
    Box(
        modifier = Modifier
            .size(18.dp)
            .clip(shape)
            .background(if (checked) tokens.accent else Color.Transparent, shape)
            .border(
                width = 1.5.dp,
                color = if (checked) tokens.accent else tokens.lineStrong,
                shape = shape,
            ),
        contentAlignment = Alignment.Center,
    ) {
        if (checked) {
            MochyHugeicon(name = MochyIconName.Check, tint = tokens.onAccent, size = 12.dp, strokeWidth = 2.dp)
        }
    }
}

private fun resolveCloudSpaceEntryIcon(entry: CloudSpaceEntry): Pair<MochyIconName, EntryIconTone> {
    if (entry.isDir) {
        val dirIcon = when (entry.name) {
            "Documents" -> MochyIconName.FileText
            "Pictures" -> MochyIconName.Image
            "Projects" -> MochyIconName.Code2
            "Downloads" -> MochyIconName.Download
            "Uploads" -> MochyIconName.Upload
            "memories" -> MochyIconName.BookOpenText
            "skills" -> MochyIconName.Zap
            else -> MochyIconName.Folder
        }
        return dirIcon to EntryIconTone.ACCENT
    }
    return when (entry.previewKind) {
        FilePreviewKind.IMAGE -> MochyIconName.Image to EntryIconTone.OK
        FilePreviewKind.CODE,
        FilePreviewKind.CSV,
        FilePreviewKind.JSON,
        -> MochyIconName.Code2 to EntryIconTone.RUN
        FilePreviewKind.MARKDOWN,
        FilePreviewKind.PDF,
        FilePreviewKind.TEXT,
        -> MochyIconName.FileText to EntryIconTone.INK2
        FilePreviewKind.BINARY -> MochyIconName.File to EntryIconTone.INK3
    }
}

private fun resolveEntryIconTint(tokens: MochyTokens, tone: EntryIconTone): Color = when (tone) {
    EntryIconTone.ACCENT -> tokens.accentInk
    EntryIconTone.OK -> tokens.okInk
    EntryIconTone.RUN -> tokens.runInk
    EntryIconTone.INK2 -> tokens.ink2
    EntryIconTone.INK3 -> tokens.ink3
}

private fun buildEntryMetadataText(entry: CloudSpaceEntry): String {
    val parts = ArrayList<String>(2)
    if (entry.isDir) {
        parts.add("文件夹")
    } else if (entry.sizeBytes >= 0L) {
        parts.add(formatCloudSpaceBytes(entry.sizeBytes))
    }
    val timeLabel = formatCloudSpaceTimestamp(entry.updatedAt)
    if (timeLabel.isNotEmpty()) {
        parts.add(timeLabel)
    }
    return parts.joinToString(" · ")
}
