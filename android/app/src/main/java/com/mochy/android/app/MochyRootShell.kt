package com.mochy.android.app

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.captionBar
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveableStateHolder
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.mochy.android.designsystem.components.MochyConfirmDialog
import com.mochy.android.designsystem.materials.MochyBackdropHost
import com.mochy.android.designsystem.materials.MochyBackdropScope
import com.mochy.android.designsystem.materials.MochyGlassBlurTier
import com.mochy.android.designsystem.materials.MochyWindowCanvas
import com.mochy.android.designsystem.materials.mochyBackdropBlurEffect
import com.mochy.android.designsystem.tokens.AccentSelection
import com.mochy.android.designsystem.tokens.EscapePriority
import com.mochy.android.designsystem.tokens.LocalMochyEscapeRegistrar
import com.mochy.android.designsystem.tokens.LocalMochyImeComposingReporter
import com.mochy.android.designsystem.tokens.LocalMochyIsImeComposing
import com.mochy.android.designsystem.tokens.MochyEscapeRegistrar
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.features.onboarding.OnboardingScreen
import com.mochy.android.shared.feedback.LocalAmbientSoundEngine
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.navigation.AppDockTab
import com.mochy.android.shared.navigation.FloatingGlassDock
import com.mochy.android.shared.navigation.MochyPredictiveBackHandler
import com.mochy.android.shared.navigation.ObserveMochyAdaptiveLayout
import com.mochy.android.shared.navigation.visibleTabs
import com.mochy.android.stores.AuthStatus
import kotlinx.coroutines.launch

/**
 * Root L4 Compose shell hosting [MochyTheme], sibling [MochyBackdropScope] / [MochyBackdropHost]
 * wrapping [MochyWindowCanvas] and active tab destinations so [FloatingGlassDock] and root overlays
 * blur live scrolling content. Nested screens like `ChatScreen` create their own [MochyBackdropScope].
 */
@Composable
fun MochyRootShell(
    container: AppContainer,
    modifier: Modifier = Modifier,
    onDarkThemeResolved: (Boolean) -> Unit = {},
) {
    val prefsState by container.preferencesStore.state.collectAsStateWithLifecycle()
    val display = prefsState.display

    val accentSelection = remember(display.accentPresetId, display.customAccentHex) {
        if (!display.customAccentHex.isNullOrBlank()) {
            AccentSelection.parseStored(display.customAccentHex)
        } else {
            AccentSelection.parseStored(display.accentPresetId)
        }
    }

    MochyTheme(
        themeMode = display.themeMode,
        accentSelection = accentSelection,
        lightStyle = display.lightStyle,
        showShadow = display.showShadow,
    ) {
        val isDark = MochyTheme.tokens.isDark
        LaunchedEffect(isDark) {
            onDarkThemeResolved(isDark)
        }

        CompositionLocalProvider(
            LocalTactileEngine provides container.tactileEngine,
            LocalAmbientSoundEngine provides container.ambientSoundEngine,
        ) {
            Box(
                modifier = modifier
                    .fillMaxSize()
                    .testTag("mochy_root_shell"),
            ) {
                MochyRootContent(container = container)
            }
        }
    }
}

@Composable
private fun MochyRootContent(container: AppContainer) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val sessionState by container.appSessionStore.state.collectAsStateWithLifecycle()
    val capState by container.capabilitiesStore.state.collectAsStateWithLifecycle()
    val listState by container.conversationListStore.state.collectAsStateWithLifecycle()
    val navState by container.navigationState.state.collectAsStateWithLifecycle()
    val settingsState by container.settingsStore.state.collectAsStateWithLifecycle()
    val pendingShare by container.pendingInboundShare.collectAsStateWithLifecycle()
    val pendingProtectedNavAction by container.pendingProtectedNavAction.collectAsStateWithLifecycle()
    val sendSettledSeq by container.chatSessionStore.sendSettledSeq.collectAsStateWithLifecycle()
    val sendInFlight by container.chatSessionStore.sendInFlight.collectAsStateWithLifecycle()

    val isAuthenticated = sessionState.authStatus == AuthStatus.Authenticated &&
        sessionState.activeScope != null

    ObserveMochyAdaptiveLayout(modifier = Modifier.fillMaxSize()) { metrics ->
        SideEffect { container.updateAdaptiveMetrics(metrics) }

        if (!isAuthenticated) {
            MochyWindowCanvas(
                modifier = Modifier
                    .fillMaxSize()
                    .windowInsetsPadding(WindowInsets.captionBar.only(WindowInsetsSides.Top)),
            ) {
                OnboardingScreen(
                    sessionStore = container.appSessionStore,
                    defaultServerUrl = container.defaultServerUrl,
                    onLaunchAuthorizeUrl = { url -> container.launchAuthorizeUrl(context, url) },
                )
            }
            return@ObserveMochyAdaptiveLayout
        }

        key(sessionState.activeScope) {
            LaunchedEffect(metrics.isRegularShell) {
                container.syncLayoutMode(isRegularShell = metrics.isRegularShell)
            }

            val sidebarListState = rememberLazyListState()
            val tabStateHolder = rememberSaveableStateHolder()
            val chatSlotTracker = remember { ChatStackSlotTracker() }
            val imeComposingTracker = remember { MochyImeComposingTracker() }
            val rootEscapeRegistrar = remember(container) {
                MochyEscapeRegistrar { priority, handler ->
                    container.navigationState.registerEscapeHandler(priority = priority, tab = null, handler = handler)
                }
            }
            var showAddServerSheet by remember { mutableStateOf(false) }
            var showServerSwitcherSheet by remember { mutableStateOf(false) }
            var isSettingsEditorOpen by remember { mutableStateOf(false) }

            DisposableEffect(imeComposingTracker) {
                onDispose { imeComposingTracker.clear() }
            }

            val tabs = remember(capState.capabilities) { visibleTabs(capState.capabilities) }
            val recentBranches = remember(listState.conversations) {
                ShortcutPublisher.selectShortcutCandidates(listState.conversations)
            }
            val activeBranchSummary = remember(listState.conversations, navState.activeBranchId) {
                navState.activeBranchId?.let { id ->
                    listState.conversations.asSequence().flatMap { it.branches.asSequence() }.firstOrNull { it.id == id }
                }
            }
            val initialSettingsSection = remember(navState.requestedSettingsSection) {
                resolveSettingsSectionSlug(navState.requestedSettingsSection)
            }
            val overlayPresentation = remember(metrics, navState) {
                resolveWorkspaceOverlayPresentation(metrics = metrics, navState = navState)
            }
            val hasOverlayMasterOpen = metrics.isRegularShell &&
                metrics.prefersOverlayMasterWhenExpanded &&
                navState.isMasterVisible(navState.selectedTab, prefersOverlayMaster = true)

            LaunchedEffect(navState.selectedTab) {
                if (navState.selectedTab != AppDockTab.SETTINGS) isSettingsEditorOpen = false
            }

            val isSettingsDirty = navState.selectedTab == AppDockTab.SETTINGS && settingsState.isDirty
            val hideCompactDockForSettings = navState.selectedTab == AppDockTab.SETTINGS &&
                (isSettingsEditorOpen || settingsState.isDirty)
            val requestProtectedNavigation: (() -> Unit) -> Unit = { action ->
                container.requestProtectedNavigation(action)
            }
            val hasBlockingModal = showAddServerSheet || showServerSwitcherSheet || pendingShare != null || pendingProtectedNavAction != null
            val canHandleTabOrModalBack = hasBlockingModal ||
                overlayPresentation.hasBlockingFullScreenOverlay ||
                navState.workspaceOverlays.isNotEmpty ||
                hasOverlayMasterOpen ||
                (!navState.isInChatDetail && navState.selectedTab != AppDockTab.MESSAGES && !isSettingsDirty)

            MochyPredictiveBackHandler(
                enabled = canHandleTabOrModalBack,
                onBackCompleted = {
                    when {
                        pendingProtectedNavAction != null -> container.dismissPendingProtectedNavigation()
                        pendingShare != null -> container.dismissPendingInboundShare()
                        showAddServerSheet -> showAddServerSheet = false
                        showServerSwitcherSheet -> showServerSwitcherSheet = false
                        hasOverlayMasterOpen &&
                            !overlayPresentation.hasBlockingFullScreenOverlay &&
                            navState.workspaceOverlays.isEmpty ->
                            container.navigationState.setMasterOverlayOpen(navState.selectedTab, false)
                        else -> container.navigationState.handleBackStep()
                    }
                },
            )

            val chatHostActions = remember(container, context) {
                buildChatHostActions(container = container, context = context)
            }
            val hasBackdropModal = hasBlockingModal ||
                navState.isPairingSheetOpen ||
                navState.lightboxState != null

            CompositionLocalProvider(
                LocalMochyEscapeRegistrar provides rootEscapeRegistrar,
                LocalMochyImeComposingReporter provides imeComposingTracker,
                LocalMochyIsImeComposing provides imeComposingTracker.isAnyComposing,
            ) {
                MochyBackdropScope(
                    modifier = Modifier
                        .fillMaxSize()
                        .onPreviewKeyEvent { event ->
                            handleRootKeyEvent(
                                event = event,
                                container = container,
                                metrics = metrics,
                                navState = navState,
                                presentation = overlayPresentation,
                                tabs = tabs,
                                capabilities = capState.capabilities,
                                hasBlockingModal = shouldBlockRootShortcuts(hasBlockingModal, overlayPresentation),
                                isAnyImeComposing = imeComposingTracker.isAnyComposing,
                                onRequestProtectedNavigation = requestProtectedNavigation,
                            )
                        },
                ) {
                    Box(
                        modifier = Modifier
                            .fillMaxSize()
                            .mochyBackdropBlurEffect(MochyGlassBlurTier.Scrim, enabled = hasBackdropModal),
                    ) {
                        MochyBackdropHost(modifier = Modifier.fillMaxSize()) {
                            MochyWindowCanvas(modifier = Modifier.fillMaxSize()) {
                                if (metrics.isRegularShell) {
                                    RegularWorkspaceShell(
                                        container = container,
                                        metrics = metrics,
                                        navState = navState,
                                        overlayPresentation = overlayPresentation,
                                        tabs = tabs,
                                        capabilities = capState.capabilities,
                                        hasUnreadMessages = listState.unreadCount > 0,
                                        sidebarListState = sidebarListState,
                                        tabStateHolder = tabStateHolder,
                                        chatSlotTracker = chatSlotTracker,
                                        chatHostActions = chatHostActions,
                                        activeParentOrigin = activeBranchSummary?.origin,
                                        sendSettledSeq = sendSettledSeq,
                                        sendInFlight = sendInFlight,
                                        initialSettingsSection = initialSettingsSection,
                                        onOpenServerSwitcher = { showServerSwitcherSheet = true },
                                        isServerSwitcherOpen = showServerSwitcherSheet,
                                        onOpenAddServerSheet = { showAddServerSheet = true },
                                        onReselectMessagesTab = {
                                            val prefersOverlay = metrics.prefersOverlayMasterWhenExpanded
                                            if (!navState.isMasterVisible(AppDockTab.MESSAGES, prefersOverlay)) {
                                                if (prefersOverlay) {
                                                    container.navigationState.setMasterOverlayOpen(AppDockTab.MESSAGES, true)
                                                } else {
                                                    container.navigationState.setMasterCollapsed(AppDockTab.MESSAGES, false)
                                                }
                                            } else {
                                                scope.launch { sidebarListState.animateScrollToItem(0) }
                                            }
                                        },
                                        onRequestProtectedNavigation = requestProtectedNavigation,
                                        onSettingsEditorActiveChange = { isSettingsEditorOpen = it },
                                        onOpenExternalUrl = { url -> container.launchExternalUrl(context, url) },
                                        onLaunchAuthorizeUrl = { url -> container.launchAuthorizeUrl(context, url) },
                                    )
                                } else {
                                    CompactRootDestination(
                                        container = container,
                                        navState = navState,
                                        capabilities = capState.capabilities,
                                        hasBlockingModal = hasBlockingModal,
                                        hasBlockingOverlay = overlayPresentation.hasBlockingFullScreenOverlay,
                                        sidebarListState = sidebarListState,
                                        tabStateHolder = tabStateHolder,
                                        chatSlotTracker = chatSlotTracker,
                                        chatHostActions = chatHostActions,
                                        activeParentOrigin = activeBranchSummary?.origin,
                                        sendSettledSeq = sendSettledSeq,
                                        sendInFlight = sendInFlight,
                                        initialSettingsSection = initialSettingsSection,
                                        onOpenServerSwitcher = { showServerSwitcherSheet = true },
                                        isServerSwitcherOpen = showServerSwitcherSheet,
                                        onOpenAddServerSheet = { showAddServerSheet = true },
                                        onSettingsEditorActiveChange = { isSettingsEditorOpen = it },
                                        onOpenExternalUrl = { url -> container.launchExternalUrl(context, url) },
                                        onLaunchAuthorizeUrl = { url -> container.launchAuthorizeUrl(context, url) },
                                    )
                                }
                            }
                        }
                    }

                    if (!metrics.isRegularShell &&
                        !navState.isInChatDetail &&
                        !overlayPresentation.hasBlockingFullScreenOverlay &&
                        !hideCompactDockForSettings &&
                        !hasBlockingModal
                    ) {
                        FloatingGlassDock(
                            tabs = tabs,
                            selectedTab = navState.selectedTab,
                            hasUnreadMessages = listState.unreadCount > 0,
                            onSelectTab = { tab ->
                                requestProtectedNavigation {
                                    container.navigationState.selectTab(tab, capState.capabilities)
                                }
                            },
                            onReselectCurrentTab = { tab ->
                                if (tab == AppDockTab.MESSAGES) {
                                    scope.launch { sidebarListState.animateScrollToItem(0) }
                                }
                            },
                            modifier = Modifier.align(Alignment.BottomCenter),
                        )
                    }

                    MochyRootOverlays(
                        container = container,
                        navState = navState,
                        presentation = overlayPresentation,
                    )

                    InboundShareSheet(
                        payload = pendingShare,
                        recentBranches = recentBranches,
                        onSelectNewConversation = {
                            pendingShare?.let { container.deliverInboundShareToTarget(context, it, targetBranchId = null) }
                        },
                        onSelectBranch = { branchId ->
                            pendingShare?.let { container.deliverInboundShareToTarget(context, it, targetBranchId = branchId) }
                        },
                        onDismiss = { container.dismissPendingInboundShare() },
                    )

                    RootServerModalSheets(
                        container = container,
                        savedServers = sessionState.savedServers,
                        activeServerId = sessionState.activeServer?.id,
                        showServerSwitcherSheet = showServerSwitcherSheet,
                        showAddServerSheet = showAddServerSheet,
                        onDismissServerSwitcher = { showServerSwitcherSheet = false },
                        onOpenAddServer = { showAddServerSheet = true },
                        onDismissAddServer = { showAddServerSheet = false },
                        onLaunchAuthorizeUrl = { url -> container.launchAuthorizeUrl(context, url) },
                    )

                    MochyConfirmDialog(
                        visible = pendingProtectedNavAction != null,
                        title = "放弃未保存的修改？",
                        body = "当前设置页面有尚未保存的更改，离开后这些修改将不会生效。",
                        confirmLabel = "放弃修改",
                        cancelLabel = "继续编辑",
                        isDanger = true,
                        escapePriority = EscapePriority.ROOT_MODAL,
                        onConfirm = {
                            isSettingsEditorOpen = false
                            container.confirmPendingProtectedNavigation()
                        },
                        onDismissRequest = { container.dismissPendingProtectedNavigation() },
                    )
                }
            }
        }
    }
}

internal fun shouldBlockRootShortcuts(
    hasBlockingModal: Boolean,
    presentation: WorkspaceOverlayPresentation,
): Boolean = hasBlockingModal || presentation.hasBlockingFullScreenOverlay
