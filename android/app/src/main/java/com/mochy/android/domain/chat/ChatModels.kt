package com.mochy.android.domain.chat

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Serializable
enum class MessageRole {
    @SerialName("user") USER,
    @SerialName("assistant") ASSISTANT,
    @SerialName("system") SYSTEM,
    @SerialName("tool") TOOL,
}

@Serializable
enum class ToolCallStatus {
    @SerialName("running") RUNNING,
    @SerialName("succeeded") SUCCEEDED,
    @SerialName("failed") FAILED,
    @SerialName("interrupted") INTERRUPTED,
    @SerialName("waiting_approval") WAITING_APPROVAL,
}

@Serializable
enum class RunPhase {
    @SerialName("idle") IDLE,
    @SerialName("thinking") THINKING,
    @SerialName("running_tool") RUNNING_TOOL,
    @SerialName("streaming") STREAMING,
    @SerialName("waiting_question") WAITING_QUESTION,
    @SerialName("succeeded") SUCCEEDED,
    @SerialName("failed") FAILED,
    @SerialName("cancelled") CANCELLED,
    @SerialName("interrupted") INTERRUPTED,
    ;

    val isActive: Boolean
        get() = this == THINKING || this == RUNNING_TOOL || this == STREAMING || this == WAITING_QUESTION

    val isTerminal: Boolean
        get() = this == SUCCEEDED || this == FAILED || this == CANCELLED || this == INTERRUPTED
}

/**
 * Rich content segments composing a single [ChatMessage].
 */
@Serializable
sealed interface MessagePart {
    @Serializable
    @SerialName("text")
    data class Text(
        val text: String,
        @SerialName("is_live")
        val isLive: Boolean = false,
    ) : MessagePart

    @Serializable
    @SerialName("thinking")
    data class Thinking(
        val id: String = "",
        val text: String,
        @SerialName("duration_ms")
        val durationMs: Long? = null,
        @SerialName("is_live")
        val isLive: Boolean = false,
        @SerialName("encrypted_value")
        val encryptedValue: String? = null,
    ) : MessagePart

    @Serializable
    @SerialName("tool_use")
    data class ToolUse(
        @SerialName("tool_call_id")
        val toolCallId: String,
        @SerialName("tool_name")
        val toolName: String,
        @SerialName("arguments_json")
        val argumentsJson: String = "",
        val status: ToolCallStatus = ToolCallStatus.RUNNING,
        @SerialName("args_complete")
        val argsComplete: Boolean = false,
        @SerialName("background_task_id")
        val backgroundTaskId: String? = null,
        @SerialName("progress_round")
        val progressRound: Int? = null,
        @SerialName("progress_percent")
        val progressPercent: Int? = null,
        @SerialName("error_message")
        val errorMessage: String? = null,
    ) : MessagePart

    @Serializable
    @SerialName("tool_output")
    data class ToolOutput(
        @SerialName("tool_call_id")
        val toolCallId: String,
        @SerialName("message_id")
        val messageId: String = "",
        val content: String = "",
        @SerialName("is_error")
        val isError: Boolean = false,
        @SerialName("offloaded_path")
        val offloadedPath: String? = null,
        @SerialName("offload_failed")
        val offloadFailed: Boolean = false,
    ) : MessagePart

    @Serializable
    @SerialName("image_attachment")
    data class ImageAttachment(
        val id: String,
        val ref: String,
        @SerialName("storage_key")
        val storageKey: String? = null,
        @SerialName("inline_data_uri")
        val inlineDataUri: String? = null,
        @SerialName("quoted_ref")
        val quotedRef: String? = null,
        val url: String? = null,
        @SerialName("mime_type")
        val mimeType: String = "image/jpeg",
        val width: Int? = null,
        val height: Int? = null,
        @SerialName("size_bytes")
        val sizeBytes: Long? = null,
        @SerialName("source_ref")
        val sourceRef: String? = null,
        val deleted: Boolean = false,
    ) : MessagePart

    @Serializable
    @SerialName("file_reference")
    data class FileReference(
        val id: String,
        val name: String,
        val path: String,
        @SerialName("mime_type")
        val mimeType: String = "application/octet-stream",
        @SerialName("size_bytes")
        val sizeBytes: Long? = null,
        val scope: String = "attachment",
        val deleted: Boolean = false,
    ) : MessagePart

    @Serializable
    @SerialName("compaction_summary")
    data class CompactionSummary(
        val summary: String = "",
        @SerialName("is_working")
        val isWorking: Boolean = false,
    ) : MessagePart

    @Serializable
    @SerialName("system_notice")
    data class SystemNotice(
        @SerialName("raw_content")
        val rawContent: String,
        val tag: String? = null,
        val label: String = "系统提示",
        @SerialName("continues_run")
        val continuesRun: Boolean = true,
    ) : MessagePart
}

/**
 * Token consumption and context window snapshot for a message round or conversation path.
 */
@Serializable
data class UsageSnapshot(
    @SerialName("input_tokens")
    val inputTokens: Long = 0L,
    @SerialName("output_tokens")
    val outputTokens: Long = 0L,
    @SerialName("total_tokens")
    val totalTokens: Long = 0L,
    @SerialName("reasoning_tokens")
    val reasoningTokens: Long = 0L,
    @SerialName("cached_input_tokens")
    val cachedInputTokens: Long = 0L,
    @SerialName("cache_write_input_tokens")
    val cacheWriteInputTokens: Long = 0L,
    @SerialName("context_window")
    val contextWindow: Long? = null,
    val rounds: Int = 0,
) {
    val contextUsedTokens: Long
        get() = if (totalTokens > 0L) totalTokens else inputTokens + outputTokens

    val contextShare: Float?
        get() {
            val window = contextWindow ?: return null
            if (window <= 0L) return null
            return (contextUsedTokens.toFloat() / window.toFloat()).coerceIn(0f, 1f)
        }

    val cacheHitRatio: Float?
        get() = if (inputTokens > 0L && cachedInputTokens > 0L) {
            (cachedInputTokens.toFloat() / inputTokens.toFloat()).coerceIn(0f, 1f)
        } else {
            null
        }
}

/**
 * User-selected image generation overrides for models exposing `outputs_image`.
 */
@Serializable
data class ImageGenParams(
    @SerialName("aspect_ratio")
    val aspectRatio: String? = null,
    val resolution: String? = null,
    val count: Int? = null,
    val quality: String? = null,
    val background: String? = null,
) {
    val nonAutoOptionCount: Int
        get() = listOfNotNull(aspectRatio, resolution, count, quality, background).size
}

/**
 * Canonical conversation message across live AG-UI streaming and persisted branch history.
 */
@Serializable
data class ChatMessage(
    val id: String,
    @SerialName("seq_no")
    val seqNo: Long = 0L,
    @SerialName("parent_no")
    val parentNo: Long? = null,
    @SerialName("parent_id")
    val parentId: String? = null,
    @SerialName("branch_id")
    val branchId: String = "",
    @SerialName("run_id")
    val runId: String? = null,
    val role: MessageRole,
    val parts: List<MessagePart> = emptyList(),
    @SerialName("model_id")
    val modelId: String? = null,
    @SerialName("model_name")
    val modelName: String? = null,
    @SerialName("agent_id")
    val agentId: String? = null,
    @SerialName("agent_name")
    val agentName: String? = null,
    @SerialName("created_at_ms")
    val createdAtMs: Long = 0L,
    @SerialName("content_start_at_ms")
    val contentStartAtMs: Long? = null,
    @SerialName("content_end_at_ms")
    val contentEndAtMs: Long? = null,
    val hidden: Boolean = false,
    @SerialName("continues_run")
    val continuesRun: Boolean = false,
    val superseded: Boolean = false,
    @SerialName("from_session_id")
    val fromSessionId: String? = null,
    val usage: UsageSnapshot? = null,
) {
    val plainText: String
        get() = parts.filterIsInstance<MessagePart.Text>().joinToString("") { it.text }

    val thinkingText: String
        get() = parts.filterIsInstance<MessagePart.Thinking>().joinToString("") { it.text }

    val toolCalls: List<MessagePart.ToolUse>
        get() = parts.filterIsInstance<MessagePart.ToolUse>()

    val effectiveTimestampMs: Long
        get() = contentEndAtMs ?: contentStartAtMs ?: createdAtMs
}

private val INLINE_BASE64_PAYLOAD_REGEX = Regex("^[A-Za-z0-9+/=_-]{4,}$")
private const val INLINE_DATA_URI_PREFIX = "data:"
private const val INLINE_BASE64_MARKER = ";base64,"
private const val MIN_INLINE_IMAGE_BYTES = 4
private val RFC3986_URI_SCHEME_PREFIX_REGEX = Regex("^[A-Za-z][A-Za-z0-9+.-]*:")

private fun decodeBase64PayloadBytes(compactPayload: String): ByteArray? {
    if (compactPayload.length < 4 || !INLINE_BASE64_PAYLOAD_REGEX.matches(compactPayload)) return null
    val normalized = compactPayload.replace('-', '+').replace('_', '/')
    val padded = when (normalized.length % 4) { 0 -> normalized; 2 -> "$normalized=="; 3 -> "$normalized="; else -> return null }
    return try { java.util.Base64.getDecoder().decode(padded).takeIf { it.size >= MIN_INLINE_IMAGE_BYTES } }
    catch (e: IllegalArgumentException) { null }
}

/** Returns `true` when [rawPayload] decodes via strict Base64 into at least 4 bytes. */
fun hasValidInlineImageBase64(rawPayload: String): Boolean =
    decodeBase64PayloadBytes(rawPayload.filterNot { it.isWhitespace() }) != null

/**
 * Constructs a restorable inline image data URI (`data:<mime>;base64,<payload>`) from raw base64
 * or an existing data URI, returning `null` if the payload is blank or malformed.
 */
fun buildInlineImageDataUri(mimeType: String, rawData: String): String? {
    val trimmed = rawData.trim()
    if (trimmed.isEmpty()) return null
    val resolvedMime: String
    val rawPayload: String
    if (trimmed.startsWith(INLINE_DATA_URI_PREFIX, ignoreCase = true)) {
        val markerIdx = trimmed.indexOf(INLINE_BASE64_MARKER, ignoreCase = true)
        if (markerIdx < INLINE_DATA_URI_PREFIX.length) return null
        val headerMime = trimmed.substring(INLINE_DATA_URI_PREFIX.length, markerIdx).trim()
        resolvedMime = headerMime.ifBlank { mimeType.trim().ifBlank { "image/jpeg" } }
        rawPayload = trimmed.substring(markerIdx + INLINE_BASE64_MARKER.length)
    } else {
        resolvedMime = mimeType.trim().ifBlank { "image/jpeg" }
        rawPayload = trimmed
    }
    val compactPayload = rawPayload.filterNot { it.isWhitespace() }
    if (!hasValidInlineImageBase64(compactPayload)) return null
    return "$INLINE_DATA_URI_PREFIX$resolvedMime$INLINE_BASE64_MARKER$compactPayload"
}

/**
 * Parses an inline image data URI (`data:<mime>;base64,<payload>`) into `(mimeType, base64Data)`,
 * returning `null` for non-inline keys/URLs or malformed data URIs.
 */
fun parseInlineImageDataUri(ref: String): Pair<String, String>? {
    val trimmed = ref.trim()
    if (!trimmed.startsWith(INLINE_DATA_URI_PREFIX, ignoreCase = true)) return null
    val markerIdx = trimmed.indexOf(INLINE_BASE64_MARKER, ignoreCase = true)
    if (markerIdx < INLINE_DATA_URI_PREFIX.length) return null
    val mime = trimmed.substring(INLINE_DATA_URI_PREFIX.length, markerIdx).trim()
    val payload = trimmed.substring(markerIdx + INLINE_BASE64_MARKER.length).filterNot { it.isWhitespace() }
    if (mime.isEmpty() || !hasValidInlineImageBase64(payload)) return null
    return mime to payload
}

private const val ATTACHMENT_URI_PREFIX = "attachment:/"

/**
 * Returns `true` when [raw] is a display/quote `attachment:/...` URI rather than a blob storage key.
 */
fun isAttachmentRefUri(raw: String): Boolean =
    raw.trim().startsWith(ATTACHMENT_URI_PREFIX, ignoreCase = true)

/**
 * Parses a canonical `attachment:/<node_id>/<idx>` URI into `(nodeId, index)` matching
 * `internal/resourceuri/attachment.go`, returning `null` for malformed or non-attachment refs.
 */
fun parseAttachmentRefUri(raw: String): Pair<String, Int>? {
    val trimmed = raw.trim()
    if (!trimmed.startsWith(ATTACHMENT_URI_PREFIX, ignoreCase = true)) return null
    val body = trimmed.substring(ATTACHMENT_URI_PREFIX.length)
    val slashIdx = body.indexOf('/')
    if (slashIdx <= 0 || slashIdx >= body.lastIndex) return null
    val nodeId = body.substring(0, slashIdx)
    val indexStr = body.substring(slashIdx + 1)
    if (!isValidServerNodeId(nodeId)) return null
    if (indexStr.length > 1 && indexStr.startsWith('0')) return null
    val idx = indexStr.toIntOrNull() ?: return null
    return if (idx < 0) null else nodeId to idx
}

/** Returns `true` when [candidate] is a plain blob storage key (not a URL, path, URI scheme, or attachment ref). */
fun isPlainStorageKey(candidate: String): Boolean {
    val t = candidate.trim()
    if (t.isEmpty() || t.startsWith("/")) return false
    return !RFC3986_URI_SCHEME_PREFIX_REGEX.containsMatchIn(t)
}

/** Mutually exclusive outbound image wire source in strict priority order: `quoted -> key -> data`. */
sealed interface OutboundImageSource {
    data class Quoted(val nodeId: String, val index: Int, val ref: String) : OutboundImageSource
    data class StorageKey(val key: String) : OutboundImageSource
    data class InlineData(val mimeType: String, val base64Data: String, val dataUri: String) : OutboundImageSource
}

/** Resolves the single authoritative outbound image source (`quotedRef -> storageKey -> inlineDataUri`). */
fun resolveOutboundImageSource(
    quotedRef: String? = null, storageKey: String? = null, inlineDataUri: String? = null,
    fallbackRef: String? = null, cloudSpacePath: String? = null,
): OutboundImageSource? {
    quotedRef?.trim()?.let { raw -> parseAttachmentRefUri(raw)?.let { (n, i) -> return OutboundImageSource.Quoted(n, i, raw) } }
    val key = storageKey?.trim()?.takeIf(::isPlainStorageKey)
        ?: fallbackRef?.trim()?.takeIf(::isPlainStorageKey)
        ?: cloudSpacePath?.trim()?.takeIf(::isPlainStorageKey)
    if (key != null) return OutboundImageSource.StorageKey(key)
    val inlineRaw = inlineDataUri?.trim()?.takeIf { parseInlineImageDataUri(it) != null }
        ?: fallbackRef?.trim()?.takeIf { parseInlineImageDataUri(it) != null } ?: return null
    val (mime, b64) = parseInlineImageDataUri(inlineRaw) ?: return null
    return OutboundImageSource.InlineData(mime, b64, inlineRaw)
}

/** Decodes a `data:image/...;base64,...` URI into raw image bytes (>= 4 bytes) locally without network access. */
fun decodeInlineImageDataUriBytes(raw: String): ByteArray? {
    val (_, payload) = parseInlineImageDataUri(raw) ?: return null
    return decodeBase64PayloadBytes(payload)
}
