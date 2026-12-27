package com.mochy.android.shared.navigation

import android.app.Activity
import android.content.Context
import android.content.ContextWrapper
import android.os.CancellationSignal
import android.view.View
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.focusProperties
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.input.nestedscroll.NestedScrollConnection
import androidx.compose.ui.input.nestedscroll.NestedScrollSource
import androidx.compose.ui.input.nestedscroll.nestedScroll
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.unit.Velocity
import androidx.compose.ui.unit.dp
import androidx.core.graphics.Insets
import androidx.core.view.ViewCompat
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsAnimationControlListenerCompat
import androidx.core.view.WindowInsetsAnimationControllerCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import kotlin.math.roundToInt

private val DISMISS_DRAG_THRESHOLD_DP = 36.dp
private val DISMISS_FLING_VELOCITY_DP_PER_SEC = 420.dp

/**
 * Keeps the active text field focused and the soft keyboard open when pressing the target control
 * (such as the composer Send button) so users can send consecutive messages seamlessly
 * (`ANDROID-NATIVE-R2-06`).
 */
fun Modifier.keepFocusOnPress(): Modifier = focusProperties {
    canFocus = false
}

/**
 * Connects a scrollable container (chat transcript or conversation sidebar) to interactive
 * downward-drag IME dismissal (`ANDROID-NATIVE-R2-06`).
 *
 * Uses `WindowInsetsControllerCompat.controlWindowInsetsAnimation` so dragging downward smoothly
 * pushes the soft keyboard off-screen frame-by-frame, with a reliable `SoftwareKeyboardController`
 * fallback when the IME does not grant interactive animation control.
 */
@Composable
fun Modifier.interactiveImeDismissOnScroll(
    enabled: Boolean = true,
): Modifier {
    if (!enabled) return this

    val view = LocalView.current
    val density = LocalDensity.current
    val keyboardController = LocalSoftwareKeyboardController.current
    val dismissThresholdPx = with(density) { DISMISS_DRAG_THRESHOLD_DP.toPx() }
    val dismissVelocityPxPerSec = with(density) { DISMISS_FLING_VELOCITY_DP_PER_SEC.toPx() }

    val driver = remember(view, dismissThresholdPx, dismissVelocityPxPerSec, keyboardController) {
        InteractiveImeDismissDriver(
            view = view,
            dismissThresholdPx = dismissThresholdPx,
            dismissVelocityPxPerSec = dismissVelocityPxPerSec,
            onFallbackHide = { keyboardController?.hide() },
        )
    }

    DisposableEffect(driver) {
        onDispose { driver.reset(finishShown = true) }
    }

    return nestedScroll(driver)
}

private class InteractiveImeDismissDriver(
    private val view: View,
    private val dismissThresholdPx: Float,
    private val dismissVelocityPxPerSec: Float,
    private val onFallbackHide: () -> Unit,
) : NestedScrollConnection {
    private var animationController: WindowInsetsAnimationControllerCompat? = null
    private var pendingCancelSignal: CancellationSignal? = null
    private var requestInFlight: Boolean = false
    private var accumulatedDownwardDragPx: Float = 0f

    override fun onPreScroll(available: Offset, source: NestedScrollSource): Offset {
        if (source != NestedScrollSource.UserInput) return Offset.Zero
        val dy = available.y
        if (dy == 0f) return Offset.Zero

        val controller = animationController
        if (controller != null && controller.isReady) {
            return applyInsetDelta(controller, dy)
        }

        if (dy > 0f && isImeVisible()) {
            accumulatedDownwardDragPx += dy
            if (!requestInFlight && accumulatedDownwardDragPx >= dismissThresholdPx * 0.35f) {
                requestInteractiveControl()
            }
        } else if (dy < 0f) {
            accumulatedDownwardDragPx = (accumulatedDownwardDragPx + dy).coerceAtLeast(0f)
        }
        return Offset.Zero
    }

    override suspend fun onPreFling(available: Velocity): Velocity {
        val controller = animationController
        if (controller != null && controller.isReady) {
            val hiddenBottom = controller.hiddenStateInsets.bottom
            val shownBottom = controller.shownStateInsets.bottom
            val currentBottom = controller.currentInsets.bottom
            val span = (shownBottom - hiddenBottom).coerceAtLeast(1)
            val remainingFraction = (currentBottom - hiddenBottom).toFloat() / span.toFloat()
            val shouldHide = available.y >= dismissVelocityPxPerSec || remainingFraction < 0.55f
            controller.finish(!shouldHide)
            clearControllerState()
            return Velocity.Zero
        }

        if (isImeVisible() &&
            (accumulatedDownwardDragPx >= dismissThresholdPx || available.y >= dismissVelocityPxPerSec)
        ) {
            cancelPendingRequest()
            onFallbackHide()
        }
        accumulatedDownwardDragPx = 0f
        return Velocity.Zero
    }

    fun reset(finishShown: Boolean) {
        cancelPendingRequest()
        val controller = animationController
        if (controller != null && controller.isReady) {
            controller.finish(finishShown)
        }
        clearControllerState()
    }

    private fun isImeVisible(): Boolean =
        ViewCompat.getRootWindowInsets(view)?.isVisible(WindowInsetsCompat.Type.ime()) == true

    private fun requestInteractiveControl() {
        val insetsController = resolveWindowInsetsController(view) ?: return
        val signal = CancellationSignal()
        pendingCancelSignal = signal
        requestInFlight = true

        insetsController.controlWindowInsetsAnimation(
            WindowInsetsCompat.Type.ime(),
            -1L,
            null,
            signal,
            object : WindowInsetsAnimationControlListenerCompat {
                override fun onReady(
                    controller: WindowInsetsAnimationControllerCompat,
                    types: Int,
                ) {
                    requestInFlight = false
                    pendingCancelSignal = null
                    animationController = controller
                    if (accumulatedDownwardDragPx > 0f) {
                        applyInsetDelta(controller, accumulatedDownwardDragPx)
                    }
                }

                override fun onFinished(controller: WindowInsetsAnimationControllerCompat) {
                    clearControllerState()
                }

                override fun onCancelled(controller: WindowInsetsAnimationControllerCompat?) {
                    clearControllerState()
                }
            },
        )
    }

    private fun applyInsetDelta(
        controller: WindowInsetsAnimationControllerCompat,
        deltaY: Float,
    ): Offset {
        val hiddenBottom = controller.hiddenStateInsets.bottom
        val shownBottom = controller.shownStateInsets.bottom
        if (shownBottom <= hiddenBottom) return Offset.Zero

        val currentBottom = controller.currentInsets.bottom
        val targetBottom = (currentBottom - deltaY.roundToInt())
            .coerceIn(hiddenBottom, shownBottom)
        if (targetBottom == currentBottom) return Offset.Zero

        val fraction = (targetBottom - hiddenBottom).toFloat() /
            (shownBottom - hiddenBottom).toFloat()
        controller.setInsetsAndAlpha(
            Insets.of(0, 0, 0, targetBottom),
            1f,
            fraction.coerceIn(0f, 1f),
        )
        val consumedY = (currentBottom - targetBottom).toFloat()
        return Offset(x = 0f, y = consumedY)
    }

    private fun cancelPendingRequest() {
        pendingCancelSignal?.cancel()
        pendingCancelSignal = null
        requestInFlight = false
    }

    private fun clearControllerState() {
        animationController = null
        pendingCancelSignal = null
        requestInFlight = false
        accumulatedDownwardDragPx = 0f
    }
}

private fun resolveWindowInsetsController(view: View): WindowInsetsControllerCompat? {
    val activity = view.context.findHostActivity() ?: return null
    val window = activity.window ?: return null
    return WindowCompat.getInsetsController(window, view)
}

private tailrec fun Context.findHostActivity(): Activity? = when (this) {
    is Activity -> this
    is ContextWrapper -> baseContext?.findHostActivity()
    else -> null
}
