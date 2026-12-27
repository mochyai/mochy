import MochyCore
import SwiftUI

/// Inner overlays seated beneath `ChatHeaderOverlayHost` (`ConversationMapView` at `zIndex 35`
/// and `SessionPanelView` popover `.tiles` mode at `zIndex 40` so header islands stay above both).
struct ChatInnerOverlayStackView: View {
    @Bindable var coordinator: ChatViewCoordinator
    let canShare: Bool
    let isWideViewport: Bool

    let onSwitchBranch: (String) -> Void
    let onForkFromUserNode: (ConversationMapNode) -> Void
    let onRetryAssistantNode: (ConversationMapNode, Int64?) -> Void
    let onShare: () -> Void
    let onManage: () -> Void
    let onOpenFile: (PreviewFile) -> Void

    @Environment(PreferencesStore.self) private var preferencesStore

    var body: some View {
        ZStack {
            if coordinator.mapController.isOpen {
                ConversationMapView(
                    controller: coordinator.mapController,
                    onSwitchBranch: onSwitchBranch,
                    onOpenEntryView: { coordinator.entryViewNode = $0 },
                    onForkFromUserNode: onForkFromUserNode,
                    onRetryAssistantNode: onRetryAssistantNode
                )
                .zIndex(35)
                .transition(.opacity)
            }

            if coordinator.sessionPanelOpen,
               preferencesStore.sessionPanelLayout != .drawer {
                ChatSessionPanelOverlayHost(
                    coordinator: coordinator,
                    canShare: canShare,
                    isWideViewport: isWideViewport,
                    onSwitchBranch: onSwitchBranch,
                    onShare: onShare,
                    onManage: onManage,
                    onOpenFile: onOpenFile
                )
                .zIndex(40)
                .transition(.opacity)
            }
        }
    }
}

/// Outer Layer-3 full-screen overlays painted ABOVE BOTH `ChatHeaderOverlayHost` and
/// `ChatBottomDockHost` (`SessionPanelView` `.drawer` mode, `SaveAgentDialogView`,
/// `FilePreviewPaneView`, `ToolSourcePaneView`).
struct ChatFullScreenOverlayStackView: View {
    @Bindable var coordinator: ChatViewCoordinator
    let canShare: Bool
    var isInspectorDocked: Bool = false

    let onSwitchBranch: (String) -> Void
    let onShare: () -> Void
    let onManage: () -> Void
    let onOpenFile: (PreviewFile) -> Void
    let onOpenPreviewDestination: (PreviewDestinationTarget) -> Void
    let onQuoteFromPreview: (String) -> Void

    @Environment(PreferencesStore.self) private var preferencesStore
    @Environment(AppNavigationRouter.self) private var router: AppNavigationRouter?

    var body: some View {
        ZStack {
            if coordinator.sessionPanelOpen,
               preferencesStore.sessionPanelLayout == .drawer {
                ChatSessionPanelOverlayHost(
                    coordinator: coordinator,
                    canShare: canShare,
                    isWideViewport: coordinator.isWideViewport,
                    onSwitchBranch: onSwitchBranch,
                    onShare: onShare,
                    onManage: onManage,
                    onOpenFile: onOpenFile
                )
                .zIndex(48)
                .transition(.opacity)
            }

            if let draft = coordinator.activeSaveAgentDraft(continuity: router?.chatContinuity) {
                SaveAgentDialogView(
                    draft: draft,
                    onUpdateDraft: { updated in
                        coordinator.updateSaveAgentDraft(updated, continuity: router?.chatContinuity)
                    },
                    onDismiss: { sessionId in
                        coordinator.dismissSaveAgentDialog(ifMatching: sessionId, continuity: router?.chatContinuity)
                    },
                    onSaved: { sessionId, saved in
                        let matched = coordinator.activeSaveAgentDraft(continuity: router?.chatContinuity)?.sessionId == sessionId
                        coordinator.dismissSaveAgentDialog(ifMatching: sessionId, continuity: router?.chatContinuity)
                        if matched {
                            coordinator.showTransientNotice(kind: .success, message: "已保存 Agent「\(saved.name)」")
                        }
                    }
                )
                .id(draft.sessionId)
                .zIndex(50)
                .transition(.opacity)
            }

            if !isInspectorDocked {
                let z: Double = if case .toolSource = router?.chatInspector { 60 } else { 55 }
                ChatInspectorContentView(
                    isDocked: false,
                    allowHeaderDrag: true,
                    onSwitchBranch: onSwitchBranch,
                    onOpenPreviewDestination: onOpenPreviewDestination,
                    onQuoteFromPreview: onQuoteFromPreview
                )
                .zIndex(z)
            }
        }
    }
}

/// Layer 2 top header island host bridging `ChatViewCoordinator` state to `ChatHeaderIslandsView`.
struct ChatHeaderOverlayHost: View {
    @Bindable var coordinator: ChatViewCoordinator
    let hasConversation: Bool
    let title: String
    let avatars: [AvatarEntry]
    let paneWidth: CGFloat
    let isWideViewport: Bool
    let parentBranchInfo: (branchId: String, label: String)?
    let showMapButton: Bool
    var showMasterToggle: Bool = false
    let isOffline: Bool
    let onNavigateBranch: (String) -> Void
    let onBack: () -> Void

    @Environment(ChatSessionStore.self) private var chat
    @Environment(ConversationListStore.self) private var listStore
    @Environment(EnvironmentsStore.self) private var environmentsStore
    @Environment(CapabilitiesStore.self) private var capabilitiesStore
    @Environment(ResponderStore.self) private var responderStore
    @Environment(SettingsAdminStore.self) private var settingsAdminStore
    @Environment(TactileEngine.self) private var tactile
    @Environment(AppNavigationRouter.self) private var router: AppNavigationRouter?
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        let notice = coordinator.activeNotice(
            chat: chat, responder: responderStore, admin: settingsAdminStore,
            capabilities: capabilitiesStore, isOffline: isOffline
        )
        ChatHeaderIslandsView(
            hasConversation: hasConversation, title: title, avatars: avatars,
            isStreaming: chat.isStreaming, paneWidth: paneWidth, isWideViewport: isWideViewport,
            parentBranchLabel: parentBranchInfo?.label,
            onOpenParentBranch: parentBranchInfo.map { info in
                { tactile.branchSwitchTick(); onNavigateBranch(info.branchId) }
            },
            showMapButton: showMapButton,
            isMapOpen: coordinator.mapController.isOpen,
            isMapLoading: coordinator.mapController.isLoading,
            onToggleMap: {
                tactile.modeToggle()
                coordinator.closeSessionPanel()
                Task {
                    await coordinator.mapController.toggle(
                        chat: chat, listStore: listStore, viewportSize: coordinator.effectiveChatPaneSize
                    )
                }
            },
            isSessionPanelOpen: coordinator.sessionPanelOpen,
            isEnvLocked: coordinator.sessionPanel.isEnvLocked(branchId: chat.activeBranchId),
            envFocusName: coordinator.sessionPanel.focusLabel(environments: environmentsStore, branchId: chat.activeBranchId),
            mountedComputer: coordinator.sessionPanel.mountedComputerBadge(
                environments: environmentsStore, capabilities: capabilitiesStore, branchId: chat.activeBranchId
            ),
            runningResourceCount: coordinator.sessionPanel.resourceLists(listStore: listStore).running.count,
            onToggleSessionPanel: {
                coordinator.toggleSessionPanel(
                    chat: chat, environments: environmentsStore, capabilities: capabilitiesStore,
                    responder: responderStore, admin: settingsAdminStore, tactile: tactile
                )
            },
            isSharePreviewOpen: coordinator.showSharePreview,
            onExitSharePreview: { tactile.modeToggle(); coordinator.exitSharePreview() },
            activeNotice: notice,
            onTapNotice: notice?.isRetryable == true ? {
                Task {
                    await coordinator.mapController.open(
                        chat: chat, listStore: listStore, viewportSize: coordinator.effectiveChatPaneSize
                    )
                }
            } : nil,
            onBack: onBack,
            showMasterToggle: showMasterToggle,
            onToggleSidebar: { router?.toggleRegularMaster(for: .chat, reduceMotion: reduceMotion) }
        )
    }
}

/// Layer 2 bottom dock inset hosting `ChatEntryViewBanner`, `InboxQueueStripView`, and `ComposerBarView`.
struct ChatBottomDockHost: View {
    @Bindable var coordinator: ChatViewCoordinator
    var isInspectorDocked: Bool = false
    var isTabletopSplit: Bool = false
    let onCancelEdit: () -> Void
    let onSubmitEdit: (ChatMessageItem, String, [MessageAttachment]) async -> Bool
    let onOpenSettings: (String) -> Void

    @Environment(ChatSessionStore.self) private var chat
    @Environment(ConversationListStore.self) private var listStore
    @Environment(EnvironmentsStore.self) private var environmentsStore
    @Environment(CapabilitiesStore.self) private var capabilitiesStore
    @Environment(ResponderStore.self) private var responderStore
    @Environment(SettingsAdminStore.self) private var settingsAdminStore
    @Environment(ComposerMediaCoordinator.self) private var mediaCoordinator
    @Environment(TactileEngine.self) private var tactile
    @Environment(AppNavigationRouter.self) private var router: AppNavigationRouter?
    @Environment(\.mochyAdaptiveMetrics) private var adaptiveMetrics
    @Environment(\.mochyRegularBottomSafeInset) private var regularBottomSafeInset

    var body: some View {
        let hidingForFullScreen = !isInspectorDocked && router?.chatInspector != nil
        if !coordinator.mapController.isOpen && !coordinator.showSharePreview && !hidingForFullScreen {
            let runningCount = coordinator.sessionPanel.resourceLists(listStore: listStore).running.count
            let hasComposerAux = ComposerAuxContentView.hasContent(
                editingMessage: coordinator.editingMessage,
                editBranchKey: coordinator.editBranchKey,
                activeBranchId: chat.activeBranchId,
                mediaCoordinator: mediaCoordinator
            )
            let hasAuxiliaryOverlays = ChatViewHelpers.hasTabletopAuxiliaryContent(
                hasEntryView: coordinator.entryViewNode != nil,
                hasInboxItems: !chat.inboxItems.isEmpty,
                isTabletopSplit: isTabletopSplit,
                hasComposerAux: hasComposerAux
            )
            VStack(spacing: 0) {
                if isTabletopSplit {
                    if hasAuxiliaryOverlays {
                        ScrollView(.vertical, showsIndicators: false) {
                            dockAuxiliaryOverlays
                        }
                        .defaultScrollAnchor(.bottom)
                        .scrollBounceBehavior(.basedOnSize)
                        .frame(maxHeight: .infinity, alignment: .bottom)
                    }
                } else if hasAuxiliaryOverlays {
                    dockAuxiliaryOverlays
                }

                ComposerBarView(
                    coordinator: coordinator,
                    editingMessage: coordinator.editingMessage,
                    editText: $coordinator.editText,
                    isCompacting: coordinator.sessionPanel.isCompacting,
                    hasRunningBackgroundTasks: runningCount > 0,
                    scrollDismissToken: coordinator.scrollDismissToken,
                    isTabletopSplit: isTabletopSplit,
                    onCancelEdit: onCancelEdit,
                    onSubmitEdit: onSubmitEdit,
                    onTapContextUsage: {
                        coordinator.toggleSessionPanel(
                            chat: chat, environments: environmentsStore, capabilities: capabilitiesStore,
                            responder: responderStore, admin: settingsAdminStore, tactile: tactile
                        )
                    },
                    onOpenSettings: onOpenSettings
                )
                .layoutPriority(1)
            }
            .padding(.bottom, adaptiveMetrics.isRegularShell ? regularBottomSafeInset : 0)
        }
    }

    private var dockAuxiliaryOverlays: some View {
        VStack(spacing: 0) {
            if let entryNode = coordinator.entryViewNode {
                ChatEntryViewBanner(previewText: entryNode.summary) {
                    tactile.branchSwitchTick()
                    coordinator.entryViewNode = nil
                }
            }
            if !chat.inboxItems.isEmpty {
                InboxQueueStripView(
                    items: chat.inboxItems,
                    recallingItemIds: chat.recallingItemIds,
                    isTabletopSplit: isTabletopSplit,
                    onToggleRunEnd: { id, runEnd in
                        tactile.branchSwitchTick()
                        Task { await chat.toggleQueuedItemDelivery(itemId: id, runEnd: runEnd) }
                    },
                    onSendNow: { id in
                        tactile.sendLanding()
                        Task { await chat.sendQueuedNow(itemId: id) }
                    },
                    onWithdraw: { id in
                        guard !chat.recallingItemIds.contains(id) else { return }
                        tactile.branchSwitchTick()
                        let capturedAccountKey = mediaCoordinator.currentAccountKey
                        let capturedBranchId = chat.inboxItems.first(where: { $0.item == id })
                            .flatMap { $0.branchId.isEmpty ? nil : $0.branchId } ?? chat.activeBranchId
                        Task {
                            guard let recalled = await chat.withdrawQueued(itemId: id),
                                  mediaCoordinator.currentAccountKey == capturedAccountKey else { return }
                            if !recalled.images.isEmpty {
                                let targetBranch = recalled.branchId.isEmpty ? capturedBranchId : recalled.branchId
                                mediaCoordinator.restoreQueuedAttachments(recalled.images, forBranchId: targetBranch)
                            }
                        }
                    }
                )
            }
            if isTabletopSplit {
                ComposerAuxContentView(
                    editingMessage: coordinator.editingMessage,
                    editBranchKey: coordinator.editBranchKey,
                    activeBranchId: chat.activeBranchId,
                    spacing: 6,
                    onCancelEdit: onCancelEdit
                )
                .frame(maxWidth: adaptiveMetrics.chatReadingMaxWidth)
                .padding(.horizontal, 12)
                .padding(.bottom, 4)
            }
        }
    }
}

/// Shared host constructing `SessionPanelContext` for both `.tiles` and `.drawer` overlays.
private struct ChatSessionPanelOverlayHost: View {
    @Bindable var coordinator: ChatViewCoordinator
    let canShare: Bool
    let isWideViewport: Bool
    let onSwitchBranch: (String) -> Void
    let onShare: () -> Void
    let onManage: () -> Void
    let onOpenFile: (PreviewFile) -> Void

    @Environment(ChatSessionStore.self) private var chat
    @Environment(ResponderStore.self) private var responder
    @Environment(SettingsAdminStore.self) private var settingsAdminStore
    @Environment(TactileEngine.self) private var tactile
    @Environment(AppNavigationRouter.self) private var router: AppNavigationRouter?

    var body: some View {
        SessionPanelView(
            context: SessionPanelContext(
                controller: coordinator.sessionPanel,
                branchId: chat.activeBranchId,
                treeId: chat.activeTreeId,
                messages: chat.messages,
                canShare: canShare,
                isWideViewport: isWideViewport,
                onClose: { coordinator.closeSessionPanel() },
                onShare: onShare,
                onOpenSaveDialog: {
                    coordinator.closeSessionPanel()
                    coordinator.openSaveAgentDialog(
                        branchId: chat.activeBranchId,
                        preset: responder.selectedPreset,
                        managedAgents: settingsAdminStore.agents,
                        responder: responder,
                        continuity: router?.chatContinuity
                    )
                },
                onManage: onManage,
                onCompact: {
                    coordinator.handleCompactContext(chat: chat, responder: responder, tactile: tactile)
                },
                onOpenSubagent: {
                    coordinator.closeSessionPanel()
                    onSwitchBranch($0)
                },
                onOpenFile: onOpenFile
            )
        )
    }
}
