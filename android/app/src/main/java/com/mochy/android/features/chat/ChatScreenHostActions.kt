package com.mochy.android.features.chat

import androidx.compose.runtime.Immutable
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.QueuedTurn
import com.mochy.android.domain.session.AgentSpec
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.domain.workspace.RemoteFileEntry
import com.mochy.android.features.chat.share.ShareImageRenderRequest

/**
 * L4-provided host actions keeping [ChatScreen] strictly L3 with zero transport or peer-feature imports.
 */
@Immutable
data class ChatScreenHostActions(
    val onBack: () -> Unit,
    val onNewChat: () -> Unit,
    val onSendDraft: (workMode: WorkMode, lockEnv: Boolean) -> Unit,
    val onEnqueueDraft: (workMode: WorkMode, lockEnv: Boolean) -> Unit,
    val onRegenerateMessage: (message: ChatMessage, workMode: WorkMode) -> Unit,
    val onContinueBranchRun: (workMode: WorkMode, switchChannel: Boolean, channelId: String?) -> Unit = { _, _, _ -> },
    val onSubmitPendingFork: (workMode: WorkMode) -> Unit = {},
    val onSubmitSaveAgent: (spec: AgentSpec, id: String?, version: Long?) -> Unit = { _, _, _ -> },
    val onRecallQueuedTurn: (QueuedTurn) -> Unit = {},
    val onSelectBranch: (branchId: String) -> Unit,
    val onDeleteBranch: (branchId: String) -> Unit,
    val onOpenToolSource: (MessagePart.ToolUse, MessagePart.ToolOutput?) -> Unit,
    val onOpenFilePreview: (path: String, fileName: String?, remoteEntry: RemoteFileEntry?) -> Unit,
    val onOpenLightbox: (List<MessagePart.ImageAttachment>, Int) -> Unit,
    val onLoadImageBytes: (suspend (String) -> ByteArray?)? = null,
    val onAddLocalAttachment: (DraftAttachment) -> Unit = {},
    val onRetryAttachmentUpload: (String) -> Unit = {},
    val onOpenPairingSheet: () -> Unit = {},
    val onPickCloudSpaceFile: () -> Unit = {},
    val onOpenExternalUrl: (String) -> Unit = {},
    val onRenderShareExport: (branchKey: String, renderKey: String, request: ShareImageRenderRequest) -> Unit = { _, _, _ -> },
    val onSaveShareExportToGallery: (branchKey: String, renderKey: String, jpegBytes: ByteArray, fileName: String) -> Unit = { _, _, _, _ -> },
    val onCopyShareExportImage: (branchKey: String, renderKey: String, jpegBytes: ByteArray, fileName: String) -> Unit = { _, _, _, _ -> },
    val onSystemShareExportImage: (branchKey: String, renderKey: String, jpegBytes: ByteArray, fileName: String) -> Unit = { _, _, _, _ -> },
)
