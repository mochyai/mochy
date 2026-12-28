package com.mochy.android.domain.chat

import com.mochy.android.domain.workspace.parseEnvironmentToolFocus
import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.JsonObject

/**
 * Tool-call lifecycle reducer helper for [AGUIStreamReducer] (`TOOL_CALL_START/ARGS/END/RESULT`).
 */
internal object AGUIStreamToolReducer {

    fun reduceStart(state: AGUIStreamState, event: AGUIEvent.ToolCallStart): AGUIStreamState {
        val targetId = event.parentMessageId?.takeIf { it.isNotEmpty() }
            ?: AGUIStreamReducer.resolveActiveAssistantId(state, "tool-host-${event.toolCallId}")
        val updated = AGUIStreamReducer.upsertMessage(state, targetId, MessageRole.ASSISTANT, event.timestampMs) { msg ->
            val exists = msg.parts.any { it is MessagePart.ToolUse && it.toolCallId == event.toolCallId }
            if (exists) {
                msg
            } else {
                msg.copy(
                    parts = msg.parts + MessagePart.ToolUse(
                        toolCallId = event.toolCallId,
                        toolName = event.toolCallName,
                        status = ToolCallStatus.RUNNING,
                    ),
                )
            }
        }
        return state.copy(messages = updated, phase = RunPhase.RUNNING_TOOL)
    }

    fun reduceArgs(state: AGUIStreamState, event: AGUIEvent.ToolCallArgs): AGUIStreamState {
        val updated = state.messages.map { msg ->
            msg.copy(
                parts = msg.parts.map { part ->
                    if (part is MessagePart.ToolUse && part.toolCallId == event.toolCallId) {
                        part.copy(argumentsJson = part.argumentsJson + event.delta)
                    } else {
                        part
                    }
                },
            )
        }
        return state.copy(messages = updated, phase = RunPhase.RUNNING_TOOL)
    }

    fun reduceEnd(state: AGUIStreamState, event: AGUIEvent.ToolCallEnd): AGUIStreamState {
        val updated = state.messages.map { msg ->
            msg.copy(
                parts = msg.parts.map { part ->
                    if (part is MessagePart.ToolUse && part.toolCallId == event.toolCallId) {
                        part.copy(argsComplete = true)
                    } else {
                        part
                    }
                },
            )
        }
        return state.copy(messages = updated)
    }

    fun reduceResult(state: AGUIStreamState, event: AGUIEvent.ToolCallResult): AGUIStreamState {
        val payloadError = extractJsonErrorField(event.content)
        val failed = event.isError || payloadError != null
        val nextStatus = if (failed) ToolCallStatus.FAILED else ToolCallStatus.SUCCEEDED
        var resolvedToolName: String? = null
        val updated = state.messages.map { msg ->
            val hasMatchingCall = msg.parts.any { it is MessagePart.ToolUse && it.toolCallId == event.toolCallId }
            if (!hasMatchingCall) return@map msg
            val updatedParts = msg.parts.map { part ->
                if (part is MessagePart.ToolUse && part.toolCallId == event.toolCallId) {
                    resolvedToolName = part.toolName
                    part.copy(
                        status = nextStatus,
                        argsComplete = true,
                        errorMessage = payloadError ?: part.errorMessage,
                    )
                } else {
                    part
                }
            }.filterNot { it is MessagePart.ToolOutput && it.toolCallId == event.toolCallId } +
                MessagePart.ToolOutput(
                    toolCallId = event.toolCallId,
                    messageId = event.messageId,
                    content = event.content,
                    isError = failed,
                )
            msg.copy(parts = updatedParts)
        }
        val parsedFocus = if (!failed && resolvedToolName != null) {
            parseEnvironmentToolFocus(resolvedToolName!!, event.content)
        } else {
            null
        }
        return state.copy(
            messages = updated,
            latestEnvironmentFocus = parsedFocus ?: state.latestEnvironmentFocus,
            latestEnvironmentFocusKey = if (parsedFocus != null) "tool:${event.toolCallId}" else state.latestEnvironmentFocusKey,
        )
    }

    private fun extractJsonErrorField(raw: String): String? {
        val trimmed = raw.trim()
        if (!trimmed.startsWith("{") || !trimmed.endsWith("}")) return null
        return try {
            val obj = AGUIEventCodec.json.parseToJsonElement(trimmed) as? JsonObject
            obj?.str("error")?.takeIf { it.isNotBlank() }
        } catch (e: SerializationException) {
            null
        } catch (e: IllegalArgumentException) {
            null
        }
    }
}
