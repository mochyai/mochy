package com.mochy.android.transport.api

import com.mochy.android.domain.chat.BranchRunActivity
import com.mochy.android.domain.chat.BranchSummary
import com.mochy.android.domain.chat.ConversationSummary
import com.mochy.android.domain.chat.RunPhase
import com.mochy.android.domain.chat.SubagentOrigin
import com.mochy.android.transport.http.HTTPClient
import com.mochy.android.transport.http.SSEClient
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.mapNotNull
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.encodeToString

/**
 * Paginated conversation activity snapshot returned by `GET /api/activity/list`.
 */
data class ActivityPage(
    val conversations: List<ConversationSummary>,
    val nextCursor: String? = null,
)

/**
 * Typed event stream emitted by `/api/activity/stream`.
 */
sealed interface ActivityStreamEvent {
    data class Snapshot(
        val conversations: List<ConversationSummary>,
        val nextCursor: String? = null,
    ) : ActivityStreamEvent

    data class TreesUpdated(
        val conversations: List<ConversationSummary>,
    ) : ActivityStreamEvent

    data class PreferencesChanged(
        val topic: String = "*",
    ) : ActivityStreamEvent
}

/**
 * Sidebar conversation list, search, branch metadata mutations, read receipts, and
 * global activity SSE stream client (`/api/activity/...`, `/api/branches/{id}`).
 */
class ActivityStreamClient(
    private val httpClient: HTTPClient,
    private val sseClient: SSEClient,
) {
    suspend fun listConversations(
        limit: Int? = null,
        after: String? = null,
    ): ActivityPage {
        val raw = httpClient.getText(
            path = "/api/activity/list",
            query = mapOf(
                "limit" to limit?.toString(),
                "after" to after?.takeIf { it.isNotBlank() },
            ),
        )
        return decodeTreesEnvelope(raw)
    }

    suspend fun searchConversations(
        query: String,
        limit: Int = 100,
    ): List<BranchSummary> {
        val raw = httpClient.getText(
            path = "/api/activity/search",
            query = mapOf(
                "q" to query.trim(),
                "limit" to limit.coerceIn(1, 100).toString(),
            ),
        )
        val wire = httpClient.decodeJson<ActivitySearchWire>(raw, "activity search")
        return wire.branches.map { it.toDomain() }
    }

    suspend fun setPinned(branchId: String, pinned: Boolean) {
        val body = httpClient.json.encodeToString(BranchPatchWire(pinned = pinned))
        httpClient.patchJsonText(
            path = "/api/branches/${encodePathSegment(branchId)}",
            jsonBody = body,
        )
    }

    suspend fun renameBranch(branchId: String, title: String) {
        val body = httpClient.json.encodeToString(BranchPatchWire(title = title.trim()))
        httpClient.patchJsonText(
            path = "/api/branches/${encodePathSegment(branchId)}",
            jsonBody = body,
        )
    }

    suspend fun deleteBranch(branchId: String) {
        httpClient.deleteText(
            path = "/api/branches/${encodePathSegment(branchId)}",
        )
    }

    suspend fun markRead(branchId: String, upToSeq: Long? = null) {
        val body = httpClient.json.encodeToString(MarkReadWire(upTo = upToSeq))
        httpClient.postJsonText(
            path = "/api/activity/branches/${encodePathSegment(branchId)}/read",
            jsonBody = body,
        )
    }

    suspend fun markUnread(branchId: String) {
        httpClient.postJsonText(
            path = "/api/activity/branches/${encodePathSegment(branchId)}/unread",
            jsonBody = "{}",
        )
    }

    suspend fun ackTreeRuns(treeId: String, runIds: List<String>) {
        val body = httpClient.json.encodeToString(AckRunsWire(runIds = runIds))
        httpClient.postJsonText(
            path = "/api/activity/trees/${encodePathSegment(treeId)}/ack",
            jsonBody = body,
        )
    }

    /**
     * Subscribes to global conversation activity updates over SSE. Uses `GET /api/activity/stream`
     * for the full snapshot by default, or `POST /api/activity/stream` with `{ limit, known }`
     * when a page [limit] or [known] tree version map is supplied.
     */
    fun streamActivity(
        lastEventId: String? = null,
        limit: Int? = null,
        known: Map<String, Long> = emptyMap(),
    ): Flow<ActivityStreamEvent> {
        val usePost = limit != null || known.isNotEmpty()
        val requestBody = if (usePost) {
            httpClient.json.encodeToString(
                ActivityStreamRequestWire(
                    limit = limit?.coerceIn(1, MAX_STREAM_PAGE_LIMIT),
                    known = known.takeIf { it.isNotEmpty() },
                ),
            )
        } else {
            null
        }
        return sseClient.stream(
            path = "/api/activity/stream",
            lastEventId = lastEventId,
            method = if (usePost) "POST" else "GET",
            jsonBody = requestBody,
        ).mapNotNull { frame ->
            val data = frame.data.trim()
            if (data.isEmpty()) return@mapNotNull null
            when (frame.event?.trim()) {
                "snapshot" -> {
                    val page = decodeTreesEnvelope(data)
                    ActivityStreamEvent.Snapshot(page.conversations, page.nextCursor)
                }
                "trees" -> {
                    val page = decodeTreesEnvelope(data)
                    ActivityStreamEvent.TreesUpdated(page.conversations)
                }
                "pref-changed" -> {
                    val pref = httpClient.decodeJson<PrefChangedWire>(data, "pref-changed")
                    ActivityStreamEvent.PreferencesChanged(topic = pref.topic.ifBlank { "*" })
                }
                else -> null
            }
        }
    }

    companion object {
        const val DEFAULT_STREAM_PAGE_LIMIT: Int = 50
        const val MAX_STREAM_PAGE_LIMIT: Int = 200
    }

    private fun decodeTreesEnvelope(raw: String): ActivityPage {
        val wire = httpClient.decodeJson<ActivityTreesWire>(raw, "activity trees")
        val conversations = wire.trees.entries.map { (treeId, tree) ->
            ConversationSummary(
                treeId = treeId,
                version = tree.version,
                deleted = tree.deleted,
                branches = tree.branches.map { it.toDomain(defaultTreeId = treeId) },
            )
        }
        return ActivityPage(
            conversations = conversations,
            nextCursor = wire.nextCursor?.takeIf { it.isNotBlank() },
        )
    }
}

@Serializable
private data class ActivityStreamRequestWire(
    val limit: Int? = null,
    val known: Map<String, Long>? = null,
)

@Serializable
private data class BranchPatchWire(val title: String? = null, val pinned: Boolean? = null)

@Serializable
private data class MarkReadWire(@SerialName("up_to") val upTo: Long? = null)

@Serializable
private data class AckRunsWire(@SerialName("run_ids") val runIds: List<String>)

@Serializable
private data class PrefChangedWire(val topic: String = "*")

@Serializable
private data class ActivityTreesWire(
    val trees: Map<String, ActivityTreeWire> = emptyMap(),
    @SerialName("next_cursor") val nextCursor: String? = null,
)

@Serializable
private data class ActivityTreeWire(
    val deleted: Boolean = false,
    val unchanged: Boolean = false,
    val version: Long = 0L,
    val branches: List<ActivityItemWire> = emptyList(),
)

@Serializable
private data class ActivitySearchWire(val branches: List<ActivityItemWire> = emptyList())

@Serializable
private data class ActivityResponderWire(
    val mode: String? = null,
    val model: String? = null,
    val upstream: String? = null,
    @SerialName("agent_id") val agentId: String? = null,
)

@Serializable
private data class ActivityRunWire(
    @SerialName("run_id") val runId: String = "",
    val status: String = "",
    @SerialName("started_at_ms") val startedAtMs: Long = 0L,
    @SerialName("ended_at_ms") val endedAtMs: Long? = null,
    @SerialName("error_message") val errorMessage: String? = null,
)

@Serializable
private data class ActivityOriginWire(
    @SerialName("parent_tree_id") val parentTreeId: String? = null,
    @SerialName("parent_branch_id") val parentBranchId: String = "",
    @SerialName("parent_title") val parentTitle: String? = null,
    @SerialName("spawned_by_tool_call_id") val spawnedByToolCallId: String? = null,
    @SerialName("spawned_by_agent_name") val spawnedByAgentName: String? = null,
)

@Serializable
private data class ActivityItemWire(
    @SerialName("branch_id") val branchId: String = "",
    val id: String = "",
    @SerialName("tree_id") val treeId: String = "",
    val title: String = "",
    @SerialName("previous_titles") val previousTitles: List<String> = emptyList(),
    val group: String? = null,
    val primary: Boolean = false,
    @SerialName("is_primary") val isPrimary: Boolean? = null,
    val pinned: Boolean = false,
    @SerialName("has_unread") val hasUnread: Boolean = false,
    @SerialName("last_message") val lastMessage: String = "",
    @SerialName("updated_at") val updatedAt: String? = null,
    @SerialName("updated_at_ms") val updatedAtMs: Long? = null,
    val responders: List<ActivityResponderWire> = emptyList(),
    val origin: ActivityOriginWire? = null,
    @SerialName("active_run") val activeRun: ActivityRunWire? = null,
    @SerialName("latest_run") val latestRun: ActivityRunWire? = null,
) {
    fun toDomain(defaultTreeId: String = ""): BranchSummary {
        val resolvedBranchId = branchId.ifBlank { id }
        val resolvedTreeId = treeId.ifBlank { defaultTreeId }
        val resolvedUpdatedMs = updatedAtMs ?: parseIso8601ToEpochMs(updatedAt) ?: 0L
        val responderLabels = responders.mapNotNull { r ->
            r.agentId?.takeIf { it.isNotBlank() }
                ?: r.model?.takeIf { it.isNotBlank() }
                ?: r.mode?.takeIf { it.isNotBlank() }
        }
        return BranchSummary(
            id = resolvedBranchId,
            treeId = resolvedTreeId,
            title = title,
            previousTitles = previousTitles,
            group = group,
            isPrimary = isPrimary ?: primary,
            pinned = pinned,
            hasUnread = hasUnread,
            lastMessage = lastMessage,
            updatedAtMs = resolvedUpdatedMs,
            responders = responderLabels,
            origin = origin?.takeIf { it.parentBranchId.isNotBlank() }?.let {
                SubagentOrigin(
                    parentTreeId = it.parentTreeId,
                    parentBranchId = it.parentBranchId,
                    parentTitle = it.parentTitle,
                    spawnedByToolCallId = it.spawnedByToolCallId,
                    spawnedByAgentName = it.spawnedByAgentName,
                )
            },
            activeRun = activeRun?.toDomain(),
            latestRun = latestRun?.toDomain(),
        )
    }

    private fun ActivityRunWire.toDomain(): BranchRunActivity = BranchRunActivity(
        runId = runId,
        phase = when (status.lowercase()) {
            "running", "streaming" -> RunPhase.STREAMING
            "thinking" -> RunPhase.THINKING
            "running_tool" -> RunPhase.RUNNING_TOOL
            "waiting_question" -> RunPhase.WAITING_QUESTION
            "succeeded", "completed", "done" -> RunPhase.SUCCEEDED
            "failed", "error" -> RunPhase.FAILED
            "cancelled", "canceled" -> RunPhase.CANCELLED
            "interrupted" -> RunPhase.INTERRUPTED
            else -> RunPhase.IDLE
        },
        startedAtMs = startedAtMs,
        endedAtMs = endedAtMs,
        errorMessage = errorMessage,
    )
}
