package com.mochy.android.app

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.captionBar
import androidx.compose.foundation.layout.displayCutout
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.SaveableStateHolder
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochySheetScaffold
import com.mochy.android.designsystem.tokens.EscapePriority
import com.mochy.android.designsystem.tokens.LocalMochyEscapeRegistrar
import com.mochy.android.designsystem.tokens.MochyEscapeRegistrar
import com.mochy.android.domain.auth.DeploymentCapabilities
import com.mochy.android.domain.auth.ServerProfile
import com.mochy.android.domain.chat.SubagentOrigin
import com.mochy.android.domain.layout.AdaptiveLayoutMetrics
import com.mochy.android.features.chat.ChatScreen
import com.mochy.android.features.chat.ChatScreenHostActions
import com.mochy.android.features.onboarding.OnboardingScreen
import com.mochy.android.features.settings.SettingsSection
import com.mochy.android.features.sidebar.ServerSwitcherSheet
import com.mochy.android.features.sidebar.SidebarScreen
import com.mochy.android.shared.navigation.AppDockTab
import com.mochy.android.shared.navigation.LocalMochyRegularNavState
import com.mochy.android.shared.navigation.LocalMochyRegularTrailingInspector
import com.mochy.android.shared.navigation.MochyRegularNavState
import com.mochy.android.shared.navigation.MochyRegularSplitLayout
import com.mochy.android.shared.navigation.MochyTrailingInspectorSlot

/**
 * Multi-column regular shell rendered on tablets, unfolded foldables, and freeform desktop windows.
 * Consumes horizontal display cutouts, top status/caption bars, and bottom/horizontal navigation
 * or taskbar insets at the shell root, and provides [LocalMochyRegularTrailingInspector] so all
 * destinations render docked inspectors inside [MochyRegularSplitLayout]'s single hinge-cleared
 * `plateGlass`.
 */
@Composable
internal fun RegularWorkspaceShell(
    container: AppContainer,
    metrics: AdaptiveLayoutMetrics,
    navState: AppNavigationSnapshot,
    overlayPresentation: WorkspaceOverlayPresentation,
    tabs: List<AppDockTab>,
    capabilities: DeploymentCapabilities?,
    hasUnreadMessages: Boolean,
    sidebarListState: LazyListState,
    tabStateHolder: SaveableStateHolder,
    chatSlotTracker: ChatStackSlotTracker,
    chatHostActions: ChatScreenHostActions,
    activeParentOrigin: SubagentOrigin?,
    sendSettledSeq: Long,
    sendInFlight: Boolean,
    initialSettingsSection: SettingsSection?,
    onOpenServerSwitcher: () -> Unit,
    isServerSwitcherOpen: Boolean,
    onOpenAddServerSheet: () -> Unit,
    onReselectMessagesTab: () -> Unit,
    onRequestProtectedNavigation: (() -> Unit) -> Unit,
    onSettingsEditorActiveChange: (Boolean) -> Unit,
    onOpenExternalUrl: (String) -> Unit,
    onLaunchAuthorizeUrl: (String) -> Unit,
    modifier: Modifier = Modifier,
) {
    val safeChromeInsets = WindowInsets.displayCutout
        .only(WindowInsetsSides.Horizontal)
        .union(WindowInsets.statusBars.only(WindowInsetsSides.Top))
        .union(WindowInsets.captionBar.only(WindowInsetsSides.Top))
        .union(WindowInsets.navigationBars.only(WindowInsetsSides.Bottom + WindowInsetsSides.Horizontal))
    val prefersOverlayMaster = metrics.prefersOverlayMasterWhenExpanded
    val isCurrentMasterVisible = navState.isMasterVisible(navState.selectedTab, prefersOverlayMaster)
    val currentOnRequestProtectedNavigation by rememberUpdatedState(onRequestProtectedNavigation)
    val currentOnReselectMessagesTab by rememberUpdatedState(onReselectMessagesTab)

    val regularNavState = remember(
        tabs,
        navState.selectedTab,
        hasUnreadMessages,
        isCurrentMasterVisible,
        prefersOverlayMaster,
        capabilities,
        container,
    ) {
        MochyRegularNavState(
            tabs = tabs,
            selectedTab = navState.selectedTab,
            hasUnreadMessages = hasUnreadMessages,
            isMasterVisible = isCurrentMasterVisible,
            onSelectTab = { tab ->
                currentOnRequestProtectedNavigation {
                    container.navigationState.selectTab(tab, capabilities)
                }
            },
            onReselectCurrentTab = { tab ->
                if (tab == AppDockTab.MESSAGES) currentOnReselectMessagesTab()
            },
            onToggleMaster = {
                container.navigationState.toggleMaster(
                    tab = navState.selectedTab,
                    prefersOverlayMaster = prefersOverlayMaster,
                )
            },
        )
    }

    val dockedOverlay = overlayPresentation.dockedOverlay
    val dockedWidthDp = overlayPresentation.dockedInspectorWidthDp
    val trailingInspectorSlot = remember(dockedOverlay, dockedWidthDp, container) {
        if (dockedOverlay != null && dockedWidthDp > 0f) {
            MochyTrailingInspectorSlot(widthDp = dockedWidthDp) {
                WorkspaceOverlayHost(
                    entry = dockedOverlay,
                    container = container,
                    onClose = { container.navigationState.popWorkspaceOverlay() },
                    isDocked = true,
                    modifier = Modifier.fillMaxSize(),
                )
            }
        } else {
            null
        }
    }

    Box(
        modifier = modifier
            .fillMaxSize()
            .windowInsetsPadding(safeChromeInsets)
            .padding(metrics.shellEdgeDp.dp)
            .testTag("regular_workspace_shell"),
    ) {
        CompositionLocalProvider(
            LocalMochyRegularNavState provides regularNavState,
            LocalMochyRegularTrailingInspector provides trailingInspectorSlot,
        ) {
            tabStateHolder.SaveableStateProvider(key = navState.selectedTab.name) {
                when (navState.selectedTab) {
                    AppDockTab.MESSAGES -> RegularMessagesDestination(
                        container = container,
                        metrics = metrics,
                        navState = navState,
                        sidebarListState = sidebarListState,
                        chatSlotTracker = chatSlotTracker,
                        chatHostActions = chatHostActions,
                        activeParentOrigin = activeParentOrigin,
                        sendSettledSeq = sendSettledSeq,
                        sendInFlight = sendInFlight,
                        onOpenServerSwitcher = onOpenServerSwitcher,
                        isServerSwitcherOpen = isServerSwitcherOpen,
                        onOpenAddServerSheet = onOpenAddServerSheet,
                    )

                    else -> RootSecondaryDestination(
                        tab = navState.selectedTab,
                        navState = navState,
                        container = container,
                        capabilities = capabilities,
                        initialSettingsSection = initialSettingsSection,
                        onSettingsEditorActiveChange = onSettingsEditorActiveChange,
                        onOpenExternalUrl = onOpenExternalUrl,
                        onLaunchAuthorizeUrl = onLaunchAuthorizeUrl,
                    )
                }
            }
        }
    }
}

@Composable
private fun RegularMessagesDestination(
    container: AppContainer,
    metrics: AdaptiveLayoutMetrics,
    navState: AppNavigationSnapshot,
    sidebarListState: LazyListState,
    chatSlotTracker: ChatStackSlotTracker,
    chatHostActions: ChatScreenHostActions,
    activeParentOrigin: SubagentOrigin?,
    sendSettledSeq: Long,
    sendInFlight: Boolean,
    onOpenServerSwitcher: () -> Unit,
    isServerSwitcherOpen: Boolean,
    onOpenAddServerSheet: () -> Unit,
) {
    val useOverlayMaster = metrics.prefersOverlayMasterWhenExpanded
    val isMasterVisible = navState.isMasterVisible(AppDockTab.MESSAGES, useOverlayMaster)
    val chatSlotKey = remember(navState.activeBranchId) {
        chatSlotTracker.resolveEntries(isInChatDetail = true, activeBranchId = navState.activeBranchId).last()
    }
    val messagesEscapeRegistrar = remember(container) {
        MochyEscapeRegistrar { priority, handler ->
            val targetTab = if (priority >= EscapePriority.ROOT_MODAL) null else AppDockTab.MESSAGES
            container.navigationState.registerEscapeHandler(priority = priority, tab = targetTab, handler = handler)
        }
    }

    CompositionLocalProvider(LocalMochyEscapeRegistrar provides messagesEscapeRegistrar) {
        MochyRegularSplitLayout(
            metrics = metrics,
            isMasterVisible = isMasterVisible,
            onDismissOverlayMaster = {
                container.navigationState.setMasterOverlayOpen(AppDockTab.MESSAGES, false)
            },
            useOverlayMaster = useOverlayMaster,
            masterPane = { sidebarModifier ->
                SidebarScreen(
                    conversationListStore = container.conversationListStore,
                    sessionStore = container.appSessionStore,
                    preferencesStore = container.preferencesStore,
                    activeBranchId = navState.activeBranchId,
                    onSelectConversation = { branchId ->
                        container.openConversation(branchId)
                        if (useOverlayMaster) container.navigationState.setMasterOverlayOpen(AppDockTab.MESSAGES, false)
                    },
                    onNewConversation = {
                        container.openNewDraft()
                        if (useOverlayMaster) container.navigationState.setMasterOverlayOpen(AppDockTab.MESSAGES, false)
                    },
                    draftStore = container.draftStore,
                    onSelectDraft = {
                        container.openNewDraft()
                        if (useOverlayMaster) container.navigationState.setMasterOverlayOpen(AppDockTab.MESSAGES, false)
                    },
                    onSwitchServer = { serverId -> container.appSessionStore.switchServer(serverId) },
                    onAddServer = onOpenAddServerSheet,
                    onOpenServerSwitcher = onOpenServerSwitcher,
                    isExternalServerSheetOpen = isServerSwitcherOpen,
                    skipEnterAnimation = true,
                    listState = sidebarListState,
                    focusSearchSeq = navState.pendingFocusSearchSeq,
                    onConsumeFocusSearch = { seq -> container.navigationState.consumeFocusSearch(seq) },
                    isRegularShell = true,
                    modifier = sidebarModifier,
                )
            },
        ) {
            key(chatSlotKey) {
                ChatScreen(
                    chatSessionStore = container.chatSessionStore,
                    draftStore = container.draftStore,
                    conversationMapStore = container.conversationMapStore,
                    sessionPanelStore = container.sessionPanelStore,
                    agentCatalogStore = container.agentCatalogStore,
                    environmentsStore = container.environmentsStore,
                    preferencesStore = container.preferencesStore,
                    capabilitiesStore = container.capabilitiesStore,
                    hostActions = chatHostActions,
                    parentOrigin = activeParentOrigin,
                    sendResultSeq = sendSettledSeq,
                    sendInFlight = sendInFlight,
                    isSidebarCollapsed = !isMasterVisible,
                    onToggleSidebar = {
                        container.navigationState.toggleMaster(
                            tab = AppDockTab.MESSAGES,
                            prefersOverlayMaster = useOverlayMaster,
                        )
                    },
                    onChatMapOpenChange = { open -> container.navigationState.setChatMapOpen(open) },
                    modifier = Modifier.fillMaxSize(),
                )
            }
        }
    }
}

@Composable
internal fun RootServerModalSheets(
    container: AppContainer,
    savedServers: List<ServerProfile>,
    activeServerId: String?,
    showServerSwitcherSheet: Boolean,
    showAddServerSheet: Boolean,
    onDismissServerSwitcher: () -> Unit,
    onOpenAddServer: () -> Unit,
    onDismissAddServer: () -> Unit,
    onLaunchAuthorizeUrl: (String) -> Unit,
) {
    ServerSwitcherSheet(
        visible = showServerSwitcherSheet,
        servers = savedServers,
        activeServerId = activeServerId,
        onSelectServer = { profile -> container.appSessionStore.switchServer(profile.id) },
        onAddServer = onOpenAddServer,
        onDismissRequest = onDismissServerSwitcher,
        escapePriority = EscapePriority.ROOT_MODAL,
    )
    MochySheetScaffold(
        visible = showAddServerSheet,
        onDismissRequest = onDismissAddServer,
        sheetTitle = "添加服务器",
        escapePriority = EscapePriority.ROOT_MODAL,
    ) {
        OnboardingScreen(
            sessionStore = container.appSessionStore,
            defaultServerUrl = container.defaultServerUrl,
            onLaunchAuthorizeUrl = { url -> onDismissAddServer(); onLaunchAuthorizeUrl(url) },
            onServerActivated = { onDismissAddServer() },
            isSheetMode = true,
            onDismissSheet = onDismissAddServer,
        )
    }
}
