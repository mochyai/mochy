package com.mochy.android.features.chat.panel

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInHorizontally
import androidx.compose.animation.slideOutHorizontally
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.captionBar
import androidx.compose.foundation.layout.displayCutout
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInWindow
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.paneTitle
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.TabletopPaneTarget
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.components.rememberTabletopPanePlacement
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.popoverGlass
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.shared.navigation.PredictiveBackVisualState
import com.mochy.android.shared.navigation.mochyPredictiveBackTransform

@Composable
internal fun SessionPanelHeaderRow(
    title: String,
    showBack: Boolean,
    isLoading: Boolean,
    onBack: () -> Unit,
    onRefresh: () -> Unit,
    onDismiss: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (showBack) {
            MochyIconButton(
                onClick = onBack,
                contentDescription = "返回面板总览",
                size = MochyIconButtonSize.Sm,
            ) {
                MochyHugeicon(name = MochyIconName.ArrowLeft, tint = tokens.ink2, size = 16.dp)
            }
        }
        MochyText(
            text = title,
            style = typography.heading,
            color = tokens.ink,
            modifier = Modifier.weight(1f),
        )
        MochyIconButton(
            onClick = onRefresh,
            contentDescription = "刷新",
            size = MochyIconButtonSize.Sm,
            enabled = !isLoading,
        ) {
            MochyHugeicon(
                name = if (isLoading) MochyIconName.Loader2 else MochyIconName.RefreshCw,
                tint = tokens.ink2,
                size = 16.dp,
            )
        }
        MochyIconButton(
            onClick = onDismiss,
            contentDescription = "关闭会话面板",
            size = MochyIconButtonSize.Sm,
        ) {
            MochyHugeicon(name = MochyIconName.X, tint = tokens.ink2, size = 16.dp)
        }
    }
}

@Composable
internal fun DrawerTabStrip(
    selectedTab: SessionPanelSection,
    enabledToolCount: Int,
    enabledSkillCount: Int,
    branchCount: Int,
    subagentCount: Int,
    taskCount: Int,
    fileCount: Int,
    monitorCount: Int,
    onSelectTab: (SessionPanelSection) -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .horizontalScroll(rememberScrollState()),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        SessionPanelSection.entries.forEach { section ->
            val count = when (section) {
                SessionPanelSection.Environment -> 0
                SessionPanelSection.Capabilities -> enabledToolCount
                SessionPanelSection.Skills -> enabledSkillCount
                SessionPanelSection.Usage -> 0
                SessionPanelSection.Branches -> branchCount
                SessionPanelSection.Subagents -> subagentCount
                SessionPanelSection.Tasks -> taskCount
                SessionPanelSection.Files -> fileCount
                SessionPanelSection.Monitors -> monitorCount
            }
            val selected = section == selectedTab
            val chipShape = RoundedCornerShape(MochyRadius.Md)
            Row(
                modifier = Modifier
                    .clip(chipShape)
                    .background(if (selected) tokens.selectedSurface else tokens.fill1, chipShape)
                    .mochyClickable(
                        role = Role.Tab,
                        feedback = MochyPressFeedback.RaisedNeutralFill,
                        shape = chipShape,
                        onClick = { onSelectTab(section) },
                    )
                    .padding(horizontal = 10.dp, vertical = 6.dp),
                horizontalArrangement = Arrangement.spacedBy(5.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyHugeicon(
                    name = section.icon,
                    tint = if (selected) tokens.accentInk else tokens.ink2,
                    size = 14.dp,
                )
                MochyText(
                    text = if (count > 0) "${section.titleZh} $count" else section.titleZh,
                    style = typography.captionMedium,
                    color = if (selected) tokens.accentInk else tokens.ink2,
                    maxLines = 1,
                    tabularNums = true,
                )
            }
        }
    }
}

/**
 * Side-drawer host for regular-width `DRAWER` session panel that blocks blank-area tap
 * click-through to the scrim and constrains the drawer to a single tabletop half-pane when a
 * horizontal fold is active.
 */
@Composable
internal fun SessionPanelSideDrawerHost(
    visible: Boolean,
    backVisual: PredictiveBackVisualState,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
    content: @Composable ColumnScope.() -> Unit,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val metrics = LocalMochyAdaptiveMetrics.current
    val density = LocalDensity.current
    var originWindowYdp by remember { mutableFloatStateOf(0f) }

    BoxWithConstraints(
        modifier = modifier
            .fillMaxSize()
            .onGloballyPositioned { coords ->
                val yDp = with(density) { coords.positionInWindow().y.toDp().value }
                if (yDp != originWindowYdp) originWindowYdp = yDp
            },
    ) {
        val placement = rememberTabletopPanePlacement(
            metrics = metrics,
            containerHeightDp = maxHeight.value,
            originWindowYdp = originWindowYdp,
            minLowerPaneDp = 180f,
            panePaddingReserveDp = 16f,
        )
        val topInsets = WindowInsets.statusBars
            .union(WindowInsets.captionBar)
            .union(WindowInsets.displayCutout)
            .only(WindowInsetsSides.Top)
        val bottomInsets = WindowInsets.navigationBars
            .union(WindowInsets.ime)
            .union(WindowInsets.displayCutout)
            .only(WindowInsetsSides.Bottom)
        val endInsets = WindowInsets.navigationBars
            .union(WindowInsets.displayCutout)
            .only(WindowInsetsSides.End)
        val drawerSafeInsets = when (placement.target) {
            TabletopPaneTarget.LOWER -> bottomInsets.union(endInsets)
            TabletopPaneTarget.UPPER -> topInsets.union(endInsets)
            TabletopPaneTarget.FULL -> topInsets.union(bottomInsets).union(endInsets)
        }
        val scrimInteraction = remember { MutableInteractionSource() }
        val drawerTapBlockInteraction = remember { MutableInteractionSource() }

        AnimatedVisibility(
            visible = visible,
            enter = fadeIn(MochyMotion.fadeSpec(reducedMotion)),
            exit = fadeOut(MochyMotion.fadeSpec(reducedMotion)),
        ) {
            Box(
                modifier = Modifier
                    .fillMaxSize()
                    .background(tokens.dialogBackdrop)
                    .clickable(
                        interactionSource = scrimInteraction,
                        indication = null,
                        onClickLabel = "关闭",
                        onClick = onDismiss,
                    ),
            )
        }

        Box(
            modifier = Modifier
                .fillMaxSize()
                .padding(top = placement.containerTopPadDp.dp, bottom = placement.containerBottomPadDp.dp),
            contentAlignment = Alignment.CenterEnd,
        ) {
            AnimatedVisibility(
                visible = visible,
                enter = slideInHorizontally(MochyMotion.layoutSpec(reducedMotion)) { it },
                exit = slideOutHorizontally(MochyMotion.layoutSpec(reducedMotion)) { it },
            ) {
                val drawerShape = RoundedCornerShape(MochyRadius.Xxl)
                Column(
                    modifier = Modifier
                        .mochyPredictiveBackTransform(backVisual, reducedMotion)
                        .windowInsetsPadding(drawerSafeInsets)
                        .padding(8.dp)
                        .widthIn(max = 360.dp)
                        .fillMaxWidth()
                        .fillMaxHeight()
                        .semantics { paneTitle = "会话面板" }
                        .popoverGlass(shape = drawerShape, highOcclusionModal = false, elevation = MochyElevation.Elev2)
                        .clickable(
                            interactionSource = drawerTapBlockInteraction,
                            indication = null,
                            onClick = {},
                        )
                        .padding(horizontal = 14.dp, vertical = 12.dp),
                    verticalArrangement = Arrangement.spacedBy(10.dp),
                    content = content,
                )
            }
        }
    }
}
