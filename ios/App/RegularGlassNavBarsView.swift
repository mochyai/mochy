import MochyCore
import SwiftUI

/// Liquid Glass top navigation bar rendered above every Regular master column (both docked split
/// and `<700pt` overlay drawer): segmented destination capsule on the left + circle collapse button
/// on the right, aligned with the detail pane's `y = 8, height = 44pt` header row.
struct RegularMasterGlassNavBarView: View {
    let onCollapseMaster: () -> Void

    @Environment(AppNavigationRouter.self) private var router
    @Environment(CapabilitiesStore.self) private var capabilitiesStore
    @Environment(ConversationListStore.self) private var conversationListStore
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var visibleTabs: [AppDockTab] {
        RegularNavSupport.visibleTabs(capabilities: capabilitiesStore)
    }

    private var hasUnreadChat: Bool {
        conversationListStore.conversations.contains(where: \.hasUnread)
    }

    var body: some View {
        GlassEffectContainer(spacing: 8) {
            HStack(spacing: 6) {
                segmentedCapsule
                    .frame(maxWidth: .infinity)

                collapseCircleButton
            }
        }
        .frame(height: 44)
        .padding(.top, 8)
        .padding(.horizontal, 12)
        .padding(.bottom, 6)
        .accessibilityElement(children: .contain)
        .accessibilityLabel("导航栏")
    }

    private var segmentedCapsule: some View {
        HStack(spacing: 2) {
            ForEach(visibleTabs, id: \.self) { tab in
                segmentButton(for: tab)
            }
        }
        .padding(4)
        .frame(maxWidth: .infinity)
        .frame(height: 44)
        .clipShape(Capsule())
        .mochyGlassSurface(.popover, in: Capsule(), interactive: true)
        .mochyCapsuleSpecularRim(style: .popover)
        .mochyElevation(.elev1)
    }

    private func segmentButton(for tab: AppDockTab) -> some View {
        let isActive = router.effectiveActiveTab == tab
        let showUnreadDot = !isActive && tab == .chat && hasUnreadChat

        return Button {
            handleTabTap(tab)
        } label: {
            Group {
                if isActive {
                    HStack(spacing: 4) {
                        MochyHugeicon(tab.navIcon, size: 17, filled: true)
                        Text(tab.shortNavTitle)
                            .font(MochyFont.captionMedium)
                            .lineLimit(1)
                            .fixedSize()
                    }
                    .foregroundStyle(tokens.accentInk)
                    .padding(.horizontal, 10)
                    .frame(maxWidth: .infinity)
                    .frame(height: 36)
                    .background(tokens.selectedSurface, in: Capsule())
                    .mochyElevation(.elev0)
                } else {
                    MochyHugeicon(tab.navIcon, size: 18, filled: false)
                        .foregroundStyle(tokens.ink2)
                        .overlay(alignment: .topTrailing) {
                            if showUnreadDot {
                                Circle()
                                    .fill(tokens.accent)
                                    .frame(width: 6, height: 6)
                                    .offset(x: 3, y: -2)
                            }
                        }
                        .frame(minWidth: 32, maxWidth: .infinity)
                        .frame(height: 36)
                }
            }
            .frame(height: 44)
            .contentShape(Capsule())
            .padding(.vertical, -4)
        }
        .buttonStyle(.plain)
        .hoverEffect(.highlight)
        .layoutPriority(isActive ? 1 : 0)
        .help(tab.fullNavTitle)
        .accessibilityLabel(tab.fullNavTitle)
        .accessibilityAddTraits(isActive ? [.isButton, .isSelected] : .isButton)
        .accessibilityIdentifier("rail.tab.\(tab.rawValue)")
    }

    private var collapseCircleButton: some View {
        let label = RegularNavSupport.toggleLabel(for: router.effectiveActiveTab, isCollapsed: false)

        return Button {
            tactile.branchSwitchTick()
            onCollapseMaster()
        } label: {
            MochyHugeicon(.panelLeft, size: 18, strokeWidth: 1.8)
                .foregroundStyle(tokens.ink2)
                .frame(width: 38, height: 38)
                .mochyGlassSurface(.popover, in: Circle(), interactive: true, rimStyle: .popover)
                .mochyElevation(.elev1)
                .frame(width: 44, height: 44)
                .contentShape(Circle())
        }
        .buttonStyle(.plain)
        .hoverEffect(.highlight)
        .padding(.horizontal, -3)
        .help(label)
        .accessibilityLabel(label)
        .accessibilityIdentifier("rail.toggleSidebar")
    }

    private func handleTabTap(_ tab: AppDockTab) {
        if tab == router.effectiveActiveTab {
            if tab == .chat {
                router.chatScrollToTopToken &+= 1
            }
            return
        }
        router.performLeavingSettingsIfNeeded {
            tactile.branchSwitchTick()
            if reduceMotion {
                router.selectDestinationTab(tab)
            } else {
                withAnimation(MochyMotion.fade) {
                    router.selectDestinationTab(tab)
                }
            }
        }
    }
}

/// Compact `~85pt × 44pt` Liquid Glass capsule placed inline in the leading header slot of every
/// Regular detail pane whenever the master column is collapsed or in `<700pt` overlay mode.
/// Left half expands the master column; right half opens a 1-tap destination menu.
struct RegularCollapsedGlassNavCapsuleView: View {
    let onToggleMaster: () -> Void

    @Environment(AppNavigationRouter.self) private var router: AppNavigationRouter?
    @Environment(CapabilitiesStore.self) private var capabilitiesStore: CapabilitiesStore?
    @Environment(ConversationListStore.self) private var conversationListStore: ConversationListStore?
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        let activeTab = router?.effectiveActiveTab ?? .chat
        let tabs = RegularNavSupport.visibleTabs(capabilities: capabilitiesStore)
        let unreadChatCount = conversationListStore?.conversations.filter(\.hasUnread).count ?? 0
        let hasUnreadChat = unreadChatCount > 0
        let showUnreadDot = activeTab != .chat && hasUnreadChat
        let toggleLabel = RegularNavSupport.toggleLabel(for: activeTab, isCollapsed: true)

        HStack(spacing: 0) {
            Button {
                tactile.branchSwitchTick()
                onToggleMaster()
            } label: {
                MochyHugeicon(.panelLeft, size: 18, strokeWidth: 1.8)
                    .foregroundStyle(tokens.ink2)
                    .frame(width: 42, height: 44)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .hoverEffect(.highlight)
            .help(toggleLabel)
            .accessibilityLabel(toggleLabel)
            .accessibilityIdentifier("rail.toggleSidebar")

            Rectangle()
                .fill(tokens.line)
                .frame(width: 1, height: 18)
                .accessibilityHidden(true)

            Menu {
                ForEach(tabs, id: \.self) { tab in
                    Button {
                        switchDestination(to: tab)
                    } label: {
                        if tab == activeTab {
                            Label(tab.fullNavTitle, systemImage: "checkmark")
                        } else if tab == .chat && hasUnreadChat {
                            Label(
                                "\(tab.fullNavTitle) · \(unreadChatCount) 条未读",
                                systemImage: "message.badge.filled.fill"
                            )
                        } else {
                            Label(tab.fullNavTitle, systemImage: tab.menuSystemImage)
                        }
                    }
                }
            } label: {
                HStack(spacing: 2) {
                    MochyHugeicon(activeTab.navIcon, size: 17, filled: true)
                        .foregroundStyle(tokens.accentInk)
                        .overlay(alignment: .topTrailing) {
                            if showUnreadDot {
                                Circle()
                                    .fill(tokens.accent)
                                    .frame(width: 6, height: 6)
                                    .offset(x: 3, y: -2)
                            }
                        }
                    MochyHugeicon(.chevronDown, size: 10, strokeWidth: 2)
                        .foregroundStyle(tokens.ink3)
                }
                .frame(width: 42, height: 44)
                .contentShape(Rectangle())
            }
            .hoverEffect(.highlight)
            .accessibilityLabel("切换页面")
            .accessibilityIdentifier("rail.destinationMenu")
        }
        .frame(height: 44)
        .clipShape(Capsule())
        .mochyGlassSurface(.island, in: Capsule(), interactive: true)
        .mochyCapsuleSpecularRim(style: .island)
        .fixedSize()
    }

    private func switchDestination(to tab: AppDockTab) {
        guard let router else { return }
        if tab == router.effectiveActiveTab {
            if tab == .chat {
                router.chatScrollToTopToken &+= 1
            }
            return
        }
        router.performLeavingSettingsIfNeeded {
            tactile.branchSwitchTick()
            if reduceMotion {
                router.selectDestinationTab(tab)
            } else {
                withAnimation(MochyMotion.fade) {
                    router.selectDestinationTab(tab)
                }
            }
        }
    }
}

private enum RegularNavSupport {
    @MainActor
    static func visibleTabs(capabilities: CapabilitiesStore?) -> [AppDockTab] {
        var tabs: [AppDockTab] = [.chat]
        if capabilities?.showCloudSpace == true {
            tabs.append(.cloudSpace)
        }
        if capabilities?.showEnvironments == true {
            tabs.append(.environments)
        }
        tabs.append(.settings)
        return tabs
    }

    static func toggleLabel(for tab: AppDockTab, isCollapsed: Bool) -> String {
        switch tab {
        case .chat:
            isCollapsed ? "展开会话列表" : "收起会话列表"
        case .cloudSpace:
            isCollapsed ? "展开文件目录" : "收起文件目录"
        case .environments:
            isCollapsed ? "展开环境列表" : "收起环境列表"
        case .settings:
            isCollapsed ? "展开设置目录" : "收起设置目录"
        }
    }
}

private extension AppDockTab {
    var navIcon: MochyIconName {
        switch self {
        case .chat: .messageSquare
        case .cloudSpace: .cloud
        case .environments: .server
        case .settings: .settings
        }
    }

    var fullNavTitle: String {
        switch self {
        case .chat: "消息"
        case .cloudSpace: "文件空间"
        case .environments: "环境"
        case .settings: "设置"
        }
    }

    var shortNavTitle: String {
        switch self {
        case .chat: "消息"
        case .cloudSpace: "空间"
        case .environments: "环境"
        case .settings: "设置"
        }
    }

    var menuSystemImage: String {
        switch self {
        case .chat: "bubble.left.and.bubble.right"
        case .cloudSpace: "cloud"
        case .environments: "server.rack"
        case .settings: "gearshape"
        }
    }
}
