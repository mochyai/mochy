package com.mochy.android.designsystem.components

import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.disabled
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.setProgress
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.materials.glassThumb
import com.mochy.android.designsystem.materials.glassTrack
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyTheme
import kotlin.math.abs
import kotlin.math.roundToInt

/**
 * Pure mathematics helper for [MochySlider] value normalization, discrete step snapping, and
 * optional `±3%` (`0.03f`) magnetic sweet-spot detent snapping (`ModelCompactionSection.vue`).
 */
object MochySliderMath {
    const val DEFAULT_SWEET_SPOT_TOLERANCE: Float = 0.03f

    fun resolveValueFromFraction(
        rawFraction: Float,
        valueRange: ClosedFloatingPointRange<Float>,
        steps: Int = 0,
        sweetSpotValue: Float? = null,
        sweetSpotSnapTolerance: Float = DEFAULT_SWEET_SPOT_TOLERANCE,
    ): Float {
        val minVal = valueRange.start
        val maxVal = valueRange.endInclusive
        val span = maxVal - minVal
        if (span <= 0f) return minVal
        val clampedFraction = rawFraction.coerceIn(0f, 1f)

        if (sweetSpotValue != null && sweetSpotValue in valueRange) {
            val sweetFraction = ((sweetSpotValue - minVal) / span).coerceIn(0f, 1f)
            if (abs(clampedFraction - sweetFraction) <= sweetSpotSnapTolerance) {
                return sweetSpotValue
            }
        }

        if (steps > 0) {
            val divisions = steps + 1
            val snappedStep = (clampedFraction * divisions).roundToInt().coerceIn(0, divisions)
            return minVal + (snappedStep.toFloat() / divisions.toFloat()) * span
        }

        return (minVal + clampedFraction * span).coerceIn(minVal, maxVal)
    }
}

/**
 * Custom recessed groove & frosted glass thumb slider (`28.dp` `glassTrack` + `24.dp` `glassThumb`,
 * zero Material 3 Slider!) supporting discrete step notches and `±3%` magnetic sweet-spot detents.
 */
@Composable
fun MochySlider(
    value: Float,
    onValueChange: (Float) -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    valueRange: ClosedFloatingPointRange<Float> = 0f..1f,
    steps: Int = 0,
    sweetSpotValue: Float? = null,
    sweetSpotSnapTolerance: Float = MochySliderMath.DEFAULT_SWEET_SPOT_TOLERANCE,
    fillColor: Color? = null,
    fillBrush: Brush? = null,
    fillAlpha: Float = 1f,
    onValueChangeFinished: (() -> Unit)? = null,
    onDetentSnapped: (() -> Unit)? = null,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val density = LocalDensity.current
    val span = (valueRange.endInclusive - valueRange.start).coerceAtLeast(1e-6f)
    val targetFraction = ((value - valueRange.start) / span).coerceIn(0f, 1f)

    var trackWidthPx by remember { mutableFloatStateOf(0f) }
    var isDragging by remember { mutableStateOf(false) }

    val currentValue by rememberUpdatedState(value)
    val currentOnValueChange by rememberUpdatedState(onValueChange)
    val currentOnFinished by rememberUpdatedState(onValueChangeFinished)
    val currentOnDetentSnapped by rememberUpdatedState(onDetentSnapped)

    val animatedFraction by animateFloatAsState(
        targetValue = targetFraction,
        animationSpec = if (isDragging) {
            MochyMotion.streamSpec(reducedMotion = true)
        } else {
            MochyMotion.popSpec(reducedMotion = reducedMotion)
        },
        label = "mochy_slider_fraction",
    )

    val thumbPaddingPx = with(density) { 14.dp.toPx() }
    val thumbInsetPx = with(density) { 2.dp.toPx() }

    fun dispatchTouchX(xPx: Float) {
        val usable = (trackWidthPx - thumbPaddingPx * 2f).coerceAtLeast(1f)
        val rawFrac = ((xPx - thumbPaddingPx) / usable).coerceIn(0f, 1f)
        val next = MochySliderMath.resolveValueFromFraction(
            rawFraction = rawFrac,
            valueRange = valueRange,
            steps = steps,
            sweetSpotValue = sweetSpotValue,
            sweetSpotSnapTolerance = sweetSpotSnapTolerance,
        )
        val wasSnapped = sweetSpotValue != null && abs(currentValue - sweetSpotValue) <= 1e-4f
        val nowSnapped = sweetSpotValue != null && abs(next - sweetSpotValue) <= 1e-4f
        val stepChanged = steps > 0 && abs(next - currentValue) > 1e-4f
        if ((!wasSnapped && nowSnapped) || stepChanged) {
            currentOnDetentSnapped?.invoke()
        }
        if (abs(next - currentValue) > 1e-5f) {
            currentOnValueChange(next)
        }
    }

    val resolvedBrush = fillBrush ?: SolidColor(fillColor ?: tokens.accentFill2)

    BoxWithConstraints(
        modifier = modifier
            .fillMaxWidth()
            .height(28.dp)
            .semantics {
                if (!enabled) disabled()
                setProgress { target ->
                    if (!enabled) false
                    else {
                        val clamped = target.coerceIn(valueRange.start, valueRange.endInclusive)
                        currentOnValueChange(clamped)
                        true
                    }
                }
            }
            .graphicsLayer { alpha = if (enabled) 1f else 0.45f }
            .onSizeChanged { trackWidthPx = it.width.toFloat() }
            .let { mod ->
                if (enabled) {
                    mod
                        .pointerInput(valueRange, steps, sweetSpotValue, sweetSpotSnapTolerance) {
                            detectTapGestures { offset ->
                                dispatchTouchX(offset.x)
                                currentOnFinished?.invoke()
                            }
                        }
                        .pointerInput(valueRange, steps, sweetSpotValue, sweetSpotSnapTolerance) {
                            detectHorizontalDragGestures(
                                onDragStart = { start ->
                                    isDragging = true
                                    dispatchTouchX(start.x)
                                },
                                onDragEnd = {
                                    isDragging = false
                                    currentOnFinished?.invoke()
                                },
                                onDragCancel = {
                                    isDragging = false
                                    currentOnFinished?.invoke()
                                },
                                onHorizontalDrag = { change, _ ->
                                    change.consume()
                                    dispatchTouchX(change.position.x)
                                },
                            )
                        }
                } else {
                    mod
                }
            }
            .glassTrack(shape = CircleShape),
        contentAlignment = Alignment.CenterStart,
    ) {
        val usableDp = (maxWidth - 28.dp).coerceAtLeast(0.dp)
        val usablePx = with(density) { usableDp.toPx() }
        val fillWidthDp = 28.dp + usableDp * animatedFraction
        val thumbLeftPx = thumbInsetPx + animatedFraction * usablePx

        if (fillAlpha > 0f && animatedFraction > 0f) {
            Box(
                modifier = Modifier
                    .width(fillWidthDp)
                    .fillMaxHeight()
                    .graphicsLayer { alpha = fillAlpha.coerceIn(0f, 1f) }
                    .clip(CircleShape)
                    .background(brush = resolvedBrush, shape = CircleShape),
            )
        }

        if (steps > 0) {
            val divisions = steps + 1
            for (i in 0..divisions) {
                val notchFrac = i.toFloat() / divisions.toFloat()
                val notchCenterPx = thumbPaddingPx + notchFrac * usablePx
                val halfDotPx = with(density) { 2.dp.toPx() }
                Box(
                    modifier = Modifier
                        .offset { IntOffset(x = (notchCenterPx - halfDotPx).roundToInt(), y = 0) }
                        .size(4.dp)
                        .clip(CircleShape)
                        .background(tokens.ink3.copy(alpha = 0.45f), CircleShape),
                )
            }
        }

        if (sweetSpotValue != null && sweetSpotValue in valueRange) {
            val sweetFrac = ((sweetSpotValue - valueRange.start) / span).coerceIn(0f, 1f)
            val isSnapped = abs(value - sweetSpotValue) <= 1e-4f
            val tickColor by animateColorAsState(
                targetValue = if (isSnapped) tokens.mark else tokens.ink3,
                animationSpec = MochyMotion.fadeSpec(reducedMotion),
                label = "sweet_tick_color",
            )
            val tickScale by animateFloatAsState(
                targetValue = if (isSnapped) 1.35f else 1f,
                animationSpec = MochyMotion.fadeSpec(reducedMotion),
                label = "sweet_tick_scale",
            )
            val tickCenterPx = thumbPaddingPx + sweetFrac * usablePx
            val halfDotPx = with(density) { 2.dp.toPx() }
            Box(
                modifier = Modifier
                    .offset { IntOffset(x = (tickCenterPx - halfDotPx).roundToInt(), y = 0) }
                    .size(4.dp)
                    .graphicsLayer {
                        scaleX = tickScale
                        scaleY = tickScale
                    }
                    .clip(CircleShape)
                    .background(tickColor, CircleShape),
            )
        }

        Box(
            modifier = Modifier
                .offset { IntOffset(x = thumbLeftPx.roundToInt(), y = 0) }
                .size(24.dp)
                .glassThumb(shape = CircleShape, hovered = isDragging),
        )
    }
}
