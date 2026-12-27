package com.mochy.android.features.chat.map

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyBadge
import com.mochy.android.designsystem.components.MochyBadgeVariant
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.TabletopPanePlacement
import com.mochy.android.designsystem.components.TabletopPaneTarget
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.islandGlass
import com.mochy.android.designsystem.materials.popoverGlass
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.ConversationTreeNode
import com.mochy.android.domain.chat.MessageRole
import com.mochy.android.domain.chat.SiblingForkIndex

@Composable
internal fun MapBreadcrumbPill(
    nodeCount: Int,
    focusedNode: ConversationTreeNode?,
    onClearFocus: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    Row(
        modifier = Modifier
            .height(44.dp)
            .islandGlass(shape = RoundedCornerShape(percent = 50), active = focusedNode != null)
            .padding(horizontal = 14.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (focusedNode != null) {
            MochyIconButton(
                onClick = onClearFocus,
                contentDescription = "返回总览",
                size = MochyIconButtonSize.Sm,
            ) {
                MochyHugeicon(name = MochyIconName.ArrowLeft, tint = tokens.accentInk, size = 15.dp)
            }
            MochyText(
                text = "节点详情",
                style = typography.captionMedium,
                color = tokens.accentInk,
                maxLines = 1,
            )
        } else {
            MochyHugeicon(name = MochyIconName.Layers, tint = tokens.ink2, size = 15.dp)
            MochyText(
                text = "会话总览",
                style = typography.captionMedium,
                color = tokens.ink,
                maxLines = 1,
            )
            MochyText(
                text = "$nodeCount 节点",
                style = typography.meta,
                color = tokens.ink3,
                maxLines = 1,
                tabularNums = true,
            )
        }
    }
}

@Composable
internal fun MapZoomControlsBar(
    isCompactChrome: Boolean,
    onZoomOut: () -> Unit,
    onRecenter: () -> Unit,
    onZoomIn: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    Row(
        modifier = modifier
            .popoverGlass(shape = RoundedCornerShape(MochyRadius.Md), elevation = MochyElevation.Elev2)
            .padding(if (isCompactChrome) 2.dp else 3.dp),
        horizontalArrangement = Arrangement.spacedBy(2.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyIconButton(onClick = onZoomOut, contentDescription = "缩小地图", size = MochyIconButtonSize.Sm) {
            MochyHugeicon(name = MochyIconName.Minus, tint = tokens.ink2, size = 16.dp)
        }
        MochyIconButton(onClick = onRecenter, contentDescription = "重置视图", size = MochyIconButtonSize.Sm) {
            MochyHugeicon(name = MochyIconName.Scan, tint = tokens.ink2, size = 16.dp)
        }
        MochyIconButton(onClick = onZoomIn, contentDescription = "放大地图", size = MochyIconButtonSize.Sm) {
            MochyHugeicon(name = MochyIconName.Plus, tint = tokens.ink2, size = 16.dp)
        }
    }
}

@Composable
internal fun FocusedNodeDetailSheet(
    node: ConversationTreeNode,
    siblingIndex: SiblingForkIndex?,
    onSelectSibling: (String) -> Unit,
    onSwitchBranch: () -> Unit,
    onForkNode: () -> Unit,
    onDismissDetail: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val sheetShape = RoundedCornerShape(MochyRadius.Xxl)
    Column(
        modifier = Modifier
            .widthIn(max = 460.dp)
            .fillMaxWidth()
            .popoverGlass(shape = sheetShape, elevation = MochyElevation.Elev2)
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Row(
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyBadge(
                    text = if (node.role == MessageRole.USER) "用户消息" else "助手节点",
                    variant = if (node.role == MessageRole.USER) MochyBadgeVariant.Brand else MochyBadgeVariant.Neutral,
                )
                if (!node.branchName.isNullOrBlank()) {
                    MochyText(
                        text = node.branchName,
                        style = typography.captionMedium,
                        color = tokens.ink2,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }

            Row(
                horizontalArrangement = Arrangement.spacedBy(4.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (siblingIndex != null) {
                    MochyIconButton(
                        onClick = { siblingIndex.prevSiblingId?.let(onSelectSibling) },
                        contentDescription = "上一个兄弟分支",
                        size = MochyIconButtonSize.Sm,
                        enabled = siblingIndex.prevSiblingId != null,
                    ) {
                        MochyHugeicon(name = MochyIconName.ChevronLeft, tint = tokens.ink2, size = 14.dp)
                    }
                    MochyText(
                        text = siblingIndex.label,
                        style = typography.metaMono,
                        color = tokens.ink2,
                        tabularNums = true,
                    )
                    MochyIconButton(
                        onClick = { siblingIndex.nextSiblingId?.let(onSelectSibling) },
                        contentDescription = "下一个兄弟分支",
                        size = MochyIconButtonSize.Sm,
                        enabled = siblingIndex.nextSiblingId != null,
                    ) {
                        MochyHugeicon(name = MochyIconName.ChevronRight, tint = tokens.ink2, size = 14.dp)
                    }
                }
                MochyIconButton(
                    onClick = onDismissDetail,
                    contentDescription = "收起详情",
                    size = MochyIconButtonSize.Sm,
                ) {
                    MochyHugeicon(name = MochyIconName.X, tint = tokens.ink2, size = 15.dp)
                }
            }
        }

        MochyText(
            text = node.summary.ifBlank { node.live?.liveText?.ifBlank { "无摘要内容" } ?: "无摘要内容" },
            style = typography.body,
            color = tokens.ink,
            maxLines = 4,
            overflow = TextOverflow.Ellipsis,
        )

        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            MochyButton(
                text = "从此分叉",
                onClick = onForkNode,
                variant = MochyButtonVariant.Quiet,
                size = MochyButtonSize.Md,
                modifier = Modifier.weight(1f),
            )
            MochyButton(
                text = "切换到此分支",
                onClick = onSwitchBranch,
                variant = MochyButtonVariant.Primary,
                size = MochyButtonSize.Md,
                modifier = Modifier.weight(1f),
            )
        }
    }
}

/**
 * Tabletop placement for [FocusedNodeDetailSheet]: clamps sheet height strictly inside the chosen
 * half-pane (falling back to the upper half when the lower half is insufficient) so the sheet
 * never straddles a horizontal fold crease.
 */
internal data class MapDetailTabletopLayout(
    val target: TabletopPaneTarget,
    val topPadDp: Float = 0f,
    val bottomPadDp: Float = 0f,
    val maxHeightDp: Float? = null,
)

internal fun resolveMapDetailTabletopLayout(
    placement: TabletopPanePlacement,
    topChromeClearanceDp: Float,
): MapDetailTabletopLayout = when (placement.target) {
    TabletopPaneTarget.FULL -> MapDetailTabletopLayout(target = TabletopPaneTarget.FULL)
    TabletopPaneTarget.LOWER -> MapDetailTabletopLayout(
        target = TabletopPaneTarget.LOWER,
        topPadDp = placement.containerTopPadDp,
        bottomPadDp = 0f,
        maxHeightDp = placement.maxContentHeightDp?.coerceAtLeast(0f),
    )
    TabletopPaneTarget.UPPER -> MapDetailTabletopLayout(
        target = TabletopPaneTarget.UPPER,
        topPadDp = topChromeClearanceDp,
        bottomPadDp = placement.containerBottomPadDp,
        maxHeightDp = placement.maxContentHeightDp?.let { (it - topChromeClearanceDp).coerceAtLeast(0f) },
    )
}
