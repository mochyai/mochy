package com.mochy.android.app

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochySheetScaffold
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.EscapePriority
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.BranchSummary

/**
 * Layer-3 glass target-conversation picker for inbound `ACTION_SEND` / `ACTION_SEND_MULTIPLE`
 * share payloads. Routes text, links, images, and files directly into a new or recent draft.
 */
@Composable
internal fun InboundShareSheet(
    payload: InboundSharePayload?,
    recentBranches: List<BranchSummary>,
    onSelectNewConversation: () -> Unit,
    onSelectBranch: (String) -> Unit,
    onDismiss: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val adaptiveMetrics = LocalMochyAdaptiveMetrics.current
    val isCompactHeight = adaptiveMetrics.isShortLandscapeCompact || adaptiveMetrics.heightDp < 480f
    val horizontalPad = if (adaptiveMetrics.isUltraNarrowCompact) 12.dp else 16.dp
    val verticalPad = if (isCompactHeight) 6.dp else 10.dp
    val listMaxHeight = when {
        isCompactHeight -> 148.dp
        adaptiveMetrics.isTabletopHalfOpened && adaptiveMetrics.tabletopSplitBottomDp != null ->
            (adaptiveMetrics.tabletopSplitBottomDp - 196f).coerceIn(120f, 280f).dp
        else -> 280.dp
    }

    MochySheetScaffold(
        visible = payload != null,
        onDismissRequest = onDismiss,
        sheetTitle = "分享到对话",
        maxWidth = 520.dp,
        escapePriority = EscapePriority.ROOT_MODAL,
    ) {
        if (payload == null) return@MochySheetScaffold
        Column(
            modifier = Modifier
                .widthIn(max = 520.dp)
                .fillMaxWidth()
                .padding(horizontal = horizontalPad, vertical = verticalPad),
            verticalArrangement = Arrangement.spacedBy(if (isCompactHeight) 8.dp else 12.dp),
        ) {
            Column(verticalArrangement = Arrangement.spacedBy(if (isCompactHeight) 2.dp else 4.dp)) {
                MochyText(text = "分享到对话", style = typography.heading, color = tokens.ink)
                val summaryParts = buildList {
                    if (payload.formattedText.isNotBlank()) add(payload.formattedText.take(80))
                    if (payload.items.isNotEmpty()) add("${payload.items.size} 个附件")
                    if (payload.truncatedItemCount > 0) add("已截取前 ${InboundShareParser.MAX_SHARED_ITEMS} 个")
                }
                MochyText(
                    text = summaryParts.joinToString(" · "),
                    style = typography.caption,
                    color = tokens.ink2,
                    maxLines = if (isCompactHeight) 1 else 2,
                    overflow = TextOverflow.Ellipsis,
                )
            }

            ShareTargetRow(
                icon = MochyIconName.Plus,
                title = "新建对话",
                subtitle = "将分享内容放入新草稿",
                emphasized = true,
                compact = isCompactHeight,
                onClick = onSelectNewConversation,
            )

            if (recentBranches.isNotEmpty()) {
                MochyText(
                    text = "最近对话",
                    style = typography.meta,
                    color = tokens.ink3,
                    modifier = Modifier.padding(start = 4.dp),
                )
                LazyColumn(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(max = listMaxHeight),
                    verticalArrangement = Arrangement.spacedBy(if (isCompactHeight) 4.dp else 6.dp),
                ) {
                    items(recentBranches, key = { it.id }) { branch ->
                        ShareTargetRow(
                            icon = MochyIconName.MessageSquare,
                            title = branch.title.ifBlank { "未命名对话" },
                            subtitle = "添加到该会话草稿",
                            emphasized = false,
                            compact = isCompactHeight,
                            onClick = { onSelectBranch(branch.id) },
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun ShareTargetRow(
    icon: MochyIconName,
    title: String,
    subtitle: String,
    emphasized: Boolean,
    compact: Boolean,
    onClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val shape = RoundedCornerShape(MochyRadius.Lg)

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(if (emphasized) tokens.accentFill1 else tokens.fill1, shape)
            .mochyClickable(
                feedback = if (emphasized) MochyPressFeedback.AccentFill else MochyPressFeedback.RaisedNeutralFill,
                shape = shape,
                onClick = onClick,
            )
            .padding(horizontal = if (compact) 10.dp else 12.dp, vertical = if (compact) 7.dp else 10.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(
            modifier = Modifier
                .size(if (compact) 28.dp else 32.dp)
                .clip(RoundedCornerShape(MochyRadius.Md))
                .background(if (emphasized) tokens.accent else tokens.fill2, RoundedCornerShape(MochyRadius.Md)),
            contentAlignment = Alignment.Center,
        ) {
            MochyHugeicon(
                name = icon,
                tint = if (emphasized) tokens.onAccent else tokens.ink2,
                size = if (compact) 14.dp else 16.dp,
            )
        }
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            MochyText(
                text = title,
                style = typography.bodyMedium,
                color = if (emphasized) tokens.accentInk else tokens.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            MochyText(
                text = subtitle,
                style = typography.caption,
                color = tokens.ink3,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}
