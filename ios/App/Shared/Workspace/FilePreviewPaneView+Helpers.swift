import AVKit
import MochyCore
import PDFKit
import SwiftUI
import UIKit

/// Formatting helpers and circular header button styling for `FilePreviewPaneView`.
extension FilePreviewPaneView {
    func sourceLabel(for file: PreviewFile) -> String {
        switch file.source {
        case .cloudSpace: "文件空间"
        case .attachment: "会话附件"
        case .container: "工作区"
        }
    }

    func subtitleText(for file: PreviewFile) -> String {
        var parts = [
            sourceLabel(for: file),
            CloudSpaceFormatters.formatSize(file.size),
        ]
        if file.previewKind == .text && !previewStore.encoding.isEmpty {
            parts.append(previewStore.encoding.uppercased())
        }
        return parts.joined(separator: " · ")
    }

    func displayPath(for file: PreviewFile) -> String {
        guard !file.path.isEmpty else { return "" }
        if file.source == .cloudSpace {
            return CloudSpacePathRules.formatURI(file.path)
        }
        return file.path
    }

    func canCopyText(for file: PreviewFile) -> Bool {
        (file.previewKind == .text || file.previewKind == .markdown) && !previewStore.text.isEmpty
    }

    func openInTarget(for file: PreviewFile) -> PreviewDestinationTarget? {
        switch file.source {
        case .cloudSpace:
            return .cloudSpace(path: CloudSpaceFormatters.parentDirectory(of: file.path))
        case .container:
            guard let cid = file.containerId, !cid.isEmpty else { return nil }
            return .environment(id: cid)
        case .attachment:
            return nil
        }
    }

    func openInLabel(for file: PreviewFile) -> String? {
        switch file.source {
        case .cloudSpace: "在文件空间中打开"
        case .container:
            (file.containerId?.isEmpty == false) ? "在环境中打开" : nil
        case .attachment: nil
        }
    }
}

struct FilePreviewCircularActionButtonStyle: ButtonStyle {
    let isActive: Bool
    @Environment(\.mochyTokens) private var tokens

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .background {
                if isActive {
                    Circle().fill(tokens.accentFill1)
                } else if configuration.isPressed {
                    Circle().fill(tokens.fill1)
                }
            }
            .animation(MochyMotion.fade, value: configuration.isPressed)
    }
}

// MARK: - Native PDFKit Preview

struct PDFPreviewRepresentable: UIViewRepresentable {
    let data: Data
    let backgroundColor: UIColor
    let initialSnapshot: FilePreviewViewportSnapshot
    let onViewportChange: (Int, Double?, Double?, Double?) -> Void

    @MainActor
    final class Coordinator: NSObject {
        var loadedData: Data?
        var onViewportChange: (Int, Double?, Double?, Double?) -> Void
        var pendingRestoreSnapshot: FilePreviewViewportSnapshot?
        var isRestoringViewport = false

        init(onViewportChange: @escaping (Int, Double?, Double?, Double?) -> Void) {
            self.onViewportChange = onViewportChange
        }

        @objc func handleViewportNotification(_ notification: Notification) {
            guard let pdfView = notification.object as? PDFView else { return }
            captureViewport(from: pdfView)
        }

        func captureViewport(from pdfView: PDFView) {
            guard !isRestoringViewport,
                  pendingRestoreSnapshot == nil,
                  let document = pdfView.document,
                  let page = pdfView.currentDestination?.page ?? pdfView.currentPage else { return }
            let index = document.index(for: page)
            guard index != NSNotFound else { return }
            let rawScale = Double(pdfView.scaleFactor)
            let validScale: Double? = (rawScale.isFinite && rawScale > 0) ? rawScale : nil
            let destPoint = pdfView.currentDestination?.point
            let pointX: Double? = destPoint.flatMap { $0.x.isFinite ? Double($0.x) : nil }
            let pointY: Double? = destPoint.flatMap { $0.y.isFinite ? Double($0.y) : nil }
            onViewportChange(index, validScale, pointX, pointY)
        }

        func applyPendingRestoreIfReady(to pdfView: PDFView) {
            guard let snapshot = pendingRestoreSnapshot,
                  let document = pdfView.document,
                  document.pageCount > 0,
                  pdfView.bounds.width > 0,
                  pdfView.bounds.height > 0 else { return }
            pendingRestoreSnapshot = nil
            isRestoringViewport = true
            defer { isRestoringViewport = false }

            if let savedScale = snapshot.pdfScaleFactor, savedScale.isFinite, savedScale > 0 {
                let minScale = pdfView.minScaleFactor > 0 ? pdfView.minScaleFactor : 0.25
                let maxScale = pdfView.maxScaleFactor > minScale ? pdfView.maxScaleFactor : 10.0
                pdfView.autoScales = false
                pdfView.scaleFactor = min(max(CGFloat(savedScale), minScale), maxScale)
            } else {
                pdfView.autoScales = true
            }

            let clampedPage = min(max(0, snapshot.pdfPageIndex), document.pageCount - 1)
            if let page = document.page(at: clampedPage) {
                if let x = snapshot.pdfPointX, let y = snapshot.pdfPointY, x.isFinite, y.isFinite {
                    pdfView.go(to: PDFDestination(page: page, at: CGPoint(x: x, y: y)))
                } else if clampedPage > 0 {
                    pdfView.go(to: page)
                }
            }
        }
    }

    func makeCoordinator() -> Coordinator {
        Coordinator(onViewportChange: onViewportChange)
    }

    func makeUIView(context: Context) -> PDFView {
        let pdfView = PDFView()
        pdfView.autoScales = true
        pdfView.displayMode = .singlePageContinuous
        pdfView.displayDirection = .vertical
        pdfView.displaysPageBreaks = true
        pdfView.backgroundColor = backgroundColor
        let center = NotificationCenter.default
        for name: Notification.Name in [.PDFViewPageChanged, .PDFViewScaleChanged, .PDFViewVisiblePagesChanged] {
            center.addObserver(
                context.coordinator,
                selector: #selector(Coordinator.handleViewportNotification(_:)),
                name: name,
                object: pdfView
            )
        }
        loadDocument(into: pdfView, coordinator: context.coordinator)
        return pdfView
    }

    func updateUIView(_ uiView: PDFView, context: Context) {
        context.coordinator.onViewportChange = onViewportChange
        uiView.backgroundColor = backgroundColor
        if context.coordinator.loadedData != data {
            loadDocument(into: uiView, coordinator: context.coordinator)
        } else {
            context.coordinator.applyPendingRestoreIfReady(to: uiView)
        }
    }

    static func dismantleUIView(_ uiView: PDFView, coordinator: Coordinator) {
        coordinator.captureViewport(from: uiView)
        let center = NotificationCenter.default
        for name: Notification.Name in [.PDFViewPageChanged, .PDFViewScaleChanged, .PDFViewVisiblePagesChanged] {
            center.removeObserver(coordinator, name: name, object: uiView)
        }
    }

    private func loadDocument(into pdfView: PDFView, coordinator: Coordinator) {
        coordinator.isRestoringViewport = true
        coordinator.loadedData = data
        coordinator.pendingRestoreSnapshot = initialSnapshot
        pdfView.document = PDFDocument(data: data)
        coordinator.isRestoringViewport = false
        coordinator.applyPendingRestoreIfReady(to: pdfView)
        if coordinator.pendingRestoreSnapshot != nil {
            Task { @MainActor [weak pdfView, weak coordinator] in
                guard let pdfView, let coordinator else { return }
                coordinator.applyPendingRestoreIfReady(to: pdfView)
            }
        }
    }
}

// MARK: - Native AVKit Audio / Video Player

struct MediaPreviewPlayerView: View {
    let store: FilePreviewStore
    let file: PreviewFile

    @Environment(\.mochyTokens) private var tokens
    @State private var player: AVPlayer?
    @State private var mediaError: String?

    var body: some View {
        VStack(spacing: 16) {
            if let mediaError {
                VStack(spacing: 8) {
                    MochyHugeicon(.alertCircle, size: 24)
                        .foregroundStyle(tokens.dangerInk)
                    Text(mediaError)
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink2)
                }
                .padding(24)
            } else if let player {
                if file.previewKind == .audio {
                    VStack(spacing: 20) {
                        Spacer()
                        RoundedRectangle(cornerRadius: 16, style: .continuous)
                            .fill(tokens.fill1)
                            .frame(width: 72, height: 72)
                            .overlay {
                                MochyHugeicon(.play, size: 28)
                                    .foregroundStyle(tokens.accentInk)
                            }
                        Text(file.name)
                            .font(MochyFont.bodyMedium)
                            .foregroundStyle(tokens.ink)
                            .lineLimit(2)
                            .multilineTextAlignment(.center)
                            .padding(.horizontal, 24)
                        VideoPlayer(player: player)
                            .frame(height: 68)
                            .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
                            .padding(.horizontal, 20)
                        Spacer()
                    }
                } else {
                    VideoPlayer(player: player)
                        .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
                        .padding(16)
                }
            } else {
                ProgressView()
                    .tint(tokens.ink3)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .task(id: "\(file.source.rawValue):\(file.id):\(file.path)") {
            player?.pause()
            player = nil
            mediaError = nil
            do {
                let target = try await store.resolveDownloadTarget(for: file)
                let asset: AVURLAsset
                if target.headers.isEmpty {
                    asset = AVURLAsset(url: target.url)
                } else {
                    asset = AVURLAsset(
                        url: target.url,
                        options: ["AVURLAssetHTTPHeaderFieldsKey": target.headers]
                    )
                }
                player = AVPlayer(playerItem: AVPlayerItem(asset: asset))
            } catch {
                if let url = store.contentURL {
                    player = AVPlayer(url: url)
                } else {
                    mediaError = error.localizedDescription
                }
            }
        }
        .onDisappear {
            player?.pause()
        }
    }
}

// MARK: - Zoomable Image Viewer

struct ZoomablePreviewImageView: View {
    let image: UIImage
    let accessibilityName: String
    let onViewportChange: (Double, Double, Double) -> Void

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var scale: CGFloat
    @State private var lastScale: CGFloat
    @State private var offset: CGSize
    @State private var lastOffset: CGSize

    init(
        image: UIImage,
        accessibilityName: String,
        initialSnapshot: FilePreviewViewportSnapshot,
        onViewportChange: @escaping (Double, Double, Double) -> Void
    ) {
        self.image = image
        self.accessibilityName = accessibilityName
        self.onViewportChange = onViewportChange
        let clampedScale = CGFloat(min(5.0, max(1.0, initialSnapshot.imageScale)))
        let initialOffset = clampedScale > 1.02
            ? CGSize(width: initialSnapshot.imageOffsetX, height: initialSnapshot.imageOffsetY)
            : .zero
        _scale = State(initialValue: clampedScale)
        _lastScale = State(initialValue: clampedScale)
        _offset = State(initialValue: initialOffset)
        _lastOffset = State(initialValue: initialOffset)
    }

    var body: some View {
        GeometryReader { proxy in
            ScrollView([.horizontal, .vertical], showsIndicators: false) {
                Image(uiImage: image)
                    .resizable()
                    .scaledToFit()
                    .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
                    .scaleEffect(scale)
                    .offset(offset)
                    .frame(minWidth: proxy.size.width, minHeight: proxy.size.height)
                    .padding(16)
                    .contentShape(Rectangle())
                    .gesture(magnificationGesture)
                    .simultaneousGesture(scale > 1.01 ? panGesture : nil)
                    .onTapGesture(count: 2) {
                        let nextScale: CGFloat = scale > 1.05 ? 1.0 : 2.5
                        let update = {
                            scale = nextScale; lastScale = nextScale
                            offset = .zero; lastOffset = .zero
                            persistViewport()
                        }
                        if reduceMotion { update() } else { withAnimation(MochyMotion.layout, update) }
                    }
                    .accessibilityLabel(accessibilityName)
            }
        }
        .onDisappear { persistViewport() }
    }

    private func persistViewport() {
        onViewportChange(Double(scale), Double(offset.width), Double(offset.height))
    }

    private var magnificationGesture: some Gesture {
        MagnifyGesture()
            .onChanged { scale = min(5.0, max(1.0, lastScale * $0.magnification)) }
            .onEnded { _ in
                lastScale = scale
                if scale <= 1.02 {
                    scale = 1.0; lastScale = 1.0; offset = .zero; lastOffset = .zero
                }
                persistViewport()
            }
    }

    private var panGesture: some Gesture {
        DragGesture()
            .onChanged {
                offset = CGSize(
                    width: lastOffset.width + $0.translation.width,
                    height: lastOffset.height + $0.translation.height
                )
            }
            .onEnded { _ in lastOffset = offset; persistViewport() }
    }
}
