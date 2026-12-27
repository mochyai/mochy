import MochyCore
import SwiftUI

/// Computer detail header bar matching `web/src/components/environments/ComputerDetailSection.vue`.
struct ComputerDetailSectionView: View {
    let machine: MachineInfo
    let online: Bool
    let isHost: Bool
    let isDefault: Bool
    let showBackButton: Bool
    var showMasterToggle: Bool = false
    let error: String?
    let onBack: () -> Void
    var onToggleMaster: () -> Void = {}
    let onSetDefault: () -> Void
    let onRename: () -> Void
    let onRevoke: () -> Void

    @Environment(\.mochyTokens) private var tokens

    private var displayName: String {
        machine.name.isEmpty ? machine.hostname : machine.name
    }

    private var deviceInfoSubline: String {
        let host = (!machine.name.isEmpty && machine.name != machine.hostname) ? machine.hostname : ""
        let seen = online ? "" : "最后在线 \(EnvironmentDisplay.formatLastSeen(machine.lastSeenAt))"
        return [host, seen].filter { !$0.isEmpty }.joined(separator: " · ")
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack(alignment: .top, spacing: 10) {
                HStack(alignment: .top, spacing: 6) {
                    if showBackButton {
                        Button(action: onBack) {
                            MochyHugeicon(.chevronLeft, size: 20)
                                .foregroundStyle(tokens.ink2)
                                .frame(width: 44, height: 44)
                                .contentShape(Circle())
                        }
                        .buttonStyle(.plain)
                        .padding(.leading, -10)
                        .accessibilityLabel("返回环境列表")
                    } else if showMasterToggle {
                        RegularCollapsedGlassNavCapsuleView(onToggleMaster: onToggleMaster)
                            .padding(.leading, -4)
                            .padding(.trailing, 4)
                    }

                    VStack(alignment: .leading, spacing: 6) {
                        HStack(spacing: 8) {
                            Text(displayName)
                                .font(MochyFont.pageTitle)
                                .foregroundStyle(tokens.ink)
                                .lineLimit(1)

                            if isHost {
                                MochyBadgeView("本机", tone: .neutral)
                            }

                            if !isHost && isDefault {
                                MochyBadgeView("默认电脑", tone: .accent)
                            }
                        }

                        HStack(spacing: 8) {
                            DeviceOsTagView(os: machine.os, arch: machine.arch)

                            HStack(spacing: 5) {
                                StatusLampView(kind: online ? .ok : .idle, size: 6)
                                Text(online ? "在线" : "离线")
                                    .font(MochyFont.caption)
                                    .foregroundStyle(tokens.ink2)
                            }
                        }

                        if !deviceInfoSubline.isEmpty {
                            Text(deviceInfoSubline)
                                .font(MochyFont.caption)
                                .foregroundStyle(tokens.ink2)
                                .lineLimit(1)
                                .truncationMode(.middle)
                        }
                    }
                    .padding(.top, (showBackButton || showMasterToggle) ? 6 : 0)
                }
                .frame(maxWidth: .infinity, alignment: .leading)

                if !isHost {
                    Menu {
                        if !isDefault {
                            Button {
                                onSetDefault()
                            } label: {
                                Label("设为默认电脑", systemImage: "checkmark.circle")
                            }
                        }

                        Button {
                            onRename()
                        } label: {
                            Label("重命名", systemImage: "pencil")
                        }

                        Divider()

                        Button(role: .destructive) {
                            onRevoke()
                        } label: {
                            Label("断开并解绑", systemImage: "trash")
                        }
                    } label: {
                        MochyHugeicon(.moreVertical, size: 16)
                            .foregroundStyle(tokens.ink2)
                            .frame(width: 44, height: 44)
                            .background(
                                RoundedRectangle(cornerRadius: 8, style: .continuous)
                                    .fill(tokens.fill1)
                            )
                            .contentShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
                    }
                    .accessibilityLabel("设备更多操作")
                }
            }
            .padding(.horizontal, 16)
            .padding(.top, 12)
            .padding(.bottom, 14)

            if let error, !error.isEmpty {
                Text(error)
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.dangerInk)
                    .padding(.horizontal, 12)
                    .padding(.vertical, 8)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(
                        RoundedRectangle(cornerRadius: 8, style: .continuous)
                            .fill(tokens.dangerSoft)
                    )
                    .padding(.horizontal, 16)
                    .padding(.bottom, 10)
            }
        }
    }
}
