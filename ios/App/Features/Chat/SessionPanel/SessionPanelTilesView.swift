import MochyCore
import SwiftUI

/// Control-center popover layout (`sessionPanelLayout == .tiles`, `PNL-01`).
struct SessionPanelTilesView: View {
    let context: SessionPanelContext

    @Environment(ChatSessionStore.self) private var chatSessionStore
    @Environment(ConversationListStore.self) private var listStore
    @Environment(EnvironmentsStore.self) private var environmentsStore
    @Environment(CapabilitiesStore.self) private var capabilitiesStore
    @Environment(ResponderStore.self) private var responderStore
    @Environment(SettingsAdminStore.self) private var settingsAdminStore
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var activePage: SessionPanelSection?
    @State private var drillForward: Bool = true

    private var isChatMode: Bool { context.isChatMode(responder: responderStore) }

    var body: some View {
        GeometryReader { geo in
            let maxBodyHeight = min(geo.size.height * 0.60, 480)
            ZStack(alignment: .topTrailing) {
                Color.clear
                    .contentShape(Rectangle())
                    .onTapGesture(perform: context.onClose)

                VStack(spacing: 0) {
                    if let page = activePage {
                        detailPageView(page: page, maxBodyHeight: maxBodyHeight)
                            .transition(drillTransition)
                    } else {
                        rootGridView
                            .transition(drillTransition)
                    }
                }
                .padding(10)
                .frame(width: context.isWideViewport ? 340 : max(280, geo.size.width - 16))
                .mochyGlassSurface(.popover, in: RoundedRectangle(cornerRadius: 16, style: .continuous), interactive: false)
                .mochySpecularRim(cornerRadius: 16, style: .popover)
                .mochyElevation(.elev2)
                .padding(.top, 60)
                .padding(.horizontal, context.isWideViewport ? 12 : 8)
                .animation(reduceMotion ? nil : MochyMotion.layout, value: activePage)
            }
        }
        .onDisappear { activePage = nil }
    }

    private var rootGridView: some View {
        let columns = [
            GridItem(.flexible(), spacing: 8),
            GridItem(.flexible(), spacing: 8),
        ]
        return VStack(alignment: .leading, spacing: 8) {
            if context.controller.lockUnavailableNotice(
                responder: responderStore,
                admin: settingsAdminStore,
                capabilities: capabilitiesStore,
                branchId: context.branchId
            ) {
                SessionPanelTileFactory.lockUnavailableBanner(tokens: tokens)
            }

            LazyVGrid(columns: columns, spacing: 8) {
                SessionPanelTileFactory.machineTile(
                    context: context,
                    environments: environmentsStore,
                    capabilities: capabilitiesStore,
                    responder: responderStore,
                    selected: false
                ) {
                    navigate(to: .machine)
                }
                SessionPanelTileFactory.lockTile(
                    context: context,
                    chat: chatSessionStore,
                    responder: responderStore,
                    capabilities: capabilitiesStore,
                    tactile: tactile
                )
                SessionPanelTileFactory.toolsTile(
                    context: context,
                    responder: responderStore,
                    selected: false
                ) {
                    navigate(to: .tools)
                }
                SessionPanelTileFactory.skillsTile(
                    context: context,
                    responder: responderStore,
                    selected: false
                ) {
                    navigate(to: .skills)
                }
                SessionTileView(
                    icon: .share2,
                    label: "截图",
                    value: "分享对话",
                    isDisabled: !context.canShare
                ) {
                    tactile.branchSwitchTick()
                    context.onShare()
                }
                monitorTile
            }

            VStack(spacing: 8) {
                runningWideTile
                usageWideTile
                filesWideTile
            }

            if isChatMode {
                Text("Chat 模式只对话，环境、能力和 Skills 不生效。")
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.ink3)
                    .padding(.horizontal, 4)
            }

            HStack(spacing: 16) {
                Spacer(minLength: 8)
                if !isChatMode {
                    Button("存为 Agent") {
                        tactile.branchSwitchTick()
                        context.onOpenSaveDialog()
                    }
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink2)
                    .buttonStyle(.plain)
                }
                Button(context.manageLabel(responder: responderStore)) {
                    tactile.branchSwitchTick()
                    context.onManage()
                }
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink2)
                .buttonStyle(.plain)
            }
            .padding(EdgeInsets(top: 6, leading: 4, bottom: 2, trailing: 4))
        }
    }

    private var monitorTile: some View {
        let activeCount = context.controller.monitorLists().active.count
        return SessionTileView(
            icon: .eye,
            label: "Monitor",
            value: activeCount > 0 ? "\(activeCount) 个运行中" : "无",
            isOn: activeCount > 0,
            lamp: activeCount > 0 ? .running : nil
        ) {
            navigate(to: .monitor)
        }
    }

    private var runningWideTile: some View {
        let running = context.controller.resourceLists(listStore: listStore).running
        let value: String = {
            guard let first = running.first else { return "无" }
            return running.count == 1 ? first.title : "\(first.title) 等 \(running.count) 个"
        }()
        return SessionTileView(
            icon: .activity,
            label: "运行中",
            value: value,
            isOn: !running.isEmpty,
            lamp: running.isEmpty ? nil : .running
        ) {
            navigate(to: .running)
        }
    }

    private var usageWideTile: some View {
        let summary = context.usageSummary(responder: responderStore)
        let value: String = {
            guard let ctx = summary?.context else { return "—" }
            let formatted = SessionUsageCalculator.formatTokens(ctx)
            if let share = summary?.share {
                return "\(formatted) · \(SessionUsageCalculator.formatPercent(share))"
            }
            return formatted
        }()
        return SessionTileView(
            icon: .barChart3,
            label: "上下文",
            value: value,
            isOn: false
        ) {
            navigate(to: .usage)
        }
    }

    private var filesWideTile: some View {
        let count = context.activeFileCount
        return SessionTileView(
            icon: .folder,
            label: "文件",
            value: count > 0 ? "\(count) 个" : "无",
            isOn: count > 0
        ) {
            navigate(to: .files)
        }
    }

    private func detailPageView(page: SessionPanelSection, maxBodyHeight: CGFloat) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 4) {
                Button {
                    tactile.branchSwitchTick()
                    navigateBack()
                } label: {
                    MochyHugeicon(.arrowLeft, size: 16)
                        .foregroundStyle(tokens.ink2)
                        .frame(width: 44, height: 44)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel("返回")

                Text(page.title)
                    .font(MochyFont.heading)
                    .foregroundStyle(tokens.ink)
                    .lineLimit(1)

                Spacer(minLength: 4)
            }
            .frame(minHeight: 44)

            ScrollView {
                SessionPanelSectionRouter(section: page, context: context) {
                    navigate(to: .imageModel)
                }
                .padding(.bottom, 4)
            }
            .frame(maxHeight: maxBodyHeight)
        }
    }

    private func navigate(to section: SessionPanelSection) {
        tactile.branchSwitchTick()
        let prevDepth = activePage?.depth ?? 0
        drillForward = section.depth >= prevDepth
        if reduceMotion {
            activePage = section
        } else {
            withAnimation(MochyMotion.layout) { activePage = section }
        }
    }

    private func navigateBack() {
        drillForward = false
        let next: SessionPanelSection? = activePage == .imageModel ? .tools : nil
        if reduceMotion {
            activePage = next
        } else {
            withAnimation(MochyMotion.layout) { activePage = next }
        }
    }

    private var drillTransition: AnyTransition {
        if reduceMotion { return .opacity }
        let inX: CGFloat = drillForward ? 32 : -32
        let outX: CGFloat = drillForward ? -32 : 32
        return .asymmetric(
            insertion: .opacity.combined(with: .offset(x: inX)),
            removal: .opacity.combined(with: .offset(x: outX))
        )
    }
}
