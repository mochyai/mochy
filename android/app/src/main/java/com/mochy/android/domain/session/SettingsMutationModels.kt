package com.mochy.android.domain.session

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

/**
 * Background task execution attached to a conversation tree (`GET /api/trees/{tree}/tasks`).
 */
data class BackgroundTaskRecord(
    val id: String,
    val branchId: String,
    val toolCallId: String,
    val runId: String,
    val toolName: String,
    val status: String,
    val failureReason: String? = null,
    val startedAtMs: Long = 0L,
    val finishedAtMs: Long? = null,
    val cancelRequested: Boolean = false,
    val rounds: Int = 0,
) {
    val isRunning: Boolean
        get() = status == "running"
}

/**
 * Tri-state patch matching the backend `thinking_levels` wire contract:
 * - [Unchanged]: omit `"thinking_levels"` from the JSON request body.
 * - [ResetToDefault]: emit explicit `"thinking_levels": null` to follow the model family default.
 * - [Custom]: emit `"thinking_levels": [...]` with the custom rung list.
 */
sealed interface ThinkingLevelsPatch {
    data object Unchanged : ThinkingLevelsPatch
    data object ResetToDefault : ThinkingLevelsPatch
    data class Custom(val levels: List<String>) : ThinkingLevelsPatch
}

data class ModelMutationRequest(
    val key: String? = null,
    val name: String,
    val description: String = "",
    val contextWindow: Int = 128_000,
    val compactionMode: String = "sweet",
    val compactionThreshold: Int = 0,
    val thinkingLevels: ThinkingLevelsPatch = ThinkingLevelsPatch.Unchanged,
    val instructions: String = "",
    val version: Long? = null,
)

/**
 * Reference to a channel + upstream model entry inside a model's priority order.
 */
data class ModelPriorityRef(
    val channelId: String,
    val upstreamModelId: String,
)

@Serializable
data class ChannelMutationRequest(
    val name: String,
    @SerialName("base_url") val baseUrl: String,
    val formats: List<String> = listOf("openai"),
    @SerialName("api_key") val apiKey: String? = null,
    @SerialName("inline_images") val inlineImages: Boolean = true,
    val version: Long? = null,
    @SerialName("client_key") val clientKey: String? = null,
)

@Serializable
data class ChannelProbeRequest(
    val channel: String? = null,
    @SerialName("base_url") val baseUrl: String? = null,
    val formats: List<String> = listOf("openai"),
    @SerialName("api_key") val apiKey: String? = null,
)
