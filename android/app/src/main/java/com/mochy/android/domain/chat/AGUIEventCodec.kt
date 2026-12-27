package com.mochy.android.domain.chat

import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.longOrNull

/**
 * Tolerant AG-UI 1.0 JSON decoder mapping protocol event envelopes into [AGUIEvent].
 */
object AGUIEventCodec {
    internal val json = Json {
        ignoreUnknownKeys = true
        isLenient = false
    }

    fun decodeJson(rawJson: String): AGUIEvent? {
        val trimmed = rawJson.trim()
        if (trimmed.isEmpty() || trimmed.startsWith(":")) return null
        val root = try {
            json.parseToJsonElement(trimmed) as? JsonObject ?: return null
        } catch (e: SerializationException) {
            return null
        } catch (e: IllegalArgumentException) {
            return null
        }

        val type = root.str("type") ?: return null
        val ts = root.long("timestamp") ?: 0L
        val subId = root.str("subagentRunId")
        val meta = root["metadata"] as? JsonObject

        return when (type) {
            "RUN_STARTED" -> AGUIEvent.RunStarted(
                threadId = root.str("threadId").orEmpty(),
                runId = root.str("runId").orEmpty(),
                protocolVersion = root.str("protocolVersion") ?: "1.0",
                parentRunId = root.str("parentRunId"),
                resumeOffset = root.long("resumeOffset") ?: meta?.long("resumeOffset") ?: meta?.long("resume_offset"),
                liveOffset = root.long("liveOffset") ?: meta?.long("liveOffset") ?: meta?.long("live_offset"),
                roundAfterMessageId = root.str("roundAfter") ?: meta?.str("roundAfter") ?: meta?.str("round_after"),
                timestampMs = ts,
                subagentRunId = subId,
            )

            "RUN_FINISHED" -> {
                val outcomeObj = root["outcome"] as? JsonObject
                val pendingIds = (outcomeObj?.get("pendingToolCallIds") as? JsonArray)
                    ?.mapNotNull { (it as? JsonPrimitive)?.contentOrNull }
                    .orEmpty()
                AGUIEvent.RunFinished(
                    threadId = root.str("threadId").orEmpty(),
                    runId = root.str("runId").orEmpty(),
                    outcomeType = outcomeObj?.str("type") ?: "success",
                    pendingToolCallIds = pendingIds,
                    usage = parseUsage(root["usage"]),
                    timestampMs = ts,
                    subagentRunId = subId,
                )
            }

            "RUN_ERROR" -> AGUIEvent.RunError(
                message = root.str("message").orEmpty(),
                code = root.str("code"),
                usage = parseUsage(root["usage"]),
                timestampMs = ts,
                subagentRunId = subId,
            )

            "STEP_STARTED" -> AGUIEvent.StepStarted(root.str("stepName").orEmpty(), ts, subId)
            "STEP_FINISHED" -> AGUIEvent.StepFinished(root.str("stepName").orEmpty(), ts, subId)

            "TEXT_MESSAGE_START" -> AGUIEvent.TextMessageStart(
                messageId = root.str("messageId").orEmpty(),
                role = parseRole(root.str("role")),
                name = root.str("name"),
                timestampMs = ts,
                subagentRunId = subId,
            )

            "TEXT_MESSAGE_CONTENT", "TEXT_MESSAGE_CHUNK" -> AGUIEvent.TextMessageContent(
                messageId = root.str("messageId").orEmpty(),
                delta = root.str("delta").orEmpty(),
                timestampMs = ts,
                subagentRunId = subId,
            )

            "TEXT_MESSAGE_END" -> AGUIEvent.TextMessageEnd(root.str("messageId").orEmpty(), ts, subId)

            "REASONING_START", "REASONING_MESSAGE_START", "THINKING_START", "THINKING_TEXT_MESSAGE_START" ->
                AGUIEvent.ReasoningStart(root.str("messageId") ?: "reasoning", ts, subId)

            "REASONING_MESSAGE_CONTENT", "REASONING_MESSAGE_CHUNK",
            "THINKING_CONTENT", "THINKING_TEXT_MESSAGE_CONTENT",
            -> AGUIEvent.ReasoningContent(
                messageId = root.str("messageId") ?: "reasoning",
                delta = root.str("delta").orEmpty(),
                timestampMs = ts,
                subagentRunId = subId,
            )

            "REASONING_END", "REASONING_MESSAGE_END", "THINKING_END", "THINKING_TEXT_MESSAGE_END" ->
                AGUIEvent.ReasoningEnd(
                    messageId = root.str("messageId") ?: "reasoning",
                    durationMs = root.long("durationMs") ?: meta?.long("duration_ms"),
                    timestampMs = ts,
                    subagentRunId = subId,
                )

            "TOOL_CALL_START" -> AGUIEvent.ToolCallStart(
                toolCallId = root.str("toolCallId").orEmpty(),
                toolCallName = root.str("toolCallName").orEmpty(),
                parentMessageId = root.str("parentMessageId"),
                timestampMs = ts,
                subagentRunId = subId,
            )

            "TOOL_CALL_ARGS", "TOOL_CALL_CHUNK" -> AGUIEvent.ToolCallArgs(
                toolCallId = root.str("toolCallId").orEmpty(),
                delta = root.str("delta").orEmpty(),
                timestampMs = ts,
                subagentRunId = subId,
            )

            "TOOL_CALL_END" -> AGUIEvent.ToolCallEnd(root.str("toolCallId").orEmpty(), ts, subId)

            "TOOL_CALL_RESULT" -> AGUIEvent.ToolCallResult(
                messageId = root.str("messageId").orEmpty(),
                toolCallId = root.str("toolCallId").orEmpty(),
                content = extractContentText(root["content"]),
                isError = (root["isError"] as? JsonPrimitive)?.booleanOrNull
                    ?: (meta?.get("is_error") as? JsonPrimitive)?.booleanOrNull
                    ?: false,
                timestampMs = ts,
                subagentRunId = subId,
            )

            "STATE_SNAPSHOT" -> AGUIEvent.StateSnapshot(
                snapshot = root["snapshot"] ?: JsonObject(emptyMap()),
                timestampMs = ts,
                subagentRunId = subId,
            )

            "STATE_DELTA" -> AGUIEvent.StateDelta(
                delta = (root["delta"] as? JsonArray) ?: JsonArray(emptyList()),
                timestampMs = ts,
                subagentRunId = subId,
            )

            "MESSAGES_SNAPSHOT" -> AGUIEvent.MessagesSnapshot(
                messages = parseMessagesArray(root["messages"]),
                timestampMs = ts,
                subagentRunId = subId,
            )

            "CUSTOM" -> AGUIEvent.Custom(
                name = root.str("name").orEmpty(),
                value = root["value"] ?: JsonObject(emptyMap()),
                timestampMs = ts,
                subagentRunId = subId,
            )

            else -> AGUIEvent.Unknown(rawType = type, timestampMs = ts, subagentRunId = subId)
        }
    }

    private fun parseRole(raw: String?): MessageRole = when (raw?.lowercase()) {
        "user" -> MessageRole.USER
        "system", "developer" -> MessageRole.SYSTEM
        "tool" -> MessageRole.TOOL
        else -> MessageRole.ASSISTANT
    }

    private fun extractContentText(element: JsonElement?): String = when (element) {
        null -> ""
        is JsonPrimitive -> element.contentOrNull.orEmpty()
        is JsonArray -> element.joinToString("") { part ->
            (part as? JsonObject)?.str("text") ?: (part as? JsonPrimitive)?.contentOrNull.orEmpty()
        }
        else -> element.toString()
    }

    private fun parseUsage(element: JsonElement?): UsageSnapshot? = when (element) {
        is JsonObject -> UsageSnapshot(
            inputTokens = element.long("inputTokens") ?: element.long("input_tokens") ?: 0L,
            outputTokens = element.long("outputTokens") ?: element.long("output_tokens") ?: 0L,
            totalTokens = element.long("totalTokens") ?: element.long("total_tokens") ?: 0L,
            reasoningTokens = element.long("reasoningTokens") ?: element.long("reasoning_tokens") ?: 0L,
            cachedInputTokens = element.long("cachedInputTokens") ?: element.long("cached_input_tokens") ?: 0L,
            cacheWriteInputTokens = element.long("cacheWriteInputTokens") ?: element.long("cache_write_input_tokens") ?: 0L,
            rounds = 1,
        )
        is JsonArray -> {
            val items = element.mapNotNull { parseUsage(it) }
            if (items.isEmpty()) {
                null
            } else {
                UsageSnapshot(
                    inputTokens = items.sumOf { it.inputTokens },
                    outputTokens = items.sumOf { it.outputTokens },
                    totalTokens = items.sumOf { it.totalTokens },
                    reasoningTokens = items.sumOf { it.reasoningTokens },
                    cachedInputTokens = items.sumOf { it.cachedInputTokens },
                    cacheWriteInputTokens = items.sumOf { it.cacheWriteInputTokens },
                    rounds = items.size,
                )
            }
        }
        else -> null
    }

    private fun parseMessagesArray(element: JsonElement?): List<ChatMessage> {
        val arr = element as? JsonArray ?: return emptyList()
        return arr.mapNotNull { item ->
            val obj = item as? JsonObject ?: return@mapNotNull null
            val id = obj.str("id") ?: return@mapNotNull null
            val role = parseRole(obj.str("role"))
            val text = extractContentText(obj["content"])
            val parts = if (text.isNotEmpty()) listOf(MessagePart.Text(text = text)) else emptyList()
            ChatMessage(id = id, role = role, parts = parts)
        }
    }
}

internal fun JsonObject.str(key: String): String? = (this[key] as? JsonPrimitive)?.contentOrNull
internal fun JsonObject.long(key: String): Long? = (this[key] as? JsonPrimitive)?.longOrNull
internal fun JsonObject.bool(key: String): Boolean? = (this[key] as? JsonPrimitive)?.booleanOrNull
