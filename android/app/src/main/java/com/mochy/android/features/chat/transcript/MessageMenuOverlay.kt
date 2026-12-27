package com.mochy.android.features.chat.transcript

import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.absoluteOffset
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.AbsoluteAlignment
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawWithCache
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.TransformOrigin
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.layout.LayoutCoordinates
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.layout.positionInWindow
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.popoverGlass
import com.mochy.android.designsystem.tokens.EscapePriority
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.designsystem.tokens.LocalMochyEscapeRegistrar
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.layout.AdaptiveRect
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.navigation.MochyPredictiveBackHandler
import kotlin.math.roundToInt

/**
 * Actions available inside the frosted-glass [MessageMenuOverlay].
 */
enum class MessageMenuAction {
    COPY,
    COPY_SELECTION,
    QUOTE,
    EDIT_AND_FORK,
    REGENERATE,
    BRANCH_FROM_HERE,
    MULTI_SELECT_SHARE,
    OPEN_TOOL_SOURCE,
    DELETE,
}

/**
 * Anchor payload identifying which [ChatMessage] triggered the menu and where the long-press
 * occurred, optionally carrying live [sourceCoordinates] and [localDownPosition] for exact
 * conversion into [MessageMenuOverlay]'s local coordinate space.
 */
data class MessageMenuAnchor(
    val message: ChatMessage,
    val anchorOffsetInRoot: Offset,
    val sourceCoordinates: LayoutCoordinates? = null,
    val localDownPosition: Offset = Offset.Unspecified,
    val toolCallId: String? = null,
)

/**
 * Layer-3 sibling-scrim frosted-glass (`popoverGlass`) long-press context menu with an
 * independent sibling glass pointer arrow, triggered after the `400ms` `4%` bubble sink and
 * [TactileBoundary.CONTEXT_MENU_LIFT].
 */
@Composable
fun MessageMenuOverlay(
    anchor: MessageMenuAnchor?,
    isSendDisabled: Boolean,
    onAction: (ChatMessage, MessageMenuAction, String?) -> Unit,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
) {
    if (anchor == null) return
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val adaptiveMetrics = LocalMochyAdaptiveMetrics.current
    val escapeRegistrar = LocalMochyEscapeRegistrar.current
    val tactile = LocalTactileEngine.current
    val density = LocalDensity.current
    val currentOnDismiss by rememberUpdatedState(onDismiss)
    val statusBarTopPx = with(density) {
        WindowInsets.statusBars.asPaddingValues().calculateTopPadding().toPx()
    }

    val items = remember(anchor.message, isSendDisabled) {
        buildMessageMenuItems(anchor.message, isSendDisabled)
    }
    if (items.isEmpty()) return

    // Enter composition strictly while the menu is open so back & Escape sit at topmost Z-order.
    MochyPredictiveBackHandler(
        enabled = true,
        onBackCompleted = onDismiss,
    )
    DisposableEffect(escapeRegistrar) {
        val unregister = escapeRegistrar?.register(EscapePriority.MESSAGE_MENU) {
            currentOnDismiss()
            true
        }
        onDispose { unregister?.invoke() }
    }

    var overlayCoords by remember { mutableStateOf<LayoutCoordinates?>(null) }
    var measuredPanelSize by remember(anchor.message.id, items.size) { mutableStateOf(IntSize.Zero) }
    var appeared by remember(anchor.message.id, anchor.anchorOffsetInRoot) { mutableStateOf(false) }
    LaunchedEffect(anchor.message.id, anchor.anchorOffsetInRoot, measuredPanelSize) {
        if (measuredPanelSize != IntSize.Zero) appeared = true
    }

    val menuScale by animateFloatAsState(
        targetValue = if (appeared || reducedMotion) 1f else 0.65f,
        animationSpec = MochyMotion.popSpec(reducedMotion),
        label = "message_menu_scale",
    )
    val menuAlpha by animateFloatAsState(
        targetValue = if (appeared || (reducedMotion && measuredPanelSize != IntSize.Zero)) 1f else 0f,
        animationSpec = MochyMotion.fadeSpec(reducedMotion),
        label = "message_menu_alpha",
    )

    val tileMinWidthDp = 56.dp
    val tileMinHeightDp = 48.dp
    val tileGapDp = 2.dp
    val panelPaddingDp = 4.dp

    BoxWithConstraints(
        modifier = modifier
            .fillMaxSize()
            .onGloballyPositioned { overlayCoords = it },
    ) {
        val screenWidthPx = constraints.maxWidth.toFloat()
        val screenHeightPx = constraints.maxHeight.toFloat()
        val isTightEdge = adaptiveMetrics.isUltraNarrowCompact || adaptiveMetrics.isShortLandscapeCompact ||
            maxWidth.value < 360f || maxHeight.value < 480f
        val edgePadDp = if (isTightEdge) 12.dp else 16.dp
        val edgePadPx = with(density) { edgePadDp.toPx() }
        val foldClearanceDp = 12f
        val originInWindow = overlayCoords?.takeIf { it.isAttached }?.positionInWindow() ?: Offset.Zero
        val originInWindowXDp = with(density) { originInWindow.x.toDp().value }
        val originInWindowYDp = with(density) { originInWindow.y.toDp().value }
        val dx = originInWindowXDp - adaptiveMetrics.windowOriginXDp
        val dy = originInWindowYDp - adaptiveMetrics.windowOriginYDp
        val localVerticalFoldsDp = (adaptiveMetrics.verticalOcclusionRectsDp + adaptiveMetrics.verticalSeparatingRectsDp)
            .map { r -> AdaptiveRect(r.left - dx, r.top - dy, r.right - dx, r.bottom - dy) }
        val foldRectsDp = localVerticalFoldsDp + adaptiveMetrics.horizontalSeparatingRectsDp
            .map { r -> AdaptiveRect(r.left - dx, r.top - dy, r.right - dx, r.bottom - dy) }
        val anchorInOverlay = resolveAnchorInOverlay(anchor, overlayCoords)
        val anchorXDp = with(density) { anchorInOverlay.x.toDp().value }
        val maxPanelWidthDp = resolveMessageMenuMaxPanelWidthDp(
            overlayWidthDp = maxWidth.value,
            edgePadDp = edgePadDp.value,
            anchorXDp = anchorXDp,
            verticalFoldsDp = localVerticalFoldsDp,
            foldClearanceDp = foldClearanceDp,
            minPanelWidthDp = tileMinWidthDp.value + panelPaddingDp.value * 2f,
        )
        val columnsPerRow = resolveMessageMenuColumnsPerRow(
            itemCount = items.size,
            maxPanelWidthDp = maxPanelWidthDp,
            tileMinWidthDp = tileMinWidthDp.value,
            tileGapDp = tileGapDp.value,
            panelPaddingDp = panelPaddingDp.value,
        )
        val rows = remember(items, columnsPerRow) { items.chunked(columnsPerRow) }
        val fallbackWidthDp = tileMinWidthDp * columnsPerRow +
            tileGapDp * (columnsPerRow - 1).coerceAtLeast(0) +
            panelPaddingDp * 2
        val fallbackHeightDp = tileMinHeightDp * rows.size +
            tileGapDp * (rows.size - 1).coerceAtLeast(0) +
            panelPaddingDp * 2
        val maxPanelWidthPx = with(density) { maxPanelWidthDp.dp.toPx() }.coerceAtLeast(1f)
        val statusBarTopDp = with(density) { statusBarTopPx.toDp().value }
        val maxPanelHeightDp = resolveMessageMenuMaxPanelHeightDp(
            overlayHeightDp = maxHeight.value,
            minTopDp = statusBarTopDp + edgePadDp.value,
            edgePadDp = edgePadDp.value,
            minPanelHeightDp = tileMinHeightDp.value + panelPaddingDp.value * 2f,
        )
        val maxPanelHeightPx = with(density) { maxPanelHeightDp.dp.toPx() }.coerceAtLeast(1f)
        val panelWidthPx = (if (measuredPanelSize.width > 0) measuredPanelSize.width.toFloat() else with(density) { fallbackWidthDp.toPx() })
            .coerceAtMost(maxPanelWidthPx)
        val panelHeightPx = (if (measuredPanelSize.height > 0) measuredPanelSize.height.toFloat() else with(density) { fallbackHeightDp.toPx() })
            .coerceAtMost(maxPanelHeightPx)
        val gapPx = with(density) { (if (isTightEdge) 16.dp else 24.dp).toPx() }
        val arrowWidthPx = with(density) { 12.dp.toPx() }
        val arrowHeightPx = with(density) { 6.dp.toPx() }
        val foldRectsPx = with(density) {
            foldRectsDp.map { r ->
                AdaptiveRect(r.left.dp.toPx(), r.top.dp.toPx(), r.right.dp.toPx(), r.bottom.dp.toPx())
            }
        }
        val basePlacement = computeMessageMenuPlacement(
            anchorX = anchorInOverlay.x, anchorY = anchorInOverlay.y,
            overlayWidthPx = screenWidthPx, overlayHeightPx = screenHeightPx,
            panelWidthPx = panelWidthPx, panelHeightPx = panelHeightPx,
            minTopPx = statusBarTopPx + edgePadPx, edgePadPx = edgePadPx,
            gapPx = gapPx, arrowWidthPx = arrowWidthPx, arrowHeightPx = arrowHeightPx,
        )
        val placement = adjustMenuPlacementForFolds(
            base = basePlacement, folds = foldRectsPx,
            anchorX = anchorInOverlay.x, anchorY = anchorInOverlay.y,
            overlayWidthPx = screenWidthPx, overlayHeightPx = screenHeightPx,
            panelWidthPx = panelWidthPx, panelHeightPx = panelHeightPx,
            minTopPx = statusBarTopPx + edgePadPx, edgePadPx = edgePadPx,
            foldClearancePx = with(density) { foldClearanceDp.dp.toPx() },
            arrowWidthPx = arrowWidthPx, arrowHeightPx = arrowHeightPx,
        )

        // Sibling backdrop scrim (never wraps the glass panel)
        Box(
            modifier = Modifier
                .fillMaxSize()
                .background(tokens.dialogBackdrop.copy(alpha = tokens.dialogBackdrop.alpha * 0.45f))
                .clickable(
                    interactionSource = remember { MutableInteractionSource() },
                    indication = null,
                    onClick = onDismiss,
                ),
        )

        // Independent sibling glass pointer arrow anchored in physical top-left coordinates so RTL
        // never mirrors hinge-avoidance geometry.
        val arrowFill = if (MochyTheme.reducedTransparency) tokens.raisedSolid else tokens.popoverGlass
        Spacer(
            modifier = Modifier
                .align(AbsoluteAlignment.TopLeft)
                .absoluteOffset {
                    IntOffset(
                        x = (placement.arrowCenterXPx - arrowWidthPx * 0.5f).roundToInt(),
                        y = placement.arrowTopPx.roundToInt(),
                    )
                }
                .size(width = 12.dp, height = 6.dp)
                .graphicsLayer { alpha = if (measuredPanelSize == IntSize.Zero) 0f else menuAlpha }
                .drawWithCache {
                    val triangle = Path().apply {
                        if (placement.placeAbove) {
                            moveTo(0f, 0f)
                            lineTo(size.width, 0f)
                            lineTo(size.width * 0.5f, size.height)
                            close()
                        } else {
                            moveTo(size.width * 0.5f, 0f)
                            lineTo(size.width, size.height)
                            lineTo(0f, size.height)
                            close()
                        }
                    }
                    onDrawBehind {
                        drawPath(path = triangle, color = arrowFill)
                    }
                },
        )

        // Frosted popoverGlass action panel anchored in physical top-left coordinates.
        Column(
            modifier = Modifier
                .align(AbsoluteAlignment.TopLeft)
                .absoluteOffset { IntOffset(placement.panelLeftPx.roundToInt(), placement.panelTopPx.roundToInt()) }
                .widthIn(max = maxPanelWidthDp.dp)
                .heightIn(max = maxPanelHeightDp.dp)
                .onSizeChanged { size -> if (size != measuredPanelSize) measuredPanelSize = size }
                .graphicsLayer {
                    transformOrigin = TransformOrigin(placement.pivotX, placement.pivotY)
                    scaleX = menuScale; scaleY = menuScale
                    alpha = if (measuredPanelSize == IntSize.Zero) 0f else menuAlpha
                }
                .popoverGlass(shape = RoundedCornerShape(14.dp), elevation = MochyElevation.Elev2)
                .verticalScroll(rememberScrollState())
                .padding(panelPaddingDp),
            verticalArrangement = Arrangement.spacedBy(tileGapDp),
        ) {
            rows.forEach { rowItems ->
                Row(horizontalArrangement = Arrangement.spacedBy(tileGapDp)) {
                    rowItems.forEach { item ->
                        MessageMenuActionTile(item = item) {
                            tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                            onAction(anchor.message, item.action, anchor.toolCallId)
                            onDismiss()
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun MessageMenuActionTile(
    item: MenuActionItem,
    onClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val fg = if (item.isDanger) tokens.dangerInk else tokens.ink

    Column(
        modifier = Modifier
            .widthIn(min = 56.dp)
            .heightIn(min = 48.dp)
            .mochyClickable(
                role = Role.Button,
                feedback = MochyPressFeedback.NeutralFill,
                shape = RoundedCornerShape(10.dp),
                onClick = onClick,
            )
            .padding(horizontal = 6.dp, vertical = 6.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(4.dp, Alignment.CenterVertically),
    ) {
        MochyHugeicon(name = item.icon, tint = fg, size = 18.dp)
        MochyText(
            text = item.label,
            style = typography.metaMedium,
            color = fg,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}
