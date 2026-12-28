package com.mochy.android.features.chat

import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.remember
import com.mochy.android.designsystem.brands.AvatarEntry
import com.mochy.android.designsystem.components.MochyConfirmDialog
import com.mochy.android.designsystem.symbols.AgentSymbolState
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.ConversationTreeNode
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.NEW_CONVERSATION_DRAFT_KEY
import com.mochy.android.domain.chat.RunPhase
import com.mochy.android.domain.session.AgentEnvironmentPolicy
import com.mochy.android.domain.session.AgentSpec
import com.mochy.android.domain.session.BranchAgentSelection
import com.mochy.android.domain.session.SessionPanelLayout
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.domain.session.resolveEffectiveAgentSelection
import com.mochy.android.features.chat.header.ChatHeaderNoticeItem
import com.mochy.android.features.chat.header.ChatNoticeTier
import com.mochy.android.features.chat.header.SessionCapsuleMountInfo
import com.mochy.android.features.chat.header.SessionCapsuleState
import com.mochy.android.features.chat.map.ConversationMapOverlay
import com.mochy.android.features.chat.panel.SaveAgentDialog
import com.mochy.android.features.chat.panel.SessionEnvironmentCallbacks
import com.mochy.android.features.chat.panel.SessionPanelSheet
import com.mochy.android.features.chat.panel.buildSessionPanelConfig
import com.mochy.android.features.chat.share.ChatShareExportSheet
import com.mochy.android.features.chat.transcript.MessageMenuAction
import com.mochy.android.stores.AgentCatalogUiState
import com.mochy.android.stores.ChatSessionStore
import com.mochy.android.stores.ConversationMapCameraSnapshot
import com.mochy.android.stores.ConversationMapUiState
import com.mochy.android.stores.DraftStore
import com.mochy.android.stores.DraftUiState
import com.mochy.android.stores.PendingForkDraft
import com.mochy.android.stores.PendingSaveAgentDraft
import com.mochy.android.stores.SessionPanelUiState
import com.mochy.android.stores.state.ChatSessionUiState
import com.mochy.android.stores.state.EnvironmentsUiState

@Immutable
internal data class ChatHeaderDerivedMeta(
    val fallbackTitle: String,
    val avatarEntries: List<AvatarEntry>,
    val agentSymbolState: AgentSymbolState,
    val capsuleState: SessionCapsuleState,
    val capsuleActiveCount: Int,
    val focusEnvName: String?,
    val mountInfo: SessionCapsuleMountInfo?,
    val notices: List<ChatHeaderNoticeItem>,
)

@Composable
internal fun ChatScreenOverlays(
    chatState: ChatSessionUiState,
    draftState: DraftUiState,
    mapState: ConversationMapUiState,
    panelState: SessionPanelUiState,
    catalogState: AgentCatalogUiState,
    panelLayout: SessionPanelLayout,
    workMode: WorkMode,
    isMapOpen: Boolean,
    isSaveAgentOpen: Boolean,
    isShareExportOpen: Boolean,
    pendingFork: PendingForkDraft?,
    isForkSubmitting: Boolean,
    pendingDeleteBranchId: String?,
    onDismissPanel: () -> Unit,
    onRefreshPanel: () -> Unit,
    onCancelBackgroundTask: (String) -> Unit,
    onPauseMonitor: (String) -> Unit,
    onResumeMonitor: (String) -> Unit,
    onDeleteMonitor: (String) -> Unit,
    onOpenSaveAgent: () -> Unit,
    onSaveAgentDraftChange: (PendingSaveAgentDraft) -> Unit,
    onDismissSaveAgent: () -> Unit,
    onSaveNewAgent: (AgentSpec) -> Unit,
    onUpdateExistingAgent: (id: String, version: Long, spec: AgentSpec) -> Unit,
    onSelectMapNode: (String?) -> Unit,
    onCloseMap: () -> Unit,
    onCloseMapAnimationFinished: () -> Unit,
    initialMapCamera: ConversationMapCameraSnapshot?,
    onMapCameraChange: (cameraX: Float, cameraY: Float, zoom: Float) -> Unit,
    onRequestForkFromMapNode: (ConversationTreeNode) -> Unit,
    onDismissShareExport: () -> Unit,
    onShareExportDarkThemeChange: (Boolean) -> Unit,
    onDismissForkDialog: () -> Unit,
    onForkTextChange: (String) -> Unit,
    onRemoveForkAttachment: (String) -> Unit,
    onConfirmFork: () -> Unit,
    onDismissDeleteBranch: () -> Unit,
    onConfirmDeleteBranch: (String) -> Unit,
    hostActions: ChatScreenHostActions,
    envState: EnvironmentsUiState = EnvironmentsUiState(),
    lockEnv: Boolean = false,
    defaultImageModelId: String? = null,
    envCallbacks: SessionEnvironmentCallbacks = SessionEnvironmentCallbacks(),
    onUpdateSelection: (BranchAgentSelection) -> Unit = {},
    onSelectDefaultImageModel: (String?) -> Unit = {},
    onRequestForkBranch: (String) -> Unit = {},
    onCompactBranch: () -> Unit = {},
    onStartShareSelection: (() -> Unit)? = null,
) {
    val panelConfig = remember(chatState, panelState, draftState, catalogState, envState, workMode, lockEnv, defaultImageModelId) {
        buildSessionPanelConfig(chatState, draftState, catalogState, envState, workMode, lockEnv, defaultImageModelId, panelState)
    }
    SessionPanelSheet(
        visible = panelState.isOpen,
        layout = panelLayout,
        panelState = panelState,
        activeBranchId = chatState.branchId,
        onDismiss = onDismissPanel,
        onRefresh = onRefreshPanel,
        onSwitchBranch = hostActions.onSelectBranch,
        onForkBranch = { branchId -> onDismissPanel(); onRequestForkBranch(branchId) },
        onOpenSubagent = hostActions.onSelectBranch,
        onCancelBackgroundTask = onCancelBackgroundTask,
        onOpenFilePreview = { f -> hostActions.onOpenFilePreview(f.path, f.name, f) },
        onPauseMonitor = onPauseMonitor,
        onResumeMonitor = onResumeMonitor,
        onDeleteMonitor = onDeleteMonitor,
        onSaveAsAgent = onOpenSaveAgent,
        config = panelConfig,
        envCallbacks = envCallbacks,
        onOpenPairing = hostActions.onOpenPairingSheet,
        onUpdateSelection = onUpdateSelection,
        onSelectDefaultImageModel = onSelectDefaultImageModel,
        onCompactBranch = onCompactBranch,
        onStartShareSelection = onStartShareSelection,
    )

    val saveAgentDraft = draftState.pendingSaveAgentDraft
    val resolvedSelection = remember(saveAgentDraft, draftState, chatState.activeSelection, catalogState) {
        resolveEffectiveAgentSelection(
            selectedAgentId = draftState.selectedAgentId,
            selectedModelId = draftState.selectedModelId,
            selectedThinkingTier = draftState.thinkingLevel,
            activeSelection = chatState.activeSelection,
            agentPresets = catalogState.agentPresets,
            models = catalogState.models,
            fallbackToFirstEnabledModel = true,
            fallbackThinkingTier = "auto",
            overrideTargetAgentId = saveAgentDraft?.targetPresetId,
            overrideModelId = saveAgentDraft?.modelId,
        )
    }
    val existingPreset = resolvedSelection.preset
    val resolvedModelId = resolvedSelection.resolvedModelId.orEmpty()
    val modelDisplayName = remember(catalogState.models, resolvedModelId) {
        catalogState.models.firstOrNull { it.id == resolvedModelId }?.name ?: resolvedModelId
    }
    val effectiveLockEnv = lockEnv ||
        (existingPreset != null && existingPreset.spec.envPolicy != AgentEnvironmentPolicy.DEFAULT)
    val baseAgentSpec = remember(saveAgentDraft, existingPreset, resolvedSelection, chatState.branchTitle, effectiveLockEnv) {
        buildEffectiveSaveAgentSpec(
            draft = saveAgentDraft,
            existingPreset = existingPreset,
            fallbackTitle = chatState.branchTitle,
            resolvedModelId = resolvedModelId,
            sessionThinkingLevel = resolvedSelection.resolvedThinkingTier,
            sessionTools = resolvedSelection.matchingSelection?.tools,
            sessionSkills = resolvedSelection.matchingSelection?.skills,
            lockEnv = effectiveLockEnv,
        )
    }

    SaveAgentDialog(
        visible = isSaveAgentOpen,
        baseSpec = baseAgentSpec,
        modelDisplayName = modelDisplayName,
        existingPreset = existingPreset,
        onSaveNew = onSaveNewAgent,
        onUpdateExisting = onUpdateExistingAgent,
        onDismiss = onDismissSaveAgent,
        draft = saveAgentDraft,
        onDraftChange = onSaveAgentDraftChange,
    )

    ConversationMapOverlay(
        visible = isMapOpen,
        mapState = mapState,
        onSelectNode = onSelectMapNode,
        onSwitchToBranch = { branchId, _ ->
            onCloseMap()
            hostActions.onSelectBranch(branchId)
        },
        onForkFromNode = onRequestForkFromMapNode,
        onClose = onCloseMap,
        initialCamera = initialMapCamera,
        onCameraChange = onMapCameraChange,
        onCloseAnimationFinished = onCloseMapAnimationFinished,
    )

    val selectedShareMessages = remember(chatState.messages, draftState.selectedShareMessageIds) {
        chatState.messages.filter { !it.hidden && it.id in draftState.selectedShareMessageIds }
    }
    val shareBranchKey = chatState.branchId?.takeIf { it.isNotBlank() } ?: NEW_CONVERSATION_DRAFT_KEY
    ChatShareExportSheet(
        visible = isShareExportOpen,
        conversationTitle = chatState.branchTitle.ifBlank { "Mochy 对话" },
        selectedMessages = selectedShareMessages,
        exportDarkTheme = draftState.shareExportDarkTheme,
        onExportDarkThemeChange = onShareExportDarkThemeChange,
        shareExportState = draftState.shareExportState,
        onRequestRender = { renderKey, req -> hostActions.onRenderShareExport(shareBranchKey, renderKey, req) },
        onSaveToGallery = { renderKey, bytes, fileName -> hostActions.onSaveShareExportToGallery(shareBranchKey, renderKey, bytes, fileName) },
        onCopyImage = { renderKey, bytes, fileName -> hostActions.onCopyShareExportImage(shareBranchKey, renderKey, bytes, fileName) },
        onSystemShareImage = { renderKey, bytes, fileName -> hostActions.onSystemShareExportImage(shareBranchKey, renderKey, bytes, fileName) },
        onDismiss = onDismissShareExport,
    )

    ChatForkDialog(
        pendingFork = pendingFork,
        isSubmitting = isForkSubmitting,
        onTextChange = onForkTextChange,
        onRemoveAttachment = onRemoveForkAttachment,
        onConfirm = onConfirmFork,
        onDismiss = onDismissForkDialog,
    )

    MochyConfirmDialog(
        visible = pendingDeleteBranchId != null,
        title = "删除此分支？",
        body = "删除后将返回对话列表并永久移除该分支历史。",
        confirmLabel = "删除",
        isDanger = true,
        onConfirm = {
            val branchId = pendingDeleteBranchId ?: return@MochyConfirmDialog
            onConfirmDeleteBranch(branchId)
        },
        onDismissRequest = onDismissDeleteBranch,
    )
}

internal fun resolveToolSourceCallForMenuAction(
    message: ChatMessage,
    preferredToolCallId: String? = null,
): MessagePart.ToolUse? {
    val targetId = preferredToolCallId?.trim()?.takeIf { it.isNotEmpty() }
    if (targetId != null) {
        message.toolCalls.firstOrNull { it.toolCallId == targetId }?.let { return it }
    }
    return message.toolCalls.firstOrNull()
}

internal fun handleMessageMenuAction(
    action: MessageMenuAction,
    message: ChatMessage,
    workMode: WorkMode,
    toolOutputsByCallId: Map<String, MessagePart.ToolOutput>,
    chatSessionStore: ChatSessionStore,
    draftStore: DraftStore,
    hostActions: ChatScreenHostActions,
    onCopyText: (String) -> Unit,
    onRequestForkDialog: (PendingForkDraft) -> Unit,
    onRequestDeleteBranch: (String) -> Unit,
    preferredToolCallId: String? = null,
) {
    when (action) {
        MessageMenuAction.COPY -> {
            if (message.plainText.isNotBlank()) onCopyText(message.plainText)
        }
        MessageMenuAction.COPY_SELECTION -> Unit // Handled directly inside ChatTranscriptList via SelectionContainer.
        MessageMenuAction.QUOTE -> {
            val preview = message.plainText.trim().take(180)
                .ifBlank { if (message.parts.any { it is MessagePart.ImageAttachment }) "[图片]" else "" }
            if (preview.isNotEmpty()) draftStore.setQuote(preview)
        }
        MessageMenuAction.EDIT_AND_FORK -> {
            val chatSnapshot = chatSessionStore.state.value
            onRequestForkDialog(
                buildEditAndForkDraft(
                    message = message,
                    activeBranchId = chatSnapshot.branchId,
                    branchMessages = chatSnapshot.messages,
                ),
            )
        }
        MessageMenuAction.REGENERATE -> hostActions.onRegenerateMessage(message, workMode)
        MessageMenuAction.BRANCH_FROM_HERE -> {
            val seqNo = message.seqNo.takeIf { it > 0L }
            val nodeId = if (seqNo == null) message.id.takeIf { it.isNotBlank() } else null
            onRequestForkDialog(
                PendingForkDraft(
                    targetBranchId = chatSessionStore.state.value.branchId ?: message.branchId,
                    parentNodeId = nodeId,
                    parentNo = seqNo,
                    fromRoot = seqNo == null && nodeId == null,
                    text = "",
                    titleOverride = "从此分叉",
                ),
            )
        }
        MessageMenuAction.MULTI_SELECT_SHARE -> {
            draftStore.enterShareSelection(setOf(message.id))
        }
        MessageMenuAction.OPEN_TOOL_SOURCE -> {
            val targetTool = resolveToolSourceCallForMenuAction(message, preferredToolCallId) ?: return
            hostActions.onOpenToolSource(targetTool, toolOutputsByCallId[targetTool.toolCallId])
        }
        MessageMenuAction.DELETE -> {
            val branchId = chatSessionStore.state.value.branchId ?: message.branchId
            if (branchId.isNotBlank()) onRequestDeleteBranch(branchId)
        }
    }
}

internal fun deriveChatHeaderMeta(
    chatState: ChatSessionUiState,
    panelState: SessionPanelUiState,
    draftState: DraftUiState,
    catalogState: AgentCatalogUiState,
    envState: EnvironmentsUiState,
    workMode: WorkMode,
    lockEnv: Boolean,
): ChatHeaderDerivedMeta {
    val activeModelId = draftState.selectedModelId
        ?: chatState.activeSelection?.modelId
        ?: chatState.messages.lastOrNull { !it.modelId.isNullOrBlank() }?.modelId
    val activeModelName = catalogState.models.firstOrNull { it.id == activeModelId }?.name
    val isAgent = workMode == WorkMode.AGENT || draftState.selectedAgentId != null
    val avatarEntries = if (!activeModelId.isNullOrBlank() || isAgent) {
        listOf(
            AvatarEntry(
                kind = if (isAgent) AvatarEntry.Kind.AGENT else AvatarEntry.Kind.MODEL,
                modelId = activeModelId,
                displayName = activeModelName,
            ),
        )
    } else {
        emptyList()
    }

    val hasWaitingPrompt = chatState.pendingQuestions.any { it.isPending } ||
        chatState.pendingGates.any { it.isPending }
    val agentState = when {
        hasWaitingPrompt || chatState.runPhase == RunPhase.WAITING_QUESTION -> AgentSymbolState.WAITING
        chatState.runPhase == RunPhase.FAILED -> AgentSymbolState.FAILED
        chatState.isStreaming || chatState.runPhase.isActive -> AgentSymbolState.WORKING
        chatState.runPhase == RunPhase.SUCCEEDED -> AgentSymbolState.DONE
        else -> AgentSymbolState.REST
    }

    val activePanelCount = panelState.subagents.count { it.isActivelyRunning() } +
        panelState.backgroundTasks.count { it.isRunning }
    val capsuleState = when {
        hasWaitingPrompt -> SessionCapsuleState.WaitingQuestion
        chatState.isStreaming || activePanelCount > 0 -> SessionCapsuleState.Running
        chatState.runPhase == RunPhase.SUCCEEDED -> SessionCapsuleState.Completed
        else -> SessionCapsuleState.Idle
    }

    val effectiveEnv = panelState.effectiveEnvironment(chatState.branchId, lockEnv)
    val effectiveLockEnv = if (!chatState.branchId.isNullOrBlank()) effectiveEnv.envLocked else lockEnv
    val focusMachine = effectiveEnv.focusMachineId?.let { mid -> envState.pairedMachines.firstOrNull { it.id == mid } }
    val focusWorldId = effectiveEnv.focusWorldId
    val focusSandbox = focusWorldId?.let { wid -> envState.sandboxes.firstOrNull { it.id == wid } }
    val focusWorldName = focusWorldId?.let { wid ->
        effectiveEnv.mountedWorlds.firstOrNull { it.worldId == wid }?.name?.takeIf { it.isNotBlank() }
            ?: (effectiveEnv.focus as? com.mochy.android.domain.workspace.BranchFocusTarget.Sandbox)?.name?.takeIf { it.isNotBlank() }
            ?: focusSandbox?.effectiveDisplayName
    }
    val focusEnvName = focusMachine?.effectiveDisplayName ?: effectiveEnv.focusMachineId ?: focusWorldName
    val mountInfo = effectiveEnv.focusMachineId?.let { mid ->
        SessionCapsuleMountInfo(
            label = focusMachine?.effectiveDisplayName ?: mid,
            online = focusMachine?.online != false,
        )
    }

    val notices = buildList {
        chatState.errorMessage?.takeIf { it.isNotBlank() }?.let { err ->
            add(ChatHeaderNoticeItem(id = "err", message = err, tier = ChatNoticeTier.Error))
        }
        if (hasWaitingPrompt) {
            add(ChatHeaderNoticeItem(id = "wait", message = "Agent 正在等待你的确认或回复", tier = ChatNoticeTier.Waiting))
        }
        chatState.noticeBanner?.takeIf { it.isNotBlank() }?.let { banner ->
            add(ChatHeaderNoticeItem(id = "info", message = banner, tier = ChatNoticeTier.Info))
        }
    }

    return ChatHeaderDerivedMeta(
        fallbackTitle = if (chatState.messages.isEmpty()) "新对话" else "对话",
        avatarEntries = avatarEntries,
        agentSymbolState = agentState,
        capsuleState = capsuleState,
        capsuleActiveCount = activePanelCount,
        focusEnvName = if (effectiveLockEnv) (focusEnvName ?: "独立沙箱") else focusEnvName,
        mountInfo = mountInfo,
        notices = notices,
    )
}
