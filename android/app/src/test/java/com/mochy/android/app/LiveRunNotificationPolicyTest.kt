package com.mochy.android.app

import com.mochy.android.domain.chat.RunPhase
import com.mochy.android.domain.workspace.LiveRunNotificationPhase
import com.mochy.android.domain.workspace.LiveRunNotificationState
import com.mochy.android.domain.workspace.PushDeepLinkPayload
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class LiveRunNotificationPolicyTest {

    @Test
    fun mapsAllNineRunPhasesIntoSevenNotificationPhases() {
        assertNull(LiveRunNotificationPolicy.mapRunPhase(RunPhase.IDLE))
        assertEquals(LiveRunNotificationPhase.THINKING, LiveRunNotificationPolicy.mapRunPhase(RunPhase.THINKING))
        assertEquals(LiveRunNotificationPhase.RUNNING_TOOL, LiveRunNotificationPolicy.mapRunPhase(RunPhase.RUNNING_TOOL))
        assertEquals(LiveRunNotificationPhase.RESPONDING, LiveRunNotificationPolicy.mapRunPhase(RunPhase.STREAMING))
        assertEquals(LiveRunNotificationPhase.WAITING_QUESTION, LiveRunNotificationPolicy.mapRunPhase(RunPhase.WAITING_QUESTION))
        assertEquals(LiveRunNotificationPhase.SUCCEEDED, LiveRunNotificationPolicy.mapRunPhase(RunPhase.SUCCEEDED))
        assertEquals(LiveRunNotificationPhase.FAILED, LiveRunNotificationPolicy.mapRunPhase(RunPhase.FAILED))
        assertEquals(LiveRunNotificationPhase.CANCELLED, LiveRunNotificationPolicy.mapRunPhase(RunPhase.CANCELLED))
        assertEquals(LiveRunNotificationPhase.CANCELLED, LiveRunNotificationPolicy.mapRunPhase(RunPhase.INTERRUPTED))
    }

    @Test
    fun progressSpecCoversAllSevenPhasesWithAndWithoutPlanSteps() {
        val phases = LiveRunNotificationPhase.entries
        for (phase in phases) {
            val freeStreamState = sampleState(phase = phase)
            val freeSpec = LiveRunNotificationPolicy.computeProgressSpec(freeStreamState)
            if (phase == LiveRunNotificationPhase.CANCELLED) {
                assertTrue(freeSpec.segments.isEmpty())
                assertEquals(0, freeSpec.progressPercent)
            } else {
                assertEquals(100, freeSpec.segments.sumOf { it.length })
                assertTrue(freeSpec.progressPercent in 1..100)
            }
        }

        val thinkingFree = LiveRunNotificationPolicy.computeProgressSpec(sampleState(LiveRunNotificationPhase.THINKING))
        assertTrue(thinkingFree.indeterminate)

        val thinkingPlanned = LiveRunNotificationPolicy.computeProgressSpec(
            sampleState(LiveRunNotificationPhase.THINKING, completedPlanSteps = 2, totalPlanSteps = 4),
        )
        assertFalse(thinkingPlanned.indeterminate)
        assertEquals(50, thinkingPlanned.progressPercent)

        val succeededSpec = LiveRunNotificationPolicy.computeProgressSpec(sampleState(LiveRunNotificationPhase.SUCCEEDED))
        assertEquals(100, succeededSpec.progressPercent)
        assertFalse(succeededSpec.indeterminate)
        assertEquals(1, succeededSpec.segments.size)
    }

    @Test
    fun cancelledInterruptedAndSubagentRunsNeverPostNotificationsOrAlerts() {
        val cancelledState = sampleState(phase = LiveRunNotificationPhase.CANCELLED)
        assertTrue(LiveRunNotificationPolicy.shouldCancelNotification(cancelledState.phase, cancelledState.isSubagentBranch))
        assertFalse(LiveRunNotificationPolicy.shouldPostOngoingLiveUpdate(cancelledState))
        assertFalse(
            LiveRunNotificationPolicy.shouldPostAlert(
                state = cancelledState,
                isAppInForeground = false,
                activeForegroundBranchId = null,
            ),
        )

        val subagentSucceeded = sampleState(phase = LiveRunNotificationPhase.SUCCEEDED, isSubagentBranch = true)
        assertTrue(LiveRunNotificationPolicy.shouldCancelNotification(subagentSucceeded.phase, subagentSucceeded.isSubagentBranch))
        assertFalse(
            LiveRunNotificationPolicy.shouldPostAlert(
                state = subagentSucceeded,
                isAppInForeground = false,
                activeForegroundBranchId = null,
            ),
        )
    }

    @Test
    fun foregroundSameBranchSuppressesAlertsOneHundredPercent() {
        val alertPhases = listOf(
            LiveRunNotificationPhase.WAITING_QUESTION,
            LiveRunNotificationPhase.SUCCEEDED,
            LiveRunNotificationPhase.FAILED,
        )
        for (phase in alertPhases) {
            val state = sampleState(branchId = "br_active", phase = phase)

            // Same branch watched in foreground -> strictly suppressed
            assertFalse(
                "Expected foreground same-branch alert suppression for $phase",
                LiveRunNotificationPolicy.shouldPostAlert(
                    state = state,
                    isAppInForeground = true,
                    activeForegroundBranchId = "br_active",
                    isOverlayBlockingChat = false,
                ),
            )

            // Watching another branch in foreground -> alert allowed
            assertTrue(
                "Expected alert when watching a different branch for $phase",
                LiveRunNotificationPolicy.shouldPostAlert(
                    state = state,
                    isAppInForeground = true,
                    activeForegroundBranchId = "br_other",
                    isOverlayBlockingChat = false,
                ),
            )

            // Same branch while app is backgrounded -> alert allowed
            assertTrue(
                "Expected alert when app is in background for $phase",
                LiveRunNotificationPolicy.shouldPostAlert(
                    state = state,
                    isAppInForeground = false,
                    activeForegroundBranchId = "br_active",
                    isOverlayBlockingChat = false,
                ),
            )

            // Same branch in foreground but covered by a full-screen overlay -> alert allowed
            assertTrue(
                "Expected alert when full-screen overlay covers chat for $phase",
                LiveRunNotificationPolicy.shouldPostAlert(
                    state = state,
                    isAppInForeground = true,
                    activeForegroundBranchId = "br_active",
                    isOverlayBlockingChat = true,
                ),
            )
        }

        // Ongoing non-alertable phases never post heads-up alerts even in background
        for (quietPhase in listOf(
            LiveRunNotificationPhase.THINKING,
            LiveRunNotificationPhase.RUNNING_TOOL,
            LiveRunNotificationPhase.RESPONDING,
        )) {
            assertFalse(
                LiveRunNotificationPolicy.shouldPostAlert(
                    state = sampleState(phase = quietPhase),
                    isAppInForeground = false,
                    activeForegroundBranchId = null,
                ),
            )
        }
    }

    @Test
    fun pushPayloadParsingAndForegroundSuppressionPolicy() {
        val parsed = MochyPushMessagingService.parsePushPayload(
            mapOf(
                "mochy.branch_id" to "br_push_1",
                "mochy.run_id" to "run_77",
                "mochy.kind" to "waiting_question",
                "title" to "需要确认",
                "body" to "是否允许挂载本地目录？",
            ),
        )
        assertNotNull(parsed)
        assertEquals("br_push_1", parsed!!.deepLink.branchId)
        assertEquals("run_77", parsed.deepLink.runId)
        assertEquals("waiting_question", parsed.deepLink.kind)

        assertFalse(
            LiveRunNotificationPolicy.shouldPostPushAlert(
                payload = parsed.deepLink,
                isAppInForeground = true,
                activeForegroundBranchId = "br_push_1",
            ),
        )
        assertTrue(
            LiveRunNotificationPolicy.shouldPostPushAlert(
                payload = parsed.deepLink,
                isAppInForeground = true,
                activeForegroundBranchId = "br_other",
            ),
        )
        assertTrue(
            LiveRunNotificationPolicy.shouldPostPushAlert(
                payload = parsed.deepLink,
                isAppInForeground = false,
                activeForegroundBranchId = "br_push_1",
            ),
        )
        assertFalse(
            LiveRunNotificationPolicy.shouldPostPushAlert(
                payload = PushDeepLinkPayload(branchId = "br_push_1", kind = "cancelled"),
                isAppInForeground = false,
                activeForegroundBranchId = null,
            ),
        )
        assertFalse(
            LiveRunNotificationPolicy.shouldPostPushAlert(
                payload = PushDeepLinkPayload(branchId = "br_push_1", kind = "interrupted"),
                isAppInForeground = false,
                activeForegroundBranchId = null,
            ),
        )
        assertEquals("0:05", LiveRunNotificationPolicy.formatElapsedDuration(5_000L))
        assertEquals("2:05", LiveRunNotificationPolicy.formatElapsedDuration(125_000L))
    }

    private fun sampleState(
        phase: LiveRunNotificationPhase,
        branchId: String = "br_1",
        completedPlanSteps: Int = 0,
        totalPlanSteps: Int = 0,
        isSubagentBranch: Boolean = false,
    ): LiveRunNotificationState = LiveRunNotificationState(
        branchId = branchId,
        conversationTitle = "代码审查",
        phase = phase,
        startedAtEpochMs = 1_000L,
        completedPlanSteps = completedPlanSteps,
        totalPlanSteps = totalPlanSteps,
        isSubagentBranch = isSubagentBranch,
    )
}
