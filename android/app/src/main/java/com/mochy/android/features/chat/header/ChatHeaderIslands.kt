package com.mochy.android.features.chat.header

import androidx.compose.foundation.background
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.BlendMode
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.CompositingStrategy
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.PointerIcon
import androidx.compose.ui.input.pointer.pointerHoverIcon
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.brands.AvatarEntry
import com.mochy.android.designsystem.brands.AvatarSize
import com.mochy.android.designsystem.brands.ModelAvatar
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.islandGlass
import com.mochy.android.designsystem.symbols.AgentSymbolState
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.SubagentOrigin
import com.mochy.android.shared.navigation.RegularCollapsedGlassNavCapsule

/**
 * Layer-2 floating `44.dp` frosted glass header islands positioned at `WindowInsets.statusBars + 8.dp`
 * with `12.dp` horizontal margins (`HDR-01`, `HDR-02`, `ANDROID-NATIVE-R1-02`).
 *
 * - Existing conversation (`hasConversation == true`): left pill hosts `44x44.dp` back button +
 *   `28.dp` [ModelAvatar] + single-line title clipped with an `88% -> 100%` `BlendMode.DstIn`
 *   horizontal fade mask (never ellipsis).
 * - New-draft empty state (`hasConversation == false`): collapses to a clean `44x44.dp` circular
 *   back glass island.
 * - Right cluster (`8.dp` spacing): optional [SubagentParentLink], 2D conversation map trigger,
 *   [SessionCapsule] panel trigger, and new-chat / share action island.
 */
@Composable
fun ChatHeaderIslands(
    title: String,
    hasConversation: Boolean,
    onBack: () -> Unit,
    modifier: Modifier = Modifier,
    immersiveChat: Boolean = true,
    avatarEntries: List<AvatarEntry> = emptyList(),
    isRunning: Boolean = false,
    agentState: AgentSymbolState = AgentSymbolState.REST,
    parentOrigin: SubagentOrigin? = null,
    onOpenParentBranch: ((String) -> Unit)? = null,
    canOpenMap: Boolean = false,
    isMapOpen: Boolean = false,
    isMapLoading: Boolean = false,
    onToggleMap: (() -> Unit)? = null,
    capsuleState: SessionCapsuleState = SessionCapsuleState.Idle,
    capsuleActiveCount: Int = 0,
    isPanelOpen: Boolean = false,
    isEnvLocked: Boolean = false,
    focusEnvName: String? = null,
    mountInfo: SessionCapsuleMountInfo? = null,
    onTogglePanel: (() -> Unit)? = null,
    isShareSelectionActive: Boolean = false,
    onToggleShareSelection: (() -> Unit)? = null,
    onNewChat: (() -> Unit)? = null,
    isRegularShell: Boolean = false,
    isSidebarCollapsed: Boolean = false,
    onToggleSidebar: (() -> Unit)? = null,
) {
    val metrics = LocalMochyAdaptiveMetrics.current
    val tokens = MochyTheme.tokens
    val topInsetGap = if (immersiveChat) 8.dp else 12.dp
    val statusBarTop = WindowInsets.statusBars.asPaddingValues().calculateTopPadding()
    val useOverlayMaster = isRegularShell && metrics.prefersOverlayMasterWhenExpanded
    val showRegularCollapsedCapsule = isRegularShell && (isSidebarCollapsed || useOverlayMaster)

    Box(modifier = modifier.fillMaxWidth()) {
        // Subtle vertical canvas scrim keeps the status-bar clock and translucent header islands
        // legible over scrolled transcript text without introducing a hard divider bar.
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .height(statusBarTop + topInsetGap + 44.dp + 18.dp)
                .background(
                    Brush.verticalGradient(
                        0.00f to tokens.canvas.copy(alpha = 0.94f),
                        0.52f to tokens.canvas.copy(alpha = 0.76f),
                        0.82f to tokens.canvas.copy(alpha = 0.28f),
                        1.00f to Color.Transparent,
                    ),
                ),
        )

        BoxWithConstraints(
            modifier = Modifier
                .fillMaxWidth()
                .windowInsetsPadding(WindowInsets.statusBars),
        ) {
            val isWideViewport = maxWidth >= 600.dp
            val isUltraNarrow = metrics.isUltraNarrowCompact || maxWidth < 360.dp
            val isExtremeUltraNarrow = maxWidth <= 280.dp
            val horizontalMargin = when {
                isExtremeUltraNarrow -> 6.dp
                isUltraNarrow -> 8.dp
                else -> 12.dp
            }
            val islandGap = when {
                isExtremeUltraNarrow -> 4.dp
                isUltraNarrow -> 6.dp
                else -> 8.dp
            }
            val compactButtonWidth = if (isExtremeUltraNarrow) 36.dp else 44.dp
            val collapseSecondaryShare = isExtremeUltraNarrow || (isUltraNarrow && parentOrigin != null)

            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(top = topInsetGap, start = horizontalMargin, end = horizontalMargin)
                    .height(44.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Row(
                    modifier = Modifier.weight(1f),
                    horizontalArrangement = Arrangement.spacedBy(islandGap),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    if (showRegularCollapsedCapsule) {
                        RegularCollapsedGlassNavCapsule()
                    }
                    if (hasConversation) {
                        ChatTitlePillIsland(
                            title = title.ifBlank { "新对话" },
                            avatarEntries = avatarEntries,
                            isRunning = isRunning,
                            agentState = agentState,
                            showLeadingButton = !isRegularShell,
                            isUltraNarrow = isUltraNarrow,
                            hideAvatar = isExtremeUltraNarrow,
                            compactLeading = isExtremeUltraNarrow,
                            onLeadingClick = onBack,
                            modifier = Modifier.weight(1f, fill = false),
                        )
                    } else if (!isRegularShell) {
                        HeaderCircularActionIsland(
                            icon = MochyIconName.ChevronLeft,
                            iconSize = 18.dp,
                            contentDescription = "返回对话列表",
                            active = false,
                            enabled = true,
                            compactWidth = compactButtonWidth,
                            onClick = onBack,
                            modifier = Modifier
                                .testTag("chat.backButton")
                                .pointerHoverIcon(PointerIcon.Hand),
                        )
                    }
                }

                Spacer(modifier = Modifier.width(islandGap))

                Row(
                    horizontalArrangement = Arrangement.spacedBy(islandGap),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    if (parentOrigin != null && onOpenParentBranch != null) {
                        Box(modifier = Modifier.pointerHoverIcon(PointerIcon.Hand)) {
                            SubagentParentLink(
                                origin = parentOrigin,
                                expanded = isWideViewport,
                                compactWidth = compactButtonWidth,
                                onOpenParent = onOpenParentBranch,
                            )
                        }
                    }

                    if (canOpenMap && !isShareSelectionActive && onToggleMap != null) {
                        Box(modifier = Modifier.pointerHoverIcon(PointerIcon.Hand)) {
                            MapTriggerIsland(
                                isMapOpen = isMapOpen,
                                isLoading = isMapLoading,
                                expanded = isWideViewport && isMapOpen,
                                compactWidth = compactButtonWidth,
                                onClick = onToggleMap,
                            )
                        }
                    }

                    if (!isShareSelectionActive && !isMapOpen && onTogglePanel != null) {
                        Box(modifier = Modifier.pointerHoverIcon(PointerIcon.Hand)) {
                            SessionCapsule(
                                state = capsuleState,
                                activeCount = capsuleActiveCount,
                                panelOpen = isPanelOpen,
                                isEnvLocked = isEnvLocked,
                                focusEnvName = focusEnvName,
                                mountInfo = mountInfo,
                                compactIconOnly = isUltraNarrow,
                                compactWidth = compactButtonWidth,
                                showCompactStatusDot = isExtremeUltraNarrow,
                                onClick = onTogglePanel,
                            )
                        }
                    }

                    if (isShareSelectionActive && onToggleShareSelection != null) {
                        HeaderCircularActionIsland(
                            icon = MochyIconName.Share2,
                            iconSize = 16.dp,
                            contentDescription = "退出截图分享",
                            active = true,
                            enabled = true,
                            compactWidth = compactButtonWidth,
                            onClick = onToggleShareSelection,
                            modifier = Modifier.pointerHoverIcon(PointerIcon.Hand),
                        )
                    } else if (!isMapOpen && hasConversation && !collapseSecondaryShare && onToggleShareSelection != null) {
                        HeaderCircularActionIsland(
                            icon = MochyIconName.Share2,
                            iconSize = 16.dp,
                            contentDescription = "分享对话",
                            active = false,
                            enabled = true,
                            compactWidth = compactButtonWidth,
                            onClick = onToggleShareSelection,
                            modifier = Modifier.pointerHoverIcon(PointerIcon.Hand),
                        )
                    } else if (!isMapOpen && !hasConversation && onNewChat != null) {
                        HeaderCircularActionIsland(
                            icon = MochyIconName.Plus,
                            iconSize = 18.dp,
                            contentDescription = "新建对话",
                            active = false,
                            enabled = true,
                            compactWidth = compactButtonWidth,
                            onClick = onNewChat,
                            modifier = Modifier.pointerHoverIcon(PointerIcon.Hand),
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun ChatTitlePillIsland(
    title: String,
    avatarEntries: List<AvatarEntry>,
    isRunning: Boolean,
    agentState: AgentSymbolState,
    showLeadingButton: Boolean,
    isUltraNarrow: Boolean,
    hideAvatar: Boolean,
    compactLeading: Boolean,
    onLeadingClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val pillShape = RoundedCornerShape(percent = 50)
    val backInteraction = remember { MutableInteractionSource() }
    val isBackPressed by backInteraction.collectIsPressedAsState()

    Row(
        modifier = modifier
            .height(44.dp)
            .islandGlass(shape = pillShape, active = false, hovered = false)
            .clip(pillShape),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (showLeadingButton) {
            Box(
                modifier = Modifier
                    .width(if (compactLeading) 36.dp else 44.dp)
                    .height(44.dp)
                    .testTag("chat.backButton")
                    .pointerHoverIcon(PointerIcon.Hand)
                    .semantics { contentDescription = "返回对话列表" }
                    .clip(CircleShape)
                    .let { mod -> if (isBackPressed) mod.background(tokens.fill1, CircleShape) else mod }
                    .mochyClickable(
                        role = Role.Button,
                        feedback = MochyPressFeedback.None,
                        shape = CircleShape,
                        interactionSource = backInteraction,
                        onClick = onLeadingClick,
                    ),
                contentAlignment = Alignment.Center,
            ) {
                MochyHugeicon(name = MochyIconName.ChevronLeft, tint = tokens.ink2, size = 18.dp)
            }
        }

        Row(
            modifier = Modifier
                .weight(1f, fill = false)
                .padding(
                    start = if (showLeadingButton) 0.dp else if (hideAvatar) 14.dp else 10.dp,
                    end = when {
                        compactLeading -> 8.dp
                        isUltraNarrow -> 10.dp
                        else -> 16.dp
                    },
                ),
            horizontalArrangement = Arrangement.spacedBy(if (isUltraNarrow) 6.dp else 8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            if (!hideAvatar) {
                ModelAvatar(
                    entries = avatarEntries,
                    isDark = tokens.isDark,
                    avatarSize = AvatarSize.Title,
                    agentState = agentState,
                    showRunningHalo = isRunning,
                    reducedMotion = reducedMotion,
                    accentColor = tokens.accent,
                    accentFillColor = tokens.accentFill1,
                    fill1Color = tokens.fill1,
                    plateColor = tokens.plateSolid,
                    lampRunColor = tokens.lampRun,
                )
            }

            Box(
                modifier = Modifier
                    .weight(1f, fill = false)
                    .graphicsLayer { compositingStrategy = CompositingStrategy.Offscreen }
                    .drawWithContent {
                        drawContent()
                        if (size.width > 0f) {
                            drawRect(
                                brush = Brush.horizontalGradient(
                                    0.00f to Color.Black,
                                    0.88f to Color.Black,
                                    1.00f to Color.Transparent,
                                    startX = 0f,
                                    endX = size.width,
                                ),
                                topLeft = Offset.Zero,
                                size = size,
                                blendMode = BlendMode.DstIn,
                            )
                        }
                    },
            ) {
                MochyText(
                    text = title,
                    style = typography.bodyMedium,
                    color = tokens.ink,
                    softWrap = false,
                    maxLines = 1,
                    modifier = Modifier.offset(y = (-0.5).dp),
                )
            }
        }
    }
}
