package com.mochy.android.domain.session

/**
 * Pure resolved agent preset, scoped branch selection overrides, model, thinking tier, and
 * effective capability lists shared across outbound send payloads, session panels, and
 * save-as-agent flows so every surface derives identical responder state.
 */
data class EffectiveAgentSelection(
    val targetAgentId: String?,
    val preset: AgentPreset?,
    val matchingSelection: BranchAgentSelection?,
    val resolvedModelId: String?,
    val resolvedThinkingTier: String?,
    val effectiveTools: List<String>,
    val effectiveSkills: List<String>,
)

fun resolveEffectiveAgentSelection(
    selectedAgentId: String?,
    selectedModelId: String?,
    selectedThinkingTier: String?,
    activeSelection: BranchAgentSelection?,
    agentPresets: List<AgentPreset>,
    models: List<ModelCatalogEntry> = emptyList(),
    fallbackToFirstEnabledModel: Boolean = false,
    fallbackThinkingTier: String? = null,
    overrideTargetAgentId: String? = null,
    overrideModelId: String? = null,
): EffectiveAgentSelection {
    val cleanOverrideAgentId = overrideTargetAgentId?.takeIf { it.isNotBlank() }
    val cleanSelectedAgentId = selectedAgentId?.takeIf { it.isNotBlank() }
    val cleanSelectedModelId = selectedModelId?.takeIf { it.isNotBlank() }
    val cleanOverrideModelId = overrideModelId?.takeIf { it.isNotBlank() }
    val explicitModelOnly = cleanOverrideAgentId == null &&
        cleanSelectedModelId != null &&
        cleanSelectedAgentId == null
    val targetAgentId = when {
        cleanOverrideAgentId != null -> cleanOverrideAgentId
        cleanSelectedAgentId != null -> cleanSelectedAgentId
        explicitModelOnly -> null
        else -> activeSelection?.agentId?.takeIf { it.isNotBlank() }
    }
    val preset = targetAgentId?.let { id -> agentPresets.firstOrNull { it.id == id } }
    val effectivePresetId = preset?.id ?: targetAgentId
    val matchingSelection = activeSelection?.takeIf { sel ->
        effectivePresetId != null && sel.agentId?.takeIf { it.isNotBlank() } == effectivePresetId
    }
    val resolvedModelId = cleanOverrideModelId
        ?: cleanSelectedModelId
        ?: matchingSelection?.modelId?.takeIf { it.isNotBlank() }
        ?: preset?.spec?.modelId?.takeIf { it.isNotBlank() }
        ?: activeSelection?.takeIf { effectivePresetId == null }?.modelId?.takeIf { it.isNotBlank() }
        ?: if (fallbackToFirstEnabledModel) {
            models.firstOrNull { it.enabled }?.id?.takeIf { it.isNotBlank() }
        } else {
            null
        }
    val resolvedThinkingTier = selectedThinkingTier?.takeIf { it.isNotBlank() }
        ?: matchingSelection?.thinkingTier?.takeIf { it.isNotBlank() }
        ?: preset?.spec?.thinkingTier?.takeIf { it.isNotBlank() }
        ?: activeSelection?.takeIf { effectivePresetId == null && !explicitModelOnly }?.thinkingTier?.takeIf { it.isNotBlank() }
        ?: fallbackThinkingTier
    val effectiveTools = matchingSelection?.tools ?: preset?.spec?.tools.orEmpty()
    val effectiveSkills = matchingSelection?.skills ?: preset?.spec?.skills.orEmpty()
    return EffectiveAgentSelection(
        targetAgentId = effectivePresetId,
        preset = preset,
        matchingSelection = matchingSelection,
        resolvedModelId = resolvedModelId,
        resolvedThinkingTier = resolvedThinkingTier,
        effectiveTools = effectiveTools,
        effectiveSkills = effectiveSkills,
    )
}
