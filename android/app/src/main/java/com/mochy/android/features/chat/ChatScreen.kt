package com.mochy.android.features.chat

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBars
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInWindow
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.materials.MochyBackdropHost
import com.mochy.android.designsystem.materials.MochyBackdropScope
import com.mochy.android.designsystem.materials.MochyWindowCanvas
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.domain.chat.NEW_CONVERSATION_DRAFT_KEY
import com.mochy.android.domain.chat.RunPhase
import com.mochy.android.domain.chat.SubagentOrigin
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.features.chat.composer.ActiveComposerSheet
import com.mochy.android.features.chat.media.ChatImagesGroup
import com.mochy.android.features.chat.transcript.BackToBottomButton
import com.mochy.android.features.chat.transcript.ChatTranscriptList
import com.mochy.android.features.chat.transcript.MessageMenuOverlay
import com.mochy.android.features.chat.transcript.rememberTranscriptOverlayController
import com.mochy.android.shared.feedback.LocalAmbientSoundEngine
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.media.MediaShareSaver
import com.mochy.android.stores.AgentCatalogStore
import com.mochy.android.stores.CapabilitiesStore
import com.mochy.android.stores.ChatSessionStore
import com.mochy.android.stores.ConversationMapStore
import com.mochy.android.stores.DraftStore
import com.mochy.android.stores.EnvironmentsStore
import com.mochy.android.stores.PreferencesStore
import com.mochy.android.stores.SessionPanelStore
import kotlinx.coroutines.launch

/**
 * Full 4-layer IM conversation detail screen (`features.chat`):
 * - Layer 0+1: [MochyBackdropHost] wraps [MochyWindowCanvas], [ChatTranscriptList], and
 *   [ChatBottomBarSlot] inside a single structural Column supporting flat & tabletop split posture.
 * - Layer 2: [ChatAdaptiveHeaderSlot] samples live transcript directly behind the header islands.
 * - Layer 3: [ChatScreenOverlaysHost], [ChatComposerOverlaySlot], and [MessageMenuOverlay].
 */
@Composable
fun ChatScreen(
    chatSessionStore: ChatSessionStore,
    draftStore: DraftStore,
    conversationMapStore: ConversationMapStore,
    sessionPanelStore: SessionPanelStore,
    agentCatalogStore: AgentCatalogStore,
    environmentsStore: EnvironmentsStore,
    preferencesStore: PreferencesStore,
    capabilitiesStore: CapabilitiesStore,
    hostActions: ChatScreenHostActions,
    modifier: Modifier = Modifier,
    parentOrigin: SubagentOrigin? = null,
    sendResultSeq: Long = 0L,
    sendInFlight: Boolean = false,
    isSidebarCollapsed: Boolean = false,
    onToggleSidebar: (() -> Unit)? = null,
    onChatMapOpenChange: ((Boolean) -> Unit)? = null,
) {
    val context = LocalContext.current
    val density = LocalDensity.current
    val scope = rememberCoroutineScope()
    val tactile = LocalTactileEngine.current
    val ambientSound = LocalAmbientSoundEngine.current
    val metrics = LocalMochyAdaptiveMetrics.current

    val chatState by chatSessionStore.state.collectAsStateWithLifecycle()
    val forkSubmittingBranchKeys by chatSessionStore.forkSubmittingBranchKeys.collectAsStateWithLifecycle()
    val draftState by draftStore.state.collectAsStateWithLifecycle()
    val mapState by conversationMapStore.state.collectAsStateWithLifecycle()
    val panelState by sessionPanelStore.state.collectAsStateWithLifecycle()
    val catalogState by agentCatalogStore.state.collectAsStateWithLifecycle()
    val envState by environmentsStore.state.collectAsStateWithLifecycle()
    val prefsState by preferencesStore.state.collectAsStateWithLifecycle()
    val capState by capabilitiesStore.state.collectAsStateWithLifecycle()

    val focusRequester = remember { FocusRequester() }
    val transcriptOverlay = rememberTranscriptOverlayController()
    val workMode = draftState.workMode ?: chatState.activeSelection?.mode ?: WorkMode.AGENT
    val lockEnv = draftState.lockEnv
    var activeComposerSheet by remember { mutableStateOf(ActiveComposerSheet.NONE) }
    val isMapOpen = mapState.isOpen
    val isSaveAgentOpen = draftState.pendingSaveAgentDraft != null
    val currentBranchKey = chatState.branchId?.takeIf { it.isNotBlank() } ?: NEW_CONVERSATION_DRAFT_KEY
    val isForkSubmitting = currentBranchKey in forkSubmittingBranchKeys
    val isShareExportOpen = draftState.isShareExportOpen
    var pendingDeleteBranchId by remember { mutableStateOf<String?>(null) }
    var composerHeightDp by remember { mutableStateOf(112.dp) }
    var paneOriginWindowYDp by remember { mutableFloatStateOf(0f) }
    var previousRunPhase by remember(chatState.branchId) { mutableStateOf(chatState.runPhase) }
    val pendingFork = draftState.pendingFork
    val currentOnChatMapOpenChange by rememberUpdatedState(onChatMapOpenChange)

    LaunchedEffect(isMapOpen) { currentOnChatMapOpenChange?.invoke(isMapOpen) }
    DisposableEffect(Unit) { onDispose { currentOnChatMapOpenChange?.invoke(false) } }

    LaunchedEffect(chatState.runPhase) {
        val next = chatState.runPhase
        if (previousRunPhase.isActive && (next == RunPhase.SUCCEEDED || next == RunPhase.FAILED)) {
            tactile?.trigger(TactileBoundary.RUN_ENDED)
            if (next == RunPhase.SUCCEEDED) ambientSound?.playCompletionChime()
        } else if (previousRunPhase != RunPhase.WAITING_QUESTION && next == RunPhase.WAITING_QUESTION) {
            tactile?.trigger(TactileBoundary.QUESTION_NUDGE)
        }
        previousRunPhase = next
    }

    LaunchedEffect(panelState.isOpen) { if (panelState.isOpen) environmentsStore.refreshCatalog() }
    val onlineIds = remember(envState.pairedMachines) { envState.pairedMachines.filter { it.online }.mapTo(HashSet()) { it.id } }
    val effectiveEnv = remember(panelState, chatState.branchId, lockEnv, onlineIds) {
        panelState.effectiveEnvironment(chatState.branchId, lockEnv, onlineIds)
    }
    val focusedEnvId = effectiveEnv.focusMachineId ?: effectiveEnv.focusWorldId
    val effectiveLockEnv = if (!chatState.branchId.isNullOrBlank()) effectiveEnv.envLocked else lockEnv
    val toolOutputsByCallId = remember(chatState.messages) { buildToolOutputsByCallId(chatState.messages) }
    val headerMeta = remember(chatState, panelState, draftState, catalogState, envState, workMode, lockEnv) {
        deriveChatHeaderMeta(chatState, panelState, draftState, catalogState, envState, workMode, lockEnv)
    }
    val hasConversation = !chatState.branchId.isNullOrBlank() || chatState.messages.isNotEmpty()
    val treeOrBranchId = chatState.treeId ?: chatState.branchId
    val initialScrollSnapshot = remember(currentBranchKey) { draftStore.scrollSnapshotFor(currentBranchKey) }

    val statusBarTopDp = with(density) { WindowInsets.statusBars.getTop(density).toDp().value }
    val imeBottomDp = with(density) { WindowInsets.ime.getBottom(density).toDp().value }
    val navBarBottomDp = with(density) { WindowInsets.navigationBars.getBottom(density).toDp().value }

    BoxWithConstraints(
        modifier = modifier
            .fillMaxSize()
            .onGloballyPositioned { coords ->
                val yDp = with(density) { coords.positionInWindow().y.toDp().value }
                if (yDp != paneOriginWindowYDp) paneOriginWindowYDp = yDp
            }
            .testTag("chat.screen"),
    ) {
        val paneHeightDp = maxHeight.value
        val tabletopSplit = resolveChatTabletopSplitLayout(
            metrics = metrics,
            paneHeightDp = paneHeightDp,
            paneOriginWindowYDp = paneOriginWindowYDp,
            imeBottomDp = imeBottomDp,
            navBarBottomDp = navBarBottomDp,
            statusBarTopDp = statusBarTopDp,
        )
        val backToBottomBottomPadDp = if (tabletopSplit.isActive) {
            (paneHeightDp - tabletopSplit.upperTranscriptHeightDp).coerceAtLeast(0f).dp + 6.dp
        } else {
            composerHeightDp + 6.dp
        }

        MochyBackdropScope(modifier = Modifier.fillMaxSize()) {
            MochyBackdropHost(modifier = Modifier.fillMaxSize()) {
                Box(modifier = Modifier.fillMaxSize()) {
                    if (!metrics.isRegularShell) {
                        MochyWindowCanvas(modifier = Modifier.matchParentSize())
                    }
                    // Single structural Column call-site preserves transcript scroll state and
                    // composer focus across flat <-> tabletop fold and IME transitions.
                    Column(modifier = Modifier.fillMaxSize()) {
                        ChatTranscriptList(
                            uiState = chatState,
                            preferences = prefsState.display,
                            workMode = workMode,
                            shareSelectionMode = draftState.shareSelectionMode,
                            selectedShareMessageIds = draftState.selectedShareMessageIds,
                            siblingSwitchers = mapState.layout?.siblingSwitchers.orEmpty(),
                            initialScrollSnapshot = initialScrollSnapshot,
                            onScrollSnapshotChange = { snapshot ->
                                draftStore.updateScrollSnapshot(currentBranchKey, snapshot)
                            },
                            restingComposerHeight = if (tabletopSplit.isActive) 0.dp else composerHeightDp,
                            bottomExtraClearance = 24.dp,
                            onLoadOlder = { scope.launch { chatSessionStore.loadOlderMessages() } },
                            onOpenToolSource = { toolUse -> hostActions.onOpenToolSource(toolUse, toolOutputsByCallId[toolUse.toolCallId]) },
                            onOpenFilePreview = { path -> hostActions.onOpenFilePreview(path, null, null) },
                            onOpenFromSession = { branchId -> hostActions.onSelectBranch(branchId) },
                            onSelectBranch = { branchId ->
                                tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                                hostActions.onSelectBranch(branchId)
                            },
                            onToggleShareMessage = { msgId -> draftStore.toggleShareMessage(msgId) },
                            onSubmitQuestion = { qId, labels, custom -> scope.launch { chatSessionStore.answerQuestion(qId, labels, custom) } },
                            onQuestionEngaged = { qId -> chatSessionStore.setQuestionEngaged(qId, true) },
                            onApproveGate = { gId, gateScope -> scope.launch { chatSessionStore.respondToGateApproval(gId, approve = true, scope = gateScope) } },
                            onDenyGate = { gId -> scope.launch { chatSessionStore.respondToGateApproval(gId, approve = false) } },
                            onMessageMenuAction = { message, action, toolCallId ->
                                handleMessageMenuAction(
                                    action = action, message = message, workMode = workMode,
                                    toolOutputsByCallId = toolOutputsByCallId, chatSessionStore = chatSessionStore,
                                    draftStore = draftStore, hostActions = hostActions,
                                    onCopyText = { text ->
                                        val result = MediaShareSaver.copyTextToClipboard(context, "Mochy", text)
                                        chatSessionStore.showNotice(if (result.isSuccess) "已复制到剪贴板" else "复制失败，请重试")
                                    },
                                    onRequestForkDialog = { draftStore.setPendingFork(it) },
                                    onRequestDeleteBranch = { pendingDeleteBranchId = it },
                                    preferredToolCallId = toolCallId,
                                )
                            },
                            onLinkClick = hostActions.onOpenExternalUrl,
                            onCopyCode = { code ->
                                val result = MediaShareSaver.copyTextToClipboard(context, "Mochy Code", code)
                                chatSessionStore.showNotice(if (result.isSuccess) "代码已复制" else "复制代码失败，请重试")
                            },
                            routePlan = catalogState.routePlan,
                            onRetryMessage = { msg -> hostActions.onRegenerateMessage(msg, workMode) },
                            onContinueRun = { hostActions.onContinueBranchRun(workMode, false, null) },
                            onSwitchChannel = { channelId -> hostActions.onContinueBranchRun(workMode, true, channelId) },
                            overlayController = transcriptOverlay,
                            imageGroupSlot = { images -> ChatImagesGroup(images, hostActions.onOpenLightbox, loadImageBytes = hostActions.onLoadImageBytes) },
                            modifier = if (tabletopSplit.isActive) {
                                Modifier.height(tabletopSplit.upperTranscriptHeightDp.dp).fillMaxWidth()
                            } else {
                                Modifier.weight(1f).fillMaxWidth()
                            },
                        )

                        Spacer(modifier = Modifier.height(tabletopSplit.creaseClearanceDp.dp))

                        Box(
                            modifier = if (tabletopSplit.isActive) {
                                Modifier.weight(1f).fillMaxWidth()
                            } else {
                                Modifier.fillMaxWidth()
                            },
                            contentAlignment = Alignment.BottomCenter,
                        ) {
                            ChatBottomBarSlot(
                                chatState = chatState,
                                draftState = draftState,
                                catalogState = catalogState,
                                envState = envState,
                                capabilities = capState.capabilities,
                                workMode = workMode,
                                lockEnv = effectiveLockEnv,
                                focusedEnvironmentId = focusedEnvId,
                                focusRequester = focusRequester,
                                activeComposerSheet = activeComposerSheet,
                                onActiveComposerSheetChange = { activeComposerSheet = it },
                                chatSessionStore = chatSessionStore,
                                draftStore = draftStore,
                                agentCatalogStore = agentCatalogStore,
                                hostActions = hostActions,
                                onOpenShareExport = { draftStore.setShareExportOpen(true) },
                                onHeightMeasured = { composerHeightDp = it },
                                sendResultSeq = sendResultSeq,
                                sendInFlight = sendInFlight,
                                isBoundedTabletopLower = tabletopSplit.isActive,
                            )
                        }
                    }
                }
            }

            BackToBottomButton(
                visible = transcriptOverlay.showBackToBottom,
                state = transcriptOverlay.backToBottomState,
                onClick = { transcriptOverlay.triggerBackToBottom() },
                modifier = Modifier
                    .align(Alignment.BottomEnd)
                    .padding(end = 8.dp, bottom = backToBottomBottomPadDp),
            )

            ChatAdaptiveHeaderSlot(
                chatState = chatState,
                headerMeta = headerMeta,
                displayPrefs = prefsState.display,
                hasConversation = hasConversation,
                treeOrBranchId = treeOrBranchId,
                parentOrigin = parentOrigin,
                isMapOpen = isMapOpen,
                isMapLoading = mapState.isLoading,
                isPanelOpen = panelState.isOpen,
                lockEnv = effectiveLockEnv,
                isRegularShell = metrics.isRegularShell,
                isSidebarCollapsed = isSidebarCollapsed,
                onToggleSidebar = onToggleSidebar,
                isShareSelectionActive = draftState.shareSelectionMode,
                onToggleShareSelection = if (hasConversation) {
                    {
                        if (draftState.shareSelectionMode) {
                            draftStore.exitShareSelection()
                        } else {
                            val allVisibleIds = chatState.messages.filterNot { it.hidden }.mapTo(LinkedHashSet()) { it.id }
                            draftStore.enterShareSelection(allVisibleIds)
                        }
                    }
                } else {
                    null
                },
                chatSessionStore = chatSessionStore,
                conversationMapStore = conversationMapStore,
                sessionPanelStore = sessionPanelStore,
                hostActions = hostActions,
            )

            ChatScreenOverlaysHost(
                chatState = chatState,
                draftState = draftState,
                mapState = mapState,
                panelState = panelState,
                catalogState = catalogState,
                envState = envState,
                prefsState = prefsState,
                treeOrBranchId = treeOrBranchId,
                workMode = workMode,
                lockEnv = lockEnv,
                isMapOpen = isMapOpen,
                isSaveAgentOpen = isSaveAgentOpen,
                isShareExportOpen = isShareExportOpen,
                pendingFork = pendingFork,
                isForkSubmitting = isForkSubmitting,
                pendingDeleteBranchId = pendingDeleteBranchId,
                chatSessionStore = chatSessionStore,
                draftStore = draftStore,
                conversationMapStore = conversationMapStore,
                sessionPanelStore = sessionPanelStore,
                preferencesStore = preferencesStore,
                hostActions = hostActions,
                onShareExportOpenChange = { draftStore.setShareExportOpen(it) },
                onPendingForkChange = { draftStore.setPendingFork(it) },
                onPendingDeleteBranchIdChange = { pendingDeleteBranchId = it },
                onLockEnvChange = { draftStore.setLockEnv(it) },
            )

            ChatComposerOverlaySlot(
                activeSheet = activeComposerSheet,
                chatState = chatState,
                draftState = draftState,
                catalogState = catalogState,
                envState = envState,
                capabilities = capState.capabilities,
                workMode = workMode,
                lockEnv = effectiveLockEnv,
                focusedEnvironmentId = focusedEnvId,
                chatSessionStore = chatSessionStore,
                draftStore = draftStore,
                sessionPanelStore = sessionPanelStore,
                agentCatalogStore = agentCatalogStore,
                hostActions = hostActions,
                onWorkModeChange = { nextMode ->
                    applyWorkModeToggle(
                        targetMode = nextMode,
                        chatState = chatState,
                        draftStore = draftStore,
                        catalogState = catalogState,
                        chatSessionStore = chatSessionStore,
                        agentCatalogStore = agentCatalogStore,
                    )
                },
                onLockEnvChange = { locked ->
                    val bid = chatState.branchId
                    if (!bid.isNullOrBlank()) sessionPanelStore.setBranchEnvLocked(bid, locked)
                    draftStore.setLockEnv(locked)
                },
                onDismiss = { activeComposerSheet = ActiveComposerSheet.NONE },
            )

            MessageMenuOverlay(
                anchor = transcriptOverlay.activeMenuAnchor,
                isSendDisabled = transcriptOverlay.isSendDisabled,
                onAction = { msg, action, toolCallId -> transcriptOverlay.dispatchMenuAction(msg, action, toolCallId) },
                onDismiss = { transcriptOverlay.dismissMenu() },
            )
        }
    }
}
