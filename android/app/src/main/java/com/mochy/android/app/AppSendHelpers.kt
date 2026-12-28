package com.mochy.android.app

import android.content.Context
import android.util.Log
import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.chat.AgentSelectionPayload
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.OutboundImageSource
import com.mochy.android.domain.chat.QueuedDeliveryMode
import com.mochy.android.domain.chat.isPlainStorageKey
import com.mochy.android.domain.chat.isValidServerNodeId
import com.mochy.android.domain.chat.parseInlineImageDataUri
import com.mochy.android.domain.chat.resolveOutboundImageSource
import com.mochy.android.domain.session.BranchAgentSelection
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.domain.session.resolveEffectiveAgentSelection
import com.mochy.android.domain.workspace.InitialBranchEnvironment
import com.mochy.android.features.chat.composer.COMPOSER_MAX_DRAFT_IMAGES
import com.mochy.android.shared.media.readAttachmentBytes
import com.mochy.android.stores.AgentCatalogUiState
import com.mochy.android.stores.DraftSlotHandle
import com.mochy.android.stores.DraftStore
import com.mochy.android.stores.DraftSubmissionSnapshot
import com.mochy.android.stores.DraftUiState
import com.mochy.android.stores.RunAdmissionOutcome
import com.mochy.android.transport.api.ChatAttachmentClient
import com.mochy.android.transport.http.ApiError
import com.mochy.android.transport.http.AuthSnapshot
import java.util.UUID
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

/**
 * Mutually exclusive fork position matching `internal/run/httpapi/routes.go`'s `forkTarget`
 * contract: exactly one of [fromNodeId] (valid server node ID), [fromNo] (`> 0`), or
 * [fromRoot] (`true`) is populated.
 */
internal data class ResolvedForkTarget(
    val fromNodeId: String? = null,
    val fromNo: Long? = null,
    val fromRoot: Boolean = false,
) {
    init {
        val count = listOf(fromNodeId != null, fromNo != null && fromNo > 0L, fromRoot).count { it }
        require(count == 1) { "ResolvedForkTarget must specify exactly one fork position" }
    }
}

/**
 * Normalizes any UI fork trigger (message fork, edit-and-fork including first user message at
 * seq 1 whose parent is root, map-node fork, or panel branch fork) into a single valid server
 * fork target so the outbound payload never supplies 0 or 2 mutually exclusive coordinates.
 *
 * Returns `null` when an explicit non-blank [fromNodeId] was supplied (for example, from a map
 * node or local optimistic entry) and fails [isValidServerNodeId], rather than silently falling
 * back to `lastSeqNo` and forking from the wrong node.
 */
internal fun resolveForkTarget(
    fromNodeId: String?,
    fromNo: Long?,
    fromRoot: Boolean,
    branchMessages: List<ChatMessage>,
): ResolvedForkTarget? {
    if (fromRoot) return ResolvedForkTarget(fromRoot = true)
    if (fromNo != null) {
        return if (fromNo > 0L) {
            ResolvedForkTarget(fromNo = fromNo)
        } else {
            ResolvedForkTarget(fromRoot = true)
        }
    }
    val explicitNodeId = fromNodeId?.trim()?.takeIf { it.isNotEmpty() }
    if (explicitNodeId != null) {
        return if (isValidServerNodeId(explicitNodeId)) {
            ResolvedForkTarget(fromNodeId = explicitNodeId)
        } else {
            null
        }
    }
    val lastSeqNo = branchMessages.asSequence()
        .map { it.seqNo }
        .filter { it > 0L }
        .maxOrNull()
    if (lastSeqNo != null) {
        return ResolvedForkTarget(fromNo = lastSeqNo)
    }
    val lastValidNodeId = branchMessages.asReversed()
        .asSequence()
        .map { it.id.trim() }
        .firstOrNull(::isValidServerNodeId)
    if (lastValidNodeId != null) {
        return ResolvedForkTarget(fromNodeId = lastValidNodeId)
    }
    return ResolvedForkTarget(fromRoot = true)
}

internal fun buildAgentSelectionPayload(
    draft: DraftUiState,
    catalog: AgentCatalogUiState,
    workMode: WorkMode,
    activeSelection: BranchAgentSelection? = null,
): AgentSelectionPayload {
    val resolved = resolveEffectiveAgentSelection(
        selectedAgentId = draft.selectedAgentId,
        selectedModelId = draft.selectedModelId,
        selectedThinkingTier = draft.thinkingLevel,
        activeSelection = activeSelection,
        agentPresets = catalog.agentPresets,
        models = catalog.models,
    )
    val model = resolved.resolvedModelId?.let { id -> catalog.models.firstOrNull { it.id == id } }
    val allowCapabilityOverrides = workMode == WorkMode.AGENT && !resolved.targetAgentId.isNullOrBlank()
    val tools = if (allowCapabilityOverrides) resolved.matchingSelection?.tools?.toList() else null
    val skills = if (allowCapabilityOverrides) resolved.matchingSelection?.skills?.toList() else null
    return AgentSelectionPayload(
        presetId = resolved.targetAgentId,
        model = resolved.resolvedModelId,
        thinking = resolved.resolvedThinkingTier,
        tools = tools,
        skills = skills,
        systemPrompt = resolved.preset?.spec?.systemPrompt?.takeIf { it.isNotBlank() },
        chat = workMode == WorkMode.CHAT,
        imageModel = if (model?.outputsImage == true) model.id else null,
        imageParams = draft.imageGenParams.takeIf { it.nonAutoOptionCount > 0 },
    )
}

internal class InFlightQueuedSubmission(
    val scope: ServerIdentityScope,
    val authEpoch: Long,
    val branchKey: String,
    val draftVersion: Long,
    val content: String,
    val snapshot: DraftSubmissionSnapshot,
)

internal fun validateDraftAttachmentsForSend(draft: DraftUiState): String? = when {
    draft.attachments.any { it.isUploading } -> "附件仍在上传，请稍候再发送"
    draft.attachments.any { it.uploadError != null || !it.hasSendableReference } -> "存在未上传成功的附件，请重试或移除后再发送"
    else -> null
}

internal fun resolveRecallMaxImages(
    draft: DraftUiState,
    catalog: AgentCatalogUiState,
    activeSelection: BranchAgentSelection?,
): Int {
    val resolved = resolveEffectiveAgentSelection(
        selectedAgentId = draft.selectedAgentId,
        selectedModelId = draft.selectedModelId,
        selectedThinkingTier = draft.thinkingLevel,
        activeSelection = activeSelection,
        agentPresets = catalog.agentPresets,
        models = catalog.models,
        fallbackToFirstEnabledModel = false,
    )
    val activeModel = catalog.models.firstOrNull { it.id == resolved.resolvedModelId }
        ?: catalog.models.firstOrNull { it.enabled }
    return (activeModel?.maxImages ?: COMPOSER_MAX_DRAFT_IMAGES).coerceIn(0, COMPOSER_MAX_DRAFT_IMAGES)
}

internal fun buildOutboundParts(
    content: String,
    attachments: List<DraftAttachment>,
): List<MessagePart> = buildList {
    if (content.isNotEmpty()) add(MessagePart.Text(text = content))
    for (att in attachments) {
        if (att.isImage) {
            val source = resolveOutboundImageSource(
                quotedRef = att.quotedRef,
                storageKey = att.storageKey,
                inlineDataUri = att.inlineDataUri,
                fallbackRef = att.remoteRef,
                cloudSpacePath = att.cloudSpacePath,
            ) ?: continue
            val quotedRef = (source as? OutboundImageSource.Quoted)?.ref
            val storageKey = att.storageKey?.trim()?.takeIf(::isPlainStorageKey)
                ?: (source as? OutboundImageSource.StorageKey)?.key
            val inlineUri = (source as? OutboundImageSource.InlineData)?.dataUri
                ?: att.inlineDataUri?.trim()?.takeIf { parseInlineImageDataUri(it) != null }
            val displayRef = att.remoteRef?.trim()?.takeIf { it.isNotEmpty() }
                ?: storageKey
                ?: inlineUri
                ?: quotedRef
                ?: continue
            add(
                MessagePart.ImageAttachment(
                    id = att.id,
                    ref = displayRef,
                    storageKey = storageKey,
                    inlineDataUri = inlineUri,
                    quotedRef = quotedRef,
                    mimeType = att.mimeType,
                    width = att.width,
                    height = att.height,
                    sizeBytes = att.sizeBytes,
                    sourceRef = att.sourceRef,
                ),
            )
        } else {
            val key = att.storageKey?.trim()?.takeIf { it.isNotEmpty() }
                ?: att.remoteRef?.trim()?.takeIf { it.isNotEmpty() }
                ?: att.cloudSpacePath?.trim()?.takeIf { it.isNotEmpty() }
                ?: continue
            add(
                MessagePart.FileReference(
                    id = att.sourceRef ?: att.id,
                    name = att.name,
                    path = key,
                    mimeType = att.mimeType,
                    sizeBytes = att.sizeBytes,
                ),
            )
        }
    }
}

internal sealed interface SubmitFingerprint {
    val scope: ServerIdentityScope
    val authEpoch: Long
}

internal data class LogicalSubmitFingerprint(
    override val scope: ServerIdentityScope,
    override val authEpoch: Long,
    val branchKey: String,
    val workMode: WorkMode,
    val content: String,
    val parts: List<MessagePart>,
    val agent: AgentSelectionPayload,
    val mountId: String?,
    val initialEnvironment: InitialBranchEnvironment? = null,
    val enqueue: Boolean,
    val deliver: QueuedDeliveryMode?,
    val lockEnv: Boolean,
    val newDraftSlotIdentity: String? = null,
) : SubmitFingerprint

internal data class ForkSubmitFingerprint(
    override val scope: ServerIdentityScope,
    override val authEpoch: Long,
    val branchKey: String,
    val fromNodeId: String?,
    val fromNo: Long?,
    val fromRoot: Boolean,
    val content: String,
    val parts: List<MessagePart> = emptyList(),
    val agent: AgentSelectionPayload,
    val mountId: String?,
) : SubmitFingerprint

internal data class AcquiredSubmitKey(val idemKey: String, val isIdenticalRetry: Boolean)

/**
 * Thread-safe idempotency key ledger for [AppSendBridge], reusing keys across identical retries
 * of failed submissions and forks while issuing fresh keys whenever the payload or target changes.
 */
internal class SubmitIdempotencyTracker {
    private data class PendingKeyEntry(val idemKey: String, val activeCount: Int, val lastTouchedMs: Long)

    private val lock = Any()
    private val pendingKeys = LinkedHashMap<SubmitFingerprint, PendingKeyEntry>()

    fun acquire(fingerprint: SubmitFingerprint): AcquiredSubmitKey = synchronized(lock) {
        val nowMs = System.currentTimeMillis()
        evictLocked(fingerprint.scope, fingerprint.authEpoch, nowMs)
        val existing = pendingKeys.remove(fingerprint)
        val entry = existing?.copy(activeCount = existing.activeCount + 1, lastTouchedMs = nowMs)
            ?: PendingKeyEntry(idemKey = "run_${UUID.randomUUID()}", activeCount = 1, lastTouchedMs = nowMs)
        pendingKeys[fingerprint] = entry
        AcquiredSubmitKey(idemKey = entry.idemKey, isIdenticalRetry = existing != null)
    }

    fun release(
        fingerprint: SubmitFingerprint,
        idemKey: String,
        outcome: RunAdmissionOutcome,
        isIdenticalRetry: Boolean,
    ) = synchronized(lock) {
        val entry = pendingKeys[fingerprint] ?: return@synchronized
        if (entry.idemKey != idemKey) return@synchronized
        val remaining = (entry.activeCount - 1).coerceAtLeast(0)
        val keep = when (outcome) {
            is RunAdmissionOutcome.Accepted -> false
            is RunAdmissionOutcome.Failed -> !outcome.definitiveRejection
            RunAdmissionOutcome.Aborted, is RunAdmissionOutcome.Stale -> remaining > 0
            RunAdmissionOutcome.Duplicate -> isIdenticalRetry && remaining > 0
        }
        pendingKeys.remove(fingerprint)
        if (keep) {
            val nowMs = System.currentTimeMillis()
            pendingKeys[fingerprint] = PendingKeyEntry(entry.idemKey, remaining, nowMs)
            evictLocked(fingerprint.scope, fingerprint.authEpoch, nowMs)
        }
    }

    fun retireKey(scope: ServerIdentityScope, authEpoch: Long, idemKey: String) = synchronized(lock) {
        val trimmed = idemKey.trim()
        if (trimmed.isEmpty()) return@synchronized
        pendingKeys.entries.removeAll { (fp, entry) ->
            fp.scope == scope && fp.authEpoch == authEpoch && entry.idemKey == trimmed
        }
    }

    private fun evictLocked(activeScope: ServerIdentityScope, authEpoch: Long, nowMs: Long) {
        val it = pendingKeys.entries.iterator()
        var inactiveCount = 0
        while (it.hasNext()) {
            val (key, entry) = it.next()
            val staleScope = key.authEpoch != authEpoch || key.scope != activeScope
            val expired = entry.activeCount == 0 && nowMs - entry.lastTouchedMs >= FAILED_SUBMIT_KEY_TTL_MS
            if (staleScope || expired) it.remove() else if (entry.activeCount == 0) inactiveCount++
        }
        val trim = pendingKeys.entries.iterator()
        while (inactiveCount > MAX_INACTIVE_SUBMIT_KEYS && trim.hasNext()) {
            if (trim.next().value.activeCount == 0) { trim.remove(); inactiveCount-- }
        }
    }

    private companion object {
        const val MAX_INACTIVE_SUBMIT_KEYS = 32
        const val FAILED_SUBMIT_KEY_TTL_MS = 10L * 60L * 1000L
    }
}

internal suspend fun uploadPinnedDraftAttachment(
    appContext: Context,
    chatAttachmentClient: ChatAttachmentClient,
    draftStore: DraftStore,
    slotHandle: DraftSlotHandle,
    authSnapshot: AuthSnapshot,
    attachmentId: String,
    localUri: String,
    fileName: String,
    mimeType: String,
    isAuthCurrent: () -> Boolean,
) {
    if (!isAuthCurrent()) return
    val bytesResult = withContext(Dispatchers.IO) { readAttachmentBytes(appContext, localUri) }
    if (!isAuthCurrent()) return
    val bytes = bytesResult.getOrElse { err ->
        Log.w("AppSendBridge", "Failed reading local attachment $fileName", err)
        draftStore.updateAttachment(slotHandle, attachmentId) {
            it.copy(uploadProgress = null, uploadError = err.message ?: "读取附件失败")
        }
        return
    }
    try {
        if (!isAuthCurrent()) return
        val uploaded = chatAttachmentClient.uploadAttachment(
            fileName = fileName,
            mimeType = mimeType,
            bytes = bytes,
            idemKey = "att_${UUID.randomUUID()}",
            authSnapshot = authSnapshot,
        )
        if (!isAuthCurrent()) return
        draftStore.updateAttachment(slotHandle, attachmentId) {
            it.copy(
                remoteRef = uploaded.s3Key,
                storageKey = uploaded.s3Key,
                sourceRef = uploaded.objectId.takeIf { id -> id.isNotBlank() } ?: it.sourceRef,
                sizeBytes = uploaded.sizeBytes.takeIf { s -> s > 0L } ?: bytes.size.toLong(),
                uploadProgress = 1f,
                uploadError = null,
            )
        }
    } catch (e: CancellationException) {
        throw e
    } catch (e: ApiError) {
        Log.w("AppSendBridge", "Failed uploading composer attachment $fileName", e)
        if (!isAuthCurrent()) return
        draftStore.updateAttachment(slotHandle, attachmentId) {
            it.copy(uploadProgress = null, uploadError = e.message)
        }
    }
}
