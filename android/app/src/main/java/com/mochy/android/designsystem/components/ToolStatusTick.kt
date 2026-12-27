package com.mochy.android.designsystem.components

import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyTheme

/**
 * Tool execution status states matching `web/src/assets/styles/utilities/tool-call.css`.
 */
enum class ToolTickState {
    /** Active tool execution (`lampRun` + `1800ms` breathing `lampRunGlow` halo). */
    Running,

    /** Completed cleanly (`tokens.ok` bar / `tokens.okInk` check). */
    Done,

    /** Failed (`tokens.lampErr` bar / `tokens.dangerInk` cross). */
    Error,

    /** Cancelled / interrupted (`tokens.ink3 @ 0.60f`, no glow). */
    Aborted,

    /** Held on user question / approval gate (`tokens.accent`, steady, no glow). */
    Waiting,
}

/**
 * Presentation form of [ToolStatusTick]:
 * - [Bar]: Web `.tool-status-tick` (`2.dp × 8.dp`, `2.dp` corner radius vertical bar).
 * - [Glyph]: `14.dp` animated Canvas glyph (spinner arc, stroke-drawn checkmark, error cross).
 */
enum class ToolTickVariant {
    Bar,
    Glyph,
}

@Composable
fun ToolStatusTick(
    state: ToolTickState,
    modifier: Modifier = Modifier,
    variant: ToolTickVariant = ToolTickVariant.Bar,
) {
    when (variant) {
        ToolTickVariant.Bar -> ToolStatusBarTick(state = state, modifier = modifier)
        ToolTickVariant.Glyph -> ToolStatusGlyphTick(state = state, modifier = modifier)
    }
}

@Composable
private fun ToolStatusBarTick(
    state: ToolTickState,
    modifier: Modifier,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion

    val targetColor = when (state) {
        ToolTickState.Running -> tokens.lampRun
        ToolTickState.Done -> tokens.ok
        ToolTickState.Error -> tokens.lampErr
        ToolTickState.Aborted -> tokens.ink3.copy(alpha = 0.60f)
        ToolTickState.Waiting -> tokens.accent
    }
    val barColor by animateColorAsState(
        targetValue = targetColor,
        animationSpec = MochyMotion.fadeSpec(reducedMotion),
        label = "tool_tick_bar_color",
    )

    val glowAlpha = if (state == ToolTickState.Running) {
        if (reducedMotion) {
            MochyMotion.LAMP_GLOW_REDUCED_ALPHA
        } else {
            val infinite = rememberInfiniteTransition(label = "tool_tick_glow")
            val animated by infinite.animateFloat(
                initialValue = MochyMotion.LAMP_GLOW_MIN_ALPHA,
                targetValue = MochyMotion.LAMP_GLOW_MAX_ALPHA,
                animationSpec = infiniteRepeatable(
                    animation = tween(
                        durationMillis = MochyMotion.LAMP_BREATHE_HALF_CYCLE_MS,
                        easing = FastOutSlowInEasing,
                    ),
                    repeatMode = RepeatMode.Reverse,
                ),
                label = "tool_tick_glow_alpha",
            )
            animated
        }
    } else {
        0f
    }

    Canvas(modifier = modifier.size(width = 2.dp, height = 8.dp)) {
        val corner = CornerRadius(2.dp.toPx(), 2.dp.toPx())
        if (state == ToolTickState.Running && glowAlpha > 0f) {
            val center = Offset(size.width * 0.5f, size.height * 0.5f)
            val glowRadius = 6.dp.toPx() + size.maxDimension * 0.5f
            val glowColor = tokens.lampRunGlow.copy(alpha = tokens.lampRunGlow.alpha * glowAlpha)
            drawCircle(
                brush = Brush.radialGradient(
                    0.0f to glowColor,
                    0.5f to glowColor.copy(alpha = glowColor.alpha * 0.5f),
                    1.0f to Color.Transparent,
                    center = center,
                    radius = glowRadius,
                ),
                radius = glowRadius,
                center = center,
            )
        }
        drawRoundRect(
            color = barColor,
            topLeft = Offset.Zero,
            size = size,
            cornerRadius = corner,
        )
    }
}

@Composable
private fun ToolStatusGlyphTick(
    state: ToolTickState,
    modifier: Modifier,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion

    val spinnerAngle = if (state == ToolTickState.Running && !reducedMotion) {
        val infinite = rememberInfiniteTransition(label = "tool_glyph_spinner")
        val angle by infinite.animateFloat(
            initialValue = 0f,
            targetValue = 360f,
            animationSpec = infiniteRepeatable(
                animation = tween(durationMillis = 900, easing = LinearEasing),
                repeatMode = RepeatMode.Restart,
            ),
            label = "tool_spinner_angle",
        )
        angle
    } else {
        -45f
    }

    val checkProgress by animateFloatAsState(
        targetValue = if (state == ToolTickState.Done) 1f else 0f,
        animationSpec = MochyMotion.popSpec(reducedMotion),
        label = "tool_check_progress",
    )

    Canvas(modifier = modifier.size(14.dp)) {
        val strokePx = 1.6.dp.toPx()
        val stroke = Stroke(width = strokePx, cap = StrokeCap.Round, join = StrokeJoin.Round)
        val w = size.width
        val h = size.height

        when (state) {
            ToolTickState.Running -> {
                // Light rows use deeper `runInk` (>= 3:1 contrast); dark rows keep `lampRun`.
                val arcColor = if (tokens.isDark) tokens.lampRun else tokens.runInk
                val inset = strokePx
                drawArc(
                    color = arcColor,
                    startAngle = spinnerAngle,
                    sweepAngle = 250f,
                    useCenter = false,
                    topLeft = Offset(inset, inset),
                    size = Size(w - inset * 2f, h - inset * 2f),
                    style = stroke,
                )
            }
            ToolTickState.Done -> {
                val p1 = Offset(w * 0.20f, h * 0.52f)
                val p2 = Offset(w * 0.43f, h * 0.74f)
                val p3 = Offset(w * 0.80f, h * 0.28f)
                val p = checkProgress.coerceIn(0f, 1f)
                val path = Path().apply {
                    moveTo(p1.x, p1.y)
                    val kneeSplit = 0.42f
                    if (p <= kneeSplit) {
                        val t = (p / kneeSplit).coerceIn(0f, 1f)
                        lineTo(p1.x + (p2.x - p1.x) * t, p1.y + (p2.y - p1.y) * t)
                    } else {
                        lineTo(p2.x, p2.y)
                        val t = ((p - kneeSplit) / (1f - kneeSplit)).coerceIn(0f, 1f)
                        lineTo(p2.x + (p3.x - p2.x) * t, p2.y + (p3.y - p2.y) * t)
                    }
                }
                drawPath(path = path, color = tokens.okInk, style = stroke)
            }
            ToolTickState.Error -> {
                val pad = w * 0.24f
                drawLine(tokens.dangerInk, Offset(pad, pad), Offset(w - pad, h - pad), strokeWidth = strokePx, cap = StrokeCap.Round)
                drawLine(tokens.dangerInk, Offset(w - pad, pad), Offset(pad, h - pad), strokeWidth = strokePx, cap = StrokeCap.Round)
            }
            ToolTickState.Aborted -> {
                drawLine(
                    color = tokens.ink3.copy(alpha = 0.60f),
                    start = Offset(w * 0.24f, h * 0.50f),
                    end = Offset(w * 0.76f, h * 0.50f),
                    strokeWidth = strokePx,
                    cap = StrokeCap.Round,
                )
            }
            ToolTickState.Waiting -> {
                drawCircle(
                    color = tokens.accent,
                    radius = w * 0.22f,
                    center = Offset(w * 0.50f, h * 0.50f),
                )
            }
        }
    }
}
