package com.mochy.android.stores.state

import com.mochy.android.domain.session.AgentEnvironmentPolicy
import com.mochy.android.domain.session.AgentPreset
import com.mochy.android.domain.session.ChannelConfig
import com.mochy.android.domain.session.ChannelProbeRequest
import com.mochy.android.domain.session.ChannelProbeResult
import com.mochy.android.domain.session.CompactionThresholdMode
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.domain.session.ModelChannelBinding
import com.mochy.android.domain.session.RoutingPolicy
import com.mochy.android.domain.session.ThinkingLevelsPatch
import com.mochy.android.domain.session.WebSearchPreferences
import java.util.UUID

object SettingsDraftSlots {
    const val GENERAL: String = "slot:general"
    const val WEB_SEARCH: String = "slot:web_search"
}

/**
 * Canonical signature for channel connectivity probes so editing Base URL, API key, formats, or
 * reopening an editor instance deterministically invalidates cached and in-flight probe responses.
 */
fun buildChannelProbeSignature(
    channelId: String?,
    baseUrl: String?,
    apiKey: String?,
    formats: List<String>,
    draftInstanceId: String? = null,
): String {
    val normInstance = draftInstanceId?.trim().orEmpty()
    val normId = channelId?.trim().orEmpty()
    val normUrl = baseUrl?.trim().orEmpty()
    val normKey = apiKey?.trim().orEmpty()
    val normFormats = formats.asSequence().map { it.trim() }.filter { it.isNotEmpty() }.sorted().joinToString(",")
    return "$normInstance|$normId|$normUrl|$normKey|$normFormats"
}

data class GeneralSettingsDraft(
    val stickyTtlText: String,
    val slowTtftText: String,
    val firstFrameText: String,
    val slowAction: String,
) {
    fun isDirtyAgainst(policy: RoutingPolicy?): Boolean =
        policy == null ||
            stickyTtlText.trim() != policy.stickyTtlSec.toString() ||
            slowTtftText.trim() != policy.slowTtftSec.toString() ||
            firstFrameText.trim() != policy.firstFrameTimeoutSec.toString() ||
            slowAction != policy.slowTtftAction
}

data class WebSearchSettingsDraft(
    val method: String,
    val model: String,
    val provider: String,
    val fetchMethod: String,
    val fetchProvider: String,
    val apiKeyInputs: Map<String, String> = emptyMap(),
    val clearedProviders: Set<String> = emptySet(),
) {
    fun effectiveUpdatedKeys(): Map<String, String> = buildMap {
        for ((prov, key) in apiKeyInputs) {
            val cleanProv = prov.trim()
            val cleanKey = key.trim()
            if (cleanProv.isNotEmpty() && cleanKey.isNotEmpty()) put(cleanProv, cleanKey)
        }
        for (prov in clearedProviders) {
            val cleanProv = prov.trim()
            if (cleanProv.isNotEmpty() && cleanProv !in this) put(cleanProv, "")
        }
    }

    fun isDirtyAgainst(serverPrefs: WebSearchPreferences): Boolean =
        method != serverPrefs.method ||
            model != serverPrefs.model ||
            provider != serverPrefs.provider ||
            fetchMethod != serverPrefs.fetchMethod ||
            fetchProvider != serverPrefs.fetchProvider ||
            effectiveUpdatedKeys().isNotEmpty()

    fun withSubmittedKeysCleared(submittedKeys: Map<String, String>): WebSearchSettingsDraft {
        if (submittedKeys.isEmpty()) return this
        val nextInputs = apiKeyInputs.filterNot { (prov, value) -> submittedKeys[prov.trim()] == value.trim() }
        val nextCleared = clearedProviders.filterNot { prov -> submittedKeys[prov.trim()] == "" }.toSet()
        return copy(apiKeyInputs = nextInputs, clearedProviders = nextCleared)
    }
}

sealed interface SettingsEditorDraftState {
    val routeKey: String
    val isDirty: Boolean
}

data class SettingsChannelDraft(
    override val routeKey: String,
    val draftInstanceId: String = UUID.randomUUID().toString(),
    val resourceId: String? = null,
    val resourceVersion: Long? = null,
    val isEdit: Boolean = false,
    val readOnlyManaged: Boolean = false,
    val initialName: String = "",
    val initialBaseUrl: String = "",
    val initialFormats: List<String> = listOf("openai"),
    val initialInlineImages: Boolean = true,
    val nameInput: String = initialName,
    val baseUrlInput: String = initialBaseUrl,
    val apiKeyInput: String = "",
    val showApiKey: Boolean = false,
    val selectedFormats: List<String> = initialFormats,
    val inlineImages: Boolean = initialInlineImages,
    val selectedRemoteModels: Set<String> = emptySet(),
    val boundRemoteModels: Set<String> = emptySet(),
    val hasAutoSelectedProbeModels: Boolean = false,
) : SettingsEditorDraftState {
    val probeKey: String
        get() = resourceId?.takeIf { it.isNotBlank() } ?: routeKey.ifBlank { "draft" }

    val hasConnectionChanges: Boolean
        get() = baseUrlInput.trim() != initialBaseUrl.trim() ||
            apiKeyInput.trim().isNotEmpty() ||
            selectedFormats.map { it.trim() }.filter { it.isNotEmpty() } !=
            initialFormats.map { it.trim() }.filter { it.isNotEmpty() }

    fun selectableProbeModels(
        probeResult: ChannelProbeResult?,
        existingChannel: ChannelConfig? = null,
    ): List<String> {
        if (readOnlyManaged || probeResult == null || !probeResult.reachable || !probeResult.isAuthValid) {
            return emptyList()
        }
        val alreadyBound = buildSet {
            addAll(boundRemoteModels)
            if (existingChannel != null) {
                existingChannel.bindings.forEach { add(it.upstreamModelId) }
                addAll(existingChannel.unlinkedModels)
            }
        }
        return probeResult.remoteModels.filter { it !in alreadyBound || it in selectedRemoteModels }
    }

    fun buildProbeRequest(): ChannelProbeRequest =
        if (isEdit && !resourceId.isNullOrBlank() && !hasConnectionChanges) {
            ChannelProbeRequest(channel = resourceId, baseUrl = null, formats = emptyList(), apiKey = null)
        } else {
            ChannelProbeRequest(
                channel = null, baseUrl = baseUrlInput.trim().takeIf { it.isNotEmpty() },
                formats = selectedFormats, apiKey = apiKeyInput.trim().takeIf { it.isNotEmpty() },
            )
        }

    val probeSignature: String
        get() {
            val req = buildProbeRequest()
            return buildChannelProbeSignature(req.channel, req.baseUrl, req.apiKey, req.formats, draftInstanceId)
        }

    override val isDirty: Boolean
        get() = nameInput.trim() != initialName.trim() ||
            baseUrlInput.trim() != initialBaseUrl.trim() ||
            apiKeyInput.isNotEmpty() ||
            selectedFormats != initialFormats ||
            inlineImages != initialInlineImages ||
            selectedRemoteModels.isNotEmpty()

    fun withMergedSavedBaseline(saved: ChannelConfig, submittedApiKey: String? = null, remainingRemoteModels: Set<String> = emptySet()): SettingsChannelDraft = copy(
        resourceId = saved.id, resourceVersion = saved.version, isEdit = true, readOnlyManaged = saved.serverManaged,
        initialName = saved.name, initialBaseUrl = saved.baseUrl, initialFormats = saved.requestFormats.ifEmpty { listOf("openai") },
        initialInlineImages = saved.inlineImages,
        apiKeyInput = if (submittedApiKey != null && apiKeyInput == submittedApiKey) "" else apiKeyInput,
        selectedRemoteModels = remainingRemoteModels, hasAutoSelectedProbeModels = true,
    )
}

data class SettingsModelDraft(
    override val routeKey: String,
    val draftInstanceId: String = UUID.randomUUID().toString(),
    val resourceId: String? = null,
    val resourceVersion: Long? = null,
    val isEdit: Boolean = false,
    val initialKey: String = "",
    val initialName: String = "",
    val initialDesc: String = "",
    val initialWindowText: String = "128000",
    val initialMode: CompactionThresholdMode = CompactionThresholdMode.SWEET_SPOT,
    val initialThreshold: Int = 92_160,
    val initialRungs: List<String> = listOf("off", "low", "medium", "high"),
    val initialInstructions: String = "",
    val keyInput: String = initialKey,
    val nameInput: String = initialName,
    val descInput: String = initialDesc,
    val contextWindowText: String = initialWindowText,
    val compactionMode: CompactionThresholdMode = initialMode,
    val customThresholdTokens: Int = initialThreshold,
    val snappedToSweetSpot: Boolean = false,
    val thinkingRungs: List<String> = initialRungs,
    val thinkingPatch: ThinkingLevelsPatch = ThinkingLevelsPatch.Unchanged,
    val selectedTier: String = "high",
    val instructionsInput: String = initialInstructions,
) : SettingsEditorDraftState {
    override val isDirty: Boolean
        get() = (!isEdit && keyInput.trim() != initialKey.trim()) ||
            nameInput.trim() != initialName.trim() ||
            descInput.trim() != initialDesc.trim() ||
            contextWindowText.trim() != initialWindowText.trim() ||
            compactionMode != initialMode ||
            (compactionMode == CompactionThresholdMode.CUSTOM && customThresholdTokens != initialThreshold) ||
            thinkingPatch != ThinkingLevelsPatch.Unchanged ||
            instructionsInput != initialInstructions

    fun withMergedSavedBaseline(saved: ModelCatalogEntry): SettingsModelDraft = copy(
        resourceId = saved.id, resourceVersion = saved.version, isEdit = true,
        initialKey = saved.id, initialName = saved.name, initialDesc = saved.description,
        initialWindowText = saved.contextWindow.toString(), initialMode = saved.compactionMode,
        initialThreshold = saved.compactionThresholdTokens ?: saved.sweetSpotTokens ?: initialThreshold,
        initialRungs = saved.thinkingLadder.ifEmpty { initialRungs }, initialInstructions = saved.developerInstructions,
    )
}

data class SettingsAgentDraft(
    override val routeKey: String,
    val draftInstanceId: String = UUID.randomUUID().toString(),
    val resourceId: String? = null,
    val resourceVersion: Long? = null,
    val isEdit: Boolean = false,
    val initialName: String = "",
    val initialDescription: String = "",
    val initialModelId: String = "",
    val initialThinkingTier: String = "auto",
    val initialSystemPrompt: String = "",
    val initialTools: Set<String> = emptySet(),
    val initialSkills: List<String> = emptyList(),
    val initialMemory: List<String>? = null,
    val initialEnvPolicy: AgentEnvironmentPolicy = AgentEnvironmentPolicy.DEFAULT,
    val nameInput: String = initialName,
    val descriptionInput: String = initialDescription,
    val modelId: String = initialModelId,
    val thinkingTier: String = initialThinkingTier,
    val systemPromptInput: String = initialSystemPrompt,
    val selectedTools: Set<String> = initialTools,
    val skills: List<String> = initialSkills,
    val selectedMemorySections: Set<String> = emptySet(),
    val envPolicy: AgentEnvironmentPolicy = initialEnvPolicy,
    val hasUserEditedModel: Boolean = false,
    val hasUserEditedTools: Boolean = false,
) : SettingsEditorDraftState {
    override val isDirty: Boolean
        get() = nameInput.trim() != initialName.trim() ||
            descriptionInput.trim() != initialDescription.trim() ||
            modelId != initialModelId ||
            thinkingTier != initialThinkingTier ||
            systemPromptInput != initialSystemPrompt ||
            selectedTools != initialTools ||
            skills.toSet() != initialSkills.toSet() ||
            selectedMemorySections != initialMemory?.toSet().orEmpty() ||
            envPolicy != initialEnvPolicy

    fun withMergedSavedBaseline(savedPreset: AgentPreset): SettingsAgentDraft {
        val savedEnv = if (savedPreset.spec.locksEnvironmentByDefault) AgentEnvironmentPolicy.ISOLATED else AgentEnvironmentPolicy.DEFAULT
        return copy(
            resourceId = savedPreset.id, resourceVersion = savedPreset.version, isEdit = true,
            initialName = savedPreset.spec.name, initialDescription = savedPreset.spec.description,
            initialModelId = savedPreset.spec.modelId, initialThinkingTier = savedPreset.spec.thinkingTier,
            initialSystemPrompt = savedPreset.spec.systemPrompt, initialTools = savedPreset.spec.tools.toSet(),
            initialSkills = savedPreset.spec.skills, initialMemory = savedPreset.spec.memorySections,
            initialEnvPolicy = savedEnv, hasUserEditedModel = true, hasUserEditedTools = true,
        )
    }
}

data class SettingsBindingDraft(
    override val routeKey: String,
    val modelId: String,
    val modelVersion: Long = 0L,
    val initialPriorityEnabled: Boolean = false,
    val initialBindings: List<ModelChannelBinding> = emptyList(),
    val priorityEnabled: Boolean = initialPriorityEnabled,
    val bindings: List<ModelChannelBinding> = initialBindings,
) : SettingsEditorDraftState {
    override val isDirty: Boolean
        get() = priorityEnabled != initialPriorityEnabled || bindings != initialBindings

    fun withMergedSavedBaseline(saved: ModelCatalogEntry, savedBindings: List<ModelChannelBinding>? = null): SettingsBindingDraft = copy(
        modelVersion = saved.version,
        initialPriorityEnabled = saved.customRouteOrder,
        initialBindings = savedBindings ?: initialBindings,
    )
}
