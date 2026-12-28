package com.mochy.android.domain.chat

import com.mochy.android.domain.workspace.StreamEnvironmentFocus
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject

/**
 * Immutable folded branch state produced by [AGUIStreamReducer] across live streaming and remnant replay.
 */
data class AGUIStreamState(
    val branchId: String = "",
    val activeRunId: String? = null,
    val phase: RunPhase = RunPhase.IDLE,
    val messages: List<ChatMessage> = emptyList(),
    val todos: List<TodoItem> = emptyList(),
    val pendingQuestions: List<PendingQuestion> = emptyList(),
    val pendingGates: List<GateApproval> = emptyList(),
    val inbox: List<QueuedTurn> = emptyList(),
    val sharedState: JsonObject = JsonObject(emptyMap()),
    val usage: UsageSnapshot? = null,
    val errorMessage: String? = null,
    val errorCode: String? = null,
    val cursor: AGUICursor = AGUICursor(),
    val requestedOffset: Long = 0L,
    val replaySkipChunkId: String? = null,
    val replaySkipRemaining: Int = 0,
    val replayHoldActive: Boolean = false,
    val needsResync: Boolean = false,
    val streamResetRequested: Boolean = false,
    val compacting: Boolean = false,
    val compactionSummary: String? = null,
    val latestEnvironmentFocus: StreamEnvironmentFocus? = null,
    val latestEnvironmentFocusKey: String? = null,
)

/**
 * Pure deterministic reducer for AG-UI 1.0 (`?profile=3&remnant=1`) streams.
 * Guarantees crash-only resumption equivalence when reconnecting at any event boundary.
 */
object AGUIStreamReducer {

    fun prepareForReconnect(state: AGUIStreamState, requestedOffset: Long = state.cursor.lastSeq): AGUIStreamState =
        state.copy(
            requestedOffset = requestedOffset,
            replaySkipChunkId = state.cursor.chunkId.ifEmpty { null },
            replaySkipRemaining = state.cursor.appliedInChunk,
            streamResetRequested = false,
        )

    fun reduceRawJson(
        state: AGUIStreamState,
        rawJson: String,
        sseEventId: String? = null,
        eventSeq: Long? = null,
    ): AGUIStreamState {
        val decoded = AGUIEventCodec.decodeJson(rawJson) ?: return state
        return reduce(state, decoded, sseEventId = sseEventId, eventSeq = eventSeq)
    }

    fun reduceAll(initial: AGUIStreamState, events: Iterable<AGUIEvent>): AGUIStreamState =
        events.fold(initial) { acc, ev -> reduce(acc, ev) }

    fun reduce(
        state: AGUIStreamState,
        event: AGUIEvent,
        sseEventId: String? = null,
        eventSeq: Long? = null,
    ): AGUIStreamState {
        if (!sseEventId.isNullOrEmpty() &&
            sseEventId == state.replaySkipChunkId &&
            state.replaySkipRemaining > 0
        ) {
            val remaining = state.replaySkipRemaining - 1
            return state.copy(
                replaySkipRemaining = remaining,
                replaySkipChunkId = if (remaining == 0) null else state.replaySkipChunkId,
            )
        }

        val seqGap = eventSeq != null && state.cursor.lastSeq > 0L && eventSeq > state.cursor.lastSeq + 1L
        val nextCursor = advanceCursor(state.cursor, sseEventId, eventSeq)
        val base = state.copy(
            cursor = nextCursor,
            replaySkipChunkId = null,
            replaySkipRemaining = 0,
            needsResync = state.needsResync || seqGap,
        )
        if (seqGap) return base

        return when (event) {
            is AGUIEvent.RunStarted -> reduceRunStarted(base, event)
            is AGUIEvent.RunFinished -> reduceRunFinished(base, event)
            is AGUIEvent.RunError -> reduceRunError(base, event)
            is AGUIEvent.StepStarted, is AGUIEvent.StepFinished, is AGUIEvent.Unknown -> base
            is AGUIEvent.TextMessageStart -> reduceTextStart(base, event)
            is AGUIEvent.TextMessageContent -> reduceTextContent(base, event)
            is AGUIEvent.TextMessageEnd -> reduceTextEnd(base, event)
            is AGUIEvent.ReasoningStart -> reduceReasoningStart(base, event)
            is AGUIEvent.ReasoningContent -> reduceReasoningContent(base, event)
            is AGUIEvent.ReasoningEnd -> reduceReasoningEnd(base, event)
            is AGUIEvent.ToolCallStart -> AGUIStreamToolReducer.reduceStart(base, event)
            is AGUIEvent.ToolCallArgs -> AGUIStreamToolReducer.reduceArgs(base, event)
            is AGUIEvent.ToolCallEnd -> AGUIStreamToolReducer.reduceEnd(base, event)
            is AGUIEvent.ToolCallResult -> AGUIStreamToolReducer.reduceResult(base, event)
            is AGUIEvent.StateSnapshot -> base.copy(
                sharedState = (event.snapshot as? JsonObject) ?: JsonObject(emptyMap()),
            )
            is AGUIEvent.StateDelta -> base.copy(
                sharedState = applyTopLevelPatch(base.sharedState, event.delta),
            )
            is AGUIEvent.MessagesSnapshot -> reconcileMessagesSnapshot(base, event.messages)
            is AGUIEvent.Custom -> AGUIStreamCustomHandler.apply(base, event)
        }
    }

    private fun reduceRunStarted(state: AGUIStreamState, event: AGUIEvent.RunStarted): AGUIStreamState {
        val offsetGap = event.resumeOffset != null && event.resumeOffset > state.requestedOffset
        val missingAnchor = !event.roundAfterMessageId.isNullOrEmpty() &&
            state.messages.none { it.id == event.roundAfterMessageId }
        if (offsetGap || missingAnchor) {
            return state.copy(needsResync = true, replayHoldActive = false)
        }
        return state.copy(
            branchId = state.branchId.ifEmpty { event.threadId },
            activeRunId = event.runId,
            phase = RunPhase.THINKING,
            errorMessage = null,
            errorCode = null,
            replayHoldActive = event.liveOffset != null && event.liveOffset > 0L,
        )
    }

    private fun reduceRunFinished(state: AGUIStreamState, event: AGUIEvent.RunFinished): AGUIStreamState {
        val hasWaitingPrompt = state.pendingQuestions.any { it.isPending } || state.pendingGates.any { it.isPending }
        val nextPhase = when {
            event.outcomeType == "cancelled" -> RunPhase.CANCELLED
            event.outcomeType == "interrupt" || hasWaitingPrompt -> RunPhase.WAITING_QUESTION
            else -> RunPhase.SUCCEEDED
        }
        val finalizedMessages = state.messages.map { msg ->
            if (msg.runId != null && msg.runId != event.runId) return@map msg
            msg.copy(
                parts = msg.parts.map { part ->
                    when (part) {
                        is MessagePart.Text -> part.copy(isLive = false)
                        is MessagePart.Thinking -> part.copy(isLive = false)
                        is MessagePart.ToolUse -> if (nextPhase == RunPhase.CANCELLED && part.status == ToolCallStatus.RUNNING) {
                            part.copy(status = ToolCallStatus.INTERRUPTED)
                        } else {
                            part
                        }
                        else -> part
                    }
                },
            )
        }
        return state.copy(
            phase = nextPhase,
            messages = finalizedMessages,
            usage = event.usage ?: state.usage,
            replayHoldActive = false,
            compacting = false,
        )
    }

    private fun reduceRunError(state: AGUIStreamState, event: AGUIEvent.RunError): AGUIStreamState {
        val interruptedMessages = state.messages.map { msg ->
            msg.copy(
                parts = msg.parts.map { part ->
                    when (part) {
                        is MessagePart.Text -> part.copy(isLive = false)
                        is MessagePart.Thinking -> part.copy(isLive = false)
                        is MessagePart.ToolUse -> if (part.status == ToolCallStatus.RUNNING) {
                            part.copy(status = ToolCallStatus.INTERRUPTED)
                        } else {
                            part
                        }
                        else -> part
                    }
                },
            )
        }
        return state.copy(
            phase = RunPhase.FAILED,
            messages = interruptedMessages,
            errorMessage = event.message,
            errorCode = event.code,
            usage = event.usage ?: state.usage,
            replayHoldActive = false,
            compacting = false,
        )
    }

    private fun reduceTextStart(state: AGUIStreamState, event: AGUIEvent.TextMessageStart): AGUIStreamState {
        val updated = upsertMessage(state, event.messageId, event.role, event.timestampMs) { msg ->
            val hasLiveText = msg.parts.any { it is MessagePart.Text && it.isLive }
            if (hasLiveText) msg else msg.copy(parts = msg.parts + MessagePart.Text(text = "", isLive = true))
        }
        return state.copy(messages = updated, phase = RunPhase.STREAMING)
    }

    private fun reduceTextContent(state: AGUIStreamState, event: AGUIEvent.TextMessageContent): AGUIStreamState {
        val msgId = event.messageId.ifEmpty { state.activeRunId ?: "live-text" }
        val updated = upsertMessage(state, msgId, MessageRole.ASSISTANT, event.timestampMs) { msg ->
            val lastIdx = msg.parts.indexOfLast { it is MessagePart.Text }
            val nextParts = if (lastIdx >= 0) {
                val prev = msg.parts[lastIdx] as MessagePart.Text
                msg.parts.toMutableList().apply { set(lastIdx, prev.copy(text = prev.text + event.delta, isLive = true)) }
            } else {
                msg.parts + MessagePart.Text(text = event.delta, isLive = true)
            }
            msg.copy(parts = nextParts, contentEndAtMs = event.timestampMs.takeIf { it > 0L } ?: msg.contentEndAtMs)
        }
        return state.copy(messages = updated, phase = RunPhase.STREAMING)
    }

    private fun reduceTextEnd(state: AGUIStreamState, event: AGUIEvent.TextMessageEnd): AGUIStreamState {
        val updated = state.messages.map { msg ->
            if (msg.id != event.messageId) return@map msg
            msg.copy(
                parts = msg.parts.map { if (it is MessagePart.Text) it.copy(isLive = false) else it },
                contentEndAtMs = event.timestampMs.takeIf { it > 0L } ?: msg.contentEndAtMs,
            )
        }
        return state.copy(messages = updated)
    }

    private fun reduceReasoningStart(state: AGUIStreamState, event: AGUIEvent.ReasoningStart): AGUIStreamState {
        val targetId = resolveActiveAssistantId(state, event.messageId)
        val updated = upsertMessage(state, targetId, MessageRole.ASSISTANT, event.timestampMs) { msg ->
            val existing = msg.parts.any { it is MessagePart.Thinking && it.id == event.messageId }
            if (existing) {
                msg
            } else {
                msg.copy(parts = msg.parts + MessagePart.Thinking(id = event.messageId, text = "", isLive = true))
            }
        }
        return state.copy(messages = updated, phase = RunPhase.THINKING)
    }

    private fun reduceReasoningContent(state: AGUIStreamState, event: AGUIEvent.ReasoningContent): AGUIStreamState {
        val targetId = resolveActiveAssistantId(state, event.messageId)
        val updated = upsertMessage(state, targetId, MessageRole.ASSISTANT, event.timestampMs) { msg ->
            val idx = msg.parts.indexOfLast { it is MessagePart.Thinking && (it.id == event.messageId || it.isLive) }
            val nextParts = if (idx >= 0) {
                val prev = msg.parts[idx] as MessagePart.Thinking
                msg.parts.toMutableList().apply { set(idx, prev.copy(text = prev.text + event.delta, isLive = true)) }
            } else {
                msg.parts + MessagePart.Thinking(id = event.messageId, text = event.delta, isLive = true)
            }
            msg.copy(parts = nextParts)
        }
        return state.copy(messages = updated, phase = RunPhase.THINKING)
    }

    private fun reduceReasoningEnd(state: AGUIStreamState, event: AGUIEvent.ReasoningEnd): AGUIStreamState {
        val updated = state.messages.map { msg ->
            msg.copy(
                parts = msg.parts.map { part ->
                    if (part is MessagePart.Thinking && (part.id == event.messageId || part.isLive)) {
                        part.copy(isLive = false, durationMs = event.durationMs ?: part.durationMs)
                    } else {
                        part
                    }
                },
            )
        }
        return state.copy(messages = updated)
    }

    private fun reconcileMessagesSnapshot(state: AGUIStreamState, snapshot: List<ChatMessage>): AGUIStreamState {
        if (snapshot.isEmpty()) return state
        val byId = state.messages.associateBy { it.id }.toMutableMap()
        for (incoming in snapshot) {
            byId[incoming.id] = incoming
        }
        return state.copy(messages = byId.values.toList())
    }

    private fun applyTopLevelPatch(current: JsonObject, delta: JsonArray): JsonObject {
        val map = current.toMutableMap()
        for (entry in delta) {
            val opObj = entry as? JsonObject ?: continue
            val op = opObj.str("op") ?: continue
            val rawPath = opObj.str("path")?.removePrefix("/") ?: continue
            if (rawPath.isEmpty() || rawPath.contains('/')) continue
            when (op) {
                "add", "replace" -> map[rawPath] = opObj["value"] ?: JsonObject(emptyMap())
                "remove" -> map.remove(rawPath)
            }
        }
        return JsonObject(map)
    }

    internal fun resolveActiveAssistantId(state: AGUIStreamState, fallbackId: String): String =
        state.messages.lastOrNull {
            it.role == MessageRole.ASSISTANT && !it.superseded && (state.activeRunId == null || it.runId == state.activeRunId)
        }?.id ?: fallbackId

    internal fun upsertMessage(
        state: AGUIStreamState,
        messageId: String,
        role: MessageRole,
        timestampMs: Long,
        transform: (ChatMessage) -> ChatMessage,
    ): List<ChatMessage> {
        val idx = state.messages.indexOfFirst { it.id == messageId }
        return if (idx >= 0) {
            state.messages.toMutableList().apply { set(idx, transform(this[idx])) }
        } else {
            val created = ChatMessage(
                id = messageId,
                branchId = state.branchId,
                runId = state.activeRunId,
                role = role,
                createdAtMs = timestampMs,
                contentStartAtMs = timestampMs.takeIf { it > 0L },
            )
            state.messages + transform(created)
        }
    }

    private fun advanceCursor(prev: AGUICursor, sseEventId: String?, eventSeq: Long?): AGUICursor {
        val nextSeq = eventSeq ?: (prev.lastSeq + 1L)
        return when {
            sseEventId.isNullOrEmpty() -> prev.copy(lastSeq = nextSeq)
            sseEventId == prev.chunkId -> prev.copy(appliedInChunk = prev.appliedInChunk + 1, lastSeq = nextSeq)
            else -> AGUICursor(chunkId = sseEventId, appliedInChunk = 1, lastSeq = nextSeq)
        }
    }
}
