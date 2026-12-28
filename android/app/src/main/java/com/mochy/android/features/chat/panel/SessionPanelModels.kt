package com.mochy.android.features.chat.panel

import androidx.compose.runtime.Immutable
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.domain.chat.MessageRole
import com.mochy.android.domain.session.BranchAgentSelection
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.domain.session.SkillDescriptor
import com.mochy.android.domain.session.ToolCapabilityDescriptor
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.domain.session.resolveEffectiveAgentSelection
import com.mochy.android.domain.workspace.BranchEnvironmentState
import com.mochy.android.domain.workspace.BranchFocusTarget
import com.mochy.android.domain.workspace.BranchWorldMount
import com.mochy.android.domain.workspace.PairedMachine
import com.mochy.android.domain.workspace.SandboxEnvironment
import com.mochy.android.stores.AgentCatalogUiState
import com.mochy.android.stores.DraftUiState
import com.mochy.android.stores.SessionPanelUiState
import com.mochy.android.stores.state.ChatSessionUiState
import com.mochy.android.stores.state.EnvironmentsUiState
import java.util.Locale

/**
 * Interactive section categories inside `SessionPanelSheet` for both `TILES` drill-down
 * and `DRAWER` tabbed list navigation (`PNL-01`..`PNL-10`).
 */
enum class SessionPanelSection(
    val titleZh: String,
    val icon: MochyIconName,
) {
    Environment(titleZh = "环境", icon = MochyIconName.Laptop),
    Capabilities(titleZh = "能力", icon = MochyIconName.SlidersHorizontal),
    Skills(titleZh = "Skills", icon = MochyIconName.Layers),
    Usage(titleZh = "上下文", icon = MochyIconName.BarChart3),
    Branches(titleZh = "分支", icon = MochyIconName.GitBranch),
    Subagents(titleZh = "子 Agent", icon = MochyIconName.Workflow),
    Tasks(titleZh = "后台任务", icon = MochyIconName.TerminalSquare),
    Files(titleZh = "文件", icon = MochyIconName.Folder),
    Monitors(titleZh = "Monitor", icon = MochyIconName.Eye),
}

/**
 * Aggregated live session configuration passed into `SessionPanelSheet` for environment mounts,
 * lock state, tool capabilities, skills, default image model, and branch path token usage.
 */
@Immutable
data class SessionEnvironmentCallbacks(
    val onMountMachine: (machineId: String, online: Boolean) -> Unit = { _, _ -> },
    val onUnmountMachine: (String) -> Unit = {},
    val onMountWorld: (BranchWorldMount) -> Unit = {},
    val onUnmountWorld: (String) -> Unit = {},
    val onFocusTarget: (BranchFocusTarget) -> Unit = {},
    val onToggleEnvironmentLock: (Boolean) -> Unit = {},
)

@Immutable
data class SessionPanelConfig(
    val workMode: WorkMode = WorkMode.AGENT,
    val sandboxes: List<SandboxEnvironment> = emptyList(),
    val pairedMachines: List<PairedMachine> = emptyList(),
    val branchEnv: BranchEnvironmentState = BranchEnvironmentState(),
    val hasSandbox: Boolean = false,
    val isEnvironmentLocked: Boolean = false,
    val pairingEnabled: Boolean = true,
    val isEnvironmentBusy: Boolean = false,
    val environmentError: String? = null,
    val toolCapabilities: List<ToolCapabilityDescriptor> = emptyList(),
    val skills: List<SkillDescriptor> = emptyList(),
    val models: List<ModelCatalogEntry> = emptyList(),
    val defaultImageModelId: String? = null,
    val activeSelection: BranchAgentSelection? = null,
    val resolvedModelId: String = "",
    val resolvedAgentId: String? = null,
    val resolvedThinkingTier: String = "auto",
    val fallbackToolIds: Set<String> = emptySet(),
    val fallbackSkillKeys: Set<String> = emptySet(),
    val pathUsage: BranchPathUsage = BranchPathUsage(),
    val hasRealBranch: Boolean = false,
    val hasAssistantReply: Boolean = false,
    val isStreaming: Boolean = false,
    val isCompacting: Boolean = false,
    val isImageOnlyModel: Boolean = false,
)

/**
 * Projects live chat, draft, catalog, and environment states into [SessionPanelConfig].
 */
internal fun buildSessionPanelConfig(
    chatState: ChatSessionUiState,
    draftState: DraftUiState,
    catalogState: AgentCatalogUiState,
    envState: EnvironmentsUiState,
    workMode: WorkMode,
    lockEnv: Boolean,
    defaultImageModelId: String?,
    panelState: SessionPanelUiState = SessionPanelUiState(),
): SessionPanelConfig {
    val resolved = resolveEffectiveAgentSelection(
        selectedAgentId = draftState.selectedAgentId,
        selectedModelId = draftState.selectedModelId,
        selectedThinkingTier = draftState.thinkingLevel,
        activeSelection = chatState.activeSelection,
        agentPresets = catalogState.agentPresets,
        models = catalogState.models,
        fallbackToFirstEnabledModel = true,
        fallbackThinkingTier = "auto",
    )
    val resolvedModelId = resolved.resolvedModelId.orEmpty()
    val activeModel = catalogState.models.firstOrNull { it.id == resolvedModelId }
    val fallbackTools = resolved.preset?.spec?.tools?.toSet()
        ?: catalogState.toolCapabilities.filter { it.defaultEnabled }.mapTo(LinkedHashSet()) { it.id }
    val fallbackSkills = resolved.preset?.spec?.skills?.toSet().orEmpty()
    val pathUsage = aggregateBranchPathUsage(
        messages = chatState.messages,
        liveUsage = chatState.aguiState.usage,
        isStreaming = chatState.isStreaming,
        contextWindowOverride = activeModel?.contextWindow?.takeIf { it > 0 },
    )
    val onlineIds = envState.pairedMachines.filter { it.online }.mapTo(HashSet()) { it.id }
    val effectiveEnv = panelState.effectiveEnvironment(chatState.branchId, lockEnv, onlineIds)
    val effectiveLocked = if (!chatState.branchId.isNullOrBlank()) effectiveEnv.envLocked else lockEnv
    val hasSandbox = envState.sandboxes.isNotEmpty() || panelState.defaultSandboxAvailable
    return SessionPanelConfig(
        workMode = workMode,
        sandboxes = envState.sandboxes,
        pairedMachines = envState.pairedMachines,
        branchEnv = effectiveEnv,
        hasSandbox = hasSandbox,
        isEnvironmentLocked = effectiveLocked,
        isEnvironmentBusy = panelState.isEnvironmentMutating || envState.isLoading,
        environmentError = panelState.environmentErrorMessage ?: envState.errorMessage,
        toolCapabilities = catalogState.toolCapabilities,
        skills = catalogState.skills,
        models = catalogState.models,
        defaultImageModelId = defaultImageModelId,
        activeSelection = resolved.matchingSelection,
        resolvedModelId = resolvedModelId,
        resolvedAgentId = resolved.targetAgentId,
        resolvedThinkingTier = resolved.resolvedThinkingTier ?: "auto",
        fallbackToolIds = fallbackTools,
        fallbackSkillKeys = fallbackSkills,
        pathUsage = pathUsage,
        hasRealBranch = !chatState.branchId.isNullOrBlank(),
        hasAssistantReply = chatState.messages.any { !it.hidden && it.role == MessageRole.ASSISTANT },
        isStreaming = chatState.isStreaming,
        isCompacting = chatState.aguiState.compacting,
        isImageOnlyModel = activeModel?.let { it.outputsImage && it.contextWindow <= 0 } == true,
    )
}

/**
 * Pure human-readable file size formatter matching Mochy session file list conventions.
 */
internal fun formatSessionFileSize(bytes: Long): String = when {
    bytes <= 0L -> "0 B"
    bytes < 1024L -> "$bytes B"
    bytes < 1024L * 1024L -> "${bytes / 1024L} KB"
    bytes < 1024L * 1024L * 1024L -> String.format(Locale.US, "%.1f MB", bytes.toDouble() / (1024.0 * 1024.0))
    else -> String.format(Locale.US, "%.2f GB", bytes.toDouble() / (1024.0 * 1024.0 * 1024.0))
}
