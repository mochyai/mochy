package com.mochy.android.features.chat.transcript

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Popup
import androidx.compose.ui.window.PopupProperties
import com.mochy.android.designsystem.brands.BrandMark
import com.mochy.android.designsystem.brands.ChannelIconResolver
import com.mochy.android.designsystem.brands.ModelAvatar
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.popoverGlass
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.ModelRouteCandidate
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

/**
 * Frosted-glass popover (`224.dp`, `MochyRadius.Lg`) listing route candidates with vendor
 * [BrandMark]s, current/failed status badges, and disabled styling for unavailable channels.
 */
@Composable
fun ChannelPickerPopup(
    candidates: List<ModelRouteCandidate>,
    onSelectChannel: (channelId: String) -> Unit,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val tactile = LocalTactileEngine.current
    val popupShape = RoundedCornerShape(MochyRadius.Lg)

    Popup(
        alignment = Alignment.TopStart,
        offset = IntOffset(0, 36),
        onDismissRequest = onDismiss,
        properties = PopupProperties(focusable = true),
    ) {
        Column(
            modifier = modifier
                .width(224.dp)
                .popoverGlass(shape = popupShape, elevation = MochyElevation.Elev2)
                .padding(6.dp),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            MochyText(
                text = "选择渠道",
                style = typography.meta,
                color = tokens.ink3,
                modifier = Modifier.padding(horizontal = 8.dp, vertical = 4.dp),
            )
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(max = 240.dp)
                    .verticalScroll(rememberScrollState()),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                candidates.forEach { candidate ->
                    ChannelCandidateRow(
                        candidate = candidate,
                        onClick = {
                            tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                            onSelectChannel(candidate.channelId)
                        },
                    )
                }
            }
        }
    }
}

@Composable
private fun ChannelCandidateRow(
    candidate: ModelRouteCandidate,
    onClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val rowShape = RoundedCornerShape(MochyRadius.Md)
    val selectable = candidate.available || candidate.justFailed
    val vendor = remember(candidate.channelId, candidate.channelName) {
        ChannelIconResolver.resolve(name = candidate.channelName, presetId = candidate.channelId)
    }
    val statusLabel = when {
        candidate.isCurrent -> "当前"
        candidate.justFailed -> "刚失败"
        !candidate.available -> candidate.skipReason?.takeIf { it.isNotBlank() } ?: "不可用"
        else -> null
    }
    val statusColor = when {
        candidate.isCurrent -> tokens.accentInk
        candidate.justFailed -> tokens.dangerInk
        else -> tokens.ink3
    }

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 36.dp)
            .graphicsLayer { alpha = if (selectable) 1f else 0.45f }
            .clip(rowShape)
            .background(if (candidate.isCurrent) tokens.accentFill1 else tokens.surfaceTool, rowShape)
            .mochyClickable(
                enabled = selectable,
                role = Role.Button,
                feedback = if (candidate.isCurrent) MochyPressFeedback.AccentFill else MochyPressFeedback.NeutralFill,
                shape = rowShape,
                onClickLabel = "切换到 ${candidate.channelName}",
                onClick = onClick,
            )
            .padding(horizontal = 8.dp, vertical = 6.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (vendor != null) {
            BrandMark(
                vendor = vendor,
                isDark = tokens.isDark,
                size = 18.dp,
                isTile = true,
                tileLineColor = tokens.line,
            )
        } else {
            ModelAvatar(
                modelId = candidate.channelId,
                displayName = candidate.channelName,
                isDark = tokens.isDark,
                size = 18.dp,
                accentColor = tokens.accent,
                accentFillColor = tokens.accentFill1,
                plateColor = tokens.plateSolid,
                lampRunColor = tokens.lampRun,
            )
        }

        MochyText(
            text = candidate.channelName,
            style = typography.captionMedium,
            color = if (candidate.isCurrent) tokens.accentInk else tokens.ink,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f),
        )

        if (statusLabel != null) {
            MochyText(
                text = statusLabel,
                style = typography.meta,
                color = statusColor,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.widthIn(max = 72.dp),
            )
        }
    }
}
