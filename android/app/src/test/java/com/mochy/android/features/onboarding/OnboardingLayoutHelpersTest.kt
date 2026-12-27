package com.mochy.android.features.onboarding

import com.mochy.android.domain.layout.AdaptiveFoldFeature
import com.mochy.android.domain.layout.AdaptiveLayoutCalculator
import com.mochy.android.domain.layout.AdaptiveLayoutInput
import com.mochy.android.domain.layout.AdaptiveRect
import com.mochy.android.domain.layout.HingeOrientation
import com.mochy.android.domain.layout.HingeState
import org.junit.Assert.assertEquals
import org.junit.Test

class OnboardingLayoutHelpersTest {

    @Test
    fun unifiedVerticalHingeAvoidanceSteersLoginCardIntoWiderSide() {
        val symmetricMetrics = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                widthDp = 720f,
                heightDp = 900f,
                folds = listOf(
                    AdaptiveFoldFeature(
                        bounds = AdaptiveRect(left = 348f, top = 0f, right = 372f, bottom = 900f),
                        orientation = HingeOrientation.VERTICAL,
                        state = HingeState.FLAT,
                        isSeparating = true,
                        isOccluding = true,
                    ),
                ),
            ),
        )
        val (symLeft, symRight) = symmetricMetrics.resolveVerticalHingeAvoidancePadding(
            containerLeftInWindowDp = 0f,
            containerRightInWindowDp = 720f,
            includeSeparating = true,
            basePadDp = 0f,
        )
        assertEquals(372f, symLeft, 0.01f)
        assertEquals(0f, symRight, 0.01f)

        val leftWiderMetrics = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                widthDp = 720f,
                heightDp = 900f,
                folds = listOf(
                    AdaptiveFoldFeature(
                        bounds = AdaptiveRect(left = 440f, top = 0f, right = 460f, bottom = 900f),
                        orientation = HingeOrientation.VERTICAL,
                        state = HingeState.FLAT,
                        isSeparating = true,
                        isOccluding = true,
                    ),
                ),
            ),
        )
        val (leftWiderLeft, leftWiderRight) = leftWiderMetrics.resolveVerticalHingeAvoidancePadding(
            containerLeftInWindowDp = 0f,
            containerRightInWindowDp = 720f,
            includeSeparating = true,
            basePadDp = 0f,
        )
        assertEquals(0f, leftWiderLeft, 0.01f)
        assertEquals(280f, leftWiderRight, 0.01f)
    }
}
