package com.mochy.android.features.sidebar

import androidx.activity.compose.BackHandler
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.paneTitle
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.icons.MochyPinIcon
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.popoverGlass
import com.mochy.android.designsystem.tokens.EscapePriority
import com.mochy.android.designsystem.tokens.LocalMochyEscapeRegistrar
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.BranchSummary

/**
 * Layer-3 frosted glass context menu (`popoverGlass`) triggered by a `400ms` long-press sink.
 */
@Composable
fun ConversationContextMenuOverlay(
    branch: BranchSummary?,
    onDismissRequest: () -> Unit,
    onTogglePin: (BranchSummary) -> Unit,
    onToggleRead: (BranchSummary) -> Unit,
    onRequestRename: (BranchSummary) -> Unit,
    onRequestDelete: (BranchSummary) -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val escapeRegistrar = LocalMochyEscapeRegistrar.current
    val currentOnDismiss by rememberUpdatedState(onDismissRequest)
    val visible = branch != null

    BackHandler(enabled = visible, onBack = onDismissRequest)
    DisposableEffect(visible, escapeRegistrar) {
        if (!visible || escapeRegistrar == null) {
            onDispose {}
        } else {
            val unregister = escapeRegistrar.register(EscapePriority.MODAL_DIALOG) {
                currentOnDismiss()
                true
            }
            onDispose { unregister() }
        }
    }

    Box(modifier = modifier.fillMaxSize()) {
        AnimatedVisibility(
            visible = visible,
            enter = fadeIn(animationSpec = MochyMotion.fadeSpec(reducedMotion)),
            exit = fadeOut(animationSpec = MochyMotion.fadeSpec(reducedMotion)),
        ) {
            Box(
                modifier = Modifier
                    .fillMaxSize()
                    .background(tokens.dialogBackdrop)
                    .clickable(
                        interactionSource = remember { MutableInteractionSource() },
                        indication = null,
                        onClick = onDismissRequest,
                    ),
            )
        }

        AnimatedVisibility(
            visible = visible,
            modifier = Modifier.align(Alignment.Center),
            enter = fadeIn(animationSpec = MochyMotion.fadeSpec(reducedMotion)) +
                scaleIn(
                    initialScale = if (reducedMotion) 1f else 0.94f,
                    animationSpec = MochyMotion.popSpec(reducedMotion),
                ),
            exit = fadeOut(animationSpec = MochyMotion.fadeSpec(reducedMotion)) +
                scaleOut(
                    targetScale = if (reducedMotion) 1f else 0.96f,
                    animationSpec = MochyMotion.fadeSpec(reducedMotion),
                ),
        ) {
            val target = branch ?: return@AnimatedVisibility
            val menuShape = RoundedCornerShape(MochyRadius.Lg)

            Column(
                modifier = Modifier
                    .padding(horizontal = 24.dp)
                    .widthIn(min = 236.dp, max = 320.dp)
                    .semantics { paneTitle = "对话操作" }
                    .popoverGlass(shape = menuShape, highOcclusionModal = false, elevation = MochyElevation.Elev2)
                    .clickable(interactionSource = remember { MutableInteractionSource() }, indication = null, onClick = {})
                    .padding(6.dp)
                    .testTag("sidebar.contextMenu"),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                MochyText(
                    text = target.title.ifBlank { "新对话" },
                    style = typography.captionMedium,
                    color = tokens.ink2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.padding(horizontal = 10.dp, vertical = 6.dp),
                )

                ContextMenuActionRow(
                    label = if (target.pinned) "取消置顶" else "置顶",
                    tint = tokens.ink,
                    onClick = {
                        onDismissRequest()
                        onTogglePin(target)
                    },
                ) {
                    if (target.pinned) {
                        MochyHugeicon(MochyIconName.PinOff, tint = tokens.ink2, size = 16.dp)
                    } else {
                        MochyPinIcon(tint = tokens.ink2, size = 14.dp, reducedMotion = reducedMotion)
                    }
                }

                ContextMenuActionRow(
                    label = if (target.hasUnread) "标为已读" else "标为未读",
                    tint = tokens.ink,
                    onClick = {
                        onDismissRequest()
                        onToggleRead(target)
                    },
                ) {
                    MochyHugeicon(
                        name = if (target.hasUnread) MochyIconName.Check else MochyIconName.SquareUnread,
                        tint = tokens.ink2,
                        size = 16.dp,
                    )
                }

                ContextMenuActionRow(
                    label = "重命名",
                    tint = tokens.ink,
                    onClick = {
                        onDismissRequest()
                        onRequestRename(target)
                    },
                ) {
                    MochyHugeicon(MochyIconName.Pencil, tint = tokens.ink2, size = 16.dp)
                }

                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 6.dp, vertical = 4.dp)
                        .height(1.dp)
                        .background(tokens.line),
                )

                ContextMenuActionRow(
                    label = "删除",
                    tint = tokens.dangerInk,
                    onClick = {
                        onDismissRequest()
                        onRequestDelete(target)
                    },
                ) {
                    MochyHugeicon(MochyIconName.Trash2, tint = tokens.dangerInk, size = 16.dp)
                }
            }
        }
    }
}

@Composable
private fun ContextMenuActionRow(
    label: String,
    tint: Color,
    onClick: () -> Unit,
    icon: @Composable () -> Unit,
) {
    val shape = RoundedCornerShape(MochyRadius.Md)
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 42.dp)
            .clip(shape)
            .mochyClickable(
                role = Role.Button,
                feedback = MochyPressFeedback.NeutralFill,
                shape = shape,
                onClickLabel = label,
                onClick = onClick,
            )
            .padding(horizontal = 10.dp, vertical = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        icon()
        MochyText(text = label, style = MochyTheme.typography.body, color = tint, maxLines = 1)
    }
}
