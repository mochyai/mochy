package com.mochy.android.transport.api

import com.mochy.android.domain.auth.UserInfo
import com.mochy.android.domain.session.ChannelBalance
import com.mochy.android.domain.session.ChannelConfig
import com.mochy.android.domain.session.ChannelMutationRequest
import com.mochy.android.domain.session.ChannelPreset
import com.mochy.android.domain.session.ChannelProbeRequest
import com.mochy.android.domain.session.ChannelProbeResult
import com.mochy.android.domain.session.MemorySectionDescriptor
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.domain.session.ModelChannelBinding
import com.mochy.android.domain.session.ModelMutationRequest
import com.mochy.android.domain.session.ModelPriorityRef
import com.mochy.android.domain.session.RoutingPolicy
import com.mochy.android.domain.session.ServerSyncedPreferences
import com.mochy.android.domain.session.ThinkingLevelsPatch
import com.mochy.android.domain.session.UsageSummaryReport
import com.mochy.android.domain.session.WebSearchPreferences
import com.mochy.android.domain.workspace.PairedMachine
import com.mochy.android.transport.http.HTTPClient
import java.util.concurrent.ConcurrentHashMap
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObjectBuilder
import kotlinx.serialization.json.add
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonArray

/**
 * Settings and admin API client covering user account & time-zone, server-synced preferences,
 * models/channels CRUD + probe + priority bindings, memory sections, web search preferences,
 * paired/push device revocation, and admin usage summaries.
 */
class SettingsAdminClient(
    private val httpClient: HTTPClient,
) {
    // Maps model key and catalog resource id to the backend catalog resource id for `/api/catalog/{id}`.
    private val catalogIdsByKey = ConcurrentHashMap<String, String>()
    // Retains server-declared model-level `priority.order` keyed by model key and catalog resource id.
    private val priorityOrdersByKey = ConcurrentHashMap<String, List<ModelPriorityRef>>()
    // Tracks committed binding state after each partial step so retries skip already-applied diffs.
    private val committedBindingsByKey = ConcurrentHashMap<String, CommittedBindings>()

    private data class CommittedBindings(val version: Long, val bindings: List<ModelChannelBinding>)

    fun modelPriorityOrder(modelIdOrKey: String): List<ModelPriorityRef> =
        priorityOrdersByKey[modelIdOrKey].orEmpty()

    fun clearModelPriorityOrders() {
        priorityOrdersByKey.clear()
        committedBindingsByKey.clear()
    }

    suspend fun fetchAccountInfo(): UserInfo =
        httpClient.decodeJson(httpClient.getText("/api/auth/userinfo"), "account userinfo")

    suspend fun fetchTimeZone(): String =
        httpClient.decodeJson<TimeZoneWire>(httpClient.getText("/api/user/time-zone"), "user time zone").timeZone

    suspend fun updateTimeZone(ianaTimeZone: String): String {
        val body = httpClient.json.encodeToString(TimeZoneWire(timeZone = ianaTimeZone.trim()))
        val raw = httpClient.putJsonText("/api/user/time-zone", body)
        return httpClient.decodeJson<TimeZoneWire>(raw, "updated user time zone").timeZone
    }

    suspend fun fetchServerSyncedPreferences(): ServerSyncedPreferences {
        val mem = httpClient.decodeJson<MemorySettingsWire>(httpClient.getText("/api/memory/settings"), "memory settings")
        val consent = httpClient.decodeJson<ExperienceConsentWire>(
            httpClient.getText("/api/experience/consent"),
            "experience consent",
        )
        val model = httpClient.decodeJson<ModelSettingsWire>(httpClient.getText("/api/model/settings"), "model settings")
        return ServerSyncedPreferences(
            memoryEnabled = mem.enabled,
            memoryModel = mem.model,
            memoryDefaultModel = mem.defaultModel,
            memoryRetryAt = mem.retryAt.orEmpty(),
            experienceImprovementEnabled = consent.enabled,
            manualChannelSwitch = model.manualChannelSwitch,
            defaultImageModel = model.defaultImageModel,
            titleSummaryEnabled = model.titleSummaryEnabled,
            titleSummaryModel = model.titleSummaryModel,
        )
    }

    suspend fun updateMemorySettings(enabled: Boolean? = null, model: String? = null) {
        httpClient.putJsonText("/api/memory/settings", httpClient.json.encodeToString(MemorySettingsPatchWire(enabled, model)))
    }

    suspend fun updateExperienceConsent(enabled: Boolean) {
        httpClient.putJsonText("/api/experience/consent", httpClient.json.encodeToString(ExperienceConsentWire(enabled)))
    }

    suspend fun updateModelSettings(
        manualChannelSwitch: Boolean? = null,
        defaultImageModel: String? = null,
        titleSummaryEnabled: Boolean? = null,
        titleSummaryModel: String? = null,
    ) {
        val body = httpClient.json.encodeToString(
            ModelSettingsPatchWire(manualChannelSwitch, defaultImageModel, titleSummaryEnabled, titleSummaryModel),
        )
        httpClient.putJsonText("/api/model/settings", body)
    }

    suspend fun fetchRoutingPolicy(): RoutingPolicy =
        httpClient.decodeJson<RoutingPolicyWire>(httpClient.getText("/api/routing-policy"), "routing policy").toDomain()

    suspend fun updateRoutingPolicy(policy: RoutingPolicy): RoutingPolicy {
        val body = httpClient.json.encodeToString(
            RoutingPolicyWire(policy.stickyTtlSec, policy.slowTtftSec, policy.slowTtftAction == "auto", policy.firstFrameTimeoutSec),
        )
        val raw = httpClient.putJsonText("/api/routing-policy", body)
        return httpClient.decodeJson<RoutingPolicyWire>(raw, "updated routing policy")
            .toDomain(manualChannelSwitch = policy.manualChannelSwitch)
    }

    suspend fun listModels(): List<ModelCatalogEntry> =
        httpClient.decodeJson<List<CatalogModelWire>>(httpClient.getText("/api/models"), "models list")
            .map(::rememberAndConvertModel)

    suspend fun createModel(request: ModelMutationRequest): ModelCatalogEntry {
        val raw = httpClient.postJsonText("/api/catalog", encodeCreateModel(request))
        return decodeAndRememberModel(raw, "created model")
    }

    suspend fun updateModel(modelId: String, request: ModelMutationRequest): ModelCatalogEntry {
        val catalogId = resolveCatalogId(modelId)
        val raw = httpClient.patchJsonText("/api/catalog/${encodePathSegment(catalogId)}", encodeUpdateModel(request))
        return decodeAndRememberModel(raw, "updated model")
    }

    suspend fun deleteModel(modelId: String, version: Long) {
        val catalogId = resolveCatalogId(modelId)
        httpClient.deleteText("/api/catalog/${encodePathSegment(catalogId)}", mapOf("version" to version.toString()))
        catalogIdsByKey.remove(modelId); catalogIdsByKey.remove(catalogId)
        priorityOrdersByKey.remove(modelId); priorityOrdersByKey.remove(catalogId)
        clearCommittedBindings(modelId, catalogId)
    }

    /**
     * Applies binding additions, removals, and format changes sequentially while chaining each
     * server-returned model `version`, then persists `priority.order` with the latest version.
     */
    suspend fun syncModelBindings(
        modelId: String,
        initialVersion: Long,
        priorityEnabled: Boolean,
        initialBindings: List<ModelChannelBinding>,
        orderedBindings: List<ModelChannelBinding>,
        onIntermediate: ((ModelCatalogEntry) -> Unit)? = null,
    ): ModelCatalogEntry {
        val catalogId = resolveCatalogId(modelId)
        val cached = committedBindingsByKey[catalogId] ?: committedBindingsByKey[modelId]
        val seed = if (cached != null && cached.version == initialVersion) cached.bindings else initialBindings
        val initialNorm = seed.map { it.normalizedForModel(modelId) }
        val desiredNorm = orderedBindings.map { it.normalizedForModel(modelId) }
        val initialByKey = initialNorm.associateBy { it.channelId to it.upstreamModelId }
        val desiredByKey = desiredNorm.associateBy { it.channelId to it.upstreamModelId }
        val committed = initialNorm.toMutableList()
        var currentVersion = initialVersion

        fun commitStep(updated: ModelCatalogEntry) {
            currentVersion = updated.version
            val snapshot = CommittedBindings(currentVersion, committed.toList())
            committedBindingsByKey[modelId] = snapshot
            committedBindingsByKey[catalogId] = snapshot
            if (updated.id.isNotBlank()) committedBindingsByKey[updated.id] = snapshot
            onIntermediate?.invoke(updated)
        }

        for (removed in initialNorm) {
            val key = removed.channelId to removed.upstreamModelId
            if (key !in desiredByKey) {
                val updated = unbindModelFromChannel(modelId, currentVersion, removed.channelId, removed.upstreamModelId)
                committed.removeAll { it.channelId == key.first && it.upstreamModelId == key.second }
                commitStep(updated)
            }
        }
        for (added in desiredNorm) {
            val key = added.channelId to added.upstreamModelId
            if (key !in initialByKey) {
                val formats = added.requestFormat.takeIf { it.isNotBlank() }?.let(::listOf)
                val updated = bindModelToChannel(modelId, currentVersion, added.channelId, added.upstreamModelId, formats)
                committed.removeAll { it.channelId == key.first && it.upstreamModelId == key.second }
                committed.add(added)
                commitStep(updated)
            }
        }
        for (target in desiredNorm) {
            val prev = initialByKey[target.channelId to target.upstreamModelId] ?: continue
            if (prev.requestFormat != target.requestFormat && target.requestFormat.isNotBlank()) {
                val updated = updateModelBindingFormats(modelId, currentVersion, target.channelId, target.upstreamModelId, listOf(target.requestFormat))
                val idx = committed.indexOfFirst { it.channelId == target.channelId && it.upstreamModelId == target.upstreamModelId }
                if (idx >= 0) committed[idx] = target else committed.add(target)
                commitStep(updated)
            }
        }
        return updateModelChannelBindings(modelId, currentVersion, priorityEnabled, desiredNorm).also {
            clearCommittedBindings(modelId, catalogId, it.id)
        }
    }

    private fun clearCommittedBindings(vararg keys: String) {
        for (key in keys) if (key.isNotBlank()) committedBindingsByKey.remove(key)
    }

    suspend fun updateModelChannelBindings(
        modelId: String,
        version: Long,
        priorityEnabled: Boolean,
        orderedBindings: List<ModelChannelBinding>,
    ): ModelCatalogEntry {
        val catalogId = resolveCatalogId(modelId)
        val priority = ModelPriorityOrderWire(priorityEnabled, orderedBindings.map { PriorityOrderEntryWire(it.channelId, it.upstreamModelId) })
        val raw = httpClient.patchJsonText("/api/catalog/${encodePathSegment(catalogId)}", httpClient.json.encodeToString(ModelPriorityPatchWire(version, priority)))
        return decodeAndRememberModel(raw, "model priority bindings")
    }

    suspend fun bindModelToChannel(
        modelId: String,
        version: Long,
        channelId: String,
        upstreamModelId: String,
        formats: List<String>? = null,
    ): ModelCatalogEntry {
        val catalogId = resolveCatalogId(modelId)
        val body = httpClient.json.encodeToString(ModelBindWire(version, channelId, upstreamModelId, formats))
        val raw = httpClient.postJsonText("/api/catalog/${encodePathSegment(catalogId)}/bind", body)
        return decodeAndRememberModel(raw, "bound model channel")
    }

    suspend fun updateModelBindingFormats(
        modelId: String,
        version: Long,
        channelId: String,
        upstreamModelId: String,
        formats: List<String>,
    ): ModelCatalogEntry {
        val catalogId = resolveCatalogId(modelId)
        val body = httpClient.json.encodeToString(ModelBindWire(version, channelId, upstreamModelId, formats))
        val raw = httpClient.putJsonText("/api/catalog/${encodePathSegment(catalogId)}/bindings", body)
        return decodeAndRememberModel(raw, "updated model binding formats")
    }

    suspend fun unbindModelFromChannel(
        modelId: String,
        version: Long,
        channelId: String,
        upstreamModelId: String,
    ): ModelCatalogEntry {
        val catalogId = resolveCatalogId(modelId)
        val body = httpClient.json.encodeToString(ModelBindWire(version, channelId, upstreamModelId))
        val raw = httpClient.postJsonText("/api/catalog/${encodePathSegment(catalogId)}/unbind", body)
        return decodeAndRememberModel(raw, "unbound model channel")
    }

    private fun resolveCatalogId(modelIdOrKey: String): String =
        catalogIdsByKey[modelIdOrKey] ?: modelIdOrKey

    private fun decodeAndRememberModel(raw: String, label: String): ModelCatalogEntry =
        rememberAndConvertModel(httpClient.decodeJson<CatalogModelWire>(raw, label))

    private fun rememberAndConvertModel(wire: CatalogModelWire): ModelCatalogEntry {
        val order = wire.priorityRefs()
        if (wire.id.isNotBlank()) {
            if (wire.key.isNotBlank()) {
                catalogIdsByKey[wire.key] = wire.id
                priorityOrdersByKey[wire.key] = order
            }
            catalogIdsByKey[wire.id] = wire.id
            priorityOrdersByKey[wire.id] = order
        } else if (wire.key.isNotBlank()) {
            priorityOrdersByKey[wire.key] = order
        }
        return wire.toDomain()
    }

    private fun ModelChannelBinding.normalizedForModel(modelId: String): ModelChannelBinding =
        copy(
            modelId = modelId,
            upstreamModelId = upstreamModelId.trim().ifEmpty { modelId },
        )

    private fun encodeCreateModel(request: ModelMutationRequest): String = buildJsonObject {
        request.key?.takeIf { it.isNotBlank() }?.let { put("key", it) }
        putModelCommonFields(request)
    }.toString()

    private fun encodeUpdateModel(request: ModelMutationRequest): String = buildJsonObject {
        put("version", request.version ?: 1L)
        putModelCommonFields(request)
    }.toString()

    private fun JsonObjectBuilder.putModelCommonFields(request: ModelMutationRequest) {
        put("name", request.name); put("description", request.description)
        put("context_window", request.contextWindow); put("compaction_mode", request.compactionMode)
        put("compaction_threshold", request.compactionThreshold)
        when (val patch = request.thinkingLevels) {
            ThinkingLevelsPatch.Unchanged -> Unit
            ThinkingLevelsPatch.ResetToDefault -> put("thinking_levels", JsonNull)
            is ThinkingLevelsPatch.Custom -> putJsonArray("thinking_levels") { patch.levels.forEach { add(it) } }
        }
        put("instructions", request.instructions)
    }

    suspend fun listChannels(): List<ChannelConfig> =
        httpClient.decodeJson<List<ChannelConfigWire>>(httpClient.getText("/api/channels"), "channels list").map { it.toDomain() }

    suspend fun listChannelPresets(): List<ChannelPreset> =
        httpClient.decodeJson<List<ChannelPresetWire>>(httpClient.getText("/api/channels/presets"), "channel presets").map { it.toDomain() }

    suspend fun createChannel(request: ChannelMutationRequest): ChannelConfig =
        httpClient.decodeJson<ChannelConfigWire>(httpClient.postJsonText("/api/channels", encodeCreateChannelPayload(request)), "created channel").toDomain()

    suspend fun updateChannel(channelId: String, request: ChannelMutationRequest): ChannelConfig =
        httpClient.decodeJson<ChannelConfigWire>(httpClient.patchJsonText("/api/channels/${encodePathSegment(channelId)}", encodeUpdateChannelPayload(request)), "updated channel").toDomain()

    suspend fun deleteChannel(channelId: String, version: Long) {
        httpClient.deleteText("/api/channels/${encodePathSegment(channelId)}", mapOf("version" to version.toString()))
    }

    suspend fun addChannelUnlinkedModel(channelId: String, version: Long, upstream: String, formats: List<String>? = null): ChannelConfig {
        val raw = httpClient.postJsonText("/api/channels/${encodePathSegment(channelId)}/unlinked", encodeAddChannelUnlinkedPayload(version, upstream, formats))
        return httpClient.decodeJson<ChannelConfigWire>(raw, "channel unlinked model").toDomain()
    }

    suspend fun probeChannel(request: ChannelProbeRequest): ChannelProbeResult =
        httpClient.decodeJson<ChannelProbeWire>(httpClient.postJsonText("/api/channels/probe", encodeProbeChannelPayload(request)), "channel probe").toDomain()

    suspend fun fetchChannelBalance(channelId: String): ChannelBalance =
        httpClient.decodeJson<ChannelBalanceWire>(httpClient.getText("/api/channels/${encodePathSegment(channelId)}/balance"), "channel balance").toDomain()

    suspend fun fetchMemorySections(): List<MemorySectionDescriptor> {
        val raw = httpClient.getText("/api/memory/sections")
        return httpClient.decodeJson<MemorySectionsListWire>(raw, "memory sections").sections.map {
            MemorySectionDescriptor(id = it.name, title = it.name, description = it.description)
        }
    }

    suspend fun resetMemory() {
        httpClient.deleteText("/api/memory")
    }

    suspend fun fetchWebSearchPreferences(): WebSearchPreferences =
        httpClient.decodeJson<WebSettingsResponseWire>(httpClient.getText("/api/tools/web-settings"), "web search settings")
            .toDomain()

    suspend fun updateWebSearchPreferences(
        preferences: WebSearchPreferences,
        updatedKeys: Map<String, String> = emptyMap(),
    ): WebSearchPreferences {
        val body = httpClient.json.encodeToString(
            WebSettingsUpdateWire(preferences.method, preferences.model, preferences.provider, preferences.fetchMethod, preferences.fetchProvider, updatedKeys),
        )
        val raw = httpClient.putJsonText("/api/tools/web-settings", body)
        return httpClient.decodeJson<WebSettingsResponseWire>(raw, "updated web search settings").toDomain()
    }

    suspend fun listPairedDevices(): List<PairedMachine> =
        httpClient.decodeJson<MachinesListWire>(httpClient.getText("/api/machines"), "paired devices")
            .machines
            .map { it.toDomain() }

    suspend fun revokePairedDevice(machineId: String) {
        httpClient.deleteText("/api/machines/${encodePathSegment(machineId)}")
    }

    suspend fun fetchUsageSummary(fromIso: String? = null, toIso: String? = null): UsageSummaryReport {
        val raw = httpClient.getText(
            path = "/api/admin/usage/summary",
            query = mapOf("from" to fromIso?.takeIf { it.isNotBlank() }, "to" to toIso?.takeIf { it.isNotBlank() }),
        )
        val element = httpClient.parseJsonElementOrThrow(raw, "usage summary")
        return if (element is JsonArray) {
            buildUsageReportFromCells(httpClient.decodeJson(raw, "usage summary cells"))
        } else {
            httpClient.decodeJson(raw, "usage summary report")
        }
    }
}
