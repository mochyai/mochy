import MochyCore
import SwiftUI
import UIKit

/// Multi-select screenshot preview list and bottom export bar (`PNL-11`):
/// - Scaled `0.985` preview sheet with `12pt` radius + `elev1` over `muted` backing
/// - Per-message `32×32pt` `ShareCheckMark` toggles
/// - Bottom `share-shellbar` with Select All / Deselect All, optional Retry toggle,
///   Day/Night theme switch, status text, `复制 JPG`, and `保存 / 分享 JPG`.
struct ChatSharePreviewView: View {
    let title: String
    let avatars: [AvatarEntry]
    let visibleMessages: [ChatMessageItem]
    let isStreaming: Bool
    let preset: MochyAccentPresetID
    let lightStyle: MochyLightStyle
    let showShadow: Bool
    let imageLoader: ImageSourceLoader
    let branchId: String?
    @Binding var selectedIds: Set<String>
    @Binding var includeRetries: Bool
    @Binding var shareTheme: ChatShareTheme

    let onToggleSelection: (String) -> Void
    let onSelectAll: () -> Void
    let onDeselectAll: () -> Void
    let onFeedback: (Bool) -> Void

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyAdaptiveMetrics) private var adaptiveMetrics
    @Environment(\.mochyRegularBottomSafeInset) private var regularBottomSafeInset
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(AppNavigationRouter.self) private var router: AppNavigationRouter?
    @Environment(ComposerMediaCoordinator.self) private var mediaCoordinator: ComposerMediaCoordinator?

    @State private var isRendering = false
    @State private var statusMessage: String?
    @State private var errorMessage: String?
    @State private var activityImage: UIImage?
    @State private var showingActivitySheet = false
    @State private var isTearingDown = false

    private var continuityKey: ContinuityBranchKey {
        ContinuityBranchKey(accountKey: mediaCoordinator?.currentAccountKey, branchId: branchId)
    }

    private var hasAnyRetries: Bool { visibleMessages.contains { $0.trouble != nil } }
    private var selectedMessages: [ChatMessageItem] { visibleMessages.filter { selectedIds.contains($0.id) } }
    private var allSelected: Bool { !visibleMessages.isEmpty && selectedIds.count >= visibleMessages.count }
    private var regularBottomPad: CGFloat { adaptiveMetrics.isRegularShell ? regularBottomSafeInset : 0 }

    private var previewTokens: MochyTokens {
        MochyTokens.derive(preset: preset, isDark: shareTheme.isDark, lightStyle: lightStyle, showShadow: showShadow)
    }

    var body: some View {
        ZStack(alignment: .bottom) {
            tokens.muted
                .ignoresSafeArea()

            ScrollView {
                LazyVStack(alignment: .leading, spacing: 10) {
                    ForEach(visibleMessages) { msg in
                        shareSelectableRow(msg)
                    }
                }
                .padding(.horizontal, 14)
                .padding(.top, 64)
                .padding(.bottom, 148 + regularBottomPad)
            }
            .background {
                MochyWindowCanvas()
                    .environment(\.mochyTokens, previewTokens)
            }
            .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
            .mochyElevation(.elev1)
            .scaleEffect(0.985)
            .padding(.horizontal, 6)
            .padding(.vertical, 6)
            .animation(reduceMotion ? nil : MochyMotion.fade, value: shareTheme)

            ChatShareBarView(
                selectedCount: selectedMessages.count,
                totalCount: visibleMessages.count,
                allSelected: allSelected,
                isStreaming: isStreaming,
                hasAnyRetries: hasAnyRetries,
                isRendering: isRendering,
                statusMessage: statusMessage,
                errorMessage: errorMessage,
                includeRetries: $includeRetries,
                shareTheme: $shareTheme,
                onToggleSelectAll: {
                    if allSelected { onDeselectAll() } else { onSelectAll() }
                },
                onCopyJPEG: copyJPEG,
                onShareJPEG: shareJPEG
            )
        }
        .onAppear {
            isTearingDown = false
            if let saved = router?.chatContinuity.shareSnapshot(for: continuityKey) {
                if let msg = saved.statusMessage, !msg.isEmpty {
                    errorMessage = saved.isError ? msg : nil
                    statusMessage = saved.isError ? nil : msg
                }
                if activityImage == nil, let data = saved.exportedJPEGData, let restored = UIImage(data: data) {
                    activityImage = restored
                    if saved.isExportSheetOpen { showingActivitySheet = true }
                }
            }
        }
        .onDisappear { isTearingDown = true }
        .onChange(of: showingActivitySheet) { wasOpen, isOpen in
            if wasOpen && !isOpen && !isTearingDown {
                router?.chatContinuity.updateShareExport(
                    jpegData: nil, isSheetOpen: false,
                    statusMessage: errorMessage ?? statusMessage, isError: errorMessage != nil,
                    for: continuityKey
                )
            }
        }
        .sheet(isPresented: $showingActivitySheet) {
            if let image = activityImage {
                MochyActivityShareSheet(items: [image]) { completed in
                    showingActivitySheet = false
                    let msg = completed ? "已分享 / 保存 JPG" : "已取消分享"
                    errorMessage = nil
                    statusMessage = msg
                    router?.chatContinuity.updateShareExport(
                        jpegData: nil, isSheetOpen: false,
                        statusMessage: msg, isError: false, for: continuityKey
                    )
                    onFeedback(completed)
                }
                .presentationDetents([.medium, .large])
            }
        }
    }

    private func shareSelectableRow(_ message: ChatMessageItem) -> some View {
        let isSelected = selectedIds.contains(message.id)
        let isUser = message.role == .user
        let shape = UnevenRoundedRectangle(
            topLeadingRadius: isUser ? 12 : 4, bottomLeadingRadius: 12,
            bottomTrailingRadius: isUser ? 4 : 12, topTrailingRadius: 12, style: .continuous
        )

        return Button { onToggleSelection(message.id) } label: {
            HStack(alignment: .top, spacing: 10) {
                shareCheckMark(isSelected: isSelected).padding(.top, 4)
                HStack {
                    if isUser { Spacer(minLength: 16) }
                    VStack(alignment: .leading, spacing: 6) {
                        if !isUser, let name = message.senderName, !name.isEmpty {
                            Text(name).font(MochyFont.metaMedium).foregroundStyle(previewTokens.ink2)
                        }
                        if !message.toolCalls.isEmpty {
                            Text("调用了 \(message.toolCalls.count) 项工具").font(MochyFont.meta).foregroundStyle(previewTokens.ink2)
                        }
                        if !message.attachments.isEmpty {
                            ChatShareAttachmentsStripView(attachments: message.attachments, imageLoader: imageLoader, branchId: branchId)
                        }
                        if !message.content.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                            MarkdownTextView(text: message.content, isStreaming: false, onCopyCode: { _ in })
                                .allowsHitTesting(false)
                        } else if message.attachments.isEmpty && message.toolCalls.isEmpty {
                            Text("（无文本内容）").font(MochyFont.body).foregroundStyle(previewTokens.ink2)
                        }
                    }
                    .padding(.horizontal, 14)
                    .padding(.vertical, 10)
                    .environment(\.mochyTokens, previewTokens.withPromotedQuietInk())
                    .background(isUser ? previewTokens.bubbleUser : previewTokens.bubbleAssistant, in: shape)
                    .mochyElevation(.bubble)
                    .environment(\.mochyTokens, previewTokens)
                    if !isUser { Spacer(minLength: 8) }
                }
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .opacity(isSelected ? 1.0 : 0.55)
    }

    private func shareCheckMark(isSelected: Bool) -> some View {
        ZStack {
            Circle()
                .fill(isSelected ? previewTokens.accent : previewTokens.fill1)
                .frame(width: 22, height: 22)
                .overlay {
                    if !isSelected {
                        Circle().strokeBorder(previewTokens.lineStrong, lineWidth: 1.5)
                    }
                }
            if isSelected {
                MochyHugeicon(.check, size: 13, strokeWidth: 2.0)
                    .foregroundStyle(previewTokens.onAccent)
            }
        }
        .frame(width: 32, height: 32)
        .accessibilityLabel(isSelected ? "已选中" : "未选中")
    }

    private func copyJPEG() {
        exportJPEG { image, _ in
            UIPasteboard.general.image = image
            let msg = "JPG 已复制到剪贴板"
            statusMessage = msg
            router?.chatContinuity.updateShareFeedback(statusMessage: msg, isError: false, for: continuityKey)
        }
    }

    private func shareJPEG() {
        exportJPEG { image, jpegData in
            activityImage = image
            showingActivitySheet = true
            let msg = "已打开系统保存面板"
            statusMessage = msg
            router?.chatContinuity.updateShareExport(
                jpegData: jpegData, isSheetOpen: true, statusMessage: msg, isError: false, for: continuityKey
            )
        }
    }

    private func exportJPEG(action: (UIImage, Data) -> Void) {
        guard !isRendering, !selectedMessages.isEmpty else { return }
        isRendering = true
        errorMessage = nil
        statusMessage = "正在生成 JPG..."
        defer { isRendering = false }
        if let rendered = ChatShareRenderer.renderJPEG(
            title: title, avatars: avatars, messages: selectedMessages, theme: shareTheme,
            preset: preset, lightStyle: lightStyle, showShadow: showShadow,
            includeRetries: includeRetries, imageLoader: imageLoader
        ) {
            action(rendered.image, rendered.jpegData)
            onFeedback(true)
        } else {
            statusMessage = nil
            let msg = "生成 JPG 失败，请重试"
            errorMessage = msg
            router?.chatContinuity.updateShareFeedback(statusMessage: msg, isError: true, for: continuityKey)
            onFeedback(false)
        }
    }
}

/// Floating bottom `share-shellbar` control strip (`PNL-11`).
struct ChatShareBarView: View {
    let selectedCount: Int
    let totalCount: Int
    let allSelected: Bool
    let isStreaming: Bool
    let hasAnyRetries: Bool
    let isRendering: Bool
    let statusMessage: String?
    let errorMessage: String?

    @Binding var includeRetries: Bool
    @Binding var shareTheme: ChatShareTheme

    let onToggleSelectAll: () -> Void
    let onCopyJPEG: () -> Void
    let onShareJPEG: () -> Void

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyAdaptiveMetrics) private var adaptiveMetrics
    @Environment(\.mochyRegularBottomSafeInset) private var regularBottomSafeInset

    private var exportDisabled: Bool {
        selectedCount == 0 || isRendering
    }

    private var selectionStatusLine: String {
        if let statusMessage, !statusMessage.isEmpty {
            return statusMessage
        }
        let base = "已选择 \(selectedCount) / \(totalCount) 条"
        return isStreaming ? "\(base) · 当前会使用已经显示的内容" : base
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 10) {
                Button(allSelected ? "取消全选" : "全选", action: onToggleSelectAll)
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(tokens.ink2)
                    .padding(.horizontal, 10)
                    .frame(height: 30)
                    .background(tokens.fill1, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                    .buttonStyle(.plain)

                if hasAnyRetries {
                    Button {
                        includeRetries.toggle()
                    } label: {
                        HStack(spacing: 6) {
                            Text("重试信息")
                                .font(MochyFont.caption)
                                .foregroundStyle(tokens.ink2)
                            MochySwitchIndicatorView(isOn: includeRetries, size: .small)
                        }
                    }
                    .buttonStyle(.plain)
                }

                Spacer(minLength: 4)

                themeSegmentedControl
            }

            if let errorMessage, !errorMessage.isEmpty {
                Text(errorMessage)
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.dangerInk)
                    .lineLimit(1)
            } else {
                Text(selectionStatusLine)
                    .font(MochyFont.meta.monospacedDigit())
                    .foregroundStyle(tokens.ink2)
                    .lineLimit(1)
            }

            HStack(spacing: 8) {
                Button(action: onCopyJPEG) {
                    HStack(spacing: 6) {
                        MochyHugeicon(.copy, size: 14)
                        Text("复制 JPG")
                            .font(MochyFont.captionMedium)
                    }
                    .foregroundStyle(tokens.ink)
                    .frame(maxWidth: .infinity, minHeight: 36)
                    .background(tokens.fill1, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                    .opacity(exportDisabled ? 0.45 : 1.0)
                }
                .buttonStyle(.plain)
                .disabled(exportDisabled)

                Button(action: onShareJPEG) {
                    HStack(spacing: 6) {
                        MochyHugeicon(.share2, size: 14)
                        Text("保存 / 分享 JPG")
                            .font(MochyFont.captionMedium)
                    }
                    .foregroundStyle(exportDisabled ? tokens.ink3 : tokens.primaryButtonFg)
                    .frame(maxWidth: .infinity, minHeight: 36)
                    .background(
                        exportDisabled ? tokens.fill2 : tokens.primaryButtonBg,
                        in: RoundedRectangle(cornerRadius: 8, style: .continuous)
                    )
                }
                .buttonStyle(.plain)
                .disabled(exportDisabled)
            }
        }
        .padding(14)
        .background(tokens.raised, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
        .mochySpecularRim(cornerRadius: 16, style: .raised)
        .mochyElevation(.elev2)
        .padding(.horizontal, 12)
        .padding(.bottom, 8 + (adaptiveMetrics.isRegularShell ? regularBottomSafeInset : 0))
    }

    private var themeSegmentedControl: some View {
        HStack(spacing: 2) {
            themeButton(theme: .light, icon: .sun)
            themeButton(theme: .dark, icon: .moon)
        }
        .padding(2)
        .background(tokens.fill1, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
    }

    private func themeButton(theme: ChatShareTheme, icon: MochyIconName) -> some View {
        let selected = shareTheme == theme
        return Button {
            shareTheme = theme
        } label: {
            HStack(spacing: 4) {
                MochyHugeicon(icon, size: 13)
                Text(theme.label)
                    .font(MochyFont.metaMedium)
            }
            .foregroundStyle(selected ? tokens.ink : tokens.ink2)
            .padding(.horizontal, 8)
            .frame(height: 26)
            .background {
                if selected {
                    RoundedRectangle(cornerRadius: 6, style: .continuous)
                        .fill(tokens.raisedSolid)
                        .mochyElevation(.elev0)
                }
            }
        }
        .buttonStyle(.plain)
    }
}
