import MochyCore
import SwiftUI

/// Adaptive root shell switching seamlessly between the iOS 26 Liquid Glass `TabView` dock
/// (compact phones, folded outer display, Slide Over, narrow Split View) and
/// `RegularWorkspaceShellView` (unfolded foldable displays, iPad mini, Split View >= 560pt).
struct MainTabView: View {
    @Bindable var router: AppNavigationRouter

    @Environment(CapabilitiesStore.self) private var capabilitiesStore
    @Environment(ConversationListStore.self) private var conversationListStore
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.displayScale) private var displayScale
    @Environment(\.mochyAdaptiveMetrics) private var adaptiveMetrics

    private var tabSelection: Binding<AppDockTab> {
        Binding(
            get: { router.activeTab },
            set: { nextTab in
                if nextTab == router.activeTab {
                    if nextTab == .chat && router.chatPath.isEmpty {
                        router.chatScrollToTopToken &+= 1
                    }
                    return
                }
                router.performLeavingSettingsIfNeeded {
                    tactile.branchSwitchTick()
                    router.selectDestinationTab(nextTab)
                }
            }
        )
    }

    var body: some View {
        Group {
            if adaptiveMetrics.isRegularShell {
                RegularWorkspaceShellView(router: router)
            } else {
                compactTabView
            }
        }
        .tint(tokens.accentInk)
        .overlay {
            if router.isShowingSettingsDiscardPrompt {
                MochyConfirmDialog(
                    title: "放弃未保存的修改？",
                    message: "离开后当前未保存的更改将会丢失。",
                    confirmLabel: "放弃修改",
                    isDestructive: true,
                    escapeTab: nil,
                    onCancel: {
                        router.cancelDiscardSettingsDrafts()
                    },
                    onConfirm: {
                        router.confirmDiscardSettingsDrafts()
                    }
                )
            } else if let unscoped = router.pendingUnscopedInboundItem {
                MochyConfirmDialog(
                    title: "导入登录前分享的内容？",
                    message: unscopedInboundSummary(for: unscoped),
                    cancelLabel: "丢弃",
                    confirmLabel: "导入到当前账号",
                    isDestructive: false,
                    escapeTab: nil,
                    onDismiss: {
                        router.deferUnscopedInboundItem(unscoped)
                    },
                    onCancel: {
                        router.onDiscardUnscopedInboundItem?(unscoped)
                    },
                    onConfirm: {
                        router.onConfirmUnscopedInboundItem?(unscoped)
                    }
                )
                .id(unscoped.id)
            }
        }
        .sheet(isPresented: $router.showingAddServerSheet) {
            ServerConnectView(isPresentedAsSheet: true)
        }
        .onAppear {
            router.enforceCapabilities(capabilitiesStore)
            syncLayoutModeIfSized(isRegularShell: adaptiveMetrics.isRegularShell)
        }
        .onChange(of: adaptiveMetrics.isRegularShell) { _, isRegular in
            syncLayoutModeIfSized(isRegularShell: isRegular)
        }
        .onChange(of: adaptiveMetrics.width > 0) { _, hasWidth in
            if hasWidth {
                syncLayoutModeIfSized(isRegularShell: adaptiveMetrics.isRegularShell)
            }
        }
        .onChange(of: capabilitiesStore.showCloudSpace) { _, _ in
            router.enforceCapabilities(capabilitiesStore)
        }
        .onChange(of: capabilitiesStore.showEnvironments) { _, _ in
            router.enforceCapabilities(capabilitiesStore)
        }
        .onChange(of: router.chatPath) { oldPath, newPath in
            handleChatPathChange(oldPath: oldPath, newPath: newPath)
        }
        .onChange(of: router.settingsPath) { oldPath, newPath in
            if !adaptiveMetrics.isRegularShell && newPath.isEmpty && !oldPath.isEmpty {
                router.hasExplicitSettingsSelection = false
            }
            if !oldPath.isEmpty {
                router.settingsDrafts.prune(keeping: Set(newPath))
            }
        }
    }

    // MARK: - Compact Liquid Glass Dock

    private var compactTabView: some View {
        TabView(selection: tabSelection) {
            Tab(value: AppDockTab.chat) {
                NavigationStack(path: $router.chatPath) {
                    SidebarListView()
                        .navigationDestination(for: ChatRoute.self) { route in
                            let branchId: String? = if case .branch(let id) = route { id } else { nil }
                            ChatView(
                                initialBranchId: branchId,
                                onOpenSettingsSection: {
                                    router.openSettings(section: SettingsSection.from(sectionName: $0))
                                },
                                onNavigateBranch: { router.openConversation($0) }
                            )
                        }
                }
            } label: {
                tabLabel(title: "消息", tab: .chat, selected: router.activeTab == .chat)
            }

            if capabilitiesStore.showCloudSpace {
                Tab(value: AppDockTab.cloudSpace) {
                    FileSpaceRootView(
                        onQuoteFile: { quoted in
                            router.quoteToComposer(quoted)
                        },
                        onOpenConversation: { branchId in
                            router.openConversation(branchId)
                        }
                    )
                } label: {
                    tabLabel(title: "文件空间", tab: .cloudSpace, selected: router.activeTab == .cloudSpace)
                }
            }

            if capabilitiesStore.showEnvironments {
                Tab(value: AppDockTab.environments) {
                    EnvironmentsRootView(
                        onOpenConversation: { branchId in
                            router.openConversation(branchId)
                        }
                    )
                } label: {
                    tabLabel(title: "环境", tab: .environments, selected: router.activeTab == .environments)
                }
            }

            Tab(value: AppDockTab.settings) {
                SettingsView()
            } label: {
                tabLabel(title: "设置", tab: .settings, selected: router.activeTab == .settings)
            }
        }
        .background {
            Button("关闭浮层") {
                guard !MochyInputCompositionGuard.isFirstResponderComposing else { return }
                router.dispatchEscape()
            }
            .keyboardShortcut(.escape, modifiers: [])
            .frame(width: 0, height: 0)
            .opacity(0)
            .allowsHitTesting(false)
            .accessibilityHidden(true)
        }
    }

    // MARK: - Navigation Sync

    private func syncLayoutModeIfSized(isRegularShell: Bool) {
        guard adaptiveMetrics.width > 0 else { return }
        if !isRegularShell {
            router.prefersOverlayMaster = false
        }
        router.syncLayoutMode(
            isRegularShell: isRegularShell,
            lastOpenedBranchId: conversationListStore.lastOpenedBranchId
        )
    }

    private func handleChatPathChange(oldPath: [ChatRoute], newPath: [ChatRoute]) {
        if newPath.isEmpty && !oldPath.isEmpty {
            conversationListStore.lastOpenedBranchId = nil
            router.isExplicitNewDraft = false
            router.clearActiveInspectors()
        } else if let top = newPath.last {
            switch top {
            case .branch(let branchId):
                conversationListStore.lastOpenedBranchId = branchId
                router.isExplicitNewDraft = false
            case .newDraft:
                conversationListStore.lastOpenedBranchId = nil
            }
        }
    }

    private func unscopedInboundSummary(for item: SharedInboundItem) -> String {
        let trimmed = item.text.trimmingCharacters(in: .whitespacesAndNewlines)
        let attCount = item.attachments.count
        if attCount > 0 && !trimmed.isEmpty {
            return "包含 \(attCount) 个附件与文本“\(String(trimmed.prefix(40)))”，确认后将载入当前账号草稿。"
        }
        return attCount > 0
            ? "包含 \(attCount) 个未绑定账号的附件，确认后才会上传并载入当前账号草稿。"
            : "包含登录前提交的内容“\(String(trimmed.prefix(40)))”，确认后将载入当前账号草稿。"
    }

    // MARK: - Custom Mochy Dock Icons (Template UIImages for Liquid Glass TabBar)

    @ViewBuilder
    private func tabLabel(title: String, tab: AppDockTab, selected: Bool) -> some View {
        Label {
            Text(title)
        } icon: {
            Image(
                uiImage: MochyIconRasterizer.templateImage(
                    for: Self.iconName(for: tab),
                    size: 22,
                    canvasSize: 24,
                    filled: selected,
                    scale: displayScale
                )
            )
        }
    }

    private static func iconName(for tab: AppDockTab) -> MochyIconName {
        switch tab {
        case .chat: .messageSquare
        case .cloudSpace: .cloud
        case .environments: .server
        case .settings: .settings
        }
    }
}
