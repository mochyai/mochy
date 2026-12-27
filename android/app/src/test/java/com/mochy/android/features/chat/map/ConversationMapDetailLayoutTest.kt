package com.mochy.android.features.chat.map

import com.mochy.android.designsystem.components.TabletopPanePlacement
import com.mochy.android.designsystem.components.TabletopPaneTarget
import com.mochy.android.domain.layout.AdaptiveFoldFeature
import com.mochy.android.domain.layout.AdaptiveLayoutCalculator
import com.mochy.android.domain.layout.AdaptiveLayoutInput
import com.mochy.android.domain.layout.AdaptiveRect
import com.mochy.android.domain.layout.HingeOrientation
import com.mochy.android.domain.layout.HingeState
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class ConversationMapDetailLayoutTest {

    @Test
    fun resolveMapDetailTabletopLayoutClampsStrictlyWithoutForcedMinimum() {
        val tightLower = resolveMapDetailTabletopLayout(
            placement = TabletopPanePlacement(
                target = TabletopPaneTarget.LOWER,
                containerTopPadDp = 340f,
                containerBottomPadDp = 0f,
                maxContentHeightDp = 92f,
            ),
            topChromeClearanceDp = 60f,
        )
        assertEquals(TabletopPaneTarget.LOWER, tightLower.target)
        assertEquals(340f, tightLower.topPadDp, 0.01f)
        assertEquals(92f, tightLower.maxHeightDp ?: -1f, 0.01f)

        val upperFallback = resolveMapDetailTabletopLayout(
            placement = TabletopPanePlacement(
                target = TabletopPaneTarget.UPPER,
                containerTopPadDp = 0f,
                containerBottomPadDp = 300f,
                maxContentHeightDp = 260f,
            ),
            topChromeClearanceDp = 60f,
        )
        assertEquals(TabletopPaneTarget.UPPER, upperFallback.target)
        assertEquals(60f, upperFallback.topPadDp, 0.01f)
        assertEquals(300f, upperFallback.bottomPadDp, 0.01f)
        assertEquals(200f, upperFallback.maxHeightDp ?: -1f, 0.01f)

        val flat = resolveMapDetailTabletopLayout(
            placement = TabletopPanePlacement(target = TabletopPaneTarget.FULL),
            topChromeClearanceDp = 60f,
        )
        assertNull(flat.maxHeightDp)
    }

    @Test
    fun unifiedVerticalHingeAvoidanceReturnsPhysicalLeftRightInsetsForMapDetail() {
        val metrics = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                widthDp = 720f,
                heightDp = 900f,
                folds = listOf(
                    AdaptiveFoldFeature(
                        bounds = AdaptiveRect(left = 348f, top = 0f, right = 372f, bottom = 900f),
                        orientation = HingeOrientation.VERTICAL,
                        state = HingeState.FLAT,
                        isSeparating = true,
                        isOccluding = false,
                    ),
                ),
            ),
        )
        val (leftPad, rightPad) = metrics.resolveVerticalHingeAvoidancePadding(
            containerLeftInWindowDp = 0f,
            containerRightInWindowDp = 720f,
            includeSeparating = true,
            basePadDp = 12f,
        )
        assertEquals(384f, leftPad, 0.01f)
        assertEquals(12f, rightPad, 0.01f)
    }
}
