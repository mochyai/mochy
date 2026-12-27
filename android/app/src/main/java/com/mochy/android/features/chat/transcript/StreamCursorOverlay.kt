package com.mochy.android.features.chat.transcript

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.mochyElevation
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import kotlin.math.abs
import kotlinx.coroutines.delay

internal const val STREAM_CURSOR_EXIT_MS: Float = 748f
internal const val STREAM_STALL_DELAY_MS: Long = 800L

/**
 * Streaming caret overlay supporting live blink, stalled accent breathe, and the locked
 * `748ms` 4-stage natural exit pulse (`0..220ms` collapse to `2×2.dp` dot -> `220..418ms`
 * expand `1.35x` -> `418..616ms` settle `1.0x` -> `616..748ms` vanish).
 */
@Composable
fun StreamCursorOverlay(
    isLive: Boolean,
    modifier: Modifier = Modifier,
    isStalled: Boolean = false,
    isThinking: Boolean = false,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion

    var wasLive by remember { mutableStateOf(isLive) }
    var exiting by remember { mutableStateOf(false) }
    var exitElapsedMs by remember { mutableFloatStateOf(0f) }

    LaunchedEffect(isLive, reducedMotion) {
        if (isLive) {
            wasLive = true
            exiting = false
            exitElapsedMs = 0f
        } else if (wasLive) {
            wasLive = false
            if (reducedMotion) {
                exiting = false
                return@LaunchedEffect
            }
            exiting = true
            var startNanos = -1L
            while (exiting) {
                withFrameNanos { now ->
                    if (startNanos < 0L) startNanos = now
                    val ms = (now - startNanos) / 1_000_000f
                    exitElapsedMs = ms
                    if (ms >= STREAM_CURSOR_EXIT_MS) {
                        exiting = false
                    }
                }
            }
        }
    }

    if (!isLive && !exiting) return

    val blinkAlpha = if (isLive && !reducedMotion) {
        val infinite = rememberInfiniteTransition(label = "stream_cursor_pulse")
        val value by infinite.animateFloat(
            initialValue = if (isStalled) 0.35f else 1.0f,
            targetValue = if (isStalled) 1.0f else 0.15f,
            animationSpec = infiniteRepeatable(
                animation = tween(
                    durationMillis = if (isStalled) 700 else 530,
                    easing = FastOutSlowInEasing,
                ),
                repeatMode = RepeatMode.Reverse,
            ),
            label = "stream_cursor_alpha",
        )
        value
    } else {
        1f
    }

    val caretColor = when {
        isStalled -> tokens.accent
        isThinking -> tokens.ink3
        else -> tokens.ink
    }

    Canvas(modifier = modifier.size(width = 6.dp, height = 16.dp)) {
        val barWidthPx = (if (isStalled && isLive) 3.dp else 2.dp).toPx()
        val fullHeightPx = 15.dp.toPx()
        val dotSizePx = 2.dp.toPx()
        val centerX = size.width * 0.5f

        if (isLive) {
            drawRoundRect(
                color = caretColor.copy(alpha = caretColor.alpha * blinkAlpha),
                topLeft = Offset(centerX - barWidthPx * 0.5f, size.height - fullHeightPx),
                size = Size(barWidthPx, fullHeightPx),
                cornerRadius = CornerRadius(barWidthPx * 0.5f, barWidthPx * 0.5f),
            )
        } else {
            val ms = exitElapsedMs.coerceIn(0f, STREAM_CURSOR_EXIT_MS)
            when {
                ms <= 220f -> {
                    val t = (ms / 220f).coerceIn(0f, 1f)
                    val h = fullHeightPx + (dotSizePx - fullHeightPx) * t
                    drawRoundRect(
                        color = caretColor,
                        topLeft = Offset(centerX - dotSizePx * 0.5f, size.height - h),
                        size = Size(dotSizePx, h),
                        cornerRadius = CornerRadius(dotSizePx * 0.5f, dotSizePx * 0.5f),
                    )
                }
                ms <= 418f -> {
                    val t = ((ms - 220f) / 198f).coerceIn(0f, 1f)
                    val radius = (dotSizePx * 0.5f) * (1f + 0.35f * t)
                    drawCircle(color = caretColor, radius = radius, center = Offset(centerX, size.height - dotSizePx * 0.5f))
                }
                ms <= 616f -> {
                    val t = ((ms - 418f) / 198f).coerceIn(0f, 1f)
                    val radius = (dotSizePx * 0.5f) * (1.35f - 0.35f * t)
                    drawCircle(color = caretColor, radius = radius, center = Offset(centerX, size.height - dotSizePx * 0.5f))
                }
                else -> {
                    val t = ((ms - 616f) / (STREAM_CURSOR_EXIT_MS - 616f)).coerceIn(0f, 1f)
                    val scale = (1f - t).coerceAtLeast(0f)
                    val radius = (dotSizePx * 0.5f) * scale
                    if (radius > 0.1f) {
                        drawCircle(
                            color = caretColor.copy(alpha = caretColor.alpha * scale),
                            radius = radius,
                            center = Offset(centerX, size.height - dotSizePx * 0.5f),
                        )
                    }
                }
            }
        }
    }
}

/**
 * Three-dot waiting/stall assistant pill appearing after `800ms` of stream silence while a run
 * remains active without visible token output.
 */
@Composable
fun StallPillRow(
    isStreamingActive: Boolean,
    contentSignature: Int,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    var showStall by remember { mutableStateOf(false) }

    LaunchedEffect(isStreamingActive, contentSignature) {
        if (!isStreamingActive) {
            showStall = false
            return@LaunchedEffect
        }
        showStall = false
        delay(STREAM_STALL_DELAY_MS)
        showStall = true
    }

    val bubbleShape = RoundedCornerShape(
        topStart = MochyRadius.Sm,
        topEnd = MochyRadius.Lg,
        bottomEnd = MochyRadius.Lg,
        bottomStart = MochyRadius.Lg,
    )

    AnimatedVisibility(
        visible = showStall,
        modifier = modifier,
        enter = expandVertically(MochyMotion.layoutSpec(reducedMotion)) + fadeIn(MochyMotion.fadeSpec(reducedMotion)),
        exit = shrinkVertically(MochyMotion.layoutSpec(reducedMotion)) + fadeOut(MochyMotion.fadeSpec(reducedMotion)),
    ) {
        Box(
            modifier = Modifier
                .padding(top = 4.dp)
                .mochyElevation(MochyElevation.Bubble, bubbleShape)
                .clip(bubbleShape)
                .background(tokens.bubbleAssistant, bubbleShape)
                .padding(horizontal = 12.dp, vertical = 10.dp),
        ) {
            StreamWaitingDots(reducedMotion = reducedMotion)
        }
    }
}

@Composable
internal fun StreamWaitingDots(
    reducedMotion: Boolean,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val phase = if (reducedMotion) {
        0.5f
    } else {
        val infinite = rememberInfiniteTransition(label = "stream_waiting_dots")
        val p by infinite.animateFloat(
            initialValue = 0f,
            targetValue = 1f,
            animationSpec = infiniteRepeatable(
                animation = tween(durationMillis = 1200, easing = LinearEasing),
                repeatMode = RepeatMode.Restart,
            ),
            label = "stream_waiting_dots_phase",
        )
        p
    }

    Row(
        modifier = modifier,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        repeat(3) { index ->
            val shifted = ((phase - index * 0.20f) % 1f + 1f) % 1f
            val wave = if (reducedMotion) 0.60f else {
                val dist = abs(shifted - 0.5f) * 2f
                0.30f + 0.70f * (1f - dist).coerceIn(0f, 1f)
            }
            Box(
                modifier = Modifier
                    .size(6.dp)
                    .graphicsLayer { alpha = wave }
                    .clip(CircleShape)
                    .background(tokens.ink2, CircleShape),
            )
        }
    }
}
