package com.mochy.android.domain.chat

import java.time.Instant
import java.time.ZoneId
import java.time.ZonedDateTime
import java.time.temporal.ChronoUnit

/**
 * Sidebar conversation grouping buckets (`置顶`, `今天`, `昨天`, `近 7 天`, `本月`, `更早`).
 */
enum class SidebarDayBucket(
    val displayLabel: String,
    val showsRuleHeader: Boolean,
) {
    PINNED(displayLabel = "置顶", showsRuleHeader = false),
    TODAY(displayLabel = "今天", showsRuleHeader = false),
    YESTERDAY(displayLabel = "昨天", showsRuleHeader = false),
    LAST_7_DAYS(displayLabel = "近 7 天", showsRuleHeader = true),
    THIS_MONTH(displayLabel = "本月", showsRuleHeader = true),
    EARLIER(displayLabel = "更早", showsRuleHeader = true),
}

/**
 * Aggregated sidebar conversation line with `"N枝"` branch folding count and priority metadata.
 */
data class FoldedConversationLine(
    val key: String,
    val treeId: String,
    val head: BranchSummary,
    val foldedBranches: List<BranchSummary>,
    val visibleNestedBranches: List<BranchSummary>,
    val branchCountBadge: String?,
    val sortTimestampMs: Long,
    val underPin: Boolean,
    val hasActiveRun: Boolean,
    val hasUnread: Boolean,
) {
    val totalBranchCount: Int
        get() = foldedBranches.size + 1
}

/**
 * Local draft candidate evaluated for inclusion in the sidebar conversation list.
 */
data class EphemeralDraftCandidate(
    val draftKey: String,
    val text: String,
    val hasAttachments: Boolean = false,
    val hasPendingSubmission: Boolean = false,
    val pendingSubmissionText: String = "",
    val firstNonBlankAtMs: Long? = null,
)

/**
 * Pure presentation and grouping rules for sidebar day buckets, `"N枝"` branch folding,
 * draft preview gating, 5-minute message time separators, and speaker attribution headers.
 */
object ConversationLabelRules {
    const val TIME_SEPARATOR_GAP_MS: Long = 300_000L

    /**
     * Classifies [itemEpochMs] relative to [nowEpochMs] in [zoneId].
     */
    fun classifyDayBucket(
        itemEpochMs: Long,
        nowEpochMs: Long,
        isPinned: Boolean = false,
        zoneId: ZoneId = ZoneId.systemDefault(),
    ): SidebarDayBucket {
        if (isPinned) return SidebarDayBucket.PINNED
        val itemDate = Instant.ofEpochMilli(itemEpochMs).atZone(zoneId).toLocalDate()
        val today = Instant.ofEpochMilli(nowEpochMs).atZone(zoneId).toLocalDate()
        val daysDiff = ChronoUnit.DAYS.between(itemDate, today)
        return when {
            daysDiff <= 0L -> SidebarDayBucket.TODAY
            daysDiff == 1L -> SidebarDayBucket.YESTERDAY
            daysDiff in 2L..6L -> SidebarDayBucket.LAST_7_DAYS
            itemDate.year == today.year && itemDate.month == today.month -> SidebarDayBucket.THIS_MONTH
            else -> SidebarDayBucket.EARLIER
        }
    }

    /**
     * Formats sidebar row timestamp (`HH:mm` today, `昨天`, `M月d日` same year, `yyyy/M/d` cross-year).
     */
    fun formatSidebarTimestamp(
        itemEpochMs: Long,
        nowEpochMs: Long,
        zoneId: ZoneId = ZoneId.systemDefault(),
    ): String {
        val itemZdt = Instant.ofEpochMilli(itemEpochMs).atZone(zoneId)
        val nowZdt = Instant.ofEpochMilli(nowEpochMs).atZone(zoneId)
        val itemDate = itemZdt.toLocalDate()
        val today = nowZdt.toLocalDate()
        val daysDiff = ChronoUnit.DAYS.between(itemDate, today)
        return when {
            daysDiff == 0L -> formatClockHm(itemZdt)
            daysDiff == 1L -> "昨天"
            itemDate.year == today.year -> "${itemDate.monthValue}月${itemDate.dayOfMonth}日"
            else -> "${itemDate.year}/${itemDate.monthValue}/${itemDate.dayOfMonth}"
        }
    }

    /**
     * Formats centered transcript separator timestamp (`HH:mm`, `M月d日 HH:mm`, `yyyy年M月d日 HH:mm`).
     */
    fun formatMessageSeparatorTimestamp(
        itemEpochMs: Long,
        nowEpochMs: Long,
        zoneId: ZoneId = ZoneId.systemDefault(),
    ): String {
        val itemZdt = Instant.ofEpochMilli(itemEpochMs).atZone(zoneId)
        val nowZdt = Instant.ofEpochMilli(nowEpochMs).atZone(zoneId)
        val itemDate = itemZdt.toLocalDate()
        val today = nowZdt.toLocalDate()
        val hm = formatClockHm(itemZdt)
        return when {
            itemDate == today -> hm
            itemDate.year == today.year -> "${itemDate.monthValue}月${itemDate.dayOfMonth}日 $hm"
            else -> "${itemDate.year}年${itemDate.monthValue}月${itemDate.dayOfMonth}日 $hm"
        }
    }

    /**
     * Time separator appears on the first visible item, across calendar day boundaries,
     * or when the elapsed gap is strictly greater than 300 seconds (`> 300_000ms`).
     */
    fun shouldShowTimeSeparator(
        previousTimestampMs: Long?,
        currentTimestampMs: Long,
        zoneId: ZoneId = ZoneId.systemDefault(),
    ): Boolean {
        if (currentTimestampMs <= 0L) return false
        if (previousTimestampMs == null || previousTimestampMs <= 0L) return true
        if (currentTimestampMs - previousTimestampMs > TIME_SEPARATOR_GAP_MS) return true
        val prevDate = Instant.ofEpochMilli(previousTimestampMs).atZone(zoneId).toLocalDate()
        val currDate = Instant.ofEpochMilli(currentTimestampMs).atZone(zoneId).toLocalDate()
        return prevDate != currDate
    }

    /**
     * Determines whether an assistant [current] message requires a new speaker attribution header.
     */
    fun shouldShowSenderHeader(
        previousVisible: ChatMessage?,
        current: ChatMessage,
        previousRunEnded: Boolean = false,
    ): Boolean {
        if (current.role != MessageRole.ASSISTANT || current.hidden) return false
        if (previousVisible == null) return true
        if (previousVisible.role == MessageRole.USER) return true
        if (previousRunEnded) return true
        if (previousVisible.role == MessageRole.ASSISTANT) {
            val sameAgent = (previousVisible.agentId ?: "") == (current.agentId ?: "")
            val sameModel = (previousVisible.modelId ?: "") == (current.modelId ?: "")
            return !sameAgent || !sameModel
        }
        return false
    }

    /**
     * Drafts enter the sidebar list only when non-whitespace text has been typed or an unaccepted
     * submission is in flight; image-only drafts without text remain unlisted.
     */
    fun shouldListDraftInSidebar(draft: EphemeralDraftCandidate): Boolean =
        draft.text.trim().isNotEmpty() || draft.hasPendingSubmission

    fun draftPreviewText(draft: EphemeralDraftCandidate): String {
        val trimmed = draft.text.trim()
        if (trimmed.isNotEmpty()) return trimmed
        val pending = draft.pendingSubmissionText.trim()
        return pending.ifEmpty { "还没有消息" }
    }

    /**
     * Builds folded conversation lines (`"N枝"` badge), filtering subagent conversations when requested
     * (always exempting [activeBranchId]) and keeping nested branches visible if active, running, or unread.
     */
    fun buildConversationLines(
        trees: List<ConversationSummary>,
        activeBranchId: String? = null,
        expandedLineKeys: Set<String> = emptySet(),
        hideSubagents: Boolean = false,
        recentlyEndedRunIds: Set<String> = emptySet(),
    ): List<FoldedConversationLine> {
        val candidateBranches = ArrayList<BranchSummary>()
        for (tree in trees) {
            if (tree.deleted) continue
            for (branch in tree.branches) {
                if (hideSubagents && branch.isSubagent && branch.id != activeBranchId) {
                    continue
                }
                candidateBranches.add(branch)
            }
        }

        val standalone = ArrayList<FoldedConversationLine>()
        val grouped = LinkedHashMap<String, MutableList<BranchSummary>>()

        for (branch in candidateBranches) {
            val group = branch.group?.takeIf { it.isNotBlank() }
            if (group == null || (branch.pinned && !branch.isPrimary)) {
                standalone.add(
                    FoldedConversationLine(
                        key = "branch:${branch.id}",
                        treeId = branch.treeId,
                        head = branch,
                        foldedBranches = emptyList(),
                        visibleNestedBranches = emptyList(),
                        branchCountBadge = null,
                        sortTimestampMs = branch.updatedAtMs,
                        underPin = branch.pinned,
                        hasActiveRun = branch.isActivelyRunning(recentlyEndedRunIds),
                        hasUnread = branch.hasUnread,
                    ),
                )
            } else {
                grouped.getOrPut("${branch.treeId}:$group") { ArrayList() }.add(branch)
            }
        }

        for ((lineKey, members) in grouped) {
            val sortedByTime = members.sortedByDescending { it.updatedAtMs }
            val head = sortedByTime.firstOrNull { it.isPrimary } ?: sortedByTime.first()
            val siblings = sortedByTime.filter { it.id != head.id }
            val isExpanded = lineKey in expandedLineKeys
            val visibleNested = siblings.filter { child ->
                isExpanded ||
                    child.id == activeBranchId ||
                    child.hasUnread ||
                    child.isActivelyRunning(recentlyEndedRunIds)
            }
            val badge = if (siblings.isNotEmpty()) "${siblings.size + 1}枝" else null
            val maxTime = sortedByTime.maxOf { it.updatedAtMs }
            val anyRunning = sortedByTime.any { it.isActivelyRunning(recentlyEndedRunIds) }
            val anyUnread = sortedByTime.any { it.hasUnread }

            standalone.add(
                FoldedConversationLine(
                    key = lineKey,
                    treeId = head.treeId,
                    head = head,
                    foldedBranches = siblings,
                    visibleNestedBranches = visibleNested,
                    branchCountBadge = badge,
                    sortTimestampMs = maxTime,
                    underPin = head.pinned,
                    hasActiveRun = anyRunning,
                    hasUnread = anyUnread,
                ),
            )
        }

        return standalone.sortedWith(
            compareByDescending<FoldedConversationLine> { it.underPin }
                .thenByDescending { it.sortTimestampMs },
        )
    }

    private fun formatClockHm(zdt: ZonedDateTime): String =
        "${zdt.hour.toString().padStart(2, '0')}:${zdt.minute.toString().padStart(2, '0')}"
}
