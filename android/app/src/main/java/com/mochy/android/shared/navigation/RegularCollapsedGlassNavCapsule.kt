package com.mochy.android.shared.navigation

import androidx.compose.foundation.background
import androidx.compose.foundation.hoverable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsHoveredAsState
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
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
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.PointerIcon
import androidx.compose.ui.input.pointer.pointerHoverIcon
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Popup
import androidx.compose.ui.window.PopupProperties
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.islandGlass
import com.mochy.android.designsystem.materials.popoverGlass
import com.mochy.android.designsystem.tokens.LocalMochyIsCoveredByOverlayMaster
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

private val CollapsedSegmentWidth = 42.dp

/**
 * Compact `~85×44.dp` Liquid Glass leading capsule rendered in Regular detail headers when the
 * master column is collapsed or in `<700dp` overlay mode: left half expands/opens master, right
 * half opens a `popoverGlass` destination menu routed through [MochyRegularNavState.onSelectTab].
 */
@Composable
fun RegularCollapsedGlassNavCapsule(
    modifier: Modifier = Modifier,
) {
    val navState = LocalMochyRegularNavState.current ?: return
    val tokens = MochyTheme.tokens
    val tactile = LocalTactileEngine.current
    val density = LocalDensity.current
    val isCoveredByOverlay = LocalMochyIsCoveredByOverlayMaster.current

    var menuExpanded by remember { mutableStateOf(false) }
    val toggleInteraction = remember { MutableInteractionSource() }
    val menuInteraction = remember { MutableInteractionSource() }
    val isTogglePressed by toggleInteraction.collectIsPressedAsState()
    val isToggleHovered by toggleInteraction.collectIsHoveredAsState()
    val isMenuPressed by menuInteraction.collectIsPressedAsState()
    val isMenuHovered by menuInteraction.collectIsHoveredAsState()
    val showOtherTabUnread = navState.hasUnreadMessages && navState.selectedTab != AppDockTab.MESSAGES

    Box(modifier = modifier) {
        Row(
            modifier = Modifier
                .height(RegularNavCapsuleHeight)
                .islandGlass(shape = CircleShape, active = menuExpanded, hovered = false)
                .clip(CircleShape),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Box(
                modifier = Modifier
                    .width(CollapsedSegmentWidth)
                    .height(RegularNavCapsuleHeight)
                    .let { mod -> if (!isCoveredByOverlay) mod.testTag("regular_rail_sidebar_toggle") else mod }
                    .hoverable(toggleInteraction)
                    .pointerHoverIcon(PointerIcon.Hand)
                    .let { mod -> if (isTogglePressed || isToggleHovered) mod.background(tokens.fill1) else mod }
                    .mochyClickable(
                        role = Role.Button,
                        feedback = MochyPressFeedback.None,
                        shape = CircleShape,
                        interactionSource = toggleInteraction,
                        onClickLabel = "展开侧边栏",
                        onClick = {
                            menuExpanded = false
                            tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                            navState.onToggleMaster()
                        },
                    ),
                contentAlignment = Alignment.Center,
            ) {
                MochyHugeicon(
                    name = MochyIconName.PanelLeft,
                    tint = tokens.ink2,
                    size = 17.dp,
                )
            }

            Box(
                modifier = Modifier
                    .width(1.dp)
                    .height(18.dp)
                    .background(tokens.line),
            )

            Box(
                modifier = Modifier
                    .width(CollapsedSegmentWidth)
                    .height(RegularNavCapsuleHeight)
                    .testTag("regular_collapsed_nav_menu_trigger")
                    .hoverable(menuInteraction)
                    .pointerHoverIcon(PointerIcon.Hand)
                    .let { mod -> if (isMenuPressed || isMenuHovered || menuExpanded) mod.background(tokens.fill1) else mod }
                    .mochyClickable(
                        role = Role.DropdownList,
                        feedback = MochyPressFeedback.None,
                        shape = CircleShape,
                        interactionSource = menuInteraction,
                        onClickLabel = "切换页面",
                        onClick = {
                            tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                            menuExpanded = !menuExpanded
                        },
                    ),
                contentAlignment = Alignment.Center,
            ) {
                Row(
                    horizontalArrangement = Arrangement.spacedBy(2.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Box(contentAlignment = Alignment.Center) {
                        MochyHugeicon(
                            name = navState.selectedTab.icon,
                            tint = tokens.accentInk,
                            size = 16.dp,
                            filled = true,
                        )
                        if (showOtherTabUnread) {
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
                    MochyHugeicon(
                        name = MochyIconName.ChevronDown,
                        tint = tokens.ink3,
                        size = 11.dp,
                    )
                }
            }
        }

        if (menuExpanded) {
            val yOffsetPx = with(density) { (RegularNavCapsuleHeight + 6.dp).roundToPx() }
            Popup(
                alignment = Alignment.TopStart,
                offset = IntOffset(x = 0, y = yOffsetPx),
                onDismissRequest = { menuExpanded = false },
                properties = PopupProperties(focusable = true),
            ) {
                CollapsedNavDropdownCard(
                    navState = navState,
                    onDismiss = { menuExpanded = false },
                )
            }
        }
    }
}

@Composable
private fun CollapsedNavDropdownCard(
    navState: MochyRegularNavState,
    onDismiss: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val tactile = LocalTactileEngine.current
    val cardShape = RoundedCornerShape(MochyRadius.Xl)
    val rowShape = RoundedCornerShape(MochyRadius.Md)

    Column(
        modifier = Modifier
            .widthIn(min = 168.dp, max = 216.dp)
            .popoverGlass(
                shape = cardShape,
                highOcclusionModal = true,
                drawRim = true,
                elevation = MochyElevation.Elev2,
            )
            .padding(6.dp)
            .testTag("regular_collapsed_nav_menu"),
        verticalArrangement = Arrangement.spacedBy(2.dp),
    ) {
        navState.tabs.forEach { tab ->
            val isSelected = tab == navState.selectedTab
            val interactionSource = remember(tab) { MutableInteractionSource() }
            val isHovered by interactionSource.collectIsHoveredAsState()
            val showDot = !isSelected && tab == AppDockTab.MESSAGES && navState.hasUnreadMessages

            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(40.dp)
                    .clip(rowShape)
                    .background(
                        when {
                            isSelected -> tokens.selectedSurface
                            isHovered -> tokens.fill1
                            else -> Color.Transparent
                        },
                        rowShape,
                    )
                    .hoverable(interactionSource)
                    .pointerHoverIcon(PointerIcon.Hand)
                    .mochyClickable(
                        role = Role.Tab,
                        feedback = MochyPressFeedback.NeutralFill,
                        shape = rowShape,
                        onClickLabel = tab.label,
                        onClick = {
                            onDismiss()
                            if (isSelected) {
                                navState.onReselectCurrentTab(tab)
                            } else {
                                tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                                navState.onSelectTab(tab)
                            }
                        },
                    )
                    .padding(horizontal = 10.dp),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyHugeicon(
                    name = tab.icon,
                    tint = if (isSelected) tokens.accentInk else tokens.ink2,
                    size = 17.dp,
                    filled = isSelected,
                )
                MochyText(
                    text = tab.label,
                    style = if (isSelected) typography.bodyMedium else typography.body,
                    color = if (isSelected) tokens.accentInk else tokens.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                if (showDot) {
                    Box(
                        modifier = Modifier
                            .size(RegularNavUnreadDotSize)
                            .clip(CircleShape)
                            .background(tokens.accent, CircleShape),
                    )
                } else if (isSelected) {
                    MochyHugeicon(
                        name = MochyIconName.Check,
                        tint = tokens.accentInk,
                        size = 15.dp,
                    )
                }
            }
        }
    }
}
