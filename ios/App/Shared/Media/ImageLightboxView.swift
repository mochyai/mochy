import MochyCore
import SwiftUI
import UIKit

/// Full-screen dark media lightbox (`T-24`, `ImageLightbox.vue`):
/// - Dark `--color-media-scrim` backdrop + glass blur (opaque dark fallback under Reduce Transparency).
/// - Top bar: source summary (`原图/视觉缩放预览 · model · params`), `current / total`, `44×44pt` close.
/// - Interactive stage: pinch-to-zoom (`1×–5×`), double-tap zoom, pan, swipe paging, pull-down dismiss.
/// - Bottom bar: `保存` (Photos / Share sheet) + solid-ink primary `引作参考图`, plus feedback toast.
struct ImageLightboxView: View {
    let items: [ChatMediaItem]
    let source: ImageLightboxSource
    let branchId: String?
    let imageGen: ChatImageGenMeta?
    let onQuoteAttachment: ((ChatMediaItem) -> QuoteInsertResult)?

    @Environment(ImageSourceLoader.self) private var loader
    @Environment(ComposerMediaCoordinator.self) private var composerMedia
    @Environment(\.dismiss) private var dismiss
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    @State private var currentIndex: Int
    @State private var zoomScale: CGFloat = 1.0
    @State private var dismissDragY: CGFloat = 0
    @State private var isSaving = false
    @State private var feedbackText: String?
    @State private var feedbackTask: Task<Void, Never>?
    @State private var shareImageToPresent: UIImage?

    init(
        items: [ChatMediaItem],
        initialIndex: Int = 0,
        source: ImageLightboxSource = .assistant,
        branchId: String? = nil,
        imageGen: ChatImageGenMeta? = nil,
        onQuoteAttachment: ((ChatMediaItem) -> QuoteInsertResult)? = nil
    ) {
        self.items = items
        self.source = source
        self.branchId = branchId
        self.imageGen = imageGen
        self.onQuoteAttachment = onQuoteAttachment
        let clamped = items.isEmpty ? 0 : max(0, min(initialIndex, items.count - 1))
        _currentIndex = State(initialValue: clamped)
    }

    private var currentItem: ChatMediaItem? {
        guard !items.isEmpty else { return nil }
        return items[max(0, min(currentIndex, items.count - 1))]
    }

    private var currentAsset: LoadedImageAsset? {
        currentItem.flatMap { loader.loadedAsset(for: $0) }
    }

    private var isCurrentExpired: Bool {
        guard let currentItem else { return true }
        if currentItem.deleted { return true }
        return loader.state(for: currentItem) == .failed
    }

    private var isScaledPreview: Bool {
        source == .toolRead || (currentItem?.sourceRef?.isEmpty == false)
    }

    private var sourceSummary: String {
        let shownAs: String
        if isCurrentExpired {
            shownAs = ""
        } else if isScaledPreview {
            shownAs = "视觉缩放预览（≤2000px / 512KB）"
        } else if source == .composer {
            shownAs = "待发送图片"
        } else if source == .user {
            shownAs = "原始附图"
        } else {
            let hasModel = (imageGen?.modelName?.isEmpty == false) || (imageGen?.model?.isEmpty == false)
            shownAs = hasModel ? "原图" : "完整原图"
        }

        if isScaledPreview || source == .composer { return shownAs }
        let model = source == .user ? nil : (imageGen?.modelName ?? imageGen?.model)
        let params = imageGen?.params?.summaryText
        return [shownAs, model, params]
            .compactMap { str -> String? in
                guard let str, !str.isEmpty else { return nil }
                return str
            }
            .joined(separator: " · ")
    }

    private var referenceBlockedReason: String? {
        guard let item = currentItem else { return "图片不可用" }
        if item.deleted { return "附件已删除，无法引用" }
        if source == .composer { return nil }
        if item.quotableAttachmentRef == nil { return "这张图片没有保存在对话里，无法引用" }
        return nil
    }

    private var darkTokens: MochyTokens {
        MochyTokens.resolve(preset: .graphite, isDark: true)
    }

    var body: some View {
        ZStack {
            backdropLayer

            VStack(spacing: 0) {
                topBar
                stageArea
                bottomBar
            }
        }
        .environment(\.colorScheme, .dark)
        .onChange(of: currentIndex) { _, _ in
            zoomScale = 1.0
            feedbackText = nil
            if let item = currentItem {
                loader.loadIfNeeded(item: item, branchId: branchId)
            }
        }
        .onAppear {
            if let item = currentItem {
                loader.loadIfNeeded(item: item, branchId: branchId)
            }
        }
        .onDisappear { feedbackTask?.cancel() }
        .sheet(isPresented: Binding(
            get: { shareImageToPresent != nil },
            set: { if !$0 { shareImageToPresent = nil } }
        )) {
            if let shareImageToPresent {
                MochyActivityShareSheet(items: [shareImageToPresent]) { completed in
                    if completed { showFeedback("已打开系统保存面板") }
                }
            }
        }
        .accessibilityIdentifier("imageLightbox.root")
    }

    // MARK: - Backdrop & Bars

    private var backdropLayer: some View {
        let dragFade = max(0.35, 1.0 - abs(dismissDragY) / 360.0)
        return ZStack {
            if !reduceTransparency {
                Rectangle().fill(.ultraThinMaterial).ignoresSafeArea()
            }
            Color.black
                .opacity((reduceTransparency ? 0.96 : 0.72) * dragFade)
                .ignoresSafeArea()
        }
        .onTapGesture {
            if zoomScale <= 1.01 { dismiss() }
        }
    }

    private var topBar: some View {
        HStack(alignment: .center, spacing: 12) {
            VStack(alignment: .leading, spacing: 2) {
                if !sourceSummary.isEmpty {
                    Text(sourceSummary)
                        .font(MochyFont.captionMedium)
                        .foregroundStyle(darkTokens.ink)
                        .lineLimit(1)
                        .truncationMode(.tail)
                }
                if items.count > 1 {
                    Text("\(currentIndex + 1) / \(items.count)")
                        .font(MochyFont.metaMono)
                        .monospacedDigit()
                        .foregroundStyle(darkTokens.ink3)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)

            Button {
                dismiss()
            } label: {
                MochyHugeicon(.x, size: 18)
                    .foregroundStyle(darkTokens.ink)
                    .frame(width: 44, height: 44)
                    .background(darkTokens.fill1, in: Circle())
                    .contentShape(Circle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel("关闭图片查看")
            .accessibilityIdentifier("imageLightbox.closeButton")
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 10)
    }

    private var stageArea: some View {
        ZStack {
            if items.count > 1 {
                TabView(selection: $currentIndex) {
                    ForEach(Array(items.enumerated()), id: \.element.id) { idx, item in
                        LightboxPageContent(
                            item: item,
                            branchId: branchId,
                            darkTokens: darkTokens,
                            zoomScale: idx == currentIndex ? $zoomScale : .constant(1.0),
                            dismissDragY: $dismissDragY,
                            onDismiss: { dismiss() }
                        )
                        .tag(idx)
                    }
                }
                .tabViewStyle(.page(indexDisplayMode: .never))
            } else if let item = currentItem {
                LightboxPageContent(
                    item: item,
                    branchId: branchId,
                    darkTokens: darkTokens,
                    zoomScale: $zoomScale,
                    dismissDragY: $dismissDragY,
                    onDismiss: { dismiss() }
                )
            }

            if items.count > 1 && zoomScale <= 1.01 {
                HStack {
                    pageStepButton(delta: -1, icon: .chevronLeft, label: "上一张")
                    Spacer()
                    pageStepButton(delta: 1, icon: .chevronRight, label: "下一张")
                }
                .padding(.horizontal, 12)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    private func pageStepButton(delta: Int, icon: MochyIconName, label: String) -> some View {
        Button {
            let next = (currentIndex + delta + items.count) % items.count
            if reduceMotion {
                currentIndex = next
            } else {
                withAnimation(MochyMotion.layout) { currentIndex = next }
            }
        } label: {
            MochyHugeicon(icon, size: 20)
                .foregroundStyle(Color.white)
                .frame(width: 44, height: 44)
                .background(Color.black.opacity(reduceTransparency ? 0.85 : 0.48), in: Circle())
                .contentShape(Circle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(label)
    }

    private var bottomBar: some View {
        VStack(spacing: 8) {
            HStack(spacing: 8) {
                let canSave = currentAsset != nil && !isSaving
                Button {
                    Task { await handleSave() }
                } label: {
                    HStack(spacing: 6) {
                        MochyHugeicon(.download, size: 15)
                        Text(isSaving ? "保存中…" : "保存")
                            .font(MochyFont.captionMedium)
                    }
                    .foregroundStyle(darkTokens.ink)
                    .padding(.horizontal, 16)
                    .frame(height: 36)
                    .background(darkTokens.fill1, in: Capsule())
                    .frame(minHeight: 44)
                    .contentShape(Capsule())
                }
                .buttonStyle(.plain)
                .disabled(!canSave)
                .opacity(canSave ? 1.0 : 0.4)
                .accessibilityIdentifier("imageLightbox.saveButton")

                if source != .composer {
                    let blocked = referenceBlockedReason
                    Button {
                        handleQuoteReference()
                    } label: {
                        HStack(spacing: 6) {
                            MochyHugeicon(.quote, size: 15)
                            Text("引作参考图")
                                .font(MochyFont.captionMedium)
                        }
                        .foregroundStyle(darkTokens.primaryButtonFg)
                        .padding(.horizontal, 16)
                        .frame(height: 36)
                        .background(darkTokens.primaryButtonBg, in: Capsule())
                        .frame(minHeight: 44)
                        .contentShape(Capsule())
                    }
                    .buttonStyle(.plain)
                    .opacity(blocked == nil ? 1.0 : 0.4)
                    .accessibilityIdentifier("imageLightbox.quoteButton")
                }
            }

            if let feedbackText {
                Text(feedbackText)
                    .font(MochyFont.caption)
                    .foregroundStyle(darkTokens.ink2)
                    .transition(.opacity)
            }
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 12)
        .animation(reduceMotion ? nil : MochyMotion.fade, value: feedbackText)
    }

    // MARK: - Actions

    private func handleSave() async {
        guard let asset = currentAsset, !isSaving else { return }
        isSaving = true
        defer { isSaving = false }

        switch await NativePhotoSaver.saveToPhotos(data: asset.data) {
        case .savedToPhotos:
            showFeedback("已保存到相册")
        case .deniedPermission:
            shareImageToPresent = asset.image
            showFeedback("已打开系统保存面板")
        case .failed:
            shareImageToPresent = asset.image
            showFeedback("保存失败，请重试")
        }
    }

    private func handleQuoteReference() {
        if let blocked = referenceBlockedReason {
            showFeedback(blocked)
            return
        }
        guard let item = currentItem else { return }
        let result = onQuoteAttachment?(item)
            ?? composerMedia.enqueueQuote(item, previewData: currentAsset?.data)
        if result.ok {
            dismiss()
        } else if let notice = result.notice {
            showFeedback(notice)
        }
    }

    private func showFeedback(_ message: String) {
        feedbackTask?.cancel()
        feedbackText = message
        feedbackTask = Task { @MainActor in
            do { try await Task.sleep(for: .milliseconds(2400)) } catch { return }
            feedbackText = nil
        }
    }
}
