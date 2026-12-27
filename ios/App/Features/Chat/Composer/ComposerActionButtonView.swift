import MochyCore
import SwiftUI

/// Morphological `32×32pt` circular action button (`T-40`):
/// - Edit confirm (`Check`), running Stop square, interrupted Continue (`Play`), or Send (`MochySendIcon`).
/// - Preserves `44×44pt` touch hit area and exact `MochyMotion.fade` state transitions.
struct ComposerActionButtonView: View {
    let isEditing: Bool
    let isStreaming: Bool
    let isStopping: Bool
    let canContinue: Bool
    let isPureImageModel: Bool
    let hasText: Bool
    let hasReadyAttachments: Bool
    let isUploadingAny: Bool
    let hasAttachmentErrors: Bool
    var isSubmitting: Bool = false

    let onSend: () -> Void
    let onSubmitEdit: () -> Void
    let onStop: () -> Void
    let onContinue: () -> Void

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var hasContent: Bool { hasText || hasReadyAttachments }

    var body: some View {
        if isEditing {
            let enabled = hasContent && !isSubmitting && !isUploadingAny && !hasAttachmentErrors
            buttonShell(
                background: enabled ? tokens.primaryButtonBg : tokens.fill2,
                enabled: enabled,
                label: "确认编辑",
                identifier: "composer.sendButton",
                action: onSubmitEdit
            ) {
                MochyHugeicon(.check, size: 16)
                    .foregroundStyle(enabled ? tokens.primaryButtonFg : tokens.ink3)
            }
        } else if isStreaming && !hasContent {
            buttonShell(
                background: tokens.fill2,
                enabled: !isStopping,
                label: "停止",
                identifier: "composer.stopButton",
                action: onStop
            ) {
                RoundedRectangle(cornerRadius: 2.5, style: .continuous)
                    .fill(tokens.danger)
                    .frame(width: 11, height: 11)
            }
            .opacity(isStopping ? 0.6 : 1.0)
        } else if !hasContent && canContinue {
            buttonShell(
                background: tokens.ok,
                enabled: true,
                label: "继续运行",
                identifier: "composer.continueButton",
                action: onContinue
            ) {
                MochyHugeicon(.play, size: 14)
                    .foregroundStyle(tokens.onOk)
            }
        } else {
            let contentSatisfied = isPureImageModel ? hasText : hasContent
            let enabled = contentSatisfied && !isSubmitting && !isUploadingAny && !hasAttachmentErrors
            buttonShell(
                background: enabled ? tokens.primaryButtonBg : tokens.fill2,
                enabled: enabled,
                label: isStreaming ? "加入队列" : "发送",
                identifier: "composer.sendButton",
                action: onSend
            ) {
                MochySendIcon(size: 16)
                    .foregroundStyle(enabled ? tokens.primaryButtonFg : tokens.ink3)
            }
        }
    }

    private func buttonShell<Icon: View>(
        background: Color,
        enabled: Bool,
        label: String,
        identifier: String,
        action: @escaping () -> Void,
        @ViewBuilder icon: () -> Icon
    ) -> some View {
        Button(action: action) {
            icon()
                .frame(width: 32, height: 32)
                .background(background, in: Circle())
                .frame(width: 44, height: 44)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .padding(-6)
        .disabled(!enabled)
        .animation(reduceMotion ? nil : MochyMotion.fade, value: enabled)
        .accessibilityLabel(label)
        .accessibilityIdentifier(identifier)
    }
}
