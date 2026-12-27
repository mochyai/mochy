package com.mochy.android.app

import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.unit.IntSize
import com.mochy.android.designsystem.tokens.EscapePriority
import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.auth.DeploymentCapabilities
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.chat.ImageGenParams
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.NEW_CONVERSATION_DRAFT_KEY
import com.mochy.android.domain.chat.ToolCallStatus
import com.mochy.android.domain.layout.AdaptiveFoldFeature
import com.mochy.android.domain.layout.AdaptiveLayoutCalculator
import com.mochy.android.domain.layout.AdaptiveLayoutInput
import com.mochy.android.domain.layout.AdaptiveRect
import com.mochy.android.domain.layout.HingeOrientation
import com.mochy.android.domain.layout.HingeState
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.domain.workspace.LiveRunNotificationPhase
import com.mochy.android.domain.workspace.LiveRunNotificationState
import com.mochy.android.shared.navigation.AppDockTab
import com.mochy.android.shared.workspace.FilePreviewSource
import com.mochy.android.shared.workspace.WorkspaceOverlayEntry
import com.mochy.android.shared.workspace.clampPdfPanOffsetOnResize
import com.mochy.android.stores.BranchScrollSnapshot
import com.mochy.android.stores.DraftStore
import com.mochy.android.stores.PendingForkDraft
import com.mochy.android.stores.PendingSaveAgentDraft
import com.mochy.android.stores.ShareExportState
import com.mochy.android.transport.local.DraftPersistence
import com.mochy.android.transport.local.FakeSharedPreferences
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class AdaptiveNavigationContinuityTest {

    @Test
    fun compactToRegularPopulatesEmptyDetailFromRememberedOrExplicitNewDraft() {
        val nav = AppNavigationState()
        nav.syncLayoutMode(isRegularShell = true, hasDraftContent = false)
        assertTrue(nav.state.value.isRegularShellActive)
        assertTrue(nav.state.value.isComposingNewDraft)
        assertNull(nav.state.value.activeBranchId)

        val navRemembered = AppNavigationState()
        navRemembered.openConversation("br_last")
        navRemembered.returnToSidebar(instantBack = true)
        assertNull(navRemembered.state.value.activeBranchId)
        assertEquals("br_last", navRemembered.state.value.rememberedChatBranchId)

        navRemembered.syncLayoutMode(isRegularShell = true, hasDraftContent = false)
        assertTrue(navRemembered.state.value.isRegularShellActive)
        assertEquals("br_last", navRemembered.state.value.activeBranchId)
        assertFalse(navRemembered.state.value.isComposingNewDraft)

        // Opening New Draft clears rememberedChatBranchId so returning to sidebar and unfolding
        // never silently resurrects an earlier branch that disagrees with ChatSessionStore.
        val navExplicitDraft = AppNavigationState()
        navExplicitDraft.openConversation("br_old")
        navExplicitDraft.returnToSidebar(instantBack = true)
        navExplicitDraft.openNewDraft()
        assertTrue(navExplicitDraft.state.value.isExplicitNewDraft)
        assertNull(navExplicitDraft.state.value.rememberedChatBranchId)
        navExplicitDraft.returnToSidebar(instantBack = true)
        navExplicitDraft.syncLayoutMode(isRegularShell = true, hasDraftContent = false)
        assertNull(navExplicitDraft.state.value.activeBranchId)
        assertTrue(navExplicitDraft.state.value.isComposingNewDraft)

        // Detaching an in-flight NEW draft slot isolates it from subsequent NEW draft edits.
        val scope = ServerIdentityScope("srv_1", "u_1")
        val draftStore = DraftStore(DraftPersistence(FakeSharedPreferences()), persistDebounceMs = 0L)
        draftStore.loadDraft(scope, NEW_CONVERSATION_DRAFT_KEY)
        draftStore.updateText("first turn")
        draftStore.detachNewDraftSlot(scope, "__inflight_new__:0")
        assertEquals("", draftStore.state.value.text)
        draftStore.updateText("second turn")
        draftStore.recoverDetachedNewDraft(scope, "__inflight_new__:0")
        assertEquals("first turn\nsecond turn", draftStore.state.value.text)
        draftStore.close()
    }

    @Test
    fun regularToCompactCollapsesImplicitEmptyDraftButPreservesExplicitNewDraftAndActiveBranch() {
        val emptyDraft = AppNavigationState()
        emptyDraft.syncLayoutMode(isRegularShell = true, hasDraftContent = false)
        emptyDraft.syncLayoutMode(isRegularShell = false, hasDraftContent = false)
        assertFalse(emptyDraft.state.value.isRegularShellActive)
        assertFalse(emptyDraft.state.value.isComposingNewDraft)
        assertTrue(emptyDraft.state.value.skipSidebarEnterAnimation)

        val explicitEmptyDraft = AppNavigationState()
        explicitEmptyDraft.syncLayoutMode(isRegularShell = true, hasDraftContent = false)
        explicitEmptyDraft.openNewDraft()
        explicitEmptyDraft.syncLayoutMode(isRegularShell = false, hasDraftContent = false)
        assertFalse(explicitEmptyDraft.state.value.isRegularShellActive)
        assertTrue(explicitEmptyDraft.state.value.isComposingNewDraft)
        assertTrue(explicitEmptyDraft.state.value.isExplicitNewDraft)

        val filledDraft = AppNavigationState()
        filledDraft.syncLayoutMode(isRegularShell = true, hasDraftContent = false)
        filledDraft.syncLayoutMode(isRegularShell = false, hasDraftContent = true)
        assertFalse(filledDraft.state.value.isRegularShellActive)
        assertTrue(filledDraft.state.value.isComposingNewDraft)

        val activeBranch = AppNavigationState()
        activeBranch.syncLayoutMode(isRegularShell = true, hasDraftContent = false)
        activeBranch.openConversation("br_keep")
        activeBranch.syncLayoutMode(isRegularShell = false, hasDraftContent = false)
        assertFalse(activeBranch.state.value.isRegularShellActive)
        assertEquals("br_keep", activeBranch.state.value.activeBranchId)
        assertFalse(activeBranch.state.value.isComposingNewDraft)
    }

    @Test
    fun handleBackStepInRegularShellNeverPopsActiveChatIntoEmptyPane() {
        val nav = AppNavigationState()
        val caps = DeploymentCapabilities(cloudSpace = true)
        nav.syncLayoutMode(isRegularShell = true, hasDraftContent = false)
        nav.openConversation("br_split")
        nav.selectTab(AppDockTab.CLOUD_SPACE, caps)
        nav.pushWorkspaceOverlay(
            WorkspaceOverlayEntry.FilePreview(
                entryId = "fp_reg",
                fileName = "spec.md",
                path = "/spec.md",
                source = FilePreviewSource.CLOUD_SPACE,
            ),
        )
        nav.setPairingSheetOpen(true)
        nav.openLightbox(
            LightboxLaunchState(
                images = listOf(MessagePart.ImageAttachment(id = "img_reg", ref = "/api/blobs/reg")),
            ),
        )

        assertTrue(nav.handleBackStep())
        assertNull(nav.state.value.lightboxState)
        assertTrue(nav.handleBackStep())
        assertFalse(nav.state.value.isPairingSheetOpen)
        assertTrue(nav.handleBackStep())
        assertTrue(nav.state.value.workspaceOverlays.isEmpty)

        // Switches non-MESSAGES tab back to MESSAGES.
        assertTrue(nav.handleBackStep())
        assertEquals(AppDockTab.MESSAGES, nav.state.value.selectedTab)
        assertEquals("br_split", nav.state.value.activeBranchId)

        // At MESSAGES in regular shell, back is NOT consumed so the active detail pane stays populated.
        assertFalse(nav.handleBackStep())
        assertEquals("br_split", nav.state.value.activeBranchId)
    }

    @Test
    fun scopedPersistenceKeepsMatchingAccountAndDiscardsForeignOrLegacySnapshots() {
        val scopeA = ServerIdentityScope(serverId = "srv_a", userSub = "user_a")
        val scopeB = ServerIdentityScope(serverId = "srv_a", userSub = "user_b")
        val caps = DeploymentCapabilities(cloudSpace = true)

        val original = AppNavigationState()
        original.syncLayoutMode(isRegularShell = true, hasDraftContent = false)
        original.openConversation("br_a1")
        original.setMasterCollapsed(AppDockTab.MESSAGES, true)
        original.selectTab(AppDockTab.SETTINGS, caps)

        val saved = original.saveSnapshotToMap(scope = scopeA)
        assertEquals("srv_a", saved[AppNavigationState.KEY_SCOPE_SERVER_ID])
        assertEquals("user_a", saved[AppNavigationState.KEY_SCOPE_USER_SUB])

        // Same scope preserves restored tab, branch, and sidebar collapsed state.
        val restoredSame = AppNavigationState()
        restoredSame.restoreSnapshotFromMap(saved)
        assertTrue(restoredSame.reconcileRestoredScope(scopeA))
        assertEquals(AppDockTab.SETTINGS, restoredSame.state.value.selectedTab)
        assertEquals("br_a1", restoredSame.state.value.activeBranchId)
        assertTrue(restoredSame.state.value.isMasterSidebarCollapsed)

        // Different account on tablet discards account-bound routes and establishes Regular draft state.
        val restoredForeign = AppNavigationState()
        restoredForeign.syncLayoutMode(isRegularShell = true, hasDraftContent = false)
        restoredForeign.restoreSnapshotFromMap(saved)
        assertFalse(restoredForeign.reconcileRestoredScope(scopeB))
        assertEquals(AppDockTab.MESSAGES, restoredForeign.state.value.selectedTab)
        assertNull(restoredForeign.state.value.activeBranchId)
        assertNull(restoredForeign.state.value.rememberedChatBranchId)
        assertFalse(restoredForeign.state.value.isMasterSidebarCollapsed)
        assertTrue(restoredForeign.state.value.isRegularShellActive)
        assertTrue(restoredForeign.state.value.isComposingNewDraft)

        // Legacy snapshot missing scope keys is rejected on reconciliation.
        val legacyMap = mapOf(
            AppNavigationState.KEY_SELECTED_TAB to AppDockTab.SETTINGS.name,
            AppNavigationState.KEY_ACTIVE_BRANCH_ID to "br_legacy",
            AppNavigationState.KEY_COLLAPSED_MASTER_TABS to AppDockTab.MESSAGES.name,
        )
        val restoredLegacy = AppNavigationState()
        restoredLegacy.restoreSnapshotFromMap(legacyMap)
        assertFalse(restoredLegacy.reconcileRestoredScope(scopeA))
        assertEquals(AppDockTab.MESSAGES, restoredLegacy.state.value.selectedTab)
        assertNull(restoredLegacy.state.value.activeBranchId)
        assertFalse(restoredLegacy.state.value.isMasterSidebarCollapsed)
    }

    @Test
    fun nullCapabilitiesPreservesRestoredOptionalTabUntilServerCapabilitiesArrive() {
        val scope = ServerIdentityScope(serverId = "srv_1", userSub = "u_1")
        val saved = mapOf(
            AppNavigationState.KEY_SELECTED_TAB to AppDockTab.CLOUD_SPACE.name,
            AppNavigationState.KEY_SCOPE_SERVER_ID to scope.serverId,
            AppNavigationState.KEY_SCOPE_USER_SUB to scope.userSub,
        )
        val nav = AppNavigationState()
        nav.restoreSnapshotFromMap(saved)
        assertTrue(nav.reconcileRestoredScope(scope))
        assertEquals(AppDockTab.CLOUD_SPACE, nav.state.value.selectedTab)

        // Initial null capabilities must NOT clobber restored CLOUD_SPACE.
        nav.reconcileCapabilities(null)
        assertEquals(AppDockTab.CLOUD_SPACE, nav.state.value.selectedTab)

        // Enabled capabilities keep CLOUD_SPACE; disabled capabilities fall back to MESSAGES.
        nav.reconcileCapabilities(DeploymentCapabilities(cloudSpace = true))
        assertEquals(AppDockTab.CLOUD_SPACE, nav.state.value.selectedTab)
        nav.reconcileCapabilities(DeploymentCapabilities(cloudSpace = false))
        assertEquals(AppDockTab.MESSAGES, nav.state.value.selectedTab)
    }

    @Test
    fun resetForScopeChangeInRegularInitializesNewDraftStateCleanly() {
        val nav = AppNavigationState()
        nav.syncLayoutMode(isRegularShell = true, hasDraftContent = false)
        nav.openConversation("br_before_switch")
        nav.setMasterCollapsed(AppDockTab.MESSAGES, true)

        nav.resetForScopeChange()
        assertTrue(nav.state.value.isRegularShellActive)
        assertTrue(nav.state.value.isComposingNewDraft)
        assertNull(nav.state.value.activeBranchId)
        assertNull(nav.state.value.rememberedChatBranchId)
        assertFalse(nav.state.value.isMasterSidebarCollapsed)
        assertEquals(AppDockTab.MESSAGES, nav.state.value.selectedTab)

        nav.adoptDraftToBranch("br_new_account_first")
        assertEquals("br_new_account_first", nav.state.value.activeBranchId)
        assertFalse(nav.state.value.isComposingNewDraft)
    }

    @Test
    fun onBranchDeletedClearsActiveBranchWithoutKickingUserOutOfSettings() {
        val regular = AppNavigationState()
        regular.syncLayoutMode(isRegularShell = true, hasDraftContent = false)
        regular.openConversation("br_del")
        regular.onBranchDeleted("br_del")
        assertNull(regular.state.value.activeBranchId)
        assertNull(regular.state.value.rememberedChatBranchId)
        assertTrue(regular.state.value.isComposingNewDraft)
        assertEquals(AppDockTab.MESSAGES, regular.state.value.selectedTab)

        val onSettings = AppNavigationState()
        onSettings.syncLayoutMode(isRegularShell = true, hasDraftContent = false)
        onSettings.openConversation("br_active_while_settings")
        onSettings.pushWorkspaceOverlay(
            WorkspaceOverlayEntry.ToolSource(entryId = "ts_del", toolCallId = "tc_del", toolName = "bash"),
            tab = AppDockTab.MESSAGES,
        )
        onSettings.selectTab(AppDockTab.SETTINGS, DeploymentCapabilities())
        onSettings.onBranchDeleted("br_active_while_settings")
        assertEquals(AppDockTab.SETTINGS, onSettings.state.value.selectedTab)
        assertNull(onSettings.state.value.activeBranchId)
        assertNull(onSettings.state.value.rememberedChatBranchId)
        assertTrue(onSettings.state.value.workspaceOverlaysFor(AppDockTab.MESSAGES).isEmpty)

        val compact = AppNavigationState()
        compact.openConversation("br_del_compact")
        compact.onBranchDeleted("br_del_compact")
        assertNull(compact.state.value.activeBranchId)
        assertNull(compact.state.value.rememberedChatBranchId)
        assertFalse(compact.state.value.isComposingNewDraft)
        assertTrue(compact.state.value.skipSidebarEnterAnimation)
    }

    @Test
    fun singleOverlayPresentationTruthPreventsDisappearingInspectorAndMapSuppressionBug() {
        val nav = AppNavigationState()
        val caps = DeploymentCapabilities(cloudSpace = true, sandboxes = listOf("docker"))
        val expanded = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(widthDp = 1280f, heightDp = 800f))
        val medium = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(widthDp = 900f, heightDp = 800f))
        val foldedExpanded1024 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                widthDp = 1024f,
                heightDp = 800f,
                folds = listOf(
                    AdaptiveFoldFeature(
                        bounds = AdaptiveRect(506f, 0f, 518f, 800f),
                        orientation = HingeOrientation.VERTICAL,
                        state = HingeState.HALF_OPENED,
                        isSeparating = true,
                        isOccluding = true,
                    ),
                ),
            ),
        )
        val foldedExpanded1200 = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                widthDp = 1200f,
                heightDp = 800f,
                folds = listOf(
                    AdaptiveFoldFeature(
                        bounds = AdaptiveRect(590f, 0f, 610f, 800f),
                        orientation = HingeOrientation.VERTICAL,
                        state = HingeState.HALF_OPENED,
                        isSeparating = true,
                        isOccluding = true,
                    ),
                ),
            ),
        )

        nav.syncLayoutMode(isRegularShell = true, hasDraftContent = false)
        nav.openConversation("br_live")
        nav.pushWorkspaceOverlay(
            WorkspaceOverlayEntry.ToolSource(
                entryId = "ts_1",
                toolCallId = "tc_1",
                toolName = "bash",
                status = ToolCallStatus.SUCCEEDED,
            ),
        )

        // Medium tier never docks: strictly full-screen, blocks foreground chat and root Ctrl/Meta shortcuts.
        val medPres = resolveWorkspaceOverlayPresentation(medium, nav.state.value)
        assertFalse(medPres.isInspectorDocked); assertNull(medPres.dockedOverlay)
        assertEquals(1, medPres.visibleFullScreenOverlays.size)
        assertTrue(medPres.hasBlockingFullScreenOverlay && shouldBlockRootShortcuts(false, medPres))
        assertNull(medPres.activeForegroundChatBranchId)

        // Expanded tier docks immediately with zero 1-frame lag, keeps shortcuts active, and preserves foreground suppression.
        val expPres = resolveWorkspaceOverlayPresentation(expanded, nav.state.value)
        assertTrue(expPres.isInspectorDocked); assertNotNull(expPres.dockedOverlay)
        assertTrue(expPres.visibleFullScreenOverlays.isEmpty())
        assertFalse(expPres.hasBlockingFullScreenOverlay || shouldBlockRootShortcuts(false, expPres))
        assertEquals("br_live", expPres.activeForegroundChatBranchId)
        val runState = LiveRunNotificationState(
            branchId = "br_live",
            conversationTitle = "Live Run",
            phase = LiveRunNotificationPhase.SUCCEEDED,
            startedAtEpochMs = 1_000L,
        )
        assertFalse(
            LiveRunNotificationPolicy.shouldPostAlert(
                state = runState,
                isAppInForeground = true,
                activeForegroundBranchId = expPres.activeForegroundChatBranchId,
                isOverlayBlockingChat = expPres.hasBlockingFullScreenOverlay,
            ),
        )

        // Collapsed-sidebar foldable where pre-hinge >= 760dp but post-hinge < 760dp (498dp & 582dp):
        // falls back strictly to full-screen overlay so preview NEVER disappears!
        nav.setMasterCollapsed(AppDockTab.MESSAGES, true)
        val fold1024Pres = resolveWorkspaceOverlayPresentation(foldedExpanded1024, nav.state.value)
        assertEquals(498f, fold1024Pres.postHingeDetailWidthDp, 0.001f)
        assertFalse(fold1024Pres.isInspectorDocked)
        assertNull(fold1024Pres.dockedOverlay)
        assertEquals(1, fold1024Pres.visibleFullScreenOverlays.size)

        val fold1200Pres = resolveWorkspaceOverlayPresentation(foldedExpanded1200, nav.state.value)
        assertEquals(582f, fold1200Pres.postHingeDetailWidthDp, 0.001f)
        assertFalse(fold1200Pres.isInspectorDocked)
        assertEquals(1, fold1200Pres.visibleFullScreenOverlays.size)
        nav.setMasterCollapsed(AppDockTab.MESSAGES, false)

        // Full-screen Conversation Map, Lightbox, and PairingSheet suppress Ctrl/Meta shortcuts while Escape still unwinds.
        nav.setChatMapOpen(true)
        val mapPres = resolveWorkspaceOverlayPresentation(expanded, nav.state.value)
        assertTrue(mapPres.hasBlockingFullScreenOverlay && shouldBlockRootShortcuts(false, mapPres))
        assertNull(mapPres.activeForegroundChatBranchId)
        nav.setChatMapOpen(false)
        nav.setPairingSheetOpen(true)
        assertTrue(shouldBlockRootShortcuts(false, resolveWorkspaceOverlayPresentation(expanded, nav.state.value)))
        nav.setPairingSheetOpen(false)
        nav.openLightbox(LightboxLaunchState(images = listOf(MessagePart.ImageAttachment(id = "lb1", ref = "/api/blobs/1"))))
        assertTrue(shouldBlockRootShortcuts(false, resolveWorkspaceOverlayPresentation(expanded, nav.state.value)))
        nav.dismissLightbox()

        // Switching to SETTINGS hides MESSAGES overlay while preserving MESSAGES's stack per tab.
        nav.selectTab(AppDockTab.SETTINGS, caps)
        assertTrue(nav.state.value.workspaceOverlays.isEmpty)
        assertEquals(1, nav.state.value.workspaceOverlaysFor(AppDockTab.MESSAGES).size)

        // Expanded CLOUD_SPACE docks FilePreview overlays.
        nav.selectTab(AppDockTab.CLOUD_SPACE, caps)
        nav.pushWorkspaceOverlay(
            WorkspaceOverlayEntry.FilePreview(
                entryId = "fp_cloud",
                fileName = "spec.md",
                path = "/spec.md",
                source = FilePreviewSource.CLOUD_SPACE,
            ),
        )
        val cloudPres = resolveWorkspaceOverlayPresentation(expanded, nav.state.value)
        assertTrue(cloudPres.isInspectorDocked)
        assertNotNull(cloudPres.dockedOverlay)
        assertTrue(cloudPres.visibleFullScreenOverlays.isEmpty())
    }

    @Test
    fun unifiedPriorityEscapeDismissesRootModalFullscreenForegroundInspectorAndOverlayMasters() {
        val nav = AppNavigationState()
        val caps = DeploymentCapabilities(cloudSpace = true, sandboxes = listOf("docker"))
        val expanded = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(widthDp = 1280f, heightDp = 800f))
        val narrowRegular = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(widthDp = 660f, heightDp = 800f))

        nav.syncLayoutMode(isRegularShell = true, hasDraftContent = false)
        nav.openConversation("br_esc")
        nav.pushWorkspaceOverlay(
            WorkspaceOverlayEntry.ToolSource(
                entryId = "ts_esc",
                toolCallId = "tc_esc",
                toolName = "read_file",
                status = ToolCallStatus.SUCCEEDED,
            ),
        )
        nav.openLightbox(
            LightboxLaunchState(images = listOf(MessagePart.ImageAttachment(id = "img_1", ref = "/api/blobs/1"))),
        )

        val order = mutableListOf<String>()
        var rootModalOpen = true
        var sessionPanelOpen = true
        val unregRoot = nav.registerEscapeHandler(EscapePriority.ROOT_MODAL) {
            if (rootModalOpen) { rootModalOpen = false; order.add("root_modal"); true } else false
        }
        val unregPanel = nav.registerEscapeHandler(EscapePriority.SHEET, AppDockTab.MESSAGES) {
            if (sessionPanelOpen) { sessionPanelOpen = false; order.add("sheet"); true } else false
        }

        // Priority 700 (ROOT_MODAL) wins over Lightbox (550), sheet (450), and docked inspector (200).
        assertTrue(nav.dispatchEscape(metrics = expanded))
        assertFalse(rootModalOpen)
        assertNotNull(nav.state.value.lightboxState)

        // Priority 550 (FULL_SCREEN_OVERLAY / Lightbox) wins over sheet and docked inspector.
        assertTrue(nav.dispatchEscape(metrics = expanded))
        assertNull(nav.state.value.lightboxState)
        assertTrue(sessionPanelOpen)

        // Priority 450 (SHEET) wins over docked inspector (200).
        assertTrue(nav.dispatchEscape(metrics = expanded))
        assertFalse(sessionPanelOpen)
        assertFalse(nav.state.value.workspaceOverlays.isEmpty)

        // Priority 200 (DOCKED_INSPECTOR) closes docked workspace overlay.
        assertTrue(nav.dispatchEscape(metrics = expanded))
        assertTrue(nav.state.value.workspaceOverlays.isEmpty)
        assertEquals(listOf("root_modal", "sheet"), order)
        unregRoot()
        unregPanel()

        // Priority 100 (<700dp OVERLAY_MASTER) works natively across all 4 tabs via overlayMasterOpenTabs.
        nav.selectTab(AppDockTab.CLOUD_SPACE, caps)
        nav.setMasterOverlayOpen(AppDockTab.CLOUD_SPACE, true)
        assertTrue(nav.isMasterVisible(AppDockTab.CLOUD_SPACE, prefersOverlayMaster = true))
        assertTrue(nav.dispatchEscape(metrics = narrowRegular))
        assertFalse(nav.isMasterVisible(AppDockTab.CLOUD_SPACE, prefersOverlayMaster = true))
        assertFalse(nav.dispatchEscape(metrics = narrowRegular))
    }

    @Test
    fun cjkImeComposingGuardsRootEscapeFromClosingAnyDialogOrInspector() {
        val nav = AppNavigationState()
        val expanded = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(widthDp = 1280f, heightDp = 800f))
        val narrowRegular = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(widthDp = 660f, heightDp = 800f))

        nav.syncLayoutMode(isRegularShell = true, hasDraftContent = false)
        nav.openConversation("br_ime")
        nav.setMasterOverlayOpen(AppDockTab.MESSAGES, true)
        nav.pushWorkspaceOverlay(WorkspaceOverlayEntry.ToolSource("ts_ime", "tc_ime", "bash", status = ToolCallStatus.SUCCEEDED))
        var dialogOpen = true
        val unreg = nav.registerEscapeHandler(EscapePriority.ROOT_MODAL) {
            if (dialogOpen) { dialogOpen = false; true } else false
        }

        // During CJK IME composition, Esc returns false so focused IME cancels composition without closing anything.
        assertFalse(nav.dispatchEscape(metrics = expanded, isImeComposing = true))
        assertTrue(dialogOpen)
        assertFalse(nav.state.value.workspaceOverlays.isEmpty)
        assertTrue(nav.isMasterVisible(AppDockTab.MESSAGES, prefersOverlayMaster = true))

        // Once composition finishes, layers unwind cleanly in priority order.
        assertTrue(nav.dispatchEscape(metrics = expanded, isImeComposing = false))
        assertFalse(dialogOpen)
        assertTrue(nav.dispatchEscape(metrics = expanded, isImeComposing = false))
        assertTrue(nav.state.value.workspaceOverlays.isEmpty)
        assertFalse(nav.dispatchEscape(metrics = narrowRegular, isImeComposing = true))
        assertTrue(nav.isMasterVisible(AppDockTab.MESSAGES, prefersOverlayMaster = true))
        assertTrue(nav.dispatchEscape(metrics = narrowRegular, isImeComposing = false))
        assertFalse(nav.isMasterVisible(AppDockTab.MESSAGES, prefersOverlayMaster = true))
        unreg()
    }

    @Test
    fun perTabMasterCollapseUpdatesDockedInspectorEligibilityAndOverlayMasterClampsBeforeHinge() {
        val nav = AppNavigationState()
        val caps = DeploymentCapabilities(cloudSpace = true, sandboxes = listOf("docker"))
        val expanded = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(widthDp = 1040f, heightDp = 800f))

        nav.syncLayoutMode(isRegularShell = true, hasDraftContent = false)
        nav.selectTab(AppDockTab.CLOUD_SPACE, caps)
        nav.pushWorkspaceOverlay(WorkspaceOverlayEntry.FilePreview("fp_collapse", "guide.md", "/guide.md", FilePreviewSource.CLOUD_SPACE))

        // At 1040dp with Cloud Space master docked (284dp), detail width < 760dp so preview is full-screen.
        val dockedMasterPres = resolveWorkspaceOverlayPresentation(expanded, nav.state.value)
        assertFalse(dockedMasterPres.isInspectorDocked)

        // Collapsing Cloud Space master frees 296dp so the trailing inspector docks immediately.
        nav.toggleMaster(AppDockTab.CLOUD_SPACE, prefersOverlayMaster = false)
        assertFalse(nav.isMasterVisible(AppDockTab.CLOUD_SPACE, prefersOverlayMaster = false))
        assertTrue(nav.isMasterVisible(AppDockTab.MESSAGES, prefersOverlayMaster = false))
        val collapsedMasterPres = resolveWorkspaceOverlayPresentation(expanded, nav.state.value)
        assertTrue(collapsedMasterPres.isInspectorDocked)
        assertNotNull(collapsedMasterPres.dockedOverlay)

        // <700dp foldable with vertical occluding hinge (unsnapped) clamps overlay master before hinge in LTR and RTL.
        val ltrFold = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(660f, 800f, folds = listOf(AdaptiveFoldFeature(AdaptiveRect(200f, 0f, 220f, 800f), HingeOrientation.VERTICAL, HingeState.HALF_OPENED, true, true)), isRtl = false),
        )
        assertTrue(ltrFold.prefersOverlayMasterWhenExpanded)
        assertEquals(192f, ltrFold.overlayMasterWidthDp(), 0.01f)

        val rtlFold = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(660f, 800f, folds = listOf(AdaptiveFoldFeature(AdaptiveRect(440f, 0f, 460f, 800f), HingeOrientation.VERTICAL, HingeState.HALF_OPENED, true, true)), isRtl = true),
        )
        assertTrue(rtlFold.prefersOverlayMasterWhenExpanded)
        assertEquals(192f, rtlFold.overlayMasterWidthDp(), 0.01f)
    }

    @Test
    fun oneShotSearchFocusConsumesCleanlyAndDoesNotReplayOnRemount() {
        val nav = AppNavigationState()
        assertEquals(0L, nav.state.value.pendingFocusSearchSeq)

        nav.requestSearchFocus()
        assertEquals(1L, nav.state.value.focusSearchSeq)
        assertEquals(1L, nav.state.value.pendingFocusSearchSeq)
        assertTrue(nav.consumeFocusSearch(1L))
        assertEquals(0L, nav.state.value.pendingFocusSearchSeq)
        assertFalse(nav.consumeFocusSearch(1L))

        nav.requestSearchFocus()
        assertEquals(2L, nav.state.value.pendingFocusSearchSeq)
        nav.setMasterCollapsed(AppDockTab.MESSAGES, true)
        assertEquals(0L, nav.state.value.pendingFocusSearchSeq)
    }

    @Test
    fun perTabOverlaysAndOverlayMasterStateSurviveTabSwitchesAndPruneStaleEnvironmentPreviews() {
        val nav = AppNavigationState()
        val caps = DeploymentCapabilities(cloudSpace = true, sandboxes = listOf("docker"))
        val expanded = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(widthDp = 1280f, heightDp = 800f))
        val narrowRegular = AdaptiveLayoutCalculator.resolve(AdaptiveLayoutInput(widthDp = 660f, heightDp = 800f))

        nav.syncLayoutMode(isRegularShell = true, hasDraftContent = false)
        nav.openConversation("br_1")
        nav.setMasterOverlayOpen(AppDockTab.MESSAGES, true)
        nav.pushWorkspaceOverlay(
            WorkspaceOverlayEntry.ToolSource(
                entryId = "ts_msg",
                toolCallId = "tc_1",
                toolName = "bash",
                status = ToolCallStatus.SUCCEEDED,
            ),
        )

        nav.selectTab(AppDockTab.ENVIRONMENTS, caps)
        nav.setMasterOverlayOpen(AppDockTab.ENVIRONMENTS, true)
        nav.pushWorkspaceOverlay(
            WorkspaceOverlayEntry.FilePreview(
                entryId = "fp_env1",
                fileName = "main.go",
                path = "/work/main.go",
                source = FilePreviewSource.ENVIRONMENT,
                environmentId = "env_1",
            ),
        )
        nav.pushWorkspaceOverlay(
            WorkspaceOverlayEntry.FilePreview(
                entryId = "fp_env2",
                fileName = "other.go",
                path = "/work/other.go",
                source = FilePreviewSource.ENVIRONMENT,
                environmentId = "env_2",
            ),
        )

        // Switching back to MESSAGES preserves both MESSAGES's overlay and overlayMasterOpenTabs.
        nav.selectTab(AppDockTab.MESSAGES, caps)
        assertEquals("ts_msg", nav.state.value.workspaceOverlays.top?.entryId)
        assertTrue(nav.isMasterVisible(AppDockTab.MESSAGES, prefersOverlayMaster = true))
        assertTrue(nav.isMasterVisible(AppDockTab.ENVIRONMENTS, prefersOverlayMaster = true))

        // Switching environment prunes stale ENVIRONMENT previews while preserving active env and chat overlays.
        assertTrue(nav.pruneEnvironmentOverlays("env_2"))
        assertEquals(listOf("fp_env2"), nav.state.value.workspaceOverlaysFor(AppDockTab.ENVIRONMENTS).entries.map { it.entryId })
        assertEquals("ts_msg", nav.state.value.workspaceOverlaysFor(AppDockTab.MESSAGES).top?.entryId)
        assertFalse(nav.pruneEnvironmentOverlays("env_2"))

        // Granular Escape priority order: FULL_SCREEN_OVERLAY (550) > OVERLAY_MASTER (300) > DOCKED_INSPECTOR (200) > SEARCH_OR_SELECTION (150).
        var searchCleared = false
        val unregSearch = nav.registerEscapeHandler(EscapePriority.SEARCH_OR_SELECTION, AppDockTab.MESSAGES) {
            if (!searchCleared) { searchCleared = true; true } else false
        }
        // On 1280dp expanded, docked inspector (200) closes before SEARCH_OR_SELECTION (150).
        assertTrue(nav.dispatchEscape(metrics = expanded))
        assertTrue(nav.state.value.workspaceOverlays.isEmpty)
        assertFalse(searchCleared)
        // On 660dp narrowRegular, OVERLAY_MASTER (300) closes before SEARCH_OR_SELECTION (150).
        assertTrue(nav.dispatchEscape(metrics = narrowRegular))
        assertFalse(nav.isMasterVisible(AppDockTab.MESSAGES, prefersOverlayMaster = true))
        assertFalse(searchCleared)
        // Next Escape reaches SEARCH_OR_SELECTION (150).
        assertTrue(nav.dispatchEscape(metrics = expanded))
        assertTrue(searchCleared)
        unregSearch()

        // FilePreviewStore retains scrollOffsetPx, showRawSource, image transform, and pdfPageIndex across docked <-> fullscreen,
        // and AppNavigationState cleanup callback clears viewportStates on pop/replace/clear/delete/prune.
        val previewStore = com.mochy.android.stores.FilePreviewStore(
            cloudSpaceBytesLoader = { null },
            environmentBytesLoader = { _, _ -> null },
            mediaBytesLoader = { null },
        )
        val cleanupNav = AppNavigationState().apply { setOnOverlayEntriesRemoved { previewStore.clearViewportStates(it) } }
        cleanupNav.pushWorkspaceOverlay(WorkspaceOverlayEntry.FilePreview("fp_img", "a.png", "/a.png", FilePreviewSource.CLOUD_SPACE), tab = AppDockTab.CLOUD_SPACE)
        cleanupNav.pushWorkspaceOverlay(WorkspaceOverlayEntry.ToolSource("ts_log", "tc_9", "bash"), tab = AppDockTab.MESSAGES)
        previewStore.updateViewportState(
            "fp_img", scrollOffsetPx = 420, showRawSource = true,
            imageScale = 2.5f, imageOffsetXPx = 30f, imageOffsetYPx = -15f,
            pdfPageIndex = 3, pdfScale = 2.2f, pdfOffsetXPx = 18f, pdfOffsetYPx = -24f,
        )
        previewStore.updateViewportState("ts_log", scrollOffsetPx = 180)
        assertEquals(2.5f, previewStore.viewportStateFor("fp_img").imageScale, 0.01f)
        assertEquals(3, previewStore.viewportStateFor("fp_img").pdfPageIndex)
        assertEquals(2.2f, previewStore.viewportStateFor("fp_img").pdfScale, 0.01f)
        assertEquals(18f, previewStore.viewportStateFor("fp_img").pdfOffsetXPx, 0.01f)
        assertEquals(-24f, previewStore.viewportStateFor("fp_img").pdfOffsetYPx, 0.01f)
        assertEquals(180, previewStore.viewportStateFor("ts_log").scrollOffsetPx)
        cleanupNav.popWorkspaceOverlay(AppDockTab.CLOUD_SPACE)
        cleanupNav.clearWorkspaceOverlays(AppDockTab.MESSAGES)
        assertEquals(1f, previewStore.viewportStateFor("fp_img").imageScale, 0.01f)
        assertEquals(1f, previewStore.viewportStateFor("fp_img").pdfScale, 0.01f)
        assertEquals(0, previewStore.viewportStateFor("fp_img").pdfPageIndex)
        assertEquals(0, previewStore.viewportStateFor("ts_log").scrollOffsetPx)
        previewStore.close()

        // PDF pan offset scales proportionally on viewport resize and clamps within bounds without drift.
        val scaledPdf = clampPdfPanOffsetOnResize(Offset(200f, 250f), zoom = 2f, previousSize = IntSize(800, 1000), newSize = IntSize(400, 500))
        assertEquals(100f, scaledPdf.x, 0.01f); assertEquals(125f, scaledPdf.y, 0.01f)
        val remountClamped = clampPdfPanOffsetOnResize(Offset(350f, -400f), zoom = 2f, previousSize = IntSize.Zero, newSize = IntSize(400, 500))
        assertEquals(200f, remountClamped.x, 0.01f); assertEquals(-250f, remountClamped.y, 0.01f)
        assertEquals(Offset.Zero, clampPdfPanOffsetOnResize(Offset(50f, 50f), zoom = 1f, previousSize = IntSize(400, 500), newSize = IntSize(200, 250)))

        // overlayMasterOpenTabs survives Compact round-trips (650 -> 550 -> 650) until explicit close/reset.
        nav.setMasterOverlayOpen(AppDockTab.MESSAGES, true)
        nav.syncLayoutMode(isRegularShell = false, hasDraftContent = false)
        nav.syncLayoutMode(isRegularShell = true, hasDraftContent = false)
        assertTrue(nav.isMasterVisible(AppDockTab.MESSAGES, prefersOverlayMaster = true))
        nav.setMasterOverlayOpen(AppDockTab.MESSAGES, false)
        assertFalse(nav.isMasterVisible(AppDockTab.MESSAGES, prefersOverlayMaster = true))
    }

    @Test
    fun draftStoreKeepsScrollSnapshotsOffStateFlowPreservesForkKeySaveAgentAndRecallsQueuedInput() {
        val scopeA = ServerIdentityScope(serverId = "srv_1", userSub = "u_1")
        val scopeB = ServerIdentityScope(serverId = "srv_1", userSub = "u_2")
        val store = DraftStore(DraftPersistence(FakeSharedPreferences()))

        store.loadDraft(scopeA, NEW_CONVERSATION_DRAFT_KEY)
        store.setWorkMode(WorkMode.CHAT)
        store.setLockEnv(true)
        val forkDraft = PendingForkDraft(
            targetBranchId = "br_1",
            parentNodeId = "n_4",
            parentNo = 4L,
            text = "edited fork",
            titleOverride = "从节点分叉",
        )
        assertTrue(forkDraft.idempotencyKey.isNotBlank())
        store.setPendingFork(forkDraft)
        store.setPendingSaveAgentDraft(PendingSaveAgentDraft(name = "Reviewer", description = "PR helper", systemPrompt = "Be strict"))

        val stateBeforeScroll = store.state.value
        val scroll = BranchScrollSnapshot(
            firstVisibleItemIndex = 12,
            firstVisibleItemScrollOffset = 48,
            isFollowingBottom = false,
            unreadWhileDetached = 3,
            hasInitializedPosition = true,
            lastObservedTailMessageId = "msg-tail-9",
        )
        store.updateScrollSnapshot(NEW_CONVERSATION_DRAFT_KEY, scroll)
        assertTrue(store.state.value === stateBeforeScroll)
        assertEquals(scroll, store.scrollSnapshotFor(NEW_CONVERSATION_DRAFT_KEY))

        // Queued turn recall prepends recalled text and attachments onto existing draft cleanly.
        store.updateText("existing draft")
        store.addAttachment(DraftAttachment(id = "att-existing", name = "b.png", mimeType = "image/png", sizeBytes = 20L))
        store.restoreQueuedInput(
            text = "recalled turn",
            attachments = listOf(DraftAttachment(id = "att-recalled", name = "a.png", mimeType = "image/png", sizeBytes = 10L)),
        )
        assertEquals("recalled turn\nexisting draft", store.state.value.text)
        assertEquals(listOf("att-recalled", "att-existing"), store.state.value.attachments.map { it.id })

        // Switching to another branch and back restores all continuity fields.
        store.loadDraft(scopeA, "br_other")
        assertNull(store.state.value.workMode)
        assertFalse(store.state.value.lockEnv)
        assertNull(store.state.value.pendingFork)
        assertNull(store.state.value.pendingSaveAgentDraft)

        store.loadDraft(scopeA, NEW_CONVERSATION_DRAFT_KEY)
        assertEquals(WorkMode.CHAT, store.state.value.workMode)
        assertTrue(store.state.value.lockEnv)
        assertEquals(forkDraft.idempotencyKey, store.state.value.pendingFork?.idempotencyKey)
        assertEquals("Reviewer", store.state.value.pendingSaveAgentDraft?.name)
        assertEquals(scroll, store.scrollSnapshotFor(NEW_CONVERSATION_DRAFT_KEY))

        // Adopting new draft onto created branch migrates workMode, lockEnv, and scroll snapshot.
        store.adoptNewDraftToBranch(scopeA, "br_created")
        assertEquals("br_created", store.state.value.activeBranchKey)
        assertEquals(WorkMode.CHAT, store.state.value.workMode)
        assertTrue(store.state.value.lockEnv)
        assertEquals(scroll, store.scrollSnapshotFor("br_created"))

        // Per-branch share selection, export dark theme, store-hosted shareExportState, imageGenParams, and stale cleanup.
        val customImgParams = ImageGenParams(aspectRatio = "16:9", resolution = "2K")
        store.setImageGenParams(customImgParams)
        store.enterShareSelection(setOf("m1", "m2"))
        store.setShareExportOpen(true)
        store.setShareExportDarkTheme(true)
        store.updateShareExportState(scopeA, "br_created") {
            ShareExportState(renderKey = "rk-1", exportedJpegBytes = byteArrayOf(1, 2, 3), widthPx = 720, heightPx = 1280, isRendering = false, saveResultMessage = "已保存到系统相册")
        }
        store.includeShareMessagesIfActive("br_created", listOf("m3"))
        assertTrue(store.state.value.shareSelectionMode && store.state.value.isShareExportOpen)
        assertEquals(true, store.state.value.shareExportDarkTheme)
        assertEquals("rk-1", store.state.value.shareExportState.renderKey)
        assertEquals(customImgParams, store.state.value.imageGenParams)
        assertEquals(setOf("m1", "m2", "m3"), store.state.value.selectedShareMessageIds)
        val forkWithAtt = PendingForkDraft(
            targetBranchId = "br_created", parentNo = 2L, text = "edit",
            attachments = listOf(DraftAttachment("att-1", "a.png", "image/png", remoteRef = "u/a.png")),
        )
        store.setPendingFork(forkWithAtt); store.removePendingForkAttachment("att-1")
        assertTrue(store.state.value.pendingFork?.attachments.orEmpty().isEmpty())
        val updatedRev = store.state.value.pendingFork!!.revision
        val saveDraft = PendingSaveAgentDraft(name = "AgentX", isSubmitting = true)
        store.setPendingSaveAgentDraft(saveDraft)

        // Switching to br_other isolates imageGenParams and shareExportState and lets Stale(admitted) clear br_created's fork.
        store.loadDraft(scopeA, "br_other")
        assertFalse(store.state.value.shareSelectionMode)
        assertEquals(ImageGenParams(), store.state.value.imageGenParams)
        assertNull(store.state.value.shareExportState.exportedJpegBytes)
        assertTrue(store.clearPendingForkIfMatching(scopeA, "br_created", forkWithAtt.draftInstanceId, updatedRev))
        assertTrue(store.updatePendingSaveAgentDraftById(scopeA, "br_created", saveDraft.draftInstanceId) { null })
        store.loadDraft(scopeA, "br_created")
        assertNull(store.state.value.pendingFork); assertNull(store.state.value.pendingSaveAgentDraft)
        assertTrue(store.state.value.shareSelectionMode && store.state.value.isShareExportOpen)
        assertEquals(customImgParams, store.state.value.imageGenParams)
        assertTrue(byteArrayOf(1, 2, 3).contentEquals(store.state.value.shareExportState.exportedJpegBytes))
        store.exitShareSelection()
        assertNull(store.state.value.shareExportState.exportedJpegBytes)

        // Switching scope clears continuity so it never leaks to another account.
        store.resetForScope(scopeB)
        assertNull(store.state.value.workMode); assertFalse(store.state.value.lockEnv)
        assertEquals(ImageGenParams(), store.state.value.imageGenParams)
        assertNull(store.state.value.pendingFork); assertNull(store.state.value.pendingSaveAgentDraft)
        assertEquals(BranchScrollSnapshot(), store.scrollSnapshotFor("br_created"))
        store.close()
    }
}
