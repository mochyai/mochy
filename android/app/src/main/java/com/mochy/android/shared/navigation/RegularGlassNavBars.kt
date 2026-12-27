package com.mochy.android.shared.navigation

import androidx.compose.animation.animateColorAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.hoverable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsHoveredAsState
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.ProvidableCompositionLocal
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.PointerIcon
import androidx.compose.ui.input.pointer.pointerHoverIcon
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.mochyElevation
import com.mochy.android.designsystem.materials.popoverGlass
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

internal val RegularNavCapsuleHeight = 44.dp
internal val RegularNavUnreadDotSize = 6.dp
internal val RegularNavCompactLabelThresholdDp = 240.dp
private val MasterNavPillHeight = 36.dp
private val CollapseVisualSize = 38.dp

/**
 * Hides the selected pill's short Chinese label on narrow hinge-snapped master widths
 * (`<= 240.dp`, e.g. `220.dp`) so all 4 navigation icons fit cleanly without label truncation.
 */
internal fun shouldShowMasterNavSelectedLabel(barWidthDp: Float): Boolean =
    barWidthDp > RegularNavCompactLabelThresholdDp.value

/**
 * Ambient navigation state provided by `RegularWorkspaceShell` so [MochyRegularSplitLayout] and
 * all four detail headers render unified Liquid Glass navigation without threading navigation
 * callbacks through every destination screen.
 */
@Immutable
data class MochyRegularNavState(
    val tabs: List<AppDockTab>,
    val selectedTab: AppDockTab,
    val hasUnreadMessages: Boolean,
    val isMasterVisible: Boolean,
    val onSelectTab: (AppDockTab) -> Unit,
    val onReselectCurrentTab: (AppDockTab) -> Unit,
    val onToggleMaster: () -> Unit,
)

val LocalMochyRegularNavState: ProvidableCompositionLocal<MochyRegularNavState?> =
    compositionLocalOf { null }

private fun AppDockTab.shortCapsuleLabel(): String = when (this) {
    AppDockTab.MESSAGES -> "消息"
    AppDockTab.CLOUD_SPACE -> "空间"
    AppDockTab.ENVIRONMENTS -> "环境"
    AppDockTab.SETTINGS -> "设置"
}

/**
 * Top-of-master Liquid Glass segmented navigation capsule + matching collapse circle rendered
 * inside [MochyRegularSplitLayout] (both docked and `<700dp` overlay master card), aligned at
 * `y = 8.dp` with the detail header.
 */
@Composable
fun RegularMasterGlassNavBar(
    navState: MochyRegularNavState,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val tactile = LocalTactileEngine.current
    val collapseInteraction = remember { MutableInteractionSource() }
    val isCollapseHovered by collapseInteraction.collectIsHoveredAsState()
    val isCollapsePressed by collapseInteraction.collectIsPressedAsState()

    BoxWithConstraints(
        modifier = modifier
            .fillMaxWidth()
            .padding(start = 12.dp, end = 12.dp, top = 8.dp, bottom = 6.dp),
    ) {
        val showSelectedLabel = shouldShowMasterNavSelectedLabel(maxWidth.value + 24f)
        val activeWeight = when {
            !showSelectedLabel -> 1f
            navState.tabs.size <= 2 -> 1.5f
            else -> 1.9f
        }
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(RegularNavCapsuleHeight),
            horizontalArrangement = Arrangement.spacedBy(4.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Row(
                modifier = Modifier
                    .weight(1f)
                    .height(RegularNavCapsuleHeight)
                    .popoverGlass(
                        shape = CircleShape,
                        highOcclusionModal = false,
                        drawRim = true,
                        elevation = MochyElevation.Elev1,
                    )
                    .selectableGroup()
                    .padding(horizontal = 4.dp)
                    .testTag("regular_destination_rail"),
                horizontalArrangement = Arrangement.spacedBy(2.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                navState.tabs.forEach { tab ->
                    val isSelected = tab == navState.selectedTab
                    MasterGlassNavSegment(
                        tab = tab,
                        isSelected = isSelected,
                        showSelectedLabel = showSelectedLabel,
                        showUnreadDot = !isSelected && tab == AppDockTab.MESSAGES && navState.hasUnreadMessages,
                        modifier = Modifier.weight(if (isSelected) activeWeight else 1f),
                        onClick = {
                            if (isSelected) {
                                navState.onReselectCurrentTab(tab)
                            } else {
                                tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                                navState.onSelectTab(tab)
                            }
                        },
                    )
                }
            }

            Box(
                modifier = Modifier
                    .size(RegularNavCapsuleHeight)
                    .hoverable(collapseInteraction)
                    .pointerHoverIcon(PointerIcon.Hand)
                    .mochyClickable(
                        role = Role.Button,
                        feedback = MochyPressFeedback.None,
                        shape = CircleShape,
                        interactionSource = collapseInteraction,
                        onClickLabel = "收起侧边栏",
                        onClick = {
                            tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                            navState.onToggleMaster()
                        },
                    )
                    .testTag("regular_rail_sidebar_toggle"),
                contentAlignment = Alignment.Center,
            ) {
                Box(
                    modifier = Modifier
                        .size(CollapseVisualSize)
                        .popoverGlass(
                            shape = CircleShape,
                            highOcclusionModal = false,
                            drawRim = true,
                            elevation = MochyElevation.Elev1,
                        )
                        .let { mod ->
                            if (isCollapseHovered || isCollapsePressed) {
                                mod.background(tokens.fill1, CircleShape)
                            } else {
                                mod
                            }
                        },
                    contentAlignment = Alignment.Center,
                ) {
                    MochyHugeicon(
                        name = MochyIconName.PanelLeft,
                        tint = tokens.ink2,
                        size = 17.dp,
                        contentDescription = "收起侧边栏",
                    )
                }
            }
        }
    }
}

@Composable
private fun MasterGlassNavSegment(
    tab: AppDockTab,
    isSelected: Boolean,
    showSelectedLabel: Boolean,
    showUnreadDot: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val interactionSource = remember(tab) { MutableInteractionSource() }
    val isHovered by interactionSource.collectIsHoveredAsState()
    val isPressed by interactionSource.collectIsPressedAsState()

    val pillBg by animateColorAsState(
        targetValue = when {
            isSelected -> tokens.selectedSurface
            isPressed || isHovered -> tokens.fill1
            else -> Color.Transparent
        },
        animationSpec = MochyMotion.fadeSpec(reducedMotion),
        label = "regular_nav_seg_bg",
    )
    val contentTint by animateColorAsState(
        targetValue = if (isSelected) tokens.accentInk else tokens.ink2,
        animationSpec = MochyMotion.fadeSpec(reducedMotion),
        label = "regular_nav_seg_fg",
    )

    Box(
        modifier = modifier
            .height(RegularNavCapsuleHeight)
            .hoverable(interactionSource)
            .pointerHoverIcon(PointerIcon.Hand)
            .semantics { contentDescription = tab.label }
            .selectable(
                selected = isSelected,
                interactionSource = interactionSource,
                indication = null,
                role = Role.Tab,
                onClick = onClick,
            )
            .padding(vertical = 4.dp),
        contentAlignment = Alignment.Center,
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(MasterNavPillHeight)
                .let { mod -> if (isSelected) mod.mochyElevation(MochyElevation.Elev0, CircleShape) else mod }
                .clip(CircleShape)
                .background(pillBg, CircleShape)
                .padding(horizontal = if (isSelected && showSelectedLabel) 8.dp else 0.dp),
            horizontalArrangement = Arrangement.spacedBy(if (showSelectedLabel) 4.dp else 0.dp, Alignment.CenterHorizontally),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Box(contentAlignment = Alignment.Center) {
                MochyHugeicon(
                    name = tab.icon,
                    tint = contentTint,
                    size = if (isSelected && showSelectedLabel) 17.dp else 18.dp,
                    filled = isSelected,
                )
                if (showUnreadDot) {
                    Box(
                        modifier = Modifier
                            .align(Alignment.TopEnd)
                            .offset(x = 3.dp, y = (-2).dp)
                            .size(RegularNavUnreadDotSize)
                            .clip(CircleShape)
                            .background(tokens.accent, CircleShape),
                    )
                }
            }
            if (isSelected && showSelectedLabel) {
                MochyText(
                    text = tab.shortCapsuleLabel(),
                    style = typography.captionMedium,
                    color = contentTint,
                    maxLines = 1,
                    softWrap = false,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
    }
}
