package com.mochy.android.stores.chat

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.chat.QueuedTurn
import com.mochy.android.domain.chat.QueuedTurnSyncState
import com.mochy.android.stores.QueuedFileCachePersistence

/**
 * Tracks recalled inbox item/submission tombstones (preventing stale refreshes from resurrecting
 * withdrawn turns), filters settled non-queued inbox items out of display state, and persists
 * locally enqueued non-image file attachments across cold starts and ambiguous transport failures
 * until authoritative inbox reconciliation prunes delivered, withdrawn, or missing entries.
 */
internal class ChatInboxReconciler(
    private val persistence: QueuedFileCachePersistence? = null,
) {
    private data class CachedEntry(
        val idemKey: String,
        val branchId: String?,
        val itemId: String?,
        val files: List<DraftAttachment>,
        val mutationSeq: Long,
        val restoredFromDisk: Boolean = false,
        val uncertain: Boolean = false,
    )

    private val lock = Any()
    private val recalledItemIds = HashSet<String>()
    private val recalledSubmissionKeys = HashSet<String>()
    private val entriesByIdemKey = LinkedHashMap<String, CachedEntry>()
    private val idemKeyByItemId = HashMap<String, String>()
    private var activeScope: ServerIdentityScope? = null
    private var cacheMutationSeq: Long = 0L

    fun currentMutationSeq(): Long = synchronized(lock) { cacheMutationSeq }

    fun activateScope(scope: ServerIdentityScope?) = synchronized(lock) {
        recalledItemIds.clear()
        recalledSubmissionKeys.clear()
        entriesByIdemKey.clear()
        idemKeyByItemId.clear()
        activeScope = scope
        if (scope != null) restorePersistedEntriesLocked(scope)
    }

    fun isRecalled(itemId: String): Boolean = synchronized(lock) { itemId in recalledItemIds }

    fun isTurnRecalled(itemId: String?, submissionKey: String?): Boolean = synchronized(lock) {
        isTurnRecalledLocked(itemId, submissionKey)
    }

    fun markRecalled(itemId: String, submissionKey: String? = null): Boolean = synchronized(lock) {
        val added = recalledItemIds.add(itemId)
        val trimmedSub = submissionKey?.trim()?.takeIf { it.isNotEmpty() }
        if (trimmedSub != null) recalledSubmissionKeys.add(trimmedSub)
        clearFilesLocked(trimmedSub.orEmpty(), itemId)
        added
    }

    fun cacheFiles(
        idempotencyKey: String,
        itemId: String?,
        fileAttachments: List<DraftAttachment>,
        branchId: String? = null,
    ) = synchronized(lock) {
        val nonImages = fileAttachments.filterNot { it.isImage }
        if (nonImages.isEmpty()) return@synchronized
        val trimmedIdem = idempotencyKey.trim()
        val trimmedItem = itemId?.trim()?.takeIf { it.isNotEmpty() }
        val trimmedBranch = branchId?.trim()?.takeIf { it.isNotEmpty() }
        if (isTurnRecalledLocked(trimmedItem, trimmedIdem)) return@synchronized
        val primaryKey = trimmedIdem.ifEmpty { trimmedItem ?: return@synchronized }
        val existing = entriesByIdemKey[primaryKey]
            ?: trimmedItem?.let { idemKeyByItemId[it] }?.let { entriesByIdemKey[it] }
        val mergedBranch = trimmedBranch ?: existing?.branchId
        val mergedItem = trimmedItem ?: existing?.itemId
        val entry = CachedEntry(
            idemKey = primaryKey,
            branchId = mergedBranch,
            itemId = mergedItem,
            files = nonImages,
            mutationSeq = ++cacheMutationSeq,
            restoredFromDisk = false,
            uncertain = false,
        )
        entriesByIdemKey[primaryKey] = entry
        mergedItem?.let { idemKeyByItemId[it] = primaryKey }
        activeScope?.let { scope ->
            persistence?.save(scope, primaryKey, mergedBranch, mergedItem, nonImages)
        }
    }

    /**
     * Marks a persisted file cache entry as settled with an ambiguous transport error so it is
     * retained on disk and in memory until the next authoritative inbox fetch confirms or prunes it.
     */
    fun markUncertain(idempotencyKey: String) = synchronized(lock) {
        val trimmed = idempotencyKey.trim()
        if (trimmed.isEmpty()) return@synchronized
        val existing = entriesByIdemKey[trimmed] ?: return@synchronized
        val nextSeq = ++cacheMutationSeq
        entriesByIdemKey[trimmed] = existing.copy(uncertain = true, mutationSeq = nextSeq)
    }

    fun clearFiles(idempotencyKey: String, itemId: String? = null) = synchronized(lock) {
        clearFilesLocked(idempotencyKey, itemId)
    }

    fun cachedFiles(itemId: String?, submissionKey: String?): List<DraftAttachment> = synchronized(lock) {
        cachedFilesLocked(itemId, submissionKey)
    }

    fun reconcileTurn(turn: QueuedTurn): QueuedTurn? = synchronized(lock) {
        reconcileTurnLocked(turn)
    }

    fun reconcile(turns: List<QueuedTurn>): List<QueuedTurn> = synchronized(lock) {
        turns.mapNotNull(::reconcileTurnLocked)
    }

    fun pruneDeliveredOrMissing(
        branchId: String,
        serverTurns: List<QueuedTurn>,
        fetchStartCacheSeq: Long = Long.MAX_VALUE,
    ) = synchronized(lock) {
        val normalizedBranch = branchId.trim()
        if (normalizedBranch.isEmpty()) return@synchronized
        val activeQueuedTurns = ArrayList<QueuedTurn>(serverTurns.size)
        for (turn in serverTurns) {
            if (turn.syncState != QueuedTurnSyncState.QUEUED) {
                clearFilesLocked(turn.submissionKey, turn.id)
            } else if (!isTurnRecalledLocked(turn.id, turn.submissionKey)) {
                activeQueuedTurns += turn
            }
        }
        val activeItemIds = activeQueuedTurns.mapTo(HashSet()) { it.id }
        val activeSubKeys = activeQueuedTurns.mapNotNullTo(HashSet()) { it.submissionKey.trim().takeIf { k -> k.isNotEmpty() } }
        for (turn in activeQueuedTurns) {
            val subKey = turn.submissionKey.trim().takeIf { it.isNotEmpty() } ?: continue
            val existing = entriesByIdemKey[subKey] ?: continue
            if (existing.itemId != turn.id || existing.branchId == null || existing.uncertain || existing.restoredFromDisk) {
                val updated = existing.copy(
                    branchId = existing.branchId ?: normalizedBranch,
                    itemId = turn.id,
                    restoredFromDisk = false,
                    uncertain = false,
                )
                entriesByIdemKey[subKey] = updated
                idemKeyByItemId[turn.id] = subKey
                activeScope?.let { scope ->
                    persistence?.save(scope, subKey, updated.branchId, updated.itemId, updated.files)
                }
            }
        }
        val toRemove = entriesByIdemKey.values.filter { entry ->
            entry.branchId == normalizedBranch &&
                entry.mutationSeq <= fetchStartCacheSeq &&
                (entry.itemId != null || entry.restoredFromDisk || entry.uncertain) &&
                (entry.itemId == null || entry.itemId !in activeItemIds) &&
                entry.idemKey !in activeSubKeys
        }
        for (stale in toRemove) {
            entriesByIdemKey.remove(stale.idemKey)
            stale.itemId?.let { idemKeyByItemId.remove(it, stale.idemKey) }
            activeScope?.let { scope -> persistence?.delete(scope, stale.idemKey) }
        }
    }

    private fun restorePersistedEntriesLocked(scope: ServerIdentityScope) {
        val loaded = persistence?.loadScope(scope).orEmpty()
        for (item in loaded) {
            if (entriesByIdemKey.containsKey(item.idemKey)) continue
            if (isTurnRecalledLocked(item.itemId, item.idemKey)) continue
            entriesByIdemKey[item.idemKey] = CachedEntry(
                idemKey = item.idemKey,
                branchId = item.branchId,
                itemId = item.itemId,
                files = item.files,
                mutationSeq = ++cacheMutationSeq,
                restoredFromDisk = true,
            )
            item.itemId?.let { idemKeyByItemId[it] = item.idemKey }
        }
    }

    private fun isTurnRecalledLocked(itemId: String?, submissionKey: String?): Boolean {
        val trimmedItem = itemId?.trim()?.takeIf { it.isNotEmpty() }
        val trimmedSub = submissionKey?.trim()?.takeIf { it.isNotEmpty() }
        return (trimmedItem != null && trimmedItem in recalledItemIds) ||
            (trimmedSub != null && trimmedSub in recalledSubmissionKeys)
    }

    private fun cachedFilesLocked(itemId: String?, submissionKey: String?): List<DraftAttachment> {
        val trimmedItem = itemId?.trim()?.takeIf { it.isNotEmpty() }
        val trimmedSub = submissionKey?.trim()?.takeIf { it.isNotEmpty() }
        val byItem = trimmedItem?.let { id ->
            val mappedKey = idemKeyByItemId[id] ?: id
            entriesByIdemKey[mappedKey]?.files
        }
        if (!byItem.isNullOrEmpty()) return byItem
        return trimmedSub?.let { entriesByIdemKey[it]?.files } ?: emptyList()
    }

    private fun reconcileTurnLocked(turn: QueuedTurn): QueuedTurn? {
        if (turn.syncState != QueuedTurnSyncState.QUEUED) return null
        if (isTurnRecalledLocked(turn.id, turn.submissionKey)) return null
        val cached = cachedFilesLocked(turn.id, turn.submissionKey)
        if (cached.isEmpty()) return turn
        val existingKeys = turn.attachments.mapNotNullTo(HashSet()) { it.storageKey ?: it.remoteRef ?: it.id }
        val extra = cached.filterNot { (it.storageKey ?: it.remoteRef ?: it.id) in existingKeys }
        return if (extra.isEmpty()) turn else turn.copy(attachments = turn.attachments + extra)
    }

    private fun clearFilesLocked(idempotencyKey: String, itemId: String?) {
        val keysToDelete = LinkedHashSet<String>()
        val trimmedIdem = idempotencyKey.trim()
        val trimmedItem = itemId?.trim()?.takeIf { it.isNotEmpty() }
        if (trimmedIdem.isNotEmpty()) keysToDelete += trimmedIdem
        if (trimmedItem != null) {
            idemKeyByItemId.remove(trimmedItem)?.let { keysToDelete += it }
            keysToDelete += trimmedItem
        }
        for (key in keysToDelete) {
            val removed = entriesByIdemKey.remove(key)
            removed?.itemId?.let { idemKeyByItemId.remove(it, key) }
            activeScope?.let { scope -> persistence?.delete(scope, key) }
        }
    }
}
