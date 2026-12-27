package com.mochy.android.domain.chat

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

/**
 * Geometric constants shared between [ConversationMapLayoutEngine] and the Compose 2D tree canvas.
 */
object ConversationMapConstants {
    const val OVERVIEW_WORK_NODE_WIDTH_DP: Float = 244f
    const val DETAIL_MESSAGE_NODE_WIDTH_DP: Float = 180f
    const val OVERVIEW_LANE_PITCH_DP: Float = 290f
    const val DETAIL_LANE_PITCH_DP: Float = 238f
    const val VERTICAL_ROW_PITCH_DP: Float = 104f
    const val WORK_EXTRA_VERTICAL_DP: Float = 144f
    const val STACK_LAYER_VERTICAL_STEP_DP: Float = 5f
    const val STACK_LAYER_OFFSET_DP: Float = 2.5f
    const val MAX_VISIBLE_STACK_LAYERS: Int = 3
    const val OBSERVED_RUNNING_HOLD_MS: Long = 3_000L
    const val MIN_ZOOM: Float = 0.60f
    const val MAX_ZOOM: Float = 1.70f
}

@Serializable
enum class LiveRunNodeStatus {
    @SerialName("running")
    RUNNING,

    @SerialName("succeeded")
    SUCCEEDED,

    @SerialName("failed")
    FAILED,

    @SerialName("cancelled")
    CANCELLED,

    @SerialName("interrupted")
    INTERRUPTED,
    ;

    val chineseLabel: String
        get() = when (this) {
            RUNNING -> "进行中"
            SUCCEEDED -> "已完成"
            FAILED -> "失败"
            CANCELLED, INTERRUPTED -> "已终止"
        }
}

/**
 * Ephemeral live-writing placeholder attached to a running branch leaf before persistence.
 */
@Serializable
data class LiveRunPlaceholder(
    @SerialName("session_id")
    val sessionId: String,
    @SerialName("run_id")
    val runId: String,
    val status: LiveRunNodeStatus = LiveRunNodeStatus.RUNNING,
    @SerialName("live_text")
    val liveText: String = "",
    @SerialName("final_message_id")
    val finalMessageId: String? = null,
) {
    val nodeId: String
        get() = "live:$sessionId:$runId"
}

@Serializable
enum class MapWorkStatus {
    @SerialName("running")
    RUNNING,

    @SerialName("done")
    DONE,

    @SerialName("error")
    ERROR,
}

/**
 * Aggregated turn summary between two user turns in the `244dp` overview level of the conversation map.
 */
@Serializable
data class MapWorkSummary(
    @SerialName("entry_id")
    val entryId: String? = null,
    @SerialName("final_id")
    val finalId: String,
    @SerialName("message_count")
    val messageCount: Int,
    @SerialName("tool_count")
    val toolCount: Int = 0,
    @SerialName("branch_count")
    val branchCount: Int = 0,
    val status: MapWorkStatus = MapWorkStatus.DONE,
    @SerialName("internal_node_ids")
    val internalNodeIds: List<String> = emptyList(),
)

/**
 * Input node into [ConversationMapLayoutEngine], representing either a `244dp` overview work card
 * or a `180dp` detail message / coalesced tool stack node.
 */
@Serializable
data class ConversationTreeNode(
    val id: String,
    @SerialName("parent_id")
    val parentId: String? = null,
    val role: MessageRole = MessageRole.ASSISTANT,
    val summary: String = "",
    @SerialName("timestamp_ms")
    val timestampMs: Long = 0L,
    @SerialName("order_timestamp_ms")
    val orderTimestampMs: Long? = null,
    @SerialName("branch_id")
    val branchId: String? = null,
    @SerialName("branch_name")
    val branchName: String? = null,
    @SerialName("is_pure_tool_call")
    val isPureToolCall: Boolean = false,
    @SerialName("has_tool_failure")
    val hasToolFailure: Boolean = false,
    @SerialName("has_images")
    val hasImages: Boolean = false,
    @SerialName("stack_ids")
    val stackIds: List<String> = emptyList(),
    val work: MapWorkSummary? = null,
    val live: LiveRunPlaceholder? = null,
) {
    val widthDp: Float
        get() = if (work != null) {
            ConversationMapConstants.OVERVIEW_WORK_NODE_WIDTH_DP
        } else {
            ConversationMapConstants.DETAIL_MESSAGE_NODE_WIDTH_DP
        }

    val nominalHeightDp: Float
        get() = if (work != null) 152f else 64f

    val coalescedToolCount: Int
        get() = if (stackIds.isNotEmpty()) stackIds.size else if (isPureToolCall) 1 else 0

    val visibleStackLayers: Int
        get() = if (stackIds.size <= 1) {
            0
        } else {
            (stackIds.size - 1).coerceAtMost(ConversationMapConstants.MAX_VISIBLE_STACK_LAYERS)
        }
}

data class MapNodePosition(
    val x: Float,
    val y: Float,
    val widthDp: Float,
    val heightDp: Float,
    val coalescedToolCount: Int,
    val visibleStackLayers: Int,
)

enum class MapEdgeKind {
    INACTIVE,
    PREVIEW,
    ACTIVE_SPINE,
}

/**
 * Cubic Bezier edge connecting parent bottom-center to child top-center.
 */
data class BezierEdge(
    val fromId: String,
    val toId: String,
    val x1: Float,
    val y1: Float,
    val cx1: Float,
    val cy1: Float,
    val cx2: Float,
    val cy2: Float,
    val x2: Float,
    val y2: Float,
    val kind: MapEdgeKind,
)

/**
 * `< k/n >` branch switcher index resolved for sibling forks sharing a common parent node.
 */
data class SiblingForkIndex(
    val parentId: String?,
    val currentOneBased: Int,
    val totalSiblings: Int,
    val siblingIds: List<String>,
    val prevSiblingId: String?,
    val nextSiblingId: String?,
) {
    val label: String
        get() = "$currentOneBased/$totalSiblings"
}

data class MapBoundingBox(
    val minX: Float,
    val minY: Float,
    val maxX: Float,
    val maxY: Float,
) {
    val width: Float
        get() = (maxX - minX).coerceAtLeast(0f)

    val height: Float
        get() = (maxY - minY).coerceAtLeast(0f)

    val centerX: Float
        get() = (minX + maxX) / 2f

    val centerY: Float
        get() = (minY + maxY) / 2f
}

data class MapViewportCenter(
    val cameraX: Float,
    val cameraY: Float,
    val zoom: Float,
)

/**
 * Tracks runs witnessed in `RUNNING` state by the current map session so terminal placeholders
 * hold for `3000ms` without ever flashing on already-finished historical conversations.
 */
data class ObservedRunHoldTracker(
    val witnessedRunningIds: Set<String> = emptySet(),
    val holdUntilEpochMs: Map<String, Long> = emptyMap(),
)

data class ConversationMapLayout(
    val nodes: List<ConversationTreeNode>,
    val positions: Map<String, MapNodePosition>,
    val activeSpineIds: List<String>,
    val previewPathIds: List<String>,
    val edges: List<BezierEdge>,
    val siblingSwitchers: Map<String, SiblingForkIndex>,
    val boundingBox: MapBoundingBox,
)
