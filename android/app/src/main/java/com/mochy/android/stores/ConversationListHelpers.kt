package com.mochy.android.stores

import com.mochy.android.domain.chat.BranchSummary
import com.mochy.android.domain.chat.ConversationLabelRules
import com.mochy.android.domain.chat.ConversationSummary
import com.mochy.android.domain.chat.FoldedConversationLine
import com.mochy.android.domain.chat.SidebarDayBucket
import java.time.ZoneId

data class ConversationListUiState(
    val conversations: List<ConversationSummary> = emptyList(),
    val pinnedItems: List<FoldedConversationLine> = emptyList(),
    val bucketedItems: Map<SidebarDayBucket, List<FoldedConversationLine>> = emptyMap(),
    val searchQuery: String = "",
    val searchResults: List<BranchSummary> = emptyList(),
    val isSearching: Boolean = false,
    val expandedTreeIds: Set<String> = emptySet(),
    val isLoading: Boolean = false,
    val isRefreshing: Boolean = false,
    val isStreamConnected: Boolean = false,
    val nextCursor: String? = null,
    val errorMessage: String? = null,
) {
    val unreadCount: Int
        get() = pinnedItems.count { it.hasUnread } +
            bucketedItems.values.sumOf { bucket -> bucket.count { it.hasUnread } }
}

/**
 * Pure projection and merge helpers for [ConversationListStore].
 */
internal object ConversationListProjection {

    fun mergeTrees(
        existing: List<ConversationSummary>,
        incoming: List<ConversationSummary>,
    ): List<ConversationSummary> {
        val byTreeId = existing.associateByTo(LinkedHashMap()) { it.treeId }
        for (update in incoming) {
            val current = byTreeId[update.treeId]
            if (current != null && update.version > 0L && update.version < current.version) continue
            if (update.deleted || update.branches.isEmpty()) byTreeId.remove(update.treeId) else byTreeId[update.treeId] = update
        }
        return byTreeId.values.toList()
    }

    fun applySnapshot(
        current: ConversationListUiState,
        conversations: List<ConversationSummary>,
        activeBranchId: String?,
        hideSubagents: Boolean,
        recentlyEndedRunIds: Set<String>,
        nowMs: Long,
        zone: ZoneId,
        nextCursor: String?,
        expandedOverride: Set<String>,
        pendingDeleteIds: Set<String> = emptySet(),
    ): Pair<List<ConversationSummary>, ConversationListUiState> {
        val activeTrees = conversations.mapNotNull { tree ->
            if (tree.deleted) return@mapNotNull null
            val remaining = if (pendingDeleteIds.isEmpty()) {
                tree.branches
            } else {
                tree.branches.filterNot { it.id in pendingDeleteIds }
            }
            when {
                remaining.isEmpty() -> null
                remaining.size == tree.branches.size -> tree
                else -> tree.copy(branches = remaining)
            }
        }
        val lines = ConversationLabelRules.buildConversationLines(
            trees = activeTrees,
            activeBranchId = activeBranchId,
            expandedLineKeys = buildExpandedLineKeys(activeTrees, expandedOverride),
            hideSubagents = hideSubagents,
            recentlyEndedRunIds = recentlyEndedRunIds,
        )
        val pinned = lines.filter { it.underPin }
        val buckets = LinkedHashMap<SidebarDayBucket, MutableList<FoldedConversationLine>>()
        for (line in lines) {
            if (line.underPin) continue
            val bucket = ConversationLabelRules.classifyDayBucket(line.sortTimestampMs, nowMs, false, zone)
            buckets.getOrPut(bucket) { ArrayList() }.add(line)
        }
        val nextState = current.copy(
            conversations = activeTrees,
            pinnedItems = pinned,
            bucketedItems = buckets,
            expandedTreeIds = expandedOverride,
            nextCursor = nextCursor,
        )
        return activeTrees to nextState
    }

    fun removeBranch(
        current: List<ConversationSummary>,
        branchId: String,
    ): List<ConversationSummary> = current.mapNotNull { tree ->
        val remaining = tree.branches.filterNot { it.id == branchId }
        if (remaining.isEmpty()) null else tree.copy(branches = remaining)
    }

    fun restoreDeletedBranch(
        current: List<ConversationSummary>,
        originalTree: ConversationSummary,
        branch: BranchSummary,
    ): List<ConversationSummary> {
        if (current.any { t -> t.branches.any { it.id == branch.id } }) return current
        val existingIdx = current.indexOfFirst { it.treeId == originalTree.treeId }
        return if (existingIdx >= 0) {
            current.mapIndexed { idx, tree ->
                if (idx == existingIdx) tree.copy(branches = tree.branches + branch) else tree
            }
        } else {
            current + originalTree.copy(branches = listOf(branch))
        }
    }

    fun backoffDelayMs(attempt: Int, initialMs: Long, maxMs: Long): Long =
        (initialMs * (1L shl (attempt - 1).coerceIn(0, 10))).coerceAtMost(maxMs)

    fun restoreSearchEntryIfMatching(
        current: ConversationListUiState,
        removedEntry: BranchSummary?,
        previousQuery: String,
        errorMessage: String,
    ): ConversationListUiState {
        val restore = removedEntry != null && current.searchQuery == previousQuery &&
            current.searchResults.none { it.id == removedEntry.id }
        return current.copy(
            searchResults = if (restore) current.searchResults + removedEntry!! else current.searchResults,
            errorMessage = errorMessage,
        )
    }

    private fun buildExpandedLineKeys(
        trees: List<ConversationSummary>,
        expandedIds: Set<String>,
    ): Set<String> {
        if (expandedIds.isEmpty()) return emptySet()
        val keys = LinkedHashSet<String>(expandedIds)
        for (tree in trees) {
            if (tree.treeId !in expandedIds) continue
            for (branch in tree.branches) {
                branch.group?.takeIf { it.isNotBlank() }?.let { keys.add("${tree.treeId}:$it") }
            }
        }
        return keys
    }
}
