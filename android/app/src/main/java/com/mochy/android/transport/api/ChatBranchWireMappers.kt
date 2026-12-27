package com.mochy.android.transport.api

import com.mochy.android.domain.chat.AgentSelectionPayload
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.chat.GateApproval
import com.mochy.android.domain.chat.GateApprovalStatus
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.MessageRole
import com.mochy.android.domain.chat.OutboundImageSource
import com.mochy.android.domain.chat.PendingQuestion
import com.mochy.android.domain.chat.QuestionLifecycleStatus
import com.mochy.android.domain.chat.QuestionOption
import com.mochy.android.domain.chat.QueuedDeliveryMode
import com.mochy.android.domain.chat.QueuedTurn
import com.mochy.android.domain.chat.QueuedTurnSyncState
import com.mochy.android.domain.chat.ToolCallStatus
import com.mochy.android.domain.chat.UsageSnapshot
import com.mochy.android.domain.chat.buildInlineImageDataUri
import com.mochy.android.domain.chat.isPlainStorageKey
import com.mochy.android.domain.chat.parseAttachmentRefUri
import com.mochy.android.domain.chat.resolveOutboundImageSource
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put

internal fun AgentSelectionPayload.toWire(): AgentSelectionWire = AgentSelectionWire(
    presetId = presetId,
    model = model,
    imageModel = imageModel,
    imageParams = imageParams,
    thinking = thinking,
    tools = tools,
    skills = skills,
    systemPrompt = systemPrompt,
    chat = if (chat) true else null,
)

internal fun buildOutboundMessageWire(content: String, parts: List<MessagePart>): OutboundMessageWire {
    val wireParts = parts.mapNotNull { part ->
        when (part) {
            is MessagePart.Text -> part.text.takeIf { it.isNotEmpty() }?.let { text ->
                buildJsonObject {
                    put("t", "text")
                    put("text", text)
                }
            }
            is MessagePart.ImageAttachment -> buildOutboundImageWirePart(part)
            is MessagePart.FileReference -> part.path.takeIf { it.isNotBlank() }?.let { key ->
                buildJsonObject {
                    put("t", "file")
                    put("key", key)
                    if (part.name.isNotBlank()) put("name", part.name)
                    if (part.mimeType.isNotBlank()) put("mime", part.mimeType)
                    part.sizeBytes?.takeIf { it > 0L }?.let { put("size", it) }
                    if (part.id.isNotBlank()) put("object_id", part.id)
                }
            }
            else -> null
        }
    }
    val hasAttachments = wireParts.any { it["t"]?.jsonPrimitive?.contentOrNull != "text" }
    return if (!hasAttachments) OutboundMessageWire(content = content) else OutboundMessageWire(content = null, parts = wireParts)
}

private fun buildOutboundImageWirePart(part: MessagePart.ImageAttachment): JsonObject? =
    when (val source = resolveOutboundImageSource(part.quotedRef, part.storageKey, part.inlineDataUri, part.ref)) {
        null -> null
        is OutboundImageSource.Quoted -> buildJsonObject {
            put("t", "image")
            put("quoted", buildJsonObject { put("node", source.nodeId); put("idx", source.index) })
        }
        is OutboundImageSource.StorageKey -> buildJsonObject {
            put("t", "image"); put("key", source.key); put("mime", part.mimeType)
            part.sizeBytes?.takeIf { it > 0L }?.let { put("size", it) }
            part.width?.let { put("width", it) }; part.height?.let { put("height", it) }
        }
        is OutboundImageSource.InlineData -> buildJsonObject {
            put("t", "image"); put("data", source.base64Data)
            put("mime", source.mimeType.ifBlank { part.mimeType.ifBlank { "image/jpeg" } })
            part.sizeBytes?.takeIf { it > 0L }?.let { put("size", it) }
            part.width?.let { put("width", it) }; part.height?.let { put("height", it) }
        }
    }

internal fun mapDeliveryModeToWire(mode: QueuedDeliveryMode): String = when (mode) {
    QueuedDeliveryMode.SEND_NOW -> "now"
    QueuedDeliveryMode.NEXT_CALL -> "next_call"
    QueuedDeliveryMode.DEFER, QueuedDeliveryMode.RUN_END -> "run_end"
}

internal fun mapWireToDeliveryMode(raw: String): QueuedDeliveryMode = when (raw.lowercase()) {
    "now", "send_now" -> QueuedDeliveryMode.SEND_NOW
    "next_call" -> QueuedDeliveryMode.NEXT_CALL
    "defer" -> QueuedDeliveryMode.DEFER
    else -> QueuedDeliveryMode.RUN_END
}

internal fun InboxTurnWire.toDomain(defaultBranchId: String = ""): QueuedTurn {
    val turnItemId = item.ifBlank { id }.ifBlank { "turn" }
    val text = message?.str("text")?.takeIf { it.isNotEmpty() }
        ?: message?.str("content")
        ?: message?.arr("parts")
            ?.mapNotNull { (it as? JsonObject)?.takeIf { p -> (p.str("t") ?: p.str("type")) == "text" }?.str("text") }
            ?.joinToString("")
        ?: message?.str("text")
        ?: ""
    var hasUnrestorableAttachments = false
    val partAttachments = message?.arr("parts")?.mapIndexedNotNull { idx, elem ->
        val obj = elem as? JsonObject ?: return@mapIndexedNotNull null
        val type = (obj.str("t") ?: obj.str("type")).orEmpty()
        if (type != "image" && type != "file") return@mapIndexedNotNull null
        val mime = obj.str("mime") ?: obj.str("mime_type") ?: if (type == "image") "image/jpeg" else "application/octet-stream"
        val storageKey = if (type == "image") {
            obj.str("key")?.trim()?.takeIf(::isPlainStorageKey)
        } else {
            obj.str("key")?.trim()?.takeIf { it.isNotEmpty() }
        }
        val displayRef = obj.str("ref")?.trim()?.takeIf { it.isNotEmpty() }
        val url = obj.str("url")?.trim()?.takeIf { it.isNotEmpty() }
        val quotedRef = obj.str("quoted_ref")?.trim()?.takeIf { parseAttachmentRefUri(it) != null }
        val sourceRef = obj.str("source_ref")?.trim()?.takeIf { it.isNotEmpty() }
        val inlineUri = if (type == "image") obj.str("data")?.let { buildInlineImageDataUri(mime, it) } else null
        val restorable = if (type == "image") {
            resolveOutboundImageSource(quotedRef = quotedRef, storageKey = storageKey, inlineDataUri = inlineUri) != null
        } else {
            storageKey != null
        }
        val remoteRef = storageKey ?: inlineUri ?: quotedRef ?: displayRef ?: url
        if (!restorable || remoteRef == null) {
            hasUnrestorableAttachments = true
            return@mapIndexedNotNull null
        }
        DraftAttachment(
            id = obj.str("id")?.takeIf { it.isNotBlank() } ?: "$turnItemId-${if (type == "image") "img" else "file"}-$idx",
            name = obj.str("name") ?: if (type == "image") "image-${idx + 1}" else "file-${idx + 1}",
            mimeType = mime,
            sizeBytes = obj.long("size") ?: obj.long("size_bytes") ?: 0L,
            remoteRef = remoteRef,
            storageKey = storageKey,
            inlineDataUri = inlineUri,
            quotedRef = quotedRef,
            sourceRef = sourceRef ?: displayRef,
            width = obj.int("width"),
            height = obj.int("height"),
        )
    }.orEmpty()
    val imageAttachments = message?.arr("images")?.mapIndexedNotNull { idx, elem ->
        val obj = elem as? JsonObject ?: run { hasUnrestorableAttachments = true; return@mapIndexedNotNull null }
        val storageKey = obj.str("key")?.trim()?.takeIf(::isPlainStorageKey)
        val url = obj.str("url")?.trim()?.takeIf { it.isNotEmpty() }
        val quotedRef = obj.str("quoted_ref")?.trim()?.takeIf { parseAttachmentRefUri(it) != null }
        val mime = obj.str("mime_type") ?: obj.str("mime") ?: "image/jpeg"
        val inlineUri = obj.str("data")?.let { buildInlineImageDataUri(mime, it) }
        val remoteRef = storageKey ?: inlineUri ?: quotedRef ?: url
        if (resolveOutboundImageSource(quotedRef = quotedRef, storageKey = storageKey, inlineDataUri = inlineUri) == null) {
            hasUnrestorableAttachments = true; return@mapIndexedNotNull null
        }
        val displayName = storageKey?.substringAfterLast('/')?.takeIf { it.isNotBlank() }
            ?: url?.substringBefore('?')?.substringAfterLast('/')?.takeIf { it.isNotBlank() } ?: "image-${idx + 1}"
        DraftAttachment(
            id = "$turnItemId-img-$idx", name = displayName, mimeType = mime,
            sizeBytes = obj.long("size") ?: obj.long("size_bytes") ?: 0L,
            remoteRef = remoteRef, storageKey = storageKey, inlineDataUri = inlineUri, quotedRef = quotedRef,
            sourceRef = quotedRef ?: storageKey ?: url, width = obj.int("width"), height = obj.int("height"),
        )
    }.orEmpty()
    val attachments = if (partAttachments.isEmpty()) {
        imageAttachments
    } else if (imageAttachments.isEmpty()) {
        partAttachments
    } else {
        val seenRefs = partAttachments.mapNotNullTo(HashSet()) { it.storageKey ?: it.inlineDataUri ?: it.quotedRef ?: it.remoteRef }
        partAttachments + imageAttachments.filterNot { (it.storageKey ?: it.inlineDataUri ?: it.quotedRef ?: it.remoteRef) in seenRefs }
    }
    return QueuedTurn(
        id = item.ifBlank { id },
        branchId = branchId.ifBlank { branch.ifBlank { defaultBranchId } },
        text = text,
        attachments = attachments,
        mode = mapWireToDeliveryMode(deliver),
        createdAtMs = parseIso8601ToEpochMs(queuedAt) ?: 0L,
        submissionKey = key,
        syncState = when (status.trim().lowercase()) {
            "queued" -> QueuedTurnSyncState.QUEUED
            "delivered" -> QueuedTurnSyncState.DELIVERED
            "sending_now" -> QueuedTurnSyncState.SENDING_NOW
            "withdrawing", "withdrawn" -> QueuedTurnSyncState.WITHDRAWING
            "uncertain" -> QueuedTurnSyncState.UNCERTAIN
            else -> QueuedTurnSyncState.DELIVERED
        },
        modelId = model,
        agentId = agentId,
        hasUnrestorableAttachments = hasUnrestorableAttachments,
    )
}

internal fun parseBranchMessagesWindow(root: JsonObject, defaultBranchId: String): BranchMessagesWindow {
    val branchId = root.str("branch_id").orEmpty().ifBlank { defaultBranchId }
    val messages = root.arr("messages").orEmpty().mapNotNull { parseMessageRow(it as? JsonObject, branchId) }
    val contextStartObj = root.obj("context_start")
    return BranchMessagesWindow(
        branchId = branchId,
        treeId = root.str("tree_id").orEmpty(),
        messages = messages,
        hasMore = root.bool("more") ?: false,
        contextStartNo = contextStartObj?.long("no"),
        contextSummary = contextStartObj?.str("summary"),
        instructionsHash = root.str("instructions_hash"),
        epochHasMemory = root.bool("epoch_has_memory") ?: false,
    )
}

private fun parseMessageRow(row: JsonObject?, defaultBranchId: String): ChatMessage? {
    val node = row?.obj("node") ?: return null
    val id = node.obj("view")?.str("uid")?.takeIf { it.isNotBlank() } ?: node.str("id").orEmpty()
    if (id.isBlank()) return null
    val role = when (node.str("role")?.lowercase()) {
        "user" -> MessageRole.USER
        "system", "developer" -> MessageRole.SYSTEM
        "tool" -> MessageRole.TOOL
        else -> MessageRole.ASSISTANT
    }
    val parts = node.arr("parts")?.mapIndexedNotNull { partIdx, elem ->
        parseMessagePart(elem as? JsonObject, id, partIdx, node.long("reasoning_ms"))
    }.orEmpty()
    val origin = node.obj("origin")
    val timing = node.obj("timing")
    val usage = node.obj("usage")?.let { u ->
        val input = u.long("input") ?: u.long("input_tokens") ?: 0L
        val output = u.long("output") ?: u.long("output_tokens") ?: 0L
        UsageSnapshot(
            inputTokens = input,
            outputTokens = output,
            totalTokens = u.long("total_tokens") ?: (input + output),
            reasoningTokens = u.long("reasoning") ?: u.long("reasoning_tokens") ?: 0L,
            cachedInputTokens = u.long("cache_read") ?: u.long("cached_input_tokens") ?: 0L,
            cacheWriteInputTokens = u.long("cache_write") ?: u.long("cache_write_input_tokens") ?: 0L,
            rounds = 1,
        )
    }
    val rawParentNo = row.long("parent_no")
    return ChatMessage(
        id = id,
        seqNo = row.long("no") ?: 0L,
        parentNo = rawParentNo,
        parentId = rawParentNo?.takeIf { it > 0L }?.toString(),
        branchId = row.str("branch_id").orEmpty().ifBlank { defaultBranchId },
        runId = origin?.str("run_id"),
        role = role,
        parts = parts,
        modelId = origin?.str("model"),
        modelName = origin?.str("model_name"),
        agentId = origin?.str("agent_id"),
        agentName = origin?.str("agent_name"),
        createdAtMs = parseIso8601ToEpochMs(row.str("created_at")) ?: 0L,
        contentStartAtMs = parseIso8601ToEpochMs(timing?.str("start")),
        contentEndAtMs = parseIso8601ToEpochMs(timing?.str("end")),
        continuesRun = node.bool("continues_run") ?: false,
        superseded = node.bool("superseded") ?: false,
        usage = usage,
    )
}

private fun parseMessagePart(part: JsonObject?, messageId: String, partIdx: Int, reasoningMs: Long?): MessagePart? {
    if (part == null) return null
    return when ((part.str("t") ?: part.str("type"))?.lowercase()) {
        "text" -> MessagePart.Text(text = part.str("text").orEmpty())
        "reasoning", "thinking" -> MessagePart.Thinking(
            id = part.str("id").orEmpty(),
            text = part.str("text").orEmpty(),
            durationMs = part.long("duration_ms") ?: reasoningMs,
            encryptedValue = part.str("encrypted_value"),
        )
        "tool_call", "tool_use" -> MessagePart.ToolUse(
            toolCallId = part.str("id") ?: part.str("tool_call_id").orEmpty(),
            toolName = part.str("name") ?: part.str("tool_name").orEmpty(),
            argumentsJson = part.str("arguments") ?: part["arguments"]?.toString().orEmpty(),
            status = ToolCallStatus.SUCCEEDED,
            argsComplete = true,
        )
        "tool_result", "tool_output" -> MessagePart.ToolOutput(
            toolCallId = part.str("call_id") ?: part.str("tool_call_id").orEmpty(),
            messageId = part.str("message_id").orEmpty(),
            content = extractTextOrRaw(part["content"]),
            isError = part.bool("is_error") ?: false,
        )
        "image", "image_attachment" -> {
            val mime = part.str("mime") ?: part.str("mime_type") ?: "image/jpeg"
            val displayRef = part.str("ref")?.trim()?.takeIf { it.isNotEmpty() }
            val storageKey = part.str("key")?.trim()?.takeIf(::isPlainStorageKey)
            val inlineDataUri = part.str("data")?.let { buildInlineImageDataUri(mime, it) }
            val quotedRef = part.str("quoted_ref")?.trim()?.takeIf { parseAttachmentRefUri(it) != null }
            val resolvedRef = displayRef ?: storageKey ?: inlineDataUri ?: quotedRef ?: ""
            MessagePart.ImageAttachment(
                id = "$messageId-att-$partIdx",
                ref = resolvedRef,
                storageKey = storageKey,
                inlineDataUri = inlineDataUri,
                quotedRef = quotedRef,
                url = part.str("url"),
                mimeType = mime,
                width = part.int("width"),
                height = part.int("height"),
                sizeBytes = part.long("size") ?: part.long("size_bytes"),
                sourceRef = part.str("source_ref"),
                deleted = part.bool("deleted") ?: false,
            )
        }
        "file", "file_reference" -> MessagePart.FileReference(
            id = part.str("file_id")?.takeIf { it.isNotBlank() } ?: "$messageId-att-$partIdx",
            name = part.str("name").orEmpty(),
            path = part.str("path") ?: part.str("key").orEmpty(),
            mimeType = part.str("mime") ?: part.str("mime_type") ?: "application/octet-stream",
            sizeBytes = part.long("size") ?: part.long("size_bytes"),
            deleted = part.bool("deleted") ?: false,
        )
        else -> null
    }
}

private fun extractTextOrRaw(element: JsonElement?): String = when (element) {
    null -> ""
    is JsonPrimitive -> element.contentOrNull.orEmpty()
    is JsonArray -> element.joinToString("") { item ->
        (item as? JsonObject)?.str("text") ?: (item as? JsonPrimitive)?.contentOrNull.orEmpty()
    }
    else -> element.toString()
}

internal fun parsePendingInteractions(root: JsonObject, defaultBranchId: String): PendingInteractionBundle {
    val questions = mutableListOf<PendingQuestion>()
    val approvals = mutableListOf<GateApproval>()
    for (elem in root.arr("questions").orEmpty()) {
        val obj = elem as? JsonObject ?: continue
        val qId = obj.str("id").orEmpty()
        if (qId.isBlank()) continue
        val branch = obj.str("branch").orEmpty().ifBlank { defaultBranchId }
        val kind = obj.str("kind")?.lowercase().orEmpty()
        val expiresMs = obj.long("expires_in_ms")?.let { System.currentTimeMillis() + it }
        if (kind == "approval" || obj.obj("subject") != null) {
            val subject = obj.obj("subject")
            val promptObj = obj.obj("prompt")
            approvals += GateApproval(
                gateId = qId,
                branchId = branch,
                toolCallId = obj.str("tool_call_id"),
                machineName = subject?.str("target") ?: promptObj?.str("machine_name").orEmpty(),
                toolName = subject?.str("kind") ?: promptObj?.str("tool_name").orEmpty(),
                header = promptObj?.str("header"),
                reason = promptObj?.str("reason") ?: promptObj?.str("description").orEmpty(),
                detail = promptObj?.str("detail"),
                expiresAtMs = expiresMs,
                status = GateApprovalStatus.PENDING,
            )
        } else {
            val firstPrompt = obj.arr("prompts")?.firstOrNull() as? JsonObject
            val options = firstPrompt?.arr("options")?.mapIndexedNotNull { idx, optElem ->
                val opt = optElem as? JsonObject ?: return@mapIndexedNotNull null
                val label = opt.str("label").orEmpty()
                if (label.isBlank()) return@mapIndexedNotNull null
                QuestionOption(
                    id = opt.str("id") ?: "opt-$idx",
                    label = label,
                    description = opt.str("description").orEmpty(),
                    preview = opt.str("preview"),
                )
            }.orEmpty()
            questions += PendingQuestion(
                questionId = qId,
                branchId = branch,
                toolCallId = obj.str("tool_call_id"),
                header = firstPrompt?.str("header"),
                prompt = firstPrompt?.str("question") ?: firstPrompt?.str("prompt").orEmpty(),
                options = options,
                allowMultiple = firstPrompt?.bool("multi_select") ?: false,
                expiresAtMs = expiresMs,
                status = QuestionLifecycleStatus.PENDING,
            )
        }
    }
    return PendingInteractionBundle(questions = questions, gateApprovals = approvals)
}
