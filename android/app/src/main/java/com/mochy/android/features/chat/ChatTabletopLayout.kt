package com.mochy.android.features.chat

import com.mochy.android.domain.layout.AdaptiveLayoutMetrics
import com.mochy.android.domain.layout.HorizontalClearInsetDp

internal const val TABLETOP_MIN_UPPER_TRANSCRIPT_DP: Float = 140f
internal const val TABLETOP_MIN_LOWER_COMPOSER_DP: Float = 148f
internal const val TABLETOP_TOP_HEADER_CHROME_DP: Float = 58f
private const val ZERO_THICKNESS_FOLD_THRESHOLD_DP: Float = 4f
private const val ZERO_THICKNESS_CREASE_PAD_DP: Float = 6f

/**
 * Resolved split heights when a horizontal fold intersects the chat pane in tabletop posture.
 * Falls back to [isActive] `= false` whenever either half-pane cannot satisfy minimum height
 * after subtracting live IME and navigation-bar overlap.
 */
internal data class ChatTabletopSplitLayout(
    val isActive: Boolean = false,
    val upperTranscriptHeightDp: Float = 0f,
    val creaseClearanceDp: Float = 0f,
    val lowerAvailableAfterImeDp: Float = 0f,
)

/**
 * Computes tabletop chat split dimensions against the chat pane's local window bounds and live
 * top status-bar/header chrome plus bottom system/IME insets. Activates only when both the upper
 * net transcript viewport (`>= 140dp` after subtracting status-bar inset + `58dp` floating header
 * clearance) and the lower composer pane after IME/navigationBars (`>= 148dp`) have sufficient height.
 */
internal fun resolveChatTabletopSplitLayout(
    metrics: AdaptiveLayoutMetrics,
    paneHeightDp: Float,
    paneOriginWindowYDp: Float,
    imeBottomDp: Float,
    navBarBottomDp: Float,
    statusBarTopDp: Float = 0f,
    topHeaderChromeDp: Float = TABLETOP_TOP_HEADER_CHROME_DP,
): ChatTabletopSplitLayout {
    if (!metrics.isTabletopHalfOpened || !paneHeightDp.isFinite() || paneHeightDp <= 0f) {
        return ChatTabletopSplitLayout()
    }
    val foldTopLocalDp = metrics.foldTopInLocalDp(paneOriginWindowYDp) ?: return ChatTabletopSplitLayout()
    val foldBottomLocalDp = metrics.foldBottomInLocalDp(paneOriginWindowYDp) ?: return ChatTabletopSplitLayout()
    if (foldTopLocalDp <= 0f || foldBottomLocalDp >= paneHeightDp || foldBottomLocalDp < foldTopLocalDp) {
        return ChatTabletopSplitLayout()
    }

    val foldThicknessDp = (foldBottomLocalDp - foldTopLocalDp).coerceAtLeast(0f)
    val creasePadDp = if (foldThicknessDp < ZERO_THICKNESS_FOLD_THRESHOLD_DP) {
        ZERO_THICKNESS_CREASE_PAD_DP
    } else {
        0f
    }
    val upperTranscriptHeightDp = (foldTopLocalDp - creasePadDp).coerceAtLeast(0f)
    val lowerStartDp = (foldBottomLocalDp + creasePadDp).coerceAtMost(paneHeightDp)
    val creaseClearanceDp = (lowerStartDp - upperTranscriptHeightDp).coerceAtLeast(0f)
    val lowerTotalHeightDp = (paneHeightDp - lowerStartDp).coerceAtLeast(0f)

    // Account for bottom chrome already outside this pane (e.g., regular workspace shell padding)
    // before subtracting raw window IME / navigation-bar insets.
    val paneBottomInRootDp = (paneOriginWindowYDp - metrics.windowOriginYDp) + paneHeightDp
    val outsideBottomChromeDp = if (metrics.heightDp > 0f) {
        (metrics.heightDp - paneBottomInRootDp).coerceAtLeast(0f)
    } else {
        0f
    }
    val effectiveBottomInsetDp = (maxOf(imeBottomDp, navBarBottomDp) - outsideBottomChromeDp).coerceAtLeast(0f)
    val lowerAvailableAfterImeDp = (lowerTotalHeightDp - effectiveBottomInsetDp).coerceAtLeast(0f)

    val safeStatusBarTopDp = if (statusBarTopDp.isFinite() && statusBarTopDp > 0f) statusBarTopDp else 0f
    val safeHeaderChromeDp = if (topHeaderChromeDp.isFinite() && topHeaderChromeDp > 0f) topHeaderChromeDp else 0f
    val upperNetTranscriptHeightDp = (upperTranscriptHeightDp - safeStatusBarTopDp - safeHeaderChromeDp).coerceAtLeast(0f)

    if (upperNetTranscriptHeightDp < TABLETOP_MIN_UPPER_TRANSCRIPT_DP ||
        lowerAvailableAfterImeDp < TABLETOP_MIN_LOWER_COMPOSER_DP
    ) {
        return ChatTabletopSplitLayout()
    }
    return ChatTabletopSplitLayout(
        isActive = true,
        upperTranscriptHeightDp = upperTranscriptHeightDp,
        creaseClearanceDp = creaseClearanceDp,
        lowerAvailableAfterImeDp = lowerAvailableAfterImeDp,
    )
}

/**
 * Horizontal padding resolved by subtracting outer gutters and hinge clearance first, then
 * clamping usable content width to [AdaptiveLayoutMetrics.chatReadingMaxWidthDp] (`784dp`).
 */
internal data class ReadingColumnInsetsDp(
    val startDp: Float,
    val endDp: Float,
    val contentWidthDp: Float,
)

internal fun resolveReadingColumnHorizontalInsets(
    paneWidthDp: Float,
    hingeClearance: HorizontalClearInsetDp,
    outerGutterDp: Float,
    maxReadingWidthDp: Float,
): ReadingColumnInsetsDp {
    val safeWidth = if (paneWidthDp.isFinite() && paneWidthDp > 0f) paneWidthDp else 0f
    val usableInsideGuttersDp = (
        safeWidth - hingeClearance.startDp - hingeClearance.endDp - outerGutterDp * 2f
    ).coerceAtLeast(0f)
    val contentWidthDp = usableInsideGuttersDp.coerceAtMost(maxReadingWidthDp.coerceAtLeast(0f))
    val extraCenterPadDp = ((usableInsideGuttersDp - contentWidthDp) * 0.5f).coerceAtLeast(0f)
    return ReadingColumnInsetsDp(
        startDp = hingeClearance.startDp + outerGutterDp + extraCenterPadDp,
        endDp = hingeClearance.endDp + outerGutterDp + extraCenterPadDp,
        contentWidthDp = contentWidthDp,
    )
}
