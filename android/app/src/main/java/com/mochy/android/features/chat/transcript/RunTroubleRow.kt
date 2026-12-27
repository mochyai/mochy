package com.mochy.android.features.chat.transcript

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.RunPhase
import com.mochy.android.domain.session.ModelRoutePlan
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

/**
 * Single-line failure or interruption trouble bar mounted directly below a failed, cancelled,
 * or interrupted assistant reply. Renders concise status text, an optional expandable error
 * detail well, retry/continue pills, and a channel switcher opening [ChannelPickerPopup].
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun RunTroubleRow(
    runPhase: RunPhase,
    modifier: Modifier = Modifier,
    errorMessage: String? = null,
    errorCode: String? = null,
    routePlan: ModelRoutePlan? = null,
    onRetryMessage: (() -> Unit)? = null,
    onContinueRun: (() -> Unit)? = null,
    onSwitchChannel: ((channelId: String) -> Unit)? = null,
) {
    if (runPhase != RunPhase.FAILED && runPhase != RunPhase.INTERRUPTED && runPhase != RunPhase.CANCELLED) {
        return
    }

    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val tactile = LocalTactileEngine.current

    var showErrorDetails by remember(errorMessage, runPhase) { mutableStateOf(false) }
    var showChannelPicker by remember { mutableStateOf(false) }

    val cleanError = errorMessage?.trim()?.takeIf { it.isNotEmpty() }
    val statusText = remember(runPhase, errorCode, cleanError) {
        resolveTroubleStatusText(runPhase, errorCode, cleanError)
    }
    val hasExpandableDetail = cleanError != null && cleanError.length > 48
    val statusTint = if (runPhase == RunPhase.FAILED) tokens.dangerInk else tokens.ink3
    val candidates = routePlan?.candidates.orEmpty()
    val canSwitchChannel = onSwitchChannel != null && candidates.isNotEmpty()

    Column(
        modifier = modifier
            .fillMaxWidth()
            .padding(start = 4.dp, top = 4.dp, end = 20.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .let { mod ->
                    if (hasExpandableDetail) {
                        mod
                            .clip(RoundedCornerShape(MochyRadius.Sm))
                            .mochyClickable(
                                role = Role.Button,
                                feedback = MochyPressFeedback.NeutralFill,
                                shape = RoundedCornerShape(MochyRadius.Sm),
                                onClickLabel = if (showErrorDetails) "收起错误详情" else "展开错误详情",
                                onClick = {
                                    tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                                    showErrorDetails = !showErrorDetails
                                },
                            )
                            .padding(vertical = 2.dp)
                    } else {
                        mod
                    }
                },
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyHugeicon(
                name = if (runPhase == RunPhase.FAILED) MochyIconName.AlertCircle else MochyIconName.Square,
                tint = statusTint,
                size = 12.dp,
            )
            MochyText(
                text = statusText,
                style = typography.caption,
                color = statusTint,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f, fill = false),
            )
            if (hasExpandableDetail) {
                MochyHugeicon(
                    name = if (showErrorDetails) MochyIconName.ChevronUp else MochyIconName.ChevronDown,
                    tint = tokens.ink3,
                    size = 12.dp,
                )
            }
        }

        AnimatedVisibility(
            visible = hasExpandableDetail && showErrorDetails,
            enter = expandVertically(MochyMotion.layoutSpec(reducedMotion)) +
                fadeIn(MochyMotion.fadeSpec(reducedMotion)),
            exit = shrinkVertically(MochyMotion.layoutSpec(reducedMotion)) +
                fadeOut(MochyMotion.fadeSpec(reducedMotion)),
        ) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(MochyRadius.Md))
                    .background(tokens.dangerSoft, RoundedCornerShape(MochyRadius.Md))
                    .padding(horizontal = 10.dp, vertical = 6.dp),
            ) {
                MochyText(text = cleanError.orEmpty(), style = typography.codeSmall, color = tokens.dangerInk)
            }
        }

        if (onRetryMessage != null || onContinueRun != null || canSwitchChannel) {
            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                if (onContinueRun != null) {
                    TroubleActionPill(
                        label = "继续",
                        icon = MochyIconName.Play,
                        primary = true,
                        onClick = {
                            tactile?.trigger(TactileBoundary.SEND_LANDING)
                            onContinueRun()
                        },
                    )
                }
                if (onRetryMessage != null) {
                    TroubleActionPill(
                        label = "重试",
                        icon = MochyIconName.RotateCcw,
                        primary = onContinueRun == null,
                        onClick = {
                            tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                            onRetryMessage()
                        },
                    )
                }
                if (canSwitchChannel) {
                    Box {
                        TroubleActionPill(
                            label = "切换渠道",
                            icon = MochyIconName.SlidersHorizontal,
                            trailingIcon = MochyIconName.ChevronDown,
                            primary = false,
                            onClick = {
                                tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                                showChannelPicker = !showChannelPicker
                            },
                        )
                        if (showChannelPicker) {
                            ChannelPickerPopup(
                                candidates = candidates,
                                onSelectChannel = { channelId ->
                                    showChannelPicker = false
                                    onSwitchChannel?.invoke(channelId)
                                },
                                onDismiss = { showChannelPicker = false },
                            )
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun TroubleActionPill(
    label: String,
    icon: MochyIconName,
    primary: Boolean,
    onClick: () -> Unit,
    trailingIcon: MochyIconName? = null,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val bg = if (primary) tokens.btnPrimaryBg else tokens.fill1
    val fg = if (primary) tokens.btnPrimaryFg else tokens.ink2

    Row(
        modifier = Modifier
            .defaultMinSize(minHeight = 28.dp)
            .clip(CircleShape)
            .background(bg, CircleShape)
            .mochyClickable(
                role = Role.Button,
                feedback = if (primary) MochyPressFeedback.SpringScale else MochyPressFeedback.RaisedNeutralFill,
                shape = CircleShape,
                onClickLabel = label,
                onClick = onClick,
            )
            .padding(horizontal = 10.dp, vertical = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(name = icon, tint = fg, size = 12.dp)
        MochyText(text = label, style = typography.captionMedium, color = fg, maxLines = 1)
        if (trailingIcon != null) {
            MochyHugeicon(name = trailingIcon, tint = fg, size = 12.dp)
        }
    }
}

private fun resolveTroubleStatusText(
    runPhase: RunPhase,
    errorCode: String?,
    cleanError: String?,
): String = when (runPhase) {
    RunPhase.CANCELLED -> "本轮已停止"
    RunPhase.INTERRUPTED -> cleanError ?: "本轮运行已中断"
    RunPhase.FAILED -> when {
        cleanError != null -> cleanError
        errorCode == "channel_failed" -> "当前渠道请求失败，本轮已停止"
        errorCode == "all_channels_failed" -> "当前模型所有渠道请求失败，本轮已停止"
        else -> "请求失败，本轮已停止"
    }
    else -> ""
}
