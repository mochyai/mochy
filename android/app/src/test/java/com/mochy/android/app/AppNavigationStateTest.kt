package com.mochy.android.app

import com.mochy.android.domain.auth.DeploymentCapabilities
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.ToolCallStatus
import com.mochy.android.domain.layout.AdaptiveLayoutCalculator
import com.mochy.android.shared.navigation.AppDockTab
import com.mochy.android.shared.workspace.FilePreviewSource
import com.mochy.android.shared.workspace.WorkspaceOverlayEntry
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class AppNavigationStateTest {

    @Test
    fun capabilityGatedTabSelectionAndFallback() {
        val nav = AppNavigationState()
        val fullCaps = DeploymentCapabilities(cloudSpace = true, sandboxes = listOf("docker"), machinesEnabled = true)
        val minimalCaps = DeploymentCapabilities(cloudSpace = false, sandboxes = emptyList(), machinesEnabled = false)

        assertEquals(
            listOf(AppDockTab.MESSAGES, AppDockTab.SETTINGS),
            nav.availableTabs(null),
        )
        assertEquals(
            listOf(AppDockTab.MESSAGES, AppDockTab.CLOUD_SPACE, AppDockTab.ENVIRONMENTS, AppDockTab.SETTINGS),
            nav.availableTabs(fullCaps),
        )

        nav.selectTab(AppDockTab.CLOUD_SPACE, fullCaps)
        assertEquals(AppDockTab.CLOUD_SPACE, nav.state.value.selectedTab)

        nav.reconcileCapabilities(minimalCaps)
        assertEquals(AppDockTab.MESSAGES, nav.state.value.selectedTab)

        nav.selectTab(AppDockTab.ENVIRONMENTS, minimalCaps)
        assertEquals(AppDockTab.MESSAGES, nav.state.value.selectedTab)
    }

    @Test
    fun perTabMemoryAndInstantBackReturn() {
        val nav = AppNavigationState()
        val caps = DeploymentCapabilities(cloudSpace = true)

        nav.openConversation("branch_alpha")
        assertTrue(nav.state.value.isInChatDetail)
        assertFalse(nav.state.value.skipSidebarEnterAnimation)
        assertEquals("branch_alpha", nav.state.value.rememberedChatBranchId)

        nav.selectTab(AppDockTab.CLOUD_SPACE, caps)
        assertEquals(AppDockTab.CLOUD_SPACE, nav.state.value.selectedTab)
        assertFalse(resolveWorkspaceOverlayPresentation(AdaptiveLayoutCalculator.COMPACT_DEFAULT, nav.state.value).hasBlockingFullScreenOverlay)
        assertEquals("branch_alpha", nav.state.value.rememberedChatBranchId)

        nav.selectTab(AppDockTab.MESSAGES, caps)
        assertEquals("branch_alpha", nav.state.value.activeBranchId)
        assertTrue(nav.state.value.isInChatDetail)

        nav.returnToSidebar(instantBack = true)
        assertNull(nav.state.value.activeBranchId)
        assertFalse(nav.state.value.isInChatDetail)
        assertTrue(nav.state.value.skipSidebarEnterAnimation)
        assertFalse(resolveWorkspaceOverlayPresentation(AdaptiveLayoutCalculator.COMPACT_DEFAULT, nav.state.value).hasBlockingFullScreenOverlay)
    }

    @Test
    fun sixLevelPredictiveBackChainUnwindsInExactPriorityOrder() {
        val nav = AppNavigationState()
        val caps = DeploymentCapabilities(cloudSpace = true)

        nav.selectTab(AppDockTab.CLOUD_SPACE, caps)
        nav.openConversation("branch_42")
        nav.pushWorkspaceOverlay(
            WorkspaceOverlayEntry.FilePreview(
                entryId = "fp_1",
                fileName = "README.md",
                path = "/README.md",
                source = FilePreviewSource.CLOUD_SPACE,
            ),
        )
        nav.pushWorkspaceOverlay(
            WorkspaceOverlayEntry.ToolSource(
                entryId = "ts_1",
                toolCallId = "tc_1",
                toolName = "read_file",
                status = ToolCallStatus.SUCCEEDED,
            ),
        )
        nav.setPairingSheetOpen(true)
        nav.openLightbox(
            LightboxLaunchState(
                images = listOf(MessagePart.ImageAttachment(id = "img_1", ref = "/api/blobs/1")),
                initialIndex = 0,
            ),
        )

        val blockedPres = resolveWorkspaceOverlayPresentation(AdaptiveLayoutCalculator.COMPACT_DEFAULT, nav.state.value)
        assertTrue(blockedPres.hasBlockingFullScreenOverlay)
        assertNull(blockedPres.activeForegroundChatBranchId)

        // Level 1: Lightbox
        assertTrue(nav.handleBackStep())
        assertNull(nav.state.value.lightboxState)
        assertTrue(nav.state.value.isPairingSheetOpen)

        // Level 2: PairingSheet
        assertTrue(nav.handleBackStep())
        assertFalse(nav.state.value.isPairingSheetOpen)
        assertEquals(2, nav.state.value.workspaceOverlays.size)

        // Level 3: LIFO WorkspaceOverlayStack (top ToolSource, then FilePreview)
        assertTrue(nav.handleBackStep())
        assertEquals("fp_1", nav.state.value.workspaceOverlays.top?.entryId)
        assertTrue(nav.handleBackStep())
        assertTrue(nav.state.value.workspaceOverlays.isEmpty)
        assertEquals(
            "branch_42",
            resolveWorkspaceOverlayPresentation(AdaptiveLayoutCalculator.COMPACT_DEFAULT, nav.state.value).activeForegroundChatBranchId,
        )

        // Level 4: ChatScreen -> SidebarScreen with instantBack
        assertTrue(nav.handleBackStep())
        assertFalse(nav.state.value.isInChatDetail)
        assertTrue(nav.state.value.skipSidebarEnterAnimation)

        // Level 5: non-MESSAGES tab -> MESSAGES
        nav.selectTab(AppDockTab.SETTINGS, caps)
        assertEquals(AppDockTab.SETTINGS, nav.state.value.selectedTab)
        assertTrue(nav.handleBackStep())
        assertEquals(AppDockTab.MESSAGES, nav.state.value.selectedTab)

        // Level 6: at root MESSAGES sidebar, back is not consumed
        assertFalse(nav.handleBackStep())
    }

    @Test
    fun deepLinkRoutesBranchAuthCallbackAndDeferredColdStart() {
        val nav = AppNavigationState()

        val authResult = nav.handleDeepLinkUri("mochy://auth/callback?code=abc&state=xyz", isAuthenticated = false)
        assertTrue(authResult is DeepLinkRouteResult.AuthCallback)
        assertEquals("mochy://auth/callback?code=abc&state=xyz", (authResult as DeepLinkRouteResult.AuthCallback).uriString)

        val deferred = nav.handleDeepLinkUri("mochy://branch/br_cold_start", isAuthenticated = false)
        assertEquals(DeepLinkRouteResult.BranchDeferred("br_cold_start"), deferred)
        assertNull(nav.state.value.activeBranchId)
        assertEquals(PendingDeepLink.Branch("br_cold_start"), nav.state.value.pendingDeepLink)

        // Resetting for scope clears pending deep-link so it never leaks across accounts
        nav.resetForScopeChange()
        assertNull(nav.state.value.pendingDeepLink)
        assertNull(nav.consumePendingDeepLink(isAuthenticated = true, capabilities = null))

        // Consuming before scope reset opens the deferred branch
        nav.handleDeepLinkUri("mochy://branch/br_cold_resume", isAuthenticated = false)
        assertEquals(
            DeepLinkRouteResult.BranchOpened("br_cold_resume"),
            nav.consumePendingDeepLink(isAuthenticated = true, capabilities = null),
        )
        assertEquals("br_cold_resume", nav.state.value.activeBranchId)
        assertNull(nav.state.value.pendingDeepLink)

        // Authenticated deep-link clears overlays and jumps directly to the target branch
        nav.pushWorkspaceOverlay(
            WorkspaceOverlayEntry.ToolSource(entryId = "ts_2", toolCallId = "tc_2", toolName = "grep"),
        )
        val opened = nav.handleDeepLinkUri("mochy://branch/br_live_99", isAuthenticated = true)
        assertEquals(DeepLinkRouteResult.BranchOpened("br_live_99"), opened)
        assertEquals("br_live_99", nav.state.value.activeBranchId)
        assertTrue(nav.state.value.workspaceOverlays.isEmpty)

        assertEquals(DeepLinkRouteResult.Ignored, nav.handleDeepLinkUri("https://example.invalid/branch/1", isAuthenticated = true))
    }

    @Test
    fun deepLinkRejectsMalformedAndTraversalBranchSegments() {
        val nav = AppNavigationState()
        val invalidUris = listOf(
            "mochy://branch/",
            "mochy://branch/a/b",
            "mochy://branch/..",
            "mochy://branch/.",
            "mochy://branch/%2e%2e",
            "mochy://branch/a%2Fb",
            "mochy://branch/   ",
        )
        for (uri in invalidUris) {
            assertEquals("Expected Ignored for $uri", DeepLinkRouteResult.Ignored, nav.handleDeepLinkUri(uri, isAuthenticated = true))
        }
        assertNull(nav.state.value.activeBranchId)
        assertNull(nav.state.value.pendingDeepLink)
    }

    @Test
    fun openConversationClearsActiveOverlaysLightboxAndPairingSheet() {
        val nav = AppNavigationState()
        nav.pushWorkspaceOverlay(
            WorkspaceOverlayEntry.FilePreview(
                entryId = "fp_clear",
                fileName = "notes.md",
                path = "/notes.md",
                source = FilePreviewSource.CLOUD_SPACE,
            ),
        )
        nav.openLightbox(
            LightboxLaunchState(
                images = listOf(MessagePart.ImageAttachment(id = "img_clear", ref = "/api/blobs/clear")),
            ),
        )
        nav.setPairingSheetOpen(true)

        nav.openConversation("branch_clean")

        assertEquals("branch_clean", nav.state.value.activeBranchId)
        assertTrue(nav.state.value.workspaceOverlays.isEmpty)
        assertNull(nav.state.value.lightboxState)
        assertFalse(nav.state.value.isPairingSheetOpen)
        assertFalse(nav.state.value.isComposingNewDraft)
    }

    @Test
    fun newDraftAndAdoptDraftTransitionCleanly() {
        val nav = AppNavigationState()
        nav.openNewDraft()

        assertEquals(AppDockTab.MESSAGES, nav.state.value.selectedTab)
        assertNull(nav.state.value.activeBranchId)
        assertTrue(nav.state.value.isComposingNewDraft)
        assertTrue(nav.state.value.isInChatDetail)

        // Blank branch IDs must not clear the composing draft state.
        nav.adoptDraftToBranch("   ")
        assertTrue(nav.state.value.isComposingNewDraft)
        assertNull(nav.state.value.activeBranchId)

        nav.adoptDraftToBranch("br_adopted")
        assertEquals("br_adopted", nav.state.value.activeBranchId)
        assertEquals("br_adopted", nav.state.value.rememberedChatBranchId)
        assertFalse(nav.state.value.isComposingNewDraft)
        assertTrue(nav.state.value.isInChatDetail)
    }

    @Test
    fun saveAndRestoreSnapshotMapRoundTripsNavigationState() {
        val original = AppNavigationState()
        val caps = DeploymentCapabilities(cloudSpace = true)
        original.openConversation("br_persist")
        original.selectTab(AppDockTab.CLOUD_SPACE, caps)

        val saved = original.saveSnapshotToMap()
        val restored = AppNavigationState()
        restored.restoreSnapshotFromMap(saved)

        assertEquals(AppDockTab.CLOUD_SPACE, restored.state.value.selectedTab)
        assertEquals("br_persist", restored.state.value.activeBranchId)
        assertEquals("br_persist", restored.state.value.rememberedChatBranchId)
        assertFalse(restored.state.value.isComposingNewDraft)

        // Draft mode round-trip without active branch ID.
        original.openNewDraft()
        val draftRestored = AppNavigationState()
        draftRestored.restoreSnapshotFromMap(original.saveSnapshotToMap())
        assertEquals(AppDockTab.MESSAGES, draftRestored.state.value.selectedTab)
        assertNull(draftRestored.state.value.activeBranchId)
        assertTrue(draftRestored.state.value.isComposingNewDraft)

        // Invalid tab names fall back safely to MESSAGES.
        val fallback = AppNavigationState()
        fallback.restoreSnapshotFromMap(mapOf(AppNavigationState.KEY_SELECTED_TAB to "UNKNOWN_TAB"))
        assertEquals(AppDockTab.MESSAGES, fallback.state.value.selectedTab)
    }

    @Test
    fun deepLinkParityRoutesChatNewFilesEnvironmentsSettingsQuoteAndShare() {
        val nav = AppNavigationState()
        val caps = DeploymentCapabilities(cloudSpace = true, sandboxes = listOf("docker"), machinesEnabled = true)

        assertEquals(
            DeepLinkRouteResult.NewDraftOpened,
            nav.handleDeepLinkUri("mochy://chat/new", isAuthenticated = true, capabilities = caps),
        )
        assertTrue(nav.state.value.isComposingNewDraft)
        assertEquals(AppDockTab.MESSAGES, nav.state.value.selectedTab)

        assertEquals(
            DeepLinkRouteResult.FilesOpened("docs/notes"),
            nav.handleDeepLinkUri("mochy://files?path=docs%2Fnotes", isAuthenticated = true, capabilities = caps),
        )
        assertEquals(AppDockTab.CLOUD_SPACE, nav.state.value.selectedTab)
        assertEquals("docs/notes", nav.consumeRequestedCloudSpacePath())
        assertNull(nav.consumeRequestedCloudSpacePath())

        assertEquals(
            DeepLinkRouteResult.EnvironmentsOpened,
            nav.handleDeepLinkUri("mochy://environments", isAuthenticated = true, capabilities = caps),
        )
        assertEquals(AppDockTab.ENVIRONMENTS, nav.state.value.selectedTab)

        assertEquals(
            DeepLinkRouteResult.SettingsOpened("models"),
            nav.handleDeepLinkUri("mochy://settings/models", isAuthenticated = true, capabilities = caps),
        )
        assertEquals(AppDockTab.SETTINGS, nav.state.value.selectedTab)
        assertEquals("models", nav.consumeRequestedSettingsSection())
        assertNull(nav.consumeRequestedSettingsSection())

        assertEquals(
            DeepLinkRouteResult.QuoteRequested(text = "hello world", paths = listOf("a/b.txt")),
            nav.handleDeepLinkUri("mochy://quote?text=hello+world&path=a%2Fb.txt", isAuthenticated = true, capabilities = caps),
        )
        assertEquals(
            DeepLinkRouteResult.ShareRequested,
            nav.handleDeepLinkUri("mochy://share", isAuthenticated = true, capabilities = caps),
        )
        assertEquals(
            DeepLinkRouteResult.Ignored,
            nav.handleDeepLinkUri("mochy://files?path=docs", isAuthenticated = false, capabilities = caps),
        )
    }

    @Test
    fun shortcutIdRoundTripExtractsValidBranchIds() {
        val shortcutId = ShortcutPublisher.shortcutIdForBranch("br_abc123")
        assertEquals("branch_br_abc123", shortcutId)
        assertEquals("br_abc123", ShortcutPublisher.branchIdFromShortcutId(shortcutId))
        assertNull(ShortcutPublisher.branchIdFromShortcutId("new_chat"))
        assertNull(ShortcutPublisher.branchIdFromShortcutId("branch_"))
        assertNull(ShortcutPublisher.branchIdFromShortcutId(null))
    }

    @Test
    fun coldStartPreservesAndReplaysTypedPendingDeepLinksAcrossHosts() {
        val fullCaps = DeploymentCapabilities(cloudSpace = true, sandboxes = listOf("docker"), machinesEnabled = true)
        val noCloudCaps = DeploymentCapabilities(cloudSpace = false, sandboxes = emptyList(), machinesEnabled = false)

        // chat/new
        val navChat = AppNavigationState()
        assertEquals(DeepLinkRouteResult.Ignored, navChat.handleDeepLinkUri("mochy://chat/new", isAuthenticated = false))
        assertEquals(PendingDeepLink.NewDraft, navChat.state.value.pendingDeepLink)
        assertNull(navChat.consumePendingDeepLink(isAuthenticated = false, capabilities = null))
        assertEquals(DeepLinkRouteResult.NewDraftOpened, navChat.consumePendingDeepLink(isAuthenticated = true, capabilities = null))
        assertTrue(navChat.state.value.isComposingNewDraft)
        assertNull(navChat.state.value.pendingDeepLink)

        // files (waits for capabilities, replays when enabled)
        val navFiles = AppNavigationState()
        assertEquals(DeepLinkRouteResult.Ignored, navFiles.handleDeepLinkUri("mochy://files?path=docs%2Fspec", isAuthenticated = false))
        assertEquals(PendingDeepLink.Files("docs/spec"), navFiles.state.value.pendingDeepLink)
        assertNull(navFiles.consumePendingDeepLink(isAuthenticated = true, capabilities = null))
        assertEquals(
            DeepLinkRouteResult.FilesOpened("docs/spec"),
            navFiles.consumePendingDeepLink(isAuthenticated = true, capabilities = fullCaps),
        )
        assertEquals(AppDockTab.CLOUD_SPACE, navFiles.state.value.selectedTab)
        assertEquals("docs/spec", navFiles.consumeRequestedCloudSpacePath())

        // files (discarded when capability is disabled)
        val navFilesDisabled = AppNavigationState()
        navFilesDisabled.handleDeepLinkUri("mochy://files?path=docs", isAuthenticated = false)
        assertEquals(
            DeepLinkRouteResult.Ignored,
            navFilesDisabled.consumePendingDeepLink(isAuthenticated = true, capabilities = noCloudCaps),
        )
        assertEquals(AppDockTab.MESSAGES, navFilesDisabled.state.value.selectedTab)
        assertNull(navFilesDisabled.state.value.pendingDeepLink)

        // settings
        val navSettings = AppNavigationState()
        navSettings.handleDeepLinkUri("mochy://settings/models", isAuthenticated = false)
        assertEquals(PendingDeepLink.Settings("models"), navSettings.state.value.pendingDeepLink)
        assertEquals(
            DeepLinkRouteResult.SettingsOpened("models"),
            navSettings.consumePendingDeepLink(isAuthenticated = true, capabilities = null),
        )
        assertEquals(AppDockTab.SETTINGS, navSettings.state.value.selectedTab)
        assertEquals("models", navSettings.consumeRequestedSettingsSection())

        // environments
        val navEnv = AppNavigationState()
        navEnv.handleDeepLinkUri("mochy://environments", isAuthenticated = false)
        assertEquals(PendingDeepLink.Environments, navEnv.state.value.pendingDeepLink)
        assertNull(navEnv.consumePendingDeepLink(isAuthenticated = true, capabilities = null))
        assertEquals(
            DeepLinkRouteResult.EnvironmentsOpened,
            navEnv.consumePendingDeepLink(isAuthenticated = true, capabilities = fullCaps),
        )
        assertEquals(AppDockTab.ENVIRONMENTS, navEnv.state.value.selectedTab)

        // quote
        val navQuote = AppNavigationState()
        navQuote.handleDeepLinkUri("mochy://quote?text=hi&path=a.md", isAuthenticated = false)
        assertEquals(
            DeepLinkRouteResult.QuoteRequested(text = "hi", paths = listOf("a.md")),
            navQuote.consumePendingDeepLink(isAuthenticated = true, capabilities = null),
        )
        assertNull(navQuote.state.value.pendingDeepLink)
    }

    @Test
    fun destinationChangingDeepLinkClassificationGatesDirtySettingsNavigation() {
        assertTrue(AppInboundRouter.isDestinationChangingDeepLink("mochy://branch/br_1"))
        assertTrue(AppInboundRouter.isDestinationChangingDeepLink("mochy://chat/new"))
        assertTrue(AppInboundRouter.isDestinationChangingDeepLink("mochy://files?path=docs"))
        assertTrue(AppInboundRouter.isDestinationChangingDeepLink("mochy://environments"))
        assertTrue(AppInboundRouter.isDestinationChangingDeepLink("mochy://quote?text=hello"))
        assertTrue(AppInboundRouter.isDestinationChangingDeepLink("mochy://settings/models"))
        assertTrue(AppInboundRouter.isDestinationChangingDeepLink("mochy://settings?section=channels"))
        assertFalse(AppInboundRouter.isDestinationChangingDeepLink("mochy://settings"))
        assertFalse(AppInboundRouter.isDestinationChangingDeepLink("mochy://share"))
        assertFalse(AppInboundRouter.isDestinationChangingDeepLink("https://example.invalid/branch/1"))
    }
}
