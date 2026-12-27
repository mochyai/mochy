package com.mochy.android.designsystem.components

import androidx.activity.BackEventCompat
import androidx.activity.compose.PredictiveBackHandler
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.calculateTargetValue
import androidx.compose.animation.core.exponentialDecay
import androidx.compose.foundation.gestures.detectVerticalDragGestures
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.input.nestedscroll.NestedScrollConnection
import androidx.compose.ui.input.nestedscroll.NestedScrollSource
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.util.VelocityTracker
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.Velocity
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.tokens.MochyMotion
import kotlin.math.min
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch

/**
 * Holds drag-to-dismiss, settle spring, nested-scroll handoff, and predictive-back progress
 * for [MochySheetScaffold].
 */
@Stable
internal class SheetDragController(
    private val scope: CoroutineScope,
    private val reducedMotion: Boolean,
    private val maxThresholdPx: Float,
    initialSheetHeightPx: Float,
    private val currentVisible: () -> Boolean,
    private val currentOnDismiss: () -> Unit,
) {
    var dragOffsetPx by mutableFloatStateOf(0f)
        private set
    var sheetHeightPx by mutableFloatStateOf(initialSheetHeightPx)
    var backProgress by mutableFloatStateOf(0f)
    var backSwipeRight by mutableStateOf(false)

    private val settleAnim = Animatable(0f)
    private var settleJob: Job? = null
    private var hasSettled = false
    private val flingDecay = exponentialDecay<Float>()

    val scrimDragFactor: Float
        get() = (1f - (dragOffsetPx.coerceAtLeast(0f) / sheetHeightPx.coerceAtLeast(1f)))
            .coerceIn(0f, 1f) * (1f - backProgress * 0.65f)

    fun cancelSettle() {
        settleJob?.cancel()
        settleJob = null
    }

    suspend fun resetForOpen() {
        cancelSettle()
        dragOffsetPx = 0f
        settleAnim.snapTo(0f)
        hasSettled = false
        backProgress = 0f
    }

    fun onPredictiveBackCompleted() {
        backProgress = 0f
        hasSettled = true
        currentOnDismiss()
        resetIfVetoed()
    }

    private fun resetIfVetoed() {
        cancelSettle()
        settleJob = scope.launch {
            withFrameNanos { }
            withFrameNanos { }
            if (currentVisible() && hasSettled) {
                hasSettled = false
                settleAnim.snapTo(dragOffsetPx)
                settleAnim.animateTo(0f, MochyMotion.layoutSpec(reducedMotion)) {
                    dragOffsetPx = value.coerceAtLeast(0f)
                }
                dragOffsetPx = 0f
            }
        }
    }

    fun settleOrDismiss(velocityPxPerSec: Float) {
        if (hasSettled) return
        hasSettled = true
        cancelSettle()
        val velocityPxPerMs = velocityPxPerSec / 1000f
        val current = dragOffsetPx
        val threshold = min(maxThresholdPx, sheetHeightPx * 0.28f)
        val projected = current + velocityPxPerMs * MochyMotion.SWIPE_PROJECTION_MS
        if (current > 0f && projected > threshold) {
            currentOnDismiss()
            resetIfVetoed()
            return
        }
        val startOffset = current
        // Only clamp upward overshoot when returning from a downward pull; upward rubber-band
        // drags (< 0f) spring smoothly back to 0f instead of snapping.
        val clampAtTop = startOffset > 0f && velocityPxPerSec < 0f
        val effectiveVelocity = if (startOffset < 0f && velocityPxPerSec < 0f) {
            velocityPxPerSec * 0.15f
        } else {
            velocityPxPerSec
        }
        settleJob = scope.launch {
            settleAnim.snapTo(startOffset)
            settleAnim.animateTo(
                targetValue = 0f,
                animationSpec = MochyMotion.layoutSpec(reducedMotion),
                initialVelocity = effectiveVelocity,
            ) {
                dragOffsetPx = if (clampAtTop) value.coerceAtLeast(0f) else value
            }
            dragOffsetPx = 0f
            hasSettled = false
        }
    }

    val nestedScrollConnection: NestedScrollConnection = object : NestedScrollConnection {
        override fun onPreScroll(available: Offset, source: NestedScrollSource): Offset {
            if (source != NestedScrollSource.UserInput || dragOffsetPx <= 0f || available.y >= 0f) {
                return Offset.Zero
            }
            cancelSettle()
            hasSettled = false
            val consumedY = available.y.coerceAtLeast(-dragOffsetPx)
            dragOffsetPx = (dragOffsetPx + consumedY).coerceAtLeast(0f)
            return Offset(0f, consumedY)
        }

        override fun onPostScroll(consumed: Offset, available: Offset, source: NestedScrollSource): Offset {
            if (source != NestedScrollSource.UserInput || available.y <= 0f) return Offset.Zero
            cancelSettle()
            hasSettled = false
            dragOffsetPx += available.y
            return Offset(0f, available.y)
        }

        override suspend fun onPreFling(available: Velocity): Velocity {
            val current = dragOffsetPx
            if (current <= 0f) return Velocity.Zero
            if (available.y < 0f) {
                val maxUpwardTravel = -flingDecay.calculateTargetValue(0f, available.y)
                val consumedY = if (maxUpwardTravel <= 0f || maxUpwardTravel <= current) {
                    available.y
                } else {
                    available.y * (current / maxUpwardTravel)
                }
                settleOrDismiss(consumedY)
                return Velocity(0f, consumedY)
            }
            settleOrDismiss(available.y)
            return Velocity(0f, available.y)
        }

        override suspend fun onPostFling(consumed: Velocity, available: Velocity): Velocity {
            if ((dragOffsetPx > 0f || available.y > 0f) && !hasSettled) {
                settleOrDismiss(available.y)
                return Velocity(0f, available.y)
            }
            return Velocity.Zero
        }
    }

    fun verticalDragModifier(): Modifier = Modifier.pointerInput(this) {
        val velocityTracker = VelocityTracker()
        var rawDrag = 0f
        var trackedY = 0f
        var hasFirstSample = false
        detectVerticalDragGestures(
            onDragStart = {
                cancelSettle()
                hasSettled = false
                velocityTracker.resetTracking()
                rawDrag = dragOffsetPx
                trackedY = 0f
                hasFirstSample = false
            },
            onVerticalDrag = { change, dragAmount ->
                change.consume()
                if (!hasFirstSample) {
                    velocityTracker.addPosition(change.previousUptimeMillis, Offset.Zero)
                    hasFirstSample = true
                }
                trackedY += dragAmount
                velocityTracker.addPosition(change.uptimeMillis, Offset(0f, trackedY))
                rawDrag += dragAmount
                dragOffsetPx = if (rawDrag >= 0f) rawDrag else rawDrag * 0.15f
            },
            onDragCancel = {
                hasSettled = false
                settleOrDismiss(0f)
            },
            onDragEnd = {
                settleOrDismiss(velocityTracker.calculateVelocity().y)
            },
        )
    }
}

@Composable
internal fun rememberSheetDragController(
    visible: Boolean,
    reducedMotion: Boolean,
    onDismissRequest: () -> Unit,
): SheetDragController {
    val density = LocalDensity.current
    val scope = rememberCoroutineScope()
    val currentOnDismiss by rememberUpdatedState(onDismissRequest)
    val currentVisible by rememberUpdatedState(visible)
    val maxThresholdPx = with(density) { 120.dp.toPx() }
    val initialHeightPx = with(density) { 320.dp.toPx() }

    val controller = remember(scope, reducedMotion, maxThresholdPx) {
        SheetDragController(
            scope = scope,
            reducedMotion = reducedMotion,
            maxThresholdPx = maxThresholdPx,
            initialSheetHeightPx = initialHeightPx,
            currentVisible = { currentVisible },
            currentOnDismiss = { currentOnDismiss() },
        )
    }

    LaunchedEffect(visible, controller) {
        if (visible) controller.resetForOpen()
    }
    DisposableEffect(controller) {
        onDispose { controller.cancelSettle() }
    }
    return controller
}

@Composable
internal fun SheetPredictiveBackHandler(
    enabled: Boolean,
    onProgressChanged: (progress: Float, swipeRight: Boolean) -> Unit,
    onBackCompleted: () -> Unit,
) {
    val currentOnProgress by rememberUpdatedState(onProgressChanged)
    val currentOnCompleted by rememberUpdatedState(onBackCompleted)

    DisposableEffect(enabled) {
        if (!enabled) currentOnProgress(0f, false)
        onDispose { currentOnProgress(0f, false) }
    }

    PredictiveBackHandler(enabled = enabled) { progressFlow ->
        try {
            progressFlow.collect { event ->
                currentOnProgress(
                    event.progress.coerceIn(0f, 1f),
                    event.swipeEdge == BackEventCompat.EDGE_RIGHT,
                )
            }
            currentOnProgress(0f, false)
            currentOnCompleted()
        } catch (e: CancellationException) {
            currentOnProgress(0f, false)
            throw e
        }
    }
}
