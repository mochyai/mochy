package com.mochy.android.features.chat.map

import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.geometry.RoundRect
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathOperation
import com.mochy.android.domain.chat.BezierEdge
import com.mochy.android.domain.chat.ConversationMapConstants
import com.mochy.android.domain.chat.ConversationMapLayout
import com.mochy.android.domain.chat.MapNodePosition
import com.mochy.android.domain.chat.MessageRole

/**
 * Pure Compose `Path` geometry builders for [ConversationMapCanvas] (`MAP-02`, `MAP-04`):
 * - Bubble card silhouettes (`16.dp` work / `14.dp` message corners, `6.dp` directional tail)
 * - `PathOperation.Union` 3-layer `2.5.dp` stacked tool card silhouette (zero overlap ghosting)
 * - Combined world-space cutout `Path` for `ClipOp.Difference` dot-grid masking
 * - Cubic Bezier edge curves
 */
internal object ConversationMapGeometry {
    private const val WORK_CORNER_DP = 16f
    private const val MESSAGE_CORNER_DP = 14f
    private const val TAIL_CORNER_DP = 6f

    fun nodeWorldRect(pos: MapNodePosition, liftDp: Float = 0f): Rect {
        val halfW = pos.widthDp * 0.5f
        return Rect(
            left = pos.x - halfW,
            top = pos.y - liftDp,
            right = pos.x + halfW,
            bottom = pos.y + pos.heightDp - liftDp,
        )
    }

    fun buildNodeCardPath(
        rect: Rect,
        isUser: Boolean,
        isWork: Boolean,
        scale: Float,
    ): Path {
        val mainR = (if (isWork) WORK_CORNER_DP else MESSAGE_CORNER_DP) * scale
        val tailR = TAIL_CORNER_DP * scale
        val topLeft = CornerRadius(mainR, mainR)
        val topRight = CornerRadius(mainR, mainR)
        val bottomRight = if (isUser) CornerRadius(tailR, tailR) else CornerRadius(mainR, mainR)
        val bottomLeft = if (isUser) CornerRadius(mainR, mainR) else CornerRadius(tailR, tailR)
        return Path().apply {
            addRoundRect(
                RoundRect(
                    rect = rect,
                    topLeft = topLeft,
                    topRight = topRight,
                    bottomRight = bottomRight,
                    bottomLeft = bottomLeft,
                ),
            )
        }
    }

    /**
     * Merges the front card with up to `3` behind-shifted (`-2.5.dp * i, +2.5.dp * i`) tool stack
     * layers via `PathOperation.Union` so semi-transparent fills render as one clean silhouette
     * and dot-grid cutouts match the exact outer perimeter (`MAP-04`).
     */
    fun buildStackedCardUnionPath(
        frontRect: Rect,
        stackLayers: Int,
        isUser: Boolean,
        isWork: Boolean,
        scale: Float,
    ): Path {
        val clampedLayers = stackLayers.coerceIn(0, ConversationMapConstants.MAX_VISIBLE_STACK_LAYERS)
        var unified = buildNodeCardPath(frontRect, isUser = isUser, isWork = isWork, scale = scale)
        if (clampedLayers <= 0) return unified

        val step = ConversationMapConstants.STACK_LAYER_OFFSET_DP * scale
        for (layerIdx in 1..clampedLayers) {
            val dx = -step * layerIdx
            val dy = step * layerIdx
            val shifted = frontRect.translate(dx, dy)
            val layerPath = buildNodeCardPath(shifted, isUser = isUser, isWork = isWork, scale = scale)
            val merged = Path()
            merged.op(unified, layerPath, PathOperation.Union)
            unified = merged
        }
        return unified
    }

    /**
     * Builds the union of every visible node card and stacked tool silhouette in screen space so
     * the `20x20.dp` dot grid can be clipped with `ClipOp.Difference` (`MAP-02`).
     */
    fun buildDotCutoutPath(
        layout: ConversationMapLayout,
        cameraX: Float,
        cameraY: Float,
        zoom: Float,
        densityPx: Float,
        selectedNodeId: String?,
        selectedLiftDp: Float,
    ): Path {
        val scale = zoom * densityPx
        val cutout = Path()
        for (node in layout.nodes) {
            val pos = layout.positions[node.id] ?: continue
            val lift = if (node.id == selectedNodeId) selectedLiftDp else 0f
            val worldRect = nodeWorldRect(pos, liftDp = lift)
            val screenRect = worldRectToScreen(worldRect, cameraX, cameraY, zoom, densityPx)
            val outline = buildStackedCardUnionPath(
                frontRect = screenRect,
                stackLayers = pos.visibleStackLayers,
                isUser = node.role == MessageRole.USER,
                isWork = node.work != null,
                scale = scale,
            )
            cutout.addPath(outline)
        }
        return cutout
    }

    fun buildBezierEdgePath(
        edge: BezierEdge,
        cameraX: Float,
        cameraY: Float,
        zoom: Float,
        densityPx: Float,
    ): Path {
        fun sx(wx: Float): Float = (wx * zoom + cameraX) * densityPx
        fun sy(wy: Float): Float = (wy * zoom + cameraY) * densityPx
        return Path().apply {
            moveTo(sx(edge.x1), sy(edge.y1))
            cubicTo(
                sx(edge.cx1),
                sy(edge.cy1),
                sx(edge.cx2),
                sy(edge.cy2),
                sx(edge.x2),
                sy(edge.y2),
            )
        }
    }

    fun worldRectToScreen(
        worldRect: Rect,
        cameraX: Float,
        cameraY: Float,
        zoom: Float,
        densityPx: Float,
    ): Rect = Rect(
        left = (worldRect.left * zoom + cameraX) * densityPx,
        top = (worldRect.top * zoom + cameraY) * densityPx,
        right = (worldRect.right * zoom + cameraX) * densityPx,
        bottom = (worldRect.bottom * zoom + cameraY) * densityPx,
    )
}
