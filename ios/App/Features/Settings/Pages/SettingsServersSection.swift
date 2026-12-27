import MochyCore
import SwiftUI

/// Flat `.ms-group` section listing connected servers and the `.ms-action-add` row,
/// with in-app confirmation before removing a server (`SET-IOS-01`).
struct SettingsServersSection: View {
    let servers: [ServerProfile]
    let activeServerID: UUID?
    var isBusy: Bool = false
    let onSwitch: (UUID) -> Void
    let onRemove: (UUID) -> Void
    let onAdd: () -> Void

    @Environment(\.mochyTokens) private var tokens
    @State private var pendingRemoval: ServerProfile?

    var body: some View {
        let canRemove = servers.count > 1

        MochySettingsGroup(title: "服务器连接") {
            ForEach(servers) { server in
                let isActive = activeServerID == server.id
                serverRow(server, isActive: isActive, canRemove: canRemove)
            }

            Button(action: onAdd) {
                HStack(spacing: 8) {
                    MochyHugeicon(.plus, size: 15)
                        .foregroundStyle(tokens.accentInk)

                    Text("添加服务器")
                        .font(MochyFont.body)
                        .foregroundStyle(tokens.accentInk)

                    Spacer(minLength: 0)
                }
                .padding(.horizontal, 10)
                .frame(minHeight: 48)
            }
            .buttonStyle(MochyFlatRowButtonStyle())
            .disabled(isBusy)
            .accessibilityIdentifier("settings.addServerButton")
        }
        .overlay {
            if let server = pendingRemoval {
                MochyConfirmDialog(
                    title: "移除服务器「\(server.name)」？",
                    message: "将清除该服务器在本机保存的登录凭据，可随时重新添加连接。",
                    confirmLabel: "移除",
                    isDestructive: true,
                    isBusy: isBusy,
                    onCancel: { pendingRemoval = nil },
                    onConfirm: {
                        let targetID = server.id
                        pendingRemoval = nil
                        onRemove(targetID)
                    }
                )
            }
        }
    }

    private func serverRow(_ server: ServerProfile, isActive: Bool, canRemove: Bool) -> some View {
        HStack(spacing: 4) {
            Button {
                guard !isActive, !isBusy else { return }
                onSwitch(server.id)
            } label: {
                HStack(spacing: 12) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text(server.name)
                            .font(MochyFont.body)
                            .foregroundStyle(tokens.ink)
                            .lineLimit(1)

                        Text(server.origin.absoluteString)
                            .font(MochyFont.caption)
                            .foregroundStyle(isActive ? tokens.ink2 : tokens.ink3)
                            .lineLimit(1)
                            .truncationMode(.middle)
                    }

                    Spacer(minLength: 8)

                    if isActive {
                        MochyHugeicon(.check, size: 15)
                            .foregroundStyle(tokens.accent)
                            .accessibilityLabel("当前服务器")
                    }
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 8)
                .frame(minHeight: 56, alignment: .leading)
                .contentShape(Rectangle())
            }
            .buttonStyle(MochyFlatRowButtonStyle(isSelected: false))
            .disabled(isBusy)

            if canRemove {
                Button {
                    pendingRemoval = server
                } label: {
                    MochyHugeicon(.trash2, size: 15)
                        .foregroundStyle(tokens.ink3)
                        .frame(width: 40, height: 40)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .disabled(isBusy)
                .accessibilityLabel("移除服务器 \(server.name)")
                .padding(.trailing, 4)
            }
        }
        .background(
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .fill(isActive ? tokens.fill2 : .clear)
        )
        .mochyElevationIf(isActive, .elev0)
    }
}
