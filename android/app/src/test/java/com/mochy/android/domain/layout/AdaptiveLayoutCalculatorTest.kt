package com.mochy.android.domain.layout

import com.mochy.android.designsystem.tokens.EscapePriority
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class AdaptiveLayoutCalculatorTest {

    @Test
    fun compactDefaultMatchesIndependentExpectedPhoneMetrics() {
        val d = AdaptiveLayoutCalculator.COMPACT_DEFAULT
        assertEquals(412f, d.widthDp, 0.001f)
        assertEquals(915f, d.heightDp, 0.001f)
        assertEquals(AdaptiveViewportTier.COMPACT, d.tier)
        assertFalse(d.isRegularShell)
        assertFalse(d.isUltraNarrowCompact)
        assertFalse(d.isShortLandscapeCompact)
        assertEquals(12f, d.shellEdgeDp, 0.001f)
        assertEquals(12f, d.shellSeamDp, 0.001f)
        assertEquals(256f, d.masterColumnWidthDp, 0.001f)
        assertEquals(784f, d.chatReadingMaxWidthDp, 0.001f)
        assertEquals(400f, d.nearBottomScrollThresholdDp, 0.001f)
        assertFalse(d.hasVerticalOcclusion)
        assertNull(d.verticalOcclusionBoundsDp)
    }

    @Test
    fun parameterizedViewportBreakpointBoundaries() {
        data class Case(
            val width: Float,
            val height: Float,
            val tier: AdaptiveViewportTier,
            val ultraNarrow: Boolean,
            val shortLandscape: Boolean,
            val overlayMaster: Boolean,
            val masterWidth: Float,
        )

        val cases = listOf(
            Case(359f, 800f, AdaptiveViewportTier.COMPACT, ultraNarrow = true, shortLandscape = false, overlayMaster = false, masterWidth = 256f),
            Case(360f, 800f, AdaptiveViewportTier.COMPACT, ultraNarrow = false, shortLandscape = false, overlayMaster = false, masterWidth = 256f),
            Case(900f, 479f, AdaptiveViewportTier.COMPACT, ultraNarrow = false, shortLandscape = true, overlayMaster = false, masterWidth = 284f),
            Case(900f, 480f, AdaptiveViewportTier.REGULAR_MEDIUM, ultraNarrow = false, shortLandscape = false, overlayMaster = false, masterWidth = 284f),
            Case(599f, 800f, AdaptiveViewportTier.COMPACT, ultraNarrow = false, shortLandscape = false, overlayMaster = false, masterWidth = 256f),
            Case(600f, 800f, AdaptiveViewportTier.REGULAR_MEDIUM, ultraNarrow = false, shortLandscape = false, overlayMaster = true, masterWidth = 256f),
            Case(699f, 800f, AdaptiveViewportTier.REGULAR_MEDIUM, ultraNarrow = false, shortLandscape = false, overlayMaster = true, masterWidth = 256f),
            Case(700f, 800f, AdaptiveViewportTier.REGULAR_MEDIUM, ultraNarrow = false, shortLandscape = false, overlayMaster = false, masterWidth = 256f),
            Case(759f, 800f, AdaptiveViewportTier.REGULAR_MEDIUM, ultraNarrow = false, shortLandscape = false, overlayMaster = false, masterWidth = 256f),
            Case(760f, 800f, AdaptiveViewportTier.REGULAR_MEDIUM, ultraNarrow = false, shortLandscape = false, overlayMaster = false, masterWidth = 284f),
            Case(1023f, 800f, AdaptiveViewportTier.REGULAR_MEDIUM, ultraNarrow = false, shortLandscape = false, overlayMaster = false, masterWidth = 284f),
            Case(1024f, 800f, AdaptiveViewportTier.REGULAR_EXPANDED, ultraNarrow = false, shortLandscape = false, overlayMaster = false, masterWidth = 284f),
            Case(1099f, 800f, AdaptiveViewportTier.REGULAR_EXPANDED, ultraNarrow = false, shortLandscape = false, overlayMaster = false, masterWidth = 284f),
            Case(1100f, 800f, AdaptiveViewportTier.REGULAR_EXPANDED, ultraNarrow = false, shortLandscape = false, overlayMaster = false, masterWidth = 308f),
        )

        for (c in cases) {
            val m = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(widthDp = c.width, heightDp = c.height))
            val label = "${c.width}x${c.height}"
            assertEquals("tier for $label", c.tier, m.tier)
            assertEquals("isRegularShell for $label", c.tier != AdaptiveViewportTier.COMPACT, m.isRegularShell)
            assertEquals("ultraNarrow for $label", c.ultraNarrow, m.isUltraNarrowCompact)
            assertEquals("shortLandscape for $label", c.shortLandscape, m.isShortLandscapeCompact)
            assertEquals("overlayMaster for $label", c.overlayMaster, m.prefersOverlayMasterWhenExpanded)
            assertEquals("masterWidth for $label", c.masterWidth, m.masterColumnWidthDp, 0.001f)
            val expectedScrollThreshold = if (c.tier == AdaptiveViewportTier.COMPACT) 400f else 220f
            assertEquals("nearBottomScrollThreshold for $label", expectedScrollThreshold, m.nearBottomScrollThresholdDp, 0.001f)
        }
    }

    @Test
    fun mediumTierWithCollapsedMasterMustNeverDockInspectorAndDetailBoundaryIs760() {
        // 900x800 is REGULAR_MEDIUM; even with collapsed master (detail = 824dp >= 760), docking is forbidden.
        val medium = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(widthDp = 900f, heightDp = 800f))
        assertEquals(AdaptiveViewportTier.REGULAR_MEDIUM, medium.tier)
        assertFalse(medium.supportsDockedInspector(masterVisible = false))
        assertFalse(medium.supportsDockedInspector(masterVisible = true))
        assertFalse(medium.supportsDockedInspector(detailPlateWidthDp = 760f))
        assertFalse(medium.supportsDockedInspector(detailPlateWidthDp = 824f))

        // 1023x800 is still REGULAR_MEDIUM; 1024x800 enters REGULAR_EXPANDED.
        val at1023 = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(widthDp = 1023f, heightDp = 800f))
        assertFalse(at1023.supportsDockedInspector(masterVisible = false))
        assertFalse(at1023.supportsDockedInspector(detailPlateWidthDp = 800f))

        val at1024 = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(widthDp = 1024f, heightDp = 800f))
        assertEquals(AdaptiveViewportTier.REGULAR_EXPANDED, at1024.tier)
        assertFalse(at1024.supportsDockedInspector(detailPlateWidthDp = 759f))
        assertTrue(at1024.supportsDockedInspector(detailPlateWidthDp = 760f))
        // 1024 - 16 = 1008 >= 760 (collapsed), 1008 - 284 - 12 = 712 < 760 (expanded master)
        assertTrue(at1024.supportsDockedInspector(masterVisible = false))
        assertFalse(at1024.supportsDockedInspector(masterVisible = true))
    }

    @Test
    fun horizontalSafeCutoutAdjustsHingeSnapAndDockedInspectorDetailWidth() {
        // 720dp window with 32dp leading display cutout and physical hinge at [348..372].
        // leadingChrome = 32 + 8 = 40 -> snappedMaster = 348 - 40 = 308 (in 220..380)
        // remainingDetail = (720 - 32) - 16 - 308 - 12 - 24 = 328 >= 320.
        val hinge = AdaptiveFoldFeature(
            bounds = AdaptiveRect(left = 348f, top = 0f, right = 372f, bottom = 800f),
            orientation = HingeOrientation.VERTICAL,
            state = HingeState.FLAT,
            isSeparating = true,
            isOccluding = true,
        )
        val withCutout = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                widthDp = 720f,
                heightDp = 800f,
                folds = listOf(hinge),
                horizontalSafeInsetDp = 32f,
                leadingSafeInsetDp = 32f,
                trailingSafeInsetDp = 0f,
            ),
        )
        assertEquals(AdaptiveViewportTier.REGULAR_MEDIUM, withCutout.tier)
        assertEquals(308f, withCutout.masterColumnWidthDp, 0.001f)
        assertEquals(24f, withCutout.hingeExtraSeamDp, 0.001f)
        assertTrue(withCutout.isMasterHingeSnapped)
        assertEquals(32f, withCutout.leadingSafeInsetDp, 0.001f)
        assertEquals(0f, withCutout.trailingSafeInsetDp, 0.001f)
        assertEquals(688f, withCutout.effectiveWidthDp, 0.001f)

        // 1072dp window with expanded master (284dp): without cutout detail = 760dp (docks),
        // with 32dp cutout detail = 728dp < 760dp (must NOT dock).
        val noCutout = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(widthDp = 1072f, heightDp = 800f))
        assertTrue(noCutout.supportsDockedInspector(masterVisible = true))

        val cutoutBlocksDock = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(widthDp = 1072f, heightDp = 800f, horizontalSafeInsetDp = 32f),
        )
        assertEquals(AdaptiveViewportTier.REGULAR_EXPANDED, cutoutBlocksDock.tier)
        assertFalse(cutoutBlocksDock.supportsDockedInspector(masterVisible = true))
        assertTrue(cutoutBlocksDock.supportsDockedInspector(masterVisible = false))
    }

    @Test
    fun verticalOcclusionInfoAndAvoidanceWorkIndependentlyOfSidebarCollapse() {
        val hinge = AdaptiveFoldFeature(
            bounds = AdaptiveRect(left = 348f, top = 0f, right = 372f, bottom = 800f),
            orientation = HingeOrientation.VERTICAL,
            state = HingeState.FLAT,
            isSeparating = false,
            isOccluding = true,
        )
        val m = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(widthDp = 720f, heightDp = 800f, folds = listOf(hinge)),
        )
        assertTrue(m.hasVerticalOcclusion)
        assertEquals(hinge.bounds, m.verticalOcclusionBoundsDp)
        assertEquals(340f, m.masterColumnWidthDp, 0.001f)
        assertEquals(24f, m.hingeExtraSeamDp, 0.001f)

        // Collapsed sidebar pane spans [8..712]: left clear = 340dp, right clear = 340dp -> tie prefers right side.
        val avoidance = m.resolveVerticalHingeAvoidanceInsets(containerLeftInWindowDp = 8f, containerRightInWindowDp = 712f)
        assertEquals(364f, avoidance.startDp, 0.001f)
        assertEquals(0f, avoidance.endDp, 0.001f)

        // Off-center hinge near right side [500..524] fails master snap (500-8=492 > 380) but still exposes occlusion
        // and steers pane onto the wider left half [8..500] (492dp vs 188dp).
        val offsetHinge = AdaptiveFoldFeature(
            bounds = AdaptiveRect(left = 500f, top = 0f, right = 524f, bottom = 800f),
            orientation = HingeOrientation.VERTICAL,
            state = HingeState.HALF_OPENED,
            isSeparating = true,
            isOccluding = true,
        )
        val offset = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(widthDp = 720f, heightDp = 800f, folds = listOf(offsetHinge)),
        )
        assertFalse(offset.isMasterHingeSnapped)
        assertTrue(offset.hasVerticalOcclusion)
        assertEquals(offsetHinge.bounds, offset.verticalOcclusionBoundsDp)
        val leftHalfAvoidance = offset.resolveVerticalHingeAvoidanceInsets(containerLeftInWindowDp = 8f, containerRightInWindowDp = 712f)
        assertEquals(0f, leftHalfAvoidance.startDp, 0.001f)
        assertEquals(212f, leftHalfAvoidance.endDp, 0.001f)
    }

    @Test
    fun expandedMasterNonSnappedVerticalHingeAvoidanceNeverDoubleSubtractsMasterWidth() {
        // 900x800dp with vertical hinge [449,465]: snappedMaster=441 > 380 so master stays 284dp.
        // Detail pane spans physical [304, 892] (588dp); avoiding [449,465] pads start=161dp, leaving 427dp.
        val hinge = AdaptiveFoldFeature(
            bounds = AdaptiveRect(left = 449f, top = 0f, right = 465f, bottom = 800f),
            orientation = HingeOrientation.VERTICAL,
            state = HingeState.HALF_OPENED,
            isSeparating = true,
            isOccluding = true,
        )
        val m = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(widthDp = 900f, heightDp = 800f, folds = listOf(hinge)),
        )
        assertFalse(m.isMasterHingeSnapped)
        assertEquals(284f, m.masterColumnWidthDp, 0.001f)
        val span = m.detailPanePhysicalBoundsDp(masterDocked = true)
        assertEquals(304f, span.leftDp, 0.001f)
        assertEquals(892f, span.rightDp, 0.001f)
        val avoidance = m.detailPaneAvoidanceInsets(masterDocked = true)
        assertEquals(161f, avoidance.startDp, 0.001f)
        assertEquals(0f, avoidance.endDp, 0.001f)
        assertEquals(427f, m.postHingeDetailWidthDp(masterDocked = true), 0.001f)

        // 1024x800dp with center hinge [506,518]: expanded master detail [304,1016] clears to 498dp,
        // collapsed master detail [8,1016] also clears to 498dp (<760dp -> must not dock).
        val centerHinge = AdaptiveFoldFeature(
            bounds = AdaptiveRect(left = 506f, top = 0f, right = 518f, bottom = 800f),
            orientation = HingeOrientation.VERTICAL,
            state = HingeState.HALF_OPENED,
            isSeparating = true,
            isOccluding = true,
        )
        val expanded = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(widthDp = 1024f, heightDp = 800f, folds = listOf(centerHinge)),
        )
        assertEquals(498f, expanded.postHingeDetailWidthDp(masterDocked = true), 0.001f)
        assertEquals(498f, expanded.postHingeDetailWidthDp(masterDocked = false), 0.001f)
        assertFalse(expanded.supportsDockedInspector(masterVisible = false))
    }

    @Test
    fun rtlVerticalHingeAvoidanceAndSnapConvertPhysicalBoundsToLogicalStartEnd() {
        // In RTL on 900x800dp, master occupies physical right [596,892]; detail occupies [8,596].
        // Hinge [435,451] leaves 427dp on physical left and 145dp on physical right ->
        // physical right inset = 161dp = logical startDp in RTL!
        val hinge = AdaptiveFoldFeature(
            bounds = AdaptiveRect(left = 435f, top = 0f, right = 451f, bottom = 800f),
            orientation = HingeOrientation.VERTICAL,
            state = HingeState.HALF_OPENED,
            isSeparating = true,
            isOccluding = true,
        )
        val rtl = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(widthDp = 900f, heightDp = 800f, folds = listOf(hinge), isRtl = true),
        )
        assertTrue(rtl.isRtl)
        assertFalse(rtl.isMasterHingeSnapped)
        val span = rtl.detailPanePhysicalBoundsDp(masterDocked = true)
        assertEquals(8f, span.leftDp, 0.001f)
        assertEquals(596f, span.rightDp, 0.001f)
        val avoidance = rtl.detailPaneAvoidanceInsets(masterDocked = true)
        assertEquals(161f, avoidance.startDp, 0.001f)
        assertEquals(0f, avoidance.endDp, 0.001f)
        assertEquals(427f, rtl.postHingeDetailWidthDp(masterDocked = true), 0.001f)

        // Direct physical-to-logical conversion check: hinge near physical left of detail [60,76]
        // requires physical left inset = 68dp -> logical endDp = 68dp in RTL.
        val leftSideHinge = hinge.copy(bounds = AdaptiveRect(60f, 0f, 76f, 800f))
        val rtlLeftHinge = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(widthDp = 900f, heightDp = 800f, folds = listOf(leftSideHinge), isRtl = true),
        )
        val rtlEndAvoid = rtlLeftHinge.resolveVerticalHingeAvoidanceInsets(8f, 596f, isRtl = true)
        assertEquals(0f, rtlEndAvoid.startDp, 0.001f)
        assertEquals(68f, rtlEndAvoid.endDp, 0.001f)

        // RTL hinge snapping snaps master from the physical right edge: 720dp window, hinge [348,372]
        // -> (720 - 8) - 372 = 340dp snapped master!
        val rtlSnap = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                widthDp = 720f,
                heightDp = 800f,
                folds = listOf(
                    AdaptiveFoldFeature(
                        bounds = AdaptiveRect(348f, 0f, 372f, 800f),
                        orientation = HingeOrientation.VERTICAL,
                        state = HingeState.FLAT,
                        isSeparating = true,
                        isOccluding = true,
                    ),
                ),
                isRtl = true,
            ),
        )
        assertTrue(rtlSnap.isMasterHingeSnapped)
        assertEquals(340f, rtlSnap.masterColumnWidthDp, 0.001f)
        assertEquals(24f, rtlSnap.hingeExtraSeamDp, 0.001f)
    }

    @Test
    fun multiHingeOrderingInvarianceAndPartialOutOfBoundsClamping() {
        val hingeA = AdaptiveFoldFeature(
            bounds = AdaptiveRect(left = 348f, top = -12f, right = 368f, bottom = 820f),
            orientation = HingeOrientation.VERTICAL,
            state = HingeState.FLAT,
            isSeparating = true,
            isOccluding = true,
        )
        val hingeB = AdaptiveFoldFeature(
            bounds = AdaptiveRect(left = 680f, top = 0f, right = 696f, bottom = 800f),
            orientation = HingeOrientation.VERTICAL,
            state = HingeState.HALF_OPENED,
            isSeparating = true,
            isOccluding = false,
        )
        val offscreen = AdaptiveFoldFeature(
            bounds = AdaptiveRect(left = 1200f, top = 0f, right = 1220f, bottom = 800f),
            orientation = HingeOrientation.VERTICAL,
            state = HingeState.FLAT,
            isSeparating = true,
            isOccluding = true,
        )

        val firstOrder = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(widthDp = 1040f, heightDp = 800f, folds = listOf(hingeA, hingeB, offscreen)),
        )
        val reversedOrder = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(widthDp = 1040f, heightDp = 800f, folds = listOf(offscreen, hingeB, hingeA)),
        )

        assertEquals(firstOrder, reversedOrder)
        assertEquals(2, firstOrder.separatingBoundsDp.size)
        // hingeA was clamped vertically from [-12..820] to [0..800].
        assertEquals(0f, firstOrder.separatingBoundsDp[0].top, 0.001f)
        assertEquals(800f, firstOrder.separatingBoundsDp[0].bottom, 0.001f)
        assertEquals(340f, firstOrder.masterColumnWidthDp, 0.001f)
        assertEquals(20f, firstOrder.hingeExtraSeamDp, 0.001f)
    }

    @Test
    fun flipTabletopHorizontalFoldBoundariesAndDockedWidthClamping() {
        val atTopBoundary = AdaptiveFoldFeature(
            bounds = AdaptiveRect(left = 0f, top = 120f, right = 412f, bottom = 136f),
            orientation = HingeOrientation.HORIZONTAL,
            state = HingeState.HALF_OPENED,
            isSeparating = true,
            isOccluding = false,
        )
        val ok = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(widthDp = 412f, heightDp = 915f, folds = listOf(atTopBoundary)),
        )
        assertTrue(ok.isTabletopHalfOpened)
        assertEquals(120f, ok.tabletopSplitTopDp!!, 0.001f)
        assertEquals(779f, ok.tabletopSplitBottomDp!!, 0.001f)

        val tooCloseToTop = atTopBoundary.copy(bounds = AdaptiveRect(0f, 119f, 412f, 135f))
        val rejected = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(widthDp = 412f, heightDp = 915f, folds = listOf(tooCloseToTop)),
        )
        assertFalse(rejected.isTabletopHalfOpened)
        assertNull(rejected.tabletopSplitTopDp)

        val desktop = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(widthDp = 1440f, heightDp = 900f))
        assertEquals(360f, desktop.dockedInspectorWidthDp(700f), 0.001f)
        assertEquals(360f, desktop.dockedInspectorWidthDp(858f), 0.001f)
        assertEquals(371f, desktop.dockedInspectorWidthDp(884f), 0.001f)
        assertEquals(440f, desktop.dockedInspectorWidthDp(1200f), 0.001f)
        assertEquals(360f, desktop.dockedInspectorWidthDp(Float.NaN), 0.001f)
    }

    @Test
    fun sanitizesNonFiniteNegativeInputsAndPreservesLocalFoldConversion() {
        val bad = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                widthDp = Float.NaN,
                heightDp = -100f,
                horizontalSafeInsetDp = Float.POSITIVE_INFINITY,
                leadingSafeInsetDp = Float.NaN,
                trailingSafeInsetDp = -16f,
                windowOriginXDp = Float.NEGATIVE_INFINITY,
                windowOriginYDp = Float.NaN,
                folds = listOf(
                    AdaptiveFoldFeature(
                        bounds = AdaptiveRect(Float.POSITIVE_INFINITY, 0f, 100f, 100f),
                        orientation = HingeOrientation.VERTICAL,
                        state = HingeState.HALF_OPENED,
                        isSeparating = true,
                        isOccluding = true,
                    ),
                ),
            ),
        )
        assertEquals(0f, bad.widthDp, 0.001f)
        assertEquals(0f, bad.heightDp, 0.001f)
        assertEquals(0f, bad.horizontalSafeInsetDp, 0.001f)
        assertEquals(0f, bad.windowOriginXDp, 0.001f)
        assertEquals(0f, bad.windowOriginYDp, 0.001f)
        assertEquals(AdaptiveViewportTier.COMPACT, bad.tier)
        assertTrue(bad.separatingBoundsDp.isEmpty())
        assertFalse(bad.hasVerticalOcclusion)

        val horizontalFold = AdaptiveFoldFeature(
            bounds = AdaptiveRect(left = 0f, top = 280f, right = 400f, bottom = 300f),
            orientation = HingeOrientation.HORIZONTAL,
            state = HingeState.HALF_OPENED,
            isSeparating = true,
            isOccluding = false,
        )
        val m = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                widthDp = 400f,
                heightDp = 600f,
                folds = listOf(horizontalFold),
                windowOriginXDp = 100f,
                windowOriginYDp = 200f,
            ),
        )
        assertNotNull(m.foldTopInLocalDp(232f))
        assertEquals(248f, m.foldTopInLocalDp(localOriginWindowYDp = 232f)!!, 0.001f)
        assertEquals(268f, m.foldBottomInLocalDp(localOriginWindowYDp = 232f)!!, 0.001f)
        assertEquals(280f, m.foldTopInLocalDp(localOriginWindowYDp = 200f)!!, 0.001f)
        assertEquals(300f, m.foldBottomInLocalDp(localOriginWindowYDp = 200f)!!, 0.001f)
    }

    @Test
    fun unsnappedMasterIntersectingVerticalOcclusionFallsBackToOverlayAndUnifiedSolverMatchesAllCases() {
        // 800dp wide (>= 700dp) with an occluding vertical hinge at [180..212] where an unsnapped
        // docked master ([8..292]) would collide with the hinge and snapping (<220dp) is infeasible.
        val ltrCollision = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                widthDp = 800f,
                heightDp = 900f,
                folds = listOf(
                    AdaptiveFoldFeature(
                        bounds = AdaptiveRect(left = 180f, top = 0f, right = 212f, bottom = 900f),
                        orientation = HingeOrientation.VERTICAL,
                        state = HingeState.HALF_OPENED,
                        isSeparating = true,
                        isOccluding = true,
                    ),
                ),
                isRtl = false,
            ),
        )
        assertFalse(ltrCollision.isMasterHingeSnapped)
        assertTrue(ltrCollision.prefersOverlayMasterWhenExpanded)

        // Symmetric RTL case: master sits on physical right [508..792], colliding with hinge [588..620].
        val rtlCollision = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                widthDp = 800f,
                heightDp = 900f,
                folds = listOf(
                    AdaptiveFoldFeature(
                        bounds = AdaptiveRect(left = 588f, top = 0f, right = 620f, bottom = 900f),
                        orientation = HingeOrientation.VERTICAL,
                        state = HingeState.HALF_OPENED,
                        isSeparating = true,
                        isOccluding = true,
                    ),
                ),
                isRtl = true,
            ),
        )
        assertFalse(rtlCollision.isMasterHingeSnapped)
        assertTrue(rtlCollision.prefersOverlayMasterWhenExpanded)

        // Unified resolveVerticalHingeAvoidancePadding handles separating hinges + basePadDp cleanly.
        val bookFold = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                widthDp = 720f,
                heightDp = 900f,
                folds = listOf(
                    AdaptiveFoldFeature(
                        bounds = AdaptiveRect(left = 348f, top = 0f, right = 372f, bottom = 900f),
                        orientation = HingeOrientation.VERTICAL,
                        state = HingeState.HALF_OPENED,
                        isSeparating = true,
                        isOccluding = false,
                    ),
                ),
            ),
        )
        val (leftWithBase, rightWithBase) = bookFold.resolveVerticalHingeAvoidancePadding(
            containerLeftInWindowDp = 0f, containerRightInWindowDp = 720f, includeSeparating = true, basePadDp = 12f,
        )
        assertEquals(384f, leftWithBase, 0.01f)
        assertEquals(12f, rightWithBase, 0.01f)

        val (noSepLeft, noSepRight) = bookFold.resolveVerticalHingeAvoidancePadding(
            containerLeftInWindowDp = 0f, containerRightInWindowDp = 720f, includeSeparating = false, basePadDp = 12f,
        )
        assertEquals(12f, noSepLeft, 0.01f)
        assertEquals(12f, noSepRight, 0.01f)
    }

    @Test
    fun narrowPhysicalVerticalOcclusionPicksWiderUnobstructedSideAndNeverCrossesHinge() {
        val centered540 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(540f, 900f, listOf(AdaptiveFoldFeature(AdaptiveRect(255f, 0f, 285f, 900f), HingeOrientation.VERTICAL, HingeState.FLAT, true, true))),
        )
        val avoid540 = centered540.resolveVerticalHingeAvoidanceInsets(0f, 540f)
        assertEquals(285f, avoid540.startDp, 0.01f)
        assertEquals(0f, avoid540.endDp, 0.01f)

        val centered600 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(600f, 900f, listOf(AdaptiveFoldFeature(AdaptiveRect(285f, 0f, 315f, 900f), HingeOrientation.VERTICAL, HingeState.FLAT, true, true))),
        )
        val detailAvoid = centered600.detailPaneAvoidanceInsets(masterDocked = false)
        assertEquals(307f, detailAvoid.startDp, 0.01f)
        assertEquals(0f, detailAvoid.endDp, 0.01f)
        assertEquals(277f, centered600.postHingeDetailWidthDp(masterDocked = false), 0.01f)

        val rightBiased = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(600f, 900f, listOf(AdaptiveFoldFeature(AdaptiveRect(330f, 0f, 360f, 900f), HingeOrientation.VERTICAL, HingeState.FLAT, true, true))),
        )
        val leftPick = rightBiased.resolveVerticalHingeAvoidanceInsets(68f, 592f)
        assertEquals(0f, leftPick.startDp, 0.01f)
        assertEquals(262f, leftPick.endDp, 0.01f)

        val posSep540 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(540f, 900f, listOf(AdaptiveFoldFeature(AdaptiveRect(265f, 0f, 275f, 900f), HingeOrientation.VERTICAL, HingeState.HALF_OPENED, true, false))),
        )
        val (posSepLeft, posSepRight) = posSep540.resolveVerticalHingeAvoidancePadding(0f, 540f, includeSeparating = true, basePadDp = 0f)
        assertEquals(275f, posSepLeft, 0.01f)
        assertEquals(0f, posSepRight, 0.01f)
        val posSepInsets = posSep540.resolveVerticalHingeAvoidanceInsets(0f, 540f)
        assertEquals(275f, posSepInsets.startDp, 0.01f)
        assertEquals(0f, posSepInsets.endDp, 0.01f)

        val zeroCrease540 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(540f, 900f, listOf(AdaptiveFoldFeature(AdaptiveRect(270f, 0f, 270f, 900f), HingeOrientation.VERTICAL, HingeState.HALF_OPENED, true, false))),
        )
        val zeroCreaseInsets = zeroCrease540.resolveVerticalHingeAvoidanceInsets(0f, 540f)
        assertEquals(0f, zeroCreaseInsets.startDp, 0.01f)
        assertEquals(0f, zeroCreaseInsets.endDp, 0.01f)
    }

    @Test
    fun escapePriorityHierarchyFollowsFullVisualZOrder() {
        assertTrue(EscapePriority.ROOT_MODAL > EscapePriority.MESSAGE_MENU)
        assertTrue(EscapePriority.MESSAGE_MENU > EscapePriority.MODAL_DIALOG)
        assertTrue(EscapePriority.MODAL_DIALOG > EscapePriority.FULL_SCREEN_OVERLAY)
        assertTrue(EscapePriority.FULL_SCREEN_OVERLAY > EscapePriority.SHEET)
        assertTrue(EscapePriority.SHEET > EscapePriority.OVERLAY_MASTER_SEARCH)
        assertTrue(EscapePriority.OVERLAY_MASTER_SEARCH > EscapePriority.OVERLAY_MASTER)
        assertTrue(EscapePriority.OVERLAY_MASTER > EscapePriority.MAP_DETAIL)
        assertTrue(EscapePriority.MAP_DETAIL > EscapePriority.MAP_OVERVIEW)
        assertTrue(EscapePriority.MAP_OVERVIEW > EscapePriority.DOCKED_INSPECTOR)
        assertTrue(EscapePriority.DOCKED_INSPECTOR > EscapePriority.SEARCH_OR_SELECTION)
    }

    @Test
    fun positiveWidthSeparatingFoldTriggersOverlayMasterClampingAndDetailAvoidanceWhileZeroWidthDoesNot() {
        // 800dp window with non-occluding positive-width separating fold [180..212]:
        // unsnapped master ([8..292]) intersects it -> prefersOverlayMasterWhenExpanded = true,
        // overlayMasterWidthDp clamps to 180 - 8 = 172dp, and detail avoidance clears [180..212].
        val ltrPosSep = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                widthDp = 800f,
                heightDp = 900f,
                folds = listOf(
                    AdaptiveFoldFeature(
                        bounds = AdaptiveRect(left = 180f, top = 0f, right = 212f, bottom = 900f),
                        orientation = HingeOrientation.VERTICAL,
                        state = HingeState.HALF_OPENED,
                        isSeparating = true,
                        isOccluding = false,
                    ),
                ),
                isRtl = false,
            ),
        )
        assertFalse(ltrPosSep.isMasterHingeSnapped)
        assertFalse(ltrPosSep.hasVerticalOcclusion)
        assertTrue(ltrPosSep.prefersOverlayMasterWhenExpanded)
        assertEquals(172f, ltrPosSep.overlayMasterWidthDp(), 0.01f)
        val ltrAvoid = ltrPosSep.detailPaneAvoidanceInsets(masterDocked = false)
        assertEquals(204f, ltrAvoid.startDp, 0.01f)
        assertEquals(0f, ltrAvoid.endDp, 0.01f)

        // Symmetric RTL case: positive-width separating fold [588..620] intersects RTL master [508..792].
        val rtlPosSep = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                widthDp = 800f,
                heightDp = 900f,
                folds = listOf(
                    AdaptiveFoldFeature(
                        bounds = AdaptiveRect(left = 588f, top = 0f, right = 620f, bottom = 900f),
                        orientation = HingeOrientation.VERTICAL,
                        state = HingeState.HALF_OPENED,
                        isSeparating = true,
                        isOccluding = false,
                    ),
                ),
                isRtl = true,
            ),
        )
        assertFalse(rtlPosSep.isMasterHingeSnapped)
        assertTrue(rtlPosSep.prefersOverlayMasterWhenExpanded)
        assertEquals(172f, rtlPosSep.overlayMasterWidthDp(), 0.01f)
        val rtlAvoid = rtlPosSep.detailPaneAvoidanceInsets(masterDocked = false)
        assertEquals(204f, rtlAvoid.startDp, 0.01f)
        assertEquals(0f, rtlAvoid.endDp, 0.01f)

        // Zero-width separating crease [190..190] (width == 0, unsnapped) does NOT force overlay master or detail avoidance.
        val zeroWidthCrease = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                widthDp = 800f,
                heightDp = 900f,
                folds = listOf(
                    AdaptiveFoldFeature(
                        bounds = AdaptiveRect(left = 190f, top = 0f, right = 190f, bottom = 900f),
                        orientation = HingeOrientation.VERTICAL,
                        state = HingeState.HALF_OPENED,
                        isSeparating = true,
                        isOccluding = false,
                    ),
                ),
            ),
        )
        assertFalse(zeroWidthCrease.prefersOverlayMasterWhenExpanded)
        assertEquals(284f, zeroWidthCrease.overlayMasterWidthDp(), 0.01f)
        val zeroAvoid = zeroWidthCrease.detailPaneAvoidanceInsets(masterDocked = false)
        assertEquals(0f, zeroAvoid.startDp, 0.01f)
        assertEquals(0f, zeroAvoid.endDp, 0.01f)
    }

    @Test
    fun positiveWidthSeparatingFoldSnapAddsFullHingeExtraSeamAndEnforces320dpRemainingDetail() {
        // 740dp window with positive-width non-occluding separating fold [350..382] (width = 32dp):
        // snappedMaster = 350 - 8 = 342dp, remainingDetail = 740 - 16 - 342 - 12 - 32 = 338dp >= 320dp.
        val separatingFold = AdaptiveFoldFeature(
            bounds = AdaptiveRect(left = 350f, top = 0f, right = 382f, bottom = 900f),
            orientation = HingeOrientation.VERTICAL,
            state = HingeState.HALF_OPENED,
            isSeparating = true,
            isOccluding = false,
        )
        val snapped = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(widthDp = 740f, heightDp = 900f, folds = listOf(separatingFold)),
        )
        assertTrue(snapped.isMasterHingeSnapped)
        assertEquals(342f, snapped.masterColumnWidthDp, 0.01f)
        assertEquals(32f, snapped.hingeExtraSeamDp, 0.01f)
        val detailSpan = snapped.detailPanePhysicalBoundsDp(masterDocked = true)
        assertEquals(394f, detailSpan.leftDp, 0.01f) // 382 + 12dp seam: never intrudes into [350..382]!
        assertEquals(338f, detailSpan.widthDp, 0.01f)

        // 712dp window with same [350..382] fold: after accounting for 32dp hingeWidth, remainingDetail = 310dp < 320dp
        // -> snap MUST be rejected instead of letting detail shrink under 320dp or intrude into the fold.
        val tooTight = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(widthDp = 712f, heightDp = 900f, folds = listOf(separatingFold)),
        )
        assertFalse(tooTight.isMasterHingeSnapped)
        assertEquals(0f, tooTight.hingeExtraSeamDp, 0.01f)
    }

    @Test
    fun overlayMasterPlacementShiftsPastStartEdgeHingeInLtrAndRtlAndClampsBeforeSecondHinge() {
        // 650x800dp LTR: detail span [8..642]; start-edge separating fold [8..28] shifts drawer start by 20dp.
        val ltrFold = AdaptiveFoldFeature(AdaptiveRect(8f, 0f, 28f, 800f), HingeOrientation.VERTICAL, HingeState.HALF_OPENED, true, false)
        val ltr = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(650f, 800f, folds = listOf(ltrFold), isRtl = false))
        val ltrPlacement = ltr.overlayMasterPlacementDp()
        assertEquals(20f, ltrPlacement.startOffsetDp, 0.01f)
        assertEquals(256f, ltrPlacement.widthDp, 0.01f)
        assertEquals(ltrPlacement.widthDp, ltr.overlayMasterWidthDp(), 0.01f)
        // With a second vertical fold at [180..196], drawer fits cleanly between 28 and 180 -> 152dp (144dp with 4dp pad).
        val secondFold = AdaptiveFoldFeature(AdaptiveRect(180f, 0f, 196f, 800f), HingeOrientation.VERTICAL, HingeState.FLAT, true, true)
        val ltrDual = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(650f, 800f, folds = listOf(ltrFold, secondFold), isRtl = false))
        val ltrDualPlacement = ltrDual.overlayMasterPlacementDp(basePadDp = 4f)
        assertEquals(24f, ltrDualPlacement.startOffsetDp, 0.01f)
        assertEquals(144f, ltrDualPlacement.widthDp, 0.01f)

        // Symmetric 650x800dp RTL: detail span [8..642]; logical start-edge fold [622..642] shifts start by 20dp.
        val rtlFold = AdaptiveFoldFeature(AdaptiveRect(622f, 0f, 642f, 800f), HingeOrientation.VERTICAL, HingeState.HALF_OPENED, true, false)
        val rtl = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(650f, 800f, folds = listOf(rtlFold), isRtl = true))
        val rtlPlacement = rtl.overlayMasterPlacementDp()
        assertEquals(20f, rtlPlacement.startOffsetDp, 0.01f)
        assertEquals(256f, rtlPlacement.widthDp, 0.01f)
        assertEquals(rtlPlacement.widthDp, rtl.overlayMasterWidthDp(), 0.01f)
    }

    @Test
    fun dualHingeSnappedMasterStillAvoidsSecondHingeInDetailWhileSingleHingeReturnsZero() {
        val hinge1 = AdaptiveFoldFeature(AdaptiveRect(348f, 0f, 368f, 800f), HingeOrientation.VERTICAL, HingeState.FLAT, true, true)
        val hinge2 = AdaptiveFoldFeature(AdaptiveRect(680f, 0f, 696f, 800f), HingeOrientation.VERTICAL, HingeState.HALF_OPENED, true, false)
        // Single-hinge snapped detail [380..712] starts past hinge1 and returns 0/0 naturally.
        val single = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(720f, 800f, folds = listOf(hinge1)))
        assertTrue(single.isMasterHingeSnapped)
        assertEquals(HorizontalClearInsetDp(0f, 0f), single.detailPaneAvoidanceInsets(masterDocked = true))
        // Dual-hinge tri-fold [1040x800]: master snaps to hinge1, detail [380..1032] still avoids hinge2 [680..696].
        val dual = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(1040f, 800f, folds = listOf(hinge1, hinge2)))
        assertTrue(dual.isMasterHingeSnapped)
        val dualAvoid = dual.detailPaneAvoidanceInsets(masterDocked = true)
        assertEquals(316f, dualAvoid.startDp, 0.01f)
        assertEquals(0f, dualAvoid.endDp, 0.01f)
    }

    @Test
    fun dualHingesIntersectingDetailSpanPickWidestContiguousSubSpanForAvoidanceAndInspectorEligibility() {
        // 1200x800 collapsed detail [8..1192] split by [380..400] & [800..820] -> [8..380]=372, [400..800]=400, [820..1192]=372.
        val h1 = AdaptiveFoldFeature(AdaptiveRect(380f, 0f, 400f, 800f), HingeOrientation.VERTICAL, HingeState.FLAT, true, true)
        val h2 = AdaptiveFoldFeature(AdaptiveRect(800f, 0f, 820f, 800f), HingeOrientation.VERTICAL, HingeState.HALF_OPENED, true, false)
        val triFold = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(1200f, 800f, folds = listOf(h1, h2)))
        val avoid = triFold.detailPaneAvoidanceInsets(masterDocked = false)
        assertEquals(392f, avoid.startDp, 0.01f)
        assertEquals(392f, avoid.endDp, 0.01f)
        assertEquals(400f, triFold.postHingeDetailWidthDp(masterDocked = false), 0.01f)
        assertFalse(triFold.supportsDockedInspector(masterVisible = false))

        // RTL mirrors physical left/right pads cleanly into logical start/end for the same middle span.
        val rtlTri = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(1200f, 800f, folds = listOf(h1, h2), isRtl = true))
        val rtlAvoid = rtlTri.detailPaneAvoidanceInsets(masterDocked = false)
        assertEquals(392f, rtlAvoid.startDp, 0.01f)
        assertEquals(392f, rtlAvoid.endDp, 0.01f)
        assertEquals(400f, rtlTri.postHingeDetailWidthDp(masterDocked = false), 0.01f)

        // When one contiguous unobstructed sub-span reaches >= 760dp, docked inspector is permitted.
        val leftH1 = AdaptiveFoldFeature(AdaptiveRect(200f, 0f, 216f, 800f), HingeOrientation.VERTICAL, HingeState.FLAT, true, true)
        val leftH2 = AdaptiveFoldFeature(AdaptiveRect(400f, 0f, 416f, 800f), HingeOrientation.VERTICAL, HingeState.HALF_OPENED, true, false)
        val wideRight = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(1440f, 800f, folds = listOf(leftH1, leftH2)))
        assertEquals(1016f, wideRight.postHingeDetailWidthDp(masterDocked = false), 0.01f)
        assertTrue(wideRight.supportsDockedInspector(masterVisible = false))
        assertEquals(HorizontalClearInsetDp(408f, 0f), wideRight.detailPaneAvoidanceInsets(masterDocked = false))

        // Landscape side navigation bar inset (e.g. 48dp trailing nav bar) subtracts from detail width.
        val sideNav = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(1100f, 800f, horizontalSafeInsetDp = 48f, leadingSafeInsetDp = 0f, trailingSafeInsetDp = 48f),
        )
        assertEquals(740f, sideNav.postHingeDetailWidthDp(masterDocked = true), 0.01f)
        assertFalse(sideNav.supportsDockedInspector(masterVisible = true))
    }

    @Test
    fun preClassifiedMultiOcclusionPreservesAllVerticalOcclusionsAndBlocksSnapAcrossEarlierPhysicalHinge() {
        // Two positive-width vertical occlusions (isSeparating=false) + one horizontal fold:
        // both occlusions survive in verticalOcclusionRectsDp (neither dropped via maxByOrNull)
        // and includeSeparating=false still avoids BOTH [300..316] and [700..724]!
        val occ1 = AdaptiveFoldFeature(AdaptiveRect(300f, 0f, 316f, 800f), HingeOrientation.VERTICAL, HingeState.FLAT, false, true)
        val occ2 = AdaptiveFoldFeature(AdaptiveRect(700f, 0f, 724f, 800f), HingeOrientation.VERTICAL, HingeState.FLAT, false, true)
        val horiz = AdaptiveFoldFeature(AdaptiveRect(0f, 390f, 1100f, 410f), HingeOrientation.HORIZONTAL, HingeState.HALF_OPENED, true, false)
        val m = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(1100f, 800f, folds = listOf(occ1, occ2, horiz)))
        assertEquals(listOf(occ1.bounds, occ2.bounds), m.verticalOcclusionRectsDp)
        assertTrue(m.verticalSeparatingRectsDp.isEmpty())
        assertEquals(listOf(horiz.bounds), m.horizontalSeparatingRectsDp)
        assertEquals(occ2.bounds, m.verticalOcclusionBoundsDp)
        val (leftPad, rightPad) = m.resolveVerticalHingeAvoidancePadding(0f, 1100f, includeSeparating = false)
        // Spans: [0..300]=300, [316..700]=384, [724..1100]=376 -> picks middle [316..700] avoiding BOTH occlusions!
        assertEquals(316f, leftPad, 0.01f)
        assertEquals(400f, rightPad, 0.01f)

        // LTR: earlier physical hinge [180..200] (too narrow to snap: 112dp < 220dp) intersects master span [68..368]
        // for candidate hinge2 [368..388] -> snap MUST be rejected and overlay master enabled!
        val earlyLtr = AdaptiveFoldFeature(AdaptiveRect(180f, 0f, 200f, 800f), HingeOrientation.VERTICAL, HingeState.FLAT, true, true)
        val secondLtr = AdaptiveFoldFeature(AdaptiveRect(368f, 0f, 388f, 800f), HingeOrientation.VERTICAL, HingeState.HALF_OPENED, true, false)
        val ltrBlocked = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(1040f, 800f, folds = listOf(earlyLtr, secondLtr), isRtl = false))
        assertFalse(ltrBlocked.isMasterHingeSnapped)
        assertTrue(ltrBlocked.prefersOverlayMasterWhenExpanded)

        // Symmetric RTL: earlier physical hinge [840..860] intersects RTL master span [672..972] for candidate [652..672].
        val earlyRtl = AdaptiveFoldFeature(AdaptiveRect(840f, 0f, 860f, 800f), HingeOrientation.VERTICAL, HingeState.FLAT, true, true)
        val secondRtl = AdaptiveFoldFeature(AdaptiveRect(652f, 0f, 672f, 800f), HingeOrientation.VERTICAL, HingeState.HALF_OPENED, true, false)
        val rtlBlocked = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(1040f, 800f, folds = listOf(earlyRtl, secondRtl), isRtl = true))
        assertFalse(rtlBlocked.isMasterHingeSnapped)
        assertTrue(rtlBlocked.prefersOverlayMasterWhenExpanded)
    }

    @Test
    fun zeroRailWidthDetailPaneSpansFullEdgeToEdgeWhenMasterCollapsedInLtrAndRtl() {
        val ltr = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(widthDp = 1000f, heightDp = 800f, leadingSafeInsetDp = 16f, trailingSafeInsetDp = 8f, isRtl = false),
        )
        assertEquals(HorizontalSpanDp(24f, 984f), ltr.detailPanePhysicalBoundsDp(masterDocked = false))
        assertEquals(HorizontalSpanDp(320f, 984f), ltr.detailPanePhysicalBoundsDp(masterDocked = true))

        val rtl = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(widthDp = 1000f, heightDp = 800f, leadingSafeInsetDp = 16f, trailingSafeInsetDp = 8f, isRtl = true),
        )
        assertEquals(HorizontalSpanDp(16f, 976f), rtl.detailPanePhysicalBoundsDp(masterDocked = false))
        assertEquals(HorizontalSpanDp(16f, 680f), rtl.detailPanePhysicalBoundsDp(masterDocked = true))
    }
}
