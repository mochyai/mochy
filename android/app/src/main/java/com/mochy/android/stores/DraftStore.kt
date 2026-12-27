package com.mochy.android.stores

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.chat.ImageGenParams
import com.mochy.android.domain.chat.NEW_CONVERSATION_DRAFT_KEY
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.transport.local.DraftPersistence
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update

/**
 * Manages active composer draft text, attachments, responder/environment selections, quotes,
 * Cloud Space file references, single-source share selection & export theme continuity,
 * cross-layout continuity state (`workMode`, `lockEnv`, pending fork/save-agent drafts,
 * per-branch scroll snapshot), and atomic draft adoption onto newly created branches.
 */
class DraftStore(
    draftPersistence: DraftPersistence,
    clockMs: () -> Long = System::currentTimeMillis,
    dispatcher: CoroutineDispatcher = Dispatchers.Default,
    persistDebounceMs: Long = DEFAULT_PERSIST_DEBOUNCE_MS,
) {
    private val scopeOwner = ScopedCoroutineOwner(dispatcher)
    private val draftLock = Any()
    private val persistence = DraftPersistenceCoordinator(draftPersistence, scopeOwner, clockMs, persistDebounceMs)
    private val slots = DraftSlotCoordinator(persistence)

    private val _state = MutableStateFlow(DraftUiState())
    val state: StateFlow<DraftUiState> = _state.asStateFlow()

    fun loadDraft(
        scope: ServerIdentityScope,
        branchKey: String = NEW_CONVERSATION_DRAFT_KEY,
        advanceVersion: Boolean = false,
    ) = synchronized(draftLock) {
        _state.value = slots.loadSlot(scope, branchKey, _state.value, advanceVersion = advanceVersion)
    }

    fun matchesUnchangedSubmission(snapshot: DraftSubmissionSnapshot): Boolean = synchronized(draftLock) {
        slots.matchesUnchangedSubmission(snapshot, _state.value)
    }

    fun captureSubmissionSnapshot(scope: ServerIdentityScope): DraftSubmissionSnapshot = synchronized(draftLock) {
        val cur = _state.value
        DraftSubmissionSnapshot(
            scope, cur.activeBranchKey, cur.version, cur.text,
            cur.attachments.map { it.id }, cur.quotedMessagePreview, cur.quotedSpaceRefs,
            slots.slotInstanceId(scope, cur.activeBranchKey),
        )
    }

    fun updateText(text: String) = mutateActiveDraft { cur -> cur.copy(text = text) }

    fun restoreQueuedInput(
        text: String,
        attachments: List<DraftAttachment> = emptyList(),
        skipTextIfTrimmedEquals: String? = null,
    ) {
        if (text.isBlank() && attachments.isEmpty()) return
        synchronized(draftLock) {
            val cur = _state.value
            val merged = cur.applyingQueuedRecall(text, attachments, skipTextIfTrimmedEquals)
            if (merged.text == cur.text && merged.attachments == cur.attachments) return
            val next = merged.copy(version = slots.nextActiveVersion(cur.activeBranchKey))
            _state.value = next
            slots.scheduleActivePersist(next)
        }
    }

    fun mergedRecalledImageCount(
        scope: ServerIdentityScope, branchKey: String, recalledAttachments: List<DraftAttachment>,
    ): Int = synchronized(draftLock) {
        slots.mergedRecalledImageCount(scope, branchKey, recalledAttachments, _state.value)
    }

    fun restoreQueuedInputForBranch(
        scope: ServerIdentityScope,
        branchKey: String,
        text: String,
        attachments: List<DraftAttachment> = emptyList(),
        skipTextIfTrimmedEquals: String? = null,
    ) {
        if (text.isBlank() && attachments.isEmpty()) return
        synchronized(draftLock) {
            val cur = _state.value
            if (slots.isActiveSlot(scope, branchKey, cur)) {
                val merged = cur.applyingQueuedRecall(text, attachments, skipTextIfTrimmedEquals)
                if (merged.text == cur.text && merged.attachments == cur.attachments) return
                val next = merged.copy(version = slots.nextActiveVersion(cur.activeBranchKey))
                _state.value = next
                slots.scheduleActivePersist(next)
                return
            }
            slots.restoreQueuedInputInPersistedSlot(scope, branchKey, text, attachments, skipTextIfTrimmedEquals)
        }
    }

    fun addAttachment(attachment: DraftAttachment) = mutateActiveDraft { cur ->
        cur.copy(attachments = cur.attachments.filterNot { it.id == attachment.id } + attachment)
    }

    fun addAttachmentToActiveSlot(scope: ServerIdentityScope, attachment: DraftAttachment): DraftSlotHandle =
        synchronized(draftLock) {
            val cur = _state.value
            val next = cur.copy(
                attachments = cur.attachments.filterNot { it.id == attachment.id } + attachment,
                version = slots.nextActiveVersion(cur.activeBranchKey),
            )
            _state.value = next
            slots.scheduleActivePersist(next)
            slots.slotHandle(scope, next.activeBranchKey)
        }

    fun captureSlotHandle(scope: ServerIdentityScope): DraftSlotHandle = synchronized(draftLock) {
        slots.slotHandle(scope, _state.value.activeBranchKey)
    }

    fun updateAttachment(slotHandle: DraftSlotHandle, attachmentId: String, transform: (DraftAttachment) -> DraftAttachment): Boolean =
        synchronized(draftLock) { updateAttachmentInSlotLocked(slotHandle.scope, slotHandle.currentBranchKey, attachmentId, transform) }

    fun updateAttachment(id: String, transform: (DraftAttachment) -> DraftAttachment) = synchronized(draftLock) {
        updateActiveAttachmentLocked(id, transform)
    }

    fun updateAttachmentInSlot(
        scope: ServerIdentityScope, branchKey: String, attachmentId: String,
        transform: (DraftAttachment) -> DraftAttachment,
    ): Boolean = synchronized(draftLock) { updateAttachmentInSlotLocked(scope, branchKey, attachmentId, transform) }

    fun removeAttachment(id: String) = mutateActiveDraft { cur ->
        cur.copy(attachments = cur.attachments.filterNot { it.id == id })
    }

    fun appendSpaceReference(path: String) {
        val trimmed = path.trim()
        if (trimmed.isEmpty()) return
        synchronized(draftLock) {
            val cur = _state.value
            if (trimmed in cur.quotedSpaceRefs) return
            val next = cur.copy(quotedSpaceRefs = cur.quotedSpaceRefs + trimmed, version = slots.nextActiveVersion(cur.activeBranchKey))
            _state.value = next
            slots.rememberActiveMetadata(next)
        }
    }

    fun removeSpaceReference(path: String) {
        val trimmed = path.trim()
        synchronized(draftLock) {
            val cur = _state.value
            val nextRefs = cur.quotedSpaceRefs.filterNot { it == trimmed }
            if (nextRefs.size == cur.quotedSpaceRefs.size) return
            val next = cur.copy(quotedSpaceRefs = nextRefs, version = slots.nextActiveVersion(cur.activeBranchKey))
            _state.value = next
            slots.rememberActiveMetadata(next)
        }
    }

    fun setResponder(modelId: String?, agentId: String?) = mutateMetadata {
        it.copy(selectedModelId = modelId?.takeIf { id -> id.isNotBlank() }, selectedAgentId = agentId?.takeIf { id -> id.isNotBlank() })
    }
    fun setThinkingLevel(level: String?) = mutateMetadata { it.copy(thinkingLevel = level?.takeIf { lv -> lv.isNotBlank() }) }
    fun setEnvironment(envId: String?) = mutateMetadata { it.copy(selectedEnvironmentId = envId?.takeIf { id -> id.isNotBlank() }) }
    fun setImageGenParams(params: ImageGenParams) = mutateMetadata { it.copy(imageGenParams = params) }
    fun setWorkMode(workMode: WorkMode?) = mutateMetadata { it.copy(workMode = workMode) }
    fun setLockEnv(lockEnv: Boolean) = mutateMetadata { it.copy(lockEnv = lockEnv) }

    fun setPendingFork(draft: PendingForkDraft?) = mutateMetadata { it.copy(pendingFork = draft) }

    fun updatePendingForkText(text: String) = mutateMetadata { cur ->
        cur.pendingFork?.let { cur.copy(pendingFork = it.copy(text = text, revision = it.revision + 1L)) } ?: cur
    }

    fun removePendingForkAttachment(attachmentId: String) = mutateMetadata { cur ->
        val pf = cur.pendingFork ?: return@mutateMetadata cur
        val remaining = pf.attachments.filterNot { it.id == attachmentId }
        if (remaining.size == pf.attachments.size) cur else cur.copy(pendingFork = pf.copy(attachments = remaining, revision = pf.revision + 1L))
    }

    fun clearPendingFork() = mutateMetadata { it.clearingPendingFork() }

    fun clearPendingForkIfMatching(
        scope: ServerIdentityScope, branchKey: String, draftInstanceId: String, expectedRevision: Long,
    ): Boolean = synchronized(draftLock) {
        slots.clearPendingForkIfMatching(scope, branchKey, _state.value, draftInstanceId, expectedRevision) { _state.value = it }
    }

    fun setPendingSaveAgentDraft(draft: PendingSaveAgentDraft?) = mutateMetadata { it.copy(pendingSaveAgentDraft = draft) }
    fun clearPendingSaveAgentDraft() = mutateMetadata { it.copy(pendingSaveAgentDraft = null) }

    fun updatePendingSaveAgentDraftById(
        scope: ServerIdentityScope, branchKey: String, draftInstanceId: String,
        transform: (PendingSaveAgentDraft) -> PendingSaveAgentDraft?,
    ): Boolean = synchronized(draftLock) {
        slots.updatePendingSaveAgentById(scope, branchKey, _state.value, draftInstanceId, transform) { _state.value = it }
    }

    fun enterShareSelection(initialMessageIds: Set<String>) = mutateMetadata {
        it.copy(shareSelectionMode = true, selectedShareMessageIds = initialMessageIds, isShareExportOpen = false)
    }

    fun toggleShareMessage(messageId: String) = mutateMetadata { cur ->
        val next = cur.selectedShareMessageIds.toMutableSet()
        if (!next.add(messageId)) next.remove(messageId)
        cur.copy(selectedShareMessageIds = next)
    }

    fun selectAllShareMessages(messageIds: Set<String>) = mutateMetadata { it.copy(selectedShareMessageIds = messageIds) }

    fun isShareSelectionActive(branchKey: String): Boolean {
        val normalized = slots.normalizeBranchKey(branchKey)
        val active = _state.value
        if (active.activeBranchKey == normalized) return active.shareSelectionMode
        return synchronized(draftLock) { slots.isShareSelectionActive(normalized, _state.value) }
    }

    fun includeShareMessagesIfActive(branchKey: String, messageIds: Collection<String>) = synchronized(draftLock) {
        slots.includeShareMessagesIfActive(branchKey, messageIds, _state.value) { _state.value = it }
    }

    fun setShareExportOpen(open: Boolean) = mutateMetadata { cur ->
        cur.copy(isShareExportOpen = open, shareExportState = if (open) cur.shareExportState else ShareExportState())
    }

    fun setShareExportDarkTheme(darkTheme: Boolean?) = mutateMetadata { it.copy(shareExportDarkTheme = darkTheme) }

    fun shareExportStateFor(scope: ServerIdentityScope, branchKey: String): ShareExportState = synchronized(draftLock) {
        slots.shareExportStateFor(scope, branchKey, _state.value)
    }

    fun updateShareExportState(
        scope: ServerIdentityScope,
        branchKey: String,
        transform: (ShareExportState) -> ShareExportState,
    ) = synchronized(draftLock) {
        slots.updateShareExportState(scope, branchKey, _state.value, transform) { _state.value = it }
    }

    fun exitShareSelection() = mutateMetadata {
        it.copy(
            shareSelectionMode = false,
            selectedShareMessageIds = emptySet(),
            isShareExportOpen = false,
            shareExportDarkTheme = null,
            shareExportState = ShareExportState(),
        )
    }

    /** Stores per-branch scroll continuity outside `_state` so scroll frames never trigger recompositions. */
    fun updateScrollSnapshot(branchKey: String, snapshot: BranchScrollSnapshot) =
        slots.updateScrollSnapshot(branchKey, snapshot)

    fun scrollSnapshotFor(branchKey: String): BranchScrollSnapshot =
        slots.scrollSnapshotFor(branchKey)

    fun clearBranchContinuity(scope: ServerIdentityScope, branchKey: String) = synchronized(draftLock) {
        slots.clearBranchContinuity(scope, branchKey, _state.value) {
            _state.value = DraftUiState(activeBranchKey = NEW_CONVERSATION_DRAFT_KEY)
        }
    }

    fun setQuote(preview: String?) {
        val normalized = preview?.takeIf { p -> p.isNotBlank() }
        synchronized(draftLock) {
            val cur = _state.value
            if (cur.quotedMessagePreview == normalized) return
            val next = cur.copy(quotedMessagePreview = normalized, version = slots.nextActiveVersion(cur.activeBranchKey))
            _state.value = next
            slots.rememberActiveMetadata(next)
        }
    }

    fun adoptNewDraftToBranch(scope: ServerIdentityScope, newBranchId: String) {
        val targetId = newBranchId.trim()
        if (targetId.isEmpty()) return
        synchronized(draftLock) {
            val previousKey = _state.value.activeBranchKey
            if (previousKey == targetId) return
            val nextSubmitVer = slots.adoptActiveSlot(scope, previousKey, targetId)
            val next = _state.value.copy(activeBranchKey = targetId, version = nextSubmitVer)
            _state.value = next
            slots.rememberActiveMetadata(next)
        }
    }

    fun detachNewDraftSlot(scope: ServerIdentityScope, detachedBranchKey: String) = synchronized(draftLock) {
        _state.value = slots.detachNewDraftSlot(scope, detachedBranchKey, _state.value)
    }

    fun recoverDetachedNewDraft(scope: ServerIdentityScope, detachedBranchKey: String) = synchronized(draftLock) {
        slots.recoverDetachedNewDraft(scope, detachedBranchKey, _state.value) { _state.value = it }
    }

    fun recoverDetachedNewDraftIfNeeded(slotHandle: DraftSlotHandle) = synchronized(draftLock) {
        val detachedKey = slotHandle.currentBranchKey
        if (detachedKey.startsWith(INFLIGHT_NEW_DRAFT_KEY_PREFIX)) {
            slots.recoverDetachedNewDraft(slotHandle.scope, detachedKey, _state.value) { _state.value = it }
        }
    }

    fun settleSubmittedDraft(
        snapshot: DraftSubmissionSnapshot, slotHandle: DraftSlotHandle? = null,
        adoptedBranchId: String? = null, adoptIfChanged: Boolean = false,
    ): DraftSubmissionSettlement = synchronized(draftLock) {
        slots.clearSubmittedDraftSlot(snapshot, slotHandle, adoptedBranchId, adoptIfChanged, _state.value) { next, rememberMeta ->
            _state.value = next
            if (rememberMeta) slots.rememberActiveMetadata(next)
        }
    }

    fun clearSubmittedDraftIfUnchanged(
        snapshot: DraftSubmissionSnapshot, adoptedBranchId: String? = null, adoptIfChanged: Boolean = false,
    ): Boolean = settleSubmittedDraft(snapshot, null, adoptedBranchId, adoptIfChanged).cleared

    fun clearActiveDraft(scope: ServerIdentityScope) = synchronized(draftLock) {
        _state.value = slots.clearActiveDraft(scope, _state.value)
    }

    fun referencedAttachmentUris(scope: ServerIdentityScope): Set<String> = synchronized(draftLock) {
        val activeAtts = if (slots.activeScope == scope) _state.value.attachments else emptyList()
        slots.collectReferencedUris(listOf(scope), activeAtts, includePending = false)
    }

    fun allPersistedAttachmentUris(): Set<String> = synchronized(draftLock) {
        slots.collectReferencedUris(null, _state.value.attachments, includePending = true)
    }

    fun flush() = persistence.flushAll()

    fun resetForScope(scope: ServerIdentityScope?) {
        persistence.reset()
        scopeOwner.reset()
        synchronized(draftLock) {
            slots.resetForScope(scope)
            _state.value = DraftUiState()
        }
        if (scope != null) loadDraft(scope, NEW_CONVERSATION_DRAFT_KEY)
    }

    fun close() {
        persistence.reset()
        scopeOwner.close()
        slots.clearActiveScope()
    }

    private fun updateAttachmentInSlotLocked(
        scope: ServerIdentityScope, branchKey: String, attachmentId: String,
        transform: (DraftAttachment) -> DraftAttachment,
    ): Boolean = if (slots.isActiveSlot(scope, branchKey, _state.value)) {
        updateActiveAttachmentLocked(attachmentId, transform)
    } else {
        slots.updatePersistedAttachment(scope, branchKey, attachmentId, transform)
    }

    private fun updateActiveAttachmentLocked(attachmentId: String, transform: (DraftAttachment) -> DraftAttachment): Boolean {
        var changed = false
        val current = _state.value
        val updated = current.attachments.map { existing ->
            if (existing.id == attachmentId) { changed = true; transform(existing) } else existing
        }
        if (!changed) return false
        val next = current.copy(attachments = updated, version = slots.nextActiveVersion(current.activeBranchKey))
        _state.value = next
        slots.scheduleActivePersist(next)
        return true
    }

    private inline fun mutateActiveDraft(transform: (DraftUiState) -> DraftUiState) = synchronized(draftLock) {
        val cur = _state.value
        val next = transform(cur).copy(version = slots.nextActiveVersion(cur.activeBranchKey))
        _state.value = next
        slots.scheduleActivePersist(next)
    }

    private inline fun mutateMetadata(transform: (DraftUiState) -> DraftUiState) = synchronized(draftLock) {
        val next = transform(_state.value)
        _state.value = next
        slots.rememberActiveMetadata(next)
    }

    companion object {
        const val DEFAULT_PERSIST_DEBOUNCE_MS: Long = 250L
    }
}
