package com.mochy.android.app

import android.content.Context
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.captionBar
import androidx.compose.foundation.layout.displayCutout
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.SaveableStateHolder
import androidx.compose.ui.Modifier
import com.mochy.android.designsystem.tokens.EscapePriority
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.designsystem.tokens.LocalMochyEscapeRegistrar
import com.mochy.android.designsystem.tokens.MochyEscapeRegistrar
import com.mochy.android.domain.auth.DeploymentCapabilities
import com.mochy.android.domain.chat.SubagentOrigin
import com.mochy.android.domain.workspace.MediaPathRules
import com.mochy.android.features.chat.ChatScreen
import com.mochy.android.features.chat.ChatScreenHostActions
import com.mochy.android.features.cloudspace.CloudSpaceScreen
import com.mochy.android.features.environments.EnvironmentsScreen
import com.mochy.android.features.settings.SettingsScreen
import com.mochy.android.features.settings.SettingsSection
import com.mochy.android.features.sidebar.SidebarScreen
import com.mochy.android.shared.navigation.AppDockTab
import com.mochy.android.shared.navigation.MochyStackHost
import com.mochy.android.shared.workspace.FilePreviewSource
import com.mochy.android.shared.workspace.WorkspaceOverlayEntry
import java.util.UUID

internal fun resolveSettingsSectionSlug(slug: String?): SettingsSection? = when (slug?.trim()?.lowercase()) {
    "account" -> SettingsSection.ACCOUNT
    "appearance", "display" -> SettingsSection.APPEARANCE
    "general", "features" -> SettingsSection.GENERAL
    "models" -> SettingsSection.MODELS
    "channels", "bindings" -> SettingsSection.CHANNELS
    "agent", "agents" -> SettingsSection.AGENT
    "web-search", "web_search", "search" -> SettingsSection.WEB_SEARCH
    "devices" -> SettingsSection.DEVICES
    "usage" -> SettingsSection.USAGE
    else -> null
}

internal fun buildChatHostActions(
    container: AppContainer,
    context: Context,
): ChatScreenHostActions = ChatScreenHostActions(
    onBack = { container.navigationState.returnToSidebar(instantBack = true) },
    onNewChat = { container.openNewDraft() },
    onSendDraft = { workMode, lockEnv -> container.sendDraft(workMode, lockEnv) },
    onEnqueueDraft = { workMode, lockEnv -> container.enqueueDraft(workMode, lockEnv) },
    onRegenerateMessage = { message, workMode -> container.regenerateMessage(message, workMode) },
    onContinueBranchRun = { workMode, switchChannel, channelId ->
        container.continueBranchRun(workMode, switchChannel, channelId)
    },
    onSubmitPendingFork = { workMode -> container.submitPendingFork(workMode) },
    onSubmitSaveAgent = { spec, id, version -> container.submitSaveAgent(spec, id, version) },
    onRecallQueuedTurn = { turn -> container.recallQueuedTurn(turn) },
    onSelectBranch = { branchId -> container.openConversation(branchId) },
    onDeleteBranch = { branchId -> container.deleteBranchAndReturn(branchId) },
    onOpenToolSource = { toolUse, toolOutput ->
        container.navigationState.pushWorkspaceOverlay(
            WorkspaceOverlayEntry.ToolSource(
                entryId = "tool_${toolUse.toolCallId}_${UUID.randomUUID()}",
                toolCallId = toolUse.toolCallId,
                toolName = toolUse.toolName,
                status = toolUse.status,
                argumentsJson = toolUse.argumentsJson,
                outputText = toolOutput?.content.orEmpty(),
                isError = toolOutput?.isError == true || !toolUse.errorMessage.isNullOrBlank(),
            ),
        )
    },
    onOpenFilePreview = { path, fileName, remoteEntry ->
        val resolvedName = fileName?.takeIf { it.isNotBlank() }
            ?: remoteEntry?.name?.takeIf { it.isNotBlank() }
            ?: path.substringAfterLast('/').ifBlank { path }
        val branchEnv = container.sessionPanelStore.state.value.branchEnvironment
        val activeEnvId = (branchEnv?.focusMachineId ?: branchEnv?.focusWorldId)?.takeIf { it.isNotBlank() }
            ?: container.draftStore.state.value.selectedEnvironmentId?.takeIf { it.isNotBlank() }
            ?: container.environmentsStore.state.value.selectedEnvironmentId?.takeIf { it.isNotBlank() }
        val isDirectAttachment = MediaPathRules.isDirectHttpUrl(path) || MediaPathRules.isApiPath(path)
        val isAttachmentSource = isDirectAttachment || (remoteEntry == null && MediaPathRules.isStorageKey(path))
        val source = if (!isAttachmentSource && (remoteEntry != null || activeEnvId != null)) {
            FilePreviewSource.ENVIRONMENT
        } else {
            FilePreviewSource.ATTACHMENT
        }
        container.navigationState.pushWorkspaceOverlay(
            WorkspaceOverlayEntry.FilePreview(
                entryId = "file_${UUID.randomUUID()}",
                fileName = resolvedName,
                path = path,
                source = source,
                sizeBytes = remoteEntry?.sizeBytes ?: 0L,
                branchId = container.chatSessionStore.state.value.branchId,
                environmentId = if (source == FilePreviewSource.ENVIRONMENT) activeEnvId else null,
            ),
        )
    },
    onOpenLightbox = { images, index ->
        container.navigationState.openLightbox(LightboxLaunchState(images = images, initialIndex = index))
    },
    onLoadImageBytes = { ref -> container.loadMediaBytes(ref) },
    onAddLocalAttachment = { att -> container.addLocalAttachment(context, att) },
    onRetryAttachmentUpload = { id -> container.retryAttachmentUpload(context, id) },
    onOpenPairingSheet = { container.navigationState.setPairingSheetOpen(true) },
    onPickCloudSpaceFile = {
        container.navigationState.selectTab(
            AppDockTab.CLOUD_SPACE,
            container.capabilitiesStore.state.value.capabilities,
        )
    },
    onOpenExternalUrl = { url -> container.launchExternalUrl(context, url) },
    onRenderShareExport = { branchKey, renderKey, request ->
        container.renderShareExport(branchKey, renderKey, request)
    },
    onSaveShareExportToGallery = { branchKey, renderKey, bytes, fileName ->
        container.saveShareExportToGallery(branchKey, renderKey, bytes, fileName)
    },
    onCopyShareExportImage = { branchKey, capturedRenderKey, bytes, fileName ->
        container.copyShareExportImage(branchKey, capturedRenderKey, bytes, fileName)
    },
    onSystemShareExportImage = { branchKey, capturedRenderKey, bytes, fileName ->
        container.systemShareExportImage(context, branchKey, capturedRenderKey, bytes, fileName)
    },
)

@Composable
internal fun CompactRootDestination(
    container: AppContainer,
    navState: AppNavigationSnapshot,
    capabilities: DeploymentCapabilities?,
    hasBlockingModal: Boolean,
    hasBlockingOverlay: Boolean,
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
    onSettingsEditorActiveChange: (Boolean) -> Unit,
    onOpenExternalUrl: (String) -> Unit,
    onLaunchAuthorizeUrl: (String) -> Unit,
) {
    val compactSafeInsets = WindowInsets.captionBar
        .only(WindowInsetsSides.Top)
        .union(WindowInsets.displayCutout.only(WindowInsetsSides.Horizontal))
    val messagesEscapeRegistrar = remember(container) {
        MochyEscapeRegistrar { priority, handler ->
            val targetTab = if (priority >= EscapePriority.ROOT_MODAL) null else AppDockTab.MESSAGES
            container.navigationState.registerEscapeHandler(priority = priority, tab = targetTab, handler = handler)
        }
    }
    Box(
        modifier = Modifier
            .fillMaxSize()
            .windowInsetsPadding(compactSafeInsets),
    ) {
        tabStateHolder.SaveableStateProvider(key = navState.selectedTab.name) {
            when (navState.selectedTab) {
                AppDockTab.MESSAGES -> CompositionLocalProvider(
                    LocalMochyEscapeRegistrar provides messagesEscapeRegistrar,
                ) {
                    val messagesStack = remember(navState.isInChatDetail, navState.activeBranchId) {
                        chatSlotTracker.resolveEntries(navState.isInChatDetail, navState.activeBranchId)
                    }
                    MochyStackHost(
                        entries = messagesStack,
                        keyOf = { it },
                        onPop = { container.navigationState.returnToSidebar(instantBack = true) },
                        backEnabled = !hasBlockingModal && !hasBlockingOverlay,
                        skipTransition = navState.skipSidebarEnterAnimation,
                    ) { stackKey, _ ->
                        if (stackKey == "sidebar") {
                            SidebarScreen(
                                conversationListStore = container.conversationListStore,
                                sessionStore = container.appSessionStore,
                                preferencesStore = container.preferencesStore,
                                activeBranchId = navState.activeBranchId,
                                onSelectConversation = { branchId -> container.openConversation(branchId) },
                                onNewConversation = { container.openNewDraft() },
                                draftStore = container.draftStore,
                                onSelectDraft = { container.openNewDraft() },
                                onSwitchServer = { serverId -> container.appSessionStore.switchServer(serverId) },
                                onAddServer = onOpenAddServerSheet,
                                onOpenServerSwitcher = onOpenServerSwitcher,
                                isExternalServerSheetOpen = isServerSwitcherOpen,
                                skipEnterAnimation = navState.skipSidebarEnterAnimation,
                                listState = sidebarListState,
                                focusSearchSeq = navState.pendingFocusSearchSeq,
                                onConsumeFocusSearch = { seq -> container.navigationState.consumeFocusSearch(seq) },
                                isRegularShell = false,
                            )
                        } else {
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
                                onChatMapOpenChange = { open -> container.navigationState.setChatMapOpen(open) },
                                modifier = Modifier.fillMaxSize(),
                            )
                        }
                    }
                }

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

@Composable
internal fun RootSecondaryDestination(
    tab: AppDockTab,
    navState: AppNavigationSnapshot,
    container: AppContainer,
    capabilities: DeploymentCapabilities?,
    initialSettingsSection: SettingsSection?,
    onSettingsEditorActiveChange: (Boolean) -> Unit,
    onOpenExternalUrl: (String) -> Unit,
    onLaunchAuthorizeUrl: (String) -> Unit,
) {
    if (tab == AppDockTab.MESSAGES) return
    val metrics = LocalMochyAdaptiveMetrics.current
    val prefersOverlayMaster = metrics.prefersOverlayMasterWhenExpanded
    val isMasterVisible = navState.isMasterVisible(tab, prefersOverlayMaster)
    val onToggleMaster = { container.navigationState.toggleMaster(tab, prefersOverlayMaster) }
    val onDismissOverlayMaster = { container.navigationState.setMasterOverlayOpen(tab, false) }
    val tabEscapeRegistrar = remember(container, tab) {
        MochyEscapeRegistrar { priority, handler ->
            val targetTab = if (priority >= EscapePriority.ROOT_MODAL) null else tab
            container.navigationState.registerEscapeHandler(priority = priority, tab = targetTab, handler = handler)
        }
    }

    CompositionLocalProvider(LocalMochyEscapeRegistrar provides tabEscapeRegistrar) {
        when (tab) {
            AppDockTab.CLOUD_SPACE -> CloudSpaceScreen(
                store = container.cloudSpaceStore,
                onOpenFilePreview = { entry ->
                    container.navigationState.pushWorkspaceOverlay(
                        WorkspaceOverlayEntry.FilePreview(
                            entryId = "cloud_${entry.id}_${UUID.randomUUID()}",
                            fileName = entry.name,
                            path = entry.path,
                            source = FilePreviewSource.CLOUD_SPACE,
                            mimeType = entry.contentType,
                            sizeBytes = entry.sizeBytes,
                            cloudEntryId = entry.id,
                        ),
                    )
                },
                onQuotePathsToChat = { paths -> container.quoteSpacePathsToChat(paths) },
                onOpenBranch = { branchId -> container.openConversation(branchId) },
                isMasterVisible = isMasterVisible,
                onToggleMaster = onToggleMaster,
                onDismissOverlayMaster = onDismissOverlayMaster,
            )

            AppDockTab.ENVIRONMENTS -> EnvironmentsScreen(
                environmentsStore = container.environmentsStore,
                terminalSessionStore = container.terminalSessionStore,
                capabilitiesStore = container.capabilitiesStore,
                onOpenRemoteFilePreview = { envId, entry ->
                    container.navigationState.pushWorkspaceOverlay(
                        WorkspaceOverlayEntry.FilePreview(
                            entryId = "env_${envId}_${UUID.randomUUID()}",
                            fileName = entry.name,
                            path = entry.path,
                            source = FilePreviewSource.ENVIRONMENT,
                            sizeBytes = entry.sizeBytes,
                            environmentId = envId,
                        ),
                    )
                },
                onOpenExternalUrl = onOpenExternalUrl,
                onOpenPairingSheet = { container.navigationState.setPairingSheetOpen(true) },
                onNavigateToBranch = { branchId -> container.openConversation(branchId) },
                isMasterVisible = isMasterVisible,
                onToggleMaster = onToggleMaster,
                onDismissOverlayMaster = onDismissOverlayMaster,
            )

            AppDockTab.SETTINGS -> SettingsScreen(
                appSessionStore = container.appSessionStore,
                preferencesStore = container.preferencesStore,
                settingsStore = container.settingsStore,
                agentCatalogStore = container.agentCatalogStore,
                pushRegistrationStore = container.pushRegistrationStore,
                capabilities = capabilities,
                initialSection = initialSettingsSection,
                onConsumeRequestedSection = { container.navigationState.consumeRequestedSettingsSection() },
                defaultServerUrl = container.defaultServerUrl,
                onLaunchAuthorizeUrl = onLaunchAuthorizeUrl,
                onReregisterPush = { container.reregisterPushBestEffort() },
                onEditorActiveChange = onSettingsEditorActiveChange,
                onNavigateBack = { container.navigationState.handleBackStep() },
                isMasterVisible = isMasterVisible,
                onToggleMaster = onToggleMaster,
                onDismissOverlayMaster = onDismissOverlayMaster,
            )

            AppDockTab.MESSAGES -> Unit
        }
    }
}

internal class ChatStackSlotTracker {
    private var slotKey: String? = null
    private var lastBranchId: String? = null

    fun resolveEntries(isInChatDetail: Boolean, activeBranchId: String?): List<String> {
        if (!isInChatDetail) {
            slotKey = null
            lastBranchId = null
            return listOf("sidebar")
        }
        val current = slotKey
        if (current == null) {
            slotKey = "chat:${activeBranchId ?: "new"}"
        } else if (activeBranchId != lastBranchId) {
            val isFirstSendAdoption = lastBranchId == null && activeBranchId != null
            if (!isFirstSendAdoption) {
                slotKey = "chat:${activeBranchId ?: "new"}"
            }
        }
        lastBranchId = activeBranchId
        return listOf("sidebar", slotKey ?: "chat:new")
    }
}
