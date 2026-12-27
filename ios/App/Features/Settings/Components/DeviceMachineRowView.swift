import MochyCore
import SwiftUI

/// Single computer row for `DevicesView` with `StatusLampView`, `DeviceOsTagView`,
/// default badge, inline rename editor, and inline revoke confirmation bar.
struct DeviceMachineRowView: View {
    let machine: MachineInfo
    let isHost: Bool
    let isDefault: Bool
    let isRenaming: Bool
    let isRevoking: Bool
    let isRowBusy: Bool
    @Binding var renameDraft: String
    let onSetDefault: () -> Void
    let onStartRename: () -> Void
    let onCommitRename: () -> Void
    let onCancelRename: () -> Void
    let onToggleRevoke: () -> Void
    let onConfirmRevoke: () -> Void

    @Environment(\.mochyTokens) private var tokens
    @FocusState private var isRenameFocused: Bool

    var body: some View {
        let displayName = machine.name.isEmpty ? machine.hostname : machine.name

        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 10) {
                StatusLampView(kind: machine.online ? .ok : .idle, size: 8)

                VStack(alignment: .leading, spacing: 4) {
                    if isRenaming {
                        inlineRenameEditor
                    } else {
                        HStack(spacing: 6) {
                            Text(displayName)
                                .font(MochyFont.body)
                                .foregroundStyle(tokens.ink)
                                .lineLimit(1)

                            if isHost {
                                MochyBadgeView("本机", tone: .neutral)
                            } else if isDefault {
                                MochyBadgeView("默认电脑", tone: .accent)
                            }

                            Text(machine.online ? "在线" : "离线")
                                .font(MochyFont.caption)
                                .foregroundStyle(machine.online ? tokens.okInk : tokens.ink2)
                                .fixedSize()

                            Spacer(minLength: 0)
                        }
                    }

                    HStack(spacing: 8) {
                        DeviceOsTagView(os: machine.os, arch: machine.arch)

                        let detail = subtitleDetail
                        if !detail.isEmpty {
                            Text(detail)
                                .font(MochyFont.caption)
                                .foregroundStyle(tokens.ink2)
                                .lineLimit(1)
                                .truncationMode(.middle)
                        }

                        Spacer(minLength: 0)
                    }
                }

                if !isHost && !isRenaming {
                    HStack(spacing: 2) {
                        if !isDefault {
                            Button("设为默认", action: onSetDefault)
                                .font(MochyFont.captionMedium)
                                .foregroundStyle(tokens.accentInk)
                                .padding(.horizontal, 8)
                                .frame(minHeight: 34)
                                .background(
                                    RoundedRectangle(cornerRadius: 6, style: .continuous)
                                        .fill(tokens.accentFill1)
                                )
                                .buttonStyle(.plain)
                                .disabled(isRowBusy)
                        }

                        Button {
                            onStartRename()
                            isRenameFocused = true
                        } label: {
                            MochyHugeicon(.pencil, size: 15)
                                .foregroundStyle(tokens.ink3)
                                .frame(width: 36, height: 36)
                        }
                        .buttonStyle(.plain)
                        .disabled(isRowBusy)
                        .accessibilityLabel("重命名 \(displayName)")

                        Button(action: onToggleRevoke) {
                            MochyHugeicon(.trash2, size: 15)
                                .foregroundStyle(isRevoking ? tokens.dangerInk : tokens.ink3)
                                .frame(width: 36, height: 36)
                        }
                        .buttonStyle(.plain)
                        .disabled(isRowBusy)
                        .accessibilityLabel("撤销 \(displayName)")
                    }
                }
            }

            if isRevoking {
                VStack(alignment: .leading, spacing: 10) {
                    Text("撤销后该设备会立即断开，需重新配对才能使用。")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.dangerInk)

                    HStack(spacing: 8) {
                        Spacer(minLength: 0)
                        Button("取消", action: onToggleRevoke)
                            .buttonStyle(MochyButtonStyle(.ghost, size: .sm))
                            .disabled(isRowBusy)

                        Button(action: onConfirmRevoke) {
                            HStack(spacing: 6) {
                                if isRowBusy { ProgressView().controlSize(.small).tint(tokens.onDanger) }
                                Text("确认撤销")
                            }
                        }
                        .buttonStyle(MochyButtonStyle(.dangerSolid, size: .sm))
                        .disabled(isRowBusy)
                    }
                }
                .padding(12)
                .background(
                    RoundedRectangle(cornerRadius: 8, style: .continuous)
                        .fill(tokens.dangerSoft)
                )
            }
        }
        .padding(10)
        .frame(maxWidth: .infinity, alignment: .leading)
        .accessibilityIdentifier("deviceRow.\(machine.id)")
    }

    private var inlineRenameEditor: some View {
        HStack(spacing: 6) {
            MochySurfaceInputWell(isFocused: isRenameFocused) {
                TextField("设备名称", text: $renameDraft)
                    .focused($isRenameFocused)
                    .submitLabel(.done)
                    .onSubmit(onCommitRename)
            }

            Button(action: onCommitRename) {
                MochyHugeicon(.check, size: 16)
                    .foregroundStyle(tokens.okInk)
                    .frame(width: 36, height: 36)
            }
            .buttonStyle(.plain)
            .disabled(isRowBusy || renameDraft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)

            Button(action: onCancelRename) {
                MochyHugeicon(.x, size: 16)
                    .foregroundStyle(tokens.ink3)
                    .frame(width: 36, height: 36)
            }
            .buttonStyle(.plain)
            .disabled(isRowBusy)
        }
    }

    private var subtitleDetail: String {
        let host = machine.hostname.trimmingCharacters(in: .whitespacesAndNewlines)
        if isHost { return host }
        let status = machine.online
            ? "当前在线"
            : "最后在线 \(Self.relativeLastSeen(machine.lastSeenAt))"
        return host.isEmpty ? status : "\(host) · \(status)"
    }

    private static func relativeLastSeen(_ date: Date?) -> String {
        guard let date else { return "未知" }
        let minutes = Int(Date().timeIntervalSince(date) / 60)
        if minutes < 1 { return "刚刚" }
        if minutes < 60 { return "\(minutes) 分钟前" }
        let hours = minutes / 60
        if hours < 24 { return "\(hours) 小时前" }
        let days = hours / 24
        if days < 30 { return "\(days) 天前" }
        return date.formatted(date: .numeric, time: .omitted)
    }
}
