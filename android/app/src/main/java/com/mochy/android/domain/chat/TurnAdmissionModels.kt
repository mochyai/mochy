package com.mochy.android.domain.chat

/**
 * Canonical draft storage key for an unsent new conversation prior to tree creation.
 */
const val NEW_CONVERSATION_DRAFT_KEY: String = "__new__"

/**
 * Pure domain agent selection command attached to turn admission, continue, fork, and regenerate calls.
 */
data class AgentSelectionPayload(
    val presetId: String? = null,
    val model: String? = null,
    val thinking: String? = null,
    val tools: List<String>? = null,
    val skills: List<String>? = null,
    val systemPrompt: String? = null,
    val chat: Boolean = false,
    val imageModel: String? = null,
    val imageParams: ImageGenParams? = null,
)

/**
 * Server admission acknowledgement returned when a turn, continue, fork, or compaction is accepted.
 */
data class AdmittedRunResult(
    val runId: String? = null,
    val execId: String? = null,
    val treeId: String,
    val branchId: String,
    val itemId: String? = null,
    val queued: Boolean = false,
    val replayed: Boolean = false,
    val seq: Long? = null,
)

/**
 * Committed server-side attachment metadata returned after presign-upload + PUT + commit.
 */
data class UploadedAttachmentResult(
    val objectId: String = "",
    val s3Key: String,
    val name: String,
    val mimeType: String,
    val sizeBytes: Long,
)
