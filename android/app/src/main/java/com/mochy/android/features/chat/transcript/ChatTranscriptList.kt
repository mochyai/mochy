package com.mochy.android.features.chat.transcript

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.items
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.nestedscroll.nestedScroll
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInWindow
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.NEW_CONVERSATION_DRAFT_KEY
import com.mochy.android.domain.chat.RunPhase
import com.mochy.android.domain.chat.SiblingForkIndex
import com.mochy.android.domain.session.DisplayPreferences
import com.mochy.android.domain.session.ModelRoutePlan
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.features.chat.resolveReadingColumnHorizontalInsets
import com.mochy.android.features.chat.tools.AskUserCard
import com.mochy.android.features.chat.tools.GateApprovalCard
import com.mochy.android.shared.navigation.interactiveImeDismissOnScroll
import com.mochy.android.stores.BranchScrollSnapshot
import com.mochy.android.stores.state.ChatSessionUiState
import kotlin.coroutines.cancellation.CancellationException
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.isActive

private val TOP_HEADER_CLEARANCE_DP: Dp = 58.dp

/**
 * Primary chat transcript viewport featuring:
 * - IME-invariant [EmptyChatPoster] outside the `24.dp` bottom dissolve mask
 * - `LazyColumn` with sticky-bottom scroll tracking, `WindowInsets.statusBars + 58.dp` top inset,
 *   `24.dp` offscreen `BlendMode.DstIn` bottom dissolve mask, and [interactiveImeDismissOnScroll]
 * - Load-older pagination trigger at the top edge
 * - [TodoChapterRow] Plan HUD, live [AskUserCard] & [GateApprovalCard] slots, and [StallPillRow]
 * - [BackToBottomButton] and Layer-3 [MessageMenuOverlay] rendered inline by default or hoisted
 *   outside `MochyBackdropHost` when [overlayController] is supplied
 */
@Composable
fun ChatTranscriptList(
    uiState: ChatSessionUiState,
    preferences: DisplayPreferences,
    workMode: WorkMode,
    modifier: Modifier = Modifier,
    shareSelectionMode: Boolean = false,
    selectedShareMessageIds: Set<String> = emptySet(),
    siblingSwitchers: Map<String, SiblingForkIndex> = emptyMap(),
    listState: LazyListState? = null,
    initialScrollSnapshot: BranchScrollSnapshot = BranchScrollSnapshot(),
    onScrollSnapshotChange: (BranchScrollSnapshot) -> Unit = {},
    bottomExtraClearance: Dp = 26.dp,
    restingComposerHeight: Dp = 112.dp,
    onLoadOlder: () -> Unit = {},
    onOpenToolSource: (MessagePart.ToolUse) -> Unit = {},
    onOpenFilePreview: (String) -> Unit = {},
    onOpenFromSession: ((String) -> Unit)? = null,
    onSelectBranch: (String) -> Unit = {},
    onToggleShareMessage: (String) -> Unit = {},
    onSubmitQuestion: (questionId: String, selectedIds: List<String>, customAnswer: String?) -> Unit = { _, _, _ -> },
    onQuestionEngaged: (String) -> Unit = {},
    onApproveGate: (gateId: String, scope: String?) -> Unit = { _, _ -> },
    onDenyGate: (gateId: String) -> Unit = {},
    onMessageMenuAction: (ChatMessage, MessageMenuAction, String?) -> Unit = { _, _, _ -> },
    routePlan: ModelRoutePlan? = null,
    onRetryMessage: ((ChatMessage) -> Unit)? = null,
    onContinueRun: (() -> Unit)? = null,
    onSwitchChannel: ((channelId: String) -> Unit)? = null,
    onLinkClick: (String) -> Unit = {},
    onCopyCode: ((String) -> Unit)? = null,
    overlayController: TranscriptOverlayController? = null,
    imageGroupSlot: @Composable (List<MessagePart.ImageAttachment>) -> Unit = {},
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val metrics = LocalMochyAdaptiveMetrics.current
    val density = LocalDensity.current
    val scope = rememberCoroutineScope()
    val statusBarTop = WindowInsets.statusBars.asPaddingValues().calculateTopPadding()
    val nowMs = remember(uiState.messages.size) { System.currentTimeMillis() }
    val reattachSlackPx = with(density) { TRANSCRIPT_REATTACH_SLACK_DP.toPx() }
    val tapSlopPx = with(density) { 10.dp.toPx() }

    val meta = rememberTranscriptDerivedMeta(uiState)
    val toolOutputsByCallId = meta.toolOutputsByCallId
    val troubleTargetMessageId = meta.troubleTargetMessageId
    val streamContentSignature = meta.streamContentSignature
    val entries = remember(uiState.messages, preferences.hideTimestamp, preferences.mergeToolCalls) {
        projectTranscriptEntries(uiState.messages, preferences.hideTimestamp, preferences.mergeToolCalls)
    }

    val renderInlineOverlays = overlayController == null
    val controller = overlayController ?: rememberTranscriptOverlayController()
    val scrollBranchKey = uiState.branchId?.takeIf { it.isNotBlank() } ?: NEW_CONVERSATION_DRAFT_KEY
    val activeListState = rememberSeededTranscriptListState(listState, scrollBranchKey, initialScrollSnapshot)

    var isFollowingBottom by remember(scrollBranchKey) {
        mutableStateOf(if (initialScrollSnapshot.hasInitializedPosition) initialScrollSnapshot.isFollowingBottom else true)
    }
    var userScrollingDown by remember(scrollBranchKey) { mutableStateOf(false) }
    var isBackToBottomInFlight by remember(scrollBranchKey) { mutableStateOf(false) }
    var unreadWhileDetached by remember(scrollBranchKey) {
        mutableIntStateOf(if (initialScrollSnapshot.hasInitializedPosition) initialScrollSnapshot.unreadWhileDetached else 0)
    }
    var completedWhileDetached by remember(scrollBranchKey) { mutableStateOf(false) }
    val unreadTracker = remember(scrollBranchKey) {
        TranscriptUnreadTracker(
            initialMessages = uiState.messages,
            initialObservedTailMessageId = initialScrollSnapshot.lastObservedTailMessageId
                ?.takeIf { initialScrollSnapshot.hasInitializedPosition },
        )
    }
    var lastObservedTailMessageId by remember(scrollBranchKey) {
        mutableStateOf(
            unreadTracker.lastObservedTailMessageId
                ?: uiState.messages.lastOrNull { !it.hidden }?.id,
        )
    }
    var lastRunPhase by remember(scrollBranchKey) { mutableStateOf(uiState.runPhase) }
    var paneOriginWindowXDp by remember { mutableFloatStateOf(0f) }
    val backToBottomJob = remember(scrollBranchKey) { SingleScrollJobSlot() }

    DisposableEffect(scrollBranchKey) {
        onDispose { backToBottomJob.cancel() }
    }

    // Key menu and selection state on branchId so switching branches closes any open menu.
    LaunchedEffect(scrollBranchKey) {
        controller.resetForBranch()
    }

    TranscriptScrollContinuityEffect(
        listState = activeListState,
        branchKey = scrollBranchKey,
        initialSnapshot = initialScrollSnapshot,
        entriesCount = entries.size,
        isFollowingBottom = { isFollowingBottom },
        unreadWhileDetached = { unreadWhileDetached },
        lastObservedTailMessageId = { lastObservedTailMessageId ?: unreadTracker.lastObservedTailMessageId },
        onSnapshotChanged = onScrollSnapshotChange,
    )

    val nearTopForLoadOlder by remember(activeListState) {
        derivedStateOf {
            activeListState.firstVisibleItemIndex <= 1 && activeListState.layoutInfo.totalItemsCount > 0
        }
    }

    LaunchedEffect(nearTopForLoadOlder, uiState.hasMoreHistory, uiState.isLoadingHistory) {
        if (nearTopForLoadOlder && uiState.hasMoreHistory && !uiState.isLoadingHistory) onLoadOlder()
    }
    LaunchedEffect(activeListState.isScrollInProgress) {
        if (!activeListState.isScrollInProgress) {
            userScrollingDown = false
        }
    }

    TranscriptImeDeltaCoupling(
        listState = activeListState,
        branchKey = scrollBranchKey,
        isFollowingBottom = { isFollowingBottom },
        isExplicitScrollInFlight = { isBackToBottomInFlight },
    )
    TranscriptBottomOverflowFollower(
        listState = activeListState,
        branchKey = scrollBranchKey,
        isFollowingBottom = { isFollowingBottom },
        isExplicitScrollInFlight = { isBackToBottomInFlight },
    )

    LaunchedEffect(uiState.messages, uiState.runPhase, uiState.pendingQuestions.size, uiState.pendingGates.size) {
        val appendedDelta = unreadTracker.observe(uiState.messages)
        unreadTracker.lastObservedTailMessageId?.let { lastObservedTailMessageId = it }
        if (appendedDelta > 0 && !isFollowingBottom) unreadWhileDetached += appendedDelta
        if (lastRunPhase.isActive && uiState.runPhase == RunPhase.SUCCEEDED && !isFollowingBottom) {
            completedWhileDetached = true
        }
        lastRunPhase = uiState.runPhase
        if (canAutoFollowBottom(isFollowingBottom, isBackToBottomInFlight, activeListState.layoutInfo.totalItemsCount)) {
            try {
                activeListState.scrollToBottomEdge()
            } catch (e: CancellationException) {
                if (!currentCoroutineContext().isActive) throw e
            }
        }
    }

    val stickyScrollConnection = rememberTranscriptStickyScrollConnection(
        listState = activeListState,
        reattachSlackPx = reattachSlackPx,
        isFollowingBottom = { isFollowingBottom },
        isUserScrollingDown = { userScrollingDown },
        onDetach = { isFollowingBottom = false },
        onUserScrollDownChange = { userScrollingDown = it },
        onReattach = {
            isFollowingBottom = true
            unreadWhileDetached = 0
            completedWhileDetached = false
        },
        onUserScrollStart = {
            controller.resetForBranch()
        },
    )

    val triggerBackToBottom: () -> Unit = {
        isFollowingBottom = true
        userScrollingDown = false
        unreadWhileDetached = 0
        completedWhileDetached = false
        backToBottomJob.launchIn(scope, onStateChange = { isBackToBottomInFlight = it }) {
            try {
                activeListState.animateScrollToBottomEdge()
            } catch (e: CancellationException) {
                if (!currentCoroutineContext().isActive) throw e
            }
        }
    }

    val hasWaitingPrompt = uiState.pendingQuestions.any { it.isPending } ||
        uiState.pendingGates.any { it.isPending }
    val dropletState = resolveBackToBottomState(
        hasWaitingPrompt = hasWaitingPrompt,
        completedWhileDetached = completedWhileDetached,
        unreadCount = unreadWhileDetached,
    )

    BoxWithConstraints(
        modifier = modifier
            .fillMaxSize()
            .onGloballyPositioned { coords ->
                val xDp = with(density) { coords.positionInWindow().x.toDp().value }
                if (xDp != paneOriginWindowXDp) paneOriginWindowXDp = xDp
            },
    ) {
        val backToBottomThresholdDp = metrics.nearBottomScrollThresholdDp.dp
        val backToBottomThresholdPx = with(density) { backToBottomThresholdDp.toPx() }
        val hingeClearance = resolveTranscriptHorizontalClearance(metrics, paneOriginWindowXDp, maxWidth.value)
        val readingInsets = resolveReadingColumnHorizontalInsets(
            paneWidthDp = maxWidth.value,
            hingeClearance = hingeClearance,
            outerGutterDp = 16f,
            maxReadingWidthDp = metrics.chatReadingMaxWidthDp,
        )
        val contentStartPadding = readingInsets.startDp.dp
        val contentEndPadding = readingInsets.endDp.dp
        val showBackToBottomButton by remember(activeListState, backToBottomThresholdPx) {
            derivedStateOf { activeListState.distanceFromBottomPx() > backToBottomThresholdPx }
        }
        val shouldShowBackToBottom = uiState.messages.isNotEmpty() &&
            showBackToBottomButton &&
            !shareSelectionMode

        SideEffect {
            controller.isSendDisabled = uiState.isStreaming
            controller.showBackToBottom = shouldShowBackToBottom
            controller.backToBottomState = dropletState
            controller.onMenuActionHandler = onMessageMenuAction
            controller.onBackToBottomClickHandler = triggerBackToBottom
        }

        if (uiState.messages.isEmpty()) {
            EmptyChatPoster(
                workMode = workMode,
                isLoadingHistory = uiState.isLoadingHistory,
                restingComposerHeight = restingComposerHeight,
            )
        } else {
            LazyColumn(
                state = activeListState,
                modifier = Modifier
                    .fillMaxSize()
                    .clearSelectionOnTapOutside(
                        activeMessageId = controller.selectingTextMessageId,
                        slopPx = tapSlopPx,
                        onClear = { controller.clearSelection() },
                    )
                    .nestedScroll(stickyScrollConnection)
                    .interactiveImeDismissOnScroll()
                    .transcriptBottomDissolveMask(),
                contentPadding = PaddingValues(
                    top = statusBarTop + TOP_HEADER_CLEARANCE_DP,
                    bottom = bottomExtraClearance,
                    start = contentStartPadding,
                    end = contentEndPadding,
                ),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                if (uiState.isLoadingHistory && uiState.hasMoreHistory) {
                    item(key = "load_older_indicator", contentType = "load_older_indicator") {
                        Box(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(vertical = 6.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            MochyText(text = "加载更早消息…", style = typography.meta, color = tokens.ink3)
                        }
                    }
                }

                uiState.todoChapter?.let { chapter ->
                    item(key = "todo_chapter_${chapter.id}", contentType = "todo_chapter") { TodoChapterRow(chapter = chapter) }
                }

                items(
                    items = entries,
                    key = { it.stableKey },
                    contentType = ::transcriptEntryContentType,
                ) { entry ->
                    TranscriptEntryRow(
                        entry = entry,
                        uiState = uiState,
                        preferences = preferences,
                        workMode = workMode,
                        shareSelectionMode = shareSelectionMode,
                        selectedShareMessageIds = selectedShareMessageIds,
                        nowMs = nowMs,
                        troubleTargetMessageId = troubleTargetMessageId,
                        siblingSwitchers = siblingSwitchers,
                        toolOutputsByCallId = toolOutputsByCallId,
                        controller = controller,
                        routePlan = routePlan,
                        onRetryMessage = onRetryMessage,
                        onContinueRun = onContinueRun,
                        onSwitchChannel = onSwitchChannel,
                        onToggleShareMessage = onToggleShareMessage,
                        onMessageMenuAction = onMessageMenuAction,
                        onOpenToolSource = onOpenToolSource,
                        onOpenFilePreview = onOpenFilePreview,
                        onOpenFromSession = onOpenFromSession,
                        onSelectBranch = onSelectBranch,
                        onLinkClick = onLinkClick,
                        onCopyCode = onCopyCode,
                        imageGroupSlot = imageGroupSlot,
                    )
                }

                if (uiState.isStreaming && !hasWaitingPrompt) {
                    item(key = "stall_pill_row", contentType = "stall_pill_row") {
                        StallPillRow(isStreamingActive = uiState.isStreaming, contentSignature = streamContentSignature)
                    }
                }
                items(uiState.pendingQuestions, key = { "question_${it.questionId}" }, contentType = { "ask_user_card" }) { q ->
                    AskUserCard(question = q, onSubmitAnswer = onSubmitQuestion, onQuestionEngaged = onQuestionEngaged)
                }
                items(uiState.pendingGates, key = { "gate_${it.gateId}" }, contentType = { "gate_approval_card" }) { g ->
                    GateApprovalCard(approval = g, onApprove = onApproveGate, onDeny = onDenyGate, onGateEngaged = onQuestionEngaged)
                }
            }
        }

        if (renderInlineOverlays) {
            BackToBottomButton(
                visible = shouldShowBackToBottom,
                state = dropletState,
                onClick = triggerBackToBottom,
                modifier = Modifier
                    .align(Alignment.BottomEnd)
                    .padding(end = 8.dp, bottom = 6.dp),
            )

            MessageMenuOverlay(
                anchor = controller.activeMenuAnchor,
                isSendDisabled = uiState.isStreaming,
                onAction = { msg, action, toolCallId -> controller.dispatchMenuAction(msg, action, toolCallId) },
                onDismiss = { controller.dismissMenu() },
            )
        }
    }
}
