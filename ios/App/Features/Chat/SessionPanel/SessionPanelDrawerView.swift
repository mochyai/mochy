import MochyCore
import SwiftUI

/// Full-height drawer / side-column layout (`sessionPanelLayout == .drawer`, `PNL-01`).
struct SessionPanelDrawerView: View {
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

    @State private var expandedQuick: SessionPanelSection?

    private var isChatMode: Bool { context.isChatMode(responder: responderStore) }

    var body: some View {
        ZStack(alignment: .trailing) {
            if context.isWideViewport {
                Color.black.opacity(tokens.isDark ? 0.30 : 0.14)
                    .ignoresSafeArea()
                    .onTapGesture(perform: context.onClose)
            }

            VStack(spacing: 0) {
                HStack {
                    Text("会话")
                        .font(MochyFont.heading)
                        .foregroundStyle(tokens.ink)
                    Spacer(minLength: 8)
                    Button(action: context.onClose) {
                        MochyHugeicon(.x, size: 18)
                            .foregroundStyle(tokens.ink2)
                            .frame(width: 36, height: 36)
                            .contentShape(Circle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel("关闭")
                }
                .padding(.horizontal, 16)
                .frame(height: 48)

                ScrollView {
                    VStack(alignment: .leading, spacing: 0) {
                        if context.controller.lockUnavailableNotice(
                            responder: responderStore,
                            admin: settingsAdminStore,
                            capabilities: capabilitiesStore,
                            branchId: context.branchId
                        ) {
                            SessionPanelTileFactory.lockUnavailableBanner(tokens: tokens)
                                .padding(.bottom, 10)
                        }

                        quickTilesGrid

                        if isChatMode {
                            Text("Chat 模式只对话，环境、能力和 Skills 不生效。")
                                .font(MochyFont.meta)
                                .foregroundStyle(tokens.ink3)
                                .padding(.top, 8)
                        }

                        if let expanded = expandedQuick {
                            inlineDetailBox(section: expanded)
                                .padding(.top, 10)
                                .transition(.opacity)
                        }

                        flatSection(
                            title: "运行中",
                            count: context.controller.resourceLists(listStore: listStore).running.count,
                            section: .running
                        )
                        flatSection(title: "文件", count: context.activeFileCount, section: .files)
                        flatSection(
                            title: "Monitor",
                            count: context.controller.monitorLists().active.count,
                            section: .monitor
                        )
                        flatSection(title: "用量", count: nil, section: .usage)
                    }
                    .padding(.horizontal, 14)
                    .padding(.bottom, 16)
                }

                footerBar
            }
            .frame(maxWidth: context.isWideViewport ? 340 : .infinity, maxHeight: .infinity)
            .background {
                MochyWindowCanvas()
                    .ignoresSafeArea()
            }
            .overlay(alignment: .leading) {
                if context.isWideViewport {
                    Rectangle().fill(tokens.line).frame(width: 1)
                }
            }
            .mochyElevation(context.isWideViewport ? .elev2 : .elev0)
        }
        .onChange(of: isChatMode) { _, chatMode in
            if chatMode { expandedQuick = nil }
        }
        .onDisappear {
            if expandedQuick == .imageModel { expandedQuick = .tools }
        }
    }

    private var quickTilesGrid: some View {
        let columns = [
            GridItem(.flexible(), spacing: 8),
            GridItem(.flexible(), spacing: 8),
        ]
        return LazyVGrid(columns: columns, spacing: 8) {
            SessionPanelTileFactory.machineTile(
                context: context,
                environments: environmentsStore,
                capabilities: capabilitiesStore,
                responder: responderStore,
                selected: expandedQuick == .machine
            ) {
                toggleExpanded(.machine)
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
                selected: expandedQuick == .tools || expandedQuick == .imageModel
            ) {
                toggleExpanded(.tools)
            }
            SessionPanelTileFactory.skillsTile(
                context: context,
                responder: responderStore,
                selected: expandedQuick == .skills
            ) {
                toggleExpanded(.skills)
            }
        }
    }

    private func inlineDetailBox(section: SessionPanelSection) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            if section == .imageModel {
                HStack(spacing: 6) {
                    Button {
                        tactile.branchSwitchTick()
                        expandedQuick = .tools
                    } label: {
                        MochyHugeicon(.arrowLeft, size: 14)
                            .foregroundStyle(tokens.ink2)
                            .frame(width: 28, height: 28)
                            .contentShape(Circle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel("返回能力")

                    Text(SessionPanelSection.imageModel.title)
                        .font(MochyFont.captionMedium)
                        .foregroundStyle(tokens.ink)
                }
            }

            SessionPanelSectionRouter(section: section, context: context) {
                expandedQuick = .imageModel
            }
        }
        .padding(8)
        .background(tokens.fill1, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
    }

    private func flatSection(title: String, count: Int?, section: SessionPanelSection) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 6) {
                Text(title)
                    .font(MochyFont.metaMedium)
                    .foregroundStyle(tokens.ink2)
                if let count, count > 0 {
                    Text("\(count)")
                        .font(MochyFont.meta.monospacedDigit())
                        .foregroundStyle(tokens.ink3)
                }
            }
            .padding(.top, 20)
            .padding(.horizontal, 4)

            SessionPanelSectionRouter(section: section, context: context) {}
        }
    }

    private var footerBar: some View {
        HStack(spacing: 4) {
            footerButton(icon: .share2, label: "截图分享", disabled: !context.canShare) {
                tactile.branchSwitchTick()
                context.onShare()
            }
            if !isChatMode {
                footerButton(icon: .bookmark, label: "存为 Agent", disabled: false) {
                    tactile.branchSwitchTick()
                    context.onOpenSaveDialog()
                }
            }
            footerButton(icon: .settings, label: context.manageLabel(responder: responderStore), disabled: false) {
                tactile.branchSwitchTick()
                context.onManage()
            }
        }
        .padding(8)
        .overlay(alignment: .top) {
            Rectangle().fill(tokens.edge).frame(height: 1)
        }
    }

    private func footerButton(
        icon: MochyIconName,
        label: String,
        disabled: Bool,
        action: @escaping () -> Void
    ) -> some View {
        Button(action: action) {
            HStack(spacing: 6) {
                MochyHugeicon(icon, size: 14)
                Text(label)
                    .font(MochyFont.captionMedium)
                    .lineLimit(1)
            }
            .foregroundStyle(tokens.ink2)
            .frame(maxWidth: .infinity, minHeight: 36)
            .background(tokens.fill1, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
            .opacity(disabled ? 0.45 : 1.0)
        }
        .buttonStyle(.plain)
        .disabled(disabled)
    }

    private func toggleExpanded(_ target: SessionPanelSection) {
        tactile.branchSwitchTick()
        let isSame = expandedQuick == target || (target == .tools && expandedQuick == .imageModel)
        let next: SessionPanelSection? = isSame ? nil : target
        if reduceMotion {
            expandedQuick = next
        } else {
            withAnimation(MochyMotion.layout) { expandedQuick = next }
        }
    }
}
