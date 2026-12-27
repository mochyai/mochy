package com.mochy.android.features.chat.header

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.MochyTextLink
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.islandGlass
import com.mochy.android.designsystem.materials.noticeGlass
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.SubagentOrigin
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

/**
 * Floating glass island returning from a spawned subagent conversation to its parent branch (`HDR-03`).
 */
@Composable
fun SubagentParentLink(
    origin: SubagentOrigin,
    expanded: Boolean,
    onOpenParent: (String) -> Unit,
    modifier: Modifier = Modifier,
    compactWidth: Dp = 44.dp,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val tactile = LocalTactileEngine.current
    val interactionSource = remember { MutableInteractionSource() }
    val isPressed by interactionSource.collectIsPressedAsState()

    val parentLabel = remember(origin) {
        origin.parentTitle?.takeIf { it.isNotBlank() }
            ?: origin.spawnedByAgentName?.takeIf { it.isNotBlank() }
            ?: "父会话"
    }
    val shape = if (expanded || compactWidth < 44.dp) RoundedCornerShape(percent = 50) else CircleShape

    Box(
        modifier = modifier
            .height(44.dp)
            .let { mod ->
                if (!expanded) mod.width(compactWidth) else mod.defaultMinSize(minWidth = compactWidth)
            }
            .semantics { contentDescription = "返回父会话：$parentLabel" }
            .islandGlass(shape = shape, active = false, hovered = isPressed)
            .mochyClickable(
                role = Role.Button,
                feedback = MochyPressFeedback.None,
                shape = shape,
                interactionSource = interactionSource,
                onClick = {
                    tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                    onOpenParent(origin.parentBranchId)
                },
            ),
        contentAlignment = Alignment.Center,
    ) {
        if (expanded) {
            Row(
                modifier = Modifier
                    .widthIn(max = 256.dp)
                    .padding(horizontal = 14.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyHugeicon(
                    name = MochyIconName.ArrowLeft,
                    tint = tokens.ink2,
                    size = 16.dp,
                )
                MochyText(
                    text = parentLabel,
                    style = typography.captionMedium,
                    color = tokens.ink2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        } else {
            MochyHugeicon(
                name = MochyIconName.ArrowLeft,
                tint = tokens.ink2,
                size = 16.dp,
            )
        }
    }
}

/**
 * Floating glass banner displayed beneath [ChatHeaderIslands] while viewing a historical
 * non-leaf node via `EntryView` (`HDR-03`).
 */
@Composable
fun ChatEntryViewBanner(
    visible: Boolean,
    onLeaveEntryView: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion

    AnimatedVisibility(
        visible = visible,
        modifier = modifier,
        enter = fadeIn(MochyMotion.fadeSpec(reducedMotion)),
        exit = fadeOut(MochyMotion.fadeSpec(reducedMotion)),
    ) {
        Row(
            modifier = Modifier
                .defaultMinSize(minHeight = 32.dp)
                .noticeGlass(statusSoftColor = tokens.accentFill1, shape = CircleShape)
                .padding(start = 14.dp, end = 10.dp, top = 4.dp, bottom = 4.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyHugeicon(
                name = MochyIconName.GitFork,
                tint = tokens.accentInk,
                size = 14.dp,
            )
            MochyText(
                text = "正在浏览历史节点 · 发送消息将从此分叉",
                style = typography.captionMedium,
                color = tokens.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f, fill = false),
            )
            MochyTextLink(
                text = "回到当前末尾",
                onClick = onLeaveEntryView,
            )
        }
    }
}
