package com.mochy.android.features.chat.transcript

import com.mochy.android.domain.layout.AdaptiveRect
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class MessageMenuPlacementTest {

    @Test
    fun `places menu above anchor when enough vertical space exists`() {
        val placement = computeMessageMenuPlacement(
            anchorX = 500f,
            anchorY = 600f,
            overlayWidthPx = 1080f,
            overlayHeightPx = 2200f,
            panelWidthPx = 300f,
            panelHeightPx = 180f,
            minTopPx = 120f,
            edgePadPx = 32f,
            gapPx = 48f,
            arrowWidthPx = 24f,
            arrowHeightPx = 12f,
        )
        assertTrue(placement.placeAbove)
        assertEquals(350f, placement.panelLeftPx, 0.001f)
        assertEquals(372f, placement.panelTopPx, 0.001f)
        assertEquals(500f, placement.arrowCenterXPx, 0.001f)
        assertEquals(552f, placement.arrowTopPx, 0.001f)
        assertEquals(1f, placement.pivotY, 0.001f)
    }

    @Test
    fun `flips menu below anchor near status bar and clamps horizontally`() {
        val placement = computeMessageMenuPlacement(
            anchorX = 20f,
            anchorY = 180f,
            overlayWidthPx = 1080f,
            overlayHeightPx = 2200f,
            panelWidthPx = 420f,
            panelHeightPx = 240f,
            minTopPx = 120f,
            edgePadPx = 32f,
            gapPx = 48f,
            arrowWidthPx = 24f,
            arrowHeightPx = 12f,
        )
        assertFalse(placement.placeAbove)
        assertEquals(32f, placement.panelLeftPx, 0.001f)
        assertEquals(228f, placement.panelTopPx, 0.001f)
        assertEquals(56f, placement.arrowCenterXPx, 0.001f)
        assertEquals(216f, placement.arrowTopPx, 0.001f)
        assertEquals(0f, placement.pivotY, 0.001f)
        assertTrue(placement.pivotX in 0.1f..0.9f)
    }

    @Test
    fun `wraps five actions onto two rows on ultra-narrow cover widths without clipping`() {
        assertEquals(3, resolveMessageMenuColumnsPerRow(itemCount = 5, maxPanelWidthDp = 216f))
        assertEquals(3, resolveMessageMenuColumnsPerRow(itemCount = 5, maxPanelWidthDp = 232f))
        assertEquals(5, resolveMessageMenuColumnsPerRow(itemCount = 5, maxPanelWidthDp = 380f))
        assertEquals(4, resolveMessageMenuColumnsPerRow(itemCount = 7, maxPanelWidthDp = 380f))
    }

    @Test
    fun `bounds 7-action menu to anchor-side unobstructed hinge width on 480dp foldable without crossing hinge`() {
        val verticalHinge = AdaptiveRect(left = 232f, top = 0f, right = 248f, bottom = 800f)
        val edgePadDp = 16f
        val foldClearanceDp = 12f
        val maxPanelWidthDp = resolveMessageMenuMaxPanelWidthDp(
            overlayWidthDp = 480f,
            edgePadDp = edgePadDp,
            anchorXDp = 180f,
            verticalFoldsDp = listOf(verticalHinge),
            foldClearanceDp = foldClearanceDp,
            minPanelWidthDp = 64f,
        )
        assertEquals(204f, maxPanelWidthDp, 0.01f)

        val cols = resolveMessageMenuColumnsPerRow(
            itemCount = 7,
            maxPanelWidthDp = maxPanelWidthDp,
            tileMinWidthDp = 56f,
            tileGapDp = 2f,
            panelPaddingDp = 4f,
        )
        assertEquals(3, cols)
        val panelWidthDp = cols * 56f + (cols - 1) * 2f + 8f
        assertTrue(panelWidthDp <= maxPanelWidthDp)

        val leftBase = computeMessageMenuPlacement(
            anchorX = 180f,
            anchorY = 400f,
            overlayWidthPx = 480f,
            overlayHeightPx = 800f,
            panelWidthPx = panelWidthDp,
            panelHeightPx = 156f,
            minTopPx = 40f,
            edgePadPx = edgePadDp,
            gapPx = 24f,
            arrowWidthPx = 12f,
            arrowHeightPx = 6f,
        )
        val leftAdjusted = adjustMenuPlacementForFolds(
            base = leftBase,
            folds = listOf(verticalHinge),
            anchorX = 180f,
            anchorY = 400f,
            overlayWidthPx = 480f,
            overlayHeightPx = 800f,
            panelWidthPx = panelWidthDp,
            panelHeightPx = 156f,
            minTopPx = 40f,
            edgePadPx = edgePadDp,
            foldClearancePx = foldClearanceDp,
            arrowWidthPx = 12f,
            arrowHeightPx = 6f,
        )
        assertTrue(
            "Left-side menu must stay completely left of hinge clearance",
            leftAdjusted.panelLeftPx + panelWidthDp <= verticalHinge.left - foldClearanceDp + 0.01f,
        )

        val rightBase = computeMessageMenuPlacement(
            anchorX = 300f,
            anchorY = 400f,
            overlayWidthPx = 480f,
            overlayHeightPx = 800f,
            panelWidthPx = panelWidthDp,
            panelHeightPx = 156f,
            minTopPx = 40f,
            edgePadPx = edgePadDp,
            gapPx = 24f,
            arrowWidthPx = 12f,
            arrowHeightPx = 6f,
        )
        val rightAdjusted = adjustMenuPlacementForFolds(
            base = rightBase,
            folds = listOf(verticalHinge),
            anchorX = 300f,
            anchorY = 400f,
            overlayWidthPx = 480f,
            overlayHeightPx = 800f,
            panelWidthPx = panelWidthDp,
            panelHeightPx = 156f,
            minTopPx = 40f,
            edgePadPx = edgePadDp,
            foldClearancePx = foldClearanceDp,
            arrowWidthPx = 12f,
            arrowHeightPx = 6f,
        )
        assertTrue(
            "Right-side menu must stay completely right of hinge clearance",
            rightAdjusted.panelLeftPx >= verticalHinge.right + foldClearanceDp - 0.01f,
        )
    }

    @Test
    fun `caps single-column menu card height to safe viewport span on short viewports`() {
        val maxHeightDp = resolveMessageMenuMaxPanelHeightDp(
            overlayHeightDp = 360f,
            minTopDp = 36f,
            edgePadDp = 12f,
            minPanelHeightDp = 56f,
        )
        assertEquals(312f, maxHeightDp, 0.01f)

        // Seven single-column tiles (~356dp natural height) get capped to 312dp so verticalScroll keeps all items reachable.
        val cappedPlacement = computeMessageMenuPlacement(
            anchorX = 120f,
            anchorY = 180f,
            overlayWidthPx = 240f,
            overlayHeightPx = 360f,
            panelWidthPx = 64f,
            panelHeightPx = maxHeightDp,
            minTopPx = 36f,
            edgePadPx = 12f,
            gapPx = 16f,
            arrowWidthPx = 12f,
            arrowHeightPx = 6f,
        )
        assertTrue(cappedPlacement.panelTopPx >= 36f - 0.01f)
        assertTrue(cappedPlacement.panelTopPx + maxHeightDp <= 360f - 12f + 0.01f)

        // Extremely short viewport clamps safely to minPanelHeightDp without negative bounds.
        assertEquals(
            56f,
            resolveMessageMenuMaxPanelHeightDp(
                overlayHeightDp = 80f,
                minTopDp = 40f,
                edgePadDp = 12f,
                minPanelHeightDp = 56f,
            ),
            0.01f,
        )
    }
}
