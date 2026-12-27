import MochyCore
import SwiftUI

/// Single port preview grant card inside `EnvironmentPreviewsTabView`.
struct EnvironmentPreviewCardView: View {
    let grant: PreviewGrant
    let nowMs: Double
    let isOpening: Bool
    let isCopied: Bool
    let isRevoking: Bool
    let onOpen: () -> Void
    let onCopy: () -> Void
    let onRevoke: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        let expired = EnvironmentDisplay.isPreviewExpired(grant.expiresAt, nowMs: nowMs)
        let title = (grant.title?.isEmpty == false) ? grant.title! : "端口 :\(grant.port)"
        let pathSuffix = grant.initialPath != "/" ? grant.initialPath : ""
        let portLabel = ":\(grant.port)\(pathSuffix)"
        let shape = RoundedRectangle(cornerRadius: 8, style: .continuous)

        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 8) {
                StatusLampView(kind: expired ? .idle : .ok, size: 6)

                Text(title)
                    .font(MochyFont.bodyMedium)
                    .foregroundStyle(tokens.ink)
                    .lineLimit(1)

                Text(portLabel)
                    .font(MochyFont.metaMono)
                    .foregroundStyle(tokens.ink2)
                    .padding(.horizontal, 6)
                    .frame(minHeight: 18)
                    .background(
                        RoundedRectangle(cornerRadius: 4, style: .continuous)
                            .fill(tokens.fill2)
                    )

                Spacer(minLength: 4)

                if expired {
                    MochyBadgeView("已过期", tone: .neutral)
                } else {
                    Text(EnvironmentDisplay.formatPreviewRemaining(grant.expiresAt, nowMs: nowMs))
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink2)
                        .lineLimit(1)
                }
            }

            HStack(spacing: 8) {
                Button(action: onOpen) {
                    HStack(spacing: 5) {
                        if isOpening {
                            ProgressView()
                                .controlSize(.small)
                        } else {
                            MochyHugeicon(.arrowUpRight, size: 14)
                        }
                        Text("打开预览")
                    }
                }
                .buttonStyle(MochyButtonStyle(.quiet, size: .sm))
                .disabled(expired || isOpening)

                if !expired {
                    Button(action: onCopy) {
                        HStack(spacing: 5) {
                            if isCopied {
                                MochyHugeicon(.check, size: 14)
                                    .foregroundStyle(tokens.okInk)
                                Text("已复制")
                                    .foregroundStyle(tokens.okInk)
                            } else {
                                MochyHugeicon(.copy, size: 14)
                                Text("复制")
                            }
                        }
                    }
                    .buttonStyle(MochyButtonStyle(.ghost, size: .sm))
                }

                Spacer(minLength: 0)

                Button(action: onRevoke) {
                    HStack(spacing: 5) {
                        if isRevoking {
                            ProgressView()
                                .controlSize(.small)
                        } else {
                            MochyHugeicon(.trash2, size: 14)
                        }
                        Text("停止")
                    }
                }
                .buttonStyle(MochyButtonStyle(.ghostDanger, size: .sm))
                .disabled(isRevoking)
            }
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 12)
        .background(shape.fill(expired ? .clear : tokens.fill1))
        .overlay {
            if expired {
                shape.strokeBorder(tokens.line, lineWidth: 1)
            }
        }
        .opacity(expired ? 0.7 : 1.0)
    }
}
