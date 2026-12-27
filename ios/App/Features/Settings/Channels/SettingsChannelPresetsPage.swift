import MochyCore
import SwiftUI

/// Section 4 — 渠道预设选择页 (`ChannelPresetPicker.vue`):
/// 3 grouped grids (`中转与聚合`, `国内厂商`, `海外厂商`) + custom `其他服务`.
struct SettingsChannelPresetsPage: View {
    let onSelectPreset: (String?) -> Void

    @Environment(SettingsAdminStore.self) private var store
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @State private var isLoading = false

    private var configuredPresetIDs: Set<String> {
        Set(store.channels.compactMap(\.presetId))
    }

    private let gridColumns = [
        GridItem(.flexible(), spacing: 8),
        GridItem(.flexible(), spacing: 8),
    ]

    var body: some View {
        SettingsSubPageShell("添加渠道") {
            ScrollView {
                VStack(alignment: .leading, spacing: 24) {
                    Text("选你拿到 Key 的地方，地址和格式会自动填好。")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink2)
                        .padding(.horizontal, 8)

                    if isLoading && store.channelPresets.isEmpty {
                        skeletonGroups
                    } else {
                        presetGroup(title: "中转与聚合", group: .relay)
                        presetGroup(title: "国内厂商", group: .cn)
                        presetGroup(title: "海外厂商", group: .intl)
                    }

                    MochySettingsGroup(title: "自定义") {
                        Button {
                            tactile.branchSwitchTick()
                            onSelectPreset(nil)
                        } label: {
                            HStack(spacing: 12) {
                                RoundedRectangle(cornerRadius: 8, style: .continuous)
                                    .fill(tokens.fill2)
                                    .frame(width: 32, height: 32)
                                    .overlay {
                                        MochyHugeicon(.server, size: 16)
                                            .foregroundStyle(tokens.ink2)
                                    }

                                VStack(alignment: .leading, spacing: 2) {
                                    Text("其他服务")
                                        .font(MochyFont.body)
                                        .foregroundStyle(tokens.ink)
                                    Text("自己填写地址和接口格式")
                                        .font(MochyFont.caption)
                                        .foregroundStyle(tokens.ink2)
                                }

                                Spacer(minLength: 8)

                                MochyHugeicon(.chevronRight, size: 16)
                                    .foregroundStyle(tokens.ink3)
                            }
                            .padding(.horizontal, 10)
                            .padding(.vertical, 10)
                            .frame(minHeight: 56, alignment: .leading)
                        }
                        .buttonStyle(MochyFlatRowButtonStyle(cornerRadius: 10))
                    }
                }
                .frame(maxWidth: 672, alignment: .leading)
                .padding(.horizontal, 16)
                .padding(.top, 4)
                .padding(.bottom, 40)
                .frame(maxWidth: .infinity)
            }
        }
        .task {
            isLoading = true
            await store.loadChannelPresets()
            isLoading = false
        }
    }

    @ViewBuilder
    private func presetGroup(title: String, group: ChannelPresetGroup) -> some View {
        let items = store.channelPresets.filter { $0.group == group }
        if !items.isEmpty {
            MochySettingsGroup(title: title) {
                LazyVGrid(columns: gridColumns, spacing: 8) {
                    ForEach(items) { preset in
                        presetCard(preset)
                    }
                }
                .padding(.horizontal, 4)
            }
        }
    }

    private func presetCard(_ preset: ChannelPreset) -> some View {
        let alreadyAdded = configuredPresetIDs.contains(preset.id)
        let shape = RoundedRectangle(cornerRadius: 12, style: .continuous)

        return Button {
            tactile.branchSwitchTick()
            onSelectPreset(preset.id)
        } label: {
            HStack(spacing: 10) {
                ChannelAvatarView(
                    name: preset.name,
                    baseURL: preset.baseUrl,
                    presetId: preset.id,
                    isOfficial: false,
                    size: 32
                )

                VStack(alignment: .leading, spacing: 2) {
                    Text(preset.name)
                        .font(MochyFont.bodyMedium)
                        .foregroundStyle(tokens.ink)
                        .lineLimit(1)

                    if alreadyAdded {
                        Text("已添加")
                            .font(MochyFont.labelSm)
                            .foregroundStyle(tokens.accentInk)
                    } else if let host = URL(string: preset.baseUrl)?.host {
                        Text(host)
                            .font(MochyFont.labelSm)
                            .foregroundStyle(tokens.ink3)
                            .lineLimit(1)
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }
            .padding(.horizontal, 12)
            .frame(minHeight: 60)
            .background(tokens.fill1, in: shape)
            .contentShape(shape)
        }
        .buttonStyle(.plain)
    }

    private var skeletonGroups: some View {
        VStack(alignment: .leading, spacing: 20) {
            skeletonSection(title: "中转与聚合", count: 3)
            skeletonSection(title: "国内厂商", count: 5)
            skeletonSection(title: "海外厂商", count: 4)
        }
    }

    private func skeletonSection(title: String, count: Int) -> some View {
        MochySettingsGroup(title: title) {
            LazyVGrid(columns: gridColumns, spacing: 8) {
                ForEach(0..<count, id: \.self) { _ in
                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                        .fill(tokens.fill1)
                        .frame(height: 60)
                }
            }
            .padding(.horizontal, 4)
        }
    }
}
