package com.mochy.android.designsystem.tokens

import androidx.compose.animation.core.CubicBezierEasing
import androidx.compose.animation.core.FiniteAnimationSpec
import androidx.compose.animation.core.SpringSpec
import androidx.compose.animation.core.TweenSpec
import androidx.compose.animation.core.snap
import androidx.compose.animation.core.spring
import androidx.compose.animation.core.tween
import kotlin.math.abs
import kotlin.math.cos
import kotlin.math.exp
import kotlin.math.max
import kotlin.math.min
import kotlin.math.sin
import kotlin.math.sqrt

/**
 * Analytical damped-spring descriptor matching `SPRINGS` in `web/src/shared/motion/tokens.ts`.
 * `responseMs` is the undamped oscillation period in milliseconds; `dampingRatio` is `zeta`.
 */
data class MochySpringToken(
    val responseMs: Float,
    val dampingRatio: Float,
    val settleDurationMs: Int,
    val fittedEasing: CubicBezierEasing,
) {
    /** Compose `SpringSpec` stiffness `k/m = omega_n^2` where `omega_n = 2*pi / (responseMs / 1000)`. */
    val stiffness: Float
        get() {
            val omegaRadPerSec = (2.0 * Math.PI) / (responseMs.toDouble() / 1000.0)
            return (omegaRadPerSec * omegaRadPerSec).toFloat()
        }
}

/**
 * Single source of truth for Mochy damped-spring motion, fitted cubic curves, long-press sink
 * choreography, and reduced-motion fallbacks (`web/docs/motion.md`).
 */
object MochyMotion {
    const val LAYOUT_REACH_DP: Float = 80f
    const val SINK_LONG_PRESS_MS: Long = 400L
    const val SINK_MAX_DEPTH_DP: Float = 8f
    const val SINK_SCALE_MIN: Float = 0.96f
    const val LAMP_BREATHE_HALF_CYCLE_MS: Int = 900
    const val LAMP_BREATHE_FULL_CYCLE_MS: Int = 1800
    const val LAMP_GLOW_MIN_ALPHA: Float = 0.25f
    const val LAMP_GLOW_MAX_ALPHA: Float = 1.0f
    const val LAMP_GLOW_REDUCED_ALPHA: Float = 0.60f
    /** Swipe-row & bottom-sheet release projection horizon (`0.99 / (1 - 0.99) == 99ms`). */
    const val SWIPE_PROJECTION_MS: Float = 99f

    val StreamToken: MochySpringToken = MochySpringToken(
        responseMs = 92f,
        dampingRatio = 1.0f,
        settleDurationMs = 136,
        fittedEasing = CubicBezierEasing(0.29f, 0.49f, 0.031f, 1.0f),
    )

    val PopToken: MochySpringToken = MochySpringToken(
        responseMs = 300f,
        dampingRatio = 0.78f,
        settleDurationMs = 397,
        fittedEasing = CubicBezierEasing(0.328f, 0.547f, 0.028f, 1.133f),
    )

    val LayoutToken: MochySpringToken = MochySpringToken(
        responseMs = 260f,
        dampingRatio = 1.0f,
        settleDurationMs = 383,
        fittedEasing = CubicBezierEasing(0.295f, 0.503f, 0.033f, 0.999f),
    )

    val FadeToken: MochySpringToken = MochySpringToken(
        responseMs = 160f,
        dampingRatio = 1.0f,
        settleDurationMs = 236,
        fittedEasing = CubicBezierEasing(0.29f, 0.489f, 0.032f, 0.999f),
    )

    // Canonical Float SpringSpecs
    val stream: SpringSpec<Float> = spring(
        dampingRatio = StreamToken.dampingRatio,
        stiffness = StreamToken.stiffness,
    )
    val pop: SpringSpec<Float> = spring(
        dampingRatio = PopToken.dampingRatio,
        stiffness = PopToken.stiffness,
    )
    val layout: SpringSpec<Float> = spring(
        dampingRatio = LayoutToken.dampingRatio,
        stiffness = LayoutToken.stiffness,
    )
    val fade: SpringSpec<Float> = spring(
        dampingRatio = FadeToken.dampingRatio,
        stiffness = FadeToken.stiffness,
    )

    /** Long-press sink press (`400ms` threshold -> `0.96f` min scale) rides the stiffest `stream` spring. */
    val sinkPress: SpringSpec<Float> = stream

    /** Long-press release rises back to `1.0f` without overshoot on the `layout` spring. */
    val sinkRelease: SpringSpec<Float> = layout

    // Fitted cubic-bezier tween equivalents
    val streamTween: TweenSpec<Float> = tween(
        durationMillis = StreamToken.settleDurationMs,
        easing = StreamToken.fittedEasing,
    )
    val popTween: TweenSpec<Float> = tween(
        durationMillis = PopToken.settleDurationMs,
        easing = PopToken.fittedEasing,
    )
    val layoutTween: TweenSpec<Float> = tween(
        durationMillis = LayoutToken.settleDurationMs,
        easing = LayoutToken.fittedEasing,
    )
    val fadeTween: TweenSpec<Float> = tween(
        durationMillis = FadeToken.settleDurationMs,
        easing = FadeToken.fittedEasing,
    )

    fun <T> streamSpec(
        reducedMotion: Boolean = false,
        visibilityThreshold: T? = null,
    ): FiniteAnimationSpec<T> =
        if (reducedMotion) {
            snap()
        } else {
            spring(
                dampingRatio = StreamToken.dampingRatio,
                stiffness = StreamToken.stiffness,
                visibilityThreshold = visibilityThreshold,
            )
        }

    fun <T> popSpec(
        reducedMotion: Boolean = false,
        visibilityThreshold: T? = null,
    ): FiniteAnimationSpec<T> =
        if (reducedMotion) {
            snap()
        } else {
            spring(
                dampingRatio = PopToken.dampingRatio,
                stiffness = PopToken.stiffness,
                visibilityThreshold = visibilityThreshold,
            )
        }

    fun <T> layoutSpec(
        reducedMotion: Boolean = false,
        visibilityThreshold: T? = null,
    ): FiniteAnimationSpec<T> =
        if (reducedMotion) {
            snap()
        } else {
            spring(
                dampingRatio = LayoutToken.dampingRatio,
                stiffness = LayoutToken.stiffness,
                visibilityThreshold = visibilityThreshold,
            )
        }

    fun <T> fadeSpec(
        reducedMotion: Boolean = false,
        visibilityThreshold: T? = null,
    ): FiniteAnimationSpec<T> =
        if (reducedMotion) {
            snap()
        } else {
            spring(
                dampingRatio = FadeToken.dampingRatio,
                stiffness = FadeToken.stiffness,
                visibilityThreshold = visibilityThreshold,
            )
        }

    /**
     * Stretches the `layout` period by `sqrt(span / 80dp)` for large folds (`> 80.dp`, capped at
     * one viewport height) so peak acceleration never exceeds an `80.dp` fold (`tokens.ts`).
     */
    fun layoutForDistance(
        distanceDp: Float,
        viewportHeightDp: Float = Float.POSITIVE_INFINITY,
        reducedMotion: Boolean = false,
    ): FiniteAnimationSpec<Float> {
        if (reducedMotion) return snap()
        val span = min(abs(distanceDp), max(LAYOUT_REACH_DP, viewportHeightDp))
        val stretch = sqrt(max(1f, span / LAYOUT_REACH_DP))
        val stretchedResponse = LayoutToken.responseMs * stretch
        val omega = (2.0 * Math.PI) / (stretchedResponse.toDouble() / 1000.0)
        return spring(
            dampingRatio = LayoutToken.dampingRatio,
            stiffness = (omega * omega).toFloat(),
        )
    }

    /** Target scale (`>= 0.96f`) when sinking a surface of `longerSideDp` by up to `8.dp` (`sink.ts`). */
    fun sinkScaleForExtentDp(longerSideDp: Float): Float =
        max(SINK_SCALE_MIN, 1f - SINK_MAX_DEPTH_DP / max(longerSideDp, 1f))

    /** Exact analytical spring progress `[0 -> 1]` at `elapsedMs`, matching `web/src/shared/motion/spring.ts`. */
    fun springProgress(
        token: MochySpringToken,
        elapsedMs: Double,
        initialVelocityPerMs: Double = 0.0,
    ): Double {
        if (elapsedMs <= 0.0) return 0.0
        val w = (2.0 * Math.PI) / token.responseMs.toDouble()
        val z = min(token.dampingRatio.toDouble(), 1.0)
        if (z >= 1.0) {
            val b = initialVelocityPerMs - w
            return 1.0 + (-1.0 + b * elapsedMs) * exp(-w * elapsedMs)
        }
        val wd = w * sqrt(1.0 - z * z)
        val b = (initialVelocityPerMs - z * w) / wd
        return 1.0 + exp(-z * w * elapsedMs) * (-cos(wd * elapsedMs) + b * sin(wd * elapsedMs))
    }

    /** Exact single step `(nextPosition, nextVelocityPerMs)` of a critically damped follower (`spring.ts`). */
    fun followCritically(
        responseMs: Double,
        position: Double,
        velocityPerMs: Double,
        target: Double,
        dtMs: Double,
        restThreshold: Double = 0.0,
    ): Pair<Double, Double> {
        val w = (2.0 * Math.PI) / responseMs
        val offset = position - target
        val drift = velocityPerMs + w * offset
        val decay = exp(-w * dtMs)
        val nextOffset = (offset + drift * dtMs) * decay
        if (offset * nextOffset <= 0.0 || abs(nextOffset) < restThreshold) {
            return target to 0.0
        }
        return (target + nextOffset) to ((velocityPerMs - w * drift * dtMs) * decay)
    }
}
