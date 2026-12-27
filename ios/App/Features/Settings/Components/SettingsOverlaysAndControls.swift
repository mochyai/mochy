import MochyCore
import SwiftUI

/// Floating sticky save bar matching `web/src/components/settings/ui/SaveBar.vue`.
struct MochySaveBar: View {
    let message: String
    let isError: Bool
    let cancelLabel: String
    let saveLabel: String
    let isSaving: Bool
    let isSaveDisabled: Bool
    let onCancel: () -> Void
    let onSave: () -> Void

    @Environment(\.mochyTokens) private var tokens

    init(
        message: String = "有未保存的修改",
        isError: Bool = false,
        cancelLabel: String = "放弃",
        saveLabel: String = "保存",
        isSaving: Bool = false,
        isSaveDisabled: Bool = false,
        onCancel: @escaping () -> Void,
        onSave: @escaping () -> Void
    ) {
        self.message = message
        self.isError = isError
        self.cancelLabel = cancelLabel
        self.saveLabel = saveLabel
        self.isSaving = isSaving
        self.isSaveDisabled = isSaveDisabled
        self.onCancel = onCancel
        self.onSave = onSave
    }

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: 16, style: .continuous)
        HStack(spacing: 10) {
            Text(message)
                .font(MochyFont.caption)
                .foregroundStyle(isError ? tokens.dangerInk : tokens.ink2)
                .lineLimit(2)
                .frame(maxWidth: .infinity, alignment: .leading)

            Button(cancelLabel, action: onCancel)
                .buttonStyle(MochyButtonStyle(.ghost, size: .sm))
                .disabled(isSaving)

            Button(action: onSave) {
                HStack(spacing: 6) {
                    if isSaving {
                        ProgressView()
                            .controlSize(.small)
                            .tint(tokens.primaryButtonFg)
                    }
                    Text(saveLabel)
                }
            }
            .buttonStyle(MochyButtonStyle(.primary, size: .sm))
            .disabled(isSaving || isSaveDisabled)
        }
        .padding(.leading, 16)
        .padding(.trailing, 8)
        .padding(.vertical, 6)
        .frame(maxWidth: 480)
        .mochyGlassSurface(.popover, in: shape, interactive: false, rimStyle: .popover)
        .mochyElevation(.elev2)
        .padding(.horizontal, 16)
        .padding(.bottom, 12)
    }
}

/// Unified in-app confirmation modal matching `web/src/components/settings/ui/ConfirmDialog.vue`.
struct MochyConfirmDialog: View {
    let title: String
    let message: String
    let cancelLabel: String
    let confirmLabel: String
    let isDestructive: Bool
    let isBusy: Bool
    let escapeTab: AppDockTab?
    let onDismiss: (() -> Void)?
    let onCancel: () -> Void
    let onConfirm: () -> Void

    @Environment(AppNavigationRouter.self) private var router
    @Environment(\.mochyTokens) private var tokens
    @State private var escapeHandlerId = UUID()

    init(
        title: String,
        message: String,
        cancelLabel: String = "取消",
        confirmLabel: String = "确认",
        isDestructive: Bool = true,
        isBusy: Bool = false,
        escapeTab: AppDockTab? = .settings,
        onDismiss: (() -> Void)? = nil,
        onCancel: @escaping () -> Void,
        onConfirm: @escaping () -> Void
    ) {
        self.title = title
        self.message = message
        self.cancelLabel = cancelLabel
        self.confirmLabel = confirmLabel
        self.isDestructive = isDestructive
        self.isBusy = isBusy
        self.escapeTab = escapeTab
        self.onDismiss = onDismiss
        self.onCancel = onCancel
        self.onConfirm = onConfirm
    }

    var body: some View {
        ZStack {
            Color.black.opacity(0.36)
                .ignoresSafeArea()
                .onTapGesture {
                    guard !isBusy else { return }
                    (onDismiss ?? onCancel)()
                }

            MochyWorkspacePlate(cornerRadius: 20) {
                VStack(alignment: .leading, spacing: 14) {
                    Text(title)
                        .font(MochyFont.heading)
                        .foregroundStyle(tokens.ink)

                    if !message.isEmpty {
                        Text(message)
                            .font(MochyFont.body)
                            .foregroundStyle(tokens.ink2)
                            .fixedSize(horizontal: false, vertical: true)
                    }

                    HStack(spacing: 10) {
                        Spacer(minLength: 0)
                        Button(cancelLabel, action: onCancel)
                            .buttonStyle(MochyButtonStyle(.quiet, size: .md))
                            .disabled(isBusy)

                        Button(action: onConfirm) {
                            HStack(spacing: 6) {
                                if isBusy {
                                    ProgressView()
                                        .controlSize(.small)
                                        .tint(isDestructive ? tokens.onDanger : tokens.primaryButtonFg)
                                }
                                Text(confirmLabel)
                            }
                        }
                        .buttonStyle(MochyButtonStyle(isDestructive ? .dangerSolid : .primary, size: .md))
                        .disabled(isBusy)
                    }
                    .padding(.top, 4)
                }
                .padding(20)
            }
            .frame(maxWidth: 360)
            .padding(.horizontal, 24)
        }
        .transition(.opacity)
        .onAppear { registerEscape() }
        .onChange(of: isBusy) { _, _ in registerEscape() }
        .onChange(of: escapeTab) { _, _ in registerEscape() }
        .onDisappear {
            router.unregisterEscapeHandler(id: escapeHandlerId)
            router.setModalInputActive(false, id: escapeHandlerId)
        }
    }

    private func registerEscape() {
        router.setModalInputActive(true, id: escapeHandlerId, tab: escapeTab)
        let busy = isBusy
        let dismissAction = onDismiss ?? onCancel
        router.registerEscapeHandler(
            id: escapeHandlerId,
            priority: EscapeHandlerPriority.modalDialog,
            tab: escapeTab
        ) {
            if !busy { dismissAction() }
            return true
        }
    }
}

/// Custom 18x18pt checkbox matching `.ms-check` in `settings.css`.
struct MochyCheckboxView: View {
    let isChecked: Bool
    var isDisabled: Bool = false

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: 4, style: .continuous)
        ZStack {
            shape
                .fill(isChecked ? tokens.accent : .clear)
                .overlay {
                    if !isChecked {
                        shape.strokeBorder(tokens.lineStrong, lineWidth: 1.5)
                    }
                }

            if isChecked {
                MochyHugeicon(.check, size: 12, strokeWidth: 2.2)
                    .foregroundStyle(tokens.onAccent)
            }
        }
        .frame(width: 18, height: 18)
        .opacity(isDisabled ? 0.45 : 1)
        .animation(reduceMotion ? nil : MochyMotion.pop, value: isChecked)
    }
}

/// Semantic inline banner (`danger`, `warn`, `ok`, `neutral`) for settings pages.
struct SettingsBannerView: View {
    enum Tone { case danger, warn, ok, neutral }

    let text: String
    let tone: Tone

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        HStack(alignment: .top, spacing: 8) {
            MochyHugeicon(iconName, size: 14)
                .foregroundStyle(foregroundColor)
                .padding(.top, 1)

            Text(text)
                .font(MochyFont.caption)
                .foregroundStyle(foregroundColor)
                .frame(maxWidth: .infinity, alignment: .leading)
        }
        .padding(12)
        .background(
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .fill(backgroundColor)
        )
    }

    private var iconName: MochyIconName {
        switch tone {
        case .danger, .warn: .alertCircle
        case .ok: .check
        case .neutral: .info
        }
    }

    private var backgroundColor: Color {
        switch tone {
        case .danger: tokens.dangerSoft
        case .warn: tokens.warnSoft
        case .ok: tokens.okSoft
        case .neutral: tokens.fill1
        }
    }

    private var foregroundColor: Color {
        switch tone {
        case .danger: tokens.dangerInk
        case .warn: tokens.warnInk
        case .ok: tokens.okInk
        case .neutral: tokens.ink2
        }
    }
}
