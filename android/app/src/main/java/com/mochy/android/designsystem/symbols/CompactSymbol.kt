package com.mochy.android.designsystem.symbols

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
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
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.svg.SvgPathParser
import kotlin.math.min

/**
 * Animated `24x24` context-compaction symbol matching
 * `web/src/components/chat/CompactSymbol.vue` and `compactSymbolMotion.ts`.
 *
 * Draws rounded brackets around three text lines and an upward arrow. While [working] is true
 * (and [reducedMotion] is false), runs the `2600ms` Fritsch-Carlson monotone cubic folding loop;
 * when stopped, eases back smoothly to the rest pose over `236ms`.
 */
@Composable
fun CompactSymbol(
    tint: Color,
    modifier: Modifier = Modifier,
    size: Dp = 18.dp,
    working: Boolean = false,
    reducedMotion: Boolean = false,
    contentDescription: String? = null,
) {
    var currentFrame by remember { mutableStateOf(CompactSymbolFrame.Rest) }

    LaunchedEffect(working, reducedMotion) {
        if (reducedMotion) {
            currentFrame = CompactSymbolFrame.Rest
            return@LaunchedEffect
        }
        if (working) {
            var startNanos = -1L
            while (true) {
                withFrameNanos { now ->
                    if (startNanos < 0L) startNanos = now
                    val elapsedMs = ((now - startNanos) / 1_000_000.0).coerceAtLeast(0.0)
                    currentFrame = CompactSymbolMotion.sample(elapsedMs)
                }
            }
        } else if (currentFrame != CompactSymbolFrame.Rest) {
            val from = currentFrame
            var settleStartNanos = -1L
            while (currentFrame != CompactSymbolFrame.Rest) {
                withFrameNanos { now ->
                    if (settleStartNanos < 0L) settleStartNanos = now
                    val raw = ((now - settleStartNanos) / 1_000_000.0) / CompactSymbolMotion.SETTLE_DURATION_MS
                    if (raw >= 1.0) {
                        currentFrame = CompactSymbolFrame.Rest
                    } else {
                        val eased = CompactSymbolMotion.fadeEase(raw.coerceAtLeast(0.0)).toFloat()
                        currentFrame = CompactSymbolFrame.lerp(from, CompactSymbolFrame.Rest, eased)
                    }
                }
            }
        }
    }

    val bracketsPath = remember { SvgPathParser.toComposePath(COMPACT_BRACKETS_D) }
    val arrowPath = remember { SvgPathParser.toComposePath(COMPACT_ARROW_D) }
    val semanticsMod = if (contentDescription == null) {
        Modifier.clearAndSetSemantics {}
    } else {
        Modifier.semantics { this.contentDescription = contentDescription }
    }
    val vbStroke = if (size <= 14.dp) 1.8f else 1.5f
    val frame = if (reducedMotion) CompactSymbolFrame.Rest else currentFrame

    Canvas(
        modifier = modifier
            .size(size)
            .then(semanticsMod),
    ) {
        val minDim = min(this.size.width, this.size.height)
        if (minDim <= 0f) return@Canvas
        val s = minDim / 24f
        val dx = (this.size.width - 24f * s) * 0.5f
        val dy = (this.size.height - 24f * s) * 0.5f
        val strokeStyle = Stroke(width = vbStroke, cap = StrokeCap.Round, join = StrokeJoin.Round)

        withTransform({
            translate(left = dx, top = dy)
            scale(scaleX = s, scaleY = s, pivot = Offset.Zero)
        }) {
            drawPath(path = bracketsPath, color = tint, style = strokeStyle)

            if (frame.topOpacity > 0.001f) {
                drawLine(
                    color = tint.copy(alpha = tint.alpha * frame.topOpacity),
                    start = Offset(7f, 7f + frame.topY),
                    end = Offset(17f, 7f + frame.topY),
                    strokeWidth = vbStroke,
                    cap = StrokeCap.Round,
                )
            }

            if (frame.middleOpacity > 0.001f) {
                drawLine(
                    color = tint.copy(alpha = tint.alpha * frame.middleOpacity),
                    start = Offset(7f, 10f + frame.middleY),
                    end = Offset(17f, 10f + frame.middleY),
                    strokeWidth = vbStroke,
                    cap = StrokeCap.Round,
                )
            }

            if (frame.bottomOpacity > 0.001f) {
                val visibleFrac = (1f - frame.bottomDashOffset).coerceIn(0.001f, 1f)
                drawLine(
                    color = tint.copy(alpha = tint.alpha * frame.bottomOpacity),
                    start = Offset(7f, 13f + frame.bottomY),
                    end = Offset(7f + 10f * visibleFrac, 13f + frame.bottomY),
                    strokeWidth = vbStroke,
                    cap = StrokeCap.Round,
                )
            }

            if (frame.arrowY != 0f) {
                withTransform({
                    translate(left = 0f, top = frame.arrowY)
                }) {
                    drawPath(path = arrowPath, color = tint, style = strokeStyle)
                }
            } else {
                drawPath(path = arrowPath, color = tint, style = strokeStyle)
            }
        }
    }
}

internal const val COMPACT_BRACKETS_D: String =
    "M16 21c.93 0 1.395 0 1.776-.102a3 3 0 0 0 2.122-2.122C20 18.396 20 17.93 20 17V7c0-.93 0-1.395-.102-1.776a3 3 0 0 0-2.122-2.122C17.396 3 16.93 3 16 3M8 21c-.93 0-1.395 0-1.776-.102a3 3 0 0 1-2.122-2.122C4 18.396 4 17.93 4 17V7c0-.93 0-1.395.102-1.776a3 3 0 0 1 2.122-2.122C6.605 3 7.07 3 8 3"

internal const val COMPACT_ARROW_D: String = "M14 18.5s-1.473-2-2-2s-2 2-2 2"
