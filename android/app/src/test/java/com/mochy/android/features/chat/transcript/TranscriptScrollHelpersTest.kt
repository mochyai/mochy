package com.mochy.android.features.chat.transcript

import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.MessageRole
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class TranscriptScrollHelpersTest {

    @Test
    fun `canAutoFollowBottom gates IME and growth following on a single guard`() {
        assertTrue(canAutoFollowBottom(isFollowingBottom = true, isExplicitScrollInFlight = false, totalItemsCount = 5))
        assertFalse(canAutoFollowBottom(isFollowingBottom = false, isExplicitScrollInFlight = false, totalItemsCount = 5))
        assertFalse(canAutoFollowBottom(isFollowingBottom = true, isExplicitScrollInFlight = true, totalItemsCount = 5))
        assertFalse(canAutoFollowBottom(isFollowingBottom = true, isExplicitScrollInFlight = false, totalItemsCount = 0))
    }

    @Test
    fun `resolveOverflowFollowAction falls back to scrollToBottomEdge on NaN`() {
        val action = resolveOverflowFollowAction(
            isFollowingBottom = true,
            isScrollInProgress = false,
            isExplicitScrollInFlight = false,
            totalItemsCount = 12,
            overflowPx = Float.NaN,
        )
        assertEquals(OverflowFollowAction.SCROLL_TO_BOTTOM_EDGE, action)
    }

    @Test
    fun `resolveOverflowFollowAction pauses during user drag or explicit back-to-bottom animation`() {
        assertEquals(
            OverflowFollowAction.NONE,
            resolveOverflowFollowAction(
                isFollowingBottom = true,
                isScrollInProgress = true,
                isExplicitScrollInFlight = false,
                totalItemsCount = 5,
                overflowPx = 120f,
            ),
        )
        assertEquals(
            OverflowFollowAction.NONE,
            resolveOverflowFollowAction(
                isFollowingBottom = true,
                isScrollInProgress = false,
                isExplicitScrollInFlight = true,
                totalItemsCount = 5,
                overflowPx = Float.NaN,
            ),
        )
        assertEquals(
            OverflowFollowAction.NONE,
            resolveOverflowFollowAction(
                isFollowingBottom = false,
                isScrollInProgress = false,
                isExplicitScrollInFlight = false,
                totalItemsCount = 5,
                overflowPx = 40f,
            ),
        )
        assertEquals(
            OverflowFollowAction.NONE,
            resolveOverflowFollowAction(
                isFollowingBottom = true,
                isScrollInProgress = false,
                isExplicitScrollInFlight = false,
                totalItemsCount = 0,
                overflowPx = Float.NaN,
            ),
        )
    }

    @Test
    fun `resolveOverflowFollowAction scrolls by delta only above epsilon`() {
        assertEquals(
            OverflowFollowAction.NONE,
            resolveOverflowFollowAction(true, false, false, 3, 0.5f),
        )
        assertEquals(
            OverflowFollowAction.SCROLL_BY_DELTA,
            resolveOverflowFollowAction(true, false, false, 3, 1.5f),
        )
    }

    @Test
    fun `clampRawScrollDelta respects forward and backward availability`() {
        assertEquals(40f, clampRawScrollDelta(100f, availableForwardPx = 40f, availableBackwardPx = 200f), 0.001f)
        assertEquals(0f, clampRawScrollDelta(100f, availableForwardPx = -10f, availableBackwardPx = 200f), 0.001f)
        assertEquals(-25f, clampRawScrollDelta(-80f, availableForwardPx = 200f, availableBackwardPx = 25f), 0.001f)
        assertEquals(0f, clampRawScrollDelta(-80f, availableForwardPx = 200f, availableBackwardPx = -5f), 0.001f)
        assertEquals(0f, clampRawScrollDelta(0f, availableForwardPx = 50f, availableBackwardPx = 50f), 0.001f)
    }

    @Test
    fun `ImeDeltaReconciler never double-applies inset delta followed by trailing viewport shrink`() {
        val reconciler = ImeDeltaReconciler(initialInsetBottomPx = 0, initialViewportHeightPx = 1000)

        val step1 = reconciler.onMetricsChanged(insetBottomPx = 100, viewportHeightPx = 1000)
        assertEquals(100, step1.deltaPx)
        assertEquals(true, step1.fromInsetAhead)
        reconciler.commitApplied(step1, appliedPx = 100)

        val step2 = reconciler.onMetricsChanged(insetBottomPx = 100, viewportHeightPx = 900)
        assertEquals(0, step2.deltaPx)
        assertEquals(0, reconciler.pendingInsetDeltaPx)
    }

    @Test
    fun `ImeDeltaReconciler absorbs partial progressive viewport catch-up without bouncing backward`() {
        val reconciler = ImeDeltaReconciler(initialInsetBottomPx = 0, initialViewportHeightPx = 1000)

        val f1 = reconciler.onMetricsChanged(insetBottomPx = 100, viewportHeightPx = 1000)
        assertEquals(100, f1.deltaPx)
        reconciler.commitApplied(f1, appliedPx = 100)

        val f2 = reconciler.onMetricsChanged(insetBottomPx = 200, viewportHeightPx = 950)
        assertEquals(100, f2.deltaPx)
        assertEquals(true, f2.fromInsetAhead)
        assertEquals(0, f2.viewportBackedPx)
        assertEquals(50, reconciler.pendingInsetDeltaPx)
        reconciler.commitApplied(f2, appliedPx = 100)
        assertEquals(150, reconciler.pendingInsetDeltaPx)

        val f3 = reconciler.onMetricsChanged(insetBottomPx = 200, viewportHeightPx = 800)
        assertEquals(0, f3.deltaPx)
        assertEquals(0, reconciler.pendingInsetDeltaPx)
    }

    @Test
    fun `ImeDeltaReconciler does not suppress viewport shrink when inset-ahead delta was clamped to zero`() {
        val reconciler = ImeDeltaReconciler(initialInsetBottomPx = 0, initialViewportHeightPx = 1000)

        val f1 = reconciler.onMetricsChanged(insetBottomPx = 120, viewportHeightPx = 1000)
        assertEquals(120, f1.deltaPx)
        reconciler.commitApplied(f1, appliedPx = 0)

        val f2 = reconciler.onMetricsChanged(insetBottomPx = 120, viewportHeightPx = 880)
        assertEquals(120, f2.deltaPx)
        assertEquals(0, reconciler.pendingInsetDeltaPx)
    }

    @Test
    fun `ImeDeltaReconciler handles pure composer resize and reset`() {
        val reconciler = ImeDeltaReconciler(initialInsetBottomPx = 300, initialViewportHeightPx = 700)

        val resize = reconciler.onMetricsChanged(insetBottomPx = 300, viewportHeightPx = 640)
        assertEquals(60, resize.deltaPx)
        assertEquals(false, resize.fromInsetAhead)

        val ahead = reconciler.onMetricsChanged(insetBottomPx = 360, viewportHeightPx = 640)
        reconciler.commitApplied(ahead, appliedPx = 60)
        assertEquals(60, reconciler.pendingInsetDeltaPx)

        reconciler.reset(insetBottomPx = 0, viewportHeightPx = 1000)
        assertEquals(0, reconciler.pendingInsetDeltaPx)
        assertEquals(-50, reconciler.onMetricsChanged(insetBottomPx = 0, viewportHeightPx = 1050).deltaPx)
    }

    @Test
    fun `ImeDeltaReconciler handles opposite-direction reversal cleanly`() {
        val reconciler = ImeDeltaReconciler(initialInsetBottomPx = 0, initialViewportHeightPx = 1000)

        val f1 = reconciler.onMetricsChanged(insetBottomPx = 100, viewportHeightPx = 1000)
        reconciler.commitApplied(f1, appliedPx = 100)

        val f2 = reconciler.onMetricsChanged(insetBottomPx = 0, viewportHeightPx = 1050)
        assertEquals(-150, f2.deltaPx)
        assertEquals(0, reconciler.pendingInsetDeltaPx)
    }

    @Test
    fun `SingleScrollJobSlot cancels prior job on cancel and ignores superseded finally`() = runTest {
        val slot = SingleScrollJobSlot()
        val states = ArrayList<Boolean>()

        val first = slot.launchIn(this, onStateChange = { states.add(it) }) {
            awaitCancellation()
        }
        runCurrent()
        assertTrue(first.isActive)
        assertEquals(listOf(true), states)

        val second = slot.launchIn(this, onStateChange = { states.add(it) }) {
            awaitCancellation()
        }
        runCurrent()
        assertTrue(first.isCancelled)
        assertTrue(second.isActive)
        // First job's cancellation must not emit false while second is still running.
        assertEquals(listOf(true, true), states)

        slot.cancel()
        runCurrent()
        assertTrue(second.isCancelled)
    }

    @Test
    fun `SingleScrollJobSlot clears in-flight state on normal completion`() = runTest {
        val slot = SingleScrollJobSlot()
        val states = ArrayList<Boolean>()

        slot.launchIn(this, onStateChange = { states.add(it) }) { }
        runCurrent()
        assertEquals(listOf(true, false), states)
    }

    @Test
    fun `TranscriptUnreadTracker counts messages appended while away using persisted tail id`() {
        fun msg(id: String, seq: Long) = ChatMessage(
            id = id,
            seqNo = seq,
            branchId = "br_1",
            role = MessageRole.ASSISTANT,
            parts = listOf(MessagePart.Text(id)),
        )

        val m1 = msg("m1", 1L)
        val m2 = msg("m2", 2L)
        val m3 = msg("m3", 3L)
        val m4 = msg("m4", 4L)

        val tracker = TranscriptUnreadTracker(
            initialMessages = listOf(m1, m2, m3, m4),
            initialObservedTailMessageId = "m2",
        )
        assertEquals("m2", tracker.lastObservedTailMessageId)
        assertEquals(0, tracker.observe(emptyList()))
        assertEquals("m2", tracker.lastObservedTailMessageId)

        assertEquals(2, tracker.observe(listOf(m1, m2, m3, m4)))
        assertEquals("m4", tracker.lastObservedTailMessageId)
        assertEquals(0, tracker.observe(listOf(m1, m2, m3, m4)))
    }
}
