package com.mochy.android.stores

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.chat.ImageGenParams
import com.mochy.android.domain.chat.NEW_CONVERSATION_DRAFT_KEY
import com.mochy.android.domain.session.WorkMode
import java.util.UUID

const val INFLIGHT_NEW_DRAFT_KEY_PREFIX: String = "__inflight_new__:"

internal fun inflightNewDraftKey(epoch: Long): String = "$INFLIGHT_NEW_DRAFT_KEY_PREFIX$epoch"

/**
 * Opaque handle pinning in-flight attachment uploads to a specific `(scope, branchKey)` draft slot
 * even when that slot is adopted onto a newly created branch before the upload finishes.
 */
class DraftSlotHandle internal constructor(val scope: ServerIdentityScope, initialBranchKey: String) {
    @Volatile internal var currentBranchKey: String = initialBranchKey
    val branchKey: String get() = currentBranchKey
}

/**
 * Per-branch transcript scroll continuity snapshot preserved in L2 [DraftStore]'s plain non-Flow
 * memory map across compact <-> regular layout transitions (600dp / 700dp boundaries) so reading
 * history is never snapped back to the bottom on fold/unfold without triggering recompositions.
 */
data class BranchScrollSnapshot(
    val firstVisibleItemIndex: Int = 0,
    val firstVisibleItemScrollOffset: Int = 0,
    val isFollowingBottom: Boolean = true,
    val unreadWhileDetached: Int = 0,
    val hasInitializedPosition: Boolean = false,
    val lastObservedTailMessageId: String? = null,
)

/**
 * Immutable fork dialog draft state held inside [DraftUiState] so fork target coordinates,
 * edited text, optional dialog title, and stable [idempotencyKey] survive layout transitions
 * and failed retries atomically.
 */
data class PendingForkDraft(
    val targetBranchId: String? = null,
    val parentNodeId: String? = null,
    val parentNo: Long? = null,
    val fromRoot: Boolean = false,
    val text: String = "",
    val attachments: List<DraftAttachment> = emptyList(),
    val titleOverride: String? = null,
    val idempotencyKey: String = UUID.randomUUID().toString(),
    val draftInstanceId: String = UUID.randomUUID().toString(),
    val revision: Long = 0L,
) {
    val hasSendableContent: Boolean
        get() = text.trim().isNotEmpty() || attachments.isNotEmpty()
}

/**
 * In-memory Save-As-Agent dialog continuity draft held in [DraftUiState] so unsaved form input,
 * snapshot configuration, submission state, and server errors survive `600dp` / `700dp` layout
 * transitions within the active branch slot.
 */
data class PendingSaveAgentDraft(
    val sessionId: String? = null,
    val originBranchId: String? = null,
    val saveAsNew: Boolean = true,
    val targetPresetId: String? = null,
    val targetPresetVersion: Long? = null,
    val name: String = "",
    val description: String = "",
    val systemPrompt: String = "",
    val workMode: WorkMode = WorkMode.AGENT,
    val modelId: String? = null,
    val thinkingLevel: String? = null,
    val tools: Set<String> = emptySet(),
    val skills: List<String> = emptyList(),
    val lockEnv: Boolean = false,
    val isSubmitting: Boolean = false,
    val errorMessage: String? = null,
    val draftInstanceId: String = UUID.randomUUID().toString(),
)

/**
 * Per-branch share long-image export state hosted in [DraftStore] so crossing compact <-> regular
 * layout boundaries mid-render or mid-gallery-save never restarts rendering or duplicates saves.
 */
data class ShareExportState(
    val renderKey: String? = null,
    val exportedJpegBytes: ByteArray? = null,
    val widthPx: Int = 0,
    val heightPx: Int = 0,
    val suggestedFileName: String? = null,
    val isRendering: Boolean = false,
    val isSavingToGallery: Boolean = false,
    val isExportActionRunning: Boolean = false,
    val saveResultMessage: String? = null,
    val errorMessage: String? = null,
) {
    override fun equals(other: Any?): Boolean {
        if (this === other) return true
        if (other !is ShareExportState) return false
        val bytesEqual = when {
            exportedJpegBytes == null && other.exportedJpegBytes == null -> true
            exportedJpegBytes != null && other.exportedJpegBytes != null -> exportedJpegBytes.contentEquals(other.exportedJpegBytes)
            else -> false
        }
        return renderKey == other.renderKey && widthPx == other.widthPx && heightPx == other.heightPx &&
            suggestedFileName == other.suggestedFileName && isRendering == other.isRendering &&
            isSavingToGallery == other.isSavingToGallery && isExportActionRunning == other.isExportActionRunning &&
            saveResultMessage == other.saveResultMessage && errorMessage == other.errorMessage && bytesEqual
    }

    override fun hashCode(): Int {
        var r = renderKey?.hashCode() ?: 0
        r = 31 * r + (exportedJpegBytes?.contentHashCode() ?: 0)
        r = 31 * r + widthPx; r = 31 * r + heightPx
        r = 31 * r + (suggestedFileName?.hashCode() ?: 0)
        r = 31 * r + isRendering.hashCode(); r = 31 * r + isSavingToGallery.hashCode()
        r = 31 * r + isExportActionRunning.hashCode()
        r = 31 * r + (saveResultMessage?.hashCode() ?: 0)
        r = 31 * r + (errorMessage?.hashCode() ?: 0)
        return r
    }
}

data class DraftSubmissionSettlement(
    val cleared: Boolean,
    val wasDetached: Boolean,
    val adoptedActiveSlot: Boolean,
)

data class DraftSubmissionSnapshot(
    val scope: ServerIdentityScope,
    val branchKey: String,
    val version: Long,
    val text: String,
    val attachmentIds: List<String>,
    val quotedMessagePreview: String?,
    val quotedSpaceRefs: List<String>,
    val slotInstanceId: Long = 0L,
)

data class DraftUiState(
    val activeBranchKey: String = NEW_CONVERSATION_DRAFT_KEY,
    val version: Long = 0L,
    val text: String = "",
    val attachments: List<DraftAttachment> = emptyList(),
    val selectedModelId: String? = null,
    val selectedAgentId: String? = null,
    val thinkingLevel: String? = null,
    val selectedEnvironmentId: String? = null,
    val imageGenParams: ImageGenParams = ImageGenParams(),
    val quotedMessagePreview: String? = null,
    val quotedSpaceRefs: List<String> = emptyList(),
    val workMode: WorkMode? = null,
    val lockEnv: Boolean = false,
    val pendingFork: PendingForkDraft? = null,
    val pendingSaveAgentDraft: PendingSaveAgentDraft? = null,
    val shareSelectionMode: Boolean = false,
    val selectedShareMessageIds: Set<String> = emptySet(),
    val isShareExportOpen: Boolean = false,
    val shareExportDarkTheme: Boolean? = null,
    val shareExportState: ShareExportState = ShareExportState(),
) {
    val hasSendableContent: Boolean
        get() = text.trim().isNotEmpty() || attachments.isNotEmpty() || quotedSpaceRefs.isNotEmpty()

    val hasPendingFork: Boolean
        get() = pendingFork != null

    val pendingForkTargetBranchId: String?
        get() = pendingFork?.targetBranchId

    val pendingForkParentNodeId: String?
        get() = pendingFork?.parentNodeId

    val pendingForkParentNo: Long?
        get() = pendingFork?.parentNo

    val pendingForkText: String
        get() = pendingFork?.text.orEmpty()

    internal fun toSlotMetadata(): DraftSlotMetadata = DraftSlotMetadata(
        selectedModelId = selectedModelId,
        selectedAgentId = selectedAgentId,
        thinkingLevel = thinkingLevel,
        selectedEnvironmentId = selectedEnvironmentId,
        imageGenParams = imageGenParams,
        quotedMessagePreview = quotedMessagePreview,
        quotedSpaceRefs = quotedSpaceRefs,
        workMode = workMode,
        lockEnv = lockEnv,
        pendingFork = pendingFork,
        pendingSaveAgentDraft = pendingSaveAgentDraft,
        shareSelectionMode = shareSelectionMode,
        selectedShareMessageIds = selectedShareMessageIds,
        isShareExportOpen = isShareExportOpen,
        shareExportDarkTheme = shareExportDarkTheme,
        shareExportState = shareExportState,
    )

    internal fun applyingSlot(
        branchKey: String,
        slotVersion: Long,
        text: String,
        attachments: List<DraftAttachment>,
        meta: DraftSlotMetadata,
    ): DraftUiState = copy(
        activeBranchKey = branchKey,
        version = slotVersion,
        text = text,
        attachments = attachments,
        selectedModelId = meta.selectedModelId,
        selectedAgentId = meta.selectedAgentId,
        thinkingLevel = meta.thinkingLevel,
        selectedEnvironmentId = meta.selectedEnvironmentId,
        imageGenParams = meta.imageGenParams,
        quotedMessagePreview = meta.quotedMessagePreview,
        quotedSpaceRefs = meta.quotedSpaceRefs,
        workMode = meta.workMode,
        lockEnv = meta.lockEnv,
        pendingFork = meta.pendingFork,
        pendingSaveAgentDraft = meta.pendingSaveAgentDraft,
        shareSelectionMode = meta.shareSelectionMode,
        selectedShareMessageIds = meta.selectedShareMessageIds,
        isShareExportOpen = meta.isShareExportOpen,
        shareExportDarkTheme = meta.shareExportDarkTheme,
        shareExportState = meta.shareExportState,
    )

    internal fun clearingPendingFork(): DraftUiState = copy(pendingFork = null)

    internal fun applyingQueuedRecall(
        recalledText: String,
        recalledAttachments: List<DraftAttachment>,
        skipTextIfTrimmedEquals: String? = null,
    ): DraftUiState {
        val (mergedText, mergedAttachments) = mergeQueuedRecallContent(
            existingText = text,
            existingAttachments = attachments,
            recalledText = recalledText,
            recalledAttachments = recalledAttachments,
            existingQuotedPreview = quotedMessagePreview,
            existingQuotedSpaceRefs = quotedSpaceRefs,
            skipTextIfTrimmedEquals = skipTextIfTrimmedEquals,
        )
        return copy(text = mergedText, attachments = mergedAttachments)
    }

    internal fun matchesSubmission(snapshot: DraftSubmissionSnapshot): Boolean =
        version == snapshot.version &&
            text == snapshot.text &&
            attachments.map { it.id } == snapshot.attachmentIds &&
            quotedMessagePreview == snapshot.quotedMessagePreview &&
            quotedSpaceRefs == snapshot.quotedSpaceRefs

    internal fun strippingSubmittedDelta(
        snapshot: DraftSubmissionSnapshot, nextBranchKey: String, nextVersion: Long,
    ): DraftUiState {
        val submittedIds = snapshot.attachmentIds.toSet()
        val submittedRefs = snapshot.quotedSpaceRefs.toSet()
        return copy(
            activeBranchKey = nextBranchKey,
            version = nextVersion,
            text = if (text == snapshot.text) "" else text,
            attachments = attachments.filterNot { it.id in submittedIds },
            quotedMessagePreview = quotedMessagePreview?.takeUnless { it == snapshot.quotedMessagePreview },
            quotedSpaceRefs = quotedSpaceRefs.filterNot { it in submittedRefs },
        )
    }
}

internal fun formatDraftOutboundText(
    rawText: String,
    quotedPreview: String?,
    quotedSpaceRefs: List<String>,
): String = buildString {
    if (!quotedPreview.isNullOrBlank()) append("> ").append(quotedPreview.replace("\n", "\n> ")).append("\n\n")
    if (quotedSpaceRefs.isNotEmpty()) append(quotedSpaceRefs.joinToString(" ")).append("\n")
    append(rawText.trim())
}.trim()

internal fun mergeQueuedRecallContent(
    existingText: String,
    existingAttachments: List<DraftAttachment>,
    recalledText: String,
    recalledAttachments: List<DraftAttachment>,
    existingQuotedPreview: String? = null,
    existingQuotedSpaceRefs: List<String> = emptyList(),
    skipTextIfTrimmedEquals: String? = null,
): Pair<String, List<DraftAttachment>> {
    val trimmedExisting = existingText.trim()
    val trimmedRecalled = recalledText.trim()
    val trimmedSkip = skipTextIfTrimmedEquals?.trim()?.takeIf { it.isNotEmpty() }
    val existingRendered = if (!existingQuotedPreview.isNullOrBlank() || existingQuotedSpaceRefs.isNotEmpty()) {
        formatDraftOutboundText(existingText, existingQuotedPreview, existingQuotedSpaceRefs)
    } else {
        trimmedExisting
    }
    val skipText = trimmedRecalled.isEmpty() ||
        (existingRendered.isNotEmpty() && (
            existingRendered == trimmedRecalled ||
                (trimmedSkip != null && existingRendered == trimmedSkip)
            )) ||
        (trimmedExisting.isNotEmpty() && (
            trimmedExisting == trimmedRecalled ||
                (trimmedSkip != null && trimmedExisting == trimmedSkip)
            ))
    val mergedText = when {
        skipText -> existingText
        existingText.isBlank() -> recalledText
        else -> "$recalledText\n$existingText"
    }
    val seenIds = HashSet<String>(existingAttachments.size + recalledAttachments.size)
    val seenStorageKeys = HashSet<String>()
    val seenQuotedRefs = HashSet<String>()
    fun DraftAttachment.recordSeen() {
        seenIds += id
        storageKey?.trim()?.takeIf { it.isNotEmpty() }?.let { seenStorageKeys += it }
        quotedRef?.trim()?.takeIf { it.isNotEmpty() }?.let { seenQuotedRefs += it }
    }
    fun DraftAttachment.isDuplicate(): Boolean {
        if (id in seenIds) return true
        val sk = storageKey?.trim()?.takeIf { it.isNotEmpty() }
        if (sk != null && sk in seenStorageKeys) return true
        val qr = quotedRef?.trim()?.takeIf { it.isNotEmpty() }
        return qr != null && qr in seenQuotedRefs
    }
    existingAttachments.forEach { it.recordSeen() }
    val uniqueRecalled = ArrayList<DraftAttachment>(recalledAttachments.size)
    for (att in recalledAttachments) {
        if (!att.isDuplicate()) {
            att.recordSeen()
            uniqueRecalled += att
        }
    }
    val mergedAttachments = if (uniqueRecalled.isEmpty()) existingAttachments else uniqueRecalled + existingAttachments
    return mergedText to mergedAttachments
}

internal data class DraftSlotMetadata(
    val selectedModelId: String? = null,
    val selectedAgentId: String? = null,
    val thinkingLevel: String? = null,
    val selectedEnvironmentId: String? = null,
    val imageGenParams: ImageGenParams = ImageGenParams(),
    val quotedMessagePreview: String? = null,
    val quotedSpaceRefs: List<String> = emptyList(),
    val workMode: WorkMode? = null,
    val lockEnv: Boolean = false,
    val pendingFork: PendingForkDraft? = null,
    val pendingSaveAgentDraft: PendingSaveAgentDraft? = null,
    val shareSelectionMode: Boolean = false,
    val selectedShareMessageIds: Set<String> = emptySet(),
    val isShareExportOpen: Boolean = false,
    val shareExportDarkTheme: Boolean? = null,
    val shareExportState: ShareExportState = ShareExportState(),
) {
    fun withoutQuotes(): DraftSlotMetadata = copy(quotedMessagePreview = null, quotedSpaceRefs = emptyList())

    fun strippingSubmittedQuotes(snapshot: DraftSubmissionSnapshot): DraftSlotMetadata {
        val submittedRefs = snapshot.quotedSpaceRefs.toSet()
        return copy(
            quotedMessagePreview = quotedMessagePreview?.takeUnless { it == snapshot.quotedMessagePreview },
            quotedSpaceRefs = quotedSpaceRefs.filterNot { it in submittedRefs },
        )
    }
}
