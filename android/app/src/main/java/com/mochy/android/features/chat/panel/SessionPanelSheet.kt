package com.mochy.android.features.chat.panel

import androidx.compose.animation.animateContentSize
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochySheetScaffold
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.MochyTextLink
import com.mochy.android.designsystem.tokens.EscapePriority
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.designsystem.tokens.LocalMochyEscapeRegistrar
import com.mochy.android.designsystem.tokens.LocalMochyIsImeComposing
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.BackgroundTaskRecord
import com.mochy.android.domain.session.BranchAgentSelection
import com.mochy.android.domain.session.SessionPanelLayout
import com.mochy.android.domain.workspace.RemoteFileEntry
import com.mochy.android.shared.navigation.MochyPredictiveBackHandler
import com.mochy.android.shared.navigation.PredictiveBackVisualState
import com.mochy.android.shared.navigation.mochyPredictiveBackTransform
import com.mochy.android.stores.SessionPanelUiState

/**
 * Dual-mode Layer-3 session panel supporting BOTH [SessionPanelLayout.TILES] (2-column compact
 * tile grid with drill-down subpages) and [SessionPanelLayout.DRAWER] (tabbed vertical drawer list),
 * driven by `DisplayPreferences.sessionPanelLayout` (`PNL-01`..`PNL-10`).
 */
@Composable
fun SessionPanelSheet(
    visible: Boolean,
    layout: SessionPanelLayout,
    panelState: SessionPanelUiState,
    activeBranchId: String?,
    onDismiss: () -> Unit,
    onRefresh: () -> Unit,
    onSwitchBranch: (String) -> Unit,
    onForkBranch: (String) -> Unit,
    onOpenSubagent: (String) -> Unit,
    onCancelBackgroundTask: (String) -> Unit,
    onOpenFilePreview: (RemoteFileEntry) -> Unit,
    onPauseMonitor: (String) -> Unit,
    onResumeMonitor: (String) -> Unit,
    onDeleteMonitor: (String) -> Unit,
    onSaveAsAgent: () -> Unit,
    modifier: Modifier = Modifier,
    config: SessionPanelConfig = SessionPanelConfig(),
    onSelectEnvironment: (String?) -> Unit = {},
    onToggleEnvironmentLock: (Boolean) -> Unit = {},
    onOpenPairing: () -> Unit = {},
    onUpdateSelection: (BranchAgentSelection) -> Unit = {},
    onSelectDefaultImageModel: (String?) -> Unit = {},
    onCompactBranch: () -> Unit = {},
    onStartShareSelection: (() -> Unit)? = null,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val metrics = LocalMochyAdaptiveMetrics.current
    val escapeRegistrar = LocalMochyEscapeRegistrar.current
    val isImeComposing = LocalMochyIsImeComposing.current
    val useRegularSideDrawer = metrics.isRegularShell && layout == SessionPanelLayout.DRAWER
    val sheetMaxWidth = if (layout == SessionPanelLayout.TILES) 520.dp else 560.dp
    val currentOnDismiss by rememberUpdatedState(onDismiss)
    val currentIsImeComposing by rememberUpdatedState(isImeComposing)

    DisposableEffect(visible, useRegularSideDrawer, escapeRegistrar) {
        if (!visible || !useRegularSideDrawer || escapeRegistrar == null) {
            onDispose {}
        } else {
            val unregister = escapeRegistrar.register(EscapePriority.SHEET) {
                if (currentIsImeComposing) false else { currentOnDismiss(); true }
            }
            onDispose { unregister() }
        }
    }

    var drilldownSection by remember { mutableStateOf<SessionPanelSection?>(null) }
    var activeDrawerTab by remember { mutableStateOf(SessionPanelSection.Environment) }
    var backVisual by remember { mutableStateOf(PredictiveBackVisualState()) }
    var localSelectionOverride by remember(config.activeSelection, config.resolvedAgentId) { mutableStateOf<BranchAgentSelection?>(null) }
    val effectiveSelection = localSelectionOverride ?: config.activeSelection
    val enabledToolIds = remember(effectiveSelection, config.fallbackToolIds) {
        effectiveSelection?.tools?.toSet() ?: config.fallbackToolIds
    }
    val enabledSkillKeys = remember(effectiveSelection, config.fallbackSkillKeys) {
        effectiveSelection?.skills?.toSet() ?: config.fallbackSkillKeys
    }

    LaunchedEffect(visible) {
        if (!visible) {
            drilldownSection = null
            backVisual = PredictiveBackVisualState()
        }
    }

    MochyPredictiveBackHandler(
        enabled = visible && useRegularSideDrawer,
        onBackCompleted = {
            if (layout == SessionPanelLayout.TILES && drilldownSection != null) {
                drilldownSection = null
            } else {
                onDismiss()
            }
        },
        onProgressChanged = { backVisual = it },
    )

    val taskItems = panelState.backgroundTasks
    val runningSubagents = remember(panelState.subagents) { panelState.subagents.count { it.isActivelyRunning() } }
    val runningTasks = remember(taskItems) { taskItems.count { it.isRunning } }
    val activeMonitors = remember(panelState.monitors) { panelState.monitors.count { it.active } }

    fun updateSelection(transform: (BranchAgentSelection) -> BranchAgentSelection) {
        val boundPresetId = config.resolvedAgentId?.takeIf { it.isNotBlank() } ?: return
        val base = effectiveSelection ?: BranchAgentSelection(
            mode = config.workMode,
            agentId = boundPresetId,
            modelId = config.resolvedModelId,
            thinkingTier = config.resolvedThinkingTier,
            tools = null,
            skills = null,
        )
        val updated = transform(base).copy(agentId = boundPresetId, hasUnsavedOverrides = true)
        localSelectionOverride = updated
        onUpdateSelection(updated)
    }

    val panelContent: @Composable ColumnScope.(expandVertically: Boolean) -> Unit = { expandVertically ->
        val currentDrilldown = drilldownSection
        SessionPanelHeaderRow(
            title = if (layout == SessionPanelLayout.TILES && currentDrilldown != null) currentDrilldown.titleZh else "会话面板",
            showBack = layout == SessionPanelLayout.TILES && currentDrilldown != null,
            isLoading = panelState.isLoading,
            onBack = { drilldownSection = null },
            onRefresh = onRefresh,
            onDismiss = onDismiss,
        )
        if (!panelState.errorMessage.isNullOrBlank()) {
            MochyText(text = panelState.errorMessage, style = typography.caption, color = tokens.dangerInk)
        }
        if (layout == SessionPanelLayout.DRAWER) {
            DrawerTabStrip(
                selectedTab = activeDrawerTab,
                enabledToolCount = enabledToolIds.size,
                enabledSkillCount = enabledSkillKeys.size,
                branchCount = panelState.branches.size,
                subagentCount = panelState.subagents.size,
                taskCount = runningTasks,
                fileCount = panelState.workspaceFiles.size,
                monitorCount = activeMonitors,
                onSelectTab = { activeDrawerTab = it },
            )
        }
        val scrollModifier = if (expandVertically) {
            Modifier.fillMaxWidth().weight(1f, fill = true).verticalScroll(rememberScrollState())
        } else {
            Modifier.fillMaxWidth().weight(1f, fill = false).heightIn(max = 420.dp).verticalScroll(rememberScrollState())
        }
        Column(modifier = scrollModifier, verticalArrangement = Arrangement.spacedBy(8.dp)) {
            if (layout == SessionPanelLayout.TILES && drilldownSection == null) {
                SessionPanelTilesOverview(
                    config = config,
                    enabledToolCount = enabledToolIds.size,
                    enabledSkillCount = enabledSkillKeys.size,
                    branchCount = panelState.branches.size,
                    runningSubagentCount = runningSubagents,
                    totalSubagentCount = panelState.subagents.size,
                    runningTaskCount = runningTasks,
                    totalTaskCount = taskItems.size,
                    fileCount = panelState.workspaceFiles.size,
                    activeMonitorCount = activeMonitors,
                    onSelectSection = { drilldownSection = it },
                    onToggleEnvironmentLock = onToggleEnvironmentLock,
                )
            } else {
                val activeSection = if (layout == SessionPanelLayout.TILES) {
                    drilldownSection ?: SessionPanelSection.Environment
                } else {
                    activeDrawerTab
                }
                SessionPanelSectionBody(
                    section = activeSection,
                    config = config,
                    enabledToolIds = enabledToolIds,
                    enabledSkillKeys = enabledSkillKeys,
                    panelState = panelState,
                    taskItems = taskItems,
                    activeBranchId = activeBranchId,
                    onSelectEnvironment = onSelectEnvironment,
                    onToggleEnvironmentLock = onToggleEnvironmentLock,
                    onOpenPairing = { onDismiss(); onOpenPairing() },
                    onToggleTool = { toolId, enabled ->
                        updateSelection { sel ->
                            val next = (sel.tools?.toMutableSet() ?: enabledToolIds.toMutableSet()).apply {
                                if (enabled) add(toolId) else remove(toolId)
                            }
                            sel.copy(tools = next.toList())
                        }
                    },
                    onToggleSkill = { skillKey, enabled ->
                        updateSelection { sel ->
                            val next = (sel.skills?.toMutableSet() ?: enabledSkillKeys.toMutableSet()).apply {
                                if (enabled) add(skillKey) else remove(skillKey)
                            }
                            sel.copy(skills = next.toList())
                        }
                    },
                    onSelectDefaultImageModel = onSelectDefaultImageModel,
                    onCompactBranch = { onDismiss(); onCompactBranch() },
                    onSwitchBranch = { id -> onDismiss(); onSwitchBranch(id) },
                    onForkBranch = { id -> onDismiss(); onForkBranch(id) },
                    onOpenSubagent = { id -> onDismiss(); onOpenSubagent(id) },
                    onCancelTask = onCancelBackgroundTask,
                    onOpenFilePreview = { file -> onDismiss(); onOpenFilePreview(file) },
                    onPauseMonitor = onPauseMonitor,
                    onResumeMonitor = onResumeMonitor,
                    onDeleteMonitor = onDeleteMonitor,
                )
            }
        }
        Box(modifier = Modifier.fillMaxWidth().height(1.dp).background(tokens.edge))
        Row(
            modifier = Modifier.fillMaxWidth().padding(bottom = 4.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Row(
                horizontalArrangement = Arrangement.spacedBy(12.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyTextLink(text = "刷新资源", onClick = onRefresh, enabled = !panelState.isLoading)
                if (onStartShareSelection != null) {
                    MochyTextLink(
                        text = "分享对话",
                        onClick = {
                            onDismiss()
                            onStartShareSelection()
                        },
                    )
                }
            }
            MochyButton(text = "保存为 Agent", onClick = onSaveAsAgent, variant = MochyButtonVariant.Quiet, size = MochyButtonSize.Sm)
        }
    }

    if (useRegularSideDrawer) {
        SessionPanelSideDrawerHost(
            visible = visible,
            backVisual = backVisual,
            onDismiss = onDismiss,
            modifier = modifier,
        ) {
            panelContent(true)
        }
    } else {
        val subpageBackHandler: (() -> Unit)? = if (layout == SessionPanelLayout.TILES && drilldownSection != null) {
            { drilldownSection = null }
        } else {
            null
        }
        MochySheetScaffold(
            visible = visible,
            onDismissRequest = onDismiss,
            onBackRequest = subpageBackHandler,
            modifier = modifier,
            sheetTitle = "会话面板",
            maxWidth = sheetMaxWidth,
        ) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .animateContentSize(MochyMotion.layoutSpec(reducedMotion))
                    .padding(horizontal = 14.dp, vertical = 8.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) { panelContent(false) }
        }
    }
}

@Composable
private fun SessionPanelSectionBody(
    section: SessionPanelSection,
    config: SessionPanelConfig,
    enabledToolIds: Set<String>,
    enabledSkillKeys: Set<String>,
    panelState: SessionPanelUiState,
    taskItems: List<BackgroundTaskRecord>,
    activeBranchId: String?,
    onSelectEnvironment: (String?) -> Unit,
    onToggleEnvironmentLock: (Boolean) -> Unit,
    onOpenPairing: () -> Unit,
    onToggleTool: (String, Boolean) -> Unit,
    onToggleSkill: (String, Boolean) -> Unit,
    onSelectDefaultImageModel: (String?) -> Unit,
    onCompactBranch: () -> Unit,
    onSwitchBranch: (String) -> Unit,
    onForkBranch: (String) -> Unit,
    onOpenSubagent: (String) -> Unit,
    onCancelTask: (String) -> Unit,
    onOpenFilePreview: (RemoteFileEntry) -> Unit,
    onPauseMonitor: (String) -> Unit,
    onResumeMonitor: (String) -> Unit,
    onDeleteMonitor: (String) -> Unit,
) {
    when (section) {
        SessionPanelSection.Environment -> SessionEnvironmentSection(
            sandboxes = config.sandboxes,
            pairedMachines = config.pairedMachines,
            selectedEnvironmentId = config.selectedEnvironmentId,
            isEnvironmentLocked = config.isEnvironmentLocked,
            workMode = config.workMode,
            pairingEnabled = config.pairingEnabled,
            isMutating = config.isEnvironmentBusy,
            errorMessage = config.environmentError,
            onSelectEnvironment = onSelectEnvironment,
            onToggleEnvironmentLock = onToggleEnvironmentLock,
            onOpenPairing = onOpenPairing,
        )
        SessionPanelSection.Capabilities -> SessionCapabilitiesSection(
            toolCapabilities = config.toolCapabilities,
            enabledToolIds = enabledToolIds,
            models = config.models,
            defaultImageModelId = config.defaultImageModelId,
            workMode = config.workMode,
            hasBoundPreset = !config.resolvedAgentId.isNullOrBlank(),
            isSavingImageModel = false,
            imageModelError = null,
            onToggleTool = onToggleTool,
            onSelectDefaultImageModel = onSelectDefaultImageModel,
        )
        SessionPanelSection.Skills -> SessionSkillsSection(
            skills = config.skills,
            enabledSkillKeys = enabledSkillKeys,
            workMode = config.workMode,
            hasBoundPreset = !config.resolvedAgentId.isNullOrBlank(),
            onToggleSkill = onToggleSkill,
        )
        SessionPanelSection.Usage -> UsageDetailsSection(
            usage = config.pathUsage,
            hasRealBranch = config.hasRealBranch,
            hasAssistantReply = config.hasAssistantReply,
            isStreaming = config.isStreaming,
            isCompacting = config.isCompacting,
            isImageOnlyModel = config.isImageOnlyModel,
            onCompactBranch = onCompactBranch,
        )
        SessionPanelSection.Branches -> SessionBranchesSection(panelState.branches, activeBranchId, onSwitchBranch, onForkBranch)
        SessionPanelSection.Subagents -> SessionSubagentsSection(panelState.subagents, onOpenSubagent)
        SessionPanelSection.Tasks -> SessionTasksSection(taskItems, onCancelTask)
        SessionPanelSection.Files -> SessionFilesSection(panelState.workspaceFiles, onOpenFilePreview)
        SessionPanelSection.Monitors -> SessionMonitorsSection(panelState.monitors, onPauseMonitor, onResumeMonitor, onDeleteMonitor)
    }
}
