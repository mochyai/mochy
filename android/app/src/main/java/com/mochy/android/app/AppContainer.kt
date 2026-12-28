package com.mochy.android.app

import android.content.Context
import android.content.Intent
import com.mochy.android.BuildConfig
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.chat.QueuedTurn
import com.mochy.android.domain.layout.AdaptiveLayoutCalculator
import com.mochy.android.domain.layout.AdaptiveLayoutMetrics
import com.mochy.android.domain.session.AgentSpec
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.features.chat.share.ShareImageRenderRequest
import com.mochy.android.shared.navigation.AppDockTab
import com.mochy.android.shared.feedback.AmbientSoundEngine
import com.mochy.android.shared.feedback.TactileEngine
import com.mochy.android.stores.AgentCatalogStore
import com.mochy.android.stores.AppSessionStore
import com.mochy.android.stores.CapabilitiesStore
import com.mochy.android.stores.ChatSessionStore
import com.mochy.android.stores.CloudSpaceStore
import com.mochy.android.stores.ConversationListStore
import com.mochy.android.stores.ConversationMapStore
import com.mochy.android.stores.DraftStore
import com.mochy.android.stores.EnvironmentsStore
import com.mochy.android.stores.FilePreviewStore
import com.mochy.android.stores.PreferencesStore
import com.mochy.android.stores.PushRegistrationStore
import com.mochy.android.stores.QueuedFileCachePersistence
import com.mochy.android.stores.SessionPanelStore
import com.mochy.android.stores.SettingsStore
import com.mochy.android.stores.TerminalSessionStore
import com.mochy.android.transport.TransportConfig
import com.mochy.android.transport.api.ActivityStreamClient
import com.mochy.android.transport.api.AgentCatalogClient
import com.mochy.android.transport.api.BranchEnvironmentClient
import com.mochy.android.transport.api.CapabilitiesClient
import com.mochy.android.transport.api.ChatAttachmentClient
import com.mochy.android.transport.api.ChatBranchClient
import com.mochy.android.transport.api.CloudSpaceClient
import com.mochy.android.transport.api.ConversationTreeClient
import com.mochy.android.transport.api.EnvironmentsClient
import com.mochy.android.transport.api.PushClient
import com.mochy.android.transport.api.SessionResourcesClient
import com.mochy.android.transport.api.SettingsAdminClient
import com.mochy.android.transport.api.TerminalSessionClient
import com.mochy.android.transport.auth.AuthSessionClient
import com.mochy.android.transport.auth.CustomTabsAuthLauncher
import com.mochy.android.transport.auth.KeystoreCredentialStore
import com.mochy.android.transport.auth.ServerRegistryPersistence
import com.mochy.android.transport.http.AuthSnapshot
import com.mochy.android.transport.http.HTTPClient
import com.mochy.android.transport.http.MediaDataClient
import com.mochy.android.transport.http.SSEClient
import com.mochy.android.transport.local.DraftPersistence
import com.mochy.android.transport.local.LastConversationCache
import com.mochy.android.transport.local.LocalPreferencesPersistence
import com.mochy.android.transport.network.AndroidNetworkConnectivityMonitor
import com.mochy.android.transport.network.NetworkConnectivityMonitor
import java.io.File
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow

/**
 * L4 manual dependency injection and composition root owning L1 transport clients,
 * hardware feedback & Live Updates engines, all L2 domain stores, and L4 cross-store wiring.
 *
 * Strictly delegates transport-exclusive primitives (OkHttp, KeyStore, SharedPreferences,
 * Custom Tabs) to `com.mochy.android.transport`.
 */
class AppContainer(
    context: Context,
    transportConfig: TransportConfig = TransportConfig(),
    dispatcher: CoroutineDispatcher = Dispatchers.Default,
) {
    internal val appContext: Context = context.applicationContext
    internal val containerScope: CoroutineScope = CoroutineScope(SupervisorJob() + dispatcher)

    @Volatile
    private var sessionStoreRef: AppSessionStore? = null

    private val _isAppInForeground = MutableStateFlow(false)
    val isAppInForeground: StateFlow<Boolean> = _isAppInForeground.asStateFlow()

    private val _adaptiveMetrics = MutableStateFlow(AdaptiveLayoutCalculator.COMPACT_DEFAULT)
    val adaptiveMetrics: StateFlow<AdaptiveLayoutMetrics> = _adaptiveMetrics.asStateFlow()

    val defaultServerUrl: String = BuildConfig.MOCHY_DEFAULT_SERVER_URL

    // L1 Transport & Local Persistence
    private val httpClient = HTTPClient(
        baseUrlProvider = { sessionStoreRef?.currentBaseUrl().orEmpty() },
        bearerTokenProvider = { sessionStoreRef?.currentBearerToken() },
        config = transportConfig,
        authSnapshotProvider = { sessionStoreRef?.currentAuthSnapshot() ?: AuthSnapshot(serverUrl = "") },
        onUnauthorizedSnapshot = { snapshot -> sessionStoreRef?.onUnauthorized401(snapshot) },
    )
    val networkConnectivityMonitor: NetworkConnectivityMonitor =
        AndroidNetworkConnectivityMonitor(appContext)
    private val sseClient = SSEClient(httpClient)
    internal val mediaDataClient = MediaDataClient(
        httpClient = httpClient,
        cacheDir = File(appContext.cacheDir, MEDIA_CACHE_SUBDIR),
    )
    internal val chatAttachmentClient = ChatAttachmentClient(httpClient)
    private val credentialStore = KeystoreCredentialStore(appContext)
    private val serverRegistryPersistence = ServerRegistryPersistence(appContext)
    internal val customTabsAuthLauncher = CustomTabsAuthLauncher()
    private val authSessionClient = AuthSessionClient(httpClient)
    private val localPreferencesPersistence = LocalPreferencesPersistence(appContext)
    private val lastConversationCache = LastConversationCache(appContext)
    private val draftPersistence = DraftPersistence(appContext)

    // L1 Domain API Clients (all 11)
    private val capabilitiesClient = CapabilitiesClient(httpClient)
    private val activityStreamClient = ActivityStreamClient(httpClient, sseClient)
    private val chatBranchClient = ChatBranchClient(httpClient, sseClient)
    private val conversationTreeClient = ConversationTreeClient(httpClient)
    private val branchEnvironmentClient = BranchEnvironmentClient(httpClient)
    private val sessionResourcesClient = SessionResourcesClient(httpClient)
    private val agentCatalogClient = AgentCatalogClient(httpClient)
    private val cloudSpaceClient = CloudSpaceClient(httpClient)
    private val environmentsClient = EnvironmentsClient(httpClient)
    private val terminalSessionClient = TerminalSessionClient(httpClient)
    private val settingsAdminClient = SettingsAdminClient(httpClient)
    private val pushClient = PushClient(httpClient)

    // Feedback, Shortcuts & Android 16 Live Updates Engines
    val tactileEngine: TactileEngine = TactileEngine(appContext)
    val ambientSoundEngine: AmbientSoundEngine = AmbientSoundEngine(appContext)
    val shortcutPublisher: ShortcutPublisher = ShortcutPublisher(appContext)
    val liveRunNotificationCoordinator: LiveRunNotificationCoordinator =
        LiveRunNotificationCoordinator(appContext)

    private val pendingShareQueue = PendingInboundShareQueue()
    val pendingInboundShareQueue: StateFlow<List<InboundSharePayload>> get() = pendingShareQueue.queue
    val pendingInboundShare: StateFlow<InboundSharePayload?> get() = pendingShareQueue.head

    private val _pendingProtectedNavAction = MutableStateFlow<(() -> Unit)?>(null)
    val pendingProtectedNavAction: StateFlow<(() -> Unit)?> = _pendingProtectedNavAction.asStateFlow()

    // L4 Navigation State
    val navigationState: AppNavigationState = AppNavigationState()

    // L2 Domain Stores (all 14)
    val appSessionStore: AppSessionStore = AppSessionStore(
        capabilitiesClient = capabilitiesClient,
        authClient = authSessionClient,
        credentialStore = credentialStore,
        registryPersistence = serverRegistryPersistence,
        dispatcher = dispatcher,
        onServerRemoved = { serverId -> mediaDataClient.clearServerCache(serverId) },
    )
    val capabilitiesStore: CapabilitiesStore = CapabilitiesStore(capabilitiesClient, dispatcher)
    val preferencesStore: PreferencesStore = PreferencesStore(
        localPersistence = localPreferencesPersistence,
        settingsClient = settingsAdminClient,
        dispatcher = dispatcher,
    )
    val conversationListStore: ConversationListStore = ConversationListStore(
        activityClient = activityStreamClient,
        lastCache = lastConversationCache,
        dispatcher = dispatcher,
        onPreferencesChanged = { preferencesStore.syncFromServerAsync() },
        onBranchDeleted = { branchId -> bridges.onBranchDeleted(branchId) },
    )
    val draftStore: DraftStore = DraftStore(draftPersistence)
    val chatSessionStore: ChatSessionStore = ChatSessionStore(
        chatClient = chatBranchClient,
        dispatcher = dispatcher,
        onVisibleMessagesAppended = { branchId, messageIds ->
            draftStore.includeShareMessagesIfActive(branchId, messageIds)
        },
        isShareSelectionActive = { branchId -> draftStore.isShareSelectionActive(branchId) },
        queuedFilePersistence = QueuedFileCachePersistence(appContext),
    )
    val conversationMapStore: ConversationMapStore = ConversationMapStore(conversationTreeClient, dispatcher)
    val sessionPanelStore: SessionPanelStore = SessionPanelStore(
        resourcesClient = sessionResourcesClient,
        treeClient = conversationTreeClient,
        dispatcher = dispatcher,
        branchEnvClient = branchEnvironmentClient,
    )
    val agentCatalogStore: AgentCatalogStore = AgentCatalogStore(agentCatalogClient, dispatcher)
    val cloudSpaceStore: CloudSpaceStore = CloudSpaceStore(cloudSpaceClient, dispatcher)
    val environmentsStore: EnvironmentsStore = EnvironmentsStore(environmentsClient, dispatcher)
    val filePreviewStore: FilePreviewStore = FilePreviewStore(
        cloudSpaceBytesLoader = { targetId -> cloudSpaceStore.loadFileBytes(targetId) },
        environmentBytesLoader = { envId, path -> environmentsStore.readRemoteFile(envId, path) },
        mediaBytesLoader = { path -> bridges.loadMediaBytes(path) },
        dispatcher = dispatcher,
    )
    val terminalSessionStore: TerminalSessionStore = TerminalSessionStore(terminalSessionClient, dispatcher)
    val settingsStore: SettingsStore = SettingsStore(
        settingsClient = settingsAdminClient,
        dispatcher = dispatcher,
        onCatalogMutated = { agentCatalogStore.refreshCatalog() },
    )
    val pushRegistrationStore: PushRegistrationStore = PushRegistrationStore(pushClient, dispatcher)

    val pushMessagingService: MochyPushMessagingService = MochyPushMessagingService(
        coordinator = liveRunNotificationCoordinator,
        isAppInForegroundProvider = { _isAppInForeground.value },
        activeForegroundBranchProvider = {
            resolveWorkspaceOverlayPresentation(_adaptiveMetrics.value, navigationState.state.value)
                .activeForegroundChatBranchId
        },
        isOverlayBlockingProvider = {
            resolveWorkspaceOverlayPresentation(_adaptiveMetrics.value, navigationState.state.value)
                .hasBlockingFullScreenOverlay
        },
    )

    private val bridges = AppContainerBridges(this, pendingShareQueue)
    private val wiring = AppContainerWiring(this, bridges)

    internal val cacheDirRoot: File
        get() = appContext.cacheDir

    @Volatile
    private var started: Boolean = false

    init {
        sessionStoreRef = appSessionStore
        navigationState.setOnOverlayEntriesRemoved { removedIds ->
            filePreviewStore.clearViewportStates(removedIds)
        }
    }

    fun start() {
        if (started) return
        started = true
        wiring.startReactiveWiring()
    }

    fun setAppInForeground(inForeground: Boolean) { _isAppInForeground.value = inForeground }

    fun updateAdaptiveMetrics(metrics: AdaptiveLayoutMetrics) {
        if (_adaptiveMetrics.value != metrics) _adaptiveMetrics.value = metrics
    }

    fun handleForeground() = wiring.handleForeground()
    fun saveNavigationState(): Map<String, String> = navigationState.saveSnapshotToMap(appSessionStore.state.value.activeScope)
    fun restoreNavigationState(values: Map<String, String>) = wiring.restoreNavigationState(values)
    fun syncLayoutMode(isRegularShell: Boolean) = wiring.syncLayoutMode(isRegularShell)

    fun openConversation(branchId: String) = bridges.openConversation(branchId)
    fun openNewDraft() = bridges.openNewDraft()
    fun sendDraft(workMode: WorkMode, lockEnv: Boolean) = bridges.sendOrEnqueueDraft(workMode, lockEnv, enqueue = false)
    fun enqueueDraft(workMode: WorkMode, lockEnv: Boolean) = bridges.sendOrEnqueueDraft(workMode, lockEnv, enqueue = true)
    fun regenerateMessage(message: ChatMessage, workMode: WorkMode) = bridges.regenerateMessage(message, workMode)
    fun continueBranchRun(workMode: WorkMode, switchChannel: Boolean = false, channelId: String? = null) =
        bridges.continueBranchRun(workMode, switchChannel, channelId)
    fun submitPendingFork(workMode: WorkMode): Job = bridges.submitPendingFork(workMode)
    fun submitSaveAgent(spec: AgentSpec, id: String? = null, version: Long? = null): Job? =
        bridges.submitSaveAgent(spec = spec, id = id, version = version)
    fun recallQueuedTurn(turn: QueuedTurn): Job? = bridges.recallQueuedTurn(turn)
    fun renderShareExport(branchKey: String, renderKey: String, request: ShareImageRenderRequest): Job? =
        bridges.requestShareExportRender(branchKey, renderKey, request)
    fun saveShareExportToGallery(branchKey: String, renderKey: String, jpegBytes: ByteArray, fileName: String): Job? =
        bridges.saveShareExportToGallery(branchKey, renderKey, jpegBytes, fileName)
    fun copyShareExportImage(branchKey: String, renderKey: String, jpegBytes: ByteArray, fileName: String): Job? =
        bridges.copyShareExportImage(branchKey, renderKey, jpegBytes, fileName)
    fun systemShareExportImage(context: Context, branchKey: String, renderKey: String, jpegBytes: ByteArray, fileName: String): Job? =
        bridges.systemShareExportImage(context, branchKey, renderKey, jpegBytes, fileName)

    fun requestProtectedNavigation(action: () -> Unit) {
        val isSettingsDirty = navigationState.state.value.selectedTab == AppDockTab.SETTINGS &&
            settingsStore.state.value.isDirty
        if (isSettingsDirty) _pendingProtectedNavAction.value = action else action()
    }

    fun dismissPendingProtectedNavigation() {
        _pendingProtectedNavAction.value = null
    }

    fun confirmPendingProtectedNavigation() {
        val action = _pendingProtectedNavAction.value ?: return
        _pendingProtectedNavAction.value = null
        settingsStore.requestDiscardAllDrafts()
        action()
    }

    internal fun clearPendingProtectedNavigationForScope() {
        _pendingProtectedNavAction.value = null
    }

    fun deleteBranchAndReturn(branchId: String) = bridges.deleteBranchAndReturn(branchId)

    fun addLocalAttachment(context: Context, attachment: DraftAttachment) =
        bridges.addLocalAttachment(context, attachment)

    fun retryAttachmentUpload(context: Context, attachmentId: String) =
        bridges.retryAttachmentUpload(context, attachmentId)

    fun quoteSpacePathsToChat(paths: List<String>) = bridges.quoteSpacePathsToChat(paths)

    suspend fun loadMediaBytes(pathOrUrl: String): ByteArray? = bridges.loadMediaBytes(pathOrUrl)

    fun handlePushPayload(payload: Map<String, String>): Boolean =
        pushMessagingService.onPushPayloadReceived(payload)

    fun handleDeepLinkUri(uriString: String) = bridges.handleDeepLinkUri(uriString)

    fun handleInboundShareIntent(intent: Intent?) =
        bridges.handleInboundShareIntent(appContext, intent)

    fun handleInboundShare(context: Context, payload: InboundSharePayload) =
        bridges.handleInboundShare(context, payload)

    fun deliverInboundShareToTarget(
        context: Context,
        payload: InboundSharePayload,
        targetBranchId: String?,
    ) = bridges.deliverInboundShareToTarget(context, payload, targetBranchId)

    fun dismissPendingInboundShare() = pendingShareQueue.dismissHead()

    internal fun allPendingInboundShareUris(): List<String> = pendingShareQueue.allStagedUris()

    internal fun clearPendingInboundShareForScope() = pendingShareQueue.clear()

    fun handleAuthCallbackUri(uriString: String) = bridges.handleAuthCallbackUri(uriString)

    fun launchAuthorizeUrl(context: Context, authorizeUrl: String) =
        bridges.launchAuthorizeUrl(context, authorizeUrl)

    fun launchExternalUrl(context: Context, url: String) =
        bridges.launchExternalUrl(context, url)

    fun reregisterPushBestEffort() = bridges.reregisterPushBestEffort()

    fun shutdown() {
        containerScope.cancel()
        networkConnectivityMonitor.stop()
        shortcutPublisher.clearAll()
        liveRunNotificationCoordinator.endAll()
        ambientSoundEngine.release()
        appSessionStore.close()
        capabilitiesStore.close()
        preferencesStore.close()
        conversationListStore.close()
        draftStore.close()
        chatSessionStore.close()
        conversationMapStore.close()
        sessionPanelStore.close()
        agentCatalogStore.close()
        cloudSpaceStore.close()
        environmentsStore.close()
        filePreviewStore.close()
        terminalSessionStore.close()
        settingsStore.close()
        pushRegistrationStore.close()
    }

    private companion object {
        const val MEDIA_CACHE_SUBDIR = "media_cache"
    }
}
