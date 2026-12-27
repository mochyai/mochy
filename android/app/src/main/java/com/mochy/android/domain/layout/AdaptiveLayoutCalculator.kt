package com.mochy.android.domain.layout

/**
 * Pure JVM adaptive layout solver translating window bounds, horizontal safe cutouts, and
 * normalized fold features into [AdaptiveLayoutMetrics].
 */
object AdaptiveLayoutCalculator {
    private const val COMPACT_MAX_WIDTH_EXCLUSIVE_DP = 600f
    private const val COMPACT_MAX_HEIGHT_EXCLUSIVE_DP = 480f
    private const val EXPANDED_MIN_WIDTH_DP = 1024f
    private const val ULTRA_NARROW_MAX_WIDTH_EXCLUSIVE_DP = 360f
    private const val OVERLAY_MASTER_MAX_WIDTH_EXCLUSIVE_DP = 700f
    private const val TABLETOP_EDGE_MARGIN_DP = 120f

    private const val REGULAR_SHELL_EDGE_DP = 8f
    private const val COMPACT_SHELL_EDGE_DP = 12f
    private const val SHELL_SEAM_DP = 12f

    private const val MASTER_NARROW_WIDTH_DP = 256f
    private const val MASTER_MEDIUM_WIDTH_DP = 284f
    private const val MASTER_WIDE_WIDTH_DP = 308f
    private const val MASTER_NARROW_BREAKPOINT_DP = 760f
    private const val MASTER_WIDE_BREAKPOINT_DP = 1100f
    private const val MIN_SNAPPED_MASTER_WIDTH_DP = 220f
    private const val MAX_SNAPPED_MASTER_WIDTH_DP = 380f
    private const val MIN_DETAIL_WIDTH_WITH_HINGE_SNAP_DP = 320f

    private const val CHAT_READING_MAX_WIDTH_DP = 784f
    private const val REGULAR_NEAR_BOTTOM_THRESHOLD_DP = 220f
    private const val COMPACT_NEAR_BOTTOM_THRESHOLD_DP = 400f

    val COMPACT_DEFAULT: AdaptiveLayoutMetrics = resolve(
        AdaptiveLayoutInput(widthDp = 412f, heightDp = 915f),
    )

    fun resolve(input: AdaptiveLayoutInput): AdaptiveLayoutMetrics {
        val widthDp = sanitizeDp(input.widthDp)
        val heightDp = sanitizeDp(input.heightDp)
        val safeInsets = resolveHorizontalSafeInsets(input, widthDp)
        val effectiveWidthDp = (widthDp - safeInsets.totalDp).coerceAtLeast(0f)
        val validFolds = normalizeFolds(input.folds, widthDp, heightDp)

        // Viewport tier follows full window dimensions per adaptive spec; internal pane chrome,
        // hinge snapping, and inspector width use cutout-adjusted coordinates.
        val tier = when {
            widthDp < COMPACT_MAX_WIDTH_EXCLUSIVE_DP || heightDp < COMPACT_MAX_HEIGHT_EXCLUSIVE_DP ->
                AdaptiveViewportTier.COMPACT
            widthDp < EXPANDED_MIN_WIDTH_DP -> AdaptiveViewportTier.REGULAR_MEDIUM
            else -> AdaptiveViewportTier.REGULAR_EXPANDED
        }
        val isRegularShell = tier != AdaptiveViewportTier.COMPACT
        val shellEdgeDp = if (isRegularShell) REGULAR_SHELL_EDGE_DP else COMPACT_SHELL_EDGE_DP

        val tabletopFold = if (heightDp >= TABLETOP_EDGE_MARGIN_DP * 2f) {
            validFolds.firstOrNull { fold ->
                fold.orientation == HingeOrientation.HORIZONTAL &&
                    (fold.isSeparating || fold.state == HingeState.HALF_OPENED) &&
                    fold.bounds.top in TABLETOP_EDGE_MARGIN_DP..(heightDp - TABLETOP_EDGE_MARGIN_DP)
            }
        } else {
            null
        }
        val isBookHalfOpened = validFolds.any { fold ->
            fold.orientation == HingeOrientation.VERTICAL && fold.state == HingeState.HALF_OPENED
        }
        val verticalOcclusionRectsDp = validFolds
            .filter { it.orientation == HingeOrientation.VERTICAL && it.isOccluding && it.bounds.width > 0f }
            .map { it.bounds }
        val verticalSeparatingRectsDp = validFolds
            .filter {
                it.orientation == HingeOrientation.VERTICAL &&
                    !(it.isOccluding && it.bounds.width > 0f) &&
                    (it.isSeparating || it.isOccluding || it.state == HingeState.HALF_OPENED)
            }
            .map { it.bounds }
        val horizontalSeparatingRectsDp = validFolds
            .filter {
                it.orientation == HingeOrientation.HORIZONTAL &&
                    (it.isSeparating || it.isOccluding || it.state == HingeState.HALF_OPENED)
            }
            .map { it.bounds }
        val physicalVerticalRectsDp = buildList {
            addAll(verticalOcclusionRectsDp)
            verticalSeparatingRectsDp.filterTo(this) { it.width > 0f }
        }

        val baseMasterWidthDp = when {
            effectiveWidthDp < MASTER_NARROW_BREAKPOINT_DP -> MASTER_NARROW_WIDTH_DP
            effectiveWidthDp < MASTER_WIDE_BREAKPOINT_DP -> MASTER_MEDIUM_WIDTH_DP
            else -> MASTER_WIDE_WIDTH_DP
        }
        val snappedHinge = if (isRegularShell) {
            findSnappedVerticalHinge(
                folds = validFolds,
                physicalVerticalRectsDp = physicalVerticalRectsDp,
                widthDp = widthDp,
                shellEdgeDp = shellEdgeDp,
                leadingSafeInsetDp = safeInsets.leadingDp,
                trailingSafeInsetDp = safeInsets.trailingDp,
                isRtl = input.isRtl,
            )
        } else {
            null
        }

        val unsnappedMasterIntersectsOcclusion = if (isRegularShell && snappedHinge == null && physicalVerticalRectsDp.isNotEmpty()) {
            val leadingChrome = safeInsets.leadingDp + shellEdgeDp
            val masterLeft = if (!input.isRtl) leadingChrome else (widthDp - leadingChrome - baseMasterWidthDp)
            val masterRight = if (!input.isRtl) leadingChrome + baseMasterWidthDp else (widthDp - leadingChrome)
            physicalVerticalRectsDp.any { rect -> rect.right > masterLeft && rect.left < masterRight }
        } else {
            false
        }

        return AdaptiveLayoutMetrics(
            widthDp = widthDp,
            heightDp = heightDp,
            tier = tier,
            isRegularShell = isRegularShell,
            isUltraNarrowCompact = widthDp < ULTRA_NARROW_MAX_WIDTH_EXCLUSIVE_DP,
            isShortLandscapeCompact = !isRegularShell && heightDp < COMPACT_MAX_HEIGHT_EXCLUSIVE_DP,
            isTabletopHalfOpened = tabletopFold != null,
            tabletopSplitTopDp = tabletopFold?.bounds?.top,
            tabletopSplitBottomDp = tabletopFold?.let { (heightDp - it.bounds.bottom).coerceAtLeast(0f) },
            isBookHalfOpened = isBookHalfOpened,
            shellEdgeDp = shellEdgeDp,
            shellSeamDp = SHELL_SEAM_DP,
            masterColumnWidthDp = snappedHinge?.masterWidthDp ?: baseMasterWidthDp,
            hingeExtraSeamDp = snappedHinge?.hingeGapDp ?: 0f,
            prefersOverlayMasterWhenExpanded = isRegularShell &&
                snappedHinge == null &&
                (effectiveWidthDp < OVERLAY_MASTER_MAX_WIDTH_EXCLUSIVE_DP || unsnappedMasterIntersectsOcclusion),
            chatReadingMaxWidthDp = CHAT_READING_MAX_WIDTH_DP,
            nearBottomScrollThresholdDp = if (isRegularShell) {
                REGULAR_NEAR_BOTTOM_THRESHOLD_DP
            } else {
                COMPACT_NEAR_BOTTOM_THRESHOLD_DP
            },
            verticalOcclusionRectsDp = verticalOcclusionRectsDp,
            verticalSeparatingRectsDp = verticalSeparatingRectsDp,
            horizontalSeparatingRectsDp = horizontalSeparatingRectsDp,
            windowOriginXDp = sanitizeSignedDp(input.windowOriginXDp),
            windowOriginYDp = sanitizeSignedDp(input.windowOriginYDp),
            horizontalSafeInsetDp = safeInsets.totalDp,
            leadingSafeInsetDp = safeInsets.leadingDp,
            trailingSafeInsetDp = safeInsets.trailingDp,
            isMasterHingeSnapped = snappedHinge != null,
            isRtl = input.isRtl,
        )
    }

    private data class SafeHorizontalInsets(
        val leadingDp: Float,
        val trailingDp: Float,
        val totalDp: Float,
    )

    private fun resolveHorizontalSafeInsets(
        input: AdaptiveLayoutInput,
        widthDp: Float,
    ): SafeHorizontalInsets {
        val rawHorizontal = sanitizeDp(input.horizontalSafeInsetDp)
        val leading: Float
        val trailing: Float
        val total: Float
        if (input.leadingSafeInsetDp != null || input.trailingSafeInsetDp != null) {
            leading = sanitizeDp(input.leadingSafeInsetDp ?: 0f).coerceAtMost(widthDp)
            trailing = sanitizeDp(input.trailingSafeInsetDp ?: 0f).coerceAtMost((widthDp - leading).coerceAtLeast(0f))
            total = maxOf(rawHorizontal, leading + trailing).coerceAtMost(widthDp)
        } else {
            total = rawHorizontal.coerceAtMost(widthDp)
            leading = total * 0.5f
            trailing = total * 0.5f
        }
        return SafeHorizontalInsets(leadingDp = leading, trailingDp = trailing, totalDp = total)
    }

    /**
     * Filters non-finite or completely off-viewport folds, clamps partially out-of-bounds folds
     * to `[0, widthDp] x [0, heightDp]`, and sorts deterministically so feature ordering from
     * WindowManager never alters layout decisions.
     */
    private fun normalizeFolds(
        folds: List<AdaptiveFoldFeature>,
        widthDp: Float,
        heightDp: Float,
    ): List<AdaptiveFoldFeature> {
        if (widthDp <= 0f || heightDp <= 0f) return emptyList()
        return folds.mapNotNull { fold ->
            val b = fold.bounds
            if (!b.isFinite) return@mapNotNull null
            if (b.right < 0f || b.left > widthDp || b.bottom < 0f || b.top > heightDp) return@mapNotNull null
            val clamped = AdaptiveRect(
                left = b.left.coerceIn(0f, widthDp),
                top = b.top.coerceIn(0f, heightDp),
                right = b.right.coerceIn(0f, widthDp),
                bottom = b.bottom.coerceIn(0f, heightDp),
            )
            if (clamped.right < clamped.left || clamped.bottom < clamped.top) return@mapNotNull null
            val intersectsSpan = when (fold.orientation) {
                HingeOrientation.VERTICAL -> clamped.height > 0f
                HingeOrientation.HORIZONTAL -> clamped.width > 0f
            }
            if (!intersectsSpan) return@mapNotNull null
            fold.copy(bounds = clamped)
        }.sortedWith(
            compareBy<AdaptiveFoldFeature>(
                { it.bounds.left },
                { it.bounds.top },
                { it.bounds.right },
                { it.bounds.bottom },
                { it.orientation.ordinal },
            ),
        )
    }

    private data class SnappedVerticalHinge(
        val masterWidthDp: Float,
        val hingeGapDp: Float,
    )

    private fun findSnappedVerticalHinge(
        folds: List<AdaptiveFoldFeature>,
        physicalVerticalRectsDp: List<AdaptiveRect>,
        widthDp: Float,
        shellEdgeDp: Float,
        leadingSafeInsetDp: Float,
        trailingSafeInsetDp: Float,
        isRtl: Boolean,
    ): SnappedVerticalHinge? {
        val leadingChromeDp = leadingSafeInsetDp + shellEdgeDp
        val usableWidthDp = (widthDp - leadingSafeInsetDp - trailingSafeInsetDp).coerceAtLeast(0f)
        val orderedFolds = if (!isRtl) folds else folds.asReversed()
        for (fold in orderedFolds) {
            if (fold.orientation != HingeOrientation.VERTICAL) continue
            if (!fold.isSeparating && !fold.isOccluding) continue
            val snappedMaster = if (!isRtl) {
                fold.bounds.left - leadingChromeDp
            } else {
                (widthDp - leadingChromeDp) - fold.bounds.right
            }
            if (snappedMaster !in MIN_SNAPPED_MASTER_WIDTH_DP..MAX_SNAPPED_MASTER_WIDTH_DP) continue
            val masterLeft = if (!isRtl) leadingChromeDp else fold.bounds.right
            val masterRight = if (!isRtl) fold.bounds.left else (widthDp - leadingChromeDp)
            if (physicalVerticalRectsDp.any { rect -> rect.right > masterLeft && rect.left < masterRight }) {
                continue
            }
            val hingeWidth = fold.bounds.width
            val remainingDetail = usableWidthDp -
                shellEdgeDp * 2f -
                snappedMaster -
                SHELL_SEAM_DP -
                hingeWidth
            if (remainingDetail >= MIN_DETAIL_WIDTH_WITH_HINGE_SNAP_DP) {
                return SnappedVerticalHinge(
                    masterWidthDp = snappedMaster,
                    hingeGapDp = hingeWidth,
                )
            }
        }
        return null
    }

    private fun sanitizeDp(value: Float): Float =
        if (value.isFinite() && value > 0f) value else 0f

    private fun sanitizeSignedDp(value: Float): Float =
        if (value.isFinite()) value else 0f
}
