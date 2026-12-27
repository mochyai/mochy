import MochyCore
import SwiftUI

/// Backwards-compatible facade for chat image & file attachments (`T-22`, `T-23`, `T-24`).
/// Existing callers passing `(attachments:, alignment:)` continue to work unchanged while
/// unlocking `ChatImagesView` pile, natural sizing, extreme crop badges, and `ImageLightboxView`.
struct MessageAttachmentsView: View {
    let attachments: [MessageAttachment]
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

    init(
        attachments: [MessageAttachment],
        alignment: HorizontalAlignment,
        source: ImageLightboxSource? = nil,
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
        self.attachments = attachments
        self.alignment = alignment
        self.source = source ?? (alignment == .trailing ? .user : .assistant)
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

    var body: some View {
        ChatImagesView(
            items: attachments.map(ChatMediaItem.init(attachment:)),
            alignment: alignment,
            source: source,
            isStreaming: isStreaming,
            expectGenerating: expectGenerating,
            generatingParams: generatingParams,
            imageGen: imageGen,
            numbered: numbered,
            defaultFolded: defaultFolded,
            rowKey: rowKey,
            branchId: branchId,
            onDetachFromBottom: onDetachFromBottom,
            onQuoteAttachment: onQuoteAttachment
        )
    }
}
