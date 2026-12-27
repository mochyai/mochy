package com.mochy.android.transport.api

import com.mochy.android.domain.session.AgentEnvironmentPolicy
import com.mochy.android.domain.session.AgentPreset
import com.mochy.android.domain.session.AgentSpec
import com.mochy.android.domain.session.CompactionThresholdMode
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.domain.session.ModelImageCapabilities
import com.mochy.android.domain.session.ModelPresetSpec
import com.mochy.android.domain.session.ModelPriorityRef
import com.mochy.android.domain.session.ModelRouteCandidate
import com.mochy.android.domain.session.ModelRoutePlan
import com.mochy.android.domain.session.SkillDescriptor
import com.mochy.android.domain.session.ToolCapabilityDescriptor
import com.mochy.android.transport.http.HTTPClient
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.encodeToString

data class AgentCatalogResponse(
    val presets: List<AgentPreset>,
    val defaultSpec: AgentSpec? = null,
)

/**
 * Catalog client for models, presets, routing previews, agents, skills, and tool capabilities.
 */
class AgentCatalogClient(
    private val httpClient: HTTPClient,
) {
    suspend fun fetchModelsCatalog(): List<ModelCatalogEntry> {
        val raw = httpClient.getText(path = "/api/models")
        return httpClient.decodeJson<List<CatalogModelWire>>(raw, "models catalog").map { it.toDomain() }
    }

    suspend fun fetchModelPresets(): List<ModelPresetSpec> {
        val raw = httpClient.getText(path = "/api/models/presets")
        return httpClient.decodeJson<List<ModelPresetWire>>(raw, "model presets").map { wire ->
            ModelPresetSpec(
                id = wire.id,
                name = wire.name,
                contextWindow = wire.contextWindow,
                sweetSpotTokens = wire.sweetSpot ?: wire.sweetSpotTokens,
                thinkingLadder = wire.officialThinkingLevels?.takeIf { it.isNotEmpty() } ?: wire.thinkingLadder,
            )
        }
    }

    suspend fun fetchModelRoutePlan(
        modelId: String,
        branchId: String? = null,
        thinking: String? = null,
    ): ModelRoutePlan {
        val raw = httpClient.getText(
            path = "/api/models/${encodePathSegment(modelId)}/route-preview",
            query = mapOf(
                "branch" to branchId?.takeIf { it.isNotBlank() },
                "thinking" to thinking?.takeIf { it.isNotBlank() },
            ),
        )
        val wire = httpClient.decodeJson<RoutePreviewWire>(raw, "model route preview")
        val candidates = wire.hops.mapIndexed { idx, hop ->
            ModelRouteCandidate(
                channelId = hop.channel,
                channelName = hop.name.ifBlank { hop.key.ifBlank { hop.channel } },
                priority = idx,
                available = hop.available,
                isCurrent = hop.sticky,
                skipReason = hop.reason?.takeIf { it.isNotBlank() },
            )
        }
        val activeHop = wire.hops.firstOrNull { it.available }
        return ModelRoutePlan(
            modelId = modelId,
            viaChannelId = activeHop?.channel,
            viaChannelName = activeHop?.name?.ifBlank { activeHop.key },
            stickyCached = activeHop?.sticky ?: false,
            candidates = candidates,
        )
    }

    suspend fun fetchAgents(): AgentCatalogResponse {
        val raw = httpClient.getText(path = "/api/agents")
        val wire = httpClient.decodeJson<AgentsListWire>(raw, "agents list")
        val defaultSpec = wire.defaultConfig?.let { dc ->
            AgentSpec(
                name = "Default",
                modelId = dc.modelKey?.takeIf { it.isNotBlank() } ?: dc.model,
                thinkingTier = dc.thinking.ifBlank { "auto" },
                systemPrompt = dc.instructions,
                tools = dc.toolGroups,
                skills = dc.skills,
            )
        }
        return AgentCatalogResponse(presets = wire.agents.map { it.toDomain() }, defaultSpec = defaultSpec)
    }

    suspend fun fetchSkills(): List<SkillDescriptor> {
        val raw = httpClient.getText(path = "/api/skills")
        return httpClient.decodeJson<SkillsListWire>(raw, "skills list").skills.map { skill ->
            SkillDescriptor(
                id = skill.name,
                name = skill.name,
                description = skill.description,
                disableModelInvocation = skill.disableModelInvocation,
            )
        }
    }

    suspend fun fetchToolCapabilities(): List<ToolCapabilityDescriptor> {
        val raw = httpClient.getText(path = "/api/tools")
        return httpClient.decodeJson<ToolsCatalogWire>(raw, "tools catalog").groups.map { groupId ->
            ToolCapabilityDescriptor(id = groupId, name = groupId, defaultEnabled = true)
        }
    }

    suspend fun createCustomAgent(spec: AgentSpec, id: String? = null): AgentPreset {
        val body = httpClient.json.encodeToString(CreateAgentWire(id = id.orEmpty(), spec = spec.toWire()))
        val raw = httpClient.postJsonText(path = "/api/agents", jsonBody = body)
        return httpClient.decodeJson<AgentWire>(raw, "created agent").toDomain()
    }

    suspend fun updateCustomAgent(id: String, version: Long, spec: AgentSpec): AgentPreset {
        val body = httpClient.json.encodeToString(UpdateAgentWire(version = version, spec = spec.toWire()))
        val raw = httpClient.putJsonText(path = "/api/agents/${encodePathSegment(id)}", jsonBody = body)
        return httpClient.decodeJson<AgentWire>(raw, "updated agent").toDomain()
    }

    suspend fun deleteCustomAgent(id: String, version: Long) {
        httpClient.deleteText(
            path = "/api/agents/${encodePathSegment(id)}",
            query = mapOf("version" to version.toString()),
        )
    }
}

@Serializable
internal data class CatalogModelWire(
    val id: String = "",
    val key: String = "",
    val version: Long = 1L,
    val name: String = "",
    val description: String = "",
    val enabled: Boolean = true,
    @SerialName("context_window") val contextWindow: Int = 128_000,
    @SerialName("sweet_compaction_threshold") val sweetCompactionThreshold: Int? = null,
    @SerialName("sweet_spot_tokens") val sweetSpotTokens: Int? = null,
    @SerialName("compaction_threshold") val compactionThreshold: Int? = null,
    @SerialName("effective_compaction_threshold") val effectiveCompactionThreshold: Int? = null,
    @SerialName("compaction_mode") val compactionMode: String = "sweet",
    @SerialName("thinking_levels") val thinkingLevels: List<String>? = null,
    @SerialName("official_thinking_levels") val officialThinkingLevels: List<String>? = null,
    @SerialName("thinking_ladder") val thinkingLadder: List<String> = emptyList(),
    @SerialName("supports_tools") val supportsTools: Boolean = true,
    val modalities: ModalitiesWire? = null,
    @SerialName("outputs_image") val outputsImage: Boolean? = null,
    val instructions: String = "",
    val priority: PriorityWire? = null,
    @SerialName("official_image_capabilities") val officialImageCapabilities: ModelImageCapabilities? = null,
) {
    fun toDomain(): ModelCatalogEntry {
        val ladder = thinkingLevels?.takeIf { it.isNotEmpty() }
            ?: officialThinkingLevels?.takeIf { it.isNotEmpty() }
            ?: thinkingLadder.takeIf { it.isNotEmpty() }
            ?: listOf("off", "low", "medium", "high")
        val mode = when (compactionMode.lowercase()) {
            "full" -> CompactionThresholdMode.FULL_WINDOW
            "custom" -> CompactionThresholdMode.CUSTOM
            else -> CompactionThresholdMode.SWEET_SPOT
        }
        return ModelCatalogEntry(
            id = key.ifBlank { id },
            version = version,
            name = name.ifBlank { key.ifBlank { id } },
            description = description,
            enabled = enabled,
            contextWindow = contextWindow,
            sweetSpotTokens = sweetCompactionThreshold ?: sweetSpotTokens,
            compactionThresholdTokens = effectiveCompactionThreshold ?: compactionThreshold,
            compactionMode = mode,
            thinkingLadder = ladder,
            supportsAgentTools = supportsTools,
            outputsImage = outputsImage ?: (modalities?.out?.contains("image") == true),
            developerInstructions = instructions,
            customRouteOrder = priority?.enabled ?: false,
            imageCapabilities = officialImageCapabilities,
        )
    }
    fun priorityRefs(): List<ModelPriorityRef> =
        priority?.order.orEmpty()
            .filter { it.channel.isNotBlank() }
            .map { ModelPriorityRef(channelId = it.channel, upstreamModelId = it.upstream) }
}

@Serializable
internal data class ModalitiesWire(val `in`: List<String> = emptyList(), val out: List<String> = emptyList())

@Serializable
internal data class PriorityOrderWire(
    val channel: String = "",
    val key: String = "",
    val upstream: String = "",
)

@Serializable
internal data class PriorityWire(
    val enabled: Boolean = false,
    val order: List<PriorityOrderWire>? = null,
)

@Serializable
private data class ModelPresetWire(
    val id: String = "",
    val name: String = "",
    @SerialName("context_window") val contextWindow: Int = 128_000,
    @SerialName("sweet_spot") val sweetSpot: Int? = null,
    @SerialName("sweet_spot_tokens") val sweetSpotTokens: Int? = null,
    @SerialName("official_thinking_levels") val officialThinkingLevels: List<String>? = null,
    @SerialName("thinking_ladder") val thinkingLadder: List<String> = emptyList(),
)

@Serializable
private data class RoutePreviewWire(val hops: List<RouteHopWire> = emptyList())

@Serializable
private data class RouteHopWire(
    val channel: String = "",
    val key: String = "",
    val name: String = "",
    val available: Boolean = true,
    val reason: String? = null,
    val sticky: Boolean = false,
)

@Serializable
private data class AgentSpecWire(
    val name: String = "",
    val description: String = "",
    val instructions: String = "",
    val model: String = "",
    @SerialName("model_key") val modelKey: String? = null,
    val thinking: String = "auto",
    val mode: String = "agent",
    @SerialName("tool_groups") val toolGroups: List<String> = emptyList(),
    val skills: List<String> = emptyList(),
    @SerialName("memory_sections") val memorySections: List<String> = emptyList(),
    @SerialName("env_policy") val envPolicy: String = "",
    @SerialName("default_lock_env") val defaultLockEnv: Boolean = false,
) {
    fun toDomain(): AgentSpec = AgentSpec(
        name = name,
        description = description,
        modelId = modelKey?.takeIf { it.isNotBlank() } ?: model,
        thinkingTier = thinking.ifBlank { "auto" },
        systemPrompt = instructions,
        tools = toolGroups,
        skills = skills,
        memorySections = memorySections,
        envPolicy = if (envPolicy == "isolated" || defaultLockEnv) {
            AgentEnvironmentPolicy.ISOLATED
        } else {
            AgentEnvironmentPolicy.DEFAULT
        },
    )
}

private fun AgentSpec.toWire(): AgentSpecWire = AgentSpecWire(
    name = name,
    description = description,
    instructions = systemPrompt,
    model = modelId,
    thinking = thinkingTier,
    mode = "agent",
    toolGroups = tools,
    skills = skills,
    memorySections = memorySections,
    envPolicy = if (envPolicy == AgentEnvironmentPolicy.ISOLATED) "isolated" else "",
    defaultLockEnv = envPolicy == AgentEnvironmentPolicy.ISOLATED,
)

@Serializable
private data class AgentWire(
    val id: String = "",
    val version: Long = 1L,
    val spec: AgentSpecWire = AgentSpecWire(),
    @SerialName("updated_at") val updatedAt: String? = null,
) {
    fun toDomain(): AgentPreset = AgentPreset(
        id = id,
        version = version,
        spec = spec.toDomain(),
        updatedAtMs = parseIso8601ToEpochMs(updatedAt) ?: 0L,
    )
}

@Serializable
private data class DefaultConfigWire(
    val model: String = "",
    @SerialName("model_key") val modelKey: String? = null,
    val thinking: String = "auto",
    val instructions: String = "",
    @SerialName("tool_groups") val toolGroups: List<String> = emptyList(),
    val skills: List<String> = emptyList(),
)

@Serializable
private data class AgentsListWire(
    val agents: List<AgentWire> = emptyList(),
    @SerialName("default_config") val defaultConfig: DefaultConfigWire? = null,
)

@Serializable
private data class CreateAgentWire(val id: String = "", val spec: AgentSpecWire)

@Serializable
private data class UpdateAgentWire(val version: Long, val spec: AgentSpecWire)

@Serializable
private data class SkillWire(
    val name: String = "",
    val description: String = "",
    @SerialName("disable_model_invocation") val disableModelInvocation: Boolean = false,
)

@Serializable
private data class SkillsListWire(val skills: List<SkillWire> = emptyList())

@Serializable
private data class ToolsCatalogWire(val groups: List<String> = emptyList())
