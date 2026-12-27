package com.mochy.android.shared.navigation

import android.app.Activity
import android.content.Context
import android.content.ContextWrapper
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.displayCutout
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.union
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInWindow
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalInspectionMode
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.unit.LayoutDirection
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.window.layout.FoldingFeature
import androidx.window.layout.WindowInfoTracker
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.domain.layout.AdaptiveFoldFeature
import com.mochy.android.domain.layout.AdaptiveLayoutCalculator
import com.mochy.android.domain.layout.AdaptiveLayoutInput
import com.mochy.android.domain.layout.AdaptiveLayoutMetrics
import com.mochy.android.domain.layout.AdaptiveRect
import com.mochy.android.domain.layout.HingeOrientation
import com.mochy.android.domain.layout.HingeState
import kotlinx.coroutines.flow.emptyFlow

/**
 * Observes container bounds, horizontal display cutouts, layout direction, and Jetpack
 * WindowManager [FoldingFeature] geometry in a single pass, resolving [AdaptiveLayoutMetrics]
 * once and providing [LocalMochyAdaptiveMetrics] to [content].
 */
@Composable
fun ObserveMochyAdaptiveLayout(
    modifier: Modifier = Modifier,
    content: @Composable (AdaptiveLayoutMetrics) -> Unit,
) {
    val isInspectionMode = LocalInspectionMode.current
    val context = LocalContext.current
    val activity = remember(context, isInspectionMode) {
        if (isInspectionMode) null else context.findActivity()
    }
    val layoutInfoFlow = remember(activity) {
        if (activity != null) {
            WindowInfoTracker.getOrCreate(activity).windowLayoutInfo(activity)
        } else {
            emptyFlow()
        }
    }
    val layoutInfo by layoutInfoFlow.collectAsStateWithLifecycle(initialValue = null)

    val density = LocalDensity.current
    val layoutDirection = LocalLayoutDirection.current
    val isRtl = layoutDirection == LayoutDirection.Rtl
    val horizontalSafeInsets = WindowInsets.displayCutout.union(WindowInsets.navigationBars)
    val leftCutoutDp = with(density) { horizontalSafeInsets.getLeft(this, layoutDirection).toDp().value }
    val rightCutoutDp = with(density) { horizontalSafeInsets.getRight(this, layoutDirection).toDp().value }
    val leadingCutoutDp = if (isRtl) rightCutoutDp else leftCutoutDp
    val trailingCutoutDp = if (isRtl) leftCutoutDp else rightCutoutDp
    var rootWindowOffset by remember { mutableStateOf(Offset.Zero) }

    val folds = remember(layoutInfo, rootWindowOffset, density) {
        val displayFeatures = layoutInfo?.displayFeatures ?: return@remember emptyList()
        with(density) {
            displayFeatures
                .filterIsInstance<FoldingFeature>()
                .map { feature ->
                    val boundsPx = feature.bounds
                    AdaptiveFoldFeature(
                        bounds = AdaptiveRect(
                            left = (boundsPx.left - rootWindowOffset.x).toDp().value,
                            top = (boundsPx.top - rootWindowOffset.y).toDp().value,
                            right = (boundsPx.right - rootWindowOffset.x).toDp().value,
                            bottom = (boundsPx.bottom - rootWindowOffset.y).toDp().value,
                        ),
                        orientation = when (feature.orientation) {
                            FoldingFeature.Orientation.HORIZONTAL -> HingeOrientation.HORIZONTAL
                            else -> HingeOrientation.VERTICAL
                        },
                        state = when (feature.state) {
                            FoldingFeature.State.HALF_OPENED -> HingeState.HALF_OPENED
                            else -> HingeState.FLAT
                        },
                        isSeparating = feature.isSeparating,
                        isOccluding = feature.occlusionType == FoldingFeature.OcclusionType.FULL,
                    )
                }
        }
    }

    BoxWithConstraints(
        modifier = modifier.onGloballyPositioned { coordinates ->
            val next = coordinates.positionInWindow()
            if (next != rootWindowOffset) rootWindowOffset = next
        },
    ) {
        val widthDp = maxWidth.value
        val heightDp = maxHeight.value
        val windowOriginXDp = with(density) { rootWindowOffset.x.toDp().value }
        val windowOriginYDp = with(density) { rootWindowOffset.y.toDp().value }
        val metrics = remember(
            widthDp,
            heightDp,
            folds,
            windowOriginXDp,
            windowOriginYDp,
            leadingCutoutDp,
            trailingCutoutDp,
            isRtl,
        ) {
            AdaptiveLayoutCalculator.resolve(
                AdaptiveLayoutInput(
                    widthDp = widthDp,
                    heightDp = heightDp,
                    folds = folds,
                    windowOriginXDp = windowOriginXDp,
                    windowOriginYDp = windowOriginYDp,
                    horizontalSafeInsetDp = leadingCutoutDp + trailingCutoutDp,
                    leadingSafeInsetDp = leadingCutoutDp,
                    trailingSafeInsetDp = trailingCutoutDp,
                    isRtl = isRtl,
                ),
            )
        }
        CompositionLocalProvider(LocalMochyAdaptiveMetrics provides metrics) {
            content(metrics)
        }
    }
}

private fun Context.findActivity(): Activity? {
    var current: Context? = this
    while (current is ContextWrapper) {
        if (current is Activity) return current
        val next = current.baseContext
        if (next === current) return null
        current = next
    }
    return null
}
