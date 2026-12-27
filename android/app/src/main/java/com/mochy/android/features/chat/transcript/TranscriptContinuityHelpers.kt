package com.mochy.android.features.chat.transcript

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.MessageRole
import com.mochy.android.domain.chat.SiblingForkIndex
import com.mochy.android.domain.layout.AdaptiveLayoutMetrics
import com.mochy.android.domain.layout.HorizontalClearInsetDp
import com.mochy.android.domain.session.DisplayPreferences
import com.mochy.android.domain.session.ModelRoutePlan
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.stores.BranchScrollSnapshot
import com.mochy.android.stores.state.ChatSessionUiState
import kotlinx.coroutines.flow.distinctUntilChanged

@Composable
internal fun rememberSeededTranscriptListState(
    provided: LazyListState?,
    branchKey: String,
    initialSnapshot: BranchScrollSnapshot,
): LazyListState = provided ?: key(branchKey) {
    val restoreDetached = initialSnapshot.hasInitializedPosition && !initialSnapshot.isFollowingBottom
    rememberLazyListState(
        initialFirstVisibleItemIndex = if (restoreDetached) initialSnapshot.firstVisibleItemIndex.coerceAtLeast(0) else 0,
        initialFirstVisibleItemScrollOffset = if (restoreDetached) initialSnapshot.firstVisibleItemScrollOffset.coerceAtLeast(0) else 0,
    )
}

internal fun transcriptEntryContentType(entry: TranscriptDisplayEntry): String = when (entry) {
    is TranscriptDisplayEntry.TimeHeader -> "time_header"
    is TranscriptDisplayEntry.CompactionRow -> "compaction_row"
    is TranscriptDisplayEntry.NoticeRow -> "notice_row"
    is TranscriptDisplayEntry.SupersededGroup -> "superseded_group"
    is TranscriptDisplayEntry.MessageRow ->
        if (entry.message.role == MessageRole.USER) "user_message" else "assistant_message"
}

@Composable
internal fun TranscriptEntryRow(
    entry: TranscriptDisplayEntry,
    uiState: ChatSessionUiState,
    preferences: DisplayPreferences,
    workMode: WorkMode,
    shareSelectionMode: Boolean,
    selectedShareMessageIds: Set<String>,
    nowMs: Long,
    troubleTargetMessageId: String?,
    siblingSwitchers: Map<String, SiblingForkIndex>,
    toolOutputsByCallId: Map<String, MessagePart.ToolOutput>,
    controller: TranscriptOverlayController,
    routePlan: ModelRoutePlan?,
    onRetryMessage: ((ChatMessage) -> Unit)?,
    onContinueRun: (() -> Unit)?,
    onSwitchChannel: ((channelId: String) -> Unit)?,
    onToggleShareMessage: (String) -> Unit,
    onMessageMenuAction: (ChatMessage, MessageMenuAction, String?) -> Unit,
    onOpenToolSource: (MessagePart.ToolUse) -> Unit,
    onOpenFilePreview: (String) -> Unit,
    onOpenFromSession: ((String) -> Unit)?,
    onSelectBranch: (String) -> Unit,
    onLinkClick: (String) -> Unit,
    onCopyCode: ((String) -> Unit)?,
    imageGroupSlot: @Composable (List<MessagePart.ImageAttachment>) -> Unit,
) {
    val rowMod = if (entry is TranscriptDisplayEntry.MessageRow && entry.followedByToolBubble) {
        Modifier
    } else {
        Modifier.padding(bottom = 6.dp)
    }
    when (entry) {
        is TranscriptDisplayEntry.TimeHeader -> Box(modifier = rowMod) {
            MessageTimeSeparator(
                timestampMs = entry.timestampMs,
                nowMs = nowMs,
                hideTimestamp = preferences.hideTimestamp,
            )
        }
        is TranscriptDisplayEntry.CompactionRow -> Box(modifier = rowMod) {
            CompactionDividerRow(
                compaction = entry.compaction,
                stableKey = entry.stableKey,
            )
        }
        is TranscriptDisplayEntry.NoticeRow -> Box(modifier = rowMod) {
            SystemNoticePill(
                notice = entry.notice,
                stableKey = entry.stableKey,
            )
        }
        is TranscriptDisplayEntry.SupersededGroup -> Box(modifier = rowMod) {
            RoundDiscardFoldRow(entry.messages) { supersededMsg ->
                MessageBubbleRow(
                    message = supersededMsg,
                    preferences = preferences,
                    showSenderHeader = true,
                    isAgentMode = workMode == WorkMode.AGENT,
                    toolOutputsByCallId = toolOutputsByCallId,
                    onOpenToolSource = onOpenToolSource,
                    onOpenFilePreview = onOpenFilePreview,
                    onOpenFromSession = onOpenFromSession,
                    onLinkClick = onLinkClick,
                    onCopyCode = onCopyCode,
                    imageGroupSlot = imageGroupSlot,
                )
            }
        }
        is TranscriptDisplayEntry.MessageRow -> {
            val source = entry.sourceMessage
            val sourceId = source.id
            val lastMessageId = uiState.messages.lastOrNull()?.id
            val isStreamingRow = uiState.isStreaming &&
                (sourceId == lastMessageId || (lastMessageId != null && lastMessageId in entry.sourceMessageIds))
            val showTrouble = entry.isFinalSourceSegment &&
                (sourceId == troubleTargetMessageId || (troubleTargetMessageId != null && troubleTargetMessageId in entry.sourceMessageIds))
            val projectedToolCallId = resolveProjectedMenuToolCallId(entry)
            MessageBubbleRow(
                message = entry.message,
                preferences = preferences,
                modifier = rowMod,
                showSenderHeader = entry.showSenderHeader,
                isAgentMode = workMode == WorkMode.AGENT,
                isStreamingActive = isStreamingRow,
                isTextSelectionActive = controller.selectingTextMessageId == sourceId ||
                    controller.selectingTextMessageId == entry.message.id,
                shareSelectionMode = shareSelectionMode,
                isSelectedForShare = sourceId in selectedShareMessageIds,
                siblingIndex = resolveEntrySiblingForkIndex(entry, siblingSwitchers),
                toolOutputsByCallId = toolOutputsByCallId,
                troubleRunPhase = if (showTrouble) uiState.runPhase else null,
                troubleErrorMessage = if (showTrouble) uiState.errorMessage ?: uiState.aguiState.errorMessage else null,
                troubleErrorCode = if (showTrouble) uiState.aguiState.errorCode else null,
                routePlan = if (showTrouble) routePlan else null,
                onRetryMessage = if (showTrouble) {
                    {
                        (onRetryMessage ?: { m -> onMessageMenuAction(m, MessageMenuAction.REGENERATE, null) })(source)
                    }
                } else {
                    null
                },
                onContinueRun = if (showTrouble) onContinueRun else null,
                onSwitchChannel = if (showTrouble) onSwitchChannel else null,
                onToggleShareSelection = { onToggleShareMessage(sourceId) },
                onLongPressMenu = { _, offset ->
                    controller.showMenu(MessageMenuAnchor(source, offset, toolCallId = projectedToolCallId))
                },
                onLongPressMenuAnchored = { _, offset, coords, localPos ->
                    controller.showMenu(
                        MessageMenuAnchor(source, offset, coords, localPos, toolCallId = projectedToolCallId),
                    )
                },
                onOpenToolSource = onOpenToolSource,
                onOpenFilePreview = onOpenFilePreview,
                onOpenFromSession = onOpenFromSession,
                onSelectBranch = onSelectBranch,
                onLinkClick = onLinkClick,
                onCopyCode = onCopyCode,
                imageGroupSlot = imageGroupSlot,
            )
        }
    }
}

/**
 * Restores a detached per-branch scroll snapshot when messages load asynchronously and continuously
 * persists scroll position, sticky-bottom state, and detached unread count into L2 `DraftStore`
 * (including synchronously on dispose during compact <-> regular layout remounts).
 */
@Composable
internal fun TranscriptScrollContinuityEffect(
    listState: LazyListState,
    branchKey: String,
    initialSnapshot: BranchScrollSnapshot,
    entriesCount: Int,
    isFollowingBottom: () -> Boolean,
    unreadWhileDetached: () -> Int,
    lastObservedTailMessageId: () -> String? = { null },
    onSnapshotChanged: (BranchScrollSnapshot) -> Unit,
) {
    val currentFollowing by rememberUpdatedState(isFollowingBottom)
    val currentUnread by rememberUpdatedState(unreadWhileDetached)
    val currentTailMessageId by rememberUpdatedState(lastObservedTailMessageId)
    val currentOnSnapshotChanged by rememberUpdatedState(onSnapshotChanged)

    var hasRestoredDetached by remember(branchKey) {
        mutableStateOf(
            !initialSnapshot.hasInitializedPosition ||
                initialSnapshot.isFollowingBottom ||
                entriesCount > 0,
        )
    }

    LaunchedEffect(branchKey, entriesCount) {
        if (!hasRestoredDetached && entriesCount > 0) {
            val safeIndex = initialSnapshot.firstVisibleItemIndex.coerceIn(0, (entriesCount - 1).coerceAtLeast(0))
            val safeOffset = initialSnapshot.firstVisibleItemScrollOffset.coerceAtLeast(0)
            listState.scrollToItem(safeIndex, safeOffset)
            hasRestoredDetached = true
        }
    }

    LaunchedEffect(listState, branchKey) {
        snapshotFlow {
            if (listState.layoutInfo.totalItemsCount <= 0) {
                null
            } else {
                BranchScrollSnapshot(
                    firstVisibleItemIndex = listState.firstVisibleItemIndex,
                    firstVisibleItemScrollOffset = listState.firstVisibleItemScrollOffset,
                    isFollowingBottom = currentFollowing(),
                    unreadWhileDetached = currentUnread(),
                    hasInitializedPosition = true,
                    lastObservedTailMessageId = currentTailMessageId(),
                )
            }
        }
            .distinctUntilChanged()
            .collect { snapshot ->
                if (snapshot != null) {
                    currentOnSnapshotChanged(snapshot)
                }
            }
    }

    DisposableEffect(listState, branchKey) {
        onDispose {
            if (listState.layoutInfo.totalItemsCount > 0) {
                currentOnSnapshotChanged(
                    BranchScrollSnapshot(
                        firstVisibleItemIndex = listState.firstVisibleItemIndex,
                        firstVisibleItemScrollOffset = listState.firstVisibleItemScrollOffset,
                        isFollowingBottom = currentFollowing(),
                        unreadWhileDetached = currentUnread(),
                        hasInitializedPosition = true,
                        lastObservedTailMessageId = currentTailMessageId(),
                    ),
                )
            }
        }
    }
}

/**
 * Resolves horizontal clearance insets steering transcript content clear of a physical vertical
 * occluding hinge when it intersects the chat pane (e.g., regular shell with collapsed sidebar).
 */
internal fun resolveTranscriptHorizontalClearance(
    metrics: AdaptiveLayoutMetrics,
    paneOriginWindowXDp: Float,
    paneWidthDp: Float,
): HorizontalClearInsetDp {
    if (paneWidthDp <= 0f) return HorizontalClearInsetDp()
    val paneStartInRootDp = paneOriginWindowXDp - metrics.windowOriginXDp
    val paneEndInRootDp = paneStartInRootDp + paneWidthDp
    return metrics.resolveVerticalHingeAvoidanceInsets(
        containerLeftInWindowDp = paneStartInRootDp,
        containerRightInWindowDp = paneEndInRootDp,
        includeSeparating = true,
    )
}
