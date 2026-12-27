package com.mochy.android.stores.settings

import com.mochy.android.domain.session.ChannelConfig
import com.mochy.android.domain.session.ChannelMutationRequest
import com.mochy.android.domain.session.ChannelProbeResult
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.stores.state.SettingsChannelDraft
import com.mochy.android.stores.state.SettingsUiState
import com.mochy.android.stores.state.buildChannelProbeSignature
import com.mochy.android.stores.state.needsChannelMetadataPatch
import com.mochy.android.stores.state.withAppendedBinding
import com.mochy.android.stores.state.withMergedBindingsFrom
import com.mochy.android.transport.api.SettingsAdminClient
import com.mochy.android.transport.http.ApiError
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.update

internal data class ChannelSaveOutcome(
    val channel: ChannelConfig,
    val boundModels: List<ModelCatalogEntry>,
)

internal data class ChannelSaveSnapshot(
    val probeLookupKey: String,
    val submittedConnectionSignature: String,
    val submittedProbeResult: ChannelProbeResult?,
    val connectionAlreadyDiverged: Boolean,
)

/**
 * Synchronously captures the probe result and connection signature at `saveChannel` call time
 * before the async coroutine launches, detecting if the live draft already diverged from [request].
 */
internal fun captureChannelSaveSnapshot(
    state: SettingsUiState,
    request: ChannelMutationRequest,
    channelId: String?,
    editorRouteKey: String?,
    submittedDraftInstanceId: String?,
): ChannelSaveSnapshot {
    val probeLookupKey = channelId?.takeIf { it.isNotBlank() } ?: editorRouteKey?.takeIf { it.isNotBlank() } ?: "draft"
    val liveDraft = editorRouteKey?.let { state.editorDrafts[it] as? SettingsChannelDraft }
        ?.takeIf { submittedDraftInstanceId == null || it.draftInstanceId == submittedDraftInstanceId }
    val requestHasConnectionChanges = if (liveDraft != null && liveDraft.isEdit && !channelId.isNullOrBlank()) {
        liveDraft.copy(
            baseUrlInput = request.baseUrl,
            apiKeyInput = request.apiKey.orEmpty(),
            selectedFormats = request.formats,
        ).hasConnectionChanges
    } else {
        channelId.isNullOrBlank()
    }
    val submittedConnectionSignature = if (!requestHasConnectionChanges && !channelId.isNullOrBlank()) {
        buildChannelProbeSignature(channelId, null, null, emptyList(), submittedDraftInstanceId)
    } else {
        buildChannelProbeSignature(null, request.baseUrl, request.apiKey, request.formats, submittedDraftInstanceId)
    }
    val submittedProbeResult = state.probes[probeLookupKey]?.takeIf { it.signature == submittedConnectionSignature }?.result
        ?: editorRouteKey?.let { state.probes[it]?.takeIf { p -> p.signature == submittedConnectionSignature }?.result }
    val connectionAlreadyDiverged = liveDraft != null && liveDraft.probeSignature != submittedConnectionSignature
    return ChannelSaveSnapshot(
        probeLookupKey = probeLookupKey,
        submittedConnectionSignature = submittedConnectionSignature,
        submittedProbeResult = submittedProbeResult,
        connectionAlreadyDiverged = connectionAlreadyDiverged,
    )
}

private fun isLiveDraftConnectionDiverged(
    state: SettingsUiState,
    editorRouteKey: String?,
    submittedDraftInstanceId: String?,
    submittedConnectionSignature: String,
    afterCommit: Boolean,
): Boolean {
    val curDraft = editorRouteKey?.let { state.editorDrafts[it] as? SettingsChannelDraft }
        ?.takeIf { submittedDraftInstanceId == null || it.draftInstanceId == submittedDraftInstanceId }
        ?: return false
    return if (afterCommit) curDraft.hasConnectionChanges else curDraft.probeSignature != submittedConnectionSignature
}

/**
 * Executes channel creation/update followed by atomic catalog binding or unlinked-model
 * registration. Commits the created/patched channel into state before binding so partial bind
 * failures or catalog-fetch failures preserve the saved channel and remaining selections for retry
 * without duplicating channel creation or misclassifying imported catalog models as unlinked.
 */
internal suspend fun executeChannelSaveAndBind(
    settingsClient: SettingsAdminClient,
    state: MutableStateFlow<SettingsUiState>,
    request: ChannelMutationRequest,
    channelId: String?,
    editorRouteKey: String?,
    submittedDraftInstanceId: String?,
    submittedApiKey: String?,
    selectedRemoteModels: Set<String>,
    saveSnapshot: ChannelSaveSnapshot,
    isCurrent: () -> Boolean,
    bumpChannelsEpoch: () -> Unit,
    currentModelsEpoch: () -> Long,
    bumpModelsEpoch: () -> Unit,
): ChannelSaveOutcome {
    val probeLookupKey = saveSnapshot.probeLookupKey
    val submittedProbeSig = saveSnapshot.submittedConnectionSignature
    val probeResult = saveSnapshot.submittedProbeResult
    var connectionDiverged = saveSnapshot.connectionAlreadyDiverged ||
        isLiveDraftConnectionDiverged(state.value, editorRouteKey, submittedDraftInstanceId, submittedProbeSig, afterCommit = false)
    var committedDraft = false
    val commitChannel: (ChannelConfig, Boolean) -> Unit = { ch, updateDraft ->
        if (isCurrent()) {
            if (!connectionDiverged &&
                isLiveDraftConnectionDiverged(state.value, editorRouteKey, submittedDraftInstanceId, submittedProbeSig, afterCommit = false)
            ) {
                connectionDiverged = true
            }
            bumpChannelsEpoch()
            if (updateDraft) {
                committedDraft = true
                state.update {
                    it.withCommittedCreatedChannel(
                        ch,
                        editorRouteKey,
                        submittedDraftInstanceId,
                        submittedApiKey,
                        if (connectionDiverged) emptySet() else selectedRemoteModels,
                        if (connectionDiverged) null else probeResult,
                        probeLookupKey,
                        submittedProbeSig,
                    )
                }
            }
        }
    }
    val baseChannel = if (channelId.isNullOrBlank()) {
        settingsClient.createChannel(request).also { commitChannel(it, true) }
    } else {
        val existing = state.value.channels.firstOrNull { it.id == channelId }
        if (needsChannelMetadataPatch(existing, request) || selectedRemoteModels.isEmpty()) {
            settingsClient.updateChannel(channelId, request).also { commitChannel(it, selectedRemoteModels.isNotEmpty()) }
        } else {
            existing!!
        }
    }
    if (!connectionDiverged &&
        isLiveDraftConnectionDiverged(state.value, editorRouteKey, submittedDraftInstanceId, submittedProbeSig, afterCommit = committedDraft)
    ) {
        connectionDiverged = true
    }
    if (connectionDiverged || selectedRemoteModels.isEmpty() || !isCurrent()) {
        return ChannelSaveOutcome(baseChannel, emptyList())
    }
    var activeChannel = baseChannel
    val catalogModels = if (state.value.models.isNotEmpty()) {
        state.value.models
    } else {
        val epoch = currentModelsEpoch()
        // Propagate catalog fetch errors so imported models are never misclassified as unlinked;
        // the saved channel and pending selectedRemoteModels remain committed for immediate retry.
        val fetched = settingsClient.listModels()
        if (!isCurrent()) return ChannelSaveOutcome(activeChannel, emptyList())
        if (fetched.isNotEmpty()) {
            state.update { cur ->
                if (currentModelsEpoch() == epoch && cur.models.isEmpty()) cur.copy(models = fetched) else cur
            }
        }
        state.value.models.ifEmpty { fetched }
    }
    if (!isCurrent() || isLiveDraftConnectionDiverged(state.value, editorRouteKey, submittedDraftInstanceId, submittedProbeSig, afterCommit = committedDraft)) {
        return ChannelSaveOutcome(activeChannel, emptyList())
    }
    val currentModels = catalogModels.associateBy { it.id }.toMutableMap()
    val formats = activeChannel.requestFormats.takeIf { it.isNotEmpty() }
    val boundList = ArrayList<ModelCatalogEntry>(selectedRemoteModels.size)
    var boundAnyToCatalog = false
    for (rawRemote in selectedRemoteModels.sorted()) {
        if (!isCurrent() || isLiveDraftConnectionDiverged(state.value, editorRouteKey, submittedDraftInstanceId, submittedProbeSig, afterCommit = committedDraft)) {
            return ChannelSaveOutcome(activeChannel, boundList)
        }
        val remoteId = rawRemote.trim()
        if (remoteId.isEmpty()) continue
        val importedModel = probeResult?.matchForUpstream(remoteId)?.let { currentModels[it] }
        if (importedModel != null) {
            val bound = try {
                settingsClient.bindModelToChannel(importedModel.id, importedModel.version, activeChannel.id, remoteId, formats)
            } catch (e: ApiError.Http) {
                if (e.statusCode == 409 && isCurrent()) {
                    refreshCatalogModelsAfterConflict(settingsClient, state, isCurrent, bumpModelsEpoch)
                }
                throw e
            }
            if (!isCurrent()) return ChannelSaveOutcome(activeChannel, boundList)
            currentModels[bound.id] = bound
            boundList.add(bound)
            boundAnyToCatalog = true
            bumpModelsEpoch()
            activeChannel = activeChannel.withAppendedBinding(bound.id, remoteId, formats?.firstOrNull() ?: "openai")
            state.update { it.withRemoteModelBound(activeChannel, bound, remoteId, editorRouteKey, submittedDraftInstanceId) }
        } else {
            val prev = activeChannel
            activeChannel = try {
                settingsClient.addChannelUnlinkedModel(activeChannel.id, activeChannel.version, remoteId, formats)
                    .withMergedBindingsFrom(prev)
            } catch (e: ApiError.Http) {
                if (e.statusCode == 409 && isCurrent()) {
                    refreshChannelAfterConflict(settingsClient, state, activeChannel.id, editorRouteKey, submittedDraftInstanceId, isCurrent, bumpChannelsEpoch)
                }
                throw e
            }
            if (!isCurrent()) return ChannelSaveOutcome(activeChannel, boundList)
            bumpChannelsEpoch()
            state.update { it.withRemoteModelBound(activeChannel, null, remoteId, editorRouteKey, submittedDraftInstanceId) }
        }
    }
    if (boundAnyToCatalog && isCurrent()) {
        try {
            settingsClient.listChannels().firstOrNull { it.id == activeChannel.id }?.let { activeChannel = it }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            System.err.println("SettingsStore: post-bind channel refresh failed (${e.message})")
        }
    }
    return ChannelSaveOutcome(activeChannel, boundList)
}

private suspend fun refreshCatalogModelsAfterConflict(
    settingsClient: SettingsAdminClient,
    state: MutableStateFlow<SettingsUiState>,
    isCurrent: () -> Boolean,
    bumpModelsEpoch: () -> Unit,
) {
    try {
        val freshModels = settingsClient.listModels()
        if (isCurrent()) {
            bumpModelsEpoch()
            state.update { it.copy(models = freshModels) }
        }
    } catch (e: CancellationException) {
        throw e
    } catch (e: Exception) {
        System.err.println("SettingsChannelSaveOps: 409 model catalog refresh failed (${e.message})")
        if (isCurrent()) {
            bumpModelsEpoch()
            state.update { it.copy(models = emptyList()) }
        }
    }
}

private suspend fun refreshChannelAfterConflict(
    settingsClient: SettingsAdminClient,
    state: MutableStateFlow<SettingsUiState>,
    channelId: String,
    editorRouteKey: String?,
    submittedDraftInstanceId: String?,
    isCurrent: () -> Boolean,
    bumpChannelsEpoch: () -> Unit,
) {
    try {
        val freshChannel = settingsClient.listChannels().firstOrNull { it.id == channelId } ?: return
        if (!isCurrent()) return
        bumpChannelsEpoch()
        state.update { cur ->
            val nextChannels = if (cur.channels.any { it.id == freshChannel.id }) {
                cur.channels.map { if (it.id == freshChannel.id) freshChannel else it }
            } else cur.channels + freshChannel
            val curDraft = editorRouteKey?.let { cur.editorDrafts[it] as? SettingsChannelDraft }
                ?.takeIf { submittedDraftInstanceId == null || it.draftInstanceId == submittedDraftInstanceId }
            val nextDrafts = if (curDraft != null) {
                cur.editorDrafts + (editorRouteKey to curDraft.copy(resourceVersion = freshChannel.version))
            } else cur.editorDrafts
            cur.copy(channels = nextChannels, editorDrafts = nextDrafts)
        }
    } catch (e: CancellationException) {
        throw e
    } catch (e: Exception) {
        System.err.println("SettingsChannelSaveOps: 409 channel refresh failed (${e.message})")
    }
}
