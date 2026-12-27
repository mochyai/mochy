package com.mochy.android.domain.chat

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

/**
 * Provenance metadata when a conversation branch was spawned by a parent Agent tool invocation.
 */
@Serializable
data class SubagentOrigin(
    @SerialName("parent_tree_id")
    val parentTreeId: String? = null,
    @SerialName("parent_branch_id")
    val parentBranchId: String,
    @SerialName("parent_title")
    val parentTitle: String? = null,
    @SerialName("spawned_by_tool_call_id")
    val spawnedByToolCallId: String? = null,
    @SerialName("spawned_by_agent_name")
    val spawnedByAgentName: String? = null,
)

/**
 * Live or most recent run state attached to a branch in the sidebar activity stream.
 */
@Serializable
data class BranchRunActivity(
    @SerialName("run_id")
    val runId: String,
    val phase: RunPhase = RunPhase.STREAMING,
    @SerialName("started_at_ms")
    val startedAtMs: Long = 0L,
    @SerialName("ended_at_ms")
    val endedAtMs: Long? = null,
    @SerialName("error_message")
    val errorMessage: String? = null,
)

/**
 * Single conversation branch summary within a conversation tree.
 */
@Serializable
data class BranchSummary(
    val id: String,
    @SerialName("tree_id")
    val treeId: String,
    val title: String = "",
    @SerialName("previous_titles")
    val previousTitles: List<String> = emptyList(),
    val group: String? = null,
    @SerialName("is_primary")
    val isPrimary: Boolean = true,
    val pinned: Boolean = false,
    @SerialName("has_unread")
    val hasUnread: Boolean = false,
    @SerialName("last_message")
    val lastMessage: String = "",
    @SerialName("updated_at_ms")
    val updatedAtMs: Long = 0L,
    val responders: List<String> = emptyList(),
    val origin: SubagentOrigin? = null,
    @SerialName("active_run")
    val activeRun: BranchRunActivity? = null,
    @SerialName("latest_run")
    val latestRun: BranchRunActivity? = null,
    @SerialName("head_node_id")
    val headNodeId: String? = null,
    @SerialName("has_messages")
    val hasMessages: Boolean? = null,
) {
    val isSubagent: Boolean
        get() = origin != null

    fun isActivelyRunning(recentlyEndedRunIds: Set<String> = emptySet()): Boolean {
        val run = activeRun ?: return false
        return run.phase.isActive && run.runId !in recentlyEndedRunIds
    }
}

/**
 * Versioned conversation tree envelope delivered by `POST /api/activity/stream` and `/api/activity/list`.
 */
@Serializable
data class ConversationSummary(
    @SerialName("tree_id")
    val treeId: String,
    val version: Long = 0L,
    val deleted: Boolean = false,
    val branches: List<BranchSummary> = emptyList(),
)

@Serializable
enum class QuestionLifecycleStatus {
    @SerialName("pending")
    PENDING,

    @SerialName("answered")
    ANSWERED,

    @SerialName("timed_out")
    TIMED_OUT,

    @SerialName("cancelled")
    CANCELLED,

    @SerialName("superseded")
    SUPERSEDED,
}

@Serializable
data class QuestionOption(
    val id: String,
    val label: String,
    val description: String = "",
    val preview: String? = null,
)

/**
 * Interactive question posed to the user by `AskUserQuestion` during an Agent run.
 */
@Serializable
data class PendingQuestion(
    @SerialName("question_id")
    val questionId: String,
    @SerialName("branch_id")
    val branchId: String,
    @SerialName("tool_call_id")
    val toolCallId: String? = null,
    val header: String? = null,
    val prompt: String,
    val options: List<QuestionOption> = emptyList(),
    @SerialName("allow_multiple")
    val allowMultiple: Boolean = false,
    @SerialName("allow_custom_text")
    val allowCustomText: Boolean = true,
    @SerialName("answered_option_ids")
    val answeredOptionIds: List<String> = emptyList(),
    @SerialName("custom_answer")
    val customAnswer: String? = null,
    @SerialName("expires_at_ms")
    val expiresAtMs: Long? = null,
    val status: QuestionLifecycleStatus = QuestionLifecycleStatus.PENDING,
) {
    val isPending: Boolean
        get() = status == QuestionLifecycleStatus.PENDING

    val hasValidDraftAnswer: Boolean
        get() = answeredOptionIds.isNotEmpty() || (allowCustomText && !customAnswer.isNullOrBlank())
}

@Serializable
enum class GateApprovalStatus {
    @SerialName("pending")
    PENDING,

    @SerialName("approved")
    APPROVED,

    @SerialName("rejected")
    REJECTED,

    @SerialName("timed_out")
    TIMED_OUT,

    @SerialName("cancelled")
    CANCELLED,

    @SerialName("superseded")
    SUPERSEDED,
}

/**
 * System gate approval prompt when an Agent requests mounting or executing on a paired machine.
 */
@Serializable
data class GateApproval(
    @SerialName("gate_id")
    val gateId: String,
    @SerialName("branch_id")
    val branchId: String,
    @SerialName("tool_call_id")
    val toolCallId: String? = null,
    @SerialName("machine_name")
    val machineName: String = "",
    @SerialName("tool_name")
    val toolName: String = "",
    val header: String? = null,
    val reason: String,
    val detail: String? = null,
    @SerialName("default_label")
    val defaultLabel: String = "拒绝",
    @SerialName("expires_at_ms")
    val expiresAtMs: Long? = null,
    val status: GateApprovalStatus = GateApprovalStatus.PENDING,
) {
    val isPending: Boolean
        get() = status == GateApprovalStatus.PENDING
}

@Serializable
enum class TodoStatus {
    @SerialName("pending")
    PENDING,

    @SerialName("in_progress")
    IN_PROGRESS,

    @SerialName("completed")
    COMPLETED,

    @SerialName("cancelled")
    CANCELLED,
}

@Serializable
data class TodoItem(
    val id: String,
    val content: String,
    val status: TodoStatus = TodoStatus.PENDING,
)

@Serializable
enum class TodoChapterVisualStatus {
    @SerialName("in_progress")
    IN_PROGRESS,

    @SerialName("completed")
    COMPLETED,

    @SerialName("blocked")
    BLOCKED,

    @SerialName("failed")
    FAILED,

    @SerialName("aborted")
    ABORTED,

    @SerialName("cancelled")
    CANCELLED,
}

/**
 * Plan HUD chapter state projected from `TodoWrite` / `update_plan` steps.
 */
@Serializable
data class TodoChapterState(
    val id: String,
    val title: String,
    val status: TodoChapterVisualStatus = TodoChapterVisualStatus.IN_PROGRESS,
    val items: List<TodoItem> = emptyList(),
    @SerialName("started_at_ms")
    val startedAtMs: Long? = null,
    @SerialName("ended_at_ms")
    val endedAtMs: Long? = null,
    @SerialName("step_count")
    val stepCount: Int = 0,
) {
    val completedItemCount: Int
        get() = items.count { it.status == TodoStatus.COMPLETED }
}

private val SERVER_NODE_ID_REGEX = Regex("^[A-Za-z0-9_-]{1,128}$")
private val CLIENT_OPTIMISTIC_NODE_ID_PREFIXES = listOf(
    "local-",
    "local_",
    "optimistic-",
    "optimistic_",
    "pending-",
    "pending_",
    "temp-",
    "temp_",
    "client-",
    "android-",
    "ios-",
)

/**
 * Validates whether [candidate] is a well-formed backend `kernel.NodeID`
 * (`^[A-Za-z0-9_-]{1,128}$`, covering UUIDs, `n<hex32>`, bare 32-hex imported nodes, and
 * `in-<msgId>` inbox-delivered user nodes) while rejecting blank strings and client-local
 * optimistic IDs.
 */
fun isValidServerNodeId(candidate: String): Boolean {
    val trimmed = candidate.trim()
    if (trimmed.isEmpty() || !SERVER_NODE_ID_REGEX.matches(trimmed)) return false
    val lower = trimmed.lowercase()
    return CLIENT_OPTIMISTIC_NODE_ID_PREFIXES.none { lower.startsWith(it) }
}
