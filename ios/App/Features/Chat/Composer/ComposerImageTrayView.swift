import MochyCore
import SwiftUI
import UIKit

/// Horizontal pending attachment tray inside the composer (`T-34`, `ComposerImageTray.vue`):
/// - `64×64pt` (`54×54pt` when editing) image tiles, quoted `--accent-fill-1` rim + `Quote` corner badge.
/// - Non-image file cards (`144–220pt`, file icon + filename + size).
/// - Conic `image-upload-clock` ring while uploading, `重试` cover on failure, `X` remove,
///   `< >` reorder buttons when `>= 2` items, and tap-to-preview in `ImageLightboxView`.
struct ComposerImageTrayView: View {
    let entries: [ComposerOrderedAttachment]
    let isEditing: Bool
    let onRemove: (UUID) -> Void
    let onRetry: (UUID) -> Void
    let onMove: ((UUID, Int) -> Void)?
    let onTapTick: (() -> Void)?

    @Environment(ImageSourceLoader.self) private var imageSourceLoader
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    @State private var previewIndex: Int?

    init(
        entries: [ComposerOrderedAttachment],
        isEditing: Bool = false,
        onRemove: @escaping (UUID) -> Void,
        onRetry: @escaping (UUID) -> Void,
        onMove: ((UUID, Int) -> Void)? = nil,
        onTapTick: (() -> Void)? = nil
    ) {
        self.entries = entries
        self.isEditing = isEditing
        self.onRemove = onRemove
        self.onRetry = onRetry
        self.onMove = onMove
        self.onTapTick = onTapTick
    }

    private var tileHeight: CGFloat { isEditing ? 54 : 64 }
    private var tileRadius: CGFloat { isEditing ? 8 : 12 }
    private var scrimFill: Color { Color.black.opacity(reduceTransparency ? 0.90 : 0.62) }

    private var previewableImageItems: [ChatMediaItem] {
        entries.filter(\.canPreviewImage).map { $0.toChatMediaItem() }
    }

    var body: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 8) {
                ForEach(Array(entries.enumerated()), id: \.element.id) { index, entry in
                    tileView(entry: entry, index: index)
                }
            }
            .padding(.vertical, 2)
        }
        .fullScreenCover(isPresented: Binding(
            get: { previewIndex != nil && !previewableImageItems.isEmpty },
            set: { if !$0 { previewIndex = nil } }
        )) {
            ImageLightboxView(
                items: previewableImageItems,
                initialIndex: previewIndex ?? 0,
                source: .composer
            )
        }
    }

    // MARK: - Tile Container

    private func tileView(entry: ComposerOrderedAttachment, index: Int) -> some View {
        let shape = RoundedRectangle(cornerRadius: tileRadius, style: .continuous)
        let borderColor = entry.isQuoted ? tokens.accent.opacity(0.52) : tokens.lineStrong
        let fillColor = entry.isQuoted ? tokens.accentFill1 : tokens.fill1

        return ZStack {
            fillColor

            if entry.isImage {
                imageTileContent(entry: entry)
            } else {
                fileCardContent(entry: entry)
            }

            if entry.isUploading {
                ZStack {
                    scrimFill
                    UploadClockRingView(progress: entry.uploadProgress)
                }
                .accessibilityLabel("上传中")
            } else if entry.isFailed {
                retryCover(id: entry.id)
            }
        }
        .frame(
            minWidth: entry.isImage ? tileHeight : 144,
            maxWidth: entry.isImage ? tileHeight : 220,
            minHeight: tileHeight,
            maxHeight: tileHeight
        )
        .clipShape(shape)
        .overlay(shape.strokeBorder(borderColor, lineWidth: 1))
        .mochyElevation(.thumb)
        .overlay(alignment: .topLeading) {
            if entries.count >= 2 {
                Text("\(index + 1)")
                    .font(MochyFont.custom(size: 10, weight: .semibold))
                    .monospacedDigit()
                    .foregroundStyle(Color.white)
                    .frame(minWidth: 16, minHeight: 16)
                    .padding(.horizontal, 3)
                    .background(scrimFill, in: RoundedRectangle(cornerRadius: 4, style: .continuous))
                    .padding(4)
            }
        }
        .overlay(alignment: .bottomLeading) {
            if entry.isQuoted {
                MochyHugeicon(.quote, size: 11)
                    .foregroundStyle(tokens.onAccent)
                    .frame(width: 16, height: 16)
                    .background(tokens.accent, in: RoundedRectangle(cornerRadius: 4, style: .continuous))
                    .padding(4)
                    .accessibilityLabel("引用")
            }
        }
        .overlay(alignment: .topTrailing) {
            Button {
                onTapTick?()
                onRemove(entry.id)
            } label: {
                MochyHugeicon(.x, size: 10, strokeWidth: 2.0)
                    .foregroundStyle(Color.white)
                    .frame(width: 16, height: 16)
                    .background(scrimFill, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                    .padding(4)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel("移除 \(entry.filename)")
        }
        .overlay(alignment: .bottomTrailing) {
            if entries.count >= 2, let onMove {
                reorderControls(entry: entry, index: index, onMove: onMove)
                    .padding(4)
            }
        }
    }

    // MARK: - Inner Content & Overlays

    private func imageTileContent(entry: ComposerOrderedAttachment) -> some View {
        let mediaItem = entry.toChatMediaItem()
        return Button {
            guard entry.canPreviewImage else { return }
            onTapTick?()
            let imageEntries = entries.filter(\.canPreviewImage)
            if let idx = imageEntries.firstIndex(where: { $0.id == entry.id }) {
                previewIndex = idx
            }
        } label: {
            Group {
                if let uiImage = entry.previewUIImage(loader: imageSourceLoader) {
                    Image(uiImage: uiImage)
                        .resizable()
                        .scaledToFill()
                        .blur(radius: entry.isUploading ? 4 : 0)
                } else {
                    MochyHugeicon(.image, size: 20)
                        .foregroundStyle(tokens.ink3)
                        .onAppear {
                            if entry.needsRemotePreview {
                                imageSourceLoader.loadIfNeeded(item: mediaItem)
                            }
                        }
                }
            }
            .frame(width: tileHeight, height: tileHeight)
            .clipped()
        }
        .buttonStyle(.plain)
        .accessibilityLabel("预览 \(entry.filename)")
    }

    private func fileCardContent(entry: ComposerOrderedAttachment) -> some View {
        let lower = entry.mimeType.lowercased()
        let iconName: MochyIconName = (lower.hasPrefix("text/")
            || lower == "application/pdf"
            || lower == "application/json") ? .fileText : .file

        return HStack(spacing: 8) {
            MochyHugeicon(iconName, size: 18)
                .foregroundStyle(tokens.ink2)

            VStack(alignment: .leading, spacing: 2) {
                Text(entry.filename)
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(tokens.ink)
                    .lineLimit(1)
                    .truncationMode(.middle)

                if let size = entry.byteSize, size > 0 {
                    Text(MediaByteFormatter.format(size))
                        .font(MochyFont.metaMono)
                        .foregroundStyle(tokens.ink3)
                        .lineLimit(1)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .padding(.leading, 12)
        .padding(.trailing, 24)
    }

    private func retryCover(id: UUID) -> some View {
        Button {
            onTapTick?()
            onRetry(id)
        } label: {
            VStack(spacing: 2) {
                MochyHugeicon(.refreshCw, size: 14)
                Text("重试")
                    .font(MochyFont.meta)
            }
            .foregroundStyle(Color.white)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background(scrimFill)
        }
        .buttonStyle(.plain)
        .accessibilityLabel("重试上传")
    }

    private func reorderControls(
        entry: ComposerOrderedAttachment,
        index: Int,
        onMove: @escaping (UUID, Int) -> Void
    ) -> some View {
        HStack(spacing: 1) {
            if index > 0 {
                Button {
                    onTapTick?()
                    onMove(entry.id, -1)
                } label: {
                    MochyHugeicon(.chevronLeft, size: 10, strokeWidth: 2.0)
                        .foregroundStyle(Color.white)
                        .frame(width: 14, height: 16)
                        .background(scrimFill)
                }
                .buttonStyle(.plain)
                .accessibilityLabel("前移 \(entry.filename)")
            }
            if index < entries.count - 1 {
                Button {
                    onTapTick?()
                    onMove(entry.id, 1)
                } label: {
                    MochyHugeicon(.chevronRight, size: 10, strokeWidth: 2.0)
                        .foregroundStyle(Color.white)
                        .frame(width: 14, height: 16)
                        .background(scrimFill)
                }
                .buttonStyle(.plain)
                .accessibilityLabel("后移 \(entry.filename)")
            }
        }
        .clipShape(RoundedRectangle(cornerRadius: 4, style: .continuous))
    }
}
