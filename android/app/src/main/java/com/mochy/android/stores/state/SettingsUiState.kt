package com.mochy.android.stores.state

import com.mochy.android.domain.auth.UserInfo
import com.mochy.android.domain.session.AgentPreset
import com.mochy.android.domain.session.ChannelConfig
import com.mochy.android.domain.session.ChannelMutationRequest
import com.mochy.android.domain.session.ChannelPreset
import com.mochy.android.domain.session.ChannelProbeResult
import com.mochy.android.domain.session.MemorySectionDescriptor
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.domain.session.ModelChannelBinding
import com.mochy.android.domain.session.RoutingPolicy
import com.mochy.android.domain.session.UsageSummaryReport
import com.mochy.android.domain.session.WebSearchPreferences
import com.mochy.android.domain.workspace.PairedMachine

/**
 * Atomic pairing of a channel connectivity probe result and the canonical request signature it
 * matches so probe results and signatures can never drift out of sync across migrations or clears.
 */
data class StoredChannelProbe(
    val signature: String,
    val result: ChannelProbeResult,
)

/**
 * Immutable UI snapshot covering Settings admin state, live in-memory drafts, probe results
 * with signatures, load-baseline gates, and per-slot monotonic draft revisions.
 */
data class SettingsUiState(
    val account: UserInfo? = null,
    val models: List<ModelCatalogEntry> = emptyList(),
    val channels: List<ChannelConfig> = emptyList(),
    val channelPresets: List<ChannelPreset> = emptyList(),
    val probes: Map<String, StoredChannelProbe> = emptyMap(),
    val routingPolicy: RoutingPolicy? = null,
    val memorySections: List<MemorySectionDescriptor> = emptyList(),
    val webSearch: WebSearchPreferences = WebSearchPreferences(),
    val pairedDevices: List<PairedMachine> = emptyList(),
    val usageReport: UsageSummaryReport? = null,
    val activeSectionSlug: String? = null,
    val activeEditorKey: String? = null,
    val generalDraft: GeneralSettingsDraft? = null,
    val webSearchDraft: WebSearchSettingsDraft? = null,
    val editorDrafts: Map<String, SettingsEditorDraftState> = emptyMap(),
    val slotDraftRevisions: Map<String, Long> = emptyMap(),
    val hasLoadedAccountPolicy: Boolean = false,
    val hasLoadedWebSearch: Boolean = false,
    val draftRevision: Long = 0L,
    val discardSeq: Long = 0L,
    val isDirty: Boolean = false,
    val isSaving: Boolean = false,
    val isLoading: Boolean = false,
    val isProbing: Boolean = false,
    val errorMessage: String? = null,
    val statusMessage: String? = null,
) {
    fun draftRevisionFor(slotKey: String): Long = slotDraftRevisions[slotKey] ?: 0L

    fun probeResultFor(probeKey: String, expectedSignature: String): ChannelProbeResult? =
        probes[probeKey]?.takeIf { it.signature == expectedSignature }?.result

    internal fun shouldClearDraft(slotKey: String?, submittedDraftRevision: Long?): Boolean =
        submittedDraftRevision == null ||
            (slotKey != null && draftRevisionFor(slotKey) == submittedDraftRevision) ||
            (slotKey == null && draftRevision == submittedDraftRevision)

    private fun hasRemainingDirtyDrafts(
        drafts: Map<String, SettingsEditorDraftState> = editorDrafts,
        general: GeneralSettingsDraft? = generalDraft,
        webSearch: WebSearchSettingsDraft? = webSearchDraft,
    ): Boolean = drafts.values.any { it.isDirty } || general != null || webSearch != null

    private fun resolveDraftsAfterSave(
        editorRouteKey: String?,
        submittedDraftRevision: Long?,
        instanceMatches: Boolean,
        mergeDraft: (SettingsEditorDraftState) -> SettingsEditorDraftState,
    ): Pair<Map<String, SettingsEditorDraftState>, Boolean> {
        val curDraft = editorRouteKey?.let { editorDrafts[it] }
        val clear = shouldClearDraft(editorRouteKey, submittedDraftRevision)
        val nextDrafts = when {
            editorRouteKey == null || !instanceMatches -> editorDrafts
            clear -> editorDrafts - editorRouteKey
            curDraft != null -> editorDrafts + (editorRouteKey to mergeDraft(curDraft))
            else -> editorDrafts
        }
        val nextDirty = hasRemainingDirtyDrafts(drafts = nextDrafts)
        return nextDrafts to nextDirty
    }

    internal fun withProbeCompleted(
        key: String,
        signature: String,
        result: ChannelProbeResult,
        draftInstanceId: String?,
        stillProbing: Boolean,
    ): SettingsUiState {
        val validRemoteIds = if (result.reachable && result.isAuthValid) result.remoteModels.toSet() else emptySet()
        val importedModelIds = models.mapTo(HashSet()) { it.id }
        val nextDrafts = reconcileChannelDrafts(key, draftInstanceId) { chDraft ->
            when {
                validRemoteIds.isEmpty() ->
                    if (chDraft.selectedRemoteModels.isEmpty()) chDraft else chDraft.copy(selectedRemoteModels = emptySet())
                !chDraft.isEdit && !chDraft.hasAutoSelectedProbeModels && chDraft.selectedRemoteModels.isEmpty() -> {
                    val autoSelected = result.probedModels.asSequence()
                        .filter { pm -> pm.match?.trim()?.takeIf { it.isNotEmpty() } in importedModelIds }
                        .map { it.id }
                        .toSet()
                    chDraft.copy(selectedRemoteModels = autoSelected, hasAutoSelectedProbeModels = true)
                }
                else -> {
                    val nextSel = chDraft.selectedRemoteModels.intersect(validRemoteIds)
                    if (nextSel != chDraft.selectedRemoteModels) chDraft.copy(selectedRemoteModels = nextSel) else chDraft
                }
            }
        }
        return copy(
            probes = probes + (key to StoredChannelProbe(signature = signature, result = result)),
            editorDrafts = nextDrafts,
            isProbing = stillProbing,
        )
    }

    internal fun withProbeFailed(
        key: String,
        draftInstanceId: String?,
        error: String,
        stillProbing: Boolean,
    ): SettingsUiState {
        val nextDrafts = reconcileChannelDrafts(key, draftInstanceId) { chDraft ->
            if (chDraft.selectedRemoteModels.isEmpty()) chDraft else chDraft.copy(selectedRemoteModels = emptySet())
        }
        return copy(probes = probes - key, editorDrafts = nextDrafts, isProbing = stillProbing, errorMessage = error)
    }

    private fun reconcileChannelDrafts(
        probeKey: String,
        draftInstanceId: String?,
        transform: (SettingsChannelDraft) -> SettingsChannelDraft,
    ): Map<String, SettingsEditorDraftState> {
        var changed = false
        val updated = editorDrafts.mapValues { (_, draft) ->
            val chDraft = draft as? SettingsChannelDraft
            if (chDraft != null && chDraft.probeKey == probeKey &&
                (draftInstanceId == null || chDraft.draftInstanceId == draftInstanceId)
            ) {
                val next = transform(chDraft)
                if (next != chDraft) {
                    changed = true
                    next
                } else {
                    draft
                }
            } else {
                draft
            }
        }
        return if (changed) updated else editorDrafts
    }

    internal fun withCommittedCreatedChannel(
        created: ChannelConfig,
        editorRouteKey: String?,
        submittedDraftInstanceId: String?,
        submittedApiKey: String?,
        remainingRemoteModels: Set<String>,
        migratedProbe: ChannelProbeResult?,
        oldProbeKey: String? = null,
        submittedProbeSignature: String? = null,
    ): SettingsUiState {
        val nextChannels = upsertChannelList(created)
        val curDraft = editorRouteKey?.let { editorDrafts[it] as? SettingsChannelDraft }
        val sameDraftInstance = editorRouteKey != null && curDraft != null &&
            (submittedDraftInstanceId == null || curDraft.draftInstanceId == submittedDraftInstanceId)
        val sigMatches = !sameDraftInstance ||
            submittedProbeSignature == null ||
            curDraft!!.probeSignature == submittedProbeSignature
        val candidateDraft = if (sameDraftInstance) {
            curDraft!!.withMergedSavedBaseline(
                saved = created,
                submittedApiKey = submittedApiKey,
                remainingRemoteModels = if (sigMatches) remainingRemoteModels else emptySet(),
            )
        } else {
            null
        }
        val mergedDraft = if (candidateDraft != null && (!sigMatches || candidateDraft.hasConnectionChanges)) {
            candidateDraft.copy(selectedRemoteModels = emptySet(), hasAutoSelectedProbeModels = false)
        } else {
            candidateDraft
        }
        val nextDrafts = if (editorRouteKey != null && mergedDraft != null) {
            editorDrafts + (editorRouteKey to mergedDraft)
        } else {
            editorDrafts
        }
        val connectionStillMatches = when {
            migratedProbe == null -> false
            sameDraftInstance -> sigMatches && !mergedDraft!!.hasConnectionChanges
            editorRouteKey == null -> true
            else -> false
        }
        val nextProbes = if (connectionStillMatches && migratedProbe != null) {
            val migratedSig = mergedDraft?.probeSignature
                ?: buildChannelProbeSignature(created.id, null, null, emptyList(), submittedDraftInstanceId)
            val cleaned = if (oldProbeKey != null && oldProbeKey != created.id) probes - oldProbeKey else probes
            cleaned + (created.id to StoredChannelProbe(signature = migratedSig, result = migratedProbe))
        } else if (sameDraftInstance && oldProbeKey != null && oldProbeKey != created.id &&
            probes[oldProbeKey]?.signature == submittedProbeSignature
        ) {
            probes - oldProbeKey
        } else {
            probes
        }
        return copy(channels = nextChannels, editorDrafts = nextDrafts, probes = nextProbes)
    }

    internal fun withRemoteModelBound(
        channel: ChannelConfig,
        boundModel: ModelCatalogEntry?,
        remoteId: String,
        editorRouteKey: String?,
        submittedDraftInstanceId: String?,
    ): SettingsUiState {
        val nextChannels = upsertChannelList(channel)
        val nextModels = if (boundModel != null) upsertModelList(boundModel) else models
        val curDraft = editorRouteKey?.let { editorDrafts[it] as? SettingsChannelDraft }
        val nextDrafts = if (editorRouteKey != null && curDraft != null &&
            (submittedDraftInstanceId == null || curDraft.draftInstanceId == submittedDraftInstanceId)
        ) {
            editorDrafts + (editorRouteKey to curDraft.copy(
                resourceId = channel.id,
                resourceVersion = channel.version,
                selectedRemoteModels = curDraft.selectedRemoteModels - remoteId,
                boundRemoteModels = curDraft.boundRemoteModels + remoteId,
            ))
        } else {
            editorDrafts
        }
        return copy(channels = nextChannels, models = nextModels, editorDrafts = nextDrafts)
    }

    internal fun withUpsertedModel(
        saved: ModelCatalogEntry,
        submittedDraftRevision: Long? = null,
        editorRouteKey: String? = null,
        submittedDraftInstanceId: String? = null,
        status: String? = null,
        savedBindings: List<ModelChannelBinding>? = null,
    ): SettingsUiState {
        val nextModels = upsertModelList(saved)
        if (status == null) return copy(models = nextModels)
        val curDraft = editorRouteKey?.let { editorDrafts[it] }
        val instanceMatches = submittedDraftInstanceId == null ||
            (curDraft is SettingsModelDraft && curDraft.draftInstanceId == submittedDraftInstanceId)
        val (nextDrafts, nextDirty) = resolveDraftsAfterSave(editorRouteKey, submittedDraftRevision, instanceMatches) { d ->
            when (d) {
                is SettingsModelDraft -> d.withMergedSavedBaseline(saved)
                is SettingsBindingDraft -> d.withMergedSavedBaseline(saved, savedBindings)
                else -> d
            }
        }
        return copy(models = nextModels, editorDrafts = nextDrafts, isDirty = nextDirty, statusMessage = status)
    }

    internal fun withUpsertedChannel(
        saved: ChannelConfig,
        submittedDraftRevision: Long?,
        editorRouteKey: String?,
        submittedDraftInstanceId: String? = null,
        submittedApiKey: String? = null,
        boundModels: List<ModelCatalogEntry> = emptyList(),
        status: String,
    ): SettingsUiState {
        val nextChannels = upsertChannelList(saved)
        val nextModels = boundModels.fold(models) { acc, m ->
            if (acc.any { it.id == m.id }) acc.map { if (it.id == m.id) m else it } else acc + m
        }
        val curDraft = editorRouteKey?.let { editorDrafts[it] as? SettingsChannelDraft }
        val instanceMatches = submittedDraftInstanceId == null || curDraft?.draftInstanceId == submittedDraftInstanceId
        val (nextDrafts, nextDirty) = resolveDraftsAfterSave(editorRouteKey, submittedDraftRevision, instanceMatches) { d ->
            if (d is SettingsChannelDraft) d.withMergedSavedBaseline(saved, submittedApiKey) else d
        }
        return copy(channels = nextChannels, models = nextModels, editorDrafts = nextDrafts, isDirty = nextDirty, statusMessage = status)
    }

    internal fun withMergedAgentDraft(
        editorRouteKey: String,
        submittedDraftRevision: Long?,
        submittedDraftInstanceId: String,
        savedPreset: AgentPreset,
    ): SettingsUiState {
        val curDraft = editorDrafts[editorRouteKey] as? SettingsAgentDraft ?: return this
        if (curDraft.draftInstanceId != submittedDraftInstanceId) return this
        val (nextDrafts, nextDirty) = resolveDraftsAfterSave(editorRouteKey, submittedDraftRevision, true) { d ->
            if (d is SettingsAgentDraft) d.withMergedSavedBaseline(savedPreset) else d
        }
        return copy(editorDrafts = nextDrafts, isDirty = nextDirty)
    }

    internal fun withUpdatedRoutingPolicy(updated: RoutingPolicy, submittedDraftRevision: Long?, status: String): SettingsUiState {
        val clear = shouldClearDraft(SettingsDraftSlots.GENERAL, submittedDraftRevision)
        val nextDraft = if (clear) null else generalDraft
        val nextDirty = (nextDraft?.isDirtyAgainst(updated) == true) || hasRemainingDirtyDrafts(general = null)
        return copy(routingPolicy = updated, hasLoadedAccountPolicy = true, generalDraft = nextDraft, isDirty = nextDirty, statusMessage = status)
    }

    internal fun withSavedWebSearch(
        saved: WebSearchPreferences,
        submittedKeys: Map<String, String>,
        submittedDraftRevision: Long?,
        status: String,
    ): SettingsUiState {
        val clear = shouldClearDraft(SettingsDraftSlots.WEB_SEARCH, submittedDraftRevision)
        val nextDraft = if (clear) null else webSearchDraft?.withSubmittedKeysCleared(submittedKeys)
        val nextDirty = (nextDraft?.isDirtyAgainst(saved) == true) || hasRemainingDirtyDrafts(webSearch = null)
        return copy(webSearch = saved, hasLoadedWebSearch = true, webSearchDraft = nextDraft, isDirty = nextDirty, statusMessage = status)
    }

    private fun upsertModelList(saved: ModelCatalogEntry): List<ModelCatalogEntry> =
        if (models.any { it.id == saved.id }) models.map { if (it.id == saved.id) saved else it } else models + saved

    private fun upsertChannelList(saved: ChannelConfig): List<ChannelConfig> =
        if (channels.any { it.id == saved.id }) channels.map { if (it.id == saved.id) saved else it } else channels + saved

    internal fun withRemovedEditorDraft(key: String, probeKey: String?, stillProbing: Boolean): SettingsUiState {
        val removed = editorDrafts[key]
        if (removed == null && probeKey == null) return this
        val nextRev = if (removed != null) draftRevision + 1L else draftRevision
        return copy(
            editorDrafts = if (removed != null) editorDrafts - key else editorDrafts,
            probes = if (probeKey != null) probes - probeKey else probes,
            isProbing = stillProbing,
            slotDraftRevisions = if (removed != null) slotDraftRevisions + (key to nextRev) else slotDraftRevisions,
            draftRevision = nextRev,
        )
    }

    internal fun withClearedAllDrafts(discardAll: Boolean): SettingsUiState {
        val nextRev = draftRevision + 1L
        val bumped = (slotDraftRevisions.keys + editorDrafts.keys + SettingsDraftSlots.GENERAL + SettingsDraftSlots.WEB_SEARCH)
            .associateWith { nextRev }
        return copy(
            activeEditorKey = if (discardAll) null else activeEditorKey,
            generalDraft = null,
            webSearchDraft = null,
            editorDrafts = emptyMap(),
            slotDraftRevisions = bumped,
            draftRevision = nextRev,
            isProbing = false,
            isDirty = if (discardAll) false else isDirty,
            discardSeq = if (discardAll) discardSeq + 1L else discardSeq,
        )
    }
}

internal fun needsChannelMetadataPatch(existing: ChannelConfig?, request: ChannelMutationRequest): Boolean =
    existing == null ||
        request.name != existing.name ||
        request.baseUrl != existing.baseUrl ||
        request.formats.ifEmpty { listOf("openai") } != existing.requestFormats.ifEmpty { listOf("openai") } ||
        request.inlineImages != existing.inlineImages ||
        !request.apiKey.isNullOrBlank()

internal fun ChannelConfig.withAppendedBinding(
    modelId: String,
    upstreamId: String,
    format: String,
): ChannelConfig {
    if (bindings.any { it.modelId == modelId && it.upstreamModelId == upstreamId }) return this
    return copy(
        bindings = bindings + ModelChannelBinding(
            channelId = id,
            modelId = modelId,
            upstreamModelId = upstreamId,
            requestFormat = format,
            priority = bindings.size,
        ),
    )
}

internal fun ChannelConfig.withMergedBindingsFrom(previous: ChannelConfig): ChannelConfig {
    if (previous.bindings.isEmpty()) return this
    val existingKeys = bindings.mapTo(HashSet()) { it.modelId to it.upstreamModelId }
    val missing = previous.bindings.filterNot { (it.modelId to it.upstreamModelId) in existingKeys }
    return if (missing.isEmpty()) this else copy(bindings = bindings + missing)
}
