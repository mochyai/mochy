package com.mochy.android.stores

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.chat.NEW_CONVERSATION_DRAFT_KEY
import com.mochy.android.stores.DraftPersistenceCoordinator.DraftSlotKey
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicLong

/**
 * Encapsulates per-slot mutable draft state (submit/persist version counters, continuity
 * metadata cache, non-Flow scroll snapshots, and slot handles).
 * All methods expect the caller to hold the draft lock except [updateScrollSnapshot]
 * and [scrollSnapshotFor] which use concurrent maps directly.
 */
internal class DraftSlotCoordinator(
    private val persistence: DraftPersistenceCoordinator,
) {
    private val versionCounter = AtomicLong(0L)
    private val persistVersionCounter = AtomicLong(0L)
    private val slotInstanceCounter = AtomicLong(0L)
    private val slotVersions = ConcurrentHashMap<DraftSlotKey, Long>()
    private val slotPersistVersions = ConcurrentHashMap<DraftSlotKey, Long>()
    private val slotInstanceIds = ConcurrentHashMap<DraftSlotKey, Long>()
    private val metadataCache = ConcurrentHashMap<DraftSlotKey, DraftSlotMetadata>()
    private val scrollSnapshots = ConcurrentHashMap<DraftSlotKey, BranchScrollSnapshot>()
    private val slotHandles = HashMap<DraftSlotKey, LinkedHashSet<DraftSlotHandle>>()
    private val knownScopes = LinkedHashSet<ServerIdentityScope>()

    @Volatile
    var activeScope: ServerIdentityScope? = null
        private set

    fun normalizeBranchKey(raw: String): String = raw.trim().ifEmpty { NEW_CONVERSATION_DRAFT_KEY }

    fun loadSlot(scope: ServerIdentityScope, branchKey: String, currentState: DraftUiState, advanceVersion: Boolean = false): DraftUiState {
        activeScope = scope; knownScopes.add(scope)
        val normalizedKey = normalizeBranchKey(branchKey)
        val slot = DraftSlotKey(scope, normalizedKey)
        val persisted = persistence.loadSlot(slot)
        val meta = metadataCache[slot] ?: DraftSlotMetadata()
        val slotVer = if (advanceVersion) versionCounter.incrementAndGet().also { slotVersions[slot] = it }
        else slotVersions.getOrPut(slot) { versionCounter.incrementAndGet() }
        val persistVer = slotPersistVersions.getOrPut(slot) { persistVersionCounter.incrementAndGet() }
        persistence.markVersion(slot, persistVer)
        return currentState.applyingSlot(normalizedKey, slotVer, persisted?.text.orEmpty(), persisted?.attachments.orEmpty(), meta)
    }

    fun nextActiveVersion(activeBranchKey: String): Long {
        val next = versionCounter.incrementAndGet()
        activeScope?.let { scope -> slotVersions[DraftSlotKey(scope, activeBranchKey)] = next }
        return next
    }

    fun scheduleActivePersist(snapshot: DraftUiState) {
        val scope = activeScope ?: return
        val slot = DraftSlotKey(scope, snapshot.activeBranchKey)
        val persistVer = persistVersionCounter.incrementAndGet()
        slotPersistVersions[slot] = persistVer
        persistence.scheduleSave(slot, persistVer, snapshot.text, snapshot.attachments)
    }

    fun rememberActiveMetadata(snapshot: DraftUiState) {
        val scope = activeScope ?: return
        metadataCache[DraftSlotKey(scope, snapshot.activeBranchKey)] = snapshot.toSlotMetadata()
    }

    fun slotHandle(scope: ServerIdentityScope, branchKey: String): DraftSlotHandle {
        val key = normalizeBranchKey(branchKey)
        val handles = slotHandles.getOrPut(DraftSlotKey(scope, key)) { LinkedHashSet() }
        return handles.firstOrNull() ?: DraftSlotHandle(scope, key).also { handles.add(it) }
    }

    fun mergedRecalledImageCount(
        scope: ServerIdentityScope, branchKey: String, recalledAttachments: List<DraftAttachment>, currentState: DraftUiState,
    ): Int {
        val key = normalizeBranchKey(branchKey)
        val existing = if (isActiveSlot(scope, key, currentState)) currentState.attachments
        else persistence.loadSlot(DraftSlotKey(scope, key))?.attachments.orEmpty()
        return mergeQueuedRecallContent("", existing, "", recalledAttachments).second.count { it.isImage }
    }

    fun slotInstanceId(scope: ServerIdentityScope, branchKey: String): Long =
        slotInstanceIds.getOrPut(DraftSlotKey(scope, normalizeBranchKey(branchKey))) { slotInstanceCounter.incrementAndGet() }

    fun isActiveSlot(scope: ServerIdentityScope, branchKey: String, currentState: DraftUiState): Boolean =
        activeScope == scope && currentState.activeBranchKey == normalizeBranchKey(branchKey)

    fun isShareSelectionActive(branchKey: String, currentState: DraftUiState): Boolean {
        val key = normalizeBranchKey(branchKey)
        if (currentState.activeBranchKey == key) return currentState.shareSelectionMode
        val scope = activeScope ?: return false
        return metadataCache[DraftSlotKey(scope, key)]?.shareSelectionMode == true
    }

    fun restoreQueuedInputInPersistedSlot(
        scope: ServerIdentityScope, branchKey: String, text: String,
        attachments: List<DraftAttachment>, skipTextIfTrimmedEquals: String? = null,
    ) {
        val slot = DraftSlotKey(scope, normalizeBranchKey(branchKey))
        val existing = persistence.loadSlot(slot)
        val existingText = existing?.text.orEmpty(); val existingAttachments = existing?.attachments.orEmpty()
        val meta = metadataCache[slot]
        val (mergedText, mergedAttachments) = mergeQueuedRecallContent(
            existingText, existingAttachments, text, attachments,
            meta?.quotedMessagePreview, meta?.quotedSpaceRefs.orEmpty(), skipTextIfTrimmedEquals,
        )
        if (mergedText == existingText && mergedAttachments == existingAttachments) return
        val nextPersistVer = persistVersionCounter.incrementAndGet()
        slotPersistVersions[slot] = nextPersistVer; slotVersions[slot] = versionCounter.incrementAndGet()
        persistence.scheduleSave(slot, nextPersistVer, mergedText, mergedAttachments)
        persistence.flushSlot(slot)
    }

    fun updatePersistedAttachment(
        scope: ServerIdentityScope, branchKey: String, attachmentId: String,
        transform: (DraftAttachment) -> DraftAttachment,
    ): Boolean {
        val slot = DraftSlotKey(scope, normalizeBranchKey(branchKey))
        val nextPersistVer = persistVersionCounter.incrementAndGet()
        val updated = persistence.updatePersistedAttachment(slot, attachmentId, nextPersistVer, transform)
        if (updated) { slotPersistVersions[slot] = nextPersistVer; slotVersions[slot] = versionCounter.incrementAndGet() }
        return updated
    }

    private inline fun mutateSlotMetadata(
        scope: ServerIdentityScope?, branchKey: String, currentState: DraftUiState,
        onActiveUpdated: (DraftUiState) -> Unit, createIfMissing: Boolean = false,
        transform: (DraftSlotMetadata) -> DraftSlotMetadata?,
    ): Boolean {
        val key = normalizeBranchKey(branchKey)
        if ((scope == null || activeScope == scope) && currentState.activeBranchKey == key) {
            val nextMeta = transform(currentState.toSlotMetadata()) ?: return false
            val updated = currentState.applyingSlot(key, currentState.version, currentState.text, currentState.attachments, nextMeta)
            onActiveUpdated(updated); rememberActiveMetadata(updated); return true
        }
        val effectiveScope = scope ?: activeScope ?: return false
        val slot = DraftSlotKey(effectiveScope, key)
        val existing = metadataCache[slot] ?: if (createIfMissing) DraftSlotMetadata() else return false
        val nextMeta = transform(existing) ?: return false
        metadataCache[slot] = nextMeta; return true
    }

    fun clearPendingForkIfMatching(
        scope: ServerIdentityScope, branchKey: String, currentState: DraftUiState,
        draftInstanceId: String, expectedRevision: Long, onActiveUpdated: (DraftUiState) -> Unit,
    ): Boolean = mutateSlotMetadata(scope, branchKey, currentState, onActiveUpdated) { meta ->
        val pf = meta.pendingFork ?: return@mutateSlotMetadata null
        if (pf.draftInstanceId != draftInstanceId || pf.revision != expectedRevision) null else meta.copy(pendingFork = null)
    }

    fun updatePendingSaveAgentById(
        scope: ServerIdentityScope, branchKey: String, currentState: DraftUiState,
        draftInstanceId: String, transform: (PendingSaveAgentDraft) -> PendingSaveAgentDraft?,
        onActiveUpdated: (DraftUiState) -> Unit,
    ): Boolean = mutateSlotMetadata(scope, branchKey, currentState, onActiveUpdated) { meta ->
        val cur = meta.pendingSaveAgentDraft?.takeIf { it.draftInstanceId == draftInstanceId } ?: return@mutateSlotMetadata null
        meta.copy(pendingSaveAgentDraft = transform(cur))
    }

    fun updateShareExportState(
        scope: ServerIdentityScope, branchKey: String, currentState: DraftUiState,
        transform: (ShareExportState) -> ShareExportState, onActiveUpdated: (DraftUiState) -> Unit,
    ) {
        mutateSlotMetadata(scope, branchKey, currentState, onActiveUpdated, createIfMissing = true) { meta ->
            meta.copy(shareExportState = transform(meta.shareExportState))
        }
    }

    fun shareExportStateFor(scope: ServerIdentityScope, branchKey: String, currentState: DraftUiState): ShareExportState {
        val key = normalizeBranchKey(branchKey)
        if (activeScope == scope && currentState.activeBranchKey == key) return currentState.shareExportState
        return metadataCache[DraftSlotKey(scope, key)]?.shareExportState ?: ShareExportState()
    }

    fun includeShareMessagesIfActive(
        branchKey: String, messageIds: Collection<String>, currentState: DraftUiState, onActiveUpdated: (DraftUiState) -> Unit,
    ) {
        if (messageIds.isEmpty()) return
        mutateSlotMetadata(null, branchKey, currentState, onActiveUpdated) { meta ->
            if (!meta.shareSelectionMode) return@mutateSlotMetadata null
            val nextIds = meta.selectedShareMessageIds + messageIds
            if (nextIds.size == meta.selectedShareMessageIds.size) null else meta.copy(selectedShareMessageIds = nextIds)
        }
    }

    fun updateScrollSnapshot(branchKey: String, snapshot: BranchScrollSnapshot) {
        activeScope?.let { scrollSnapshots[DraftSlotKey(it, normalizeBranchKey(branchKey))] = snapshot }
    }

    fun scrollSnapshotFor(branchKey: String): BranchScrollSnapshot =
        activeScope?.let { scrollSnapshots[DraftSlotKey(it, normalizeBranchKey(branchKey))] } ?: BranchScrollSnapshot()

    fun clearBranchContinuity(
        scope: ServerIdentityScope, branchKey: String, currentState: DraftUiState, onActiveReset: () -> Unit,
    ) {
        val key = normalizeBranchKey(branchKey)
        val slot = DraftSlotKey(scope, key)
        deleteSlotEntries(slot, slot, keepHandle = false)
        if (activeScope == scope && currentState.activeBranchKey == key) onActiveReset()
    }

    fun adoptActiveSlot(scope: ServerIdentityScope, previousKey: String, targetKey: String): Long {
        activeScope = scope; knownScopes.add(scope)
        return adoptSlot(DraftSlotKey(scope, previousKey), DraftSlotKey(scope, targetKey))
    }

    /**
     * Moves the in-flight [NEW_CONVERSATION_DRAFT_KEY] slot under [detachedKey] while keeping its
     * submitted version intact, and initializes a clean empty [NEW_CONVERSATION_DRAFT_KEY] slot.
     */
    fun detachNewDraftSlot(scope: ServerIdentityScope, detachedKey: String, currentState: DraftUiState): DraftUiState {
        activeScope = scope; knownScopes.add(scope)
        val fromSlot = DraftSlotKey(scope, NEW_CONVERSATION_DRAFT_KEY)
        moveSlot(fromSlot, DraftSlotKey(scope, detachedKey), slotVersions[fromSlot] ?: currentState.version)
        slotInstanceIds[fromSlot] = slotInstanceCounter.incrementAndGet()
        val freshSubmitVer = commitSlotContent(fromSlot, "", emptyList(), flush = false)
        return DraftUiState(activeBranchKey = NEW_CONVERSATION_DRAFT_KEY, version = freshSubmitVer)
    }

    /**
     * Recovers a failed detached first-turn draft back into [NEW_CONVERSATION_DRAFT_KEY] while
     * preserving any newer edits already typed into [NEW_CONVERSATION_DRAFT_KEY].
     */
    fun recoverDetachedNewDraft(
        scope: ServerIdentityScope, detachedKey: String, currentState: DraftUiState,
        onActiveUpdated: (DraftUiState) -> Unit,
    ) {
        val detachedSlot = DraftSlotKey(scope, detachedKey)
        val newSlot = DraftSlotKey(scope, NEW_CONVERSATION_DRAFT_KEY)
        val detached = persistence.loadSlot(detachedSlot)
        val detachedMeta = deleteSlotEntries(detachedSlot, newSlot, keepHandle = true)
        val text = detached?.text.orEmpty(); val atts = detached?.attachments.orEmpty()
        val quotes = detachedMeta?.quotedSpaceRefs.orEmpty(); val preview = detachedMeta?.quotedMessagePreview
        if (text.isBlank() && atts.isEmpty() && quotes.isEmpty() && preview.isNullOrBlank()) return
        if (isActiveSlot(scope, NEW_CONVERSATION_DRAFT_KEY, currentState)) {
            val next = currentState.applyingQueuedRecall(text, atts).copy(
                quotedSpaceRefs = (quotes + currentState.quotedSpaceRefs).distinct(),
                quotedMessagePreview = currentState.quotedMessagePreview ?: preview,
                version = nextActiveVersion(NEW_CONVERSATION_DRAFT_KEY),
            )
            onActiveUpdated(next); scheduleActivePersist(next); rememberActiveMetadata(next)
            return
        }
        if (text.isNotBlank() || atts.isNotEmpty()) restoreQueuedInputInPersistedSlot(scope, NEW_CONVERSATION_DRAFT_KEY, text, atts)
        if (quotes.isNotEmpty() || !preview.isNullOrBlank()) {
            val curMeta = metadataCache[newSlot] ?: DraftSlotMetadata()
            metadataCache[newSlot] = curMeta.copy(
                quotedSpaceRefs = (quotes + curMeta.quotedSpaceRefs).distinct(),
                quotedMessagePreview = curMeta.quotedMessagePreview ?: preview,
            )
        }
    }

    fun matchesUnchangedSubmission(snapshot: DraftSubmissionSnapshot, activeState: DraftUiState): Boolean {
        val slot = DraftSlotKey(snapshot.scope, snapshot.branchKey)
        val isActive = activeScope == snapshot.scope && activeState.activeBranchKey == snapshot.branchKey
        return if (isActive) activeState.matchesSubmission(snapshot) else slotVersions[slot] == snapshot.version
    }

    fun clearSubmittedDraftSlot(
        snapshot: DraftSubmissionSnapshot, slotHandle: DraftSlotHandle?, adoptedBranchId: String?, adoptIfChanged: Boolean,
        activeState: DraftUiState, updateActive: (DraftUiState, rememberMeta: Boolean) -> Unit,
    ): DraftSubmissionSettlement {
        val resolvedKey = slotHandle?.takeIf { snapshot.branchKey == NEW_CONVERSATION_DRAFT_KEY && it.scope == snapshot.scope }
            ?.currentBranchKey ?: snapshot.branchKey
        val wasDetached = snapshot.branchKey == NEW_CONVERSATION_DRAFT_KEY && resolvedKey.startsWith(INFLIGHT_NEW_DRAFT_KEY_PREFIX)
        val effective = if (resolvedKey != snapshot.branchKey) snapshot.copy(branchKey = resolvedKey) else snapshot
        val slot = DraftSlotKey(effective.scope, effective.branchKey)
        val nextKey = adoptedBranchId?.trim()?.takeIf { it.isNotEmpty() } ?: effective.branchKey
        val nextSlot = DraftSlotKey(effective.scope, nextKey)
        val isActive = activeScope == effective.scope && activeState.activeBranchKey == effective.branchKey
        val canAdopt = adoptIfChanged && nextKey != effective.branchKey &&
            (effective.slotInstanceId == 0L || slotInstanceIds[slot] == null || slotInstanceIds[slot] == effective.slotInstanceId)
        if (!isActive) {
            if (slotVersions[slot] == effective.version) {
                val meta = deleteSlotEntries(slot, nextSlot, keepHandle = nextKey != effective.branchKey)
                if (!nextKey.startsWith(INFLIGHT_NEW_DRAFT_KEY_PREFIX)) meta?.let { metadataCache[nextSlot] = it.withoutQuotes() }
            } else if (canAdopt) {
                val existing = persistence.loadSlot(slot)
                val submittedIds = effective.attachmentIds.toSet()
                val remText = existing?.text.orEmpty().let { if (it == effective.text) "" else it }
                val remAtts = existing?.attachments.orEmpty().filterNot { it.id in submittedIds }
                val meta = deleteSlotEntries(slot, nextSlot, keepHandle = true)
                commitSlotContent(nextSlot, remText, remAtts, flush = true)
                meta?.let { metadataCache[nextSlot] = it.strippingSubmittedQuotes(effective) }
            }
            return DraftSubmissionSettlement(cleared = false, wasDetached = wasDetached, adoptedActiveSlot = false)
        }
        if (!activeState.matchesSubmission(effective)) {
            if (!canAdopt) return DraftSubmissionSettlement(cleared = false, wasDetached = wasDetached, adoptedActiveSlot = false)
            deleteSlotEntries(slot, nextSlot, keepHandle = true)
            val nextSubmitVer = versionCounter.incrementAndGet()
            val updated = activeState.strippingSubmittedDelta(effective, nextKey, nextSubmitVer)
            commitSlotContent(nextSlot, updated.text, updated.attachments, flush = false, submitVer = nextSubmitVer)
            updateActive(updated, true)
            return DraftSubmissionSettlement(cleared = false, wasDetached = wasDetached, adoptedActiveSlot = true)
        }
        val meta = deleteSlotEntries(slot, nextSlot, keepHandle = nextKey != effective.branchKey)
        val nextSubmitVer = commitSlotContent(nextSlot, "", emptyList(), flush = false)
        meta?.let { metadataCache[nextSlot] = it.withoutQuotes() }
        updateActive(
            activeState.copy(activeBranchKey = nextKey, version = nextSubmitVer, text = "", attachments = emptyList(), quotedMessagePreview = null, quotedSpaceRefs = emptyList()),
            false,
        )
        return DraftSubmissionSettlement(cleared = true, wasDetached = wasDetached, adoptedActiveSlot = nextKey != effective.branchKey)
    }

    private fun deleteSlotEntries(slot: DraftSlotKey, nextSlot: DraftSlotKey, keepHandle: Boolean): DraftSlotMetadata? {
        val deleteVer = maxOf(slotPersistVersions[slot] ?: 0L, persistVersionCounter.incrementAndGet())
        persistence.deleteSlot(slot, upToVersion = deleteVer)
        val meta = metadataCache.remove(slot)
        slotVersions.remove(slot); slotPersistVersions.remove(slot); slotInstanceIds.remove(slot)
        if (keepHandle && slot != nextSlot) {
            migrateSlotHandle(slot, nextSlot)
            scrollSnapshots.remove(slot)?.let { scrollSnapshots.putIfAbsent(nextSlot, it) }
        } else {
            scrollSnapshots.remove(slot); slotHandles.remove(slot)
        }
        return meta
    }

    private fun commitSlotContent(
        slot: DraftSlotKey, text: String, attachments: List<DraftAttachment>,
        flush: Boolean, submitVer: Long = versionCounter.incrementAndGet(),
    ): Long {
        val persistVer = persistVersionCounter.incrementAndGet()
        slotVersions[slot] = submitVer; slotPersistVersions[slot] = persistVer
        if (text.isNotEmpty() || attachments.isNotEmpty()) {
            persistence.scheduleSave(slot, persistVer, text, attachments)
            if (flush) persistence.flushSlot(slot)
        } else persistence.markVersion(slot, persistVer)
        return submitVer
    }

    fun clearActiveDraft(scope: ServerIdentityScope, currentState: DraftUiState): DraftUiState {
        activeScope = scope; knownScopes.add(scope)
        val slot = DraftSlotKey(scope, currentState.activeBranchKey)
        val nextSubmitVer = versionCounter.incrementAndGet()
        val nextPersistVer = maxOf(slotPersistVersions[slot] ?: 0L, persistVersionCounter.incrementAndGet())
        persistence.deleteSlot(slot, upToVersion = nextPersistVer)
        metadataCache.remove(slot); slotHandles.remove(slot)
        slotVersions[slot] = nextSubmitVer; slotPersistVersions[slot] = nextPersistVer
        slotInstanceIds[slot] = slotInstanceCounter.incrementAndGet()
        return currentState.clearingPendingFork().copy(
            version = nextSubmitVer, text = "", attachments = emptyList(),
            quotedMessagePreview = null, quotedSpaceRefs = emptyList(),
        )
    }

    fun collectReferencedUris(
        scopes: Iterable<ServerIdentityScope>?, activeAttachments: List<DraftAttachment>, includePending: Boolean,
    ): Set<String> {
        val targetScopes = scopes ?: LinkedHashSet<ServerIdentityScope>(knownScopes).also { s -> activeScope?.let(s::add) }
        val uris = LinkedHashSet<String>()
        for (scope in targetScopes) uris.addAll(persistence.referencedAttachmentUris(scope))
        if (includePending) uris.addAll(persistence.pendingAttachmentUris())
        activeAttachments.forEach { att -> att.localUri?.takeIf { it.isNotBlank() }?.let { uris.add(it) } }
        return uris
    }

    fun resetForScope(scope: ServerIdentityScope?) {
        activeScope = scope
        if (scope == null) {
            metadataCache.clear(); scrollSnapshots.clear(); slotVersions.clear()
            slotPersistVersions.clear(); slotInstanceIds.clear(); slotHandles.clear(); knownScopes.clear()
        } else {
            metadataCache.keys.removeAll { it.scope != scope }
            scrollSnapshots.keys.removeAll { it.scope != scope }
            slotInstanceIds.keys.removeAll { it.scope != scope }
            knownScopes.add(scope)
        }
    }

    fun clearActiveScope() { activeScope = null }

    private fun migrateSlotHandle(fromSlot: DraftSlotKey, toSlot: DraftSlotKey) {
        val moved = slotHandles.remove(fromSlot) ?: return
        val dest = slotHandles.getOrPut(toSlot) { LinkedHashSet() }
        for (handle in moved) {
            handle.currentBranchKey = toSlot.branchKey
            dest.add(handle)
        }
    }

    private fun adoptSlot(fromSlot: DraftSlotKey, toSlot: DraftSlotKey): Long =
        versionCounter.incrementAndGet().also { moveSlot(fromSlot, toSlot, it) }

    private fun moveSlot(fromSlot: DraftSlotKey, toSlot: DraftSlotKey, targetSubmitVersion: Long) {
        val fromPersistVer = maxOf(slotPersistVersions[fromSlot] ?: 0L, persistVersionCounter.incrementAndGet())
        val nextPersistVer = persistVersionCounter.incrementAndGet()
        persistence.adoptSlot(fromSlot, toSlot, fromDeleteVersion = fromPersistVer, toVersion = nextPersistVer)
        metadataCache.remove(fromSlot)?.let { metadataCache[toSlot] = it }
        scrollSnapshots.remove(fromSlot)?.let { scrollSnapshots[toSlot] = it }
        slotVersions.remove(fromSlot); slotVersions[toSlot] = targetSubmitVersion
        slotPersistVersions.remove(fromSlot); slotPersistVersions[toSlot] = nextPersistVer
        slotInstanceIds.remove(fromSlot)?.let { slotInstanceIds[toSlot] = it }
        migrateSlotHandle(fromSlot, toSlot)
    }
}
