import MochyCore
import SwiftUI

/// Full `T-22` & `T-23` chat image & file attachment stack:
/// - `min(240pt, 80cqw)` box sizing, natural decode sizing, `长图`/`全景` extreme ratio crop.
/// - `>3` images vertical tilted 3-card pile (`depth 1: (-4pt, 6pt, -4°)`, `depth 2: (10pt, 4pt, 6°)`,
///   `N 张` badge, `展开`/`叠起` toggle aligned to first card bottom with spring layout transition).
/// - Generating aspect-matched skeletons, partial failure / oversize notices, and Lightbox trigger.
struct ChatImagesView: View {
    let items: [ChatMediaItem]
    let alignment: HorizontalAlignment
    let source: ImageLightboxSource
    let isStreaming: Bool
    let expectGenerating: Bool
    let generatingParams: ChatImageParams?
    let imageGen: ChatImageGenMeta?
    let numbered: Bool
    let defaultFolded: Bool
    let rowKey: String?
    let branchId: String?
    let onDetachFromBottom: (() -> Void)?
    let onQuoteAttachment: ((ChatMediaItem) -> QuoteInsertResult)?

    @Environment(ComposerMediaCoordinator.self) private var composerMedia
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var measuredWidth: CGFloat = 320
    @State private var localManualFold: Bool?
    @State private var lightboxIndex: Int?

    init(
        items: [ChatMediaItem],
        alignment: HorizontalAlignment = .leading,
        source: ImageLightboxSource = .assistant,
        isStreaming: Bool = false,
        expectGenerating: Bool = false,
        generatingParams: ChatImageParams? = nil,
        imageGen: ChatImageGenMeta? = nil,
        numbered: Bool = false,
        defaultFolded: Bool = false,
        rowKey: String? = nil,
        branchId: String? = nil,
        onDetachFromBottom: (() -> Void)? = nil,
        onQuoteAttachment: ((ChatMediaItem) -> QuoteInsertResult)? = nil
    ) {
        self.items = items
        self.alignment = alignment
        self.source = source
        self.isStreaming = isStreaming
        self.expectGenerating = expectGenerating
        self.generatingParams = generatingParams
        self.imageGen = imageGen
        self.numbered = numbered
        self.defaultFolded = defaultFolded
        self.rowKey = rowKey
        self.branchId = branchId
        self.onDetachFromBottom = onDetachFromBottom
        self.onQuoteAttachment = onQuoteAttachment
    }

    private var imageItems: [ChatMediaItem] { items.filter(\.isImage) }
    private var fileItems: [ChatMediaItem] { items.filter { !$0.isImage } }

    private var expectedCount: Int {
        guard isStreaming && expectGenerating else { return 0 }
        let requested = generatingParams?.n ?? 1
        return max(1, min(ChatSessionStore.maxAttachments, requested))
    }

    private var skeletonCount: Int { max(0, expectedCount - imageItems.count) }
    private var totalSlots: Int { imageItems.count + skeletonCount }
    private var foldable: Bool { skeletonCount == 0 && imageItems.count > ChatImageShape.foldAfter }
    private var keepsToggleColumn: Bool { totalSlots > ChatImageShape.foldAfter }
    private var isTrailing: Bool { alignment == .trailing }

    private var effectiveFolded: Bool {
        guard foldable else { return false }
        if let localManualFold { return localManualFold }
        if let rowKey, let retained = composerMedia.retainedFoldStates[rowKey] {
            return retained
        }
        return defaultFolded
    }

    private var maxBox: CGFloat {
        let toggleReserve: CGFloat = keepsToggleColumn ? 56 : 0
        let available = max(120, measuredWidth - toggleReserve)
        return min(ChatImageShape.maxBoxCap, available * 0.80)
    }

    private var partialFailureText: String? {
        guard !isStreaming,
              let requested = imageGen?.requestedCount,
              requested > 1,
              imageItems.count < requested else {
            return nil
        }
        return "实际生成 \(imageItems.count) / \(requested) 张"
    }

    private var oversizedNoticeText: String? {
        guard let count = imageGen?.oversizedCount, count > 0 else { return nil }
        return "本轮有 \(count) 张历史图片因大小限制未发送给模型"
    }

    var body: some View {
        VStack(alignment: alignment, spacing: 6) {
            if !imageItems.isEmpty || skeletonCount > 0 {
                if effectiveFolded {
                    foldedPileRow
                } else {
                    unfoldedColumnRow
                }
            }

            if !fileItems.isEmpty {
                MessageFileAttachmentsView(files: fileItems, alignment: alignment, branchId: branchId)
            }

            if let partialFailureText {
                noticeRow(partialFailureText)
            }

            if let oversizedNoticeText {
                noticeRow(oversizedNoticeText)
            }
        }
        .background {
            GeometryReader { geo in
                Color.clear
                    .onAppear { updateWidth(geo.size.width) }
                    .onChange(of: geo.size.width) { _, w in updateWidth(w) }
            }
        }
        .fullScreenCover(isPresented: Binding(
            get: { lightboxIndex != nil && !imageItems.isEmpty },
            set: { if !$0 { lightboxIndex = nil } }
        )) {
            ImageLightboxView(
                items: imageItems,
                initialIndex: lightboxIndex ?? 0,
                source: source,
                branchId: branchId,
                imageGen: imageGen,
                onQuoteAttachment: onQuoteAttachment
            )
        }
    }

    // MARK: - Tilted 3-Card Pile & Unfolded Column

    private var foldedPileRow: some View {
        HStack(alignment: .bottom, spacing: 12) {
            if isTrailing && keepsToggleColumn { foldToggleButton }

            ZStack(alignment: isTrailing ? .topTrailing : .topLeading) {
                ForEach(Array(imageItems.prefix(3).enumerated().reversed()), id: \.element.id) { idx, item in
                    let offset = pileOffset(for: idx)
                    let angle = pileAngle(for: idx)
                    ChatImageTileView(
                        item: item,
                        maxBox: maxBox,
                        orderNumber: nil,
                        pileCountBadge: idx == 0 ? imageItems.count : nil,
                        branchId: branchId,
                        onTap: { toggleFold(unfolding: true) }
                    )
                    .rotationEffect(.degrees(angle))
                    .offset(x: offset.width, y: offset.height)
                    .mochyElevation(idx == 0 ? .elev1 : .card)
                    .allowsHitTesting(idx == 0)
                    .zIndex(Double(3 - idx))
                }
            }
            .padding(.bottom, 8)
            .padding(.trailing, isTrailing ? 4 : 12)
            .padding(.leading, isTrailing ? 12 : 4)

            if !isTrailing && keepsToggleColumn { foldToggleButton }
        }
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("chat.images.pile")
    }

    private var unfoldedColumnRow: some View {
        VStack(alignment: alignment, spacing: 8) {
            ForEach(Array(imageItems.enumerated()), id: \.element.id) { idx, item in
                let tile = ChatImageTileView(
                    item: item,
                    maxBox: maxBox,
                    orderNumber: (numbered && imageItems.count >= 2) ? (idx + 1) : nil,
                    pileCountBadge: nil,
                    branchId: branchId,
                    onTap: { lightboxIndex = idx }
                )

                if idx == 0 && keepsToggleColumn {
                    HStack(alignment: .bottom, spacing: 12) {
                        if isTrailing { foldToggleSlot }
                        tile
                        if !isTrailing { foldToggleSlot }
                    }
                } else {
                    tile
                }
            }

            if skeletonCount > 0 {
                let skSize = ChatImageShape.skeletonSize(
                    aspectRatio: generatingParams?.aspectRatio,
                    maxBox: maxBox
                )
                ForEach(0..<skeletonCount, id: \.self) { idx in
                    let skeleton = ChatImageSkeletonView(size: skSize)
                    if imageItems.isEmpty && idx == 0 && keepsToggleColumn {
                        HStack(alignment: .bottom, spacing: 12) {
                            if isTrailing { foldToggleSlot }
                            skeleton
                            if !isTrailing { foldToggleSlot }
                        }
                    } else {
                        skeleton
                    }
                }
            }
        }
    }

    @ViewBuilder
    private var foldToggleSlot: some View {
        if foldable {
            foldToggleButton
        } else {
            Color.clear
                .frame(width: 44, height: 24)
                .allowsHitTesting(false)
        }
    }

    private var foldToggleButton: some View {
        Button {
            toggleFold(unfolding: effectiveFolded)
        } label: {
            Text(effectiveFolded ? "展开" : "叠起")
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink2)
                .frame(minWidth: 40, minHeight: 24)
                .padding(.horizontal, 8)
                .background(tokens.fill1, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                .padding(.top, 20)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .padding(.top, -20)
        .accessibilityLabel(effectiveFolded ? "展开全部 \(imageItems.count) 张图片" : "叠起图片")
        .accessibilityIdentifier("chat.images.foldToggle")
    }

    private func noticeRow(_ text: String) -> some View {
        HStack(spacing: 5) {
            MochyHugeicon(.alertCircle, size: 14)
                .foregroundStyle(tokens.warnInk)
            Text(text)
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink2)
        }
        .padding(.top, 2)
    }

    // MARK: - Pile Geometry & Helpers

    private func pileOffset(for depth: Int) -> CGSize {
        let sign: CGFloat = isTrailing ? -1 : 1
        switch depth {
        case 1: return CGSize(width: -4 * sign, height: 6)
        case 2: return CGSize(width: 10 * sign, height: 4)
        default: return .zero
        }
    }

    private func pileAngle(for depth: Int) -> Double {
        let sign: Double = isTrailing ? -1 : 1
        switch depth {
        case 1: return -4 * sign
        case 2: return 6 * sign
        default: return 0
        }
    }

    private func toggleFold(unfolding: Bool) {
        if unfolding { onDetachFromBottom?() }
        let nextFolded = !unfolding
        if reduceMotion {
            localManualFold = nextFolded
        } else {
            withAnimation(MochyMotion.layout) { localManualFold = nextFolded }
        }
        if let rowKey {
            composerMedia.retainedFoldStates[rowKey] = nextFolded
        }
    }

    private func updateWidth(_ width: CGFloat) {
        guard width > 0, abs(width - measuredWidth) > 1 else { return }
        measuredWidth = width
    }
}
