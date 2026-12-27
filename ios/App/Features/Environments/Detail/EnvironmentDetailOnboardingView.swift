import SwiftUI

/// 0-VM smooth 1-click onboarding card inside `EnvironmentDetailView`.
struct EnvironmentDetailOnboardingView: View {
    let sandboxesEnabled: Bool
    let creating: Bool
    let errorMessage: String?
    let showBackButton: Bool
    var showMasterToggle: Bool = false
    let onBack: () -> Void
    var onToggleMaster: () -> Void = {}
    let onCreateFirstWorkspace: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        ZStack(alignment: .topLeading) {
            if showBackButton {
                Button(action: onBack) {
                    MochyHugeicon(.chevronLeft, size: 20)
                        .foregroundStyle(tokens.ink2)
                        .frame(width: 44, height: 44)
                        .contentShape(Circle())
                }
                .buttonStyle(.plain)
                .padding(.leading, 8)
                .padding(.top, 8)
                .accessibilityLabel("返回环境列表")
            } else if showMasterToggle {
                RegularCollapsedGlassNavCapsuleView(onToggleMaster: onToggleMaster)
                    .padding(.leading, 12)
                    .padding(.top, 8)
            }

            VStack {
                Spacer()
                VStack(spacing: 16) {
                    MochyHugeicon(.server, size: 22)
                        .foregroundStyle(tokens.accentInk)
                        .frame(width: 48, height: 48)
                        .background(
                            RoundedRectangle(cornerRadius: 12, style: .continuous)
                                .fill(tokens.accentFill1)
                        )

                    Text("还没有工作区")
                        .font(MochyFont.pageTitle)
                        .foregroundStyle(tokens.ink)

                    if sandboxesEnabled {
                        Button(action: onCreateFirstWorkspace) {
                            HStack(spacing: 6) {
                                if creating {
                                    ProgressView()
                                        .controlSize(.small)
                                        .tint(tokens.primaryButtonFg)
                                } else {
                                    MochyHugeicon(.plus, size: 16)
                                }
                                Text("创建工作区")
                            }
                        }
                        .buttonStyle(MochyButtonStyle(.primary, size: .lg))
                        .disabled(creating)
                    }

                    if let errorMessage, !errorMessage.isEmpty {
                        Text(errorMessage)
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.dangerInk)
                            .multilineTextAlignment(.center)
                    }
                }
                .padding(.horizontal, 28)
                .padding(.vertical, 32)
                .frame(maxWidth: 360)
                .background(
                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                        .fill(tokens.fill1)
                )
                .padding(.horizontal, 24)
                Spacer()
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
    }
}
