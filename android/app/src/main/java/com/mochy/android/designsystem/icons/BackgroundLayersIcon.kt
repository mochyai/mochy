package com.mochy.android.designsystem.icons

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.withTransform
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.svg.SvgPathParser
import kotlin.math.max
import kotlin.math.min

/**
 * Animated stacked diamond sheets icon for background tasks (`BackgroundLayersIcon.vue` &
 * `backgroundLayersArtwork.ts`). Runs an `1800ms` conveyor cycle when [animated] is true and
 * eases smoothly back to rest when stopped; renders static `Layers` when [reducedMotion] is on.
 */
@Composable
fun BackgroundLayersIcon(
    tint: Color,
    modifier: Modifier = Modifier,
    size: Dp = 14.dp,
    strokeWidth: Dp = 1.5.dp,
    animated: Boolean = false,
    reducedMotion: Boolean = false,
) {
    var phase by remember { mutableFloatStateOf(0f) }

    LaunchedEffect(animated, reducedMotion) {
        if (reducedMotion) {
            phase = 0f
            return@LaunchedEffect
        }
        if (animated) {
            var startNanos = -1L
            val initialPhase = phase
            while (true) {
                withFrameNanos { now ->
                    if (startNanos < 0L) {
                        startNanos = now - (initialPhase * 1_800_000_000f).toLong()
                    }
                    val elapsedMs = ((now - startNanos) / 1_000_000L).coerceAtLeast(0L)
                    phase = ((elapsedMs % 1800L).toFloat()) / 1800f
                }
            }
        } else if (phase > 0.34f && phase < 0.78f) {
            val stopFrom = phase
            var stopStartNanos = -1L
            while (phase > 0f) {
                withFrameNanos { now ->
                    if (stopStartNanos < 0L) stopStartNanos = now
                    val progress = min(1f, ((now - stopStartNanos) / 1_000_000f) / 236f)
                    val eased = BackgroundLayersMotion.ease(progress)
                    val next = stopFrom + (1f - stopFrom) * eased
                    phase = if (progress >= 1f) 0f else next
                }
            }
        } else {
            phase = 0f
        }
    }

    val topPath = remember { SvgPathParser.toComposePath(BackgroundLayersMotion.TOP_D) }
    val middlePath = remember { SvgPathParser.toComposePath(BackgroundLayersMotion.MIDDLE_D) }
    val bottomPath = remember { SvgPathParser.toComposePath(BackgroundLayersMotion.BOTTOM_D) }

    Canvas(
        modifier = modifier
            .size(size)
            .clearAndSetSemantics {},
    ) {
        val minDim = min(this.size.width, this.size.height)
        if (minDim <= 0f) return@Canvas
        val s = minDim / 24f
        val dx = (this.size.width - 24f * s) * 0.5f
        val dy = (this.size.height - 24f * s) * 0.5f
        val vbStroke = (strokeWidth.toPx() / 24.dp.toPx()) * 24f
        val strokeStyle = Stroke(width = vbStroke, cap = StrokeCap.Round, join = StrokeJoin.Round)
        val state = BackgroundLayersMotion.evaluate(phase)

        withTransform({
            translate(left = dx, top = dy)
            scale(scaleX = s, scaleY = s, pivot = Offset.Zero)
        }) {
            if (state.outgoingAlpha > 0.001f) {
                withTransform({
                    translate(left = state.outgoingDx, top = state.outgoingDy)
                }) {
                    drawPath(
                        path = bottomPath,
                        color = tint.copy(alpha = tint.alpha * state.outgoingAlpha),
                        style = strokeStyle,
                    )
                }
            }

            withTransform({
                translate(left = 0f, top = state.middleDy)
            }) {
                drawPath(
                    path = if (state.shift >= 0.999f) bottomPath else middlePath,
                    color = tint,
                    style = strokeStyle,
                )
            }

            if (state.shift < 0.999f) {
                withTransform({
                    translate(left = 0f, top = state.topTranslateY)
                    scale(scaleX = 1f, scaleY = state.topScaleY, pivot = Offset.Zero)
                }) {
                    drawPath(path = topPath, color = tint, style = strokeStyle)
                }
            } else {
                drawPath(path = middlePath, color = tint, style = strokeStyle)
            }

            if (state.incomingAlpha > 0.001f) {
                withTransform({
                    translate(left = 0f, top = state.incomingDy)
                }) {
                    drawPath(
                        path = topPath,
                        color = tint.copy(alpha = tint.alpha * state.incomingAlpha),
                        style = strokeStyle,
                    )
                }
            }
        }
    }
}

internal object BackgroundLayersMotion {
    const val TOP_D: String =
        "M8.64298 3.14559L6.93816 3.93362C4.31272 5.14719 3 5.75397 3 6.75C3 7.74603 4.31272 8.35281 6.93817 9.56638L8.64298 10.3544C10.2952 11.1181 11.1214 11.5 12 11.5C12.8786 11.5 13.7048 11.1181 15.357 10.3544L17.0618 9.56638C19.6873 8.35281 21 7.74603 21 6.75C21 5.75397 19.6873 5.14719 17.0618 3.93362L15.357 3.14559C13.7048 2.38186 12.8786 2 12 2C11.1214 2 10.2952 2.38186 8.64298 3.14559Z"

    const val MIDDLE_D: String =
        "M20.788 11.0972C20.9293 11.2959 21 11.5031 21 11.7309C21 12.7127 19.6873 13.3109 17.0618 14.5072L15.357 15.284C13.7048 16.0368 12.8786 16.4133 12 16.4133C11.1214 16.4133 10.2952 16.0368 8.64298 15.284L6.93817 14.5072C4.31272 13.3109 3 12.7127 3 11.7309C3 11.5031 3.07067 11.2959 3.212 11.0972"

    const val BOTTOM_D: String =
        "M20.3767 16.2661C20.7922 16.5971 21 16.927 21 17.3176C21 18.2995 19.6873 18.8976 17.0618 20.0939L15.357 20.8707C13.7048 21.6236 12.8786 22 12 22C11.1214 22 10.2952 21.6236 8.64298 20.8707L6.93817 20.0939C4.31272 18.8976 3 18.2995 3 17.3176C3 16.927 3.20778 16.5971 3.62334 16.2661"

    data class FrameState(
        val shift: Float,
        val enter: Float,
        val outgoingDx: Float,
        val outgoingDy: Float,
        val outgoingAlpha: Float,
        val middleDy: Float,
        val topScaleY: Float,
        val topTranslateY: Float,
        val incomingDy: Float,
        val incomingAlpha: Float,
    )

    fun ease(value: Float): Float {
        if (value <= 0f) return 0f
        if (value >= 1f) return 1f
        var t = value
        repeat(5) {
            val num = 0.6f * t * (1f - t) + t * t * t - value
            val den = 0.6f - 1.2f * t + 3f * t * t
            if (den > 1e-6f) {
                t = max(0f, min(1f, t - num / den))
            }
        }
        val inv = 1f - t
        return 2.25f * t * inv * inv + 3f * t * t * inv + t * t * t
    }

    fun evaluate(phase: Float): FrameState {
        val shift = ease((phase - 0.34f) / 0.30f)
        val enter = ease((phase - 0.64f) / 0.14f)
        val topScale = 1f + ((16.4133f - 11.7309f) / 4.75f - 1f) * shift
        val topTy = 11.7309f * shift + 6.75f * (1f - shift) - 6.75f * topScale
        return FrameState(
            shift = shift,
            enter = enter,
            outgoingDx = -6f * shift,
            outgoingDy = 6f * shift,
            outgoingAlpha = 1f - shift,
            middleDy = (22f - 16.4133f) * shift,
            topScaleY = topScale,
            topTranslateY = topTy,
            incomingDy = -10.5f * (1f - enter),
            incomingAlpha = enter,
        )
    }
}
