package com.mochy.android.domain.chat

import java.time.ZoneId
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class ConversationMapLayoutEngineTest {

    @Test
    fun multiBranchTreeStraightensActiveSpineAndComputesSiblingSwitchers() {
        val nodes = listOf(
            ConversationTreeNode(id = "u1", parentId = null, role = MessageRole.USER, timestampMs = 100L),
            ConversationTreeNode(id = "a1-left", parentId = "u1", role = MessageRole.ASSISTANT, timestampMs = 200L),
            ConversationTreeNode(id = "a1-mid", parentId = "u1", role = MessageRole.ASSISTANT, timestampMs = 300L),
            ConversationTreeNode(id = "a1-right", parentId = "u1", role = MessageRole.ASSISTANT, timestampMs = 400L),
            ConversationTreeNode(id = "u2-mid", parentId = "a1-mid", role = MessageRole.USER, timestampMs = 500L),
            ConversationTreeNode(id = "a2-mid", parentId = "u2-mid", role = MessageRole.ASSISTANT, timestampMs = 600L),
        )

        val layout = ConversationMapLayoutEngine.layout(
            nodes = nodes,
            activeId = "a2-mid",
            previewTargetId = "a1-right",
        )

        assertEquals(listOf("u1", "a1-mid", "u2-mid", "a2-mid"), layout.activeSpineIds)
        for (spineId in layout.activeSpineIds) {
            assertEquals(0f, layout.positions.getValue(spineId).x, 0.001f)
        }
        // Left sibling stays negative X; right sibling stays positive X without crossing the active spine.
        assertTrue(layout.positions.getValue("a1-left").x < 0f)
        assertTrue(layout.positions.getValue("a1-right").x > 0f)

        val midFork = layout.siblingSwitchers.getValue("a1-mid")
        assertEquals("2/3", midFork.label)
        assertEquals("a1-left", midFork.prevSiblingId)
        assertEquals("a1-right", midFork.nextSiblingId)
        assertNull(layout.siblingSwitchers["u1"])

        val activeEdge = layout.edges.first { it.fromId == "u1" && it.toId == "a1-mid" }
        val previewEdge = layout.edges.first { it.fromId == "u1" && it.toId == "a1-right" }
        val inactiveEdge = layout.edges.first { it.fromId == "u1" && it.toId == "a1-left" }
        assertEquals(MapEdgeKind.ACTIVE_SPINE, activeEdge.kind)
        assertEquals(MapEdgeKind.PREVIEW, previewEdge.kind)
        assertEquals(MapEdgeKind.INACTIVE, inactiveEdge.kind)

        val viewport = ConversationMapLayoutEngine.computeInitialViewport(layout, "a2-mid", 390f, 800f)
        assertTrue(viewport.zoom in ConversationMapConstants.MIN_ZOOM..ConversationMapConstants.MAX_ZOOM)
    }

    @Test
    fun coalescePureToolStacksMergesLinearToolsAndPreservesFailuresImagesAndForks() {
        val rawNodes = listOf(
            ConversationTreeNode(id = "u1", parentId = null, role = MessageRole.USER),
            ConversationTreeNode(id = "t1", parentId = "u1", isPureToolCall = true),
            ConversationTreeNode(id = "t2", parentId = "t1", isPureToolCall = true),
            ConversationTreeNode(id = "t3", parentId = "t2", isPureToolCall = true),
            ConversationTreeNode(id = "t4", parentId = "t3", isPureToolCall = true),
            ConversationTreeNode(id = "t5", parentId = "t4", isPureToolCall = true),
            ConversationTreeNode(id = "err", parentId = "t5", isPureToolCall = true, hasToolFailure = true),
            ConversationTreeNode(id = "ans", parentId = "err", isPureToolCall = false),
        )

        val coalesced = ConversationMapLayoutEngine.coalescePureToolStacks(rawNodes)
        assertEquals(listOf("u1", "t5", "err", "ans"), coalesced.map { it.id })

        val stackedNode = coalesced.first { it.id == "t5" }
        assertEquals(5, stackedNode.coalescedToolCount)
        assertEquals(3, stackedNode.visibleStackLayers)

        val layout = ConversationMapLayoutEngine.layout(coalesced, activeId = "ans")
        val t5Y = layout.positions.getValue("t5").y
        val errY = layout.positions.getValue("err").y
        // Row below 3-layer stack adds 3 * 5dp = 15dp extra clearance on top of 104dp pitch.
        assertEquals(104f + 15f, errY - t5Y, 0.001f)
    }

    @Test
    fun overviewWorkCardsUse244WidthAnd144ExtraVerticalClearance() {
        val nodes = listOf(
            ConversationTreeNode(id = "u1", parentId = null, role = MessageRole.USER),
            ConversationTreeNode(
                id = "w1",
                parentId = "u1",
                work = MapWorkSummary(entryId = "a1", finalId = "a3", messageCount = 3, toolCount = 2),
            ),
            ConversationTreeNode(id = "u2", parentId = "w1", role = MessageRole.USER),
        )
        val layout = ConversationMapLayoutEngine.layout(nodes, activeId = "u2")
        assertEquals(244f, layout.positions.getValue("w1").widthDp, 0.001f)
        assertEquals(180f, layout.positions.getValue("u1").widthDp, 0.001f)
        assertEquals(104f + 144f, layout.positions.getValue("u2").y - layout.positions.getValue("w1").y, 0.001f)
    }

    @Test
    fun observedRunHoldEnforcesThreeSecondHoldOnlyForWitnessedRunningRuns() {
        var tracker = ObservedRunHoldTracker()

        // Historical failed run never observed in RUNNING state must NOT flash placeholder.
        tracker = ConversationMapLayoutEngine.updateObservedRunHold(
            tracker,
            runId = "historic-fail",
            status = LiveRunNodeStatus.FAILED,
            nowEpochMs = 10_000L,
        )
        assertFalse(
            ConversationMapLayoutEngine.isRunPlaceholderVisible(
                tracker,
                runId = "historic-fail",
                status = LiveRunNodeStatus.FAILED,
                nowEpochMs = 10_500L,
            ),
        )

        // Live run observed in RUNNING state holds for 3000ms after finishing.
        tracker = ConversationMapLayoutEngine.updateObservedRunHold(
            tracker,
            runId = "live-run",
            status = LiveRunNodeStatus.RUNNING,
            nowEpochMs = 20_000L,
        )
        tracker = ConversationMapLayoutEngine.updateObservedRunHold(
            tracker,
            runId = "live-run",
            status = LiveRunNodeStatus.SUCCEEDED,
            nowEpochMs = 25_000L,
        )
        assertTrue(
            ConversationMapLayoutEngine.isRunPlaceholderVisible(
                tracker,
                runId = "live-run",
                status = LiveRunNodeStatus.SUCCEEDED,
                nowEpochMs = 27_999L,
            ),
        )
        assertFalse(
            ConversationMapLayoutEngine.isRunPlaceholderVisible(
                tracker,
                runId = "live-run",
                status = LiveRunNodeStatus.SUCCEEDED,
                nowEpochMs = 28_000L,
            ),
        )
    }

    @Test
    fun conversationLabelRulesGroupDaysFoldBranchLinesAndGateDrafts() {
        val zone = ZoneId.of("Asia/Shanghai")
        val now = 1_765_800_000_000L // fixed epoch reference
        assertEquals(SidebarDayBucket.PINNED, ConversationLabelRules.classifyDayBucket(now, now, isPinned = true, zoneId = zone))
        assertEquals(SidebarDayBucket.TODAY, ConversationLabelRules.classifyDayBucket(now - 60_000L, now, zoneId = zone))
        assertEquals(SidebarDayBucket.YESTERDAY, ConversationLabelRules.classifyDayBucket(now - 86_400_000L, now, zoneId = zone))
        assertEquals(SidebarDayBucket.LAST_7_DAYS, ConversationLabelRules.classifyDayBucket(now - 3 * 86_400_000L, now, zoneId = zone))

        // Image-only draft stays out of sidebar; typed draft enters sidebar.
        assertFalse(
            ConversationLabelRules.shouldListDraftInSidebar(
                EphemeralDraftCandidate(draftKey = "d1", text = "   ", hasAttachments = true),
            ),
        )
        assertTrue(
            ConversationLabelRules.shouldListDraftInSidebar(
                EphemeralDraftCandidate(draftKey = "d2", text = "帮我查日志"),
            ),
        )

        val tree = ConversationSummary(
            treeId = "t-1",
            version = 3L,
            branches = listOf(
                BranchSummary(id = "b1", treeId = "t-1", group = "g1", isPrimary = true, updatedAtMs = 100L),
                BranchSummary(id = "b2", treeId = "t-1", group = "g1", isPrimary = false, hasUnread = true, updatedAtMs = 200L),
                BranchSummary(id = "b3", treeId = "t-1", group = "g1", isPrimary = false, updatedAtMs = 150L),
            ),
        )
        val lines = ConversationLabelRules.buildConversationLines(listOf(tree))
        val line = lines.single()
        assertEquals("3枝", line.branchCountBadge)
        assertNotNull(line.visibleNestedBranches.singleOrNull { it.id == "b2" })
        assertTrue(ConversationLabelRules.shouldShowTimeSeparator(1_000L, 302_000L, zone))
        assertFalse(ConversationLabelRules.shouldShowTimeSeparator(1_000L, 301_000L, zone))
    }
}
