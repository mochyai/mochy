package com.mochy.android.domain.chat

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

/**
 * Delivery timing mode for messages submitted while a branch run is active.
 */
@Serializable
enum class QueuedDeliveryMode {
    @SerialName("defer")
    DEFER,

    @SerialName("send_now")
    SEND_NOW,

    @SerialName("run_end")
    RUN_END,

    @SerialName("next_call")
    NEXT_CALL,
}

/**
 * Client synchronization lifecycle of a queued inbox turn.
 */
@Serializable
enum class QueuedTurnSyncState {
    @SerialName("queued")
    QUEUED,

    @SerialName("sending_now")
    SENDING_NOW,

    @SerialName("withdrawing")
    WITHDRAWING,

    @SerialName("uncertain")
    UNCERTAIN,

    @SerialName("delivered")
    DELIVERED,
}

/**
 * Pending attachment staged in the composer tray or frozen inside an inbox [QueuedTurn].
 */
@Serializable
data class DraftAttachment(
    val id: String,
    val name: String,
    @SerialName("mime_type")
    val mimeType: String,
    @SerialName("size_bytes")
    val sizeBytes: Long = 0L,
    @SerialName("local_uri")
    val localUri: String? = null,
    @SerialName("cloud_space_path")
    val cloudSpacePath: String? = null,
    @SerialName("remote_ref")
    val remoteRef: String? = null,
    @SerialName("storage_key")
    val storageKey: String? = null,
    @SerialName("inline_data_uri")
    val inlineDataUri: String? = null,
    @SerialName("quoted_ref")
    val quotedRef: String? = null,
    @SerialName("source_ref")
    val sourceRef: String? = null,
    val width: Int? = null,
    val height: Int? = null,
    @SerialName("upload_progress")
    val uploadProgress: Float? = null,
    @SerialName("upload_error")
    val uploadError: String? = null,
) {
    val isImage: Boolean
        get() = mimeType.startsWith("image/", ignoreCase = true)

    val isCloudSpaceReference: Boolean
        get() = !cloudSpacePath.isNullOrBlank()

    val isUploading: Boolean
        get() = uploadProgress != null && uploadProgress < 1f && uploadError == null

    val hasSendableReference: Boolean
        get() = if (isImage) {
            resolveOutboundImageSource(
                quotedRef = quotedRef,
                storageKey = storageKey,
                inlineDataUri = inlineDataUri,
                fallbackRef = remoteRef,
                cloudSpacePath = cloudSpacePath,
            ) != null
        } else {
            !storageKey.isNullOrBlank() || !remoteRef.isNullOrBlank() || !cloudSpacePath.isNullOrBlank()
        }
}

/**
 * Message turn queued in the server inbox while an Agent run is in progress.
 */
@Serializable
data class QueuedTurn(
    val id: String,
    @SerialName("branch_id")
    val branchId: String,
    val text: String,
    val attachments: List<DraftAttachment> = emptyList(),
    val mode: QueuedDeliveryMode = QueuedDeliveryMode.DEFER,
    @SerialName("created_at_ms")
    val createdAtMs: Long = 0L,
    @SerialName("submission_key")
    val submissionKey: String = "",
    @SerialName("sync_state")
    val syncState: QueuedTurnSyncState = QueuedTurnSyncState.QUEUED,
    @SerialName("model_id")
    val modelId: String? = null,
    @SerialName("agent_id")
    val agentId: String? = null,
    @SerialName("has_unrestorable_attachments")
    val hasUnrestorableAttachments: Boolean = false,
) {
    val deliveryStatusLabel: String
        get() = when {
            syncState == QueuedTurnSyncState.SENDING_NOW || mode == QueuedDeliveryMode.SEND_NOW -> "立即发送中"
            syncState == QueuedTurnSyncState.WITHDRAWING -> "撤回中"
            syncState == QueuedTurnSyncState.UNCERTAIN -> "发送状态待确认"
            mode == QueuedDeliveryMode.DEFER || mode == QueuedDeliveryMode.RUN_END -> "本轮结束后发送"
            mode == QueuedDeliveryMode.NEXT_CALL -> "下一步送达"
            else -> "下一步送达"
        }
}
