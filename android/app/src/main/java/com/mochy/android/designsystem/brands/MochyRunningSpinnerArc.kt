package com.mochy.android.designsystem.brands

import androidx.compose.animation.core.withInfiniteAnimationFrameMillis
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.withTransform
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp

/**
 * Conic `0.85s` orbiting blue running ring rendered around active conversation avatars
 * (`ConversationSidebarItem.vue`).
 */
@Composable
internal fun OrbitingRunningHalo(
    diameter: Dp,
    ringWidth: Dp,
    lampRunColor: Color,
    reducedMotion: Boolean,
) {
    var angleDeg by remember { mutableFloatStateOf(0f) }
    LaunchedEffect(reducedMotion) {
        if (reducedMotion) {
            angleDeg = 0f
            return@LaunchedEffect
        }
        var startMs = -1L
        while (true) {
            withInfiniteAnimationFrameMillis { frameMs ->
                if (startMs < 0L) startMs = frameMs
                angleDeg = (((frameMs - startMs) % 850L).toFloat() / 850f) * 360f
            }
        }
    }

    val stops = remember(lampRunColor) {
        arrayOf(
            0.00f to lampRunColor.copy(alpha = 0.20f),
            0.17f to lampRunColor.copy(alpha = 0.28f),
            0.33f to lampRunColor.copy(alpha = 0.55f),
            0.50f to lampRunColor.copy(alpha = 0.85f),
            0.64f to lampRunColor,
            0.78f to lampRunColor.copy(alpha = 0.65f),
            0.92f to lampRunColor.copy(alpha = 0.28f),
            1.00f to lampRunColor.copy(alpha = 0.20f),
        )
    }

    Canvas(modifier = Modifier.size(diameter).clearAndSetSemantics {}) {
        val strokePx = ringWidth.toPx()
        val radius = (this.size.minDimension - strokePx) * 0.5f
        if (radius <= 0f) return@Canvas
        withTransform({
            rotate(degrees = angleDeg, pivot = center)
        }) {
            drawCircle(
                brush = Brush.sweepGradient(colorStops = stops, center = center),
                radius = radius,
                center = center,
                style = Stroke(width = strokePx),
            )
        }
    }
}

/**
 * Fallback `12.dp` rotating arc indicator shown when the orbiting avatar halo preference is off
 * (`ConversationSidebarItem.vue`: `0.9s` rotation, `runInk` in light mode, `lampRun` in dark mode).
 */
@Composable
fun MochyRunningSpinnerArc(
    isDark: Boolean,
    modifier: Modifier = Modifier,
    size: Dp = 12.dp,
    strokeWidth: Dp = 1.6.dp,
    reducedMotion: Boolean = false,
    arcColor: Color = if (isDark) Color(0xFF3B82F6) else Color(0xFF1D4ED8),
    trackColor: Color = if (isDark) Color(0x26FFFFFF) else Color(0x26000000),
) {
    var angleDeg by remember { mutableFloatStateOf(0f) }
    LaunchedEffect(reducedMotion) {
        if (reducedMotion) {
            angleDeg = 0f
            return@LaunchedEffect
        }
        var startMs = -1L
        while (true) {
            withInfiniteAnimationFrameMillis { frameMs ->
                if (startMs < 0L) startMs = frameMs
                angleDeg = (((frameMs - startMs) % 900L).toFloat() / 900f) * 360f
            }
        }
    }

    Canvas(modifier = modifier.size(size).clearAndSetSemantics {}) {
        val strokePx = strokeWidth.toPx()
        val d = (this.size.minDimension - strokePx).coerceAtLeast(0f)
        val topLeft = Offset(strokePx * 0.5f, strokePx * 0.5f)
        drawCircle(color = trackColor, radius = d * 0.5f, center = center, style = Stroke(width = strokePx))
        drawArc(
            color = arcColor,
            startAngle = -90f + angleDeg,
            sweepAngle = 270f,
            useCenter = false,
            topLeft = topLeft,
            size = Size(d, d),
            style = Stroke(width = strokePx, cap = StrokeCap.Round),
        )
    }
}
