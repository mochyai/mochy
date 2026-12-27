package com.mochy.android.features.chat.composer

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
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
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyBadge
import com.mochy.android.designsystem.components.MochyBadgeVariant
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.QueuedDeliveryMode
import com.mochy.android.domain.chat.QueuedTurn
import com.mochy.android.domain.chat.QueuedTurnSyncState
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

/**
 * Active-run inbox queue strip stacked above the composer card displaying queued [QueuedTurn]
 * items with immediate interrupt (`SEND_NOW`), wait-until-end (`DEFER`), and withdraw-to-draft
 * actions.
 */
@Composable
fun QueuedTurnsStrip(
    queuedTurns: List<QueuedTurn>,
    onUpdateDeliveryMode: (turnId: String, mode: QueuedDeliveryMode) -> Unit,
    onWithdrawToDraft: (QueuedTurn) -> Unit,
    modifier: Modifier = Modifier,
    onRetryUncertain: ((QueuedTurn) -> Unit)? = null,
) {
    if (queuedTurns.isEmpty()) return

    val tokens = MochyTheme.tokens
    val tactile = LocalTactileEngine.current
    val containerShape = RoundedCornerShape(MochyRadius.Lg)

    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(containerShape)
            .background(tokens.fill1, containerShape)
            .padding(horizontal = 12.dp, vertical = 8.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyText(
                text = "还没发出 · 运行中排队 (${queuedTurns.size})",
                style = MochyTheme.typography.captionMedium,
                color = tokens.ink2,
                tabularNums = true,
                maxLines = 1,
            )
            DashedQueueDivider(modifier = Modifier.weight(1f))
        }

        queuedTurns.forEach { turn ->
            QueuedTurnRowCard(
                turn = turn,
                onSendNow = {
                    tactile?.trigger(TactileBoundary.SEND_LANDING)
                    onUpdateDeliveryMode(turn.id, QueuedDeliveryMode.SEND_NOW)
                },
                onToggleDefer = {
                    tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                    val isDeferred = turn.mode == QueuedDeliveryMode.DEFER ||
                        turn.mode == QueuedDeliveryMode.RUN_END
                    val nextMode = if (isDeferred) {
                        QueuedDeliveryMode.NEXT_CALL
                    } else {
                        QueuedDeliveryMode.DEFER
                    }
                    onUpdateDeliveryMode(turn.id, nextMode)
                },
                onWithdraw = {
                    tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                    onWithdrawToDraft(turn)
                },
                onRetry = onRetryUncertain?.let { retry ->
                    {
                        tactile?.trigger(TactileBoundary.SEND_LANDING)
                        retry(turn)
                    }
                },
            )
        }
    }
}

@Composable
private fun QueuedTurnRowCard(
    turn: QueuedTurn,
    onSendNow: () -> Unit,
    onToggleDefer: () -> Unit,
    onWithdraw: () -> Unit,
    onRetry: (() -> Unit)?,
) {
    val tokens = MochyTheme.tokens
    val cardShape = RoundedCornerShape(
        topStart = MochyRadius.Lg,
        topEnd = MochyRadius.Lg,
        bottomEnd = MochyRadius.Sm,
        bottomStart = MochyRadius.Lg,
    )
    val isLocked = turn.syncState == QueuedTurnSyncState.SENDING_NOW ||
        turn.syncState == QueuedTurnSyncState.WITHDRAWING ||
        turn.syncState == QueuedTurnSyncState.DELIVERED
    val isDeferred = turn.mode == QueuedDeliveryMode.DEFER ||
        turn.mode == QueuedDeliveryMode.RUN_END

    val statusVariant = when (turn.syncState) {
        QueuedTurnSyncState.SENDING_NOW -> MochyBadgeVariant.Run
        QueuedTurnSyncState.UNCERTAIN -> MochyBadgeVariant.Warn
        QueuedTurnSyncState.DELIVERED -> MochyBadgeVariant.Ok
        else -> MochyBadgeVariant.Neutral
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(cardShape)
            .background(tokens.surface.copy(alpha = 0.72f), cardShape)
            .padding(horizontal = 12.dp, vertical = 8.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        if (turn.text.isNotBlank()) {
            MochyText(
                text = turn.text,
                style = MochyTheme.typography.body,
                color = tokens.ink2,
                maxLines = 3,
                overflow = TextOverflow.Ellipsis,
            )
        }

        if (turn.attachments.isNotEmpty()) {
            Row(
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyHugeicon(name = MochyIconName.Image, tint = tokens.ink3, size = 13.dp)
                MochyText(
                    text = "${turn.attachments.size} 个附件",
                    style = MochyTheme.typography.meta,
                    color = tokens.ink3,
                    tabularNums = true,
                )
            }
        }

        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyBadge(
                text = turn.deliveryStatusLabel,
                variant = statusVariant,
            )

            Row(
                horizontalArrangement = Arrangement.spacedBy(4.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (turn.syncState == QueuedTurnSyncState.UNCERTAIN && onRetry != null) {
                    QueueActionPill(
                        label = "重试",
                        icon = MochyIconName.RefreshCw,
                        enabled = true,
                        highlighted = false,
                        onClick = onRetry,
                    )
                }

                QueueActionPill(
                    label = "立即插话",
                    icon = MochyIconName.Zap,
                    enabled = !isLocked,
                    highlighted = turn.mode == QueuedDeliveryMode.SEND_NOW,
                    onClick = onSendNow,
                )

                QueueActionPill(
                    label = "排队等待",
                    icon = MochyIconName.ListEnd,
                    enabled = !isLocked,
                    highlighted = isDeferred,
                    onClick = onToggleDefer,
                )

                QueueActionPill(
                    label = "撤回编辑",
                    icon = MochyIconName.ArrowDownToLine,
                    enabled = !isLocked,
                    highlighted = false,
                    onClick = onWithdraw,
                )
            }
        }
    }
}

@Composable
private fun QueueActionPill(
    label: String,
    icon: MochyIconName,
    enabled: Boolean,
    highlighted: Boolean,
    onClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val shape = RoundedCornerShape(MochyRadius.Md)
    val bg = if (highlighted) tokens.accentFill1 else tokens.fill1
    val fg = if (highlighted) tokens.accentInk else tokens.ink2

    Row(
        modifier = Modifier
            .defaultMinSize(minHeight = 32.dp)
            .graphicsLayer { alpha = if (enabled) 1f else 0.40f }
            .clip(shape)
            .background(bg, shape)
            .mochyClickable(
                enabled = enabled,
                role = Role.Button,
                feedback = if (highlighted) MochyPressFeedback.AccentFill else MochyPressFeedback.RaisedNeutralFill,
                shape = shape,
                onClickLabel = label,
                onClick = onClick,
            )
            .padding(horizontal = 8.dp, vertical = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(name = icon, tint = fg, size = 12.dp)
        MochyText(
            text = label,
            style = MochyTheme.typography.metaMedium,
            color = fg,
            maxLines = 1,
        )
    }
}

@Composable
private fun DashedQueueDivider(modifier: Modifier = Modifier) {
    val lineColor = MochyTheme.tokens.ink3.copy(alpha = 0.35f)
    Canvas(modifier = modifier.height(1.dp)) {
        val dash = 4.dp.toPx()
        val gap = 3.dp.toPx()
        drawLine(
            color = lineColor,
            start = Offset(0f, size.height * 0.5f),
            end = Offset(size.width, size.height * 0.5f),
            strokeWidth = 1.dp.toPx(),
            pathEffect = PathEffect.dashPathEffect(floatArrayOf(dash, gap), 0f),
        )
    }
}
