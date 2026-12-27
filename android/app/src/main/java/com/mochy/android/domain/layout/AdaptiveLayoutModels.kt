package com.mochy.android.domain.layout

import kotlin.math.floor

/**
 * Viewport size classes shared with iOS so phone, cover, foldable, tablet, and desktop windows
 * select the same shell topology without platform-specific forks.
 */
enum class AdaptiveViewportTier { COMPACT, REGULAR_MEDIUM, REGULAR_EXPANDED }

enum class HingeOrientation { VERTICAL, HORIZONTAL }

enum class HingeState { FLAT, HALF_OPENED }

data class AdaptiveRect(
    val left: Float,
    val top: Float,
    val right: Float,
    val bottom: Float,
) {
    val width: Float
        get() = (right - left).coerceAtLeast(0f)

    val height: Float
        get() = (bottom - top).coerceAtLeast(0f)

    val centerX: Float
        get() = (left + right) * 0.5f

    val centerY: Float
        get() = (top + bottom) * 0.5f

    internal val isFinite: Boolean
        get() = left.isFinite() && top.isFinite() && right.isFinite() && bottom.isFinite()
}

data class AdaptiveFoldFeature(
    val bounds: AdaptiveRect,
    val orientation: HingeOrientation,
    val state: HingeState,
    val isSeparating: Boolean,
    val isOccluding: Boolean,
)

/**
 * Leading/trailing dp insets required to steer a content pane clear of a physical vertical
 * occluding hinge when master-column hinge snapping is inactive or the sidebar is collapsed.
 */
data class HorizontalClearInsetDp(
    val startDp: Float = 0f,
    val endDp: Float = 0f,
)

/**
 * Physical horizontal span `[leftDp, rightDp]` of a pane inside the root adaptive container's
 * dp coordinate space (`[0, widthDp]`).
 */
data class HorizontalSpanDp(
    val leftDp: Float,
    val rightDp: Float,
) {
    val widthDp: Float
        get() = (rightDp - leftDp).coerceAtLeast(0f)
}

data class OverlayMasterPlacementDp(
    val startOffsetDp: Float,
    val widthDp: Float,
)

data class AdaptiveLayoutInput(
    val widthDp: Float,
    val heightDp: Float,
    val folds: List<AdaptiveFoldFeature> = emptyList(),
    val windowOriginXDp: Float = 0f,
    val windowOriginYDp: Float = 0f,
    val horizontalSafeInsetDp: Float = 0f,
    val leadingSafeInsetDp: Float? = null,
    val trailingSafeInsetDp: Float? = null,
    val isRtl: Boolean = false,
)

/**
 * Pure layout geometry resolved from window dimensions, horizontal safe cutouts, layout direction,
 * and normalized fold features. Has zero Android or Compose dependencies so it runs directly on JVM.
 */
data class AdaptiveLayoutMetrics(
    val widthDp: Float,
    val heightDp: Float,
    val tier: AdaptiveViewportTier,
    val isRegularShell: Boolean,
    val isUltraNarrowCompact: Boolean,
    val isShortLandscapeCompact: Boolean,
    val isTabletopHalfOpened: Boolean,
    val tabletopSplitTopDp: Float?,
    val tabletopSplitBottomDp: Float?,
    val isBookHalfOpened: Boolean,
    val shellEdgeDp: Float,
    val shellSeamDp: Float,
    val masterColumnWidthDp: Float,
    val hingeExtraSeamDp: Float,
    val prefersOverlayMasterWhenExpanded: Boolean,
    val chatReadingMaxWidthDp: Float,
    val nearBottomScrollThresholdDp: Float,
    val verticalOcclusionRectsDp: List<AdaptiveRect> = emptyList(),
    val verticalSeparatingRectsDp: List<AdaptiveRect> = emptyList(),
    val horizontalSeparatingRectsDp: List<AdaptiveRect> = emptyList(),
    val windowOriginXDp: Float = 0f,
    val windowOriginYDp: Float = 0f,
    val horizontalSafeInsetDp: Float = 0f,
    val leadingSafeInsetDp: Float = 0f,
    val trailingSafeInsetDp: Float = 0f,
    val isMasterHingeSnapped: Boolean = false,
    val isRtl: Boolean = false,
) {
    val effectiveWidthDp: Float
        get() = (widthDp - horizontalSafeInsetDp).coerceAtLeast(0f)

    val verticalOcclusionBoundsDp: AdaptiveRect?
        get() = verticalOcclusionRectsDp.maxByOrNull { it.width }

    val separatingBoundsDp: List<AdaptiveRect>
        get() = (verticalOcclusionRectsDp + verticalSeparatingRectsDp + horizontalSeparatingRectsDp)
            .sortedWith(compareBy({ it.left }, { it.top }, { it.right }, { it.bottom }))

    val hasVerticalOcclusion: Boolean
        get() = verticalOcclusionRectsDp.isNotEmpty()

    /**
     * Converts the container-local horizontal fold top into a child composable's local dp space,
     * avoiding double subtraction of the root observer's window offset.
     */
    fun foldTopInLocalDp(localOriginWindowYDp: Float): Float? =
        tabletopSplitTopDp?.let { (it - (localOriginWindowYDp - windowOriginYDp)).coerceAtLeast(0f) }

    /**
     * Converts the container-local horizontal fold bottom into a child composable's local dp space,
     * avoiding double subtraction of the root observer's window offset.
     */
    fun foldBottomInLocalDp(localOriginWindowYDp: Float): Float? =
        tabletopSplitBottomDp?.let {
            ((heightDp - it) - (localOriginWindowYDp - windowOriginYDp)).coerceAtLeast(0f)
        }

    /**
     * Computes physical `[leftDp, rightDp]` bounds of the Regular detail pane inside the root
     * adaptive container (`[0, widthDp]`), accounting for layout direction, horizontal safe cutouts,
     * and optional docked side-by-side master column.
     */
    fun detailPanePhysicalBoundsDp(masterDocked: Boolean): HorizontalSpanDp {
        if (!isRegularShell) {
            val left = if (isRtl) trailingSafeInsetDp else leadingSafeInsetDp
            val right = (widthDp - if (isRtl) leadingSafeInsetDp else trailingSafeInsetDp).coerceAtLeast(left)
            return HorizontalSpanDp(leftDp = left, rightDp = right)
        }
        val masterContribution = if (masterDocked) {
            masterColumnWidthDp + shellSeamDp + hingeExtraSeamDp
        } else {
            0f
        }
        val leadingChrome = leadingSafeInsetDp + shellEdgeDp + masterContribution
        val trailingEdge = trailingSafeInsetDp + shellEdgeDp
        return if (!isRtl) {
            val left = leadingChrome.coerceIn(0f, widthDp)
            val right = (widthDp - trailingEdge).coerceAtLeast(left)
            HorizontalSpanDp(leftDp = left, rightDp = right)
        } else {
            val left = trailingEdge.coerceIn(0f, widthDp)
            val right = (widthDp - leadingChrome).coerceAtLeast(left)
            HorizontalSpanDp(leftDp = left, rightDp = right)
        }
    }

    /**
     * Computes logical start/end avoidance insets for the Regular detail pane from its physical
     * window coordinates (single-hinge snapped detail naturally starts past hinge 1 and yields
     * zero insets, while any second hinge intersecting the detail span is still avoided).
     */
    fun detailPaneAvoidanceInsets(masterDocked: Boolean): HorizontalClearInsetDp {
        val span = detailPanePhysicalBoundsDp(masterDocked = masterDocked)
        return resolveVerticalHingeAvoidanceInsets(
            containerLeftInWindowDp = span.leftDp,
            containerRightInWindowDp = span.rightDp,
            isRtl = isRtl,
            includeSeparating = true,
        )
    }

    /**
     * Widest contiguous unobstructed horizontal sub-span inside physical `[containerLeftInWindowDp,
     * containerRightInWindowDp]` after subtracting ALL intersecting vertical occluding and
     * positive-width separating bands (exact ties prefer the right/trailing span). Returns `null`
     * when no vertical obstacle band intersects the span.
     */
    internal fun widestUnobstructedHorizontalSpanDp(
        containerLeftInWindowDp: Float,
        containerRightInWindowDp: Float,
        includeSeparating: Boolean = true,
    ): HorizontalSpanDp? {
        if (!containerLeftInWindowDp.isFinite() || !containerRightInWindowDp.isFinite()) return null
        val paneLeft = minOf(containerLeftInWindowDp, containerRightInWindowDp)
        val paneRight = maxOf(containerLeftInWindowDp, containerRightInWindowDp)
        if (paneRight <= paneLeft) return null
        val bands = buildList {
            for (rect in verticalOcclusionRectsDp) {
                if (rect.width > 0f && rect.right > paneLeft && rect.left < paneRight) {
                    add(rect.left.coerceIn(paneLeft, paneRight) to rect.right.coerceIn(paneLeft, paneRight))
                }
            }
            if (includeSeparating) {
                for (rect in verticalSeparatingRectsDp) {
                    if (rect.width > 0f && rect.right > paneLeft && rect.left < paneRight) {
                        add(rect.left.coerceIn(paneLeft, paneRight) to rect.right.coerceIn(paneLeft, paneRight))
                    }
                }
            }
        }.filter { (l, r) -> r > l }.sortedWith(compareBy({ it.first }, { it.second }))
        if (bands.isEmpty()) return null
        val merged = ArrayList<Pair<Float, Float>>(bands.size)
        for ((l, r) in bands) {
            val last = merged.lastOrNull()
            if (last == null || l > last.second) merged.add(l to r)
            else if (r > last.second) merged[merged.lastIndex] = last.first to r
        }
        var best: HorizontalSpanDp? = null
        var cursor = paneLeft
        fun consider(left: Float, right: Float) {
            if (right <= left) return
            val candidate = HorizontalSpanDp(left, right)
            if (best == null || candidate.widthDp >= best!!.widthDp) best = candidate
        }
        for ((bandLeft, bandRight) in merged) {
            consider(cursor, bandLeft)
            if (bandRight > cursor) cursor = bandRight
        }
        consider(cursor, paneRight)
        return best ?: HorizontalSpanDp(paneLeft, paneLeft)
    }

    /** Final uninterrupted detail plate width in dp derived from the widest unobstructed sub-span. */
    fun postHingeDetailWidthDp(masterDocked: Boolean): Float {
        val span = detailPanePhysicalBoundsDp(masterDocked = masterDocked)
        return widestUnobstructedHorizontalSpanDp(span.leftDp, span.rightDp, includeSeparating = true)?.widthDp
            ?: span.widthDp
    }

    /**
     * Unified physical `(leftPadDp, rightPadDp)` vertical hinge avoidance solver subtracting ALL
     * intersecting vertical occluding and positive-width separating bands and steering content
     * into the widest contiguous unobstructed sub-span, adding [basePadDp] to both edges.
     */
    fun resolveVerticalHingeAvoidancePadding(
        containerLeftInWindowDp: Float,
        containerRightInWindowDp: Float,
        includeSeparating: Boolean = true,
        basePadDp: Float = 0f,
    ): Pair<Float, Float> {
        val safeBasePad = if (basePadDp.isFinite() && basePadDp > 0f) basePadDp else 0f
        if (!containerLeftInWindowDp.isFinite() || !containerRightInWindowDp.isFinite()) return safeBasePad to safeBasePad
        val paneLeft = minOf(containerLeftInWindowDp, containerRightInWindowDp)
        val paneRight = maxOf(containerLeftInWindowDp, containerRightInWindowDp)
        if (paneRight <= paneLeft) return safeBasePad to safeBasePad
        val chosen = widestUnobstructedHorizontalSpanDp(paneLeft, paneRight, includeSeparating = includeSeparating)
            ?: return safeBasePad to safeBasePad
        if (chosen.widthDp <= 0f) return safeBasePad to safeBasePad
        return ((chosen.leftDp - paneLeft).coerceAtLeast(0f) + safeBasePad) to
            ((paneRight - chosen.rightDp).coerceAtLeast(0f) + safeBasePad)
    }

    /**
     * Unified logical start/end avoidance insets inside physical window coordinates
     * `[containerLeftInWindowDp, containerRightInWindowDp]` (left-to-right dp in `[0, widthDp]`)
     * to keep content on the larger uninterrupted side of a vertical occluding or positive-width
     * separating hinge. Converts physical left/right offsets into logical start/end via [isRtl].
     */
    fun resolveVerticalHingeAvoidanceInsets(
        containerLeftInWindowDp: Float,
        containerRightInWindowDp: Float,
        isRtl: Boolean = this.isRtl,
        includeSeparating: Boolean = true,
        basePadDp: Float = 0f,
    ): HorizontalClearInsetDp {
        val (physicalLeftInset, physicalRightInset) = resolveVerticalHingeAvoidancePadding(
            containerLeftInWindowDp = containerLeftInWindowDp,
            containerRightInWindowDp = containerRightInWindowDp,
            includeSeparating = includeSeparating,
            basePadDp = basePadDp,
        )
        return if (!isRtl) {
            HorizontalClearInsetDp(startDp = physicalLeftInset, endDp = physicalRightInset)
        } else {
            HorizontalClearInsetDp(startDp = physicalRightInset, endDp = physicalLeftInset)
        }
    }

    /**
     * Computes logical start offset and clamped width for the overlay master drawer inside
     * [containerSpan], shifting past start-edge vertical occluding or positive-width separating
     * hinges and clamping to the unobstructed clear span (RTL-aware).
     */
    fun overlayMasterPlacementDp(
        containerSpan: HorizontalSpanDp? = null,
        isRtl: Boolean = this.isRtl,
        basePadDp: Float = 0f,
    ): OverlayMasterPlacementDp {
        val span = containerSpan ?: detailPanePhysicalBoundsDp(masterDocked = false)
        val spanLeft = minOf(span.leftDp, span.rightDp)
        val spanRight = maxOf(span.leftDp, span.rightDp)
        if (!spanLeft.isFinite() || !spanRight.isFinite() || spanRight <= spanLeft) return OverlayMasterPlacementDp(0f, 0f)
        val pad = if (basePadDp.isFinite() && basePadDp > 0f) basePadDp else 0f
        val bands = buildList {
            verticalOcclusionRectsDp.filterTo(this) { it.width > 0f }
            verticalSeparatingRectsDp.filterTo(this) { it.width > 0f }
        }
        return if (!isRtl) {
            var clearLeft = spanLeft
            for (b in bands.sortedBy { it.left }) {
                if (b.left <= clearLeft && b.right > clearLeft) clearLeft = maxOf(clearLeft, minOf(spanRight, b.right + pad))
            }
            var maxAllowed = (spanRight - clearLeft).coerceAtLeast(0f)
            for (b in bands) {
                if (b.left > clearLeft && b.left < spanRight) maxAllowed = minOf(maxAllowed, (b.left - clearLeft - pad).coerceAtLeast(0f))
            }
            OverlayMasterPlacementDp((clearLeft - spanLeft).coerceAtLeast(0f), masterColumnWidthDp.coerceAtMost(maxAllowed).coerceAtLeast(0f))
        } else {
            var clearRight = spanRight
            for (b in bands.sortedByDescending { it.right }) {
                if (b.right >= clearRight && b.left < clearRight) clearRight = minOf(clearRight, maxOf(spanLeft, b.left - pad))
            }
            var maxAllowed = (clearRight - spanLeft).coerceAtLeast(0f)
            for (b in bands) {
                if (b.right < clearRight && b.right > spanLeft) maxAllowed = minOf(maxAllowed, (clearRight - b.right - pad).coerceAtLeast(0f))
            }
            OverlayMasterPlacementDp((spanRight - clearRight).coerceAtLeast(0f), masterColumnWidthDp.coerceAtMost(maxAllowed).coerceAtLeast(0f))
        }
    }

    fun overlayMasterWidthDp(
        containerSpan: HorizontalSpanDp? = null,
        isRtl: Boolean = this.isRtl,
    ): Float = overlayMasterPlacementDp(containerSpan = containerSpan, isRtl = isRtl).widthDp

    /**
     * Docked side-by-side inspector requires [AdaptiveViewportTier.REGULAR_EXPANDED] AND at least
     * `760dp` of post-hinge detail plate width after subtracting safe cutouts, chrome, and hinge avoidance.
     */
    fun supportsDockedInspector(masterVisible: Boolean): Boolean {
        if (tier != AdaptiveViewportTier.REGULAR_EXPANDED) return false
        return supportsDockedInspector(postHingeDetailWidthDp(masterDocked = masterVisible))
    }

    /**
     * Docked inspector eligibility check against a measured detail plate width in dp.
     */
    fun supportsDockedInspector(detailPlateWidthDp: Float): Boolean =
        tier == AdaptiveViewportTier.REGULAR_EXPANDED &&
            detailPlateWidthDp.isFinite() &&
            detailPlateWidthDp >= MIN_DETAIL_WIDTH_FOR_DOCKED_INSPECTOR_DP

    fun dockedInspectorWidthDp(detailPlateWidthDp: Float): Float {
        val safeWidth = if (detailPlateWidthDp.isFinite() && detailPlateWidthDp > 0f) {
            detailPlateWidthDp
        } else {
            0f
        }
        return floor(safeWidth * DOCKED_INSPECTOR_RATIO)
            .coerceIn(MIN_DOCKED_INSPECTOR_WIDTH_DP, MAX_DOCKED_INSPECTOR_WIDTH_DP)
    }

    companion object {
        private const val MIN_DETAIL_WIDTH_FOR_DOCKED_INSPECTOR_DP = 760f
        private const val DOCKED_INSPECTOR_RATIO = 0.42f
        private const val MIN_DOCKED_INSPECTOR_WIDTH_DP = 360f
        private const val MAX_DOCKED_INSPECTOR_WIDTH_DP = 440f
    }
}
