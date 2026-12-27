package com.mochy.android.transport.api

import com.mochy.android.domain.session.ChannelBalance
import com.mochy.android.domain.session.ChannelConfig
import com.mochy.android.domain.session.ChannelMutationRequest
import com.mochy.android.domain.session.ChannelPreset
import com.mochy.android.domain.session.ChannelProbeRequest
import com.mochy.android.domain.session.ChannelProbeResult
import com.mochy.android.domain.session.ChannelRoutingOverride
import com.mochy.android.domain.session.ModelChannelBinding
import com.mochy.android.domain.session.ModelMutationRequest
import com.mochy.android.domain.session.ProbedModel
import com.mochy.android.domain.session.RoutingPolicy
import com.mochy.android.domain.session.UsageRow
import com.mochy.android.domain.session.UsageSummaryReport
import com.mochy.android.domain.session.UsageTotals
import com.mochy.android.domain.session.WebSearchPreferences
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.add
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonArray
import kotlinx.serialization.json.putJsonObject

@Serializable
internal data class TimeZoneWire(@SerialName("time_zone") val timeZone: String = "")

@Serializable
internal data class MemorySettingsWire(
    val enabled: Boolean = false,
    val model: String = "",
    @SerialName("default_model") val defaultModel: String = "",
    @SerialName("retry_at") val retryAt: String? = null,
)

@Serializable
internal data class MemorySettingsPatchWire(val enabled: Boolean? = null, val model: String? = null)

@Serializable
internal data class ExperienceConsentWire(val enabled: Boolean = false)

@Serializable
internal data class ModelSettingsWire(
    @SerialName("manual_channel_switch") val manualChannelSwitch: Boolean = false,
    @SerialName("default_image_model") val defaultImageModel: String = "",
    @SerialName("title_summary_enabled") val titleSummaryEnabled: Boolean = true,
    @SerialName("title_summary_model") val titleSummaryModel: String = "",
)

@Serializable
internal data class ModelSettingsPatchWire(
    @SerialName("manual_channel_switch") val manualChannelSwitch: Boolean? = null,
    @SerialName("default_image_model") val defaultImageModel: String? = null,
    @SerialName("title_summary_enabled") val titleSummaryEnabled: Boolean? = null,
    @SerialName("title_summary_model") val titleSummaryModel: String? = null,
)

@Serializable
internal data class RoutingPolicyWire(
    @SerialName("sticky_ttl_sec") val stickyTtlSec: Int = 300,
    @SerialName("slow_ttft_sec") val slowTtftSec: Int = 15,
    @SerialName("slow_ttft_auto") val slowTtftAuto: Boolean = false,
    @SerialName("first_frame_timeout_sec") val firstFrameTimeoutSec: Int = 60,
) {
    fun toDomain(manualChannelSwitch: Boolean = false): RoutingPolicy = RoutingPolicy(
        manualChannelSwitch = manualChannelSwitch,
        stickyTtlSec = stickyTtlSec,
        slowTtftSec = slowTtftSec,
        slowTtftAction = if (slowTtftAuto) "auto" else "prompt",
        firstFrameTimeoutSec = firstFrameTimeoutSec,
    )
}

@Serializable
internal data class ChannelLocationWire(
    val kind: String = "server",
    @SerialName("machine_id") val machineId: String? = null,
)

@Serializable
internal data class ChannelBindingWire(
    val model: String = "",
    @SerialName("model_key") val modelKey: String = "",
    val upstream: String = "",
    val formats: List<String> = emptyList(),
)

@Serializable
internal data class ChannelUnlinkedWire(val upstream: String = "", val formats: List<String> = emptyList())

@Serializable
internal data class ChannelBalanceWire(
    val kind: String = "",
    val amount: String = "",
    val currency: String = "USD",
    val low: Boolean = false,
) {
    fun toDomain(): ChannelBalance = ChannelBalance(
        availableAmount = amount.toDoubleOrNull(),
        currency = currency.ifBlank { "USD" },
        exhausted = low && (amount.toDoubleOrNull()?.let { it <= 0.0 } ?: false),
        displayText = if (amount.isNotBlank()) "$amount $currency".trim() else "",
    )
}

@Serializable
internal data class ChannelConfigWire(
    val id: String = "",
    val scope: String = "owner",
    val version: Long = 1L,
    val name: String = "",
    @SerialName("preset_id") val presetId: String? = null,
    @SerialName("base_url") val baseUrl: String = "",
    val formats: List<String> = listOf("openai"),
    val state: String = "enabled",
    val position: Int = 0,
    val location: ChannelLocationWire? = null,
    @SerialName("inline_images") val inlineImages: Boolean = true,
    val bindings: List<ChannelBindingWire> = emptyList(),
    val unlinked: List<ChannelUnlinkedWire> = emptyList(),
    @SerialName("routing_policy") val routingPolicy: ChannelRoutingOverride? = null,
) {
    fun toDomain(): ChannelConfig = ChannelConfig(
        id = id,
        version = version,
        name = name,
        presetId = presetId,
        baseUrl = baseUrl,
        requestFormats = formats.ifEmpty { listOf("openai") },
        enabled = !state.equals("disabled", ignoreCase = true),
        priority = position,
        serverManaged = scope == "system",
        executeOnMachineId = location?.machineId?.takeIf { it.isNotBlank() },
        inlineImages = inlineImages,
        bindings = bindings.mapIndexed { idx, b ->
            ModelChannelBinding(
                channelId = id,
                modelId = b.modelKey.ifBlank { b.model }.takeIf { it.isNotBlank() },
                upstreamModelId = b.upstream,
                requestFormat = b.formats.firstOrNull() ?: "openai",
                priority = idx,
            )
        },
        unlinkedModels = unlinked.map { it.upstream },
        routingOverride = routingPolicy,
    )
}

@Serializable
internal data class ChannelPresetWire(
    val id: String = "",
    val name: String = "",
    val region: String = "aggregator",
    @SerialName("base_url") val baseUrl: String = "",
    @SerialName("default_base_url") val defaultBaseUrl: String = "",
    val formats: List<String> = listOf("openai"),
) {
    fun toDomain(): ChannelPreset = ChannelPreset(
        id = id,
        name = name,
        region = region,
        defaultBaseUrl = defaultBaseUrl.ifBlank { baseUrl },
        requestFormats = formats.ifEmpty { listOf("openai") },
    )
}

@Serializable
internal data class ProbeRemoteModelWire(
    val id: String = "",
    val name: String = "",
    @SerialName("context_window") val contextWindow: Int? = null,
    val match: String? = null,
)

@Serializable
internal data class ProbeErrorWire(val kind: String = "", val status: Int = 0)

@Serializable
internal data class ChannelProbeWire(
    val auth: String = "ok",
    val error: ProbeErrorWire? = null,
    val models: List<ProbeRemoteModelWire> = emptyList(),
    @SerialName("models_error") val modelsError: ProbeErrorWire? = null,
) {
    fun toDomain(): ChannelProbeResult {
        val parsed = models.mapNotNull { m ->
            val cleanId = m.id.trim()
            if (cleanId.isEmpty()) null
            else ProbedModel(
                id = cleanId,
                name = m.name.trim(),
                contextWindow = m.contextWindow?.takeIf { it > 0 },
                match = m.match?.trim()?.takeIf { it.isNotEmpty() },
            )
        }
        return ChannelProbeResult(
            reachable = error == null,
            authStatus = auth.ifBlank { if (error == null) "ok" else "invalid" },
            remoteModels = parsed.map { it.id },
            probedModels = parsed,
            detectedContextWindow = parsed.firstNotNullOfOrNull { it.contextWindow },
            unreadReason = modelsError?.kind?.takeIf { it.isNotBlank() } ?: error?.kind?.takeIf { it.isNotBlank() },
        )
    }
}

@Serializable
internal data class MemorySectionWire(val name: String = "", val description: String = "")

@Serializable
internal data class MemorySectionsListWire(val sections: List<MemorySectionWire> = emptyList())

@Serializable
internal data class WebSettingsResponseWire(
    val method: String = "auto",
    val model: String = "",
    val provider: String = "",
    @SerialName("fetch_method") val fetchMethod: String = "auto",
    @SerialName("fetch_provider") val fetchProvider: String = "",
    val keys: Map<String, Boolean> = emptyMap(),
    val providers: List<String> = emptyList(),
    @SerialName("fetch_providers") val fetchProviders: List<String> = emptyList(),
) {
    fun toDomain(): WebSearchPreferences = WebSearchPreferences(
        method = method,
        model = model,
        provider = provider,
        fetchMethod = fetchMethod,
        fetchProvider = fetchProvider,
        savedKeyProviders = keys.filterValues { it }.keys,
        searchProviders = providers.map { it.trim() }.filter { it.isNotEmpty() }.distinct(),
        fetchProviders = fetchProviders.map { it.trim() }.filter { it.isNotEmpty() }.distinct(),
    )
}

@Serializable
internal data class WebSettingsUpdateWire(
    val method: String,
    val model: String,
    val provider: String,
    @SerialName("fetch_method") val fetchMethod: String,
    @SerialName("fetch_provider") val fetchProvider: String,
    val keys: Map<String, String> = emptyMap(),
)

@Serializable
internal data class UsageCellWire(
    @SerialName("user_id") val userId: String = "",
    @SerialName("user_name") val userName: String = "",
    val model: String = "",
    val calls: Long = 0L,
    @SerialName("prompt_tokens") val promptTokens: Long = 0L,
    @SerialName("completion_tokens") val completionTokens: Long = 0L,
    @SerialName("cached_tokens") val cachedTokens: Long = 0L,
    @SerialName("total_tokens") val totalTokens: Long = 0L,
    val failures: Long = 0L,
    @SerialName("cost_usd") val costUsd: Double = 0.0,
)

@Serializable
internal data class PriorityOrderEntryWire(val channel: String, val upstream: String)

@Serializable
internal data class ModelPriorityOrderWire(val enabled: Boolean, val order: List<PriorityOrderEntryWire>)

@Serializable
internal data class ModelPriorityPatchWire(val version: Long, val priority: ModelPriorityOrderWire)

@Serializable
internal data class ModelBindWire(
    val version: Long,
    val channel: String,
    val upstream: String,
    val formats: List<String>? = null,
)

internal fun buildUsageReportFromCells(cells: List<UsageCellWire>): UsageSummaryReport {
    val rows = cells.map { c ->
        UsageRow(
            userSub = c.userId,
            userName = c.userName,
            modelId = c.model,
            callCount = c.calls,
            inputTokens = c.promptTokens,
            cachedInputTokens = c.cachedTokens,
            outputTokens = c.completionTokens,
            totalTokens = if (c.totalTokens > 0L) c.totalTokens else c.promptTokens + c.completionTokens,
            estimatedCostUsd = c.costUsd,
            failedCount = c.failures,
        )
    }
    val totals = UsageTotals(
        callCount = rows.sumOf { it.callCount },
        inputTokens = rows.sumOf { it.inputTokens },
        cachedInputTokens = rows.sumOf { it.cachedInputTokens },
        outputTokens = rows.sumOf { it.outputTokens },
        totalTokens = rows.sumOf { it.effectiveTotalTokens },
        estimatedCostUsd = rows.sumOf { it.estimatedCostUsd },
        failedCount = rows.sumOf { it.failedCount },
    )
    return UsageSummaryReport(rows = rows, totals = totals)
}

internal fun encodeCreateChannelPayload(request: ChannelMutationRequest): String = buildJsonObject {
    put("client_key", request.clientKey?.trim().orEmpty())
    put("name", request.name)
    put("base_url", request.baseUrl)
    putJsonArray("formats") { request.formats.ifEmpty { listOf("openai") }.forEach { add(it) } }
    putJsonObject("location") { put("kind", "server") }
    put("inline_images", request.inlineImages)
    val trimmedKey = request.apiKey?.trim().orEmpty()
    if (trimmedKey.isNotEmpty()) putJsonObject("key") { put("plain", trimmedKey) }
    else put("no_key", true)
}.toString()

internal fun encodeUpdateChannelPayload(request: ChannelMutationRequest): String = buildJsonObject {
    put("version", request.version ?: 1L)
    put("name", request.name)
    put("inline_images", request.inlineImages)
    putJsonObject("endpoint") { put("base_url", request.baseUrl) }
    putJsonArray("formats") { request.formats.ifEmpty { listOf("openai") }.forEach { add(it) } }
    val trimmedKey = request.apiKey?.trim().orEmpty()
    if (trimmedKey.isNotEmpty()) putJsonObject("key") { put("plain", trimmedKey) }
}.toString()

internal fun encodeProbeChannelPayload(request: ChannelProbeRequest): String = buildJsonObject {
    val savedChannel = request.channel?.trim()?.takeIf { it.isNotEmpty() }
    val trimmedKey = request.apiKey?.trim()?.takeIf { it.isNotEmpty() }
    if (savedChannel != null) {
        put("channel", savedChannel)
        if (trimmedKey != null) put("api_key", trimmedKey)
    } else {
        put("base_url", request.baseUrl?.trim().orEmpty())
        putJsonArray("formats") { request.formats.ifEmpty { listOf("openai") }.forEach { add(it) } }
        putJsonObject("endpoints") {}
        if (trimmedKey != null) put("api_key", trimmedKey)
        putJsonObject("location") { put("kind", "server") }
    }
}.toString()

internal fun encodeAddChannelUnlinkedPayload(version: Long, upstream: String, formats: List<String>?): String = buildJsonObject {
    put("version", version)
    put("upstream", upstream)
    if (formats != null) putJsonArray("formats") { formats.forEach { add(it) } }
}.toString()
