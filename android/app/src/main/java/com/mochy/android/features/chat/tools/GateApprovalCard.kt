package com.mochy.android.features.chat.tools

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyBadge
import com.mochy.android.designsystem.components.MochyBadgeVariant
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyChip
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.GateApproval
import com.mochy.android.domain.chat.GateApprovalStatus
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

/**
 * Interactive [GateApproval] card for machine-mount and privileged tool permission requests.
 * Renders server-authored reason/detail with Deny ([MochyButtonVariant.Danger]) and Approve
 * ([MochyButtonVariant.Primary]) controls while pending, folding in-place into a compact
 * status line once resolved.
 */
@Composable
fun GateApprovalCard(
    approval: GateApproval,
    onApprove: (gateId: String, scope: String?) -> Unit,
    onDeny: (gateId: String) -> Unit,
    modifier: Modifier = Modifier,
    onGateEngaged: ((String) -> Unit)? = null,
    isSubmitting: Boolean = false,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val tactile = LocalTactileEngine.current
    val shape = RoundedCornerShape(MochyRadius.Lg)

    if (!approval.isPending) {
        ResolvedGateRow(approval = approval, modifier = modifier)
        return
    }

    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(shape)
            .background(tokens.surfaceSubtle, shape)
            .border(width = 1.dp, color = tokens.line, shape = shape)
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyHugeicon(
                name = MochyIconName.ShieldQuestion,
                tint = tokens.accent,
                size = 14.dp,
            )
            MochyText(
                text = approval.header?.takeIf { it.isNotBlank() } ?: "需要你的确认",
                style = typography.captionMedium,
                color = tokens.ink2,
            )
            MochyBadge(text = "系统确认", variant = MochyBadgeVariant.Brand)
        }

        if (approval.machineName.isNotBlank() || approval.toolName.isNotBlank()) {
            Row(
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (approval.machineName.isNotBlank()) {
                    MochyChip(
                        text = approval.machineName,
                        leadingIcon = {
                            MochyHugeicon(
                                name = MochyIconName.Laptop,
                                tint = tokens.ink2,
                                size = 12.dp,
                            )
                        },
                    )
                }
                if (approval.toolName.isNotBlank()) {
                    MochyChip(
                        text = approval.toolName,
                        leadingIcon = {
                            MochyHugeicon(
                                name = MochyIconName.Terminal,
                                tint = tokens.ink2,
                                size = 12.dp,
                            )
                        },
                    )
                }
            }
        }

        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            MochyText(
                text = approval.reason,
                style = typography.bodyMedium,
                color = tokens.ink,
            )
            if (!approval.detail.isNullOrBlank()) {
                MochyText(
                    text = approval.detail,
                    style = typography.caption,
                    color = tokens.ink3,
                )
            }
        }

        Box(
            modifier = Modifier
                .fillMaxWidth()
                .height(1.dp)
                .background(tokens.line),
        )

        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.End),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyButton(
                text = approval.defaultLabel.ifBlank { "拒绝" },
                onClick = {
                    onGateEngaged?.invoke(approval.gateId)
                    tactile?.trigger(TactileBoundary.SEND_LANDING)
                    onDeny(approval.gateId)
                },
                variant = MochyButtonVariant.Danger,
                size = MochyButtonSize.Sm,
                enabled = !isSubmitting,
            )
            MochyButton(
                text = if (isSubmitting) "提交中…" else "允许",
                onClick = {
                    onGateEngaged?.invoke(approval.gateId)
                    tactile?.trigger(TactileBoundary.SEND_LANDING)
                    onApprove(approval.gateId, "session")
                },
                variant = MochyButtonVariant.Primary,
                size = MochyButtonSize.Sm,
                enabled = !isSubmitting,
            )
        }
    }
}

@Composable
private fun ResolvedGateRow(
    approval: GateApproval,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val shape = RoundedCornerShape(MochyRadius.Md)

    val (icon, tint, label, badgeVariant) = when (approval.status) {
        GateApprovalStatus.APPROVED -> GateResolutionStyle(
            icon = MochyIconName.ShieldCheck,
            tint = tokens.okInk,
            label = "已允许",
            badgeVariant = MochyBadgeVariant.Ok,
        )
        GateApprovalStatus.REJECTED -> GateResolutionStyle(
            icon = MochyIconName.ShieldX,
            tint = tokens.ink3,
            label = "已拒绝",
            badgeVariant = MochyBadgeVariant.Neutral,
        )
        GateApprovalStatus.TIMED_OUT -> GateResolutionStyle(
            icon = MochyIconName.ShieldX,
            tint = tokens.warnInk,
            label = "超时驳回",
            badgeVariant = MochyBadgeVariant.Warn,
        )
        GateApprovalStatus.CANCELLED -> GateResolutionStyle(
            icon = MochyIconName.ShieldX,
            tint = tokens.ink3,
            label = "已取消",
            badgeVariant = MochyBadgeVariant.Neutral,
        )
        GateApprovalStatus.SUPERSEDED -> GateResolutionStyle(
            icon = MochyIconName.ShieldX,
            tint = tokens.ink3,
            label = "你发送了新消息，此问题已关闭",
            badgeVariant = MochyBadgeVariant.Neutral,
        )
        GateApprovalStatus.PENDING -> GateResolutionStyle(
            icon = MochyIconName.ShieldQuestion,
            tint = tokens.accent,
            label = "等待确认",
            badgeVariant = MochyBadgeVariant.Brand,
        )
    }

    Row(
        modifier = modifier
            .fillMaxWidth()
            .clip(shape)
            .background(tokens.fill1, shape)
            .padding(horizontal = 10.dp, vertical = 6.dp),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(name = icon, tint = tint, size = 14.dp)
        MochyText(
            text = approval.machineName.ifBlank { approval.toolName }.ifBlank { approval.reason },
            style = typography.caption,
            color = tokens.ink2,
            maxLines = 1,
            modifier = Modifier.weight(1f),
        )
        MochyBadge(text = label, variant = badgeVariant)
    }
}

private data class GateResolutionStyle(
    val icon: MochyIconName,
    val tint: androidx.compose.ui.graphics.Color,
    val label: String,
    val badgeVariant: MochyBadgeVariant,
)
