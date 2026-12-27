package com.mochy.android.domain.chat

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement

/**
 * Exact SSE chunk and sequence cursor for AG-UI 1.0 (`?profile=3&remnant=1`) resumable streams.
 */
@Serializable
data class AGUICursor(
    @SerialName("chunk_id")
    val chunkId: String = "",
    @SerialName("applied_in_chunk")
    val appliedInChunk: Int = 0,
    @SerialName("last_seq")
    val lastSeq: Long = 0L,
)

/**
 * Typed AG-UI 1.0 protocol events (`internal/agui`) emitted over `GET /api/branches/{id}/events`.
 */
sealed interface AGUIEvent {
    val timestampMs: Long
    val subagentRunId: String?

    data class RunStarted(
        val threadId: String,
        val runId: String,
        val protocolVersion: String = "1.0",
        val parentRunId: String? = null,
        val resumeOffset: Long? = null,
        val liveOffset: Long? = null,
        val roundAfterMessageId: String? = null,
        override val timestampMs: Long = 0L,
        override val subagentRunId: String? = null,
    ) : AGUIEvent

    data class RunFinished(
        val threadId: String,
        val runId: String,
        val outcomeType: String = "success",
        val pendingToolCallIds: List<String> = emptyList(),
        val usage: UsageSnapshot? = null,
        override val timestampMs: Long = 0L,
        override val subagentRunId: String? = null,
    ) : AGUIEvent

    data class RunError(
        val message: String,
        val code: String? = null,
        val usage: UsageSnapshot? = null,
        override val timestampMs: Long = 0L,
        override val subagentRunId: String? = null,
    ) : AGUIEvent

    data class StepStarted(
        val stepName: String,
        override val timestampMs: Long = 0L,
        override val subagentRunId: String? = null,
    ) : AGUIEvent

    data class StepFinished(
        val stepName: String,
        override val timestampMs: Long = 0L,
        override val subagentRunId: String? = null,
    ) : AGUIEvent

    data class TextMessageStart(
        val messageId: String,
        val role: MessageRole = MessageRole.ASSISTANT,
        val name: String? = null,
        override val timestampMs: Long = 0L,
        override val subagentRunId: String? = null,
    ) : AGUIEvent

    data class TextMessageContent(
        val messageId: String,
        val delta: String,
        override val timestampMs: Long = 0L,
        override val subagentRunId: String? = null,
    ) : AGUIEvent

    data class TextMessageEnd(
        val messageId: String,
        override val timestampMs: Long = 0L,
        override val subagentRunId: String? = null,
    ) : AGUIEvent

    data class ReasoningStart(
        val messageId: String,
        override val timestampMs: Long = 0L,
        override val subagentRunId: String? = null,
    ) : AGUIEvent

    data class ReasoningContent(
        val messageId: String,
        val delta: String,
        override val timestampMs: Long = 0L,
        override val subagentRunId: String? = null,
    ) : AGUIEvent

    data class ReasoningEnd(
        val messageId: String,
        val durationMs: Long? = null,
        override val timestampMs: Long = 0L,
        override val subagentRunId: String? = null,
    ) : AGUIEvent

    data class ToolCallStart(
        val toolCallId: String,
        val toolCallName: String,
        val parentMessageId: String? = null,
        override val timestampMs: Long = 0L,
        override val subagentRunId: String? = null,
    ) : AGUIEvent

    data class ToolCallArgs(
        val toolCallId: String,
        val delta: String,
        override val timestampMs: Long = 0L,
        override val subagentRunId: String? = null,
    ) : AGUIEvent

    data class ToolCallEnd(
        val toolCallId: String,
        override val timestampMs: Long = 0L,
        override val subagentRunId: String? = null,
    ) : AGUIEvent

    data class ToolCallResult(
        val messageId: String,
        val toolCallId: String,
        val content: String,
        val isError: Boolean = false,
        override val timestampMs: Long = 0L,
        override val subagentRunId: String? = null,
    ) : AGUIEvent

    data class StateSnapshot(
        val snapshot: JsonElement,
        override val timestampMs: Long = 0L,
        override val subagentRunId: String? = null,
    ) : AGUIEvent

    data class StateDelta(
        val delta: JsonArray,
        override val timestampMs: Long = 0L,
        override val subagentRunId: String? = null,
    ) : AGUIEvent

    data class MessagesSnapshot(
        val messages: List<ChatMessage>,
        override val timestampMs: Long = 0L,
        override val subagentRunId: String? = null,
    ) : AGUIEvent

    data class Custom(
        val name: String,
        val value: JsonElement,
        override val timestampMs: Long = 0L,
        override val subagentRunId: String? = null,
    ) : AGUIEvent

    data class Unknown(
        val rawType: String,
        override val timestampMs: Long = 0L,
        override val subagentRunId: String? = null,
    ) : AGUIEvent
}
