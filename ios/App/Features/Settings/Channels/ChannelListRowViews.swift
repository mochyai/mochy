import MochyCore
import SwiftUI

/// Reusable channel brand tile (`32pt` list / `48pt` detail) using `BrandMarkView(isTile: true)`
/// and `ChannelIconResolver`.
struct ChannelAvatarView: View {
    let name: String
    let baseURL: String?
    let presetId: String?
    let isOfficial: Bool
    var size: CGFloat = 32

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        let radius = size >= 44 ? 12.0 : 8.0
        let shape = RoundedRectangle(cornerRadius: radius, style: .continuous)
        if let vendor = ChannelIconResolver.vendor(
            name: name,
            baseURL: baseURL,
            presetId: presetId,
            isOfficial: isOfficial
        ) {
            BrandMarkView(vendor: vendor, isTile: true)
                .frame(width: size, height: size)
                .clipShape(shape)
        } else {
            let initial = String(name.trimmingCharacters(in: .whitespaces).prefix(1)).uppercased()
            shape
                .fill(tokens.fill2)
                .frame(width: size, height: size)
                .overlay {
                    Text(initial.isEmpty ? "C" : initial)
                        .font(MochyFont.custom(size: size * 0.44, weight: .semibold))
                        .foregroundStyle(tokens.ink2)
                }
        }
    }
}

/// Official read-only channel row inside `SettingsChannelsPage`.
struct OfficialChannelRowView: View {
    let official: OfficialChannel
    let onTap: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        Button(action: onTap) {
            HStack(spacing: 12) {
                ChannelAvatarView(name: official.name, baseURL: nil, presetId: nil, isOfficial: true, size: 32)

                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 6) {
                        Text(official.name)
                            .font(MochyFont.body)
                            .foregroundStyle(tokens.ink)
                            .lineLimit(1)

                        MochyBadgeView(official.label.isEmpty ? "官方" : official.label, tone: .accent)
                    }

                    HStack(spacing: 6) {
                        StatusLampView(kind: official.isExhausted ? .warn : .ok, size: 6)
                        if official.isExhausted {
                            Text("余额用尽 · 将被跳过")
                                .font(MochyFont.caption)
                                .foregroundStyle(tokens.warnInk)
                        } else {
                            Text("\(official.models.count) 个模型")
                                .font(MochyFont.caption)
                                .foregroundStyle(tokens.ink2)
                        }
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)

                if let balance = official.balance {
                    Text(String(format: "$%.2f", balance))
                        .font(MochyFont.metaMono)
                        .foregroundStyle(balance <= 0 ? tokens.warnInk : tokens.inkSoft)
                }

                MochyHugeicon(.chevronRight, size: 16)
                    .foregroundStyle(tokens.ink3)
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 10)
            .frame(minHeight: 56, alignment: .leading)
        }
        .buttonStyle(MochyFlatRowButtonStyle(cornerRadius: 8))
    }
}

/// User channel row inside `SettingsChannelsPage` with reorder arrows, balance & toggle.
struct UserChannelRowView: View {
    let channel: AdminChannel
    let balance: ChannelBalance?
    let index: Int
    let totalInGroup: Int
    let canReorder: Bool
    let isSwitching: Bool
    let isReordering: Bool
    let onTap: () -> Void
    let onToggle: @MainActor @Sendable (Bool) -> Void
    let onMove: (Int) -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        let unlinkedCount = channel.bindings.filter { $0.modelId.isEmpty }.count
        let host = URL(string: channel.baseUrl)?.host ?? channel.baseUrl

        HStack(spacing: 6) {
            if canReorder {
                VStack(spacing: 0) {
                    Button { onMove(-1) } label: {
                        MochyHugeicon(.chevronUp, size: 12)
                            .foregroundStyle(index > 0 ? tokens.ink2 : tokens.ink3.opacity(0.35))
                            .frame(width: 24, height: 20)
                    }
                    .buttonStyle(.plain)
                    .disabled(index == 0 || isReordering)

                    Button { onMove(1) } label: {
                        MochyHugeicon(.chevronDown, size: 12)
                            .foregroundStyle(index < totalInGroup - 1 ? tokens.ink2 : tokens.ink3.opacity(0.35))
                            .frame(width: 24, height: 20)
                    }
                    .buttonStyle(.plain)
                    .disabled(index >= totalInGroup - 1 || isReordering)
                }
            }

            Button(action: onTap) {
                HStack(spacing: 10) {
                    ChannelAvatarView(
                        name: channel.name,
                        baseURL: channel.baseUrl,
                        presetId: channel.presetId,
                        isOfficial: false,
                        size: 32
                    )
                    .opacity(channel.enabled ? 1 : 0.5)

                    VStack(alignment: .leading, spacing: 3) {
                        HStack(spacing: 6) {
                            Text(channel.name)
                                .font(MochyFont.body)
                                .foregroundStyle(channel.enabled ? tokens.ink : tokens.ink2)
                                .lineLimit(1)

                            if !channel.hasApiKey {
                                MochyBadgeView("无 Key", tone: .neutral)
                            }
                        }

                        HStack(spacing: 6) {
                            StatusLampView(kind: channel.enabled ? .ok : .idle, size: 6)
                            if unlinkedCount > 0 {
                                Text("\(unlinkedCount) 个未关联")
                                    .font(MochyFont.caption)
                                    .foregroundStyle(tokens.warnInk)
                            }
                            Text(channelSummary(host: host))
                                .font(MochyFont.caption)
                                .foregroundStyle(tokens.ink2)
                                .lineLimit(1)
                                .truncationMode(.middle)
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)

                    if let balance, !balance.amount.isEmpty {
                        Text("\(balance.currency)\(balance.amount)")
                            .font(MochyFont.metaMono)
                            .foregroundStyle(balance.low == true ? tokens.warnInk : tokens.inkSoft)
                    }
                }
                .padding(.vertical, 10)
                .padding(.leading, canReorder ? 2 : 10)
                .contentShape(Rectangle())
            }
            .buttonStyle(MochyFlatRowButtonStyle(cornerRadius: 8))

            MochySwitchView(
                isOn: Binding(get: { channel.enabled }, set: onToggle),
                isDisabled: isSwitching
            )
            .accessibilityLabel("启用 \(channel.name)")

            MochyHugeicon(.chevronRight, size: 16)
                .foregroundStyle(tokens.ink3)
                .padding(.trailing, 8)
        }
        .frame(minHeight: 56)
    }

    private func channelSummary(host: String) -> String {
        var parts: [String] = []
        if !host.isEmpty { parts.append(host) }
        parts.append("\(channel.bindings.count) 个模型")
        if channel.executionMode == .machine { parts.append("我的电脑") }
        return parts.joined(separator: " · ")
    }
}
