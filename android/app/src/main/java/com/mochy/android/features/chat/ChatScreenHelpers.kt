package com.mochy.android.features.chat

import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBars
import androidx.compose.runtime.Composable
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.SubagentOrigin
import com.mochy.android.domain.session.DisplayPreferences
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.features.chat.header.ChatHeaderIslands
import com.mochy.android.features.chat.header.ChatHeaderNotice
import com.mochy.android.features.chat.panel.SessionEnvironmentCallbacks
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.stores.AgentCatalogUiState
import com.mochy.android.stores.ChatSessionStore
import com.mochy.android.stores.ConversationMapStore
import com.mochy.android.stores.ConversationMapUiState
import com.mochy.android.stores.DraftStore
import com.mochy.android.stores.DraftUiState
import com.mochy.android.stores.PendingForkDraft
import com.mochy.android.stores.PreferencesStore
import com.mochy.android.stores.PreferencesUiState
import com.mochy.android.stores.SessionPanelStore
import com.mochy.android.stores.SessionPanelUiState
import com.mochy.android.stores.state.ChatSessionUiState
import com.mochy.android.stores.state.EnvironmentsUiState
import kotlinx.coroutines.launch

internal fun buildToolOutputsByCallId(
    messages: List<ChatMessage>,
): Map<String, MessagePart.ToolOutput> = buildMap {
    for (msg in messages) {
        for (part in msg.parts) {
            if (part is MessagePart.ToolOutput) put(part.toolCallId, part)
        }
    }
}

@Composable
internal fun BoxScope.ChatAdaptiveHeaderSlot(
    chatState: ChatSessionUiState,
    headerMeta: ChatHeaderDerivedMeta,
    displayPrefs: DisplayPreferences,
    hasConversation: Boolean,
    treeOrBranchId: String?,
    parentOrigin: SubagentOrigin?,
    isMapOpen: Boolean,
    isMapLoading: Boolean,
    isPanelOpen: Boolean,
    lockEnv: Boolean,
    isRegularShell: Boolean,
    isSidebarCollapsed: Boolean,
    onToggleSidebar: (() -> Unit)?,
    isShareSelectionActive: Boolean,
    onToggleShareSelection: (() -> Unit)?,
    chatSessionStore: ChatSessionStore,
    conversationMapStore: ConversationMapStore,
    sessionPanelStore: SessionPanelStore,
    hostActions: ChatScreenHostActions,
) {
    val statusBarTop = WindowInsets.statusBars.asPaddingValues().calculateTopPadding()
    val tactile = LocalTactileEngine.current

    ChatHeaderIslands(
        title = chatState.branchTitle.ifBlank { headerMeta.fallbackTitle },
        hasConversation = hasConversation,
        onBack = hostActions.onBack,
        immersiveChat = displayPrefs.immersiveChat,
        avatarEntries = headerMeta.avatarEntries,
        isRunning = chatState.isStreaming && displayPrefs.conversationRunningHalo,
        agentState = headerMeta.agentSymbolState,
        parentOrigin = parentOrigin,
        onOpenParentBranch = { hostActions.onSelectBranch(it) },
        canOpenMap = hasConversation && !treeOrBranchId.isNullOrBlank(),
        isMapOpen = isMapOpen,
        isMapLoading = isMapLoading,
        onToggleMap = {
            tactile?.trigger(TactileBoundary.MODE_TOGGLE)
            if (isMapOpen) {
                conversationMapStore.closeMap()
            } else if (!treeOrBranchId.isNullOrBlank()) {
                conversationMapStore.openMap(treeOrBranchId, preferredActiveBranchId = chatState.branchId)
            }
        },
        capsuleState = headerMeta.capsuleState,
        capsuleActiveCount = headerMeta.capsuleActiveCount,
        isPanelOpen = isPanelOpen,
        isEnvLocked = lockEnv,
        focusEnvName = headerMeta.focusEnvName,
        mountInfo = headerMeta.mountInfo,
        onTogglePanel = {
            if (isPanelOpen) {
                sessionPanelStore.dismiss()
            } else if (!treeOrBranchId.isNullOrBlank()) {
                val bId = chatState.branchId ?: treeOrBranchId
                sessionPanelStore.openAsync(treeId = treeOrBranchId, branchId = bId)
            } else {
                sessionPanelStore.openDraftPanel()
            }
        },
        isShareSelectionActive = isShareSelectionActive,
        onToggleShareSelection = onToggleShareSelection,
        onNewChat = hostActions.onNewChat,
        isRegularShell = isRegularShell,
        isSidebarCollapsed = isSidebarCollapsed,
        onToggleSidebar = onToggleSidebar,
        modifier = Modifier.align(Alignment.TopCenter),
    )

    ChatHeaderNotice(
        notices = headerMeta.notices,
        onDismiss = { chatSessionStore.showNotice(null) },
        modifier = Modifier
            .align(Alignment.TopCenter)
            .padding(top = statusBarTop + 60.dp, start = 16.dp, end = 16.dp),
    )
}

@Composable
internal fun ChatScreenOverlaysHost(
    chatState: ChatSessionUiState,
    draftState: DraftUiState,
    mapState: ConversationMapUiState,
    panelState: SessionPanelUiState,
    catalogState: AgentCatalogUiState,
    envState: EnvironmentsUiState,
    prefsState: PreferencesUiState,
    treeOrBranchId: String?,
    workMode: WorkMode,
    lockEnv: Boolean,
    isMapOpen: Boolean,
    isSaveAgentOpen: Boolean,
    isShareExportOpen: Boolean,
    pendingFork: PendingForkDraft?,
    isForkSubmitting: Boolean,
    pendingDeleteBranchId: String?,
    chatSessionStore: ChatSessionStore,
    draftStore: DraftStore,
    conversationMapStore: ConversationMapStore,
    sessionPanelStore: SessionPanelStore,
    preferencesStore: PreferencesStore,
    hostActions: ChatScreenHostActions,
    onShareExportOpenChange: (Boolean) -> Unit,
    onPendingForkChange: (PendingForkDraft?) -> Unit,
    onPendingDeleteBranchIdChange: (String?) -> Unit,
    onLockEnvChange: (Boolean) -> Unit,
) {
    val scope = rememberCoroutineScope()
    val hasConversation = !chatState.branchId.isNullOrBlank() || chatState.messages.isNotEmpty()
    ChatScreenOverlays(
        chatState = chatState,
        draftState = draftState,
        mapState = mapState,
        panelState = panelState,
        catalogState = catalogState,
        panelLayout = prefsState.display.sessionPanelLayout,
        workMode = workMode,
        isMapOpen = isMapOpen,
        isSaveAgentOpen = isSaveAgentOpen,
        isShareExportOpen = isShareExportOpen,
        pendingFork = pendingFork,
        isForkSubmitting = isForkSubmitting,
        pendingDeleteBranchId = pendingDeleteBranchId,
        onDismissPanel = { sessionPanelStore.dismiss() },
        onRefreshPanel = {
            val tid = treeOrBranchId
            val bid = chatState.branchId
            if (!tid.isNullOrBlank() && !bid.isNullOrBlank()) {
                sessionPanelStore.refreshAsync(tid, bid)
            }
        },
        onCancelBackgroundTask = { taskId ->
            treeOrBranchId?.let { tid -> scope.launch { sessionPanelStore.cancelBackgroundTask(tid, taskId) } }
        },
        onPauseMonitor = { monId ->
            treeOrBranchId?.let { tid -> scope.launch { sessionPanelStore.pauseMonitor(tid, monId) } }
        },
        onResumeMonitor = { monId ->
            treeOrBranchId?.let { tid -> scope.launch { sessionPanelStore.resumeMonitor(tid, monId) } }
        },
        onDeleteMonitor = { monId ->
            treeOrBranchId?.let { tid -> scope.launch { sessionPanelStore.deleteMonitor(tid, monId) } }
        },
        onOpenSaveAgent = {
            sessionPanelStore.dismiss()
            draftStore.setPendingSaveAgentDraft(
                buildInitialSaveAgentDraft(
                    chatState = chatState,
                    draftState = draftState,
                    catalogState = catalogState,
                    workMode = workMode,
                    lockEnv = lockEnv,
                ),
            )
        },
        onSaveAgentDraftChange = { draftStore.setPendingSaveAgentDraft(it) },
        onDismissSaveAgent = {
            if (draftStore.state.value.pendingSaveAgentDraft?.isSubmitting != true) {
                draftStore.clearPendingSaveAgentDraft()
            }
        },
        onSaveNewAgent = { spec -> hostActions.onSubmitSaveAgent(spec, null, null) },
        onUpdateExistingAgent = { id, version, spec -> hostActions.onSubmitSaveAgent(spec, id, version) },
        onSelectMapNode = { conversationMapStore.selectNode(it) },
        onCloseMap = { conversationMapStore.closeMap() },
        onCloseMapAnimationFinished = { conversationMapStore.clearAfterCloseAnimation() },
        initialMapCamera = conversationMapStore.cameraSnapshotFor(mapState.treeId),
        onMapCameraChange = { x, y, zoom -> conversationMapStore.updateCameraSnapshot(mapState.treeId, x, y, zoom) },
        onRequestForkFromMapNode = { node ->
            conversationMapStore.closeMap()
            onPendingForkChange(
                PendingForkDraft(
                    targetBranchId = node.branchId ?: chatState.branchId,
                    parentNodeId = node.id,
                    parentNo = null,
                    fromRoot = false,
                    text = "",
                    titleOverride = "从节点分叉",
                ),
            )
        },
        onDismissShareExport = {
            onShareExportOpenChange(false)
            draftStore.exitShareSelection()
        },
        onShareExportDarkThemeChange = { draftStore.setShareExportDarkTheme(it) },
        onDismissForkDialog = {
            if (!isForkSubmitting) onPendingForkChange(null)
        },
        onForkTextChange = { text ->
            if (!isForkSubmitting) draftStore.updatePendingForkText(text)
        },
        onRemoveForkAttachment = { attId ->
            if (!isForkSubmitting) draftStore.removePendingForkAttachment(attId)
        },
        onConfirmFork = {
            if (!isForkSubmitting) hostActions.onSubmitPendingFork(workMode)
        },
        onDismissDeleteBranch = { onPendingDeleteBranchIdChange(null) },
        onConfirmDeleteBranch = { branchId ->
            onPendingDeleteBranchIdChange(null)
            hostActions.onDeleteBranch(branchId)
        },
        envState = envState,
        lockEnv = lockEnv,
        defaultImageModelId = prefsState.serverSynced.defaultImageModel.takeIf { it.isNotBlank() },
        envCallbacks = SessionEnvironmentCallbacks(
            onMountMachine = { mid, online ->
                sessionPanelStore.mountMachine(chatState.branchId, mid, online, envState.sandboxes.isNotEmpty(), lockEnv)
            },
            onUnmountMachine = { mid ->
                val onlineIds = envState.pairedMachines.filter { it.online }.mapTo(HashSet()) { it.id }
                sessionPanelStore.unmountMachine(chatState.branchId, mid, onlineIds, lockEnv)
            },
            onMountWorld = { world ->
                sessionPanelStore.mountWorld(chatState.branchId, world, envState.sandboxes.isNotEmpty(), lockEnv)
            },
            onUnmountWorld = { wid ->
                val onlineIds = envState.pairedMachines.filter { it.online }.mapTo(HashSet()) { it.id }
                sessionPanelStore.unmountWorld(chatState.branchId, wid, onlineIds, lockEnv)
            },
            onFocusTarget = { target -> sessionPanelStore.switchFocus(chatState.branchId, target, lockEnv) },
            onToggleEnvironmentLock = { locked ->
                val bid = chatState.branchId
                if (!bid.isNullOrBlank()) sessionPanelStore.setBranchEnvLocked(bid, locked)
                onLockEnvChange(locked)
            },
        ),
        onUpdateSelection = { sel -> scope.launch { chatSessionStore.updateBranchAgentSelection(sel) } },
        onSelectDefaultImageModel = { modelId -> preferencesStore.updateDefaultImageModel(modelId) },
        onRequestForkBranch = { branchId ->
            val branchSummary = panelState.branches.firstOrNull { it.id == branchId }
                ?: mapState.branches.firstOrNull { it.id == branchId }
            if (branchId != chatState.branchId) {
                hostActions.onSelectBranch(branchId)
            }
            onPendingForkChange(
                buildBranchForkDraft(
                    branchId = branchId,
                    activeBranchId = chatState.branchId,
                    activeMessages = chatState.messages,
                    mapNodes = mapState.nodes,
                    branchSummary = branchSummary,
                ),
            )
        },
        onCompactBranch = { scope.launch { chatSessionStore.compactBranch() } },
        onStartShareSelection = if (hasConversation) {
            {
                val allVisibleIds = chatState.messages.filterNot { it.hidden }.mapTo(LinkedHashSet()) { it.id }
                draftStore.enterShareSelection(allVisibleIds)
            }
        } else {
            null
        },
        hostActions = hostActions,
    )
}
