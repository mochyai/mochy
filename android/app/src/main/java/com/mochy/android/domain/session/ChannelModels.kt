package com.mochy.android.domain.session

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

/**
 * Global routing & TTFT failover policy (`/api/routing-policy`).
 */
@Serializable
data class RoutingPolicy(
    @SerialName("manual_channel_switch")
    val manualChannelSwitch: Boolean = false,
    @SerialName("sticky_ttl_sec")
    val stickyTtlSec: Int = 300,
    @SerialName("slow_ttft_sec")
    val slowTtftSec: Int = 15,
    @SerialName("slow_ttft_action")
    val slowTtftAction: String = "prompt",
    @SerialName("first_frame_timeout_sec")
    val firstFrameTimeoutSec: Int = 60,
) {
    val isValidTimeoutOrdering: Boolean
        get() = firstFrameTimeoutSec <= 0 || slowTtftSec <= 0 || firstFrameTimeoutSec > slowTtftSec
}

/**
 * Per-channel optional override of global routing/TTFT thresholds.
 */
@Serializable
data class ChannelRoutingOverride(
    @SerialName("sticky_ttl_sec")
    val stickyTtlSec: Int? = null,
    @SerialName("slow_ttft_sec")
    val slowTtftSec: Int? = null,
    @SerialName("slow_ttft_action")
    val slowTtftAction: String? = null,
    @SerialName("first_frame_timeout_sec")
    val firstFrameTimeoutSec: Int? = null,
)

/**
 * Binding between a provider channel, its upstream model slug, and a catalog model with failover priority.
 */
@Serializable
data class ModelChannelBinding(
    @SerialName("channel_id")
    val channelId: String,
    @SerialName("model_id")
    val modelId: String? = null,
    @SerialName("upstream_model_id")
    val upstreamModelId: String,
    @SerialName("request_format")
    val requestFormat: String = "openai",
    val priority: Int = 0,
    val enabled: Boolean = true,
) {
    val isUnlinked: Boolean
        get() = modelId.isNullOrBlank()
}

/**
 * Spendable channel credit balance returned by `GET /api/channels/{id}/balance`.
 */
@Serializable
data class ChannelBalance(
    @SerialName("available_amount")
    val availableAmount: Double? = null,
    val currency: String = "USD",
    val exhausted: Boolean = false,
    @SerialName("display_text")
    val displayText: String = "",
)

/**
 * Provider channel configuration (`/api/channels`).
 */
@Serializable
data class ChannelConfig(
    val id: String,
    val version: Long = 1L,
    val name: String,
    @SerialName("preset_id")
    val presetId: String? = null,
    @SerialName("base_url")
    val baseUrl: String,
    @SerialName("request_formats")
    val requestFormats: List<String> = listOf("openai"),
    val enabled: Boolean = true,
    val priority: Int = 0,
    @SerialName("server_managed")
    val serverManaged: Boolean = false,
    @SerialName("is_official_endpoint")
    val isOfficialEndpoint: Boolean = false,
    @SerialName("execute_on_machine_id")
    val executeOnMachineId: String? = null,
    @SerialName("machine_offline")
    val machineOffline: Boolean = false,
    @SerialName("inline_images")
    val inlineImages: Boolean = true,
    val bindings: List<ModelChannelBinding> = emptyList(),
    @SerialName("unlinked_models")
    val unlinkedModels: List<String> = emptyList(),
    @SerialName("routing_override")
    val routingOverride: ChannelRoutingOverride? = null,
    val balance: ChannelBalance? = null,
) {
    val unlinkedCount: Int
        get() = unlinkedModels.size + bindings.count { it.isUnlinked }

    val linkedModelCount: Int
        get() = bindings.count { !it.isUnlinked }
}

/**
 * Provider preset returned by `GET /api/channels/presets`.
 */
@Serializable
data class ChannelPreset(
    val id: String,
    val name: String,
    val region: String = "aggregator",
    @SerialName("default_base_url")
    val defaultBaseUrl: String = "",
    @SerialName("request_formats")
    val requestFormats: List<String> = listOf("openai"),
)

/**
 * Single upstream model discovered during `POST /api/channels/probe`, carrying the backend's
 * optional catalog `match` key when matched to an existing catalog model or preset.
 */
@Serializable
data class ProbedModel(
    val id: String,
    val name: String = "",
    @SerialName("context_window")
    val contextWindow: Int? = null,
    val match: String? = null,
)

/**
 * Connectivity and remote model list probe result from `POST /api/channels/probe`.
 */
@Serializable
data class ChannelProbeResult(
    val reachable: Boolean,
    @SerialName("auth")
    val authStatus: String = "ok",
    @SerialName("latency_ms")
    val latencyMs: Long? = null,
    @SerialName("remote_models")
    val remoteModels: List<String> = emptyList(),
    @SerialName("probed_models")
    val probedModels: List<ProbedModel> = emptyList(),
    @SerialName("detected_context_window")
    val detectedContextWindow: Int? = null,
    @SerialName("unread_reason")
    val unreadReason: String? = null,
    @SerialName("suggested_preset_id")
    val suggestedPresetId: String? = null,
) {
    val isAuthValid: Boolean
        get() = authStatus != "invalid"

    fun matchForUpstream(upstreamId: String): String? =
        probedModels.firstOrNull { it.id == upstreamId }?.match?.trim()?.takeIf { it.isNotEmpty() }
}

@Serializable
data class ModelRouteCandidate(
    @SerialName("channel_id")
    val channelId: String,
    @SerialName("channel_name")
    val channelName: String,
    val priority: Int = 0,
    val available: Boolean = true,
    @SerialName("is_current")
    val isCurrent: Boolean = false,
    @SerialName("just_failed")
    val justFailed: Boolean = false,
    @SerialName("skip_reason")
    val skipReason: String? = null,
)

/**
 * Draft and failover route resolution returned by `GET /api/models/{modelId}/route`.
 */
@Serializable
data class ModelRoutePlan(
    @SerialName("model_id")
    val modelId: String,
    @SerialName("via_channel_id")
    val viaChannelId: String? = null,
    @SerialName("via_channel_name")
    val viaChannelName: String? = null,
    @SerialName("sticky_cached")
    val stickyCached: Boolean = false,
    val candidates: List<ModelRouteCandidate> = emptyList(),
) {
    val firstSkippedChannelName: String?
        get() = candidates.firstOrNull { !it.available }?.channelName

    fun formatDraftRouteHint(): String? {
        val via = viaChannelName
        val firstSkipped = firstSkippedChannelName
        return when {
            via != null && firstSkipped != null -> "将从 $firstSkipped 切换到 $via"
            via != null && stickyCached -> "将沿用 $via（缓存期内）"
            via != null -> "将使用 $via"
            firstSkipped != null -> "$firstSkipped 不可用，当前模型没有可用渠道"
            else -> null
        }
    }
}
