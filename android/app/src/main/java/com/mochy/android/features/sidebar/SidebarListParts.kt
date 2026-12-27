package com.mochy.android.features.sidebar

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsHoveredAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.nestedscroll.NestedScrollConnection
import androidx.compose.ui.input.nestedscroll.NestedScrollSource
import androidx.compose.ui.unit.Velocity
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.brands.MochyRunningSpinnerArc
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochySecondaryClick
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.BranchSummary
import com.mochy.android.domain.chat.EphemeralDraftCandidate
import com.mochy.android.domain.chat.SidebarDayBucket
import com.mochy.android.domain.session.DisplayPreferences
import com.mochy.android.stores.ConversationListUiState

private val OrderedDayBuckets: List<SidebarDayBucket> = listOf(
    SidebarDayBucket.TODAY,
    SidebarDayBucket.YESTERDAY,
    SidebarDayBucket.LAST_7_DAYS,
    SidebarDayBucket.THIS_MONTH,
    SidebarDayBucket.EARLIER,
)

internal fun LazyListScope.sidebarSearchItems(
    listUiState: ConversationListUiState,
    activeBranchId: String?,
    displayPrefs: DisplayPreferences,
    openSwipeRowId: String?,
    sunkRowId: String?,
    nowEpochMs: Long,
    draftPreviewsByBranchId: Map<String, String>,
    rowActions: ConversationRowActions,
) {
    if (listUiState.searchResults.isEmpty()) {
        item(key = "search_empty") {
            SidebarEmptyState(
                isSearching = listUiState.isSearching,
                isOffline = !listUiState.isStreamConnected && listUiState.errorMessage != null,
                errorMessage = listUiState.errorMessage,
                isSearchMode = true,
            )
        }
        return
    }
    items(items = listUiState.searchResults, key = { "search:${it.id}" }) { branch ->
        SidebarRowPointerWrapper(
            branch = branch,
            onSecondaryClick = { rowActions.onRequestContextMenu(branch) },
        ) { rowModifier ->
            ConversationRow(
                branch = branch,
                isActive = branch.id == activeBranchId,
                isCompact = displayPrefs.conversationListCompact,
                isNested = false,
                underPin = false,
                showRunningHalo = displayPrefs.conversationRunningHalo,
                isRunning = branch.isActivelyRunning(),
                nowEpochMs = nowEpochMs,
                actions = rowActions,
                draftPreview = draftPreviewsByBranchId[branch.id],
                matchedPreviousTitle = findMatchedPreviousTitle(branch, listUiState.searchQuery),
                isSwipeOpen = openSwipeRowId == branch.id,
                isContextSunk = sunkRowId == branch.id,
                modifier = rowModifier,
            )
        }
    }
}

internal fun LazyListScope.sidebarBucketedItems(
    listUiState: ConversationListUiState,
    ephemeralDraft: EphemeralDraftCandidate?,
    activeBranchId: String?,
    displayPrefs: DisplayPreferences,
    openSwipeRowId: String?,
    sunkRowId: String?,
    nowEpochMs: Long,
    draftPreviewsByBranchId: Map<String, String>,
    rowActions: ConversationRowActions,
    onSelectDraft: () -> Unit,
) {
    if (listUiState.pinnedItems.isNotEmpty()) {
        item(key = "pinned_plate") {
            PinnedConversationsPlate(
                pinnedItems = listUiState.pinnedItems,
                activeBranchId = activeBranchId,
                displayPreferences = displayPrefs,
                expandedTreeIds = listUiState.expandedTreeIds,
                openSwipeRowId = openSwipeRowId,
                sunkRowId = sunkRowId,
                nowEpochMs = nowEpochMs,
                draftPreviewsByBranchId = draftPreviewsByBranchId,
                actions = rowActions,
            )
        }
    }
    if (ephemeralDraft != null) {
        item(key = "ephemeral_draft") {
            EphemeralDraftRow(
                draft = ephemeralDraft,
                isActive = activeBranchId == null,
                isCompact = displayPrefs.conversationListCompact,
                onClick = onSelectDraft,
            )
        }
    }
    val hasAnyBucketed = OrderedDayBuckets.any { !listUiState.bucketedItems[it].isNullOrEmpty() }
    if (!hasAnyBucketed && listUiState.pinnedItems.isEmpty() && ephemeralDraft == null) {
        item(key = "list_empty") {
            SidebarEmptyState(
                isSearching = listUiState.isLoading,
                isOffline = !listUiState.isStreamConnected && listUiState.errorMessage != null,
                errorMessage = listUiState.errorMessage,
                isSearchMode = false,
            )
        }
        return
    }
    OrderedDayBuckets.forEach { bucket ->
        val lines = listUiState.bucketedItems[bucket].orEmpty()
        if (lines.isEmpty()) return@forEach
        if (bucket.showsRuleHeader) {
            item(key = "bucket:${bucket.name}") { SidebarDayRuleHeader(label = bucket.displayLabel) }
        }
        lines.forEach { line ->
            val head = line.head
            val isExpanded = line.key in listUiState.expandedTreeIds || line.treeId in listUiState.expandedTreeIds
            item(key = "line:${line.key}:${head.id}") {
                SidebarRowPointerWrapper(
                    branch = head,
                    onSecondaryClick = { rowActions.onRequestContextMenu(head) },
                ) { rowModifier ->
                    ConversationRow(
                        branch = head,
                        isActive = head.id == activeBranchId,
                        isCompact = displayPrefs.conversationListCompact,
                        isNested = false,
                        underPin = false,
                        showRunningHalo = displayPrefs.conversationRunningHalo,
                        isRunning = head.isActivelyRunning() && line.hasActiveRun,
                        nowEpochMs = nowEpochMs,
                        actions = rowActions,
                        lineKey = line.key,
                        draftPreview = draftPreviewsByBranchId[head.id],
                        branchCountBadge = line.branchCountBadge,
                        isBranchLineExpanded = isExpanded,
                        isSwipeOpen = openSwipeRowId == head.id,
                        isContextSunk = sunkRowId == head.id,
                        modifier = rowModifier,
                    )
                }
            }
            items(items = line.visibleNestedBranches, key = { "nested:${line.key}:${it.id}" }) { nested ->
                SidebarRowPointerWrapper(
                    branch = nested,
                    onSecondaryClick = { rowActions.onRequestContextMenu(nested) },
                ) { rowModifier ->
                    ConversationRow(
                        branch = nested,
                        isActive = nested.id == activeBranchId,
                        isCompact = displayPrefs.conversationListCompact,
                        isNested = true,
                        underPin = false,
                        showRunningHalo = displayPrefs.conversationRunningHalo,
                        isRunning = nested.isActivelyRunning() && line.hasActiveRun,
                        nowEpochMs = nowEpochMs,
                        actions = rowActions,
                        draftPreview = draftPreviewsByBranchId[nested.id],
                        isSwipeOpen = openSwipeRowId == nested.id,
                        isContextSunk = sunkRowId == nested.id,
                        modifier = rowModifier,
                    )
                }
            }
        }
    }
}

/**
 * Day-bucket divider rule (`32.dp` height) with label, `1.dp tokens.lineStrong` horizontal
 * hairline stopping `4.dp` before the right edge, and a `7.dp` vertical end-tick.
 */
@Composable
fun SidebarDayRuleHeader(
    label: String,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    Row(
        modifier = modifier
            .fillMaxWidth()
            .height(32.dp)
            .padding(start = 8.dp, end = 8.dp, top = 12.dp, bottom = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyText(text = label, style = MochyTheme.typography.caption, color = tokens.ink3, maxLines = 1)
        Canvas(modifier = Modifier.weight(1f).height(7.dp)) {
            val strokePx = 1.dp.toPx()
            val gapPx = 4.dp.toPx()
            val midY = size.height * 0.5f
            val lineEndX = (size.width - strokePx - gapPx).coerceAtLeast(0f)
            if (lineEndX > 0f) {
                drawLine(tokens.lineStrong, Offset(0f, midY), Offset(lineEndX, midY), strokePx)
            }
            val tickX = (size.width - strokePx * 0.5f).coerceAtLeast(0f)
            drawLine(tokens.lineStrong, Offset(tickX, 0f), Offset(tickX, size.height), strokePx)
        }
    }
}

@Composable
internal fun SidebarEmptyState(
    isSearching: Boolean,
    isOffline: Boolean,
    errorMessage: String?,
    isSearchMode: Boolean,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion

    Box(
        modifier = Modifier.fillMaxWidth().padding(vertical = 48.dp, horizontal = 16.dp),
        contentAlignment = Alignment.Center,
    ) {
        when {
            isSearching -> Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                MochyRunningSpinnerArc(tokens.isDark, size = 13.dp, strokeWidth = 1.6.dp, reducedMotion = reducedMotion, arcColor = tokens.ink3, trackColor = tokens.fill2)
                MochyText(if (isSearchMode) "正在搜索" else "正在加载对话", style = typography.caption, color = tokens.ink3)
            }
            isSearchMode && isOffline -> MochyText("当前未连接，无法搜索历史对话", style = typography.caption, color = tokens.ink3)
            isSearchMode && !errorMessage.isNullOrBlank() -> Row(
                modifier = Modifier.clip(RoundedCornerShape(MochyRadius.Md)).background(tokens.dangerSoft).padding(horizontal = 12.dp, vertical = 8.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyHugeicon(MochyIconName.AlertCircle, tint = tokens.dangerInk, size = 14.dp)
                MochyText("搜索失败，请稍后重试", style = typography.caption, color = tokens.dangerInk)
            }
            else -> MochyText("没有找到对话", style = typography.caption, color = tokens.ink3)
        }
    }
}

@Composable
internal fun SidebarRowPointerWrapper(
    branch: BranchSummary,
    onSecondaryClick: () -> Unit,
    content: @Composable (Modifier) -> Unit,
) {
    val tokens = MochyTheme.tokens
    val interactionSource = remember(branch.id) { MutableInteractionSource() }
    val isHovered by interactionSource.collectIsHoveredAsState()
    val shape = RoundedCornerShape(MochyRadius.Md)
    val wrapperModifier = Modifier
        .clip(shape)
        .background(if (isHovered) tokens.fill1 else Color.Transparent, shape)
        .mochySecondaryClick(
            interactionSource = interactionSource,
            onSecondaryClick = onSecondaryClick,
        )
    content(wrapperModifier)
}

internal fun findMatchedPreviousTitle(branch: BranchSummary, query: String): String? {
    val needle = query.trim()
    if (needle.isEmpty() || branch.previousTitles.isEmpty()) return null
    return branch.previousTitles.firstOrNull { prev ->
        prev.isNotBlank() && prev != branch.title && prev.contains(needle, ignoreCase = true)
    }
}

internal class SidebarPullToRefreshConnection(
    private val listState: LazyListState,
    private val triggerPx: Float,
    private val isRefreshing: () -> Boolean,
    private val currentPull: () -> Float,
    private val onPullDelta: (Float) -> Unit,
    private val onRelease: (triggered: Boolean) -> Unit,
) : NestedScrollConnection {
    override fun onPostScroll(consumed: Offset, available: Offset, source: NestedScrollSource): Offset {
        if (source != NestedScrollSource.UserInput || isRefreshing()) return Offset.Zero
        val atTop = listState.firstVisibleItemIndex == 0 && listState.firstVisibleItemScrollOffset == 0
        if (!atTop || available.y <= 0f) return Offset.Zero
        val damped = (currentPull() + available.y * 0.5f).coerceIn(0f, triggerPx * 1.4f)
        onPullDelta(damped)
        return Offset(x = 0f, y = available.y)
    }

    override suspend fun onPreFling(available: Velocity): Velocity {
        val pull = currentPull()
        if (pull > 0f) onRelease(pull >= triggerPx)
        return Velocity.Zero
    }
}
