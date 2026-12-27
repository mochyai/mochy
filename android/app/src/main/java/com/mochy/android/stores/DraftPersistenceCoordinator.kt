package com.mochy.android.stores

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.transport.local.ComposerDraft
import com.mochy.android.transport.local.DraftPersistence
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay

/**
 * Coordinates per-slot debounced draft persistence so version verification, write, delete,
 * and branch adoption are strictly serialized per `(scope, branchKey)` slot.
 *
 * Guarantees that an already-scheduled or late-resuming delayed save can never resurrect a
 * draft after a newer delete or adoption has completed for that slot.
 */
internal class DraftPersistenceCoordinator(
    private val draftPersistence: DraftPersistence,
    private val scopeOwner: ScopedCoroutineOwner,
    private val clockMs: () -> Long,
    private val persistDebounceMs: Long,
) {
    internal data class DraftSlotKey(
        val scope: ServerIdentityScope,
        val branchKey: String,
    )

    private data class PendingDraftWrite(
        val version: Long,
        val text: String,
        val attachments: List<DraftAttachment>,
        val updatedAtEpochMs: Long,
    )

    private class SlotState(
        var latestVersion: Long = 0L,
        var deletedUpToVersion: Long = 0L,
        var pendingWrite: PendingDraftWrite? = null,
        var pendingJob: Job? = null,
    )

    private val coordLock = Any()
    private val slotStates = HashMap<DraftSlotKey, SlotState>()

    fun loadSlot(slot: DraftSlotKey): ComposerDraft? = synchronized(coordLock) {
        flushAllLocked()
        draftPersistence.loadDraft(slot.scope, slot.branchKey)
    }

    fun markVersion(slot: DraftSlotKey, version: Long) = synchronized(coordLock) {
        val state = slotStates.getOrPut(slot) { SlotState() }
        if (version > state.latestVersion) {
            state.latestVersion = version
        }
    }

    fun scheduleSave(
        slot: DraftSlotKey,
        version: Long,
        text: String,
        attachments: List<DraftAttachment>,
    ) {
        synchronized(coordLock) {
            val state = slotStates.getOrPut(slot) { SlotState() }
            if (version < state.latestVersion || version <= state.deletedUpToVersion) {
                return
            }
            state.pendingJob?.cancel()
            state.latestVersion = version
            state.pendingWrite = PendingDraftWrite(
                version = version,
                text = text,
                attachments = attachments,
                updatedAtEpochMs = clockMs(),
            )
            val job = scopeOwner.launchGuarded { isCurrent ->
                if (persistDebounceMs > 0L) delay(persistDebounceMs)
                if (!isCurrent()) return@launchGuarded
                commitSaveIfCurrent(slot, version)
            }
            state.pendingJob = job
        }
    }

    fun commitSaveIfCurrent(slot: DraftSlotKey, version: Long): Boolean = synchronized(coordLock) {
        val state = slotStates[slot] ?: return@synchronized false
        val pending = state.pendingWrite ?: return@synchronized false
        if (pending.version != version || version < state.latestVersion || version <= state.deletedUpToVersion) {
            return@synchronized false
        }
        state.pendingWrite = null
        state.pendingJob = null
        draftPersistence.saveDraft(
            scope = slot.scope,
            branchKey = slot.branchKey,
            text = pending.text,
            attachments = pending.attachments,
            updatedAtEpochMs = pending.updatedAtEpochMs,
        )
        true
    }

    fun deleteSlot(slot: DraftSlotKey, upToVersion: Long) = synchronized(coordLock) {
        val state = slotStates.getOrPut(slot) { SlotState() }
        state.pendingJob?.cancel()
        state.pendingJob = null
        state.pendingWrite = null
        if (upToVersion > state.deletedUpToVersion) {
            state.deletedUpToVersion = upToVersion
        }
        if (upToVersion > state.latestVersion) {
            state.latestVersion = upToVersion
        }
        draftPersistence.deleteDraft(slot.scope, slot.branchKey)
    }

    fun adoptSlot(
        fromSlot: DraftSlotKey,
        toSlot: DraftSlotKey,
        fromDeleteVersion: Long,
        toVersion: Long,
    ) = synchronized(coordLock) {
        flushSlotLocked(fromSlot)
        val fromState = slotStates.getOrPut(fromSlot) { SlotState() }
        fromState.pendingJob?.cancel()
        fromState.pendingJob = null
        fromState.pendingWrite = null
        if (fromDeleteVersion > fromState.deletedUpToVersion) {
            fromState.deletedUpToVersion = fromDeleteVersion
        }
        if (fromDeleteVersion > fromState.latestVersion) {
            fromState.latestVersion = fromDeleteVersion
        }
        val toState = slotStates.getOrPut(toSlot) { SlotState() }
        toState.pendingJob?.cancel()
        toState.pendingJob = null
        toState.pendingWrite = null
        if (toVersion > toState.latestVersion) {
            toState.latestVersion = toVersion
        }
        draftPersistence.adoptDraft(
            scope = fromSlot.scope,
            fromBranchKey = fromSlot.branchKey,
            toBranchId = toSlot.branchKey,
        )
    }

    fun updatePersistedAttachment(
        slot: DraftSlotKey,
        attachmentId: String,
        newVersion: Long,
        transform: (DraftAttachment) -> DraftAttachment,
    ): Boolean = synchronized(coordLock) {
        flushSlotLocked(slot)
        val state = slotStates.getOrPut(slot) { SlotState() }
        if (newVersion <= state.deletedUpToVersion) return@synchronized false
        val existing = draftPersistence.loadDraft(slot.scope, slot.branchKey) ?: return@synchronized false
        var changed = false
        val updatedAttachments = existing.attachments.map { att ->
            if (att.id == attachmentId) {
                changed = true
                transform(att)
            } else {
                att
            }
        }
        if (!changed) return@synchronized false
        state.pendingJob?.cancel()
        state.pendingJob = null
        state.pendingWrite = null
        if (newVersion > state.latestVersion) {
            state.latestVersion = newVersion
        }
        draftPersistence.saveDraft(
            scope = slot.scope,
            branchKey = slot.branchKey,
            text = existing.text,
            attachments = updatedAttachments,
            updatedAtEpochMs = clockMs(),
        )
        true
    }

    fun flushSlot(slot: DraftSlotKey) = synchronized(coordLock) {
        flushSlotLocked(slot)
    }

    fun flushAll() = synchronized(coordLock) {
        flushAllLocked()
    }

    fun referencedAttachmentUris(scope: ServerIdentityScope): Set<String> = synchronized(coordLock) {
        val uris = LinkedHashSet<String>()
        for (key in draftPersistence.listDraftKeys(scope)) {
            draftPersistence.loadDraft(scope, key)?.attachments?.forEach { att ->
                att.localUri?.takeIf { it.isNotBlank() }?.let { uris.add(it) }
            }
        }
        for ((slot, state) in slotStates) {
            if (slot.scope != scope) continue
            state.pendingWrite?.attachments?.forEach { att ->
                att.localUri?.takeIf { it.isNotBlank() }?.let { uris.add(it) }
            }
        }
        uris
    }

    fun pendingAttachmentUris(): Set<String> = synchronized(coordLock) {
        val uris = LinkedHashSet<String>()
        for (state in slotStates.values) {
            state.pendingWrite?.attachments?.forEach { att ->
                att.localUri?.takeIf { it.isNotBlank() }?.let { uris.add(it) }
            }
        }
        uris
    }

    fun reset() = synchronized(coordLock) {
        flushAllLocked()
        for (state in slotStates.values) {
            state.pendingJob?.cancel()
            state.pendingJob = null
            state.pendingWrite = null
        }
        slotStates.clear()
    }

    private fun flushAllLocked() {
        for (slot in slotStates.keys.toList()) {
            flushSlotLocked(slot)
        }
    }

    private fun flushSlotLocked(slot: DraftSlotKey) {
        val state = slotStates[slot] ?: return
        val job = state.pendingJob
        state.pendingJob = null
        job?.cancel()
        val pending = state.pendingWrite ?: return
        state.pendingWrite = null
        if (pending.version >= state.latestVersion && pending.version > state.deletedUpToVersion) {
            draftPersistence.saveDraft(
                scope = slot.scope,
                branchKey = slot.branchKey,
                text = pending.text,
                attachments = pending.attachments,
                updatedAtEpochMs = pending.updatedAtEpochMs,
            )
        }
    }
}
