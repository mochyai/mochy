import MochyCore
import SwiftUI

struct ShareExtensionRootView: View {
    @Bindable var controller: ShareExtensionController
    let onCancel: () -> Void
    let onSubmit: (Bool) -> Void

    @Environment(\.colorScheme) private var colorScheme
    @FocusState private var isComposerFocused: Bool

    private var tokens: MochyTokens {
        MochyTokens.derive(
            preset: controller.accentPreset,
            isDark: colorScheme == .dark,
            lightStyle: controller.lightStyle,
            showShadow: controller.showShadow
        )
    }

    var body: some View {
        let resolvedTokens = tokens
        GeometryReader { proxy in
            let isShortHeight = proxy.size.height < 520
            let horizontalPad: CGFloat = proxy.size.width >= 560 ? 20 : 16
            let maxContentWidth: CGFloat = 520

            VStack(spacing: 0) {
                topBar(
                    tokens: resolvedTokens,
                    isShortHeight: isShortHeight,
                    horizontalPad: horizontalPad,
                    maxContentWidth: maxContentWidth
                )
                hairline(tokens: resolvedTokens)

                ScrollView {
                    VStack(alignment: .leading, spacing: isShortHeight ? 12 : 16) {
                        if let errorMessage = controller.errorMessage {
                            errorBanner(message: errorMessage, tokens: resolvedTokens)
                        }

                        composerWell(tokens: resolvedTokens, isShortHeight: isShortHeight)

                        if controller.isExtracting {
                            extractingRow(tokens: resolvedTokens)
                        }

                        if !controller.images.isEmpty || !controller.files.isEmpty {
                            ShareAttachmentStripView(
                                images: controller.images,
                                files: controller.files,
                                onRemoveImage: { controller.removeImage(id: $0) },
                                onRemoveFile: { controller.removeFile(id: $0) }
                            )
                        }

                        ShareTargetSectionView(
                            recentConversations: controller.recentConversations,
                            selectedBranchId: $controller.selectedBranchId
                        )
                    }
                    .frame(maxWidth: maxContentWidth, alignment: .leading)
                    .padding(.horizontal, horizontalPad)
                    .padding(.vertical, isShortHeight ? 10 : 16)
                    .frame(maxWidth: .infinity, alignment: .center)
                }
                .scrollDismissesKeyboard(.interactively)

                hairline(tokens: resolvedTokens)
                bottomBar(
                    tokens: resolvedTokens,
                    isShortHeight: isShortHeight,
                    horizontalPad: horizontalPad,
                    maxContentWidth: maxContentWidth
                )
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
        .background {
            MochyWindowCanvas()
                .ignoresSafeArea()
        }
        .environment(\.mochyTokens, resolvedTokens)
    }

    // MARK: - Top Bar

    private func topBar(
        tokens: MochyTokens,
        isShortHeight: Bool,
        horizontalPad: CGFloat,
        maxContentWidth: CGFloat
    ) -> some View {
        HStack(spacing: 12) {
            Button(action: onCancel) {
                Text("取消")
                    .mochyTextStyle(.body)
                    .foregroundStyle(tokens.ink2)
                    .padding(.vertical, 6)
            }
            .buttonStyle(.plain)
            .disabled(controller.isSubmitting)

            Spacer(minLength: 8)

            HStack(spacing: 8) {
                BrandMarkView(vendor: .mochy)
                    .frame(width: 24, height: 24)
                    .clipShape(RoundedRectangle(cornerRadius: 6, style: .continuous))

                VStack(alignment: .leading, spacing: 1) {
                    Text("分享到 Mochy")
                        .mochyTextStyle(.bodyMedium)
                        .foregroundStyle(tokens.ink)
                        .lineLimit(1)

                    if let serverName = controller.serverName {
                        Text(serverName)
                            .mochyTextStyle(.meta)
                            .foregroundStyle(tokens.ink3)
                            .lineLimit(1)
                    }
                }
            }

            Spacer(minLength: 8)

            let isPrimaryActive = controller.canSubmit || controller.isSubmitting
            Button {
                isComposerFocused = false
                onSubmit(true)
            } label: {
                HStack(spacing: 5) {
                    if controller.isSubmitting {
                        ProgressView()
                            .tint(tokens.primaryButtonFg)
                            .controlSize(.mini)
                    } else {
                        MochyHugeicon(.send, size: 14)
                    }
                    Text("发送")
                        .mochyTextStyle(.captionMedium)
                }
                .foregroundStyle(isPrimaryActive ? tokens.primaryButtonFg : tokens.ink3)
                .padding(.horizontal, 14)
                .padding(.vertical, 7)
                .background(
                    isPrimaryActive ? tokens.primaryButtonBg : tokens.fill2,
                    in: Capsule()
                )
            }
            .buttonStyle(.plain)
            .disabled(!controller.canSubmit)
        }
        .frame(maxWidth: maxContentWidth)
        .padding(.horizontal, horizontalPad)
        .padding(.vertical, isShortHeight ? 8 : 12)
        .frame(maxWidth: .infinity)
        .background(tokens.plateSolid)
    }

    // MARK: - Error Banner & Composer

    private func errorBanner(message: String, tokens: MochyTokens) -> some View {
        HStack(alignment: .top, spacing: 8) {
            MochyHugeicon(.alertCircle, size: 15)
                .foregroundStyle(tokens.dangerInk)
                .padding(.top, 2)

            Text(message)
                .mochyTextStyle(.caption)
                .foregroundStyle(tokens.dangerInk)
                .frame(maxWidth: .infinity, alignment: .leading)

            Button {
                controller.errorMessage = nil
            } label: {
                MochyHugeicon(.x, size: 14)
                    .foregroundStyle(tokens.dangerInk)
                    .padding(2)
            }
            .buttonStyle(.plain)
            .accessibilityLabel("关闭提示")
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 10)
        .background(
            tokens.dangerSoft,
            in: RoundedRectangle(cornerRadius: 12, style: .continuous)
        )
    }

    private func composerWell(tokens: MochyTokens, isShortHeight: Bool) -> some View {
        TextField(
            "补充说明或直接提问…",
            text: $controller.noteText,
            axis: .vertical
        )
        .focused($isComposerFocused)
        .lineLimit(isShortHeight ? 2...5 : 4...10)
        .mochyTextStyle(.body)
        .foregroundStyle(tokens.ink)
        .tint(tokens.accent)
        .padding(.horizontal, 16)
        .padding(.vertical, isShortHeight ? 10 : 12)
        .background(
            tokens.surface,
            in: RoundedRectangle(cornerRadius: 12, style: .continuous)
        )
        .overlay {
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .strokeBorder(
                    isComposerFocused ? tokens.mark : tokens.lineStrong,
                    lineWidth: isComposerFocused ? 1.25 : 0.75
                )
        }
    }

    private func extractingRow(tokens: MochyTokens) -> some View {
        HStack(spacing: 8) {
            ProgressView()
                .tint(tokens.accent)
                .controlSize(.small)
            Text("正在读取分享内容…")
                .mochyTextStyle(.caption)
                .foregroundStyle(tokens.ink2)
        }
        .padding(.horizontal, 4)
    }

    // MARK: - Bottom Bar

    private func bottomBar(
        tokens: MochyTokens,
        isShortHeight: Bool,
        horizontalPad: CGFloat,
        maxContentWidth: CGFloat
    ) -> some View {
        Button {
            isComposerFocused = false
            onSubmit(false)
        } label: {
            HStack(spacing: 6) {
                MochyHugeicon(.pencilLine, size: 15)
                Text("仅填入输入框")
                    .mochyTextStyle(.bodyMedium)
            }
            .foregroundStyle(controller.canSubmit ? tokens.ink : tokens.ink3)
            .frame(maxWidth: .infinity)
            .padding(.vertical, isShortHeight ? 9 : 11)
            .background(
                tokens.quietButtonBg,
                in: RoundedRectangle(cornerRadius: 12, style: .continuous)
            )
        }
        .buttonStyle(.plain)
        .disabled(!controller.canSubmit)
        .frame(maxWidth: maxContentWidth)
        .padding(.horizontal, horizontalPad)
        .padding(.vertical, isShortHeight ? 8 : 12)
        .frame(maxWidth: .infinity)
        .background(tokens.plateSolid)
    }

    private func hairline(tokens: MochyTokens) -> some View {
        Rectangle()
            .fill(tokens.line)
            .frame(height: 0.5)
    }
}
