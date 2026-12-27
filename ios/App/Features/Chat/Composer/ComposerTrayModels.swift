import MochyCore
import SwiftUI
import UIKit

/// Tray presentation helpers directly on `ComposerOrderedAttachment`.
extension ComposerOrderedAttachment {
    var isImage: Bool {
        switch kind {
        case .imageUpload, .loadingPhoto: true
        case .quoted(let item): item.isImage
        case .fileUpload: false
        }
    }

    var canPreviewImage: Bool {
        switch kind {
        case .imageUpload: true
        case .quoted(let item): item.isImage
        case .fileUpload, .loadingPhoto: false
        }
    }

    var needsRemotePreview: Bool {
        switch kind {
        case .quoted(let item): item.isImage && item.previewData == nil
        case .imageUpload, .fileUpload, .loadingPhoto: false
        }
    }

    var isQuoted: Bool {
        switch kind {
        case .quoted(let item): item.isQuotedReference
        case .imageUpload, .fileUpload, .loadingPhoto: false
        }
    }

    var filename: String {
        switch kind {
        case .imageUpload(let item): item.filename
        case .fileUpload(let item): item.filename
        case .quoted(let item): item.filename
        case .loadingPhoto(let slot): slot.filename
        }
    }

    var mimeType: String {
        switch kind {
        case .imageUpload(let item): item.mimeType
        case .fileUpload(let item): item.mimeType
        case .quoted(let item): item.mimeType
        case .loadingPhoto: "image/jpeg"
        }
    }

    var byteSize: Int64? {
        switch kind {
        case .imageUpload(let item): Int64(item.data.count)
        case .fileUpload(let item): Int64(item.data.count)
        case .quoted(let item): item.byteSize
        case .loadingPhoto: nil
        }
    }

    var uploadProgress: Double? {
        switch kind {
        case .imageUpload(let item):
            if case .uploading(let p) = item.status { return p }
            return nil
        case .fileUpload(let item):
            if case .uploading(let p) = item.status { return p }
            return nil
        case .quoted, .loadingPhoto:
            return nil
        }
    }

    @MainActor
    func previewUIImage(loader: ImageSourceLoader) -> UIImage? {
        switch kind {
        case .imageUpload(let item):
            return UIImage(data: item.data)
        case .quoted(let item):
            if let data = item.previewData, let img = UIImage(data: data) { return img }
            return loader.loadedAsset(for: toChatMediaItem())?.image
        case .fileUpload, .loadingPhoto:
            return nil
        }
    }

    func toChatMediaItem() -> ChatMediaItem {
        switch kind {
        case .imageUpload(let item):
            return ChatMediaItem(
                id: item.id.uuidString,
                kind: "image",
                localData: item.data,
                filename: item.filename,
                mimeType: item.mimeType,
                size: Int64(item.data.count)
            )
        case .quoted(let item):
            if let seeded = item.seededAttachment {
                return ChatMediaItem(
                    id: seeded.id,
                    kind: item.isImage ? "image" : "file",
                    url: seeded.url,
                    localData: item.previewData,
                    ref: seeded.ref ?? seeded.key,
                    quotedRef: seeded.quotedRef,
                    filename: item.filename,
                    mimeType: item.mimeType,
                    size: item.byteSize
                )
            }
            return ChatMediaItem(
                id: item.id.uuidString,
                kind: "image",
                url: item.previewURL,
                localData: item.previewData,
                ref: item.quotedRef,
                quotedRef: item.quotedRef,
                filename: item.filename,
                mimeType: item.mimeType,
                size: item.byteSize
            )
        case .fileUpload(let item):
            return ChatMediaItem(
                id: item.id.uuidString,
                kind: "file",
                localData: item.data,
                filename: item.filename,
                mimeType: item.mimeType,
                size: Int64(item.data.count)
            )
        case .loadingPhoto(let slot):
            return ChatMediaItem(
                id: slot.id.uuidString,
                kind: "image",
                filename: slot.filename,
                mimeType: "image/jpeg"
            )
        }
    }
}

/// Conic `24×24pt` pie clock upload progress ring (`image-upload-clock`).
struct UploadClockRingView: View {
    let progress: Double?

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var spinAngle: Double = 0

    private var isIndeterminate: Bool {
        guard let progress else { return true }
        return progress <= 0.12
    }

    private var clampedFraction: Double {
        if isIndeterminate { return 0.25 }
        return min(1.0, max(0.08, progress ?? 0.25))
    }

    var body: some View {
        ZStack {
            Circle()
                .stroke(Color.white.opacity(0.85), lineWidth: 2)

            ConicPieSlice(fraction: clampedFraction)
                .fill(Color.white.opacity(0.90))
                .padding(3)
                .rotationEffect(.degrees(isIndeterminate ? spinAngle : 0))
        }
        .frame(width: 24, height: 24)
        .onAppear { startSpinIfNeeded() }
        .onChange(of: isIndeterminate) { _, _ in startSpinIfNeeded() }
    }

    private func startSpinIfNeeded() {
        guard isIndeterminate && !reduceMotion else {
            spinAngle = 0
            return
        }
        spinAngle = 0
        withAnimation(.linear(duration: 1.2).repeatForever(autoreverses: false)) {
            spinAngle = 360
        }
    }
}

private struct ConicPieSlice: Shape {
    var fraction: Double

    var animatableData: Double {
        get { fraction }
        set { fraction = newValue }
    }

    func path(in rect: CGRect) -> Path {
        let center = CGPoint(x: rect.midX, y: rect.midY)
        let radius = min(rect.width, rect.height) * 0.5
        let start = Angle.degrees(-90)
        let end = Angle.degrees(-90 + 360 * min(1, max(0, fraction)))
        var path = Path()
        path.move(to: center)
        path.addArc(center: center, radius: radius, startAngle: start, endAngle: end, clockwise: false)
        path.closeSubpath()
        return path
    }
}
