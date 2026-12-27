package com.mochy.android.app

import com.mochy.android.app.AppDeepLinkRouter.withNewDraftOpened
import com.mochy.android.app.AppDeepLinkRouter.withOpenedBranch
import com.mochy.android.designsystem.tokens.EscapePriority
import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.auth.DeploymentCapabilities
import com.mochy.android.domain.layout.AdaptiveLayoutCalculator
import com.mochy.android.domain.layout.AdaptiveLayoutMetrics
import com.mochy.android.shared.navigation.AppDockTab
import com.mochy.android.shared.navigation.resolveActiveDockTab
import com.mochy.android.shared.navigation.visibleTabs
import com.mochy.android.shared.workspace.WorkspaceOverlayEntry
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update

/**
 * Pure L4 navigation state holder enforcing capability-gated tabs, per-tab detail memory,
 * per-tab master collapse & `<700dp` overlay-master open state, compact/regular fold continuity,
 * scoped persistence validation, one-shot search focus events, unified priority-ordered Escape
 * dispatch, LIFO workspace overlays, predictive back, and deep-links.
 */
class AppNavigationState {
    private val _state = MutableStateFlow(AppNavigationSnapshot())
    val state: StateFlow<AppNavigationSnapshot> = _state.asStateFlow()

    @Volatile
    private var onOverlayEntriesRemovedListener: ((Set<String>) -> Unit)? = null
    private val escapeRegistry = PriorityEscapeRegistry()

    fun setOnOverlayEntriesRemoved(listener: ((Set<String>) -> Unit)?) {
        onOverlayEntriesRemovedListener = listener
    }

    private inline fun updateNotifyingRemovedOverlays(
        transform: (AppNavigationSnapshot) -> AppNavigationSnapshot,
    ) {
        var removedIds: Set<String> = emptySet()
        _state.update { cur ->
            val next = transform(cur)
            removedIds = collectRemovedOverlayIds(cur.workspaceOverlaysByTab, next.workspaceOverlaysByTab)
            next
        }
        if (removedIds.isNotEmpty()) onOverlayEntriesRemovedListener?.invoke(removedIds)
    }

    fun availableTabs(capabilities: DeploymentCapabilities?): List<AppDockTab> = visibleTabs(capabilities)

    fun selectTab(tab: AppDockTab, capabilities: DeploymentCapabilities?) {
        val resolved = resolveActiveDockTab(tab, capabilities)
        _state.update { cur ->
            val savedBranch = if (cur.selectedTab == AppDockTab.MESSAGES && cur.activeBranchId != null) {
                cur.activeBranchId
            } else {
                cur.rememberedChatBranchId
            }
            val tabChanged = resolved != cur.selectedTab
            cur.copy(
                selectedTab = resolved,
                skipSidebarEnterAnimation = false,
                rememberedChatBranchId = savedBranch,
                isChatMapOpen = if (tabChanged) false else cur.isChatMapOpen,
                consumedFocusSearchSeq = if (tabChanged) cur.focusSearchSeq else cur.consumedFocusSearchSeq,
            )
        }
    }

    /**
     * Reconciles the active tab once real server [capabilities] arrive. While [capabilities] is
     * `null` during cold-start bootstrap, any restored optional tab (`CLOUD_SPACE` / `ENVIRONMENTS`)
     * is preserved until server capabilities confirm whether it is enabled.
     */
    fun reconcileCapabilities(capabilities: DeploymentCapabilities?) {
        if (capabilities == null) return
        val enabledTabs = visibleTabs(capabilities).toSet()
        updateNotifyingRemovedOverlays { cur ->
            val resolved = resolveActiveDockTab(cur.selectedTab, capabilities)
            val filteredOverlays = cur.workspaceOverlaysByTab.filterKeys { it in enabledTabs }
            val filteredOverlayMasters = cur.overlayMasterOpenTabs.filterTo(LinkedHashSet()) { it in enabledTabs }
            if (resolved == cur.selectedTab &&
                filteredOverlays.size == cur.workspaceOverlaysByTab.size &&
                filteredOverlayMasters == cur.overlayMasterOpenTabs
            ) {
                cur
            } else {
                cur.copy(
                    selectedTab = resolved,
                    workspaceOverlaysByTab = filteredOverlays,
                    overlayMasterOpenTabs = filteredOverlayMasters,
                    isChatMapOpen = if (resolved != cur.selectedTab) false else cur.isChatMapOpen,
                )
            }
        }
    }

    fun openConversation(branchId: String) {
        val trimmed = branchId.trim()
        if (trimmed.isEmpty()) return
        updateNotifyingRemovedOverlays { cur -> cur.withOpenedBranch(trimmed) }
    }

    fun openNewDraft() = updateNotifyingRemovedOverlays { cur -> cur.withNewDraftOpened() }

    fun adoptDraftToBranch(branchId: String) {
        val trimmed = branchId.trim()
        if (trimmed.isEmpty()) return
        _state.update { cur ->
            cur.copy(
                activeBranchId = trimmed,
                rememberedChatBranchId = trimmed,
                isComposingNewDraft = false,
                isExplicitNewDraft = false,
            )
        }
    }

    fun returnToSidebar(instantBack: Boolean = true) {
        _state.update { cur ->
            cur.copy(
                selectedTab = AppDockTab.MESSAGES,
                activeBranchId = null,
                isComposingNewDraft = false,
                isExplicitNewDraft = false,
                isChatMapOpen = false,
                skipSidebarEnterAnimation = instantBack,
            )
        }
    }

    /**
     * Reconciles navigation after [branchId] is deleted from either the chat screen or sidebar:
     * clears remembered references and active chat state without forcibly kicking the user out of
     * another active tab (such as Settings with unsaved edits).
     */
    fun onBranchDeleted(branchId: String) {
        val trimmed = branchId.trim()
        if (trimmed.isEmpty()) return
        updateNotifyingRemovedOverlays { cur -> cur.withBranchDeleted(trimmed) }
    }

    fun isMasterVisible(tab: AppDockTab, prefersOverlayMaster: Boolean): Boolean =
        _state.value.isMasterVisible(tab, prefersOverlayMaster)

    fun toggleMaster(tab: AppDockTab = _state.value.selectedTab, prefersOverlayMaster: Boolean = false) {
        if (prefersOverlayMaster) {
            val currentlyOpen = tab in _state.value.overlayMasterOpenTabs
            setMasterOverlayOpen(tab, !currentlyOpen)
        } else {
            val currentlyCollapsed = tab in _state.value.collapsedMasterTabs
            setMasterCollapsed(tab, !currentlyCollapsed)
        }
    }

    fun setMasterCollapsed(tab: AppDockTab, collapsed: Boolean) = _state.update { cur ->
        val next = if (collapsed) cur.collapsedMasterTabs + tab else cur.collapsedMasterTabs - tab
        if (next == cur.collapsedMasterTabs) cur
        else cur.copy(
            collapsedMasterTabs = next,
            consumedFocusSearchSeq = if (collapsed && tab == AppDockTab.MESSAGES) cur.focusSearchSeq else cur.consumedFocusSearchSeq,
        )
    }

    fun setMasterOverlayOpen(tab: AppDockTab, open: Boolean) = _state.update { cur ->
        val next = if (open) cur.overlayMasterOpenTabs + tab else cur.overlayMasterOpenTabs - tab
        if (next == cur.overlayMasterOpenTabs) cur
        else cur.copy(
            overlayMasterOpenTabs = next,
            consumedFocusSearchSeq = if (!open && tab == AppDockTab.MESSAGES) cur.focusSearchSeq else cur.consumedFocusSearchSeq,
        )
    }

    fun setChatMapOpen(open: Boolean) = _state.update { cur ->
        if (cur.isChatMapOpen == open) cur else cur.copy(isChatMapOpen = open)
    }

    /**
     * Registers a synchronous Escape handler at [priority] (higher runs first; ties unwind LIFO),
     * optionally scoped to [tab] (`null` applies across all tabs). Returns an unregister callback.
     */
    fun registerEscapeHandler(
        priority: Int,
        tab: AppDockTab? = null,
        handler: () -> Boolean,
    ): () -> Unit = escapeRegistry.register(priority, tab, handler)

    /**
     * Dispatches `Key.Escape` across registered handlers and built-in navigation layers in exact
     * descending visual Z-order (`ROOT_MODAL = 700` -> `MESSAGE_MENU = 650` -> `MODAL_DIALOG = 600`
     * -> `FULL_SCREEN_OVERLAY = 550` -> `SHEET = 450` -> `MAP_DETAIL = 420` -> `MAP_OVERVIEW = 400`
     * -> `OVERLAY_MASTER = 300` -> `DOCKED_INSPECTOR = 200` -> `SEARCH_OR_SELECTION = 150`).
     * Returns `false` immediately when [isImeComposing] is true so focused IME cancels composition.
     */
    fun dispatchEscape(
        metrics: AdaptiveLayoutMetrics = AdaptiveLayoutCalculator.COMPACT_DEFAULT,
        presentation: WorkspaceOverlayPresentation = resolveWorkspaceOverlayPresentation(metrics, _state.value),
        activeTab: AppDockTab = _state.value.selectedTab,
        isImeComposing: Boolean = false,
    ): Boolean {
        if (isImeComposing) return false
        val cur = _state.value
        val candidates = escapeRegistry.snapshotForTab(activeTab)
        if (escapeRegistry.invokeMatching(candidates) { it.priority > EscapePriority.FULL_SCREEN_OVERLAY }) return true
        if (escapeRegistry.invokeMatching(candidates) { it.priority == EscapePriority.FULL_SCREEN_OVERLAY }) return true
        if (cur.lightboxState != null) { dismissLightbox(); return true }
        if (cur.isPairingSheetOpen) { setPairingSheetOpen(false); return true }
        if (presentation.hasWorkspaceBlockingOverlay) return popWorkspaceOverlay(activeTab)
        if (escapeRegistry.invokeMatching(candidates) {
                it.priority in (EscapePriority.OVERLAY_MASTER + 1) until EscapePriority.FULL_SCREEN_OVERLAY
            }
        ) return true
        if (escapeRegistry.invokeMatching(candidates) { it.priority == EscapePriority.OVERLAY_MASTER }) return true
        if (metrics.isRegularShell &&
            metrics.prefersOverlayMasterWhenExpanded &&
            cur.isMasterVisible(activeTab, prefersOverlayMaster = true)
        ) {
            setMasterOverlayOpen(activeTab, false)
            return true
        }
        if (escapeRegistry.invokeMatching(candidates) {
                it.priority in (EscapePriority.DOCKED_INSPECTOR + 1) until EscapePriority.OVERLAY_MASTER
            }
        ) return true
        if (escapeRegistry.invokeMatching(candidates) { it.priority == EscapePriority.DOCKED_INSPECTOR }) return true
        if (presentation.isInspectorDocked && cur.workspaceOverlaysFor(activeTab).isNotEmpty) {
            return popWorkspaceOverlay(activeTab)
        }
        return escapeRegistry.invokeMatching(candidates) { it.priority < EscapePriority.DOCKED_INSPECTOR }
    }

    fun requestSearchFocus() = _state.update { it.copy(focusSearchSeq = it.focusSearchSeq + 1L) }

    fun consumeFocusSearch(seq: Long): Boolean {
        if (seq <= 0L) return false
        var consumed = false
        _state.update { cur ->
            if (seq <= cur.focusSearchSeq && seq > cur.consumedFocusSearchSeq) {
                consumed = true; cur.copy(consumedFocusSearchSeq = seq)
            } else cur
        }
        return consumed
    }

    fun syncLayoutMode(isRegularShell: Boolean, hasDraftContent: Boolean) =
        _state.update { cur -> cur.withLayoutMode(isRegularShell, hasDraftContent) }

    fun pushWorkspaceOverlay(entry: WorkspaceOverlayEntry, tab: AppDockTab = _state.value.selectedTab) =
        updateNotifyingRemovedOverlays { cur -> cur.withTabWorkspaceOverlays(tab, cur.workspaceOverlaysFor(tab).push(entry)) }

    fun replaceTopWorkspaceOverlay(entry: WorkspaceOverlayEntry, tab: AppDockTab = _state.value.selectedTab) =
        updateNotifyingRemovedOverlays { cur -> cur.withTabWorkspaceOverlays(tab, cur.workspaceOverlaysFor(tab).replaceTop(entry)) }

    fun popWorkspaceOverlay(tab: AppDockTab = _state.value.selectedTab): Boolean {
        var popped = false
        updateNotifyingRemovedOverlays { cur ->
            val stack = cur.workspaceOverlaysFor(tab)
            if (stack.isEmpty) cur else { popped = true; cur.withTabWorkspaceOverlays(tab, stack.pop()) }
        }
        return popped
    }

    fun clearWorkspaceOverlays(tab: AppDockTab = _state.value.selectedTab) = updateNotifyingRemovedOverlays { cur ->
        cur.withTabWorkspaceOverlays(tab, cur.workspaceOverlaysFor(tab).clear())
    }

    /**
     * Closes stale `ENVIRONMENT` file preview overlays across all tabs whose `environmentId` no
     * longer matches [activeEnvId] (or all environment previews when [activeEnvId] is null/blank).
     */
    fun pruneEnvironmentOverlays(activeEnvId: String?): Boolean {
        var pruned = false
        updateNotifyingRemovedOverlays { cur ->
            val (next, changed) = cur.withPrunedEnvironmentOverlays(activeEnvId)
            pruned = changed
            next
        }
        return pruned
    }

    fun openLightbox(launchState: LightboxLaunchState) {
        if (launchState.images.isEmpty()) return
        _state.update { it.copy(lightboxState = launchState) }
    }

    fun dismissLightbox() = _state.update { it.copy(lightboxState = null) }

    fun setPairingSheetOpen(open: Boolean) = _state.update { it.copy(isPairingSheetOpen = open) }

    fun consumeRequestedSettingsSection(): String? {
        val value = _state.value.requestedSettingsSection ?: return null
        _state.update { it.copy(requestedSettingsSection = null) }
        return value
    }

    fun consumeRequestedCloudSpacePath(): String? {
        val value = _state.value.requestedCloudSpacePath ?: return null
        _state.update { it.copy(requestedCloudSpacePath = null) }
        return value
    }

    fun handleDeepLinkUri(
        uriString: String,
        isAuthenticated: Boolean = true,
        capabilities: DeploymentCapabilities? = null,
    ): DeepLinkRouteResult {
        var result: DeepLinkRouteResult = DeepLinkRouteResult.Ignored
        updateNotifyingRemovedOverlays { cur ->
            val (next, outcome) = AppDeepLinkRouter.reduceDeepLinkUri(cur, uriString, isAuthenticated, capabilities)
            result = outcome
            next
        }
        return result
    }

    fun consumePendingDeepLink(isAuthenticated: Boolean, capabilities: DeploymentCapabilities?): DeepLinkRouteResult? {
        var result: DeepLinkRouteResult? = null
        updateNotifyingRemovedOverlays { cur ->
            val reduced = AppDeepLinkRouter.reducePendingDeepLink(cur, isAuthenticated, capabilities)
            if (reduced == null) {
                cur
            } else {
                result = reduced.second
                reduced.first
            }
        }
        return result
    }

    fun handleBackStep(): Boolean {
        val cur = _state.value
        return when {
            cur.lightboxState != null -> { dismissLightbox(); true }
            cur.isPairingSheetOpen -> { setPairingSheetOpen(false); true }
            cur.workspaceOverlays.isNotEmpty -> { popWorkspaceOverlay(); true }
            !cur.isRegularShellActive && cur.isInChatDetail -> { returnToSidebar(instantBack = true); true }
            cur.selectedTab != AppDockTab.MESSAGES -> {
                _state.update {
                    it.copy(
                        selectedTab = AppDockTab.MESSAGES,
                        skipSidebarEnterAnimation = false,
                        isChatMapOpen = false,
                    )
                }
                true
            }
            else -> false
        }
    }

    fun reconcileRestoredScope(activeScope: ServerIdentityScope): Boolean {
        var matched = true
        updateNotifyingRemovedOverlays { cur ->
            if (!cur.hasPendingRestoredSnapshot) return@updateNotifyingRemovedOverlays cur
            if (cur.restoredScope != null && cur.restoredScope == activeScope) {
                cur.copy(hasPendingRestoredSnapshot = false)
            } else {
                matched = false
                AppNavigationSnapshot(selectedTab = AppDockTab.MESSAGES, pendingDeepLink = cur.pendingDeepLink)
                    .withLayoutMode(isRegularShell = cur.isRegularShellActive, hasDraftContent = false)
            }
        }
        return matched
    }

    fun resetForScopeChange() = updateNotifyingRemovedOverlays { cur ->
        AppNavigationSnapshot(selectedTab = AppDockTab.MESSAGES)
            .withLayoutMode(isRegularShell = cur.isRegularShellActive, hasDraftContent = false)
    }

    fun saveSnapshotToMap(scope: ServerIdentityScope? = null): Map<String, String> =
        AppNavigationPersistence.saveSnapshotToMap(_state.value, scope)

    fun restoreSnapshotFromMap(values: Map<String, String>) =
        _state.update { cur -> AppNavigationPersistence.restoreSnapshotFromMap(values, cur) }

    companion object {
        const val KEY_SELECTED_TAB: String = AppNavigationPersistence.KEY_SELECTED_TAB
        const val KEY_ACTIVE_BRANCH_ID: String = AppNavigationPersistence.KEY_ACTIVE_BRANCH_ID
        const val KEY_IS_COMPOSING_NEW_DRAFT: String = AppNavigationPersistence.KEY_IS_COMPOSING_NEW_DRAFT
        const val KEY_IS_EXPLICIT_NEW_DRAFT: String = AppNavigationPersistence.KEY_IS_EXPLICIT_NEW_DRAFT
        const val KEY_REMEMBERED_CHAT_BRANCH_ID: String = AppNavigationPersistence.KEY_REMEMBERED_CHAT_BRANCH_ID
        const val KEY_COLLAPSED_MASTER_TABS: String = AppNavigationPersistence.KEY_COLLAPSED_MASTER_TABS
        const val KEY_SCOPE_SERVER_ID: String = AppNavigationPersistence.KEY_SCOPE_SERVER_ID
        const val KEY_SCOPE_USER_SUB: String = AppNavigationPersistence.KEY_SCOPE_USER_SUB
        val PERSISTED_KEYS: Set<String> = AppNavigationPersistence.PERSISTED_KEYS
    }
}
