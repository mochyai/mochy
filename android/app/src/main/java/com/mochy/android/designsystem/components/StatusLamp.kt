package com.mochy.android.designsystem.components

import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyTheme

/**
 * Emissive LED status lamp states ported from `web/src/assets/styles/utilities/lamp.css`.
 * Color is never the sole indicator; callers pair [StatusLamp] with a state label.
 */
enum class StatusLampState {
    /** Connected / healthy (`tokens.lampOk`, static). */
    Ok,

    /** Actively running (`tokens.lampRun` core + `1800ms` breathing `lampRunGlow` halo `0.25..1.0`). */
    Run,

    /** Degraded / attention (`tokens.lampWarn`, static). */
    Warn,

    /** Error / failed (`tokens.lampErr`, static). */
    Danger,

    /** Held waiting on user response (`tokens.accent`, static, no glow). */
    Waiting,

    /** Disconnected / sleeping (`1.5.dp` hollow `tokens.ink3` ring). */
    Offline,
    ;

    companion object {
        val Err: StatusLampState = Danger
        val Off: StatusLampState = Offline
    }
}

/**
 * Status lamp diameter (`Regular = 6.dp`, `Large = 8.dp`).
 */
enum class StatusLampSize(
    val diameter: Dp,
) {
    Regular(diameter = 6.dp),
    Large(diameter = 8.dp),
}

/**
 * Emissive status dot (`6.dp` or `8.dp`). Layout box stays strictly `size.diameter × size.diameter`;
 * `Run` paints its `6.dp` outer glow halo beyond the core without inflating layout bounds.
 */
@Composable
fun StatusLamp(
    state: StatusLampState,
    modifier: Modifier = Modifier,
    size: StatusLampSize = StatusLampSize.Regular,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion

    val glowAlpha = if (state == StatusLampState.Run) {
        if (reducedMotion) {
            MochyMotion.LAMP_GLOW_REDUCED_ALPHA
        } else {
            val infinite = rememberInfiniteTransition(label = "status_lamp_run_glow")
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
                label = "lamp_glow_alpha",
            )
            animated
        }
    } else {
        0f
    }

    Canvas(modifier = modifier.size(size.diameter)) {
        val center = Offset(this.size.width * 0.5f, this.size.height * 0.5f)
        val coreRadius = this.size.minDimension * 0.5f

        if (state == StatusLampState.Offline) {
            val strokePx = 1.5.dp.toPx().coerceAtMost(coreRadius)
            drawCircle(
                color = tokens.ink3,
                radius = (coreRadius - strokePx * 0.5f).coerceAtLeast(0.5f),
                center = center,
                style = Stroke(width = strokePx),
            )
            return@Canvas
        }

        if (state == StatusLampState.Run && glowAlpha > 0f) {
            val glowRadius = coreRadius + 6.dp.toPx()
            val glowColor = tokens.lampRunGlow.copy(alpha = tokens.lampRunGlow.alpha * glowAlpha)
            drawCircle(
                brush = Brush.radialGradient(
                    0.0f to glowColor,
                    0.45f to glowColor.copy(alpha = glowColor.alpha * 0.55f),
                    1.0f to Color.Transparent,
                    center = center,
                    radius = glowRadius,
                ),
                radius = glowRadius,
                center = center,
            )
        }

        val coreColor = when (state) {
            StatusLampState.Ok -> tokens.lampOk
            StatusLampState.Run -> tokens.lampRun
            StatusLampState.Warn -> tokens.lampWarn
            StatusLampState.Danger -> tokens.lampErr
            StatusLampState.Waiting -> tokens.accent
            StatusLampState.Offline -> Color.Transparent
        }
        drawCircle(
            color = coreColor,
            radius = coreRadius,
            center = center,
        )
    }
}
