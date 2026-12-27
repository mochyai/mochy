package com.mochy.android.designsystem.components

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.captionBar
import androidx.compose.foundation.layout.displayCutout
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.TransformOrigin
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.nestedscroll.nestedScroll
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.layout.positionInWindow
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.paneTitle
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.popoverGlass
import com.mochy.android.designsystem.tokens.EscapePriority
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.designsystem.tokens.LocalMochyEscapeRegistrar
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import kotlin.math.roundToInt

/**
 * Layer-3 **sibling-scrim** floating bottom sheet.
 *
 * - Scrim (`tokens.dialogBackdrop`) and sheet panel are sibling nodes so the panel samples
 *   Tier-3 `popoverGlass` cleanly without inheriting a nested backdrop root.
 * - Drag/fling and predictive-back state live in [rememberSheetDragController].
 * - Constrains max height to the lower pane on half-opened horizontal tabletop folds so sheets
 *   remain reachable without straddling the hinge crease.
 */
@Composable
fun MochySheetScaffold(
    visible: Boolean,
    onDismissRequest: () -> Unit,
    modifier: Modifier = Modifier,
    sheetModifier: Modifier = Modifier,
    sheetTitle: String? = null,
    dismissOnScrimClick: Boolean = true,
    showDragHandle: Boolean = true,
    maxWidth: Dp = 520.dp,
    escapePriority: Int = EscapePriority.SHEET,
    onBackRequest: (() -> Unit)? = null,
    content: @Composable ColumnScope.() -> Unit,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val adaptiveMetrics = LocalMochyAdaptiveMetrics.current
    val escapeRegistrar = LocalMochyEscapeRegistrar.current
    val density = LocalDensity.current
    val currentOnDismiss by rememberUpdatedState(onDismissRequest)
    val currentOnBack by rememberUpdatedState(onBackRequest)
    val predictiveShiftMaxPx = with(density) { 28.dp.toPx() }
    var originWindowYdp by remember { mutableFloatStateOf(0f) }

    DisposableEffect(visible, escapeRegistrar, escapePriority) {
        if (!visible || escapeRegistrar == null) {
            onDispose {}
        } else {
            val unregister = escapeRegistrar.register(escapePriority) {
                (currentOnBack ?: currentOnDismiss).invoke()
                true
            }
            onDispose { unregister() }
        }
    }

    val drag = rememberSheetDragController(
        visible = visible,
        reducedMotion = reducedMotion,
        onDismissRequest = onDismissRequest,
    )

    SheetPredictiveBackHandler(
        enabled = visible,
        onProgressChanged = { progress, swipeRight ->
            drag.backProgress = progress
            drag.backSwipeRight = swipeRight
        },
        onBackCompleted = {
            val backHandler = currentOnBack
            if (backHandler != null) {
                drag.backProgress = 0f
                backHandler()
            } else {
                drag.onPredictiveBackCompleted()
            }
        },
    )

    val topSafeInsets = WindowInsets.statusBars
        .union(WindowInsets.captionBar)
        .union(WindowInsets.displayCutout)
        .only(WindowInsetsSides.Top)
    val horizontalSafeInsets = WindowInsets.displayCutout
        .union(WindowInsets.navigationBars)
        .only(WindowInsetsSides.Horizontal)
    val bottomSideSafeInsets = WindowInsets.navigationBars
        .union(WindowInsets.ime)
        .union(WindowInsets.displayCutout)
        .only(WindowInsetsSides.Bottom + WindowInsetsSides.Horizontal)

    BoxWithConstraints(
        modifier = modifier
            .fillMaxSize()
            .onGloballyPositioned { coords ->
                val yDp = with(density) { coords.positionInWindow().y.toDp().value }
                if (yDp != originWindowYdp) originWindowYdp = yDp
            },
    ) {
        val placement = rememberTabletopPanePlacement(
            metrics = adaptiveMetrics,
            containerHeightDp = maxHeight.value,
            originWindowYdp = originWindowYdp,
            minLowerPaneDp = 160f,
            panePaddingReserveDp = 16f,
        )
        val paneMaxHeight = placement.maxContentHeightDp?.takeIf { it > 0f }?.dp ?: Dp.Unspecified
        val topClearanceDp = when {
            placement.target != TabletopPaneTarget.FULL -> 8.dp
            adaptiveMetrics.isShortLandscapeCompact -> 12.dp
            else -> 40.dp
        }
        val sheetSafeInsets = when (placement.target) {
            TabletopPaneTarget.LOWER -> bottomSideSafeInsets
            TabletopPaneTarget.UPPER -> topSafeInsets.union(horizontalSafeInsets)
            TabletopPaneTarget.FULL -> topSafeInsets.union(bottomSideSafeInsets)
        }
        val scrimInteractionSource = remember { MutableInteractionSource() }
        val sheetTapBlockInteraction = remember { MutableInteractionSource() }

        AnimatedVisibility(
            visible = visible,
            enter = fadeIn(MochyMotion.fadeSpec(reducedMotion)),
            exit = fadeOut(MochyMotion.fadeSpec(reducedMotion)),
        ) {
            Box(
                modifier = Modifier
                    .fillMaxSize()
                    .graphicsLayer { alpha = drag.scrimDragFactor }
                    .background(tokens.dialogBackdrop)
                    .let { mod ->
                        if (dismissOnScrimClick) {
                            mod.clickable(
                                interactionSource = scrimInteractionSource,
                                indication = null,
                                onClickLabel = "关闭",
                                onClick = { currentOnDismiss() },
                            )
                        } else {
                            mod.pointerInput(Unit) {
                                awaitPointerEventScope {
                                    while (true) {
                                        awaitPointerEvent().changes.forEach { it.consume() }
                                    }
                                }
                            }
                        }
                    },
            )
        }

        Box(
            modifier = Modifier
                .fillMaxSize()
                .padding(top = placement.containerTopPadDp.dp, bottom = placement.containerBottomPadDp.dp),
            contentAlignment = Alignment.BottomCenter,
        ) {
            AnimatedVisibility(
                visible = visible,
                enter = slideInVertically(MochyMotion.layoutSpec(reducedMotion)) { it },
                exit = slideOutVertically(MochyMotion.layoutSpec(reducedMotion)) { it },
            ) {
                val sheetShape = RoundedCornerShape(MochyRadius.Xxl)
                Column(
                    modifier = sheetModifier
                        .windowInsetsPadding(sheetSafeInsets)
                        .padding(start = 8.dp, end = 8.dp, bottom = 8.dp, top = topClearanceDp)
                        .widthIn(max = maxWidth)
                        .let { mod ->
                            if (paneMaxHeight != Dp.Unspecified) {
                                mod.heightIn(max = paneMaxHeight)
                            } else {
                                mod
                            }
                        }
                        .fillMaxWidth()
                        .offset { IntOffset(x = 0, y = drag.dragOffsetPx.roundToInt()) }
                        .graphicsLayer {
                            if (!reducedMotion && drag.backProgress > 0f) {
                                val scale = 1f - 0.06f * drag.backProgress
                                scaleX = scale
                                scaleY = scale
                                translationY = predictiveShiftMaxPx * drag.backProgress
                                translationX = (if (drag.backSwipeRight) -1f else 1f) * 10.dp.toPx() * drag.backProgress
                                transformOrigin = TransformOrigin(0.5f, 1f)
                            }
                        }
                        .onSizeChanged { sz ->
                            if (sz.height > 0) drag.sheetHeightPx = sz.height.toFloat()
                        }
                        .nestedScroll(drag.nestedScrollConnection)
                        .semantics {
                            if (sheetTitle != null) paneTitle = sheetTitle
                        }
                        .popoverGlass(shape = sheetShape, highOcclusionModal = false, elevation = MochyElevation.Elev2)
                        .clickable(
                            interactionSource = sheetTapBlockInteraction,
                            indication = null,
                            onClick = {},
                        )
                        .then(drag.verticalDragModifier()),
                ) {
                    if (showDragHandle) {
                        Box(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(top = 10.dp, bottom = 6.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Box(
                                modifier = Modifier
                                    .width(36.dp)
                                    .height(4.dp)
                                    .clip(CircleShape)
                                    .background(tokens.lineStrong, CircleShape),
                            )
                        }
                    }
                    content()
                }
            }
        }
    }
}
