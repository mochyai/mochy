package com.mochy.android.stores

import android.util.Log
import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.chat.BranchSummary
import com.mochy.android.domain.chat.ConversationSummary
import com.mochy.android.transport.api.ActivityStreamClient
import com.mochy.android.transport.api.ActivityStreamEvent
import com.mochy.android.transport.http.ApiError
import com.mochy.android.transport.local.LastConversationCache
import java.time.ZoneId
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong
import java.util.concurrent.atomic.AtomicReference
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.isActive

/**
 * Owns sidebar conversation list state, cold-start cache restoration, `/api/activity/stream`
 * SSE updates with bounded reconnect backoff, `200ms` debounced server search, day bucketing,
 * pinning, and branch folding.
 */
class ConversationListStore(
    private val activityClient: ActivityStreamClient,
    private val lastCache: LastConversationCache,
    dispatcher: CoroutineDispatcher = Dispatchers.Default,
    private val clockMs: () -> Long = System::currentTimeMillis,
    private val zoneIdProvider: () -> ZoneId = ZoneId::systemDefault,
    private val onPreferencesChanged: ((String) -> Unit)? = null,
    private val onBranchDeleted: ((String) -> Unit)? = null,
) {
    private val scopeOwner = ScopedCoroutineOwner(dispatcher)
    private val streamGeneration = AtomicLong(0L)
    private val searchMutationVersion = AtomicLong(0L)
    private val streamJob = AtomicReference<Job?>(null)
    private val searchJob = AtomicReference<Job?>(null)
    @Volatile
    private var activeScope: ServerIdentityScope? = null
    @Volatile
    private var activeBranchId: String? = null
    @Volatile
    private var hideSubagents: Boolean = false
    private val recentlyEndedRunIds: MutableSet<String> = ConcurrentHashMap.newKeySet()
    private val deletedBranchIds: MutableSet<String> = ConcurrentHashMap.newKeySet()

    private val _state = MutableStateFlow(ConversationListUiState())
    val state: StateFlow<ConversationListUiState> = _state.asStateFlow()

    fun restoreFromCache(scope: ServerIdentityScope) {
        activeScope = scope; val snapshot = lastCache.loadSnapshot(scope)
        activeBranchId = snapshot.lastBranchId; applyConversations(snapshot.conversations, persist = false)
    }

    fun handleForeground(): Job = scopeOwner.launchGuarded { isCurrent ->
        if (!isCurrent()) return@launchGuarded
        refresh()
        if (isCurrent() && streamJob.get()?.isActive != true) startActivityStream()
    }

    suspend fun refresh(): List<ConversationSummary>? = scopeOwner.runInScope { isCurrent ->
        _state.update { it.copy(isLoading = it.conversations.isEmpty(), isRefreshing = true, errorMessage = null) }
        try {
            val page = activityClient.listConversations()
            if (!isCurrent()) return@runInScope null
            applyConversations(page.conversations, nextCursor = page.nextCursor, updateNextCursor = true, persist = true)
            _state.update { it.copy(isLoading = false, isRefreshing = false, errorMessage = null) }
            page.conversations
        } catch (e: CancellationException) {
            throw e
        } catch (e: ApiError) {
            Log.w(TAG, "Failed refreshing conversation list", e)
            if (isCurrent()) _state.update { it.copy(isLoading = false, isRefreshing = false, errorMessage = e.message) }
            null
        }
    }

    fun startActivityStream(lastEventId: String? = null): Job {
        val streamGen = streamGeneration.incrementAndGet()
        streamJob.getAndSet(null)?.cancel()
        val launched = scopeOwner.launchGuarded { isCurrent ->
            runActivityReconnectLoop(streamGen, lastEventId, isCurrent)
        }
        streamJob.set(launched)
        return launched
    }

    fun stopActivityStream() {
        streamGeneration.incrementAndGet()
        streamJob.getAndSet(null)?.cancel()
        _state.update { it.copy(isStreamConnected = false) }
    }

    fun setSearchQuery(query: String): Job? {
        searchJob.getAndSet(null)?.cancel()
        val trimmed = query.trim()
        if (trimmed.isEmpty()) {
            _state.update { it.copy(searchQuery = query, searchResults = emptyList(), isSearching = false, errorMessage = null) }
            return null
        }
        _state.update { it.copy(searchQuery = query, errorMessage = null) }
        val launched = scopeOwner.launchGuarded { isCurrent ->
            delay(SEARCH_DEBOUNCE_MS)
            if (!isCurrent()) return@launchGuarded
            val mutationVer = searchMutationVersion.get()
            _state.update { it.copy(isSearching = true, errorMessage = null) }
            try {
                val results = activityClient.searchConversations(trimmed)
                if (!isCurrent()) return@launchGuarded
                _state.update { cur ->
                    if (cur.searchQuery.trim() != trimmed) return@update cur
                    val filteredResults = if (searchMutationVersion.get() != mutationVer || deletedBranchIds.isNotEmpty()) {
                        results.filterNot { it.id in deletedBranchIds }
                    } else results
                    cur.copy(searchResults = filteredResults, isSearching = false, errorMessage = null)
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: ApiError) {
                Log.w(TAG, "Conversation search failed", e)
                if (isCurrent()) _state.update { it.copy(isSearching = false, errorMessage = e.message) }
            }
        }
        searchJob.set(launched)
        return launched
    }

    fun toggleTreeExpanded(treeId: String) {
        val updated = _state.value.expandedTreeIds.toMutableSet()
        if (!updated.add(treeId)) updated.remove(treeId)
        applyConversations(_state.value.conversations, expandedOverride = updated, persist = false)
    }

    fun setDisplayOptions(activeBranchId: String? = this.activeBranchId, hideSubagents: Boolean = this.hideSubagents) {
        this.activeBranchId = activeBranchId; this.hideSubagents = hideSubagents
        applyConversations(_state.value.conversations, persist = false)
    }

    fun recordEndedRun(runId: String) {
        if (runId.isBlank()) return
        recentlyEndedRunIds.add(runId); applyConversations(_state.value.conversations, persist = false)
    }

    suspend fun setPinned(branchId: String, pinned: Boolean): Boolean =
        mutateBranchOptimistically(branchId, rollbackOnError = true, transform = { it.copy(pinned = pinned) }) { activityClient.setPinned(branchId, pinned) }

    suspend fun renameBranch(branchId: String, title: String): Boolean {
        val trimmed = title.trim().ifEmpty { return false }
        return mutateBranchOptimistically(branchId, rollbackOnError = true, transform = { it.copy(title = trimmed) }) { activityClient.renameBranch(branchId, trimmed) }
    }

    /**
     * Launches confirmed branch deletion on the store's own scope so collapsing the sidebar or
     * crossing a layout breakpoint never cancels an in-flight delete request.
     */
    fun deleteBranchAsync(branchId: String): Job = startDeleteBranchOnStoreScope(branchId).first

    suspend fun deleteBranch(branchId: String): Boolean = startDeleteBranchOnStoreScope(branchId).second.await()

    private fun startDeleteBranchOnStoreScope(branchId: String): Pair<Job, CompletableDeferred<Boolean>> {
        val trimmed = branchId.trim()
        val deferred = CompletableDeferred<Boolean>()
        if (trimmed.isEmpty()) {
            deferred.complete(false)
            return Job().apply { complete() } to deferred
        }
        val current = _state.value
        val previousQuery = current.searchQuery
        val removedTree = current.conversations.firstOrNull { t -> t.branches.any { it.id == trimmed } }
        val removedBranch = removedTree?.branches?.firstOrNull { it.id == trimmed }
        val removedSearchEntry = current.searchResults.firstOrNull { it.id == trimmed }
        deletedBranchIds.add(trimmed)
        searchMutationVersion.incrementAndGet()
        _state.update { cur ->
            projectState(cur, cur.conversations).second.copy(searchResults = cur.searchResults.filterNot { it.id == trimmed })
        }
        val deletedSuccessfully = AtomicBoolean(false)
        val rolledBack = AtomicBoolean(false)
        val capturedGen = scopeOwner.currentGeneration
        fun rollbackOnce(errorMessage: String?, isScopeCurrent: Boolean) {
            if (!rolledBack.compareAndSet(false, true)) return
            rollbackDeletedBranch(trimmed, removedTree, removedBranch, removedSearchEntry, previousQuery, errorMessage, isScopeCurrent)
        }
        val job = scopeOwner.launchGuarded { isCurrent ->
            try {
                activityClient.deleteBranch(trimmed)
                if (isCurrent()) {
                    deletedSuccessfully.set(true); persistCacheIfScoped(_state.value.conversations)
                    onBranchDeleted?.invoke(trimmed); deferred.complete(true)
                } else { deletedBranchIds.remove(trimmed); deferred.complete(false) }
            } catch (e: CancellationException) {
                rollbackOnce(null, isCurrent()); deferred.complete(false); throw e
            } catch (e: ApiError) {
                Log.w(TAG, "Failed deleting branch $trimmed", e)
                rollbackOnce(e.message, isCurrent()); deferred.complete(false)
            }
        }
        job.invokeOnCompletion { cause ->
            if (cause is CancellationException && !deletedSuccessfully.get()) rollbackOnce(null, scopeOwner.isCurrent(capturedGen))
            if (!deferred.isCompleted) {
                if (cause != null && cause !is CancellationException) deferred.completeExceptionally(cause) else deferred.complete(false)
            }
        }
        return job to deferred
    }

    private fun rollbackDeletedBranch(
        branchId: String, removedTree: ConversationSummary?, removedBranch: BranchSummary?,
        removedSearchEntry: BranchSummary?, previousQuery: String, errorMessage: String?, isScopeCurrent: Boolean,
    ) {
        deletedBranchIds.remove(branchId)
        if (!isScopeCurrent) return
        if (removedTree != null && removedBranch != null) {
            applyConversations(ConversationListProjection.restoreDeletedBranch(_state.value.conversations, removedTree, removedBranch), persist = true)
        } else persistCacheIfScoped(_state.value.conversations)
        _state.update { cur ->
            val restored = ConversationListProjection.restoreSearchEntryIfMatching(cur, removedSearchEntry, previousQuery, errorMessage.orEmpty())
            if (errorMessage == null) restored.copy(errorMessage = cur.errorMessage) else restored
        }
    }

    suspend fun markRead(branchId: String, upToSeq: Long? = null): Boolean =
        mutateBranchOptimistically(branchId, rollbackOnError = false, transform = { it.copy(hasUnread = false) }) { activityClient.markRead(branchId, upToSeq) }

    suspend fun markUnread(branchId: String): Boolean =
        mutateBranchOptimistically(branchId, rollbackOnError = false, transform = { it.copy(hasUnread = true) }) { activityClient.markUnread(branchId) }

    fun resetForScope(scope: ServerIdentityScope?) {
        streamGeneration.incrementAndGet(); searchMutationVersion.incrementAndGet()
        streamJob.getAndSet(null)?.cancel(); searchJob.getAndSet(null)?.cancel()
        scopeOwner.reset()
        recentlyEndedRunIds.clear(); deletedBranchIds.clear()
        activeBranchId = null; activeScope = scope
        _state.value = ConversationListUiState()
        if (scope != null) restoreFromCache(scope)
    }

    fun close() {
        streamGeneration.incrementAndGet()
        streamJob.getAndSet(null)?.cancel(); searchJob.getAndSet(null)?.cancel()
        scopeOwner.close()
    }

    private suspend fun runActivityReconnectLoop(streamGen: Long, lastEventId: String?, isScopeCurrent: () -> Boolean) {
        var attempt = 0
        while (currentCoroutineContext().isActive && isScopeCurrent() && streamGeneration.get() == streamGen) {
            try {
                activityClient.streamActivity(lastEventId = lastEventId).collect { event ->
                    if (!isScopeCurrent() || streamGeneration.get() != streamGen) return@collect
                    attempt = 0
                    when (event) {
                        is ActivityStreamEvent.Snapshot -> {
                            _state.update { it.copy(isStreamConnected = true, errorMessage = null) }
                            applyConversations(event.conversations, nextCursor = event.nextCursor, updateNextCursor = true, persist = true)
                        }
                        is ActivityStreamEvent.TreesUpdated -> {
                            var committed: List<ConversationSummary> = emptyList()
                            _state.update { cur ->
                                val (activeTrees, nextState) = projectState(
                                    cur.copy(isStreamConnected = true, errorMessage = null),
                                    ConversationListProjection.mergeTrees(cur.conversations, event.conversations),
                                )
                                committed = activeTrees; nextState
                            }
                            persistCacheIfScoped(committed)
                        }
                        is ActivityStreamEvent.PreferencesChanged -> onPreferencesChanged?.invoke(event.topic)
                    }
                }
                if (!isScopeCurrent() || streamGeneration.get() != streamGen) return
                _state.update { it.copy(isStreamConnected = false) }
                attempt++
                if (attempt > MAX_RECONNECT_ATTEMPTS) return
                delay(ConversationListProjection.backoffDelayMs(attempt, INITIAL_RECONNECT_DELAY_MS, MAX_RECONNECT_DELAY_MS))
            } catch (e: CancellationException) {
                throw e
            } catch (e: ApiError.Http) {
                if (e.statusCode == 401 || e.statusCode == 403) {
                    Log.w(TAG, "Activity stream unauthorized (${e.statusCode}); stopping reconnect", e)
                    if (isScopeCurrent() && streamGeneration.get() == streamGen) {
                        _state.update { it.copy(isStreamConnected = false, errorMessage = e.message) }
                    }
                    return
                }
                if (!handleStreamFailure(streamGen, ++attempt, isScopeCurrent, e)) return
            } catch (e: ApiError) {
                if (!handleStreamFailure(streamGen, ++attempt, isScopeCurrent, e)) return
            }
        }
    }

    private suspend fun handleStreamFailure(streamGen: Long, attempt: Int, isScopeCurrent: () -> Boolean, error: ApiError): Boolean {
        if (!isScopeCurrent() || streamGeneration.get() != streamGen) return false
        _state.update { it.copy(isStreamConnected = false) }
        if (attempt > MAX_RECONNECT_ATTEMPTS) {
            Log.w(TAG, "Activity stream exhausted reconnect attempts", error)
            _state.update { it.copy(errorMessage = error.message) }
            return false
        }
        val waitMs = ConversationListProjection.backoffDelayMs(attempt, INITIAL_RECONNECT_DELAY_MS, MAX_RECONNECT_DELAY_MS)
        Log.w(TAG, "Activity stream disconnected; reconnecting in ${waitMs}ms (attempt $attempt)", error)
        delay(waitMs)
        return true
    }

    private suspend fun mutateBranchOptimistically(
        branchId: String, rollbackOnError: Boolean, transform: (BranchSummary) -> BranchSummary, remoteAction: suspend () -> Unit,
    ): Boolean {
        val gen = scopeOwner.currentGeneration
        val previous = _state.value.conversations
        val updated = previous.map { tree ->
            tree.copy(branches = tree.branches.map { if (it.id == branchId) transform(it) else it })
        }
        applyConversations(updated, persist = true)
        return try {
            remoteAction()
            true
        } catch (e: CancellationException) {
            throw e
        } catch (e: ApiError) {
            Log.w(TAG, "Branch mutation failed for $branchId", e)
            if (scopeOwner.isCurrent(gen)) {
                if (rollbackOnError) applyConversations(previous, persist = false)
                _state.update { it.copy(errorMessage = e.message) }
            }
            false
        }
    }

    private fun projectState(
        cur: ConversationListUiState,
        conversations: List<ConversationSummary>,
        nextCursor: String? = cur.nextCursor,
        expandedOverride: Set<String> = cur.expandedTreeIds,
    ): Pair<List<ConversationSummary>, ConversationListUiState> = ConversationListProjection.applySnapshot(
        current = cur, conversations = conversations, activeBranchId = activeBranchId,
        hideSubagents = hideSubagents, recentlyEndedRunIds = recentlyEndedRunIds.toSet(),
        nowMs = clockMs(), zone = zoneIdProvider(), nextCursor = nextCursor,
        expandedOverride = expandedOverride, pendingDeleteIds = deletedBranchIds.toSet(),
    )

    private fun applyConversations(
        conversations: List<ConversationSummary>,
        nextCursor: String? = null,
        updateNextCursor: Boolean = false,
        expandedOverride: Set<String>? = null,
        persist: Boolean,
    ) {
        var committedTrees: List<ConversationSummary> = emptyList()
        _state.update { cur ->
            val (activeTrees, nextState) = projectState(
                cur, conversations,
                if (updateNextCursor) nextCursor else cur.nextCursor,
                expandedOverride ?: cur.expandedTreeIds,
            )
            committedTrees = activeTrees; nextState
        }
        if (persist) persistCacheIfScoped(committedTrees)
    }

    private fun persistCacheIfScoped(conversations: List<ConversationSummary>) {
        val scope = activeScope ?: return
        val pending = deletedBranchIds.toSet()
        val filtered = if (pending.isEmpty()) conversations else conversations.mapNotNull { tree ->
            if (tree.deleted) null
            else tree.branches.filterNot { it.id in pending }.takeIf { it.isNotEmpty() }?.let { tree.copy(branches = it) }
        }
        lastCache.saveConversations(scope, filtered, updatedAtEpochMs = clockMs())
    }

    companion object {
        private const val TAG = "ConversationListStore"
        const val SEARCH_DEBOUNCE_MS: Long = 200L
        const val INITIAL_RECONNECT_DELAY_MS: Long = 500L
        const val MAX_RECONNECT_DELAY_MS: Long = 30_000L
        const val MAX_RECONNECT_ATTEMPTS: Int = 8
    }
}
