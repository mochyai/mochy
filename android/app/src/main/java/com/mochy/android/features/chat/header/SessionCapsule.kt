package com.mochy.android.features.chat.header

import androidx.compose.foundation.background
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.StatusLamp
import com.mochy.android.designsystem.components.StatusLampState
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.islandGlass
import com.mochy.android.designsystem.symbols.AgentSymbol
import com.mochy.android.designsystem.symbols.AgentSymbolState
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

/**
 * Four-state activity posture displayed inside [SessionCapsule].
 */
enum class SessionCapsuleState {
    Idle,
    Running,
    WaitingQuestion,
    Completed,
}

/**
 * Optional mounted execution environment badge shown when multiple mounts exist (`CAP-01`).
 */
@Immutable
data class SessionCapsuleMountInfo(
    val label: String,
    val online: Boolean,
    val choosesMount: Boolean = true,
)

/**
 * Compact `44.dp` floating glass session capsule (`CAP-01`, `ANDROID-NATIVE-R1-02`).
 *
 * Renders:
 * - `Idle` (without lock/mount): `44x44.dp` circular panel trigger island (`PanelRight`)
 * - `Running`: `AgentSymbol(WORKING)` + breathing blue `StatusLamp` + tabular count
 * - `WaitingQuestion`: alert-tinted `AgentSymbol(WAITING)` + waiting lamp / label
 * - `Completed`: `okInk` checkmark indicator + optional count
 * - Environment lock (`isEnvLocked`) or mounted machine badge (`mountInfo`) separated by a `1.dp` hairline
 */
@Composable
fun SessionCapsule(
    state: SessionCapsuleState,
    activeCount: Int,
    panelOpen: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    isEnvLocked: Boolean = false,
    focusEnvName: String? = null,
    mountInfo: SessionCapsuleMountInfo? = null,
    compactIconOnly: Boolean = false,
    compactWidth: Dp = 44.dp,
    showCompactStatusDot: Boolean = false,
    enabled: Boolean = true,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val tactile = LocalTactileEngine.current
    val interactionSource = remember { MutableInteractionSource() }
    val isPressed by interactionSource.collectIsPressedAsState()

    val showMount = !isEnvLocked && mountInfo != null && mountInfo.choosesMount
    val showLeftEnvSection = isEnvLocked || showMount
    val showActivitySection = state != SessionCapsuleState.Idle || activeCount > 0
    val isCompactCircle = compactIconOnly || (!showLeftEnvSection && !showActivitySection)

    val isGlassActive = panelOpen || isEnvLocked || state == SessionCapsuleState.WaitingQuestion
    val shape = if (isCompactCircle && compactWidth >= 44.dp) CircleShape else RoundedCornerShape(percent = 50)

    val accessibilityLabel = remember(state, activeCount, isEnvLocked, focusEnvName, mountInfo) {
        buildCapsuleDescription(
            state = state,
            activeCount = activeCount,
            isEnvLocked = isEnvLocked,
            focusEnvName = focusEnvName,
            mountInfo = mountInfo,
        )
    }

    Box(
        modifier = modifier
            .height(44.dp)
            .let { mod ->
                if (compactIconOnly) mod.width(compactWidth) else mod.defaultMinSize(minWidth = compactWidth)
            }
            .semantics { contentDescription = accessibilityLabel }
            .islandGlass(
                shape = shape,
                active = isGlassActive,
                hovered = enabled && isPressed,
            )
            .mochyClickable(
                enabled = enabled,
                role = Role.Button,
                feedback = MochyPressFeedback.None,
                shape = shape,
                interactionSource = interactionSource,
                onClick = {
                    tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                    onClick()
                },
            ),
        contentAlignment = Alignment.Center,
    ) {
        // Never apply alpha < 1f to the glass host itself; dim only inner content when disabled.
        val innerModifier = Modifier.graphicsLayer { alpha = if (enabled) 1f else 0.45f }

        if (compactIconOnly) {
            CompactIconOnlyCapsuleContent(
                state = state,
                activeCount = activeCount,
                panelOpen = panelOpen,
                isEnvLocked = isEnvLocked,
                showMount = showMount,
                mountOnline = mountInfo?.online == true,
                showStatusDot = showCompactStatusDot,
                reducedMotion = reducedMotion,
                modifier = innerModifier,
            )
        } else if (isCompactCircle) {
            MochyHugeicon(
                name = MochyIconName.PanelRight,
                tint = if (panelOpen) tokens.accentInk else tokens.ink2,
                size = 20.dp,
                modifier = innerModifier,
            )
        } else {
            Row(
                modifier = innerModifier.padding(horizontal = 14.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (isEnvLocked) {
                    Row(
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        MochyHugeicon(
                            name = MochyIconName.Lock,
                            tint = tokens.accentInk,
                            size = 15.dp,
                        )
                        MochyText(
                            text = focusEnvName?.takeIf { it.isNotBlank() } ?: "独立沙箱",
                            style = typography.captionMedium,
                            color = tokens.accentInk,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.widthIn(max = 92.dp),
                        )
                    }
                } else if (showMount) {
                    Row(
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        MochyHugeicon(
                            name = MochyIconName.Laptop,
                            tint = if (panelOpen) tokens.accentInk else tokens.ink2,
                            size = 16.dp,
                        )
                        StatusLamp(
                            state = if (mountInfo.online) StatusLampState.Ok else StatusLampState.Offline,
                        )
                    }
                }

                if (showLeftEnvSection && showActivitySection) {
                    Box(
                        modifier = Modifier
                            .width(1.dp)
                            .height(14.dp)
                            .background(tokens.line),
                    )
                }

                if (showActivitySection) {
                    SessionCapsuleActivityCluster(
                        state = state,
                        activeCount = activeCount,
                        reducedMotion = reducedMotion,
                    )
                }
            }
        }
    }
}

@Composable
private fun CompactIconOnlyCapsuleContent(
    state: SessionCapsuleState,
    activeCount: Int,
    panelOpen: Boolean,
    isEnvLocked: Boolean,
    showMount: Boolean,
    mountOnline: Boolean,
    showStatusDot: Boolean,
    reducedMotion: Boolean,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val badgeLampState = when {
        state == SessionCapsuleState.WaitingQuestion -> StatusLampState.Warn
        state == SessionCapsuleState.Running || activeCount > 0 -> StatusLampState.Run
        state == SessionCapsuleState.Completed -> StatusLampState.Ok
        showMount -> if (mountOnline) StatusLampState.Ok else StatusLampState.Offline
        isEnvLocked -> StatusLampState.Ok
        showStatusDot -> StatusLampState.Offline
        else -> null
    }
    Box(modifier = modifier.fillMaxSize()) {
        Box(modifier = Modifier.align(Alignment.Center)) {
            when {
                state == SessionCapsuleState.WaitingQuestion -> AgentSymbol(
                    tint = tokens.warnInk, size = 16.dp, state = AgentSymbolState.WAITING,
                    dangerColor = tokens.dangerInk, reducedMotion = reducedMotion,
                )
                state == SessionCapsuleState.Running -> AgentSymbol(
                    tint = tokens.runInk, size = 16.dp, state = AgentSymbolState.WORKING,
                    dangerColor = tokens.dangerInk, reducedMotion = reducedMotion,
                )
                isEnvLocked -> MochyHugeicon(MochyIconName.Lock, tint = tokens.accentInk, size = 15.dp)
                state == SessionCapsuleState.Completed -> MochyHugeicon(MochyIconName.Check, tint = tokens.okInk, size = 15.dp)
                showMount -> MochyHugeicon(MochyIconName.Laptop, tint = if (panelOpen) tokens.accentInk else tokens.ink2, size = 15.dp)
                else -> MochyHugeicon(MochyIconName.PanelRight, tint = if (panelOpen) tokens.accentInk else tokens.ink2, size = 17.dp)
            }
        }
        if (badgeLampState != null) {
            StatusLamp(
                state = badgeLampState,
                modifier = Modifier.align(Alignment.TopEnd).padding(top = 7.dp, end = 5.dp),
            )
        }
    }
}

@Composable
private fun SessionCapsuleActivityCluster(
    state: SessionCapsuleState,
    activeCount: Int,
    reducedMotion: Boolean,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography

    Row(
        horizontalArrangement = Arrangement.spacedBy(5.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        when (state) {
            SessionCapsuleState.Running -> {
                AgentSymbol(
                    tint = tokens.runInk,
                    size = 16.dp,
                    state = AgentSymbolState.WORKING,
                    dangerColor = tokens.dangerInk,
                    reducedMotion = reducedMotion,
                )
                StatusLamp(state = StatusLampState.Run)
                if (activeCount > 0) {
                    MochyText(
                        text = activeCount.toString(),
                        style = typography.captionMedium,
                        color = tokens.runInk,
                        maxLines = 1,
                        tabularNums = true,
                    )
                }
            }

            SessionCapsuleState.WaitingQuestion -> {
                AgentSymbol(
                    tint = tokens.warnInk,
                    size = 16.dp,
                    state = AgentSymbolState.WAITING,
                    dangerColor = tokens.dangerInk,
                    reducedMotion = reducedMotion,
                )
                StatusLamp(state = StatusLampState.Warn)
                MochyText(
                    text = if (activeCount > 0) "待回应 · $activeCount" else "待回应",
                    style = typography.captionMedium,
                    color = tokens.warnInk,
                    maxLines = 1,
                    tabularNums = true,
                )
            }

            SessionCapsuleState.Completed -> {
                MochyHugeicon(
                    name = MochyIconName.Check,
                    tint = tokens.okInk,
                    size = 15.dp,
                )
                if (activeCount > 0) {
                    MochyText(
                        text = activeCount.toString(),
                        style = typography.captionMedium,
                        color = tokens.okInk,
                        maxLines = 1,
                        tabularNums = true,
                    )
                }
            }

            SessionCapsuleState.Idle -> {
                if (activeCount > 0) {
                    StatusLamp(state = StatusLampState.Run)
                    MochyText(
                        text = activeCount.toString(),
                        style = typography.captionMedium,
                        color = tokens.ink2,
                        maxLines = 1,
                        tabularNums = true,
                    )
                }
            }
        }
    }
}

private fun buildCapsuleDescription(
    state: SessionCapsuleState,
    activeCount: Int,
    isEnvLocked: Boolean,
    focusEnvName: String?,
    mountInfo: SessionCapsuleMountInfo?,
): String {
    val parts = mutableListOf("会话面板")
    if (isEnvLocked) {
        parts += "已锁定环境 ${focusEnvName?.takeIf { it.isNotBlank() } ?: "独立沙箱"}"
    } else if (mountInfo != null && mountInfo.choosesMount) {
        val onlineText = if (mountInfo.online) "在线" else "离线"
        parts += "${mountInfo.label} $onlineText"
    }
    when (state) {
        SessionCapsuleState.Running -> parts += if (activeCount > 0) "$activeCount 个运行中" else "运行中"
        SessionCapsuleState.WaitingQuestion -> parts += "等待回应"
        SessionCapsuleState.Completed -> parts += "已完成"
        SessionCapsuleState.Idle -> if (activeCount > 0) parts += "$activeCount 个活动项"
    }
    return parts.joinToString("，")
}
