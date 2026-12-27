package com.mochy.android.shared.navigation

import androidx.compose.animation.animateColorAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsHoveredAsState
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.popoverGlass
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

private val DockOuterHeight = 56.dp
private val DockInnerPadding = 4.dp
private val DockItemHeight = 48.dp
private val DockMaxWidth = 420.dp
private val DockHorizontalMargin = 16.dp
private val DockBottomMargin = 8.dp
private val DockIconSize = 20.dp
private val UnreadDotSize = 6.dp

/**
 * Edge-to-edge floating frosted glass bottom dock (`ANDROID-NATIVE-R1-01`, `NAV-05`).
 *
 * Parity invariants:
 * - Outer capsule is `56.dp` tall with `4.dp` padding wrapping concentric `48.dp` capsule items,
 *   centered `8.dp` above `WindowInsets.navigationBars` (max width `420.dp`, horizontal margin `16.dp`).
 * - Active pill background is strictly neutral `tokens.selectedSurface` (`fill2`), never accent-filled;
 *   `tokens.accentInk` appears only on the active filled icon and `metaMedium` label.
 */
@Composable
fun FloatingGlassDock(
    tabs: List<AppDockTab>,
    selectedTab: AppDockTab,
    onSelectTab: (AppDockTab) -> Unit,
    modifier: Modifier = Modifier,
    hasUnreadMessages: Boolean = false,
    onReselectCurrentTab: ((AppDockTab) -> Unit)? = null,
) {
    if (tabs.isEmpty()) return
    val tactile = LocalTactileEngine.current

    Box(
        modifier = modifier
            .fillMaxWidth()
            .windowInsetsPadding(WindowInsets.navigationBars)
            .padding(
                start = DockHorizontalMargin,
                end = DockHorizontalMargin,
                bottom = DockBottomMargin,
            ),
        contentAlignment = Alignment.Center,
    ) {
        Row(
            modifier = Modifier
                .widthIn(max = DockMaxWidth)
                .fillMaxWidth()
                .heightIn(min = DockOuterHeight)
                .popoverGlass(
                    shape = CircleShape,
                    highOcclusionModal = false,
                    drawRim = true,
                    elevation = MochyElevation.Elev2,
                )
                .selectableGroup()
                .padding(DockInnerPadding),
            horizontalArrangement = Arrangement.spacedBy(DockInnerPadding),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            tabs.forEach { tab ->
                val isSelected = tab == selectedTab
                FloatingDockTabItem(
                    tab = tab,
                    isSelected = isSelected,
                    showUnreadDot = tab == AppDockTab.MESSAGES && hasUnreadMessages,
                    modifier = Modifier.weight(1f),
                    onClick = {
                        if (isSelected) {
                            onReselectCurrentTab?.invoke(tab)
                        } else {
                            tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                            onSelectTab(tab)
                        }
                    },
                )
            }
        }
    }
}

@Composable
private fun FloatingDockTabItem(
    tab: AppDockTab,
    isSelected: Boolean,
    showUnreadDot: Boolean,
    modifier: Modifier = Modifier,
    onClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val interactionSource = remember(tab) { MutableInteractionSource() }
    val isPressed by interactionSource.collectIsPressedAsState()
    val isHovered by interactionSource.collectIsHoveredAsState()

    val targetPillBackground = when {
        isSelected -> tokens.selectedSurface
        isPressed || isHovered -> tokens.fill1
        else -> Color.Transparent
    }
    val pillBackground by animateColorAsState(
        targetValue = targetPillBackground,
        animationSpec = MochyMotion.fadeSpec(reducedMotion),
        label = "dock_pill_bg",
    )

    val targetContentColor = if (isSelected) tokens.accentInk else tokens.ink2
    val contentColor by animateColorAsState(
        targetValue = targetContentColor,
        animationSpec = MochyMotion.fadeSpec(reducedMotion),
        label = "dock_pill_fg",
    )

    val labelStyle = if (isSelected) typography.dockLabelMedium else typography.dockLabel

    Column(
        modifier = modifier
            .heightIn(min = DockItemHeight)
            .clip(CircleShape)
            .background(pillBackground, CircleShape)
            .selectable(
                selected = isSelected,
                interactionSource = interactionSource,
                indication = null,
                role = Role.Tab,
                onClick = onClick,
            )
            .padding(vertical = 4.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(2.dp, Alignment.CenterVertically),
    ) {
        Box(contentAlignment = Alignment.Center) {
            MochyHugeicon(
                name = tab.icon,
                tint = contentColor,
                size = DockIconSize,
                filled = isSelected,
            )
            if (showUnreadDot) {
                Box(
                    modifier = Modifier
                        .align(Alignment.TopEnd)
                        .offset(x = 3.dp, y = (-2).dp)
                        .size(UnreadDotSize)
                        .clip(CircleShape)
                        .background(tokens.accent, CircleShape),
                )
            }
        }
        MochyText(
            text = tab.label,
            style = labelStyle,
            color = contentColor,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}
