import MochyCore
import SwiftUI

struct ChatView: View {
    let initialBranchId: String?

    var showMasterToggle: Bool = false
    var onOpenSettingsSection: ((String) -> Void)? = nil
    var onNavigateBranch: ((String) -> Void)? = nil

    @Environment(ChatSessionStore.self) var chat
    @Environment(ConversationListStore.self) var listStore
    @Environment(ResponderStore.self) var responder
    @Environment(PreferencesStore.self) var preferencesStore
    @Environment(EnvironmentsStore.self) var environmentsStore
    @Environment(CapabilitiesStore.self) var capabilitiesStore
    @Environment(SettingsAdminStore.self) var settingsAdminStore
    @Environment(FilePreviewStore.self) var filePreviewStore
    @Environment(ComposerMediaCoordinator.self) var mediaCoordinator
    @Environment(AppDeviceController.self) var deviceController
    @Environment(TactileEngine.self) var tactile
    @Environment(AmbientSoundEngine.self) var sound
    @Environment(\.mochyTokens) var tokens
    @Environment(\.mochyAdaptiveMetrics) var adaptiveMetrics
    @Environment(\.mochyRegularBottomSafeInset) var regularBottomSafeInset
    @Environment(\.mochySupportsDockedInspector) var supportsDockedInspector
    @Environment(\.layoutDirection) var layoutDirection
    @Environment(\.dismiss) var dismiss
    @Environment(\.accessibilityReduceMotion) var reduceMotion
    @Environment(AppNavigationRouter.self) var router: AppNavigationRouter?

    @State var isNearBottom = true
    @State var userScrolledUp = false
    @State var unreadWhileScrolledUp = 0
    @State var completedWhileScrolledUp = false
    @State var liveAnimatedMessageIds: Set<String> = []
    @State var hasSettledInitialLoad = false
    @State var wasWatchingRun = false
    @State var scrollToBottomToken = 0
    @State var coordinator = ChatViewCoordinator()

    let bottomAnchorId = "chat-bottom-anchor"
    private var isOffline: Bool { deviceController.isOffline }
    private var hasConversation: Bool { chat.activeBranchId != nil || !chat.messages.isEmpty }
    private var visibleMessages: [ChatMessageItem] { chat.messages.filter { !$0.isHidden || $0.isNotice } }

    private var activeSummary: ConversationSummary? {
        guard let branchId = chat.activeBranchId else { return nil }
        return listStore.allBranches.first(where: { $0.branchId == branchId })
    }

    private var navigationTitleText: String {
        if let summary = activeSummary, !summary.title.isEmpty { return summary.title }
        return "新对话"
    }

    private var headerAvatars: [AvatarEntry] {
        ChatViewHelpers.resolveHeaderAvatars(summary: activeSummary, messages: chat.messages, responder: responder)
    }

    private var parentBranchInfo: (branchId: String, label: String)? {
        SubagentParentResolver.resolve(
            summary: activeSummary,
            allConversations: listStore.allBranches
        )
    }

    private var showMapButton: Bool {
        chat.activeBranchId != nil && (!visibleMessages.isEmpty || !coordinator.mapController.rawMessages.isEmpty)
    }

    private var activeDraftRouteHint: String? {
        guard !chat.draftText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty,
              let hint = responder.draftRouteHint, !hint.isEmpty else {
            return nil
        }
        return hint
    }

    private var transcriptExtraTopClearance: CGFloat {
        var extra: CGFloat = 0
        if parentBranchInfo != nil { extra += 8 }
        if coordinator.activeNotice(
            chat: chat,
            responder: responder,
            admin: settingsAdminStore,
            capabilities: capabilitiesStore,
            isOffline: isOffline
        ) != nil { extra += 44 }
        return extra
    }

    private var hasOpenInspector: Bool {
        router?.chatInspector != nil
    }

    private var canDockInspector: Bool {
        adaptiveMetrics.isRegularShell && supportsDockedInspector
    }

    private var compactVerticalAvoidance: AdaptiveHorizontalClearInset {
        guard !adaptiveMetrics.isRegularShell else { return .zero }
        let frame = coordinator.chatPaneGlobalFrame
        let startX: Double
        let endX: Double
        if frame.width > 0 {
            startX = Double(frame.minX)
            endX = Double(frame.maxX)
        } else {
            let span = adaptiveMetrics.detailPanePhysicalBounds(masterDocked: false)
            startX = span.left
            endX = span.right
        }
        return adaptiveMetrics.resolveVerticalHingeAvoidanceInsets(
            paneStartInWindow: startX,
            paneEndInWindow: endX,
            includeDivision: true,
            isRTL: layoutDirection == .rightToLeft
        )
    }

    private var chatPaneWidth: CGFloat {
        max(0, coordinator.viewportSize.width - CGFloat(compactVerticalAvoidance.start + compactVerticalAvoidance.end))
    }

    private var isWideChatPane: Bool { chatPaneWidth >= 600 }

    private var tabletopLayout: TabletopSplitLayout? {
        guard !coordinator.mapController.isOpen && !coordinator.showSharePreview else { return nil }
        return ChatViewHelpers.resolveTabletopLayout(
            metrics: adaptiveMetrics,
            paneSize: CGSize(width: chatPaneWidth, height: coordinator.viewportSize.height),
            paneGlobalFrame: coordinator.chatPaneGlobalFrame,
            bottomSafeInset: adaptiveMetrics.isRegularShell ? regularBottomSafeInset : 0
        )
    }

    var body: some View {
        ZStack {
            if !adaptiveMetrics.isRegularShell {
                MochyWindowCanvas().ignoresSafeArea()
            }
            chatPaneColumn
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
        .background {
            GeometryReader { geo in
                Color.clear
                    .onAppear { coordinator.viewportSize = geo.size }
                    .onChange(of: geo.size) { _, newSize in coordinator.viewportSize = newSize }
            }
        }
        .overlay {
            ChatFullScreenOverlayStackView(
                coordinator: coordinator,
                canShare: !visibleMessages.isEmpty,
                isInspectorDocked: canDockInspector,
                onSwitchBranch: { navigateToBranch($0) },
                onShare: {
                    coordinator.enterSharePreview(isDark: tokens.isDark, visibleMessages: visibleMessages)
                },
                onManage: { handleManageSettings() },
                onOpenFile: { handleOpenFile($0) },
                onOpenPreviewDestination: { handleOpenPreviewDestination($0) },
                onQuoteFromPreview: { handleQuoteFromPreview($0) }
            )
        }
        .toolbar(.hidden, for: .navigationBar)
        .toolbar(adaptiveMetrics.isRegularShell ? .automatic : .hidden, for: .tabBar)
        .background(
            InteractivePopGestureEnabler(
                isEnabled: !coordinator.hasBlockingFullScreenOverlay(
                    sessionPanelLayout: preferencesStore.sessionPanelLayout,
                    hasOpenInspector: hasOpenInspector,
                    showingSaveAgentDialog: coordinator.activeSaveAgentDraft(continuity: router?.chatContinuity) != nil
                )
            )
        )
        .animation(reduceMotion ? nil : MochyMotion.layout, value: canDockInspector && hasOpenInspector)
        .task(id: initialBranchId) { await handleBranchLoad() }
        .onAppear {
            coordinator.isTearingDown = false
            restoreContinuityIfSameLoadedBranch()
            registerEscapeHandlers()
        }
        .onDisappear {
            syncScrollCountersToContinuity()
            syncEditStateToContinuity()
            syncMapStateToContinuity()
            syncShareStateToContinuity()
            unregisterEscapeHandlers()
            coordinator.cleanup()
        }
        .onChange(of: router?.scopeResetToken ?? 0) { _, _ in
            coordinator.resetForBranchSwitch(
                continuity: router?.chatContinuity,
                mediaCoordinator: mediaCoordinator
            )
        }
        .modifier(chatContinuityObserverModifier)
        .onChange(of: chat.activeBranchId) { oldBranch, newBranch in
            handleActiveBranchIdChange(old: oldBranch, new: newBranch)
        }
        .onChange(of: chat.messages.count) { oldCount, newCount in
            handleMessageCountChange(old: oldCount, new: newCount)
        }
        .onChange(of: chat.isStreaming) { oldValue, newValue in
            handleRunStateTransition(wasRunning: oldValue, isRunning: newValue)
            if coordinator.mapController.isOpen {
                coordinator.mapController.notifyActivityChanged(chat: chat, listStore: listStore)
            }
        }
        .onChange(of: activeTreeActivitySignature) { _, newSignature in
            if coordinator.mapController.isOpen && !newSignature.isEmpty {
                coordinator.mapController.notifyActivityChanged(chat: chat, listStore: listStore)
            }
        }
        .onChange(of: chat.pendingQuestions.count) { oldCount, newCount in
            if newCount > oldCount { tactile.questionNudge() }
        }
        .onChange(of: chat.liveEnvironmentFocusSeq) { _, _ in
            coordinator.sessionPanel.applyLiveEnvironmentFocus(
                chat.liveEnvironmentFocus, branchId: chat.activeBranchId,
                chat: chat, environments: environmentsStore
            )
        }
    }

    // MARK: - Subviews

    private var chatPaneColumn: some View {
        let compactAvoid = compactVerticalAvoidance
        return ZStack(alignment: .bottom) {
            paneBodyLayer
                .padding(.leading, CGFloat(compactAvoid.start))
                .padding(.trailing, CGFloat(compactAvoid.end))
            ChatInnerOverlayStackView(
                coordinator: coordinator,
                canShare: !visibleMessages.isEmpty,
                isWideViewport: isWideChatPane,
                onSwitchBranch: { navigateToBranch($0) },
                onForkFromUserNode: { beginEditFromMap($0) },
                onRetryAssistantNode: { handleRetryAssistantNode($0, userTurnNo: $1) },
                onShare: {
                    coordinator.enterSharePreview(isDark: tokens.isDark, visibleMessages: visibleMessages)
                },
                onManage: { handleManageSettings() },
                onOpenFile: { handleOpenFile($0) }
            )
        }
        .onGeometryChange(for: CGRect.self) { $0.frame(in: .global) } action: { newFrame in
            coordinator.chatPaneGlobalFrame = newFrame
        }
        .overlay(alignment: .top) {
            ChatHeaderOverlayHost(
                coordinator: coordinator,
                hasConversation: hasConversation,
                title: navigationTitleText,
                avatars: headerAvatars,
                paneWidth: chatPaneWidth,
                isWideViewport: isWideChatPane,
                parentBranchInfo: parentBranchInfo,
                showMapButton: showMapButton,
                showMasterToggle: showMasterToggle,
                isOffline: isOffline,
                onNavigateBranch: { navigateToBranch($0) },
                onBack: { handleBackNavigation() }
            )
            .padding(.leading, CGFloat(compactAvoid.start))
            .padding(.trailing, CGFloat(compactAvoid.end))
            .zIndex(45)
        }
    }

    /// Single stable structural identity for `mainContentLayer` and `bottomDockHost` across
    /// flat and tabletop postures so fold transitions never destroy scroll or composer state.
    private var paneBodyLayer: some View {
        let tabletop = tabletopLayout
        let isSplit = tabletop != nil
        let bottomSafe = adaptiveMetrics.isRegularShell ? regularBottomSafeInset : 0
        let netLowerHeight = tabletop.map { max(0, $0.lowerHeight - bottomSafe) } ?? 0
        let isTightTabletopLower = isSplit && netLowerHeight < 210

        return VStack(spacing: 0) {
            mainContentLayer
                .frame(height: isSplit ? tabletop?.upperHeight : nil, alignment: .top)
                .frame(maxHeight: isSplit ? tabletop?.upperHeight : .infinity)
                .clipped()

            Color.clear
                .frame(height: isSplit ? (tabletop?.creaseGap ?? 0) : 0)
                .accessibilityHidden(true)

            bottomDockHost
                .padding(.top, isSplit && !isTightTabletopLower ? 8 : 0)
                .frame(height: isSplit ? tabletop?.lowerHeight : nil, alignment: .bottom)
                .layoutPriority(1)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .top)
    }

    private var bottomDockHost: some View {
        ChatBottomDockHost(
            coordinator: coordinator,
            isInspectorDocked: canDockInspector,
            isTabletopSplit: tabletopLayout != nil,
            onCancelEdit: { cancelEditAndClearContinuity() },
            onSubmitEdit: { msg, trimmed, attachments in
                await handleSubmitEditFork(message: msg, trimmed: trimmed, attachments: attachments)
            },
            onOpenSettings: { openSettingsSection($0) }
        )
    }

    @ViewBuilder
    private var mainContentLayer: some View {
        if coordinator.showSharePreview {
            ChatSharePreviewHost(
                coordinator: coordinator,
                title: navigationTitleText,
                avatars: headerAvatars,
                visibleMessages: visibleMessages
            )
        } else if preferencesStore.immersiveChat || adaptiveMetrics.isRegularShell {
            transcriptLayer.allowsHitTesting(!coordinator.mapController.isOpen)
        } else {
            MochyWorkspacePlate(cornerRadius: 22) {
                transcriptLayer
            }
            .padding(.horizontal, 8)
            .padding(.top, 4)
            .padding(.bottom, 4)
            .allowsHitTesting(!coordinator.mapController.isOpen)
        }
    }

    private var transcriptLayer: some View {
        ZStack(alignment: .bottomTrailing) {
            if chat.messages.isEmpty && !chat.isLoadingHistory {
                ZStack(alignment: .bottom) {
                    EmptyChatPosterView(mode: responder.mode)
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                    if let routeHint = activeDraftRouteHint {
                        DraftRouteHintView(hintText: routeHint)
                            .padding(.horizontal, 16)
                            .padding(.bottom, 16)
                    }
                }
            } else if chat.messages.isEmpty && chat.isLoadingHistory {
                ProgressView().tint(tokens.ink3).frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                ChatTranscriptScrollView(
                    bottomAnchorId: bottomAnchorId,
                    activeDraftRouteHint: activeDraftRouteHint,
                    liveAnimatedMessageIds: liveAnimatedMessageIds,
                    isNearBottom: $isNearBottom,
                    userScrolledUp: $userScrolledUp,
                    unreadWhileScrolledUp: $unreadWhileScrolledUp,
                    completedWhileScrolledUp: $completedWhileScrolledUp,
                    onSelectToolCall: { openToolSourceCalls([$0]) },
                    onBeginEditMessage: { beginEditFromTranscript($0) },
                    onOpenToolSource: { openToolSourceCalls($0) },
                    onOpenSubsession: { navigateToBranch($0) },
                    onEnterMultiSelect: { msg in
                        coordinator.enterSharePreview(isDark: tokens.isDark, visibleMessages: visibleMessages)
                        coordinator.shareSelectedIds = [msg.id]
                    },
                    onOpenChannelSettings: { openSettingsSection("channels") },
                    extraTopClearance: transcriptExtraTopClearance,
                    scrollToBottomToken: scrollToBottomToken,
                    compactionState: coordinator.sessionPanel.isCompacting ? .compacting : nil,
                    continuityKey: activeContinuityKey,
                    onUserScroll: { coordinator.scrollDismissToken &+= 1 }
                )
            }

            if !isNearBottom && !chat.messages.isEmpty {
                BackToBottomButtonView(
                    unreadCount: unreadWhileScrolledUp,
                    completed: completedWhileScrolledUp,
                    waiting: chat.pendingQuestions.contains(where: \.isPending)
                ) { scrollToBottom() }
                .padding(.trailing, 8)
                .padding(.bottom, 6)
                .transition(.opacity.combined(with: .scale(scale: 0.85)))
            }
        }
    }
}
