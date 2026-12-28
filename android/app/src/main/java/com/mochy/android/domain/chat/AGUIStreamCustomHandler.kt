package com.mochy.android.domain.chat

import com.mochy.android.domain.workspace.StreamEnvironmentFocus
import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.decodeFromJsonElement

/**
 * Fold handler for AG-UI `CUSTOM` application events (`todo_update`, `question_pending`,
 * `gate_pending`, `compaction`, `inbox_sync`, `round_discard`, `remnant`, `replay_end`,
 * `reasoning_duration`, and `mochy.stream_reset`).
 */
internal object AGUIStreamCustomHandler {

    fun apply(state: AGUIStreamState, event: AGUIEvent.Custom): AGUIStreamState {
        return when (event.name) {
            "todo_update" -> applyTodoUpdate(state, event.value)
            "question_pending", "question_resolved", "question_updated" -> applyQuestionEvent(state, event.name, event.value)
            "gate_pending", "gate_resolved", "gate_updated" -> applyGateEvent(state, event.name, event.value)
            "compaction", "compaction_started", "compaction_finished", "compaction_failed" ->
                applyCompaction(state, event.name, event.value, event.timestampMs)
            "inbox_sync" -> applyInboxSync(state, event.value)
            "round_discard" -> applyRoundDiscard(state, event.value)
            "remnant" -> applyRemnant(state, event.value, event.timestampMs)
            "replay_end" -> state.copy(replayHoldActive = false)
            "reasoning_duration" -> applyReasoningDuration(state, event.value)
            "machine_mount" -> applyMachineMount(state, event.value, event.timestampMs)
            "mochy.stream_reset" -> state.copy(streamResetRequested = true, replayHoldActive = false)
            else -> state
        }
    }

    private fun applyTodoUpdate(state: AGUIStreamState, value: JsonElement): AGUIStreamState {
        val array = when (value) {
            is JsonArray -> value
            is JsonObject -> value["todos"] as? JsonArray
            else -> null
        } ?: return state
        val parsed = array.mapNotNull { item ->
            decodeOrNull<TodoItem>(item) ?: parseFallbackTodo(item as? JsonObject)
        }
        return state.copy(todos = parsed)
    }

    private fun parseFallbackTodo(obj: JsonObject?): TodoItem? {
        if (obj == null) return null
        val id = obj.str("id") ?: return null
        val content = obj.str("content").orEmpty()
        val status = when (obj.str("status")?.lowercase()) {
            "completed" -> TodoStatus.COMPLETED
            "in_progress" -> TodoStatus.IN_PROGRESS
            "cancelled" -> TodoStatus.CANCELLED
            else -> TodoStatus.PENDING
        }
        return TodoItem(id = id, content = content, status = status)
    }

    private fun applyQuestionEvent(state: AGUIStreamState, name: String, value: JsonElement): AGUIStreamState {
        val obj = value as? JsonObject ?: return state
        val decoded = decodeOrNull<PendingQuestion>(obj) ?: parseFallbackQuestion(state.branchId, obj) ?: return state
        val effective = if (name == "question_resolved" && decoded.status == QuestionLifecycleStatus.PENDING) {
            decoded.copy(status = QuestionLifecycleStatus.ANSWERED)
        } else {
            decoded
        }
        val list = state.pendingQuestions.filterNot { it.questionId == effective.questionId } + effective
        return state.copy(
            pendingQuestions = list,
            phase = recomputeWaitingPhase(state.phase, list, state.pendingGates),
        )
    }

    private fun parseFallbackQuestion(defaultBranchId: String, obj: JsonObject): PendingQuestion? {
        val qid = obj.str("question_id") ?: obj.str("questionId") ?: obj.str("id") ?: return null
        return PendingQuestion(
            questionId = qid,
            branchId = obj.str("branch_id") ?: obj.str("branchId") ?: defaultBranchId,
            toolCallId = obj.str("tool_call_id") ?: obj.str("toolCallId"),
            header = obj.str("header"),
            prompt = obj.str("prompt") ?: obj.str("question").orEmpty(),
            allowMultiple = obj.bool("allow_multiple") ?: obj.bool("allowMultiple") ?: false,
            allowCustomText = obj.bool("allow_custom_text") ?: obj.bool("allowCustomText") ?: true,
        )
    }

    private fun applyGateEvent(state: AGUIStreamState, name: String, value: JsonElement): AGUIStreamState {
        val obj = value as? JsonObject ?: return state
        val decoded = decodeOrNull<GateApproval>(obj) ?: parseFallbackGate(state.branchId, obj) ?: return state
        val effective = if (name == "gate_resolved" && decoded.status == GateApprovalStatus.PENDING) {
            val approved = obj.bool("approved") ?: true
            decoded.copy(status = if (approved) GateApprovalStatus.APPROVED else GateApprovalStatus.REJECTED)
        } else {
            decoded
        }
        val gates = state.pendingGates.filterNot { it.gateId == effective.gateId } + effective
        val updatedMessages = if (effective.toolCallId != null) {
            state.messages.map { msg ->
                msg.copy(
                    parts = msg.parts.map { part ->
                        if (part is MessagePart.ToolUse && part.toolCallId == effective.toolCallId) {
                            val nextToolStatus = when (effective.status) {
                                GateApprovalStatus.PENDING -> ToolCallStatus.WAITING_APPROVAL
                                GateApprovalStatus.APPROVED -> ToolCallStatus.RUNNING
                                else -> ToolCallStatus.FAILED
                            }
                            part.copy(status = nextToolStatus)
                        } else {
                            part
                        }
                    },
                )
            }
        } else {
            state.messages
        }
        return state.copy(
            messages = updatedMessages,
            pendingGates = gates,
            phase = recomputeWaitingPhase(state.phase, state.pendingQuestions, gates),
        )
    }

    private fun parseFallbackGate(defaultBranchId: String, obj: JsonObject): GateApproval? {
        val gid = obj.str("gate_id") ?: obj.str("gateId") ?: obj.str("id") ?: return null
        return GateApproval(
            gateId = gid,
            branchId = obj.str("branch_id") ?: obj.str("branchId") ?: defaultBranchId,
            toolCallId = obj.str("tool_call_id") ?: obj.str("toolCallId"),
            machineName = obj.str("machine_name") ?: obj.str("machineName").orEmpty(),
            toolName = obj.str("tool_name") ?: obj.str("toolName").orEmpty(),
            reason = obj.str("reason") ?: obj.str("question").orEmpty(),
        )
    }

    private fun applyCompaction(
        state: AGUIStreamState,
        name: String,
        value: JsonElement,
        timestampMs: Long,
    ): AGUIStreamState {
        val obj = value as? JsonObject
        val phaseStr = obj?.str("status") ?: obj?.str("phase")
        val summary = obj?.str("summary") ?: state.compactionSummary
        val isWorking = when {
            name == "compaction_started" || phaseStr == "started" || phaseStr == "working" -> true
            name == "compaction_failed" || phaseStr == "failed" -> false
            name == "compaction_finished" || phaseStr == "finished" || phaseStr == "done" -> false
            else -> obj?.bool("working") ?: false
        }
        if (name == "compaction_failed" || phaseStr == "failed") {
            return state.copy(
                compacting = false,
                messages = state.messages.filterNot { msg ->
                    msg.parts.size == 1 && (msg.parts[0] as? MessagePart.CompactionSummary)?.isWorking == true
                },
            )
        }
        val compactionMsgId = obj?.str("message_id") ?: "compaction-${state.activeRunId ?: "branch"}"
        val part = MessagePart.CompactionSummary(summary = summary.orEmpty(), isWorking = isWorking)
        val updated = AGUIStreamReducer.upsertMessage(state, compactionMsgId, MessageRole.SYSTEM, timestampMs) { msg ->
            msg.copy(parts = listOf(part))
        }
        return state.copy(
            compacting = isWorking,
            compactionSummary = summary,
            messages = updated,
        )
    }

    private fun applyInboxSync(state: AGUIStreamState, value: JsonElement): AGUIStreamState {
        val arr = when (value) {
            is JsonArray -> value
            is JsonObject -> (value["items"] as? JsonArray) ?: (value["turns"] as? JsonArray)
            else -> null
        } ?: return state
        val turns = arr.mapNotNull { decodeOrNull<QueuedTurn>(it) }
        return state.copy(inbox = turns)
    }

    private fun applyRoundDiscard(state: AGUIStreamState, value: JsonElement): AGUIStreamState {
        val obj = value as? JsonObject
        val preserved = obj?.bool("preserved") ?: true
        val targetRunId = obj?.str("run_id") ?: obj?.str("runId") ?: state.activeRunId
        val updatedMessages = if (preserved) {
            state.messages.map { msg ->
                val belongsToDiscardedRound = targetRunId != null && msg.runId == targetRunId && msg.role == MessageRole.ASSISTANT
                if (!belongsToDiscardedRound) return@map msg
                msg.copy(
                    superseded = true,
                    parts = msg.parts.map { part ->
                        when (part) {
                            is MessagePart.Text -> part.copy(isLive = false)
                            is MessagePart.Thinking -> part.copy(isLive = false)
                            is MessagePart.ToolUse -> if (part.status == ToolCallStatus.RUNNING || part.status == ToolCallStatus.WAITING_APPROVAL) {
                                part.copy(status = ToolCallStatus.INTERRUPTED)
                            } else {
                                part
                            }
                            else -> part
                        }
                    },
                )
            }
        } else {
            state.messages.filterNot { targetRunId != null && it.runId == targetRunId && it.role == MessageRole.ASSISTANT }
        }
        return state.copy(
            messages = updatedMessages,
            pendingQuestions = state.pendingQuestions.map {
                if (it.isPending) it.copy(status = QuestionLifecycleStatus.SUPERSEDED) else it
            },
            pendingGates = state.pendingGates.map {
                if (it.isPending) it.copy(status = GateApprovalStatus.SUPERSEDED) else it
            },
        )
    }

    private fun applyRemnant(state: AGUIStreamState, value: JsonElement, timestampMs: Long): AGUIStreamState {
        val obj = value as? JsonObject ?: return state
        val runId = obj.str("run_id") ?: obj.str("runId") ?: state.activeRunId
        val msgId = obj.str("message_id") ?: obj.str("messageId") ?: "remnant-${runId ?: "live"}"
        val text = obj.str("text") ?: obj.str("content").orEmpty()
        val thinking = obj.str("thinking") ?: obj.str("reasoning").orEmpty()
        val thinkingDurationMs = obj.long("reasoning_ms") ?: obj.long("duration_ms")
        val offset = obj.long("offset") ?: obj.long("seq")

        val toolParts = (obj["tool_calls"] as? JsonArray)?.mapNotNull { item ->
            val tc = item as? JsonObject ?: return@mapNotNull null
            val id = tc.str("id") ?: tc.str("tool_call_id") ?: tc.str("toolCallId") ?: return@mapNotNull null
            val name = tc.str("name") ?: tc.str("tool_name") ?: tc.str("toolCallName").orEmpty()
            val args = tc.str("arguments") ?: tc.str("arguments_json").orEmpty()
            val complete = tc.bool("args_complete") ?: false
            MessagePart.ToolUse(
                toolCallId = id,
                toolName = name,
                argumentsJson = args,
                status = ToolCallStatus.RUNNING,
                argsComplete = complete,
            )
        }.orEmpty()

        val parts = buildList {
            if (thinking.isNotEmpty()) {
                add(MessagePart.Thinking(id = "$msgId-thinking", text = thinking, durationMs = thinkingDurationMs, isLive = text.isEmpty() && toolParts.isEmpty()))
            }
            addAll(toolParts)
            if (text.isNotEmpty()) {
                add(MessagePart.Text(text = text, isLive = true))
            }
        }

        val withRun = state.copy(activeRunId = runId ?: state.activeRunId)
        val updatedMessages = if (parts.isNotEmpty()) {
            AGUIStreamReducer.upsertMessage(withRun, msgId, MessageRole.ASSISTANT, timestampMs) { msg ->
                msg.copy(runId = runId ?: msg.runId, parts = parts)
            }
        } else {
            withRun.messages
        }
        val nextPhase = when {
            text.isNotEmpty() -> RunPhase.STREAMING
            toolParts.isNotEmpty() -> RunPhase.RUNNING_TOOL
            thinking.isNotEmpty() -> RunPhase.THINKING
            else -> withRun.phase
        }
        val nextCursor = if (offset != null && offset > withRun.cursor.lastSeq) {
            withRun.cursor.copy(lastSeq = offset)
        } else {
            withRun.cursor
        }
        return withRun.copy(
            messages = updatedMessages,
            phase = nextPhase,
            cursor = nextCursor,
            requestedOffset = offset ?: withRun.requestedOffset,
        )
    }

    private fun applyReasoningDuration(state: AGUIStreamState, value: JsonElement): AGUIStreamState {
        val obj = value as? JsonObject ?: return state
        val durationMs = obj.long("duration_ms") ?: obj.long("durationMs") ?: return state
        val targetMsgId = obj.str("message_id") ?: obj.str("messageId")
        val updated = state.messages.map { msg ->
            if (targetMsgId != null && msg.id != targetMsgId) return@map msg
            msg.copy(
                parts = msg.parts.map { part ->
                    if (part is MessagePart.Thinking) part.copy(durationMs = durationMs) else part
                },
            )
        }
        return state.copy(messages = updated)
    }

    private fun applyMachineMount(state: AGUIStreamState, value: JsonElement, timestampMs: Long): AGUIStreamState {
        val mid = (value as? JsonObject)?.str("machine_id")?.trim()?.takeIf { it.isNotEmpty() } ?: return state
        return state.copy(
            latestEnvironmentFocus = StreamEnvironmentFocus.Machine(mid),
            latestEnvironmentFocusKey = "mount:$timestampMs:$mid",
        )
    }

    private fun recomputeWaitingPhase(
        current: RunPhase,
        questions: List<PendingQuestion>,
        gates: List<GateApproval>,
    ): RunPhase = when {
        questions.any { it.isPending } || gates.any { it.isPending } -> RunPhase.WAITING_QUESTION
        current == RunPhase.WAITING_QUESTION -> RunPhase.RUNNING_TOOL
        else -> current
    }

    private inline fun <reified T> decodeOrNull(element: JsonElement): T? =
        try {
            AGUIEventCodec.json.decodeFromJsonElement<T>(element)
        } catch (e: SerializationException) {
            null
        } catch (e: IllegalArgumentException) {
            null
        }
}
