package com.mochy.android.features.chat

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.Dp
import com.mochy.android.domain.auth.DeploymentCapabilities
import com.mochy.android.domain.chat.MochyToolNameCatalog
import com.mochy.android.domain.chat.RunPhase
import com.mochy.android.domain.chat.ToolCallStatus
import com.mochy.android.domain.session.AgentPreset
import com.mochy.android.domain.session.BranchAgentSelection
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.domain.session.resolveEffectiveAgentSelection
import com.mochy.android.features.chat.composer.ActiveComposerSheet
import com.mochy.android.features.chat.composer.ComposerBar
import com.mochy.android.features.chat.composer.ComposerOverlayHost
import com.mochy.android.features.chat.composer.resolveComposerModelLimits
import com.mochy.android.features.chat.composer.toDraftAttachment
import com.mochy.android.features.chat.share.ChatShareSelectionBar
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.media.rememberCameraCapturePicker
import com.mochy.android.shared.media.rememberDocumentPicker
import com.mochy.android.shared.media.rememberVisualMediaPicker
import com.mochy.android.stores.AgentCatalogStore
import com.mochy.android.stores.AgentCatalogUiState
import com.mochy.android.stores.ChatSessionStore
import com.mochy.android.stores.DraftStore
import com.mochy.android.stores.DraftUiState
import com.mochy.android.stores.SessionPanelStore
import com.mochy.android.stores.state.ChatSessionUiState
import com.mochy.android.stores.state.EnvironmentsUiState
import kotlinx.coroutines.launch

internal sealed interface WorkModeToggleResult {
    data class SwitchTo(
        val mode: WorkMode,
        val fallbackModel: ModelCatalogEntry? = null,
    ) : WorkModeToggleResult

    data object NoCompatibleAgentModel : WorkModeToggleResult
}

internal fun resolveWorkModeToggle(
    targetMode: WorkMode,
    draft: DraftUiState,
    models: List<ModelCatalogEntry>,
    agentPresets: List<AgentPreset>,
    activeSelection: BranchAgentSelection? = null,
): WorkModeToggleResult {
    if (targetMode != WorkMode.AGENT) {
        return WorkModeToggleResult.SwitchTo(mode = targetMode)
    }
    val resolved = resolveEffectiveAgentSelection(
        selectedAgentId = draft.selectedAgentId,
        selectedModelId = draft.selectedModelId,
        selectedThinkingTier = draft.thinkingLevel,
        activeSelection = activeSelection,
        agentPresets = agentPresets,
        models = models,
        fallbackToFirstEnabledModel = true,
    )
    val currentModel = resolved.resolvedModelId?.let { id -> models.firstOrNull { it.id == id } }
    if (currentModel == null) {
        if (models.isEmpty()) return WorkModeToggleResult.SwitchTo(mode = WorkMode.AGENT)
        val fallback = findFirstCompatibleAgentModel(models)
            ?: return WorkModeToggleResult.NoCompatibleAgentModel
        return WorkModeToggleResult.SwitchTo(mode = WorkMode.AGENT, fallbackModel = fallback)
    }
    if (currentModel.supportsAgentTools && !currentModel.outputsImage) {
        return WorkModeToggleResult.SwitchTo(mode = WorkMode.AGENT)
    }
    val fallback = findFirstCompatibleAgentModel(models)
        ?: return WorkModeToggleResult.NoCompatibleAgentModel
    return WorkModeToggleResult.SwitchTo(mode = WorkMode.AGENT, fallbackModel = fallback)
}

private fun findFirstCompatibleAgentModel(models: List<ModelCatalogEntry>): ModelCatalogEntry? =
    models.firstOrNull { it.enabled && it.supportsAgentTools && !it.outputsImage }
        ?: models.firstOrNull { it.supportsAgentTools && !it.outputsImage }

internal fun applyWorkModeToggle(
    targetMode: WorkMode,
    chatState: ChatSessionUiState,
    draftStore: DraftStore,
    catalogState: AgentCatalogUiState,
    chatSessionStore: ChatSessionStore,
    agentCatalogStore: AgentCatalogStore? = null,
) {
    val draft = draftStore.state.value
    when (
        val outcome = resolveWorkModeToggle(
            targetMode = targetMode,
            draft = draft,
            models = catalogState.models,
            agentPresets = catalogState.agentPresets,
            activeSelection = chatState.activeSelection,
        )
    ) {
        is WorkModeToggleResult.SwitchTo -> {
            val switchedModel = outcome.fallbackModel
            if (switchedModel != null) {
                draftStore.setResponder(modelId = switchedModel.id, agentId = null)
                agentCatalogStore?.loadRoutePlan(switchedModel.id, chatState.branchId, draft.thinkingLevel)
                chatSessionStore.showNotice("已切换到支持工具的模型：${switchedModel.name}")
            }
            draftStore.setWorkMode(outcome.mode)
        }
        WorkModeToggleResult.NoCompatibleAgentModel -> {
            draftStore.setWorkMode(WorkMode.CHAT)
            chatSessionStore.showNotice("当前没有支持工具调用的模型，无法切换到 Agent 模式")
        }
    }
}

@Composable
internal fun ChatBottomBarSlot(
    chatState: ChatSessionUiState,
    draftState: DraftUiState,
    catalogState: AgentCatalogUiState,
    envState: EnvironmentsUiState,
    capabilities: DeploymentCapabilities?,
    workMode: WorkMode,
    lockEnv: Boolean,
    focusedEnvironmentId: String? = draftState.selectedEnvironmentId,
    focusRequester: FocusRequester,
    activeComposerSheet: ActiveComposerSheet,
    onActiveComposerSheetChange: (ActiveComposerSheet) -> Unit,
    chatSessionStore: ChatSessionStore,
    draftStore: DraftStore,
    agentCatalogStore: AgentCatalogStore,
    hostActions: ChatScreenHostActions,
    onOpenShareExport: () -> Unit,
    onHeightMeasured: (Dp) -> Unit,
    sendResultSeq: Long = 0L,
    sendInFlight: Boolean = false,
    isBoundedTabletopLower: Boolean = false,
) {
    val density = LocalDensity.current
    val scope = rememberCoroutineScope()
    val tactile = LocalTactileEngine.current

    Box(
        modifier = Modifier
            .fillMaxWidth()
            .onSizeChanged { size ->
                if (size.height > 0) {
                    onHeightMeasured(with(density) { size.height.toDp() })
                }
            },
    ) {
        if (draftState.shareSelectionMode) {
            ChatShareSelectionBar(
                visible = true,
                selectedCount = draftState.selectedShareMessageIds.size,
                totalCount = chatState.messages.count { !it.hidden },
                isStreaming = chatState.isStreaming,
                onSelectAll = { selectAll ->
                    val ids = if (selectAll) {
                        chatState.messages.filterNot { it.hidden }.mapTo(LinkedHashSet()) { it.id }
                    } else {
                        emptySet()
                    }
                    draftStore.selectAllShareMessages(ids)
                },
                onCancel = { draftStore.exitShareSelection() },
                onGenerateShareImage = onOpenShareExport,
            )
        } else {
            val latestUsage = remember(chatState.aguiState.usage, chatState.messages) {
                chatState.aguiState.usage ?: chatState.messages.lastOrNull { it.usage != null }?.usage
            }
            val activeToolLabel = remember(chatState.runPhase, chatState.messages) {
                if (chatState.runPhase != RunPhase.RUNNING_TOOL) return@remember null
                val lastTools = chatState.messages.lastOrNull()?.toolCalls.orEmpty()
                val activeTool = lastTools.lastOrNull { it.status == ToolCallStatus.RUNNING }
                    ?: lastTools.lastOrNull()
                    ?: return@remember null
                val descriptor = MochyToolNameCatalog.describe(activeTool.toolName, activeTool.argumentsJson)
                if (descriptor.targetLabel.isNotBlank()) {
                    "${descriptor.verbLabel} ${descriptor.targetLabel}"
                } else {
                    descriptor.verbLabel
                }
            }
            ComposerBar(
                draft = draftState,
                queuedTurns = chatState.queuedTurns,
                models = catalogState.models,
                agentPresets = catalogState.agentPresets,
                sandboxes = envState.sandboxes,
                pairedMachines = envState.pairedMachines,
                workMode = workMode,
                isStreaming = chatState.isStreaming,
                activeSheet = activeComposerSheet,
                onActiveSheetChange = onActiveComposerSheetChange,
                focusRequester = focusRequester,
                activeSelection = chatState.activeSelection,
                branchId = chatState.branchId,
                runPhase = chatState.runPhase,
                isCompacting = chatState.aguiState.compacting,
                activeToolLabel = activeToolLabel,
                contextUsage = latestUsage,
                focusedEnvironmentId = focusedEnvironmentId,
                environmentLocked = lockEnv,
                pairingEnabled = capabilities?.machinesEnabled != false,
                sendEnabled = draftState.attachments.none { it.isUploading || it.uploadError != null },
                sendResultSeq = sendResultSeq,
                sendInFlight = sendInFlight,
                onTextChange = { draftStore.updateText(it) },
                onSend = { hostActions.onSendDraft(workMode, lockEnv) },
                onStopRun = { scope.launch { chatSessionStore.stopRun() } },
                onEnqueueTurn = { hostActions.onEnqueueDraft(workMode, lockEnv) },
                onUpdateQueuedDeliveryMode = { turnId, mode ->
                    scope.launch { chatSessionStore.updateQueuedTurnDelivery(turnId, mode) }
                },
                onWithdrawQueuedTurn = { turn ->
                    if (!canRecallQueuedTurn(turn)) {
                        chatSessionStore.showNotice("该排队消息含无法恢复的附件或空内容，已保留原记录")
                    } else {
                        hostActions.onRecallQueuedTurn(turn)
                    }
                },
                onAddAttachment = hostActions.onAddLocalAttachment,
                onRemoveAttachment = { draftStore.removeAttachment(it) },
                onRetryAttachmentUpload = { att -> hostActions.onRetryAttachmentUpload(att.id) },
                onRemoveSpaceRef = { draftStore.removeSpaceReference(it) },
                onClearQuote = { draftStore.setQuote(null) },
                onAttachmentError = { err -> chatSessionStore.showNotice(err) },
                onToggleWorkMode = { nextMode ->
                    applyWorkModeToggle(
                        targetMode = nextMode,
                        chatState = chatState,
                        draftStore = draftStore,
                        catalogState = catalogState,
                        chatSessionStore = chatSessionStore,
                        agentCatalogStore = agentCatalogStore,
                    )
                },
                isBoundedTabletopLower = isBoundedTabletopLower,
            )
        }
    }
}

@Composable
internal fun ChatComposerOverlaySlot(
    activeSheet: ActiveComposerSheet,
    chatState: ChatSessionUiState,
    draftState: DraftUiState,
    catalogState: AgentCatalogUiState,
    envState: EnvironmentsUiState,
    capabilities: DeploymentCapabilities?,
    workMode: WorkMode,
    lockEnv: Boolean,
    focusedEnvironmentId: String? = draftState.selectedEnvironmentId,
    chatSessionStore: ChatSessionStore,
    draftStore: DraftStore,
    sessionPanelStore: SessionPanelStore,
    agentCatalogStore: AgentCatalogStore,
    hostActions: ChatScreenHostActions,
    onWorkModeChange: (WorkMode) -> Unit,
    onLockEnvChange: (Boolean) -> Unit,
    onDismiss: () -> Unit,
) {
    val tactile = LocalTactileEngine.current
    val limits = remember(draftState, catalogState.models, catalogState.agentPresets, chatState.activeSelection) {
        resolveComposerModelLimits(draftState, catalogState.models, catalogState.agentPresets, chatState.activeSelection)
    }
    val reportError: (String) -> Unit = { err -> chatSessionStore.showNotice(err) }
    val photoPicker = rememberVisualMediaPicker(
        maxItems = limits.remainingImages.coerceAtLeast(1),
        onPicked = { picked -> picked.forEach { hostActions.onAddLocalAttachment(it.toDraftAttachment()) } },
        onError = reportError,
    )
    val cameraPicker = rememberCameraCapturePicker(
        onCaptured = { captured -> hostActions.onAddLocalAttachment(captured.toDraftAttachment()) },
        onError = reportError,
    )
    val documentPicker = rememberDocumentPicker(
        onPicked = { picked -> picked.forEach { hostActions.onAddLocalAttachment(it.toDraftAttachment()) } },
        onError = reportError,
    )

    ComposerOverlayHost(
        activeSheet = activeSheet,
        draft = draftState,
        workMode = workMode,
        models = catalogState.models,
        agentPresets = catalogState.agentPresets,
        sandboxes = envState.sandboxes,
        pairedMachines = envState.pairedMachines,
        activeModel = limits.activeModel,
        activeAgent = limits.activeAgent,
        effectiveModelId = limits.effectiveModelId,
        effectiveThinkingTier = limits.effectiveThinkingTier,
        maxImages = limits.maxImages,
        remainingImages = limits.remainingImages,
        routePlan = catalogState.routePlan,
        focusedEnvironmentId = focusedEnvironmentId,
        environmentLocked = lockEnv,
        pairingEnabled = capabilities?.machinesEnabled != false,
        cloudSpaceEnabled = capabilities?.showCloudSpaceTab != false,
        onSelectWorkMode = { nextMode ->
            tactile?.trigger(TactileBoundary.MODE_TOGGLE)
            onWorkModeChange(nextMode)
        },
        onToggleEnvironmentLock = { locked ->
            tactile?.trigger(TactileBoundary.MODE_TOGGLE)
            onLockEnvChange(locked)
        },
        onPickPhotos = { photoPicker.launch() },
        onCaptureCamera = { cameraPicker.launch() },
        onPickDocuments = { documentPicker.launch() },
        onPickCloudSpaceFile = hostActions.onPickCloudSpaceFile,
        onSelectModel = { model ->
            draftStore.setResponder(modelId = model.id, agentId = null)
            agentCatalogStore.loadRoutePlan(model.id, chatState.branchId, draftState.thinkingLevel)
        },
        onSelectAgent = { preset ->
            draftStore.setResponder(modelId = preset.spec.modelId, agentId = preset.id)
            onWorkModeChange(WorkMode.AGENT)
            if (chatState.branchId.isNullOrBlank()) {
                onLockEnvChange(preset.spec.locksEnvironmentByDefault)
            }
        },
        onSelectThinkingTier = { tier ->
            tactile?.trigger(TactileBoundary.THINKING_DETENT)
            draftStore.setThinkingLevel(tier)
        },
        onSelectEnvironment = { envId ->
            sessionPanelStore.selectQuickEnvironment(
                branchId = chatState.branchId,
                envId = envId,
                machines = envState.pairedMachines,
                sandboxes = envState.sandboxes,
                envLocked = lockEnv,
            )
        },
        onUpdateImageGenParams = { draftStore.setImageGenParams(it) },
        onRequestPairing = hostActions.onOpenPairingSheet,
        onDismiss = onDismiss,
    )
}
