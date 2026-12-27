import MochyCore
import SwiftUI

/// Destroy environment confirmation modal (with mandatory checkbox for persistent workspaces)
/// and revoke paired computer confirmation modal.
struct DeleteEnvironmentModalCard: View {
    let env: ContainerDetail
    let submitting: Bool
    let onCancel: () -> Void
    let onConfirm: () -> Void

    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var confirmedCheckbox = false

    private var requiresCheck: Bool { env.isPersistentWorkspace }

    var body: some View {
        MochyWorkspacePlate(cornerRadius: 20) {
            VStack(alignment: .leading, spacing: 16) {
                Text("销毁「\(env.displayName)」？")
                    .font(MochyFont.heading)
                    .foregroundStyle(tokens.ink)

                Text(
                    requiresCheck
                        ? "永久删除此工作区及其磁盘数据，无法恢复。"
                        : "立刻销毁此临时环境及其数据，无法恢复。"
                )
                .font(MochyFont.body)
                .foregroundStyle(tokens.ink2)

                if requiresCheck {
                    Button {
                        tactile.modeToggle()
                        if reduceMotion {
                            confirmedCheckbox.toggle()
                        } else {
                            withAnimation(MochyMotion.pop) {
                                confirmedCheckbox.toggle()
                            }
                        }
                    } label: {
                        HStack(spacing: 10) {
                            ZStack {
                                RoundedRectangle(cornerRadius: 4, style: .continuous)
                                    .fill(confirmedCheckbox ? tokens.primaryButtonBg : .clear)
                                    .overlay {
                                        RoundedRectangle(cornerRadius: 4, style: .continuous)
                                            .strokeBorder(
                                                confirmedCheckbox ? tokens.primaryButtonBg : tokens.edge,
                                                lineWidth: 1.5
                                            )
                                    }
                                if confirmedCheckbox {
                                    MochyHugeicon(.check, size: 12, strokeWidth: 2.2)
                                        .foregroundStyle(tokens.primaryButtonFg)
                                }
                            }
                            .frame(width: 18, height: 18)

                            Text("确认永久销毁此工作区")
                                .font(MochyFont.caption)
                                .foregroundStyle(tokens.ink)

                            Spacer(minLength: 0)
                        }
                        .frame(minHeight: 44)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                }

                HStack(spacing: 10) {
                    Button("取消", action: onCancel)
                        .buttonStyle(MochyButtonStyle(.quiet, size: .md, fullWidth: true))
                        .disabled(submitting)

                    Button(submitting ? "销毁中…" : "销毁") {
                        tactile.swipeThresholdSnap()
                        onConfirm()
                    }
                    .buttonStyle(MochyButtonStyle(.dangerSolid, size: .md, fullWidth: true))
                    .disabled((requiresCheck && !confirmedCheckbox) || submitting)
                }
            }
            .padding(20)
        }
        .frame(maxWidth: 360)
    }
}

struct RevokeMachineModalCard: View {
    let machine: MachineInfo
    let submitting: Bool
    let onCancel: () -> Void
    let onConfirm: () -> Void

    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens

    private var displayName: String {
        machine.name.isEmpty ? machine.hostname : machine.name
    }

    var body: some View {
        MochyWorkspacePlate(cornerRadius: 20) {
            VStack(alignment: .leading, spacing: 16) {
                Text("解绑「\(displayName)」？")
                    .font(MochyFont.heading)
                    .foregroundStyle(tokens.ink)

                Text("解绑后该设备立即断开，需重新配对才能使用。")
                    .font(MochyFont.body)
                    .foregroundStyle(tokens.ink2)

                HStack(spacing: 10) {
                    Button("取消", action: onCancel)
                        .buttonStyle(MochyButtonStyle(.quiet, size: .md, fullWidth: true))
                        .disabled(submitting)

                    Button(submitting ? "解绑中…" : "确认解绑") {
                        tactile.swipeThresholdSnap()
                        onConfirm()
                    }
                    .buttonStyle(MochyButtonStyle(.dangerSolid, size: .md, fullWidth: true))
                    .disabled(submitting)
                }
            }
            .padding(20)
        }
        .frame(maxWidth: 360)
    }
}
