import SwiftUI

/// Shared calm sleeping empty state used by `EnvironmentFilesTabView` and `EnvironmentTerminalTabView`.
struct EnvironmentSleepingStateView: View {
    let title: String
    let subtitle: String?
    let actionLabel: String
    let actionIcon: MochyIconName
    let actionVariant: MochyButtonVariant
    let isBusy: Bool
    let onAction: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        VStack(spacing: 12) {
            MochyHugeicon(.moon, size: 20)
                .foregroundStyle(tokens.ink2)
                .frame(width: 44, height: 44)
                .background(
                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                        .fill(tokens.fill1)
                )

            Text(title)
                .font(MochyFont.bodyMedium)
                .foregroundStyle(tokens.ink)

            if let subtitle, !subtitle.isEmpty {
                Text(subtitle)
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink2)
                    .multilineTextAlignment(.center)
            }

            Button(action: onAction) {
                HStack(spacing: 6) {
                    if isBusy {
                        ProgressView()
                            .controlSize(.small)
                            .tint(actionVariant == .primary ? tokens.primaryButtonFg : tokens.ink2)
                    } else {
                        MochyHugeicon(actionIcon, size: 15)
                    }
                    Text(actionLabel)
                }
            }
            .buttonStyle(MochyButtonStyle(actionVariant, size: .md))
            .disabled(isBusy)
            .padding(.top, 4)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .padding(.horizontal, 24)
        .padding(.vertical, 48)
    }
}
