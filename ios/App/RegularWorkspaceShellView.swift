import MochyCore
import SwiftUI

/// Multi-column workspace shell rendered when `AdaptiveLayoutMetrics.isRegularShell` is true
/// (unfolded foldable displays, iPad mini, iPad Split View >= 560pt, and iPad full screen).
///
/// Retains visited destinations in a `ZStack` so switching Regular tabs never destroys `ChatView`
/// scroll position, `FileSpace` folder state, or in-progress `Settings` editors.
struct RegularWorkspaceShellView: View {
    @Bindable var router: AppNavigationRouter

    @Environment(CapabilitiesStore.self) private var capabilitiesStore
    @Environment(ChatSessionStore.self) private var chatSessionStore
    @Environment(FilePreviewStore.self) private var filePreviewStore
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyAdaptiveMetrics) private var adaptiveMetrics
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var visitedTabs: Set<AppDockTab> = [.chat]
    @State private var overlayMasterEscapeId = UUID()

    private var effectiveActiveTab: AppDockTab {
        router.effectiveActiveTab
    }

    var body: some View {
        GeometryReader { containerGeo in
            let bottomSafeInset = containerGeo.safeAreaInsets.bottom
            let shellEdge = CGFloat(adaptiveMetrics.shellEdge)
            let innerBottomClearance = max(0, bottomSafeInset - shellEdge)

            ZStack {
                MochyWindowCanvas()
                    .ignoresSafeArea()

                retainedWorkspaceTabs(masterBottomClearance: innerBottomClearance)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .ignoresSafeArea(.container, edges: .bottom)
                    .environment(\.mochyRegularBottomSafeInset, innerBottomClearance)
            }
        }
        .background {
            keyboardShortcutLayer
        }
        .onAppear {
            visitedTabs.insert(effectiveActiveTab)
            router.prefersOverlayMaster = adaptiveMetrics.prefersOverlayMasterWhenExpanded
            registerOverlayMasterEscapeHandler()
        }
        .onDisappear {
            router.prefersOverlayMaster = false
            router.unregisterEscapeHandler(id: overlayMasterEscapeId)
        }
        .onChange(of: effectiveActiveTab) { _, nextTab in
            visitedTabs.insert(nextTab)
            router.prefersOverlayMaster = adaptiveMetrics.prefersOverlayMasterWhenExpanded
            registerOverlayMasterEscapeHandler()
        }
        .onChange(of: adaptiveMetrics.prefersOverlayMasterWhenExpanded) { _, prefersOverlay in
            router.prefersOverlayMaster = prefersOverlay
            registerOverlayMasterEscapeHandler()
        }
        .onChange(of: router.scopeResetToken) { _, _ in
            visitedTabs = [effectiveActiveTab]
        }
        .onChange(of: router.explicitChatSelectionToken) { _, _ in
            guard effectiveActiveTab == .chat,
                  adaptiveMetrics.prefersOverlayMasterWhenExpanded,
                  !router.isMasterCollapsed(for: .chat) else { return }
            router.collapseRegularMaster(for: .chat, reduceMotion: reduceMotion)
        }
    }

    // MARK: - Retained Destination Stack

    private func retainedWorkspaceTabs(masterBottomClearance: CGFloat) -> some View {
        let active = effectiveActiveTab
        return ZStack {
            if active == .chat || visitedTabs.contains(.chat) {
                chatWorkspace(masterBottomClearance: masterBottomClearance)
                    .modifier(RetainedTabVisibilityModifier(isActive: active == .chat))
            }

            if capabilitiesStore.showCloudSpace,
               active == .cloudSpace || visitedTabs.contains(.cloudSpace) {
                FileSpaceRootView(
                    onQuoteFile: { quoted in
                        router.quoteToComposer(quoted)
                    },
                    onOpenConversation: { branchId in
                        router.openConversation(branchId)
                    }
                )
                .modifier(RetainedTabVisibilityModifier(isActive: active == .cloudSpace))
            }

            if capabilitiesStore.showEnvironments,
               active == .environments || visitedTabs.contains(.environments) {
                EnvironmentsRootView(
                    onOpenConversation: { branchId in
                        router.openConversation(branchId)
                    }
                )
                .modifier(RetainedTabVisibilityModifier(isActive: active == .environments))
            }

            if active == .settings || visitedTabs.contains(.settings) {
                SettingsView()
                    .modifier(RetainedTabVisibilityModifier(isActive: active == .settings))
            }
        }
    }

    // MARK: - Chat Master-Detail Workspace

    private func chatWorkspace(masterBottomClearance: CGFloat) -> some View {
        RegularMasterDetailContainer(
            isMasterCollapsed: router.isMasterCollapsed(for: .chat),
            overlayDismissLabel: "收起会话列表",
            isInspectorOpen: router.chatInspector != nil,
            onCollapseMaster: {
                router.collapseRegularMaster(for: .chat, reduceMotion: reduceMotion)
            }
        ) { _ in
            SidebarListView()
                .padding(.bottom, masterBottomClearance)
        } detail: { showMasterToggle in
            // Keep ChatView mounted without `.id(...)` so switching branches or adopting a draft
            // transitions smoothly via ChatView's internal `.task(id: initialBranchId)`.
            ChatView(
                initialBranchId: router.activeBranchInPath,
                showMasterToggle: showMasterToggle,
                onOpenSettingsSection: {
                    router.openSettings(section: SettingsSection.from(sectionName: $0))
                },
                onNavigateBranch: { router.openConversation($0) }
            )
        } trailingInspector: {
            ChatInspectorContentView(
                isDocked: true,
                allowHeaderDrag: false,
                onSwitchBranch: { router.openConversation($0) },
                onOpenPreviewDestination: { target in
                    router.closeChatInspector()
                    filePreviewStore.close()
                    router.openPreviewDestination(target)
                },
                onQuoteFromPreview: { quoted in
                    router.closeChatInspector()
                    filePreviewStore.close()
                    router.quoteToComposer(quoted, targetBranchId: chatSessionStore.activeBranchId)
                }
            )
        }
    }

    // MARK: - Sidebar Transitions & Escape Dispatch

    private func registerOverlayMasterEscapeHandler() {
        let prefersOverlay = adaptiveMetrics.prefersOverlayMasterWhenExpanded
        let reduce = reduceMotion
        let tab = effectiveActiveTab
        let navRouter = router
        navRouter.registerEscapeHandler(
            id: overlayMasterEscapeId,
            priority: EscapeHandlerPriority.overlayMaster,
            tab: tab
        ) { [weak navRouter] in
            guard let navRouter,
                  prefersOverlay,
                  !navRouter.isMasterCollapsed(for: tab) else { return false }
            navRouter.collapseRegularMaster(for: tab, reduceMotion: reduce)
            return true
        }
    }

    private func expandSidebarAndFocusSearch() {
        router.performLeavingSettingsIfNeeded {
            if router.activeTab != .chat {
                router.selectDestinationTab(.chat)
            }
            if router.isMasterCollapsed(for: .chat) {
                router.expandRegularMaster(for: .chat, reduceMotion: reduceMotion)
            }
            router.requestSearchFocus()
        }
    }

    private func selectTab(_ tab: AppDockTab) {
        if tab == .cloudSpace && !capabilitiesStore.showCloudSpace { return }
        if tab == .environments && !capabilitiesStore.showEnvironments { return }
        guard router.activeTab != tab else { return }
        router.performLeavingSettingsIfNeeded {
            tactile.branchSwitchTick()
            router.selectDestinationTab(tab)
        }
    }

    private func handleEscapeKey() {
        guard !MochyInputCompositionGuard.isFirstResponderComposing else { return }
        router.dispatchEscape()
    }

    // MARK: - Hardware Keyboard Shortcuts

    private var keyboardShortcutLayer: some View {
        Group {
            Button("新建对话") {
                guard !MochyInputCompositionGuard.isFirstResponderComposing else { return }
                router.performLeavingSettingsIfNeeded {
                    tactile.modeToggle()
                    router.openNewDraft()
                }
            }
            .keyboardShortcut("n", modifiers: .command)

            Button("消息") {
                guard !MochyInputCompositionGuard.isFirstResponderComposing else { return }
                selectTab(.chat)
            }
            .keyboardShortcut("1", modifiers: .command)

            if capabilitiesStore.showCloudSpace {
                Button("文件空间") {
                    guard !MochyInputCompositionGuard.isFirstResponderComposing else { return }
                    selectTab(.cloudSpace)
                }
                .keyboardShortcut("2", modifiers: .command)
            }

            if capabilitiesStore.showEnvironments {
                Button("环境") {
                    guard !MochyInputCompositionGuard.isFirstResponderComposing else { return }
                    selectTab(.environments)
                }
                .keyboardShortcut("3", modifiers: .command)
            }

            Button("设置") {
                guard !MochyInputCompositionGuard.isFirstResponderComposing else { return }
                selectTab(.settings)
            }
            .keyboardShortcut("4", modifiers: .command)

            Button("打开设置") {
                guard !MochyInputCompositionGuard.isFirstResponderComposing else { return }
                selectTab(.settings)
            }
            .keyboardShortcut(",", modifiers: .command)

            Button("切换侧栏") {
                guard !MochyInputCompositionGuard.isFirstResponderComposing else { return }
                router.toggleRegularMaster(for: effectiveActiveTab, reduceMotion: reduceMotion)
            }
            .keyboardShortcut("s", modifiers: [.command, .shift])

            Button("搜索对话") {
                guard !MochyInputCompositionGuard.isFirstResponderComposing,
                      !router.isGlobalSearchSuppressed else { return }
                expandSidebarAndFocusSearch()
            }
            .keyboardShortcut("f", modifiers: .command)

            Button("关闭浮层") {
                handleEscapeKey()
            }
            .keyboardShortcut(.escape, modifiers: [])
        }
        .frame(width: 0, height: 0)
        .opacity(0)
        .allowsHitTesting(false)
        .accessibilityHidden(true)
    }
}

private struct RetainedTabVisibilityModifier: ViewModifier {
    let isActive: Bool

    func body(content: Content) -> some View {
        content
            .opacity(isActive ? 1 : 0)
            .allowsHitTesting(isActive)
            .accessibilityHidden(!isActive)
            .zIndex(isActive ? 1 : 0)
    }
}
