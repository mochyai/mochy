import MochyCore
import SwiftUI

/// Custom Mochy sidebar header (`sidebar-header`) with 52pt action band (`8pt` top + `44pt` row),
/// `1s`-delayed inline `收取中` / immediate `未连接` feed status + retry tap, multi-server switcher
/// hidden when `servers.count <= 1`, iOS 26 Liquid Glass `+` button, and `surface-input` search field.
struct SidebarHeaderView: View {
    let feedStatus: ActivityFeedStatus
    let manualSyncing: Bool
    @Binding var searchQuery: String
    var searchFocused: FocusState<Bool>.Binding
    let isSearching: Bool
    let onRetrySync: () -> Void
    let onNewChat: () -> Void

    @Environment(AppSessionStore.self) private var sessionStore
    @Environment(AppNavigationRouter.self) private var router
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyAdaptiveMetrics) private var adaptiveMetrics
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var showDelayedSyncing = false

    private var showRegularMetaRow: Bool {
        sessionStore.servers.count > 1
            || (!manualSyncing && (feedStatus == .offline || (feedStatus == .syncing && showDelayedSyncing)))
    }

    private var feedLampKind: StatusLampView.Kind {
        switch feedStatus {
        case .live: .ok
        case .syncing: .running
        case .offline: .error
        case .idle: .idle
        }
    }

    var body: some View {
        Group {
            if adaptiveMetrics.isRegularShell {
                regularHeaderBody
            } else {
                compactHeaderBody
            }
        }
        .task(id: syncingDelayKey) {
            guard !manualSyncing && feedStatus == .syncing else {
                showDelayedSyncing = false
                return
            }
            showDelayedSyncing = false
            do {
                try await Task.sleep(for: .seconds(1))
            } catch {
                return
            }
            guard !Task.isCancelled else { return }
            if reduceMotion {
                showDelayedSyncing = true
            } else {
                withAnimation(MochyMotion.fade) {
                    showDelayedSyncing = true
                }
            }
        }
    }

    private var compactHeaderBody: some View {
        VStack(spacing: 12) {
            HStack(alignment: .center, spacing: 8) {
                HStack(alignment: .firstTextBaseline, spacing: 8) {
                    Text("消息")
                        .font(MochyFont.displayXL)
                        .tracking(-0.5)
                        .foregroundStyle(tokens.ink)
                        .fixedSize()

                    feedStatusView

                    if sessionStore.servers.count > 1 {
                        serverSwitcherMenu
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)

                newChatGlassButton
            }
            .frame(minHeight: 44)

            SidebarSearchField(
                text: $searchQuery,
                isFocused: searchFocused,
                isSearching: isSearching
            )
        }
        .padding(.horizontal, 16)
        .padding(.top, 8)
        .padding(.bottom, 12)
    }

    private var regularHeaderBody: some View {
        VStack(spacing: 8) {
            if showRegularMetaRow {
                HStack(alignment: .center, spacing: 8) {
                    feedStatusView

                    if sessionStore.servers.count > 1 {
                        serverSwitcherMenu
                    }

                    Spacer(minLength: 0)
                }
            }

            HStack(alignment: .center, spacing: 6) {
                SidebarSearchField(
                    text: $searchQuery,
                    isFocused: searchFocused,
                    isSearching: isSearching
                )

                newChatGlassButton
                    .padding(.horizontal, -3)
            }
        }
        .padding(.horizontal, 12)
        .padding(.top, 2)
        .padding(.bottom, 10)
    }

    private var syncingDelayKey: String {
        "\(feedStatus.rawValue)-\(manualSyncing)"
    }

    @ViewBuilder
    private var feedStatusView: some View {
        if manualSyncing {
            EmptyView()
        } else if feedStatus == .offline {
            Button {
                tactile.modeToggle()
                onRetrySync()
            } label: {
                Text("未连接")
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(tokens.dangerInk)
                    .fixedSize()
            }
            .buttonStyle(.plain)
            .accessibilityLabel("未连接，轻点重试连接")
            .accessibilityIdentifier("conversationList.feedOfflineButton")
        } else if feedStatus == .syncing && showDelayedSyncing {
            Button {
                tactile.modeToggle()
                onRetrySync()
            } label: {
                HStack(spacing: 3) {
                    SidebarSpinnerView(size: 12)
                        .foregroundStyle(tokens.ink2)
                    Text("收取中")
                        .font(MochyFont.captionMedium)
                        .foregroundStyle(tokens.ink2)
                }
                .fixedSize()
            }
            .buttonStyle(.plain)
            .transition(.opacity)
            .accessibilityLabel("正在收取对话更新")
        }
    }

    private var serverSwitcherMenu: some View {
        let serverName = sessionStore.activeServer?.name ?? "Mochy"

        return Menu {
            ForEach(sessionStore.servers) { server in
                Button {
                    tactile.branchSwitchTick()
                    Task {
                        await sessionStore.switchServer(id: server.id)
                    }
                } label: {
                    if sessionStore.activeServer?.id == server.id {
                        Label(server.name, systemImage: "checkmark")
                    } else {
                        Text(server.name)
                    }
                }
            }
            Divider()
            Button {
                tactile.modeToggle()
                router.showingAddServerSheet = true
            } label: {
                Label("添加服务器…", systemImage: "plus")
            }
        } label: {
            HStack(spacing: 4) {
                StatusLampView(kind: feedLampKind, size: 6)
                Text(serverName)
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(tokens.ink2)
                    .lineLimit(1)
                MochyHugeicon(.chevronDown, size: 11, strokeWidth: 1.8)
                    .foregroundStyle(tokens.ink3)
            }
            .padding(.leading, 6)
            .padding(.trailing, 8)
            .frame(height: 26)
            .background(tokens.fill1, in: Capsule())
        }
        .accessibilityLabel("切换服务器：\(serverName)")
        .accessibilityIdentifier("conversationList.serverMenu")
    }

    private var newChatGlassButton: some View {
        GlassEffectContainer {
            Button {
                onNewChat()
            } label: {
                MochyHugeicon(.plus, size: 18, strokeWidth: 1.8)
                    .foregroundStyle(tokens.accentInk)
                    .frame(width: 38, height: 38)
                    .mochyGlassSurface(.island, in: Circle(), interactive: true)
            }
            .buttonStyle(.plain)
            .frame(width: 44, height: 44)
            .contentShape(Circle())
            .accessibilityLabel("新建对话")
            .accessibilityIdentifier("conversationList.newChatButton")
        }
    }
}

/// Mochy `surface-input` search field (`40pt` height, `8pt` radius, `fill1` at rest ->
/// `field` + `1pt mark` border + `3pt fill1` outer focus halo).
struct SidebarSearchField: View {
    @Binding var text: String
    var isFocused: FocusState<Bool>.Binding
    let isSearching: Bool

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        let focused = isFocused.wrappedValue

        HStack(spacing: 8) {
            MochyHugeicon(.search, size: 16)
                .foregroundStyle(focused ? tokens.ink2 : tokens.ink3)
                .frame(width: 18, height: 18)
                .accessibilityHidden(true)

            TextField(
                "",
                text: $text,
                prompt: Text("搜索对话")
                    .font(MochyFont.body)
                    .foregroundStyle(tokens.ink3)
            )
            .font(MochyFont.body)
            .foregroundStyle(tokens.ink)
            .textInputAutocapitalization(.never)
            .autocorrectionDisabled()
            .submitLabel(.search)
            .focused(isFocused)
            .accessibilityIdentifier("conversationList.searchField")

            if isSearching && !text.isEmpty {
                SidebarSpinnerView(size: 13)
                    .foregroundStyle(tokens.ink3)
                    .padding(.trailing, 2)
            }

            if !text.isEmpty {
                Button {
                    text = ""
                } label: {
                    MochyHugeicon(.xCircle, size: 16)
                        .foregroundStyle(tokens.ink3)
                        .frame(width: 44, height: 44)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .padding(.vertical, -2)
                .padding(.trailing, -4)
                .accessibilityLabel("清除搜索")
            }
        }
        .padding(.leading, 12)
        .padding(.trailing, text.isEmpty ? 12 : 4)
        .frame(minHeight: 40)
        .background(
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .fill(focused ? tokens.field : tokens.fill1)
        )
        .overlay {
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .stroke(focused ? tokens.fill1 : .clear, lineWidth: 3)
                .padding(-1.5)
                .allowsHitTesting(false)
        }
        .overlay {
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .strokeBorder(focused ? tokens.mark : .clear, lineWidth: 1)
                .allowsHitTesting(false)
        }
        .animation(reduceMotion ? nil : MochyMotion.fade, value: focused)
    }
}

/// Compact rotating arc spinner matching `.sidebar-feed-spinner` in `ChatSidebar.vue`.
struct SidebarSpinnerView: View {
    let size: CGFloat

    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        Group {
            if reduceMotion {
                spinnerRing(angle: .degrees(45))
            } else {
                TimelineView(.animation) { timeline in
                    let turns = timeline.date.timeIntervalSinceReferenceDate / 0.9
                    let degrees = turns.truncatingRemainder(dividingBy: 1.0) * 360.0
                    spinnerRing(angle: .degrees(degrees))
                }
            }
        }
        .frame(width: size, height: size)
        .accessibilityHidden(true)
    }

    private func spinnerRing(angle: Angle) -> some View {
        ZStack {
            Circle()
                .stroke(Color.primary.opacity(0.15), lineWidth: 1.6)
            Circle()
                .trim(from: 0, to: 0.72)
                .stroke(style: StrokeStyle(lineWidth: 1.6, lineCap: .round))
                .rotationEffect(angle)
        }
    }
}
