package com.mochy.android.domain.chat

import kotlin.math.max
import kotlin.math.min

/**
 * Pure 2D directed-tree layout engine aligned 1:1 with Web `conversationMapLayout.ts`:
 * - Keeps sibling subtrees in stable creation order with disjoint leaf lanes (`290dp` / `238dp`)
 * - Computes vertical row pitch (`104dp` + `144dp` overview work extra / `layers * 5dp` stack extra)
 * - Straightens the active ancestor spine to `x = 0f` without crossing left/right sibling order
 * - Resolves `< k/n >` sibling fork switchers, cubic Bezier control points, and `3000ms` observed-run holds
 */
object ConversationMapLayoutEngine {

    /**
     * Traces the ancestor chain from root down to [endId] while guarding against malformed parent cycles.
     */
    fun resolveActivePath(nodes: List<ConversationTreeNode>, endId: String): List<String> {
        if (nodes.isEmpty() || endId.isEmpty()) return emptyList()
        val lookup = nodes.associateBy { it.id }
        val seen = HashSet<String>()
        val reversed = ArrayList<String>()
        var current = lookup[endId]
        while (current != null && seen.add(current.id)) {
            reversed.add(current.id)
            current = current.parentId?.let { lookup[it] }
        }
        reversed.reverse()
        return reversed
    }

    /**
     * Coalesces linear chains of pure non-failing, image-free assistant tool-call nodes in detail mode,
     * preserving fork junctions, user nodes, failures, images, and the target active node boundary.
     */
    fun coalescePureToolStacks(nodes: List<ConversationTreeNode>): List<ConversationTreeNode> {
        if (nodes.size <= 1 || nodes.any { it.work != null }) return nodes
        val byId = nodes.associateBy { it.id }
        val childrenByParent = HashMap<String?, MutableList<ConversationTreeNode>>()
        for (node in nodes) {
            childrenByParent.getOrPut(node.parentId) { ArrayList() }.add(node)
        }

        fun canParticipateInToolStack(node: ConversationTreeNode): Boolean =
            node.work == null &&
                node.live == null &&
                node.role == MessageRole.ASSISTANT &&
                node.isPureToolCall &&
                !node.hasToolFailure &&
                !node.hasImages

        val consumed = HashSet<String>()
        val result = ArrayList<ConversationTreeNode>(nodes.size)

        for (node in nodes) {
            if (node.id in consumed) continue
            if (!canParticipateInToolStack(node)) {
                result.add(node)
                continue
            }
            val parent = node.parentId?.let { byId[it] }
            val parentSingleChild = parent != null &&
                canParticipateInToolStack(parent) &&
                childrenByParent[parent.id]?.size == 1
            if (parentSingleChild) {
                // Handled when walking forward from the head of the linear chain.
                continue
            }

            val chain = ArrayList<ConversationTreeNode>()
            var cursor: ConversationTreeNode? = node
            while (cursor != null && canParticipateInToolStack(cursor)) {
                chain.add(cursor)
                consumed.add(cursor.id)
                val kids = childrenByParent[cursor.id].orEmpty()
                cursor = if (kids.size == 1 && canParticipateInToolStack(kids[0])) kids[0] else null
            }

            if (chain.size == 1) {
                result.add(node)
            } else {
                val head = chain.first()
                val tail = chain.last()
                val mergedHead = head.copy(
                    id = tail.id,
                    parentId = head.parentId,
                    stackIds = chain.flatMap { it.stackIds.ifEmpty { listOf(it.id) } },
                    branchId = tail.branchId ?: head.branchId,
                    branchName = tail.branchName ?: head.branchName,
                )
                result.add(mergedHead)
            }
        }
        return result
    }

    /**
     * Computes full 2D coordinates, straightened active spine, Bezier edges, sibling `< k/n >` map, and bounds.
     */
    fun layout(
        nodes: List<ConversationTreeNode>,
        activeId: String,
        previewTargetId: String? = null,
    ): ConversationMapLayout {
        if (nodes.isEmpty()) {
            return ConversationMapLayout(
                nodes = emptyList(),
                positions = emptyMap(),
                activeSpineIds = emptyList(),
                previewPathIds = emptyList(),
                edges = emptyList(),
                siblingSwitchers = emptyMap(),
                boundingBox = MapBoundingBox(0f, 0f, 0f, 0f),
            )
        }

        val activeSpine = resolveActivePath(nodes, activeId)
        val previewPath = previewTargetId?.takeIf { it.isNotEmpty() && it != activeId }
            ?.let { resolveActivePath(nodes, it) }
            .orEmpty()

        val childrenByParent = LinkedHashMap<String?, MutableList<ConversationTreeNode>>()
        val nodeIds = nodes.mapTo(HashSet()) { it.id }
        for (node in nodes) {
            val effectiveParent = node.parentId?.takeIf { it in nodeIds }
            childrenByParent.getOrPut(effectiveParent) { ArrayList() }.add(node)
        }
        for (siblings in childrenByParent.values) {
            siblings.sortBy { it.orderTimestampMs ?: it.timestampMs }
        }

        val siblingSwitchers = buildSiblingSwitchers(childrenByParent)
        val hasWorkCards = nodes.any { it.work != null }
        val lanePitch = if (hasWorkCards) {
            ConversationMapConstants.OVERVIEW_LANE_PITCH_DP
        } else {
            ConversationMapConstants.DETAIL_LANE_PITCH_DP
        }

        val xById = HashMap<String, Float>(nodes.size)
        val depthById = HashMap<String, Int>(nodes.size)
        var nextLeafLane = 0

        data class Frame(val node: ConversationTreeNode, val depth: Int, val childrenVisited: Boolean)

        val stack = ArrayDeque<Frame>()
        val roots = childrenByParent[null].orEmpty()
        for (i in roots.indices.reversed()) {
            stack.addLast(Frame(roots[i], depth = 0, childrenVisited = false))
        }

        while (stack.isNotEmpty()) {
            val frame = stack.removeLast()
            val kids = childrenByParent[frame.node.id].orEmpty()
            if (!frame.childrenVisited && kids.isNotEmpty()) {
                stack.addLast(frame.copy(childrenVisited = true))
                for (i in kids.indices.reversed()) {
                    stack.addLast(Frame(kids[i], depth = frame.depth + 1, childrenVisited = false))
                }
                continue
            }
            val nodeX = if (kids.isNotEmpty()) {
                val firstX = xById.getValue(kids.first().id)
                val lastX = xById.getValue(kids.last().id)
                (firstX + lastX) / 2f
            } else {
                (nextLeafLane++) * lanePitch
            }
            xById[frame.node.id] = nodeX
            depthById[frame.node.id] = frame.depth
        }

        val extraByNextDepth = HashMap<Int, Float>()
        var maxDepth = 0
        for (node in nodes) {
            val depth = depthById[node.id] ?: continue
            if (depth > maxDepth) maxDepth = depth
            if (node.work != null) {
                val prev = extraByNextDepth[depth + 1] ?: 0f
                extraByNextDepth[depth + 1] = max(prev, ConversationMapConstants.WORK_EXTRA_VERTICAL_DP)
            } else if (node.visibleStackLayers > 0) {
                val prev = extraByNextDepth[depth + 1] ?: 0f
                val stackExtra = node.visibleStackLayers * ConversationMapConstants.STACK_LAYER_VERTICAL_STEP_DP
                extraByNextDepth[depth + 1] = max(prev, stackExtra)
            }
        }

        val rowY = FloatArray(maxDepth + 1)
        for (depth in 1..maxDepth) {
            rowY[depth] = rowY[depth - 1] +
                ConversationMapConstants.VERTICAL_ROW_PITCH_DP +
                (extraByNextDepth[depth] ?: 0f)
        }

        val focusX = xById[activeId] ?: activeSpine.lastOrNull()?.let { xById[it] } ?: 0f
        for (spineId in activeSpine) {
            if (spineId in xById) {
                xById[spineId] = focusX
            }
        }

        val positions = LinkedHashMap<String, MapNodePosition>(nodes.size)
        var minX = Float.POSITIVE_INFINITY
        var minY = Float.POSITIVE_INFINITY
        var maxX = Float.NEGATIVE_INFINITY
        var maxY = Float.NEGATIVE_INFINITY

        for (node in nodes) {
            val centeredX = (xById[node.id] ?: 0f) - focusX
            val y = rowY[depthById[node.id] ?: 0]
            val width = node.widthDp
            val height = node.nominalHeightDp
            val layers = node.visibleStackLayers
            positions[node.id] = MapNodePosition(
                x = centeredX,
                y = y,
                widthDp = width,
                heightDp = height,
                coalescedToolCount = node.coalescedToolCount,
                visibleStackLayers = layers,
            )
            val halfW = width / 2f
            val stackShift = layers * ConversationMapConstants.STACK_LAYER_OFFSET_DP
            minX = min(minX, centeredX - halfW - stackShift)
            maxX = max(maxX, centeredX + halfW)
            minY = min(minY, y)
            maxY = max(maxY, y + height + stackShift)
        }

        val activeEdgeSet = activeSpine.zipWithNext().toSet()
        val previewEdgeSet = previewPath.zipWithNext().toSet()
        val edges = ArrayList<BezierEdge>(nodes.size)
        for (node in nodes) {
            val parentId = node.parentId ?: continue
            val parentPos = positions[parentId] ?: continue
            val childPos = positions[node.id] ?: continue
            val stackShift = parentPos.visibleStackLayers * ConversationMapConstants.STACK_LAYER_OFFSET_DP
            val x1 = parentPos.x - stackShift
            val y1 = parentPos.y + parentPos.heightDp + stackShift
            val x2 = childPos.x
            val y2 = childPos.y
            val midY = (y1 + y2) / 2f
            val pair = parentId to node.id
            val kind = when {
                pair in activeEdgeSet -> MapEdgeKind.ACTIVE_SPINE
                pair in previewEdgeSet -> MapEdgeKind.PREVIEW
                else -> MapEdgeKind.INACTIVE
            }
            edges.add(
                BezierEdge(
                    fromId = parentId,
                    toId = node.id,
                    x1 = x1,
                    y1 = y1,
                    cx1 = x1,
                    cy1 = midY,
                    cx2 = x2,
                    cy2 = midY,
                    x2 = x2,
                    y2 = y2,
                    kind = kind,
                ),
            )
        }

        val bounds = if (minX.isFinite()) {
            MapBoundingBox(minX = minX, minY = minY, maxX = maxX, maxY = maxY)
        } else {
            MapBoundingBox(0f, 0f, 0f, 0f)
        }

        return ConversationMapLayout(
            nodes = nodes,
            positions = positions,
            activeSpineIds = activeSpine,
            previewPathIds = previewPath,
            edges = edges,
            siblingSwitchers = siblingSwitchers,
            boundingBox = bounds,
        )
    }

    fun computeInitialViewport(
        layout: ConversationMapLayout,
        activeId: String,
        viewportWidthDp: Float,
        viewportHeightDp: Float,
        paddingDp: Float = 48f,
    ): MapViewportCenter =
        ConversationMapViewportRules.computeInitialViewport(
            layout = layout,
            activeId = activeId,
            viewportWidthDp = viewportWidthDp,
            viewportHeightDp = viewportHeightDp,
            paddingDp = paddingDp,
        )

    fun updateObservedRunHold(
        tracker: ObservedRunHoldTracker,
        runId: String,
        status: LiveRunNodeStatus,
        nowEpochMs: Long,
    ): ObservedRunHoldTracker =
        ConversationMapViewportRules.updateObservedRunHold(tracker, runId, status, nowEpochMs)

    fun isRunPlaceholderVisible(
        tracker: ObservedRunHoldTracker,
        runId: String,
        status: LiveRunNodeStatus,
        nowEpochMs: Long,
    ): Boolean =
        ConversationMapViewportRules.isRunPlaceholderVisible(tracker, runId, status, nowEpochMs)

    private fun buildSiblingSwitchers(
        childrenByParent: Map<String?, List<ConversationTreeNode>>,
    ): Map<String, SiblingForkIndex> {
        val out = HashMap<String, SiblingForkIndex>()
        for ((parentId, siblings) in childrenByParent) {
            if (siblings.size <= 1) continue
            val ids = siblings.map { it.id }
            for ((idx, node) in siblings.withIndex()) {
                out[node.id] = SiblingForkIndex(
                    parentId = parentId,
                    currentOneBased = idx + 1,
                    totalSiblings = siblings.size,
                    siblingIds = ids,
                    prevSiblingId = ids.getOrNull(idx - 1),
                    nextSiblingId = ids.getOrNull(idx + 1),
                )
            }
        }
        return out
    }
}
