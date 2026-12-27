package com.mochy.android.shared.navigation

import androidx.activity.BackEventCompat
import androidx.activity.compose.PredictiveBackHandler
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.TransformOrigin
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException

/**
 * Live predictive-back gesture progress snapshot driving follow-finger surface transforms
 * (`ANDROID-NATIVE-R1-04`).
 */
@Immutable
data class PredictiveBackVisualState(
    val progress: Float = 0f,
    val swipeEdge: Int = EDGE_LEFT,
    val isActive: Boolean = false,
) {
    companion object {
        const val EDGE_LEFT: Int = BackEventCompat.EDGE_LEFT
        const val EDGE_RIGHT: Int = BackEventCompat.EDGE_RIGHT
    }
}

/**
 * Wraps `androidx.activity.compose.PredictiveBackHandler` to publish smooth `[0f..1f]` edge-swipe
 * visual progress and reliably reset visual state on cancellation or disablement.
 */
@Composable
fun MochyPredictiveBackHandler(
    enabled: Boolean,
    onBackCompleted: () -> Unit,
    onProgressChanged: (PredictiveBackVisualState) -> Unit = {},
) {
    val currentOnBackCompleted by rememberUpdatedState(onBackCompleted)
    val currentOnProgressChanged by rememberUpdatedState(onProgressChanged)

    DisposableEffect(enabled) {
        if (!enabled) {
            currentOnProgressChanged(PredictiveBackVisualState())
        }
        onDispose {
            currentOnProgressChanged(PredictiveBackVisualState())
        }
    }

    PredictiveBackHandler(enabled = enabled) { progressFlow ->
        try {
            progressFlow.collect { backEvent ->
                val clamped = backEvent.progress.coerceIn(0f, 1f)
                val edge = if (backEvent.swipeEdge == BackEventCompat.EDGE_RIGHT) {
                    PredictiveBackVisualState.EDGE_RIGHT
                } else {
                    PredictiveBackVisualState.EDGE_LEFT
                }
                currentOnProgressChanged(
                    PredictiveBackVisualState(
                        progress = clamped,
                        swipeEdge = edge,
                        isActive = true,
                    ),
                )
            }
            currentOnProgressChanged(PredictiveBackVisualState())
            currentOnBackCompleted()
        } catch (e: CancellationException) {
            currentOnProgressChanged(PredictiveBackVisualState())
            throw e
        }
    }
}

private const val MIN_PREDICTIVE_SCALE: Float = 0.92f
private val MAX_PREDICTIVE_SHIFT_DP = 24.dp

/**
 * Applies the Mochy predictive-back follow-finger surface transform: scales linearly from
 * `1.0f -> 0.92f` and shifts horizontally up to `24.dp` away from the active swipe edge.
 */
fun Modifier.mochyPredictiveBackTransform(
    state: PredictiveBackVisualState,
    reducedMotion: Boolean = false,
): Modifier {
    if (!state.isActive || reducedMotion) return this
    val progress = state.progress.coerceIn(0f, 1f)
    if (progress <= 0f) return this

    return graphicsLayer {
        val scale = 1f - (1f - MIN_PREDICTIVE_SCALE) * progress
        val direction = if (state.swipeEdge == PredictiveBackVisualState.EDGE_RIGHT) -1f else 1f
        scaleX = scale
        scaleY = scale
        translationX = direction * MAX_PREDICTIVE_SHIFT_DP.toPx() * progress
        transformOrigin = TransformOrigin.Center
    }
}
