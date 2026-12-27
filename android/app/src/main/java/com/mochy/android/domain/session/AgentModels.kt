package com.mochy.android.domain.session

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Serializable
enum class WorkMode {
    @SerialName("agent")
    AGENT,

    @SerialName("chat")
    CHAT,
}

@Serializable
enum class AgentEnvironmentPolicy {
    @SerialName("default")
    DEFAULT,

    @SerialName("isolated")
    ISOLATED,
}

/**
 * Editable specification of a named or ephemeral Agent preset (`/api/agents`).
 */
@Serializable
data class AgentSpec(
    val name: String,
    val description: String = "",
    @SerialName("model_id")
    val modelId: String,
    @SerialName("thinking_tier")
    val thinkingTier: String = "auto",
    @SerialName("system_prompt")
    val systemPrompt: String = "",
    val tools: List<String> = emptyList(),
    val skills: List<String> = emptyList(),
    @SerialName("memory_sections")
    val memorySections: List<String> = emptyList(),
    @SerialName("env_policy")
    val envPolicy: AgentEnvironmentPolicy = AgentEnvironmentPolicy.DEFAULT,
) {
    val locksEnvironmentByDefault: Boolean
        get() = envPolicy == AgentEnvironmentPolicy.ISOLATED
}

/**
 * Versioned Agent preset stored on the server with optimistic concurrency `version`.
 */
@Serializable
data class AgentPreset(
    val id: String,
    val version: Long = 1L,
    val spec: AgentSpec,
    @SerialName("updated_at_ms")
    val updatedAtMs: Long = 0L,
)

/**
 * Capability group entry returned by `GET /api/tools`.
 */
@Serializable
data class ToolCapabilityDescriptor(
    val id: String,
    val name: String,
    val description: String = "",
    @SerialName("default_enabled")
    val defaultEnabled: Boolean = true,
) {
    val iconKey: String
        get() = when (id) {
            "agent" -> "AgentSymbol"
            "web" -> "Globe2"
            "s3", "cloud_space" -> "FileText"
            "image" -> "Image"
            else -> "Code2"
        }
}

/**
 * Skill entry returned by `GET /api/skills`.
 */
@Serializable
data class SkillDescriptor(
    val id: String = "",
    val name: String,
    val description: String = "",
    @SerialName("disable_model_invocation")
    val disableModelInvocation: Boolean = false,
) {
    val isSelectableForModel: Boolean
        get() = !disableModelInvocation
}

/**
 * Memory section descriptor returned by `GET /api/memory/sections`.
 */
@Serializable
data class MemorySectionDescriptor(
    val id: String,
    val title: String,
    val description: String = "",
)

/**
 * Per-branch responder and capability selection returned by `GET /api/branches/{id}/agent-selection`.
 */
@Serializable
data class BranchAgentSelection(
    val mode: WorkMode = WorkMode.AGENT,
    @SerialName("agent_id")
    val agentId: String? = null,
    @SerialName("inactive_agent")
    val inactiveAgentId: String? = null,
    @SerialName("model_id")
    val modelId: String = "",
    @SerialName("thinking_tier")
    val thinkingTier: String = "auto",
    val tools: List<String>? = null,
    val skills: List<String>? = null,
    val version: Long = 0L,
    @SerialName("has_unsaved_overrides")
    val hasUnsavedOverrides: Boolean = false,
)
