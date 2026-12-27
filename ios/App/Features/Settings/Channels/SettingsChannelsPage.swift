import MochyCore
import SwiftUI

/// Section 4 — 渠道 (`SET-04` Level 1): user channels + official channels with enable/disable,
/// probe/balance badges, reorder controls, search, reset, and `+ 添加渠道`.
struct SettingsChannelsPage: View {
    let onAddChannel: () -> Void
    let onSelectChannel: (String) -> Void
    let onSelectOfficialChannel: (String) -> Void

    @Environment(SettingsAdminStore.self) private var store
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @State private var searchText = ""
    @State private var switchingIDs: Set<String> = []
    @State private var isReordering = false
    @State private var showResetConfirm = false
    @State private var isResetting = false
    @State private var actionError: String?
    @FocusState private var isSearchFocused: Bool

    private var totalCount: Int { store.channels.count + store.officialChannels.count }
    private var trimmedSearch: String { searchText.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() }

    private var filteredUserChannels: [AdminChannel] {
        guard !trimmedSearch.isEmpty else { return store.channels }
        return store.channels.filter {
            $0.name.lowercased().contains(trimmedSearch)
                || $0.baseUrl.lowercased().contains(trimmedSearch)
                || $0.id.lowercased().contains(trimmedSearch)
        }
    }

    private var filteredOfficialChannels: [OfficialChannel] {
        guard !trimmedSearch.isEmpty else { return store.officialChannels }
        return store.officialChannels.filter {
            $0.name.lowercased().contains(trimmedSearch)
                || $0.label.lowercased().contains(trimmedSearch)
        }
    }

    private var enabledChannels: [AdminChannel] { filteredUserChannels.filter(\.enabled) }
    private var disabledChannels: [AdminChannel] { filteredUserChannels.filter { !$0.enabled } }

    var body: some View {
        SettingsSubPageShell("渠道") {
            Button {
                tactile.modeToggle()
                onAddChannel()
            } label: {
                HStack(spacing: 4) {
                    MochyHugeicon(.plus, size: 14)
                    Text("添加渠道")
                }
            }
            .buttonStyle(MochyButtonStyle(.quiet, size: .sm))
        } content: {
            ZStack {
                ScrollView {
                    VStack(alignment: .leading, spacing: 24) {
                        Text("请求按以下顺序尝试渠道；当前渠道不可用（如电脑离线、余额用尽）时依次改用下一个。单个模型可在模型设置中单独排序。")
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.ink2)
                            .padding(.horizontal, 8)

                        if totalCount > 8 {
                            MochySurfaceInputWell(isFocused: isSearchFocused) {
                                HStack(spacing: 8) {
                                    MochyHugeicon(.search, size: 15).foregroundStyle(tokens.ink3)
                                    TextField("", text: $searchText, prompt: Text("搜索渠道").foregroundStyle(tokens.ink3))
                                        .textInputAutocapitalization(.never)
                                        .autocorrectionDisabled()
                                        .focused($isSearchFocused)
                                }
                            }
                        }

                        if let err = actionError ?? store.errorMessage, !err.isEmpty {
                            SettingsBannerView(text: err, tone: .danger)
                        }

                        if store.isLoadingChannels && store.channels.isEmpty && store.officialChannels.isEmpty {
                            HStack { Spacer(); ProgressView().tint(tokens.ink3); Spacer() }
                                .padding(.vertical, 40)
                        } else {
                            channelSections
                        }
                    }
                    .frame(maxWidth: 672, alignment: .leading)
                    .padding(.horizontal, 16)
                    .padding(.top, 4)
                    .padding(.bottom, 40)
                    .frame(maxWidth: .infinity)
                }
                .refreshable {
                    await store.loadChannelsBundle()
                }

                if showResetConfirm {
                    MochyConfirmDialog(
                        title: "重置渠道？",
                        message: "将删除你添加的所有渠道及其 API Key，服务端配置的渠道不受影响。",
                        confirmLabel: "重置渠道",
                        isDestructive: true,
                        isBusy: isResetting,
                        onCancel: { showResetConfirm = false },
                        onConfirm: { Task { await performReset() } }
                    )
                }
            }
        }
        .task {
            await store.loadChannelsBundle()
        }
    }

    @ViewBuilder
    private var channelSections: some View {
        if !enabledChannels.isEmpty || !filteredOfficialChannels.isEmpty {
            MochySettingsGroup(title: "已启用 · 按顺序尝试") {
                ForEach(filteredOfficialChannels) { official in
                    OfficialChannelRowView(official: official) {
                        tactile.branchSwitchTick()
                        onSelectOfficialChannel(official.id)
                    }
                }

                ForEach(Array(enabledChannels.enumerated()), id: \.element.id) { index, channel in
                    UserChannelRowView(
                        channel: channel,
                        balance: store.balancesByChannelId[channel.channelId],
                        index: index,
                        totalInGroup: enabledChannels.count,
                        canReorder: trimmedSearch.isEmpty && enabledChannels.count > 1,
                        isSwitching: switchingIDs.contains(channel.channelId),
                        isReordering: isReordering,
                        onTap: {
                            tactile.branchSwitchTick()
                            onSelectChannel(channel.channelId)
                        },
                        onToggle: { next in
                            tactile.modeToggle()
                            Task { await toggleChannel(channel, enabled: next) }
                        },
                        onMove: { delta in
                            Task { await moveEnabledChannel(from: index, offset: delta) }
                        }
                    )
                }
            }
        }

        if store.channels.isEmpty {
            emptyUserChannelsCard
        }

        if !disabledChannels.isEmpty {
            MochySettingsGroup(title: "未启用") {
                ForEach(disabledChannels) { channel in
                    UserChannelRowView(
                        channel: channel,
                        balance: store.balancesByChannelId[channel.channelId],
                        index: 0,
                        totalInGroup: 0,
                        canReorder: false,
                        isSwitching: switchingIDs.contains(channel.channelId),
                        isReordering: false,
                        onTap: {
                            tactile.branchSwitchTick()
                            onSelectChannel(channel.channelId)
                        },
                        onToggle: { next in
                            tactile.modeToggle()
                            Task { await toggleChannel(channel, enabled: next) }
                        },
                        onMove: { _ in }
                    )
                }
            }
        }

        if !store.channels.isEmpty {
            VStack(alignment: .leading, spacing: 6) {
                Button("重置渠道") {
                    tactile.modeToggle()
                    showResetConfirm = true
                }
                .buttonStyle(MochyButtonStyle(.danger, size: .lg))

                Text("删除你添加的所有渠道及其 API Key，服务端配置的渠道不受影响。")
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink3)
            }
            .padding(.horizontal, 8)
            .padding(.top, 8)
        }
    }

    private var emptyUserChannelsCard: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text("还没有自有渠道。添加一个渠道，粘贴它的 API Key 就能用。")
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink2)
                .padding(.horizontal, 10)

            Button {
                tactile.modeToggle()
                onAddChannel()
            } label: {
                HStack(spacing: 8) {
                    MochyHugeicon(.plus, size: 15).foregroundStyle(tokens.accentInk)
                    Text("添加渠道").font(MochyFont.body).foregroundStyle(tokens.accentInk)
                    Spacer(minLength: 0)
                }
                .padding(.horizontal, 10)
                .frame(minHeight: 48)
            }
            .buttonStyle(MochyFlatRowButtonStyle(cornerRadius: 8))
        }
    }

    private func toggleChannel(_ channel: AdminChannel, enabled: Bool) async {
        actionError = nil
        switchingIDs.insert(channel.channelId)
        defer { switchingIDs.remove(channel.channelId) }
        do {
            try await store.updateChannel(
                id: channel.channelId,
                UpdateChannelRequest(version: channel.version, enabled: enabled)
            )
        } catch {
            actionError = error.localizedDescription
        }
    }

    private func moveEnabledChannel(from index: Int, offset: Int) async {
        let target = index + offset
        guard enabledChannels.indices.contains(index), enabledChannels.indices.contains(target) else { return }
        actionError = nil
        isReordering = true
        defer { isReordering = false }
        var orderedEnabled = enabledChannels
        orderedEnabled.swapAt(index, target)
        let ids = orderedEnabled.map(\.channelId) + disabledChannels.map(\.channelId)
        do {
            try await store.reorderChannels(ids: ids)
            tactile.thinkingDetent()
        } catch {
            actionError = error.localizedDescription
        }
    }

    private func performReset() async {
        actionError = nil
        isResetting = true
        defer {
            isResetting = false
            showResetConfirm = false
        }
        do {
            try await store.resetChannels()
            tactile.swipeThresholdSnap()
        } catch {
            actionError = error.localizedDescription
        }
    }
}
