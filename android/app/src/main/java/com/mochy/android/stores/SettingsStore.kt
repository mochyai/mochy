package com.mochy.android.stores

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.auth.UserInfo
import com.mochy.android.domain.session.AgentPreset
import com.mochy.android.domain.session.ChannelMutationRequest
import com.mochy.android.domain.session.ChannelProbeRequest
import com.mochy.android.domain.session.ModelChannelBinding
import com.mochy.android.domain.session.ModelMutationRequest
import com.mochy.android.domain.session.ModelPriorityRef
import com.mochy.android.domain.session.RoutingPolicy
import com.mochy.android.domain.session.WebSearchPreferences
import com.mochy.android.stores.state.GeneralSettingsDraft
import com.mochy.android.stores.state.SettingsChannelDraft
import com.mochy.android.stores.state.SettingsDraftSlots
import com.mochy.android.stores.state.SettingsEditorDraftState
import com.mochy.android.stores.state.SettingsUiState
import com.mochy.android.stores.state.WebSearchSettingsDraft
import com.mochy.android.stores.settings.captureChannelSaveSnapshot
import com.mochy.android.stores.settings.executeChannelSaveAndBind
import com.mochy.android.stores.state.buildChannelProbeSignature
import com.mochy.android.transport.api.SettingsAdminClient
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicLong
import java.util.concurrent.atomic.AtomicReference
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update

/**
 * Domain store covering all nine Settings sections, probe generation invalidation, paired device
 * revocation notification, and account-scoped in-memory route/editor drafts with per-slot revisions.
 */
class SettingsStore(
    private val settingsClient: SettingsAdminClient,
    private val dispatcher: CoroutineDispatcher = Dispatchers.Default,
    private val onCatalogMutated: (() -> Unit)? = null,
) {
    private enum class SettingsResource { ACCOUNT_POLICY, MODELS, CHANNELS, MEMORY, WEB_SEARCH, DEVICES, USAGE }

    private val scopeOwner = ScopedCoroutineOwner(dispatcher)
    private val resourceEpochs = ConcurrentHashMap<SettingsResource, AtomicLong>()
    private val probeGenerations = ConcurrentHashMap<String, AtomicLong>()
    private val activeProbeGenerations = ConcurrentHashMap<String, Long>()
    private val deviceRevokedListener = AtomicReference<((String) -> Unit)?>(null)

    private val _state = MutableStateFlow(SettingsUiState())
    val state: StateFlow<SettingsUiState> = _state.asStateFlow()

    fun setOnDeviceRevoked(listener: ((String) -> Unit)?) = deviceRevokedListener.set(listener)

    fun loadAccountAndPreferences(): Job = runLoad(SettingsResource.ACCOUNT_POLICY, "Failed to load account settings", {
        coroutineScope {
            val account = async { settingsClient.fetchAccountInfo() }
            val policy = async { settingsClient.fetchRoutingPolicy() }
            AccountBundle(account.await(), policy.await())
        }
    }) { s, loaded -> s.copy(account = loaded.account, routingPolicy = loaded.policy, hasLoadedAccountPolicy = true) }

    fun updateRoutingPolicy(
        policy: RoutingPolicy, submittedDraftRevision: Long? = null,
        onComplete: ((success: Boolean, errorMessage: String?) -> Unit)? = null,
    ): Job = runSave(SettingsResource.ACCOUNT_POLICY, "Failed to update routing policy", { settingsClient.updateRoutingPolicy(policy) }, onComplete = onComplete) { s, updated ->
        s.withUpdatedRoutingPolicy(updated, submittedDraftRevision, "Routing policy saved")
    }

    fun loadModels(): Job = runLoad(SettingsResource.MODELS, "Failed to load models", { settingsClient.listModels() }) { s, m -> s.copy(models = m) }
    fun loadMemory(): Job = runLoad(SettingsResource.MEMORY, "Failed to load memory sections", { settingsClient.fetchMemorySections() }) { s, sec -> s.copy(memorySections = sec) }
    fun resetMemory(): Job = runSave(SettingsResource.MEMORY, "Failed to reset memory", { settingsClient.resetMemory() }) { s, _ -> s.copy(memorySections = emptyList(), statusMessage = "Memory cleared") }
    fun loadWebSearch(): Job = runLoad(SettingsResource.WEB_SEARCH, "Failed to load web search settings", { settingsClient.fetchWebSearchPreferences() }) { s, p -> s.copy(webSearch = p, hasLoadedWebSearch = true) }
    fun loadDevices(): Job = runLoad(SettingsResource.DEVICES, "Failed to load paired devices", { settingsClient.listPairedDevices() }) { s, d -> s.copy(pairedDevices = d) }
    fun loadUsage(fromIso: String? = null, toIso: String? = null): Job = runLoad(SettingsResource.USAGE, "Failed to load usage summary", { settingsClient.fetchUsageSummary(fromIso, toIso) }) { s, r -> s.copy(usageReport = r) }

    fun saveModel(
        request: ModelMutationRequest, modelId: String? = null, submittedDraftRevision: Long? = null,
        editorRouteKey: String? = null, submittedDraftInstanceId: String? = null,
        onComplete: ((success: Boolean, errorMessage: String?) -> Unit)? = null,
    ): Job = runSave(
        SettingsResource.MODELS, "Failed to save model",
        { if (modelId.isNullOrBlank()) settingsClient.createModel(request) else settingsClient.updateModel(modelId, request) },
        onSuccess = { onCatalogMutated?.invoke() }, onComplete = onComplete,
    ) { s, saved -> s.withUpsertedModel(saved, submittedDraftRevision, editorRouteKey, submittedDraftInstanceId, "Model saved") }

    fun deleteModel(modelId: String, version: Long): Job = runSave(
        SettingsResource.MODELS, "Failed to delete model",
        { settingsClient.deleteModel(modelId, version) }, onSuccess = { onCatalogMutated?.invoke() },
    ) { s, _ -> s.copy(models = s.models.filterNot { it.id == modelId }, statusMessage = "Model deleted") }

    fun loadChannels(): Job = runLoad(SettingsResource.CHANNELS, "Failed to load channels", {
        coroutineScope {
            val channels = async { settingsClient.listChannels() }
            val presets = async { settingsClient.listChannelPresets() }
            channels.await() to presets.await()
        }
    }) { s, (channels, presets) -> s.copy(channels = channels, channelPresets = presets) }

    fun saveChannel(
        request: ChannelMutationRequest, channelId: String? = null, submittedDraftRevision: Long? = null,
        editorRouteKey: String? = null, submittedDraftInstanceId: String? = null,
        submittedApiKey: String? = null, selectedRemoteModels: Set<String> = emptySet(),
        onComplete: ((success: Boolean, errorMessage: String?) -> Unit)? = null,
    ): Job {
        val saveSnapshot = captureChannelSaveSnapshot(
            state = _state.value,
            request = request,
            channelId = channelId,
            editorRouteKey = editorRouteKey,
            submittedDraftInstanceId = submittedDraftInstanceId,
        )
        return runSaveGuarded(
            SettingsResource.CHANNELS, "Failed to save channel",
            fetch = { isCurrent ->
                executeChannelSaveAndBind(
                    settingsClient, _state, request, channelId, editorRouteKey, submittedDraftInstanceId,
                    submittedApiKey, selectedRemoteModels, saveSnapshot, isCurrent,
                    bumpChannelsEpoch = { bumpResourceEpoch(SettingsResource.CHANNELS) },
                    currentModelsEpoch = { currentResourceEpoch(SettingsResource.MODELS) },
                    bumpModelsEpoch = { bumpResourceEpoch(SettingsResource.MODELS) },
                )
            },
            onSuccess = { onCatalogMutated?.invoke() }, onComplete = onComplete,
        ) { s, outcome ->
            if (outcome.boundModels.isNotEmpty()) bumpResourceEpoch(SettingsResource.MODELS)
            s.withUpsertedChannel(outcome.channel, submittedDraftRevision, editorRouteKey, submittedDraftInstanceId, submittedApiKey, outcome.boundModels, "Channel saved")
        }
    }

    fun deleteChannel(channelId: String, version: Long): Job = runSave(
        SettingsResource.CHANNELS, "Failed to delete channel",
        { settingsClient.deleteChannel(channelId, version) }, onSuccess = { onCatalogMutated?.invoke() },
    ) { s, _ ->
        invalidateProbeKeyLocked(channelId)
        s.copy(
            channels = s.channels.filterNot { it.id == channelId },
            probes = s.probes - channelId,
            isProbing = activeProbeGenerations.isNotEmpty(), statusMessage = "Channel deleted",
        )
    }

    fun probeChannel(
        request: ChannelProbeRequest,
        targetKey: String = request.channel ?: request.baseUrl.orEmpty(),
        draftInstanceId: String? = null,
    ): Job {
        val key = targetKey.ifBlank { "draft" }
        val signature = buildChannelProbeSignature(request.channel, request.baseUrl, request.apiKey, request.formats, draftInstanceId)
        val probeGen = bumpProbeGen(key)
        activeProbeGenerations[key] = probeGen
        return scopeOwner.launchGuarded { isCurrent ->
            if (!isCurrent() || probeGenerations[key]?.get() != probeGen) {
                activeProbeGenerations.remove(key, probeGen)
                if (isCurrent()) syncProbingFlag()
                return@launchGuarded
            }
            _state.update { it.copy(isProbing = true, errorMessage = null) }
            val outcome = try {
                Result.success(settingsClient.probeChannel(request))
            } catch (e: CancellationException) {
                activeProbeGenerations.remove(key, probeGen); throw e
            } catch (e: Exception) {
                Result.failure(e)
            }
            activeProbeGenerations.remove(key, probeGen)
            val stillProbing = activeProbeGenerations.isNotEmpty()
            if (!isCurrent()) return@launchGuarded
            if (probeGenerations[key]?.get() != probeGen) {
                _state.update { if (it.isProbing != stillProbing) it.copy(isProbing = stillProbing) else it }
                return@launchGuarded
            }
            outcome.fold(
                onSuccess = { res -> _state.update { it.withProbeCompleted(key, signature, res, draftInstanceId, stillProbing) } },
                onFailure = { err -> _state.update { it.withProbeFailed(key, draftInstanceId, err.message ?: "Failed to probe channel", stillProbing) } },
            )
        }
    }

    fun invalidateChannelProbe(targetKey: String) {
        val key = targetKey.ifBlank { "draft" }
        invalidateProbeKeyLocked(key)
        val stillProbing = activeProbeGenerations.isNotEmpty()
        _state.update { s ->
            if (key !in s.probes && s.isProbing == stillProbing) s
            else s.copy(probes = s.probes - key, isProbing = stillProbing)
        }
    }

    fun priorityOrderFor(modelId: String): List<ModelPriorityRef> = settingsClient.modelPriorityOrder(modelId)

    fun updateBindings(
        modelId: String, version: Long, priorityEnabled: Boolean, orderedBindings: List<ModelChannelBinding>,
        initialBindings: List<ModelChannelBinding>? = null, submittedDraftRevision: Long? = null,
        editorRouteKey: String? = null, onComplete: ((success: Boolean, errorMessage: String?) -> Unit)? = null,
    ): Job = runSave(
        SettingsResource.MODELS, "Failed to update model bindings",
        fetch = {
            if (initialBindings != null) {
                settingsClient.syncModelBindings(modelId, version, priorityEnabled, initialBindings, orderedBindings) { intermediate ->
                    bumpResourceEpoch(SettingsResource.MODELS)
                    _state.update { s -> s.withUpsertedModel(intermediate) }
                }
            } else settingsClient.updateModelChannelBindings(modelId, version, priorityEnabled, orderedBindings)
        },
        onSuccess = { onCatalogMutated?.invoke() }, onComplete = onComplete,
    ) { s, updated -> s.withUpsertedModel(updated, submittedDraftRevision, editorRouteKey, null, "Bindings updated", orderedBindings) }

    fun saveWebSearch(
        preferences: WebSearchPreferences, updatedKeys: Map<String, String> = emptyMap(),
        submittedDraftRevision: Long? = null, onComplete: ((success: Boolean, errorMessage: String?) -> Unit)? = null,
    ): Job = runSave(SettingsResource.WEB_SEARCH, "Failed to save web search settings", { settingsClient.updateWebSearchPreferences(preferences, updatedKeys) }, onComplete = onComplete) { s, saved ->
        s.withSavedWebSearch(saved, updatedKeys, submittedDraftRevision, "Web search settings saved")
    }

    fun revokeDevice(machineId: String): Job = runSave(
        SettingsResource.DEVICES, "Failed to revoke device",
        { settingsClient.revokePairedDevice(machineId) }, onSuccess = { deviceRevokedListener.get()?.invoke(machineId) },
    ) { s, _ -> s.copy(pairedDevices = s.pairedDevices.filterNot { it.id == machineId }, statusMessage = "Device revoked") }

    fun setActiveSectionSlug(slug: String?) = _state.update { s ->
        val n = slug?.trim()?.takeIf { it.isNotEmpty() }; if (s.activeSectionSlug == n) s else s.copy(activeSectionSlug = n)
    }

    fun setActiveEditorKey(editorKey: String?) = _state.update { s ->
        val n = editorKey?.trim()?.takeIf { it.isNotEmpty() }; if (s.activeEditorKey == n) s else s.copy(activeEditorKey = n)
    }

    fun ensureEditorDraft(routeKey: String, draft: SettingsEditorDraftState) {
        val key = routeKey.trim().ifEmpty { return }
        _state.update { cur -> if (cur.editorDrafts.containsKey(key)) cur else cur.copy(editorDrafts = cur.editorDrafts + (key to draft)) }
    }

    fun putEditorDraft(routeKey: String, draft: SettingsEditorDraftState) {
        val key = routeKey.trim().ifEmpty { return }
        _state.update { cur ->
            val previous = cur.editorDrafts[key]
            var effectiveDraft = draft; var nextProbes = cur.probes; var probeInvalidated = false
            if (draft is SettingsChannelDraft) {
                val pKey = draft.probeKey
                val prevSig = (previous as? SettingsChannelDraft)?.probeSignature ?: cur.probes[pKey]?.signature
                if ((prevSig != null && prevSig != draft.probeSignature) || (previous == null && activeProbeGenerations.containsKey(pKey))) {
                    invalidateProbeKeyLocked(pKey); probeInvalidated = true; nextProbes = nextProbes - pKey
                    if (draft.selectedRemoteModels.isNotEmpty() || draft.hasAutoSelectedProbeModels) {
                        effectiveDraft = draft.copy(selectedRemoteModels = emptySet(), hasAutoSelectedProbeModels = false)
                    }
                }
            }
            val nextIsProbing = if (probeInvalidated) activeProbeGenerations.isNotEmpty() else cur.isProbing
            if (previous == effectiveDraft && nextProbes === cur.probes && nextIsProbing == cur.isProbing) return@update cur
            val nextRev = cur.draftRevision + 1L
            cur.copy(
                editorDrafts = cur.editorDrafts + (key to effectiveDraft), probes = nextProbes, isProbing = nextIsProbing,
                slotDraftRevisions = cur.slotDraftRevisions + (key to nextRev), draftRevision = nextRev,
            )
        }
    }

    fun removeEditorDraft(routeKey: String, probeKey: String? = null) {
        val key = routeKey.trim().ifEmpty { return }
        _state.update { cur ->
            val pKey = probeKey?.trim()?.takeIf { it.isNotEmpty() } ?: (cur.editorDrafts[key] as? SettingsChannelDraft)?.probeKey
            if (pKey != null) invalidateProbeKeyLocked(pKey)
            cur.withRemovedEditorDraft(key, pKey, activeProbeGenerations.isNotEmpty())
        }
    }

    fun mergeSavedAgentDraft(routeKey: String, submittedDraftRevision: Long?, submittedDraftInstanceId: String, savedPreset: AgentPreset) {
        val key = routeKey.trim().ifEmpty { return }
        _state.update { it.withMergedAgentDraft(key, submittedDraftRevision, submittedDraftInstanceId, savedPreset) }
    }

    fun updateGeneralDraft(draft: GeneralSettingsDraft?) = _state.update { cur ->
        if (cur.generalDraft == draft) cur
        else (cur.draftRevision + 1L).let { rev ->
            cur.copy(generalDraft = draft, slotDraftRevisions = cur.slotDraftRevisions + (SettingsDraftSlots.GENERAL to rev), draftRevision = rev)
        }
    }

    fun updateWebSearchDraft(draft: WebSearchSettingsDraft?) = _state.update { cur ->
        if (cur.webSearchDraft == draft) cur
        else (cur.draftRevision + 1L).let { rev ->
            cur.copy(webSearchDraft = draft, slotDraftRevisions = cur.slotDraftRevisions + (SettingsDraftSlots.WEB_SEARCH to rev), draftRevision = rev)
        }
    }

    fun clearDrafts() = _state.update { clearAllDraftsState(it, discardAll = false) }
    fun requestDiscardAllDrafts() = _state.update { clearAllDraftsState(it, discardAll = true) }
    fun markDirty(dirty: Boolean = true) = _state.update { it.copy(isDirty = dirty) }
    fun clearMessages() = _state.update { it.copy(errorMessage = null, statusMessage = null) }
    fun resetForScope(scope: ServerIdentityScope?) { tearDown(closeScope = false); if (scope == null) return }
    fun close() = tearDown(closeScope = true)

    private fun clearAllDraftsState(cur: SettingsUiState, discardAll: Boolean): SettingsUiState {
        for (key in activeProbeGenerations.keys.toList()) invalidateProbeKeyLocked(key)
        for (draft in cur.editorDrafts.values) if (draft is SettingsChannelDraft) invalidateProbeKeyLocked(draft.probeKey)
        return cur.withClearedAllDrafts(discardAll)
    }

    private fun tearDown(closeScope: Boolean) {
        if (closeScope) scopeOwner.close() else scopeOwner.reset()
        resourceEpochs.clear(); probeGenerations.clear(); activeProbeGenerations.clear()
        settingsClient.clearModelPriorityOrders()
        _state.value = SettingsUiState()
    }

    private fun invalidateProbeKeyLocked(key: String) { bumpProbeGen(key); activeProbeGenerations.remove(key) }
    private fun syncProbingFlag() { val s = activeProbeGenerations.isNotEmpty(); _state.update { if (it.isProbing != s) it.copy(isProbing = s) else it } }
    private fun bumpProbeGen(key: String): Long = probeGenerations.computeIfAbsent(key) { AtomicLong(0L) }.incrementAndGet()
    private fun currentResourceEpoch(resource: SettingsResource): Long = resourceEpochs.computeIfAbsent(resource) { AtomicLong(0L) }.get()
    private fun bumpResourceEpoch(resource: SettingsResource): Long = resourceEpochs.computeIfAbsent(resource) { AtomicLong(0L) }.incrementAndGet()

    private fun <T> runLoad(resource: SettingsResource, defaultError: String, fetch: suspend () -> T, reduce: (SettingsUiState, T) -> SettingsUiState): Job =
        runGuarded(resource, isSave = false, defaultError = defaultError, fetch = { fetch() }, onSuccess = null, onComplete = null, reduce = reduce)

    private fun <T> runSave(
        resource: SettingsResource, defaultError: String, fetch: suspend () -> T,
        onSuccess: (() -> Unit)? = null, onComplete: ((success: Boolean, errorMessage: String?) -> Unit)? = null,
        reduce: (SettingsUiState, T) -> SettingsUiState,
    ): Job = runGuarded(resource, isSave = true, defaultError = defaultError, fetch = { fetch() }, onSuccess = onSuccess, onComplete = onComplete, reduce = reduce)

    private fun <T> runSaveGuarded(
        resource: SettingsResource, defaultError: String, fetch: suspend (() -> Boolean) -> T,
        onSuccess: (() -> Unit)? = null, onComplete: ((success: Boolean, errorMessage: String?) -> Unit)? = null,
        reduce: (SettingsUiState, T) -> SettingsUiState,
    ): Job = runGuarded(resource, isSave = true, defaultError = defaultError, fetch = fetch, onSuccess = onSuccess, onComplete = onComplete, reduce = reduce)

    private fun <T> runGuarded(
        resource: SettingsResource, isSave: Boolean, defaultError: String, fetch: suspend (() -> Boolean) -> T,
        onSuccess: (() -> Unit)?, onComplete: ((success: Boolean, errorMessage: String?) -> Unit)?,
        reduce: (SettingsUiState, T) -> SettingsUiState,
    ): Job = scopeOwner.launchGuarded { isCurrent ->
        if (!isCurrent()) return@launchGuarded
        val startEpoch = currentResourceEpoch(resource)
        _state.update { if (isSave) it.copy(isSaving = true, errorMessage = null, statusMessage = null) else it.copy(isLoading = true, errorMessage = null) }
        try {
            val result = fetch(isCurrent)
            if (!isCurrent()) return@launchGuarded
            _state.update { cur ->
                if (!isSave && currentResourceEpoch(resource) != startEpoch) cur.copy(isLoading = false)
                else {
                    if (isSave) bumpResourceEpoch(resource)
                    val next = reduce(cur, result)
                    if (isSave) next.copy(isSaving = false) else next.copy(isLoading = false)
                }
            }
            onSuccess?.invoke()
            onComplete?.invoke(true, null)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            if (!isCurrent()) return@launchGuarded
            val message = e.message ?: defaultError
            _state.update { if (isSave) it.copy(isSaving = false, errorMessage = message) else it.copy(isLoading = false, errorMessage = message) }
            onComplete?.invoke(false, message)
        }
    }

    private data class AccountBundle(val account: UserInfo, val policy: RoutingPolicy)
}
