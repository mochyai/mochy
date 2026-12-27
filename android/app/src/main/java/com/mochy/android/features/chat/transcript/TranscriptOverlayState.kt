package com.mochy.android.features.chat.transcript

import androidx.compose.runtime.Composable
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.layout.LayoutCoordinates
import androidx.compose.ui.layout.positionInRoot
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.MessageRole
import com.mochy.android.domain.layout.AdaptiveRect
import kotlin.math.ceil

/**
 * Shared state bridge allowing [ChatScreen] to render frosted-glass Layer-2/3 transcript chrome
 * ([BackToBottomButton] and [MessageMenuOverlay]) as siblings outside `MochyBackdropHost`.
 */
@Stable
class TranscriptOverlayController {
    var activeMenuAnchor: MessageMenuAnchor? by mutableStateOf(null)
        internal set

    var selectingTextMessageId: String? by mutableStateOf(null)
        internal set

    var isSendDisabled: Boolean by mutableStateOf(false)
        internal set

    var showBackToBottom: Boolean by mutableStateOf(false)
        internal set

    var backToBottomState: BackToBottomState by mutableStateOf(BackToBottomState.Idle)
        internal set

    internal var onMenuActionHandler: ((ChatMessage, MessageMenuAction, String?) -> Unit)? = null
    internal var onBackToBottomClickHandler: (() -> Unit)? = null

    fun showMenu(anchor: MessageMenuAnchor) {
        selectingTextMessageId = null
        activeMenuAnchor = anchor
    }

    fun dismissMenu() {
        activeMenuAnchor = null
    }

    fun dispatchMenuAction(
        message: ChatMessage,
        action: MessageMenuAction,
        toolCallId: String? = activeMenuAnchor?.toolCallId,
    ) {
        if (action == MessageMenuAction.COPY_SELECTION) {
            selectingTextMessageId = message.id
            activeMenuAnchor = null
        } else {
            onMenuActionHandler?.invoke(message, action, toolCallId)
        }
    }

    fun clearSelection() {
        selectingTextMessageId = null
    }

    fun triggerBackToBottom() {
        onBackToBottomClickHandler?.invoke()
    }

    fun resetForBranch() {
        activeMenuAnchor = null
        selectingTextMessageId = null
    }
}

@Composable
fun rememberTranscriptOverlayController(): TranscriptOverlayController = remember {
    TranscriptOverlayController()
}

internal data class MessageMenuPlacement(
    val placeAbove: Boolean,
    val panelLeftPx: Float,
    val panelTopPx: Float,
    val arrowCenterXPx: Float,
    val arrowTopPx: Float,
    val pivotX: Float,
    val pivotY: Float,
)

/**
 * Computes anchored popover placement clamped within [overlayWidthPx] × [overlayHeightPx].
 * Flips below the anchor when insufficient space remains above [minTopPx].
 */
internal fun computeMessageMenuPlacement(
    anchorX: Float,
    anchorY: Float,
    overlayWidthPx: Float,
    overlayHeightPx: Float,
    panelWidthPx: Float,
    panelHeightPx: Float,
    minTopPx: Float,
    edgePadPx: Float,
    gapPx: Float,
    arrowWidthPx: Float,
    arrowHeightPx: Float,
): MessageMenuPlacement {
    val placeAbove = anchorY - gapPx - panelHeightPx >= minTopPx
    val panelTopPx = if (placeAbove) {
        (anchorY - gapPx - panelHeightPx).coerceAtLeast(minTopPx)
    } else {
        (anchorY + gapPx).coerceAtMost(
            (overlayHeightPx - panelHeightPx - edgePadPx).coerceAtLeast(minTopPx),
        )
    }
    val panelLeftPx = (anchorX - panelWidthPx * 0.5f)
        .coerceIn(edgePadPx, (overlayWidthPx - panelWidthPx - edgePadPx).coerceAtLeast(edgePadPx))
    val arrowCenterX = anchorX
        .coerceIn(panelLeftPx + arrowWidthPx, panelLeftPx + panelWidthPx - arrowWidthPx)
    val arrowTopPx = if (placeAbove) panelTopPx + panelHeightPx else panelTopPx - arrowHeightPx
    val pivotX = ((arrowCenterX - panelLeftPx) / panelWidthPx.coerceAtLeast(1f)).coerceIn(0.1f, 0.9f)
    val pivotY = if (placeAbove) 1f else 0f
    return MessageMenuPlacement(
        placeAbove = placeAbove,
        panelLeftPx = panelLeftPx,
        panelTopPx = panelTopPx,
        arrowCenterXPx = arrowCenterX,
        arrowTopPx = arrowTopPx,
        pivotX = pivotX,
        pivotY = pivotY,
    )
}

/**
 * Computes maximum panel width in dp bounded by the unobstructed anchor-side span of any
 * intersecting vertical hinge so wide action rows wrap cleanly instead of crossing the hinge.
 */
internal fun resolveMessageMenuMaxPanelWidthDp(
    overlayWidthDp: Float,
    edgePadDp: Float,
    anchorXDp: Float,
    verticalFoldsDp: List<AdaptiveRect>,
    foldClearanceDp: Float = 12f,
    minPanelWidthDp: Float = 56f,
): Float {
    val fullWidthDp = (overlayWidthDp - edgePadDp * 2f).coerceAtLeast(minPanelWidthDp)
    val hinge = verticalFoldsDp.firstOrNull { rect ->
        rect.height > rect.width &&
            rect.left > edgePadDp &&
            rect.right < overlayWidthDp - edgePadDp
    } ?: return fullWidthDp
    val leftSpanDp = (hinge.left - foldClearanceDp - edgePadDp).coerceAtLeast(0f)
    val rightSpanDp = ((overlayWidthDp - edgePadDp) - (hinge.right + foldClearanceDp)).coerceAtLeast(0f)
    val preferredSpanDp = if (anchorXDp <= hinge.centerX) {
        if (leftSpanDp >= minPanelWidthDp) leftSpanDp else rightSpanDp
    } else {
        if (rightSpanDp >= minPanelWidthDp) rightSpanDp else leftSpanDp
    }
    val chosenSpanDp = if (preferredSpanDp >= minPanelWidthDp) preferredSpanDp else maxOf(leftSpanDp, rightSpanDp)
    return chosenSpanDp.coerceIn(minPanelWidthDp, fullWidthDp)
}

/**
 * Adjusts physical top-left menu coordinates to avoid overlapping any horizontal or vertical fold
 * bounds while keeping the pointer arrow aligned with [anchorX].
 */
internal fun adjustMenuPlacementForFolds(
    base: MessageMenuPlacement,
    folds: List<AdaptiveRect>,
    anchorX: Float,
    anchorY: Float,
    overlayWidthPx: Float,
    overlayHeightPx: Float,
    panelWidthPx: Float,
    panelHeightPx: Float,
    minTopPx: Float,
    edgePadPx: Float,
    foldClearancePx: Float,
    arrowWidthPx: Float,
    arrowHeightPx: Float,
): MessageMenuPlacement {
    val maxLeft = (overlayWidthPx - panelWidthPx - edgePadPx).coerceAtLeast(edgePadPx)
    val maxTop = (overlayHeightPx - panelHeightPx - edgePadPx).coerceAtLeast(minTopPx)
    var left = base.panelLeftPx.coerceIn(edgePadPx, maxLeft)
    var top = base.panelTopPx.coerceIn(minTopPx, maxTop)
    for (fold in folds) {
        val fL = fold.left - foldClearancePx
        val fT = fold.top - foldClearancePx
        val fR = fold.right + foldClearancePx
        val fB = fold.bottom + foldClearancePx
        if (left >= fR || left + panelWidthPx <= fL || top >= fB || top + panelHeightPx <= fT) continue
        if (fold.width >= fold.height) {
            val aboveRoom = fT - minTopPx
            val belowRoom = (overlayHeightPx - edgePadPx) - fB
            val pickAbove = (anchorY <= fold.centerY && aboveRoom >= panelHeightPx) ||
                !(anchorY > fold.centerY && belowRoom >= panelHeightPx) && aboveRoom >= belowRoom
            top = (if (pickAbove) fT - panelHeightPx else fB).coerceIn(minTopPx, maxTop)
        } else {
            val leftRoom = fL - edgePadPx
            val rightRoom = (overlayWidthPx - edgePadPx) - fR
            val pickLeft = (anchorX <= fold.centerX && leftRoom >= panelWidthPx) ||
                !(anchorX > fold.centerX && rightRoom >= panelWidthPx) && leftRoom >= rightRoom
            left = (if (pickLeft) fL - panelWidthPx else fR).coerceIn(edgePadPx, maxLeft)
        }
    }
    val placeAbove = (top + panelHeightPx * 0.5f) < anchorY
    val arrowCenterX = anchorX.coerceIn(
        left + arrowWidthPx,
        (left + panelWidthPx - arrowWidthPx).coerceAtLeast(left + arrowWidthPx),
    )
    val arrowTop = if (placeAbove) top + panelHeightPx else top - arrowHeightPx
    val pivotX = ((arrowCenterX - left) / panelWidthPx.coerceAtLeast(1f)).coerceIn(0.1f, 0.9f)
    return MessageMenuPlacement(
        placeAbove = placeAbove,
        panelLeftPx = left,
        panelTopPx = top,
        arrowCenterXPx = arrowCenterX,
        arrowTopPx = arrowTop,
        pivotX = pivotX,
        pivotY = if (placeAbove) 1f else 0f,
    )
}

/**
 * Computes columns per row from available panel width, tile minimum touch-target width, spacing,
 * and panel padding so ultra-narrow screens wrap cleanly instead of clipping trailing actions.
 */
internal fun resolveMessageMenuColumnsPerRow(
    itemCount: Int,
    maxPanelWidthDp: Float,
    tileMinWidthDp: Float = 56f,
    tileGapDp: Float = 2f,
    panelPaddingDp: Float = 4f,
): Int {
    if (itemCount <= 1) return itemCount.coerceAtLeast(1)
    val preferred = if (itemCount <= 5) itemCount else ceil(itemCount / 2.0).toInt()
    val availableContentDp = (maxPanelWidthDp - panelPaddingDp * 2f).coerceAtLeast(tileMinWidthDp)
    val maxFittingCols = ((availableContentDp + tileGapDp) / (tileMinWidthDp + tileGapDp))
        .toInt()
        .coerceAtLeast(1)
    val capped = preferred.coerceAtMost(maxFittingCols)
    return if (capped < itemCount) {
        val rowCount = ceil(itemCount.toDouble() / capped).toInt()
        ceil(itemCount.toDouble() / rowCount).toInt().coerceAtMost(maxFittingCols)
    } else {
        capped
    }
}

/**
 * Caps the context menu card height to the safe vertical viewport span between [minTopDp] and
 * the bottom edge margin [edgePadDp] so single-column menus on short or narrow viewports scroll
 * cleanly rather than clipping off-screen.
 */
internal fun resolveMessageMenuMaxPanelHeightDp(
    overlayHeightDp: Float,
    minTopDp: Float,
    edgePadDp: Float,
    minPanelHeightDp: Float = 56f,
): Float = (overlayHeightDp - minTopDp - edgePadDp).coerceAtLeast(minPanelHeightDp)

internal data class MenuActionItem(
    val action: MessageMenuAction,
    val label: String,
    val icon: MochyIconName,
    val isDanger: Boolean = false,
)

internal fun resolveAnchorInOverlay(anchor: MessageMenuAnchor, overlayCoords: LayoutCoordinates?): Offset {
    val overlay = overlayCoords?.takeIf { it.isAttached } ?: return anchor.anchorOffsetInRoot
    val source = anchor.sourceCoordinates?.takeIf { it.isAttached }
    return if (source != null && anchor.localDownPosition != Offset.Unspecified) {
        overlay.localPositionOf(source, anchor.localDownPosition)
    } else {
        anchor.anchorOffsetInRoot - overlay.positionInRoot()
    }
}

internal fun buildMessageMenuItems(
    message: ChatMessage,
    isSendDisabled: Boolean,
): List<MenuActionItem> = buildList {
    val hasText = message.plainText.isNotBlank()
    if (hasText) {
        add(MenuActionItem(MessageMenuAction.COPY, "复制", MochyIconName.Copy))
        add(MenuActionItem(MessageMenuAction.COPY_SELECTION, "选择文本", MochyIconName.TextSelect))
    }
    if (hasText || message.parts.any { it is MessagePart.ImageAttachment }) {
        add(MenuActionItem(MessageMenuAction.QUOTE, "引用", MochyIconName.Quote))
    }
    if (message.toolCalls.isNotEmpty()) {
        add(MenuActionItem(MessageMenuAction.OPEN_TOOL_SOURCE, "工具原文", MochyIconName.Code2))
    }
    if (!isSendDisabled && message.role == MessageRole.USER && !message.hidden) {
        add(MenuActionItem(MessageMenuAction.EDIT_AND_FORK, "编辑", MochyIconName.Pencil))
    }
    if (!isSendDisabled && message.role == MessageRole.ASSISTANT) {
        add(MenuActionItem(MessageMenuAction.REGENERATE, "重试", MochyIconName.RotateCcw))
    }
    if (!isSendDisabled && message.seqNo > 0L) {
        add(MenuActionItem(MessageMenuAction.BRANCH_FROM_HERE, "从此分叉", MochyIconName.GitBranch))
    }
    add(MenuActionItem(MessageMenuAction.MULTI_SELECT_SHARE, "多选", MochyIconName.CheckSquare))
    add(MenuActionItem(MessageMenuAction.DELETE, "删除", MochyIconName.Trash2, isDanger = true))
}
