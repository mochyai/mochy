package com.mochy.android.designsystem.components

import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.captionBar
import androidx.compose.foundation.layout.displayCutout
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.statusBars
import androidx.compose.runtime.Composable
import androidx.compose.ui.platform.LocalDensity
import com.mochy.android.domain.layout.AdaptiveLayoutMetrics

enum class TabletopPaneTarget {
    FULL,
    LOWER,
    UPPER,
}

data class TabletopPanePlacement(
    val target: TabletopPaneTarget,
    val containerTopPadDp: Float = 0f,
    val containerBottomPadDp: Float = 0f,
    val maxContentHeightDp: Float? = null,
)

/**
 * Resolves tabletop half-open pane placement AFTER subtracting live `WindowInsets.ime`,
 * `navigationBars`, `statusBars`, `captionBar`, and `displayCutout`. Moves dialogs/sheets to the
 * upper half-pane whenever the IME leaves insufficient height in the lower pane, without clamping
 * to a forced minimum that would straddle the horizontal fold crease.
 */
@Composable
fun rememberTabletopPanePlacement(
    metrics: AdaptiveLayoutMetrics,
    containerHeightDp: Float,
    originWindowYdp: Float,
    minLowerPaneDp: Float,
    panePaddingReserveDp: Float = 16f,
): TabletopPanePlacement {
    val density = LocalDensity.current
    val statusTopDp = with(density) { WindowInsets.statusBars.getTop(density).toDp().value }
    val captionTopDp = with(density) { WindowInsets.captionBar.getTop(density).toDp().value }
    val cutoutTopDp = with(density) { WindowInsets.displayCutout.getTop(density).toDp().value }
    val topSystemInsetDp = maxOf(statusTopDp, captionTopDp, cutoutTopDp)

    val navBottomDp = with(density) { WindowInsets.navigationBars.getBottom(density).toDp().value }
    val imeBottomDp = with(density) { WindowInsets.ime.getBottom(density).toDp().value }
    val cutoutBottomDp = with(density) { WindowInsets.displayCutout.getBottom(density).toDp().value }

    return resolveTabletopPanePlacement(
        isTabletopHalfOpened = metrics.isTabletopHalfOpened,
        containerHeightDp = containerHeightDp,
        foldTopLocalDp = metrics.foldTopInLocalDp(originWindowYdp),
        foldBottomLocalDp = metrics.foldBottomInLocalDp(originWindowYdp),
        topSystemInsetDp = topSystemInsetDp,
        navBottomDp = navBottomDp,
        imeBottomDp = imeBottomDp,
        cutoutBottomDp = cutoutBottomDp,
        minLowerPaneDp = minLowerPaneDp,
        panePaddingReserveDp = panePaddingReserveDp,
    )
}

internal fun resolveTabletopPanePlacement(
    isTabletopHalfOpened: Boolean,
    containerHeightDp: Float,
    foldTopLocalDp: Float?,
    foldBottomLocalDp: Float?,
    topSystemInsetDp: Float,
    navBottomDp: Float,
    imeBottomDp: Float,
    cutoutBottomDp: Float,
    minLowerPaneDp: Float,
    panePaddingReserveDp: Float = 16f,
): TabletopPanePlacement {
    if (!isTabletopHalfOpened || foldTopLocalDp == null || foldBottomLocalDp == null || containerHeightDp <= 0f) {
        return TabletopPanePlacement(TabletopPaneTarget.FULL)
    }
    val bottomOccupiedDp = maxOf(navBottomDp, imeBottomDp, cutoutBottomDp)
    val usableUpperDp = (foldTopLocalDp - topSystemInsetDp - panePaddingReserveDp).coerceAtLeast(0f)
    val usableLowerDp = (containerHeightDp - foldBottomLocalDp - bottomOccupiedDp - panePaddingReserveDp).coerceAtLeast(0f)
    val isImeOpen = imeBottomDp > navBottomDp

    return when {
        usableLowerDp >= minLowerPaneDp && (!isImeOpen || usableLowerDp >= usableUpperDp) -> TabletopPanePlacement(
            target = TabletopPaneTarget.LOWER,
            containerTopPadDp = foldBottomLocalDp,
            containerBottomPadDp = 0f,
            maxContentHeightDp = usableLowerDp,
        )
        usableUpperDp > 0f && (usableUpperDp >= usableLowerDp || usableLowerDp < minLowerPaneDp) -> TabletopPanePlacement(
            target = TabletopPaneTarget.UPPER,
            containerTopPadDp = 0f,
            containerBottomPadDp = maxOf(containerHeightDp - foldTopLocalDp, bottomOccupiedDp),
            maxContentHeightDp = usableUpperDp,
        )
        usableLowerDp > 0f -> TabletopPanePlacement(
            target = TabletopPaneTarget.LOWER,
            containerTopPadDp = foldBottomLocalDp,
            containerBottomPadDp = 0f,
            maxContentHeightDp = usableLowerDp,
        )
        else -> TabletopPanePlacement(TabletopPaneTarget.FULL)
    }
}
