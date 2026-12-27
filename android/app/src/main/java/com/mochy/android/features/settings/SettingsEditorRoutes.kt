package com.mochy.android.features.settings

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.remember
import com.mochy.android.domain.session.AgentPreset
import com.mochy.android.domain.session.ChannelConfig
import com.mochy.android.domain.session.ChannelPreset
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.stores.AgentCatalogStore
import com.mochy.android.stores.AgentCatalogUiState
import com.mochy.android.stores.PreferencesUiState
import com.mochy.android.stores.SettingsStore
import com.mochy.android.stores.state.SettingsAgentDraft
import com.mochy.android.stores.state.SettingsBindingDraft
import com.mochy.android.stores.state.SettingsChannelDraft
import com.mochy.android.stores.state.SettingsModelDraft
import com.mochy.android.stores.state.SettingsUiState
import java.util.UUID

internal sealed interface SettingsEditorRoute {
    val stackKey: String

    data class ChannelEditor(
        val initialChannel: ChannelConfig?,
        val preset: ChannelPreset?,
    ) : SettingsEditorRoute {
        override val stackKey: String = "editor_channel:${initialChannel?.id ?: preset?.id ?: "new"}"
    }

    data class ModelEditor(val initialModel: ModelCatalogEntry?) : SettingsEditorRoute {
        override val stackKey: String = "editor_model:${initialModel?.id ?: "new"}"
    }

    data class AgentEditor(val initialPreset: AgentPreset?) : SettingsEditorRoute {
        override val stackKey: String = "editor_agent:${initialPreset?.id ?: "new"}"
    }

    data class BindingEditor(val model: ModelCatalogEntry) : SettingsEditorRoute {
        override val stackKey: String = "editor_binding:${model.id}"
    }
}

internal fun encodeEditorRouteKey(route: SettingsEditorRoute): String = when (route) {
    is SettingsEditorRoute.ChannelEditor -> when {
        route.initialChannel != null -> "channel:id:${route.initialChannel.id}"
        route.preset != null -> "channel:preset:${route.preset.id}"
        else -> "channel:new"
    }
    is SettingsEditorRoute.ModelEditor ->
        route.initialModel?.let { "model:id:${it.id}" } ?: "model:new"
    is SettingsEditorRoute.AgentEditor ->
        route.initialPreset?.let { "agent:id:${it.id}" } ?: "agent:new"
    is SettingsEditorRoute.BindingEditor -> "binding:id:${route.model.id}"
}

internal fun resolveEditorRoute(
    key: String,
    settingsState: SettingsUiState,
    catalogState: AgentCatalogUiState,
): SettingsEditorRoute? = when {
    key == "channel:new" -> SettingsEditorRoute.ChannelEditor(initialChannel = null, preset = null)
    key.startsWith("channel:preset:") -> {
        val id = key.removePrefix("channel:preset:")
        settingsState.channelPresets.firstOrNull { it.id == id }
            ?.let { SettingsEditorRoute.ChannelEditor(initialChannel = null, preset = it) }
    }
    key.startsWith("channel:id:") -> {
        val id = key.removePrefix("channel:id:")
        settingsState.channels.firstOrNull { it.id == id }
            ?.let { SettingsEditorRoute.ChannelEditor(initialChannel = it, preset = null) }
    }
    key == "model:new" -> SettingsEditorRoute.ModelEditor(initialModel = null)
    key.startsWith("model:id:") -> {
        val id = key.removePrefix("model:id:")
        settingsState.models.firstOrNull { it.id == id }
            ?.let { SettingsEditorRoute.ModelEditor(initialModel = it) }
    }
    key == "agent:new" -> SettingsEditorRoute.AgentEditor(initialPreset = null)
    key.startsWith("agent:id:") -> {
        val id = key.removePrefix("agent:id:")
        catalogState.agentPresets.firstOrNull { it.id == id }
            ?.let { SettingsEditorRoute.AgentEditor(initialPreset = it) }
    }
    key.startsWith("binding:id:") -> {
        val id = key.removePrefix("binding:id:")
        settingsState.models.firstOrNull { it.id == id }
            ?.let { SettingsEditorRoute.BindingEditor(model = it) }
    }
    else -> null
}

@Composable
internal fun SettingsEditorHost(
    route: SettingsEditorRoute,
    settingsState: SettingsUiState,
    catalogState: AgentCatalogUiState,
    prefsState: PreferencesUiState,
    settingsStore: SettingsStore,
    agentCatalogStore: AgentCatalogStore,
    saveController: SettingsSaveController,
    modelsLoaded: Boolean,
    channelsLoaded: Boolean,
    showMasterToggle: Boolean = false,
    onRetryLoadBindings: () -> Unit,
    onBack: () -> Unit,
    onEditorCompleted: () -> Unit,
    onRequestDeleteModel: (ModelCatalogEntry) -> Unit,
) {
    val routeKey = encodeEditorRouteKey(route)

    fun boundOutcome(
        slotKey: String,
        submittedDraftRevision: Long,
        onSavedWhileEditing: (() -> Unit)? = null,
        onAfterSuccess: (() -> Unit)? = null,
    ): (Boolean, String?) -> Unit {
        val boundInstance = saveController.activeInstanceId
        val boundSubmit = saveController.beginSubmit(boundInstance)
        return { ok, err ->
            val editedDuringSave = settingsStore.state.value.draftRevisionFor(slotKey) != submittedDraftRevision
            saveController.handleSubmissionOutcome(
                instanceId = boundInstance,
                submitVersion = boundSubmit,
                ok = ok,
                errorMessage = err,
                editedDuringSave = editedDuringSave,
                onSavedWhileEditing = {
                    onAfterSuccess?.invoke()
                    onSavedWhileEditing?.invoke()
                },
                onSuccess = {
                    onAfterSuccess?.invoke()
                    onEditorCompleted()
                },
            )
        }
    }

    val storedDraft = settingsState.editorDrafts[routeKey]
    val initialDraftInstanceId = remember(routeKey, saveController.activeInstanceId) { UUID.randomUUID().toString() }

    when (route) {
        is SettingsEditorRoute.ChannelEditor -> {
            val draft = (storedDraft as? SettingsChannelDraft)?.takeIf { it.routeKey == routeKey }
                ?: createInitialChannelDraft(routeKey, route.initialChannel, route.preset, draftInstanceId = initialDraftInstanceId)
            LaunchedEffect(routeKey, storedDraft == null) {
                if (storedDraft == null) settingsStore.ensureEditorDraft(routeKey, draft)
            }
            val probeKey = draft.probeKey
            ChannelEditorPage(
                draft = draft,
                initialChannel = route.initialChannel,
                preset = route.preset,
                probeResult = settingsState.probeResultFor(probeKey, draft.probeSignature),
                isSaving = settingsState.isSaving,
                isProbing = settingsState.isProbing,
                saveController = saveController,
                showMasterToggle = showMasterToggle,
                onBack = onBack,
                onProbe = { req, key, instanceId ->
                    settingsStore.ensureEditorDraft(routeKey, draft)
                    settingsStore.probeChannel(request = req, targetKey = key, draftInstanceId = instanceId)
                },
                onDraftChange = { next -> settingsStore.putEditorDraft(routeKey, next) },
                onDiscardDraft = { settingsStore.removeEditorDraft(routeKey, draft.probeKey) },
                onSave = { req, channelId, submittedApiKey, selectedRemoteModels ->
                    val before = settingsStore.state.value.channels
                    val latestVersion = channelId?.let { id -> before.firstOrNull { it.id == id }?.version }
                    val requestWithVersion = if (latestVersion != null) req.copy(version = latestVersion) else req
                    val submittedRev = settingsStore.state.value.draftRevisionFor(routeKey)
                    settingsStore.saveChannel(
                        request = requestWithVersion,
                        channelId = channelId,
                        submittedDraftRevision = submittedRev,
                        editorRouteKey = routeKey,
                        submittedDraftInstanceId = draft.draftInstanceId,
                        submittedApiKey = submittedApiKey,
                        selectedRemoteModels = selectedRemoteModels,
                        onComplete = boundOutcome(slotKey = routeKey, submittedDraftRevision = submittedRev),
                    )
                },
            )
        }
        is SettingsEditorRoute.ModelEditor -> {
            val draft = (storedDraft as? SettingsModelDraft)?.takeIf { it.routeKey == routeKey }
                ?: createInitialModelDraft(routeKey, route.initialModel, draftInstanceId = initialDraftInstanceId)
            val resolvedModel = route.initialModel
                ?: draft.resourceId?.let { id -> settingsState.models.firstOrNull { it.id == id } }
            ModelEditorPage(
                draft = draft,
                initialModel = resolvedModel,
                saveController = saveController,
                showMasterToggle = showMasterToggle,
                onBack = onBack,
                onDraftChange = { next -> settingsStore.putEditorDraft(routeKey, next) },
                onDiscardDraft = { settingsStore.removeEditorDraft(routeKey) },
                onSave = { req, modelId ->
                    val before = settingsStore.state.value.models
                    val latestVersion = modelId?.let { id -> before.firstOrNull { it.id == id }?.version }
                    val requestWithVersion = if (latestVersion != null) req.copy(version = latestVersion) else req
                    val submittedRev = settingsStore.state.value.draftRevisionFor(routeKey)
                    settingsStore.saveModel(
                        request = requestWithVersion,
                        modelId = modelId,
                        submittedDraftRevision = submittedRev,
                        editorRouteKey = routeKey,
                        submittedDraftInstanceId = draft.draftInstanceId,
                        onComplete = boundOutcome(slotKey = routeKey, submittedDraftRevision = submittedRev),
                    )
                },
                onRequestDelete = onRequestDeleteModel,
            )
        }
        is SettingsEditorRoute.AgentEditor -> {
            val models = catalogState.models.ifEmpty { settingsState.models }
            val selectableModels = models.filter { it.supportsAgentTools }.ifEmpty { models }
            val defaultTools = if (route.initialPreset == null) {
                catalogState.toolCapabilities.filter { it.defaultEnabled }.map { it.id }.toSet()
            } else {
                emptySet()
            }
            val draft = (storedDraft as? SettingsAgentDraft)?.takeIf { it.routeKey == routeKey }
                ?: createInitialAgentDraft(
                    routeKey = routeKey,
                    initialPreset = route.initialPreset,
                    defaultModelId = selectableModels.firstOrNull()?.id.orEmpty(),
                    defaultTools = defaultTools,
                    draftInstanceId = initialDraftInstanceId,
                )
            AgentEditorPage(
                draft = draft,
                models = models,
                toolCapabilities = catalogState.toolCapabilities,
                skills = catalogState.skills,
                memorySections = settingsState.memorySections,
                memoryEnabled = prefsState.serverSynced.memoryEnabled,
                saveController = saveController,
                showMasterToggle = showMasterToggle,
                onBack = onBack,
                onDraftChange = { next -> settingsStore.putEditorDraft(routeKey, next) },
                onDiscardDraft = { settingsStore.removeEditorDraft(routeKey) },
                onSave = { existingId, version, spec ->
                    val before = agentCatalogStore.state.value.agentPresets
                    val beforeIds = before.mapTo(HashSet()) { it.id }
                    val latestVersion = existingId?.let { id -> before.firstOrNull { it.id == id }?.version } ?: version
                    val submittedRev = settingsStore.state.value.draftRevisionFor(routeKey)
                    val submittedDraftInstanceId = draft.draftInstanceId
                    val onComplete = boundOutcome(
                        slotKey = routeKey,
                        submittedDraftRevision = submittedRev,
                        onSavedWhileEditing = {
                            val current = agentCatalogStore.state.value.agentPresets
                            val saved = if (existingId != null) current.firstOrNull { it.id == existingId }
                            else current.lastOrNull { it.id !in beforeIds && it.spec.name == spec.name }
                                ?: current.lastOrNull { it.id !in beforeIds }
                            if (saved != null) {
                                settingsStore.mergeSavedAgentDraft(
                                    routeKey = routeKey,
                                    submittedDraftRevision = submittedRev,
                                    submittedDraftInstanceId = submittedDraftInstanceId,
                                    savedPreset = saved,
                                )
                            }
                        },
                        onAfterSuccess = {
                            val liveDraft = settingsStore.state.value.editorDrafts[routeKey] as? SettingsAgentDraft
                            val instanceMatches = liveDraft == null || liveDraft.draftInstanceId == submittedDraftInstanceId
                            if (instanceMatches && settingsStore.state.value.draftRevisionFor(routeKey) == submittedRev) {
                                settingsStore.removeEditorDraft(routeKey)
                            }
                        },
                    )
                    if (existingId == null) agentCatalogStore.saveCustomAgent(spec = spec, onComplete = onComplete)
                    else agentCatalogStore.updateCustomAgent(id = existingId, version = latestVersion, spec = spec, onComplete = onComplete)
                },
            )
        }
        is SettingsEditorRoute.BindingEditor -> {
            val latestModel = settingsState.models.firstOrNull { it.id == route.model.id } ?: route.model
            val storedBinding = (storedDraft as? SettingsBindingDraft)?.takeIf { it.routeKey == routeKey }
            val draft = storedBinding ?: if (modelsLoaded && channelsLoaded) {
                createInitialBindingDraft(
                    routeKey = routeKey,
                    model = latestModel,
                    channels = settingsState.channels,
                    priorityOrder = settingsStore.priorityOrderFor(latestModel.id),
                )
            } else {
                null
            }
            if (draft == null) {
                BindingLoadingPlaceholder(
                    model = latestModel,
                    errorMessage = settingsState.errorMessage,
                    showMasterToggle = showMasterToggle,
                    onBack = onBack,
                    onRetry = onRetryLoadBindings,
                )
            } else {
                BindingEditorPage(
                    draft = draft,
                    model = latestModel,
                    channels = settingsState.channels,
                    saveController = saveController,
                    onBack = onBack,
                    onDraftChange = { next -> settingsStore.putEditorDraft(routeKey, next) },
                    onDiscardDraft = { settingsStore.removeEditorDraft(routeKey) },
                    onSaveBindings = { modelId, version, priorityEnabled, initialBindings, ordered ->
                        val latestVersion = settingsStore.state.value.models.firstOrNull { it.id == modelId }?.version ?: version
                        val submittedRev = settingsStore.state.value.draftRevisionFor(routeKey)
                        settingsStore.updateBindings(
                            modelId = modelId,
                            version = latestVersion,
                            priorityEnabled = priorityEnabled,
                            orderedBindings = ordered,
                            initialBindings = initialBindings,
                            submittedDraftRevision = submittedRev,
                            editorRouteKey = routeKey,
                            onComplete = boundOutcome(
                                slotKey = routeKey,
                                submittedDraftRevision = submittedRev,
                                onAfterSuccess = { settingsStore.loadChannels() },
                            ),
                        )
                    },
                )
            }
        }
    }
}
