package com.mochy.android.features.settings

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.saveable.rememberSaveableStateHolder
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.domain.auth.DeploymentCapabilities
import com.mochy.android.domain.auth.ServerUrlNormalizer
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.shared.navigation.MochyPredictiveBackHandler
import com.mochy.android.shared.navigation.MochyRegularSplitLayout
import com.mochy.android.shared.navigation.MochyStackHost
import com.mochy.android.stores.AgentCatalogStore
import com.mochy.android.stores.AppSessionStore
import com.mochy.android.stores.PreferencesStore
import com.mochy.android.stores.PushRegistrationStore
import com.mochy.android.stores.SettingsStore
import com.mochy.android.stores.state.SettingsChannelDraft
import kotlinx.coroutines.launch

/**
 * Isolated L3 Settings screen hosting a multi-level dual-layer [MochyStackHost] across all
 * 9 Web-aligned sections plus full-screen pushed CRUD editors (`Channel`, `Model`, `Agent`,
 * `Binding`), floating [MochySaveBar], capability gating, and unsaved-changes confirmation.
 * `activeSection` is preserved in saveable state across compact/regular shell resize.
 */
@Composable
fun SettingsScreen(
    appSessionStore: AppSessionStore,
    preferencesStore: PreferencesStore,
    settingsStore: SettingsStore,
    agentCatalogStore: AgentCatalogStore,
    pushRegistrationStore: PushRegistrationStore,
    modifier: Modifier = Modifier,
    capabilities: DeploymentCapabilities? = null,
    initialSection: SettingsSection? = null,
    onConsumeRequestedSection: (() -> Unit)? = null,
    defaultServerUrl: String = "",
    onLaunchAuthorizeUrl: (String) -> Unit = {},
    onReregisterPush: () -> Unit = {},
    onNavigateBack: (() -> Unit)? = null,
    onEditorActiveChange: (Boolean) -> Unit = {},
    isMasterVisible: Boolean = !LocalMochyAdaptiveMetrics.current.prefersOverlayMasterWhenExpanded,
    onToggleMaster: () -> Unit = {},
    onDismissOverlayMaster: () -> Unit = {},
) {
    val sessionState by appSessionStore.state.collectAsStateWithLifecycle()
    val settingsState by settingsStore.state.collectAsStateWithLifecycle()
    val catalogState by agentCatalogStore.state.collectAsStateWithLifecycle()
    val prefsState by preferencesStore.state.collectAsStateWithLifecycle()

    val saveController = remember { SettingsSaveController() }
    val settingsStateHolder = rememberSaveableStateHolder()
    val activeSection = remember(settingsState.activeSectionSlug) {
        resolveSettingsSectionFromSlug(settingsState.activeSectionSlug)
    }
    val activeEditorKey = settingsState.activeEditorKey
    var activeEditorSnapshot by remember { mutableStateOf<SettingsEditorRoute?>(null) }
    val activeEditor = remember(
        activeEditorKey, activeEditorSnapshot,
        settingsState.models, settingsState.channels, settingsState.channelPresets, catalogState.agentPresets,
    ) {
        val key = activeEditorKey ?: return@remember null
        activeEditorSnapshot?.takeIf { encodeEditorRouteKey(it) == key }
            ?: resolveEditorRoute(key, settingsState, catalogState)
    }
    var pendingAction by remember { mutableStateOf<PendingNavigationAction?>(null) }
    var pendingModelDelete by remember { mutableStateOf<ModelCatalogEntry?>(null) }
    var discardSignal by remember { mutableIntStateOf(0) }
    var lastHandledDiscardSeq by rememberSaveable { mutableLongStateOf(settingsState.discardSeq) }
    val hasPendingExternalDiscard = settingsState.discardSeq != lastHandledDiscardSeq
    val effectiveActiveEditor = if (hasPendingExternalDiscard) null else activeEditor
    var modelsLoaded by remember(settingsStore, sessionState.activeScope) {
        mutableStateOf(settingsState.models.isNotEmpty())
    }
    var channelsLoaded by remember(settingsStore, sessionState.activeScope) {
        mutableStateOf(settingsState.channels.isNotEmpty())
    }
    val loadScope = rememberCoroutineScope()
    val currentOnEditorActiveChange by rememberUpdatedState(onEditorActiveChange)
    val currentOnConsumeRequestedSection by rememberUpdatedState(onConsumeRequestedSection)

    fun refreshModels() {
        val job = settingsStore.loadModels()
        loadScope.launch {
            job.join()
            val s = settingsStore.state.value
            if (!job.isCancelled && (s.errorMessage == null || s.models.isNotEmpty())) modelsLoaded = true
        }
    }

    fun refreshModelsAndChannels() {
        refreshModels()
        val cJob = settingsStore.loadChannels()
        loadScope.launch {
            cJob.join()
            val s = settingsStore.state.value
            if (!cJob.isCancelled && (s.errorMessage == null || s.channels.isNotEmpty())) channelsLoaded = true
        }
    }

    val isAdmin = sessionState.activeUser?.isAdmin == true || settingsState.account?.isAdmin == true
    val visibleSections = remember(isAdmin, capabilities) {
        filterVisibleSettingsSections(isAdmin = isAdmin, capabilities = capabilities)
    }
    val activeUserLabel = sessionState.activeUser?.name?.ifBlank { sessionState.activeUser?.email } ?: "本地用户"
    val activeServerHost = sessionState.activeServer?.baseUrl?.let(ServerUrlNormalizer::displayHost).orEmpty()

    fun setEditor(route: SettingsEditorRoute?) {
        val previousKey = settingsStore.state.value.activeEditorKey
        val nextKey = route?.let(::encodeEditorRouteKey)
        activeEditorSnapshot = route
        settingsStore.setActiveEditorKey(nextKey)
        if (previousKey != null && previousKey != nextKey) {
            val prevProbeKey = (settingsStore.state.value.editorDrafts[previousKey] as? SettingsChannelDraft)?.probeKey
            settingsStore.removeEditorDraft(previousKey, prevProbeKey)
        }
        saveController.beginInstance()
        if (route == null) settingsStore.markDirty(false)
    }

    fun discardChanges(closeActiveEditor: Boolean = false) {
        saveController.invalidatePendingSubmissions()
        saveController.onDiscardAction?.invoke()
        settingsStore.clearDrafts()
        if (closeActiveEditor) {
            setEditor(null)
        } else {
            saveController.reset()
            settingsStore.markDirty(false)
        }
        discardSignal++
    }

    fun applyAction(action: PendingNavigationAction) {
        when (action) {
            PendingNavigationAction.PopOne -> {
                if (activeEditorKey != null) {
                    setEditor(null)
                } else {
                    settingsStore.setActiveSectionSlug(null)
                    saveController.beginInstance()
                }
            }
            PendingNavigationAction.NavigateBack -> onNavigateBack?.invoke()
            is PendingNavigationAction.SwitchSection -> {
                setEditor(null)
                settingsStore.setActiveSectionSlug(action.target.toSlug())
            }
            is PendingNavigationAction.OpenEditor -> setEditor(action.route)
        }
    }

    fun requestNavigation(action: PendingNavigationAction) {
        if (saveController.isDirty || settingsState.isDirty) pendingAction = action else applyAction(action)
    }

    val isEditorOpen = activeEditorKey != null && !hasPendingExternalDiscard
    LaunchedEffect(isEditorOpen) { currentOnEditorActiveChange(isEditorOpen) }
    DisposableEffect(Unit) { onDispose { currentOnEditorActiveChange(false) } }

    LaunchedEffect(saveController.isDirty, activeEditorKey, hasPendingExternalDiscard) {
        if (!hasPendingExternalDiscard && activeEditorKey != null) {
            settingsStore.markDirty(saveController.isDirty)
        }
    }

    LaunchedEffect(settingsState.discardSeq) {
        if (settingsState.discardSeq != lastHandledDiscardSeq) {
            lastHandledDiscardSeq = settingsState.discardSeq
            discardChanges(closeActiveEditor = true)
        }
    }

    LaunchedEffect(initialSection) {
        if (initialSection != null) {
            if (initialSection != activeSection) {
                requestNavigation(PendingNavigationAction.SwitchSection(initialSection))
            }
            currentOnConsumeRequestedSection?.invoke()
        }
    }

    LaunchedEffect(activeSection) {
        if (activeEditorKey == null) {
            saveController.reset()
        }
        settingsStore.clearMessages()
        when (activeSection) {
            SettingsSection.ACCOUNT, SettingsSection.GENERAL -> settingsStore.loadAccountAndPreferences()
            SettingsSection.MODELS, SettingsSection.CHANNELS -> refreshModelsAndChannels()
            SettingsSection.AGENT -> {
                agentCatalogStore.refreshCatalog(); settingsStore.loadMemory(); settingsStore.loadAccountAndPreferences()
            }
            SettingsSection.WEB_SEARCH -> { settingsStore.loadWebSearch(); refreshModels() }
            SettingsSection.DEVICES -> settingsStore.loadDevices()
            SettingsSection.USAGE, SettingsSection.APPEARANCE, null -> Unit
        }
    }

    val closeCompletedEditor: () -> Unit = { setEditor(null) }
    val masterBackHandler: (() -> Unit)? = onNavigateBack?.let {
        { requestNavigation(PendingNavigationAction.NavigateBack) }
    }
    val isSaveBarSaving = settingsState.isSaving ||
        (effectiveActiveEditor is SettingsEditorRoute.AgentEditor && catalogState.isLoading)

    val renderEntry: @Composable (
        entry: SettingsStackEntry,
        showBack: Boolean,
        showMasterToggle: Boolean,
        masterVisible: Boolean,
        toggleMaster: (() -> Unit)?,
    ) -> Unit = { entry, showBack, showMasterToggle, masterVisible, toggleMaster ->
        SettingsStackEntryHost(
            entry = entry,
            showBack = showBack,
            showMasterToggle = showMasterToggle,
            isMasterVisible = masterVisible,
            onToggleMaster = toggleMaster,
            visibleSections = visibleSections,
            activeUserLabel = activeUserLabel,
            activeServerHost = activeServerHost,
            isAdmin = isAdmin,
            masterBackHandler = masterBackHandler,
            appSessionStore = appSessionStore,
            preferencesStore = preferencesStore,
            settingsStore = settingsStore,
            agentCatalogStore = agentCatalogStore,
            pushRegistrationStore = pushRegistrationStore,
            settingsState = settingsState,
            catalogState = catalogState,
            prefsState = prefsState,
            saveController = saveController,
            discardSignal = discardSignal,
            modelsLoaded = modelsLoaded,
            channelsLoaded = channelsLoaded,
            defaultServerUrl = defaultServerUrl,
            onLaunchAuthorizeUrl = onLaunchAuthorizeUrl,
            onReregisterPush = onReregisterPush,
            onRetryLoadBindings = ::refreshModelsAndChannels,
            onRequestNavigation = ::requestNavigation,
            onEditorCompleted = closeCompletedEditor,
            onRequestDeleteModel = { target -> pendingModelDelete = target },
        )
    }

    val metrics = LocalMochyAdaptiveMetrics.current
    val isWide = metrics.isRegularShell
    val useOverlayMaster = isWide && metrics.prefersOverlayMasterWhenExpanded
    val showMasterToggle = isWide && (!isMasterVisible || useOverlayMaster)
    val visibleActiveSection = activeSection?.takeIf { it in visibleSections }
    val resolvedSection = visibleActiveSection ?: if (isWide) visibleSections.firstOrNull() else null

    Box(
        modifier = modifier.fillMaxSize(),
    ) {
        MochyPredictiveBackHandler(
            enabled = isWide && effectiveActiveEditor == null && (saveController.isDirty || settingsState.isDirty),
            onBackCompleted = { requestNavigation(PendingNavigationAction.NavigateBack) },
        )

        if (isWide && resolvedSection != null) {
            val detailStack = buildList {
                add(SettingsStackEntry.Section(resolvedSection))
                effectiveActiveEditor?.let { add(SettingsStackEntry.Editor(it)) }
            }
            MochyRegularSplitLayout(
                metrics = metrics,
                isMasterVisible = isMasterVisible,
                onDismissOverlayMaster = onDismissOverlayMaster,
                useOverlayMaster = useOverlayMaster,
                masterPane = { masterModifier ->
                    SettingsMasterPane(
                        sections = visibleSections,
                        selectedSection = resolvedSection,
                        activeUserLabel = activeUserLabel,
                        activeServerHost = activeServerHost,
                        isAdmin = isAdmin,
                        onSelectSection = { section ->
                            if (useOverlayMaster) onDismissOverlayMaster()
                            requestNavigation(PendingNavigationAction.SwitchSection(section))
                        },
                        onNavigateBack = null,
                        isRegularSplit = true,
                        modifier = masterModifier,
                    )
                },
                detailContent = {
                    MochyStackHost(
                        entries = detailStack,
                        keyOf = { it.key },
                        onPop = { requestNavigation(PendingNavigationAction.PopOne) },
                        modifier = Modifier.fillMaxSize(),
                        stateHolder = settingsStateHolder,
                    ) { entry, _ ->
                        renderEntry(
                            entry,
                            false,
                            showMasterToggle,
                            isMasterVisible,
                            if (showMasterToggle) onToggleMaster else null,
                        )
                    }
                },
            )
        } else {
            val compactStack = buildList {
                add(SettingsStackEntry.Master)
                resolvedSection?.let { add(SettingsStackEntry.Section(it)) }
                if (resolvedSection != null) effectiveActiveEditor?.let { add(SettingsStackEntry.Editor(it)) }
            }
            MochyStackHost(
                entries = compactStack,
                keyOf = { it.key },
                onPop = { requestNavigation(PendingNavigationAction.PopOne) },
                stateHolder = settingsStateHolder,
            ) { entry, _ -> renderEntry(entry, true, false, false, null) }
        }

        MochySaveBar(
            visible = saveController.isDirty && !hasPendingExternalDiscard,
            isSaving = isSaveBarSaving,
            validationError = saveController.validationError,
            allowRetryOnError = saveController.isServerError,
            onSave = { saveController.onSaveAction?.invoke() },
            onDiscard = { discardChanges(closeActiveEditor = false) },
            modifier = Modifier.align(Alignment.BottomCenter),
        )

        SettingsConfirmDialogs(
            pendingAction = pendingAction,
            pendingModelDelete = pendingModelDelete,
            onConfirmDiscard = {
                val action = pendingAction
                pendingAction = null
                discardChanges()
                if (action != null) applyAction(action)
            },
            onDismissDiscard = { pendingAction = null },
            onConfirmDeleteModel = {
                val target = pendingModelDelete
                pendingModelDelete = null
                if (target != null) {
                    settingsStore.deleteModel(target.id, target.version)
                    closeCompletedEditor()
                }
            },
            onDismissDeleteModel = { pendingModelDelete = null },
        )
    }
}
