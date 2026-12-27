package com.mochy.android.features.chat.map

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.gestures.detectDragGestures
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.popoverGlass
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.ConversationMapLayout
import com.mochy.android.domain.chat.MessageRole
import kotlin.math.min

/**
 * Interactive frosted-glass minimap (`144x96.dp` mobile / `180x120.dp` tablet, `MAP-07`).
 * Tap or drag anywhere to pan [cameraState] directly to that world region.
 */
@Composable
internal fun ConversationMinimapCard(
    layout: ConversationMapLayout,
    cameraState: ConversationMapCameraState,
    viewportWidthDp: Float,
    viewportHeightDp: Float,
    isWide: Boolean,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val widthDp = if (isWide) 180.dp else 144.dp
    val heightDp = if (isWide) 120.dp else 96.dp
    val shape = RoundedCornerShape(MochyRadius.Lg)

    fun mapOffsetToWorld(tapPx: Offset, canvasSize: Size): Offset {
        val box = layout.boundingBox
        val pad = 12f
        val availW = (canvasSize.width - pad * 2f).coerceAtLeast(1f)
        val availH = (canvasSize.height - pad * 2f).coerceAtLeast(1f)
        val worldW = box.width.coerceAtLeast(1f)
        val worldH = box.height.coerceAtLeast(1f)
        val s = min(availW / worldW, availH / worldH)
        val ox = pad + (availW - worldW * s) * 0.5f - box.minX * s
        val oy = pad + (availH - worldH * s) * 0.5f - box.minY * s
        return Offset((tapPx.x - ox) / s, (tapPx.y - oy) / s)
    }

    Box(
        modifier = modifier
            .size(width = widthDp, height = heightDp)
            .popoverGlass(shape = shape, elevation = MochyElevation.Elev2),
    ) {
        Canvas(
            modifier = Modifier
                .fillMaxSize()
                .pointerInput(layout, cameraState, viewportWidthDp, viewportHeightDp) {
                    detectTapGestures { offset ->
                        val world = mapOffsetToWorld(offset, Size(size.width.toFloat(), size.height.toFloat()))
                        cameraState.centerOnWorldPoint(world.x, world.y, viewportWidthDp, viewportHeightDp)
                    }
                }
                .pointerInput(layout, cameraState, viewportWidthDp, viewportHeightDp) {
                    detectDragGestures { change, _ ->
                        change.consume()
                        val world = mapOffsetToWorld(change.position, Size(size.width.toFloat(), size.height.toFloat()))
                        cameraState.centerOnWorldPoint(world.x, world.y, viewportWidthDp, viewportHeightDp)
                    }
                },
        ) {
            val box = layout.boundingBox
            val pad = 12f
            val availW = (size.width - pad * 2f).coerceAtLeast(1f)
            val availH = (size.height - pad * 2f).coerceAtLeast(1f)
            val worldW = box.width.coerceAtLeast(1f)
            val worldH = box.height.coerceAtLeast(1f)
            val s = min(availW / worldW, availH / worldH)
            val ox = pad + (availW - worldW * s) * 0.5f - box.minX * s
            val oy = pad + (availH - worldH * s) * 0.5f - box.minY * s

            for (edge in layout.edges) {
                drawLine(
                    color = tokens.lineStrong,
                    start = Offset(ox + edge.x1 * s, oy + edge.y1 * s),
                    end = Offset(ox + edge.x2 * s, oy + edge.y2 * s),
                    strokeWidth = 1f,
                )
            }
            for (node in layout.nodes) {
                val pos = layout.positions[node.id] ?: continue
                val left = ox + (pos.x - pos.widthDp * 0.5f) * s
                val top = oy + pos.y * s
                val nodeColor = if (node.role == MessageRole.USER) tokens.accent else tokens.ink3
                drawRoundRect(
                    color = nodeColor.copy(alpha = 0.65f),
                    topLeft = Offset(left, top),
                    size = Size((pos.widthDp * s).coerceAtLeast(3f), (pos.heightDp * s).coerceAtLeast(2f)),
                    cornerRadius = CornerRadius(2f, 2f),
                )
            }

            // Active camera viewport highlight box
            val viewWorldLeft = -cameraState.cameraX / cameraState.zoom
            val viewWorldTop = -cameraState.cameraY / cameraState.zoom
            val viewWorldW = viewportWidthDp / cameraState.zoom
            val viewWorldH = viewportHeightDp / cameraState.zoom
            val vpTopLeft = Offset(ox + viewWorldLeft * s, oy + viewWorldTop * s)
            val vpSize = Size(viewWorldW * s, viewWorldH * s)
            drawRect(color = tokens.accent.copy(alpha = 0.06f), topLeft = vpTopLeft, size = vpSize)
            drawRect(
                color = tokens.accent.copy(alpha = 0.45f),
                topLeft = vpTopLeft,
                size = vpSize,
                style = Stroke(width = 1.dp.toPx()),
            )
        }
    }
}
