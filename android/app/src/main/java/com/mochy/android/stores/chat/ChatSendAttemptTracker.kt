package com.mochy.android.stores.chat

import com.mochy.android.domain.chat.NEW_CONVERSATION_DRAFT_KEY
import java.util.concurrent.atomic.AtomicLong

/**
 * Tracks in-flight send and fork attempts per logical branch slot, using a monotonic epoch for
 * [NEW_CONVERSATION_DRAFT_KEY] so detaching an in-flight first turn lets the user immediately
 * start and submit another new conversation without hitting a duplicate-send rejection.
 */
internal class ChatSendAttemptTracker {
    private data class Attempt(
        val id: Long,
        val rawBranchKey: String,
        val scopedBranchKey: String,
        val queued: Boolean,
        val idempotencyKey: String,
        val isFork: Boolean,
    )

    private val lock = Any()
    private val counter = AtomicLong(0L)
    private val active = LinkedHashMap<Long, Attempt>()
    private val pendingNewDraftHandoffs = LinkedHashMap<Long, Long>()
    private var newDraftEpoch: Long = 0L

    fun currentNewDraftEpoch(): Long = synchronized(lock) { newDraftEpoch }

    fun beginNewDraftHandoff(): Long = synchronized(lock) {
        counter.incrementAndGet().also { id -> pendingNewDraftHandoffs[id] = newDraftEpoch }
    }

    fun endNewDraftHandoff(handoffId: Long) {
        synchronized(lock) { pendingNewDraftHandoffs.remove(handoffId) }
    }

    fun acquire(branchKey: String, queue: Boolean, idempotencyKey: String, isFork: Boolean): Long? = synchronized(lock) {
        val scopedKey = scopedKeyLocked(branchKey)
        val conflict = active.values.any {
            it.scopedBranchKey == scopedKey &&
                if (!queue) !it.queued else (it.queued && it.idempotencyKey == idempotencyKey)
        }
        if (conflict) return@synchronized null
        counter.incrementAndGet().also { id ->
            active[id] = Attempt(id, branchKey, scopedKey, queue, idempotencyKey, isFork)
        }
    }

    /**
     * If a first-turn [NEW_CONVERSATION_DRAFT_KEY] send is currently in flight or awaiting draft
     * handoff on the active new-draft epoch, returns that epoch and advances [newDraftEpoch] so a
     * fresh new conversation slot is immediately unblocked. Returns `null` otherwise.
     */
    fun advanceNewDraftEpochIfInFlight(): Long? = synchronized(lock) {
        val currentScopedKey = scopedKeyLocked(NEW_CONVERSATION_DRAFT_KEY)
        val hasInFlightNew = active.values.any { !it.queued && it.scopedBranchKey == currentScopedKey } ||
            pendingNewDraftHandoffs.values.any { it == newDraftEpoch }
        if (!hasInFlightNew) return@synchronized null
        val detachedEpoch = newDraftEpoch
        newDraftEpoch += 1L
        detachedEpoch
    }

    fun release(attemptId: Long) {
        synchronized(lock) { active.remove(attemptId) }
    }

    fun clear() {
        synchronized(lock) {
            active.clear()
            pendingNewDraftHandoffs.clear()
            newDraftEpoch = 0L
        }
    }

    fun snapshotForBranch(branchKey: String): Pair<Boolean, Boolean> = synchronized(lock) {
        val scopedKey = scopedKeyLocked(branchKey)
        val inFlight = active.values.any { !it.queued && it.scopedBranchKey == scopedKey }
        val forkSubmitting = active.values.any { it.isFork && it.scopedBranchKey == scopedKey }
        inFlight to forkSubmitting
    }

    fun forkSubmittingBranchKeys(): Set<String> = synchronized(lock) {
        active.values.asSequence().filter { it.isFork }.map { it.rawBranchKey }.toSet()
    }

    fun isForkSubmitting(branchKey: String): Boolean = synchronized(lock) {
        val scopedKey = scopedKeyLocked(branchKey)
        active.values.any { it.isFork && it.scopedBranchKey == scopedKey }
    }

    private fun scopedKeyLocked(branchKey: String): String =
        if (branchKey == NEW_CONVERSATION_DRAFT_KEY) "$NEW_CONVERSATION_DRAFT_KEY:$newDraftEpoch" else branchKey
}
