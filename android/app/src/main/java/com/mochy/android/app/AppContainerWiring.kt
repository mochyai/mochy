package com.mochy.android.app

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.auth.DeploymentCapabilities
import com.mochy.android.domain.chat.NEW_CONVERSATION_DRAFT_KEY
import com.mochy.android.domain.workspace.LiveRunNotificationState
import com.mochy.android.shared.media.pruneStalePastedImages
import com.mochy.android.stores.state.ChatSessionUiState
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/**
 * Reactive L4 cross-store coordinator observing `(serverId, userSub)` scope switches,
 * capability reconciliation, cold-start deep-link replay, pending share orphan cleanup,
 * display preference sync, and Live Updates / foreground suppression.
 */
internal class AppContainerWiring(
    private val container: AppContainer,
    private val bridges: AppContainerBridges,
) {
    private val scope = container.containerScope
    private var lastObservedScope: ServerIdentityScope? = null
    private var hasObservedInitialScope: Boolean = false
    private var lastLiveRunStartedAtMs: Long = 0L
    private var lastTrackedBranchId: String? = null
    private var lastTrackedPhaseWasActive: Boolean = false

    fun startReactiveWiring() {
        container.preferencesStore.loadLocal()
        applyDisplayPreferencesToEngines()
        container.networkConnectivityMonitor.start()
        container.appSessionStore.restoreSavedSession()
        container.environmentsStore.setOnEnvironmentRemoved { envId ->
            container.terminalSessionStore.disconnectTerminalOnUserLeave(envId)
        }
        container.settingsStore.setOnDeviceRevoked { machineId ->
            container.environmentsStore.handleDeviceRevoked(machineId)
            container.terminalSessionStore.disconnectTerminalOnUserLeave(machineId)
        }

        observeActiveScopeChanges()
        observePendingInboundShareDismissal()
        observeNetworkRecovery()
        observeCapabilitiesForNavigation()
        observeEnvironmentSelectionForOverlays()
        observeDisplayPreferences()
        observeRecentConversationsForShortcuts()
        observeLiveRunAndForegroundBranch()
        observeLiveEnvironmentFocus()
    }

    private fun observeLiveEnvironmentFocus() {
        scope.launch {
            container.chatSessionStore.state
                .map { Triple(it.branchId, it.aguiState.latestEnvironmentFocus, it.aguiState.latestEnvironmentFocusKey) }
                .distinctUntilChanged()
                .collect { (branchId, focus, _) ->
                    if (!branchId.isNullOrBlank() && focus != null) {
                        container.sessionPanelStore.applyStreamEnvironmentFocus(branchId, focus)
                    }
                }
        }
    }

    private fun observeEnvironmentSelectionForOverlays() {
        scope.launch {
            container.environmentsStore.state
                .map { it.selectedEnvironmentId }
                .distinctUntilChanged()
                .collect { activeEnvId ->
                    container.navigationState.pruneEnvironmentOverlays(activeEnvId)
                }
        }
    }

    private fun observeRecentConversationsForShortcuts() {
        scope.launch {
            container.conversationListStore.state
                .map { it.conversations }
                .distinctUntilChanged()
                .collect { conversations ->
                    val snapshot = container.appSessionStore.currentAuthSnapshot()
                    val activeScope = snapshot.scope
                    val pinnedEpoch = snapshot.epoch
                    if (activeScope != null) {
                        container.shortcutPublisher.publishRecentConversations(
                            conversations = conversations,
                            scope = activeScope,
                            isAuthCurrent = {
                                container.appSessionStore.authEpoch == pinnedEpoch &&
                                    container.appSessionStore.state.value.activeScope == activeScope
                            },
                        )
                    }
                }
        }
    }

    private fun observePendingInboundShareDismissal() {
        scope.launch {
            var previousSize = container.pendingInboundShareQueue.value.size
            container.pendingInboundShareQueue.collect { current ->
                if (current.size < previousSize) {
                    val activeScope = container.appSessionStore.state.value.activeScope
                    scope.launch(Dispatchers.IO) {
                        val queuedUris = container.allPendingInboundShareUris()
                        val referenced = activeScope?.let { container.draftStore.referencedAttachmentUris(it) }.orEmpty() + queuedUris
                        InboundShareParser.purgeOrphanShareCache(container.cacheDirRoot, referenced)
                        if (activeScope != null) {
                            pruneStalePastedImages(
                                cacheDir = container.cacheDirRoot,
                                allDraftReferencedUris = container.draftStore.allPersistedAttachmentUris() + referenced,
                            )
                        }
                    }
                }
                previousSize = current.size
            }
        }
    }

    private fun observeNetworkRecovery() {
        scope.launch {
            var wasOnline = container.networkConnectivityMonitor.isOnline.value
            container.networkConnectivityMonitor.isOnline.collect { isOnline ->
                if (!wasOnline && isOnline) {
                    handleForeground()
                }
                wasOnline = isOnline
            }
        }
    }

    fun handleForeground() {
        if (container.appSessionStore.state.value.activeScope == null) return
        container.capabilitiesStore.refreshAsync()
        scope.launch { container.conversationListStore.refresh() }
        container.conversationListStore.startActivityStream()
        container.chatSessionStore.handleForeground()
    }

    /**
     * Race-free process-restore entry point: restores the navigation map immediately and, if the
     * authenticated scope is already live, validates `(serverId, userSub)` and hydrates the
     * restored chat branch silently without overriding the user's restored tab.
     */
    fun restoreNavigationState(values: Map<String, String>) {
        container.navigationState.restoreSnapshotFromMap(values)
        val activeScope = container.appSessionStore.state.value.activeScope ?: return
        reconcileAndHydrateRestoredNavigation(activeScope)
    }

    /**
     * Coordinates compact <-> regular layout mode transitions at L4 so unfolding onto a
     * remembered branch or fresh draft always synchronizes [ChatSessionStore] and [DraftStore]
     * with [AppNavigationState].
     */
    fun syncLayoutMode(isRegularShell: Boolean) {
        val hasDraftContent = container.draftStore.state.value.hasSendableContent
        val before = container.navigationState.state.value
        container.navigationState.syncLayoutMode(
            isRegularShell = isRegularShell,
            hasDraftContent = hasDraftContent,
        )
        val after = container.navigationState.state.value
        if (!isRegularShell) return
        val activeScope = container.appSessionStore.state.value.activeScope ?: return
        val targetBranchId = after.activeBranchId?.takeIf { it.isNotBlank() }
        if (targetBranchId != null) {
            if (before.activeBranchId != targetBranchId ||
                container.chatSessionStore.state.value.branchId != targetBranchId ||
                container.draftStore.state.value.activeBranchKey != targetBranchId
            ) {
                bridges.hydrateConversation(targetBranchId)
            }
        } else if (after.isComposingNewDraft) {
            val returningFromBranch = container.chatSessionStore.state.value.branchId != null ||
                container.draftStore.state.value.activeBranchKey != NEW_CONVERSATION_DRAFT_KEY
            if (returningFromBranch) {
                bridges.resetToNewDraftDetachingInFlight(closeMap = false, bumpSelectionGeneration = false)
            }
        }
    }

    private fun observeActiveScopeChanges() {
        scope.launch {
            container.appSessionStore.state
                .map { it.activeScope }
                .distinctUntilChanged()
                .collectLatest { activeScope ->
                    val previousScope = lastObservedScope
                    val isInitialNullEmission = !hasObservedInitialScope && previousScope == null && activeScope == null
                    hasObservedInitialScope = true
                    lastObservedScope = activeScope
                    if (isInitialNullEmission) {
                        // Preserve cold-start pending deep links and staged share files until restoreSavedSession finishes.
                        return@collectLatest
                    }
                    val shouldResetNavigation = previousScope != null
                    resetAllStoresForScope(previousScope, activeScope, resetNavigation = shouldResetNavigation)
                    if (activeScope != null) {
                        bootstrapAuthenticatedScope()
                    }
                }
        }
    }

    private suspend fun resetAllStoresForScope(
        previousScope: ServerIdentityScope?,
        activeScope: ServerIdentityScope?,
        resetNavigation: Boolean,
    ) {
        val isInitialHydration = previousScope == null && activeScope != null
        bridges.onScopeReset()
        if (!isInitialHydration) {
            container.clearPendingInboundShareForScope(); container.clearPendingProtectedNavigationForScope()
        }
        container.capabilitiesStore.resetForScope(activeScope); container.preferencesStore.resetForScope(activeScope)
        container.conversationListStore.resetForScope(activeScope); container.draftStore.resetForScope(activeScope)
        container.chatSessionStore.resetForScope(activeScope); container.conversationMapStore.resetForScope(activeScope)
        container.sessionPanelStore.resetForScope(activeScope); container.agentCatalogStore.resetForScope(activeScope)
        container.cloudSpaceStore.resetForScope(activeScope); container.environmentsStore.resetForScope(activeScope)
        container.filePreviewStore.resetForScope(activeScope); container.terminalSessionStore.resetForScope(activeScope)
        container.settingsStore.resetForScope(activeScope); container.pushRegistrationStore.resetForScope(activeScope)

        val pendingShareUris = if (isInitialHydration) container.allPendingInboundShareUris() else emptyList()
        val referencedForActive = activeScope?.let { container.draftStore.referencedAttachmentUris(it) }.orEmpty() + pendingShareUris
        scope.launch(Dispatchers.IO) {
            if (activeScope == null) {
                InboundShareParser.deleteAllShareCache(container.cacheDirRoot)
            } else {
                if (previousScope != null && previousScope != activeScope) {
                    InboundShareParser.deleteScopeShareCache(container.cacheDirRoot, previousScope)
                }
                InboundShareParser.purgeOrphanShareCache(container.cacheDirRoot, referencedForActive)
                pruneStalePastedImages(
                    cacheDir = container.cacheDirRoot,
                    allDraftReferencedUris = container.draftStore.allPersistedAttachmentUris() + referencedForActive,
                )
            }
        }

        if (resetNavigation) container.navigationState.resetForScopeChange()
        withContext(NonCancellable) {
            when {
                activeScope == null -> container.shortcutPublisher.clearAllSuspended()
                previousScope != null && previousScope != activeScope -> container.shortcutPublisher.clearForScopeSuspended(previousScope)
            }
        }
        container.liveRunNotificationCoordinator.endAll()
        lastTrackedBranchId = null; lastLiveRunStartedAtMs = 0L; lastTrackedPhaseWasActive = false
    }

    private suspend fun bootstrapAuthenticatedScope() {
        val activeScope = container.appSessionStore.state.value.activeScope ?: return
        container.appSessionStore.state.value.probedCapabilities?.let {
            container.capabilitiesStore.applyProbed(it)
        }
        container.capabilitiesStore.refreshAsync()
        container.conversationListStore.startActivityStream()
        container.agentCatalogStore.refreshCatalog()
        container.environmentsStore.refreshCatalog()
        container.sessionPanelStore.loadDefaultEnvironmentAsync()
        container.preferencesStore.syncFromServerAsync()

        val replayed = replayPendingDeepLinkIfReady(container.capabilitiesStore.state.value.capabilities)
        if (!replayed) {
            reconcileAndHydrateRestoredNavigation(activeScope)
        }
        container.conversationListStore.refresh()
    }

    private fun reconcileAndHydrateRestoredNavigation(activeScope: ServerIdentityScope) {
        container.navigationState.reconcileRestoredScope(activeScope)
        container.capabilitiesStore.state.value.capabilities?.let { caps ->
            container.navigationState.reconcileCapabilities(caps)
        }
        val nav = container.navigationState.state.value
        if (nav.pendingDeepLink != null) return
        val targetBranch = nav.activeBranchId?.takeIf { it.isNotBlank() }
            ?: nav.rememberedChatBranchId?.takeIf { it.isNotBlank() && !nav.isExplicitNewDraft }
        if (targetBranch != null) {
            // Hydrate chat & draft silently so restoring on SETTINGS / CLOUD_SPACE preserves the tab.
            bridges.hydrateConversation(targetBranch)
        } else if (nav.isComposingNewDraft) {
            container.draftStore.loadDraft(activeScope, NEW_CONVERSATION_DRAFT_KEY)
        }
    }

    private fun replayPendingDeepLinkIfReady(capabilities: DeploymentCapabilities?): Boolean {
        val activeScope = container.appSessionStore.state.value.activeScope ?: return false
        if (activeScope.serverId.isBlank()) return false
        val result = container.navigationState.consumePendingDeepLink(
            isAuthenticated = true,
            capabilities = capabilities,
        ) ?: return false
        applyDeepLinkRouteResult(
            container = container,
            result = result,
            openConversation = { bridges.openConversation(it) },
            openNewDraft = { bridges.openNewDraft() },
        )
        return true
    }

    private fun observeCapabilitiesForNavigation() {
        scope.launch {
            container.capabilitiesStore.state
                .map { it.capabilities }
                .distinctUntilChanged()
                .collect { caps ->
                    container.navigationState.reconcileCapabilities(caps)
                    if (caps != null) {
                        replayPendingDeepLinkIfReady(caps)
                    }
                }
        }
    }

    private fun observeDisplayPreferences() {
        scope.launch {
            container.preferencesStore.state
                .map { it.display }
                .distinctUntilChanged()
                .collect { applyDisplayPreferencesToEngines() }
        }
    }

    private fun applyDisplayPreferencesToEngines() {
        val display = container.preferencesStore.state.value.display
        container.tactileEngine.setEnabled(display.hapticsEnabled)
        container.ambientSoundEngine.setEnabled(display.ambientSoundEnabled)
        container.liveRunNotificationCoordinator.setNotificationsEnabled(display.pushNotificationsEnabled)
    }

    private fun observeLiveRunAndForegroundBranch() {
        scope.launch {
            val visibilityFlow = combine(
                container.navigationState.state, container.adaptiveMetrics, container.isAppInForeground,
            ) { navState, metrics, isForeground ->
                val presentation = resolveWorkspaceOverlayPresentation(metrics, navState)
                ForegroundChatVisibility(
                    isForeground = isForeground,
                    activeForegroundBranchId = if (isForeground) presentation.activeForegroundChatBranchId else null,
                    isOverlayBlockingChat = presentation.hasBlockingFullScreenOverlay,
                )
            }.distinctUntilChanged()
            combine(container.chatSessionStore.state, visibilityFlow) { chatState, visibility ->
                LiveForegroundContext(buildLiveRunNotificationState(chatState), visibility)
            }.distinctUntilChanged().collect { (liveState, visibility) ->
                container.pushRegistrationStore.setActiveForegroundBranch(visibility.activeForegroundBranchId)
                if (liveState == null) return@collect
                container.liveRunNotificationCoordinator.updateFromRun(
                    state = liveState, isAppInForeground = visibility.isForeground,
                    activeForegroundBranchId = visibility.activeForegroundBranchId,
                    isOverlayBlockingChat = visibility.isOverlayBlockingChat,
                )
            }
        }
    }

    private data class ForegroundChatVisibility(
        val isForeground: Boolean, val activeForegroundBranchId: String?, val isOverlayBlockingChat: Boolean,
    )
    private data class LiveForegroundContext(val liveState: LiveRunNotificationState?, val visibility: ForegroundChatVisibility)

    private fun buildLiveRunNotificationState(chatState: ChatSessionUiState): LiveRunNotificationState? {
        val branchId = chatState.branchId?.takeIf { it.isNotBlank() } ?: run {
            lastTrackedPhaseWasActive = false
            return null
        }
        val mappedPhase = LiveRunNotificationPolicy.mapRunPhase(chatState.runPhase) ?: run {
            lastTrackedPhaseWasActive = false
            return null
        }
        val isActive = chatState.runPhase.isActive
        if (lastTrackedBranchId != branchId || (isActive && (!lastTrackedPhaseWasActive || lastLiveRunStartedAtMs == 0L))) {
            lastTrackedBranchId = branchId
            lastLiveRunStartedAtMs = System.currentTimeMillis()
        }
        lastTrackedPhaseWasActive = isActive
        return LiveRunNotificationPolicy.buildNotificationState(
            chatState = chatState,
            mappedPhase = mappedPhase,
            startedAtEpochMs = lastLiveRunStartedAtMs,
            summary = bridges.findBranchSummary(branchId),
        )
    }
}
