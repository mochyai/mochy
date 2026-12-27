import MochyCore
import SwiftUI

/// Cross-session file references strip embedded between preview body and footer (CS-05).
struct FileSpaceReferencesBarView: View {
    let references: [FileReference]
    let isLoading: Bool
    let onOpenConversation: (String) -> Void

    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        if isLoading || !references.isEmpty {
            VStack(alignment: .leading, spacing: 6) {
                MochyGradientHairline(axis: .horizontal, inset: 16)

                VStack(alignment: .leading, spacing: 6) {
                    HStack(spacing: 6) {
                        MochyHugeicon(.messageSquare, size: 12)
                            .foregroundStyle(tokens.ink3)
                        Text("被 \(references.count) 处会话引用")
                            .font(MochyFont.meta)
                            .foregroundStyle(tokens.ink3)
                        if isLoading {
                            ProgressView()
                                .controlSize(.mini)
                                .tint(tokens.ink3)
                        }
                    }

                    if !references.isEmpty {
                        MochyFlowLayout(spacing: 6) {
                            ForEach(references) { ref in
                                Button {
                                    tactile.branchSwitchTick()
                                    onOpenConversation(ref.branchId)
                                } label: {
                                    HStack(spacing: 4) {
                                        Text(ref.title.isEmpty ? "未命名会话" : ref.title)
                                            .font(MochyFont.caption)
                                            .foregroundStyle(tokens.inkSoft)
                                            .lineLimit(1)
                                        MochyHugeicon(.arrowUpRight, size: 12)
                                            .foregroundStyle(tokens.ink3)
                                    }
                                    .padding(.horizontal, 8)
                                    .padding(.vertical, 6)
                                    .frame(maxWidth: 208, minHeight: 32, alignment: .leading)
                                }
                                .buttonStyle(ReferencePillButtonStyle())
                                .accessibilityLabel(ref.title.isEmpty ? "未命名会话" : ref.title)
                            }
                        }
                    }
                }
                .padding(.horizontal, 16)
                .padding(.vertical, 8)
            }
            .accessibilityElement(children: .contain)
            .accessibilityLabel("跨会话引用")
        }
    }
}

private struct ReferencePillButtonStyle: ButtonStyle {
    @Environment(\.mochyTokens) private var tokens

    func makeBody(configuration: Configuration) -> some View {
        let shape = RoundedRectangle(cornerRadius: 6, style: .continuous)
        configuration.label
            .background(shape.fill(configuration.isPressed ? tokens.fill2 : tokens.fill1))
            .contentShape(shape)
            .animation(MochyMotion.fade, value: configuration.isPressed)
    }
}
