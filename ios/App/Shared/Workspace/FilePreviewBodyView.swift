import MochyCore
import SwiftUI
import UIKit

/// Multi-format file preview body shared by Cloud Space, Environments, and Chat SessionPanel (CS-06).
struct FilePreviewBodyView: View {
    let store: FilePreviewStore
    let onDownload: () -> Void
    let onCopyCode: (String) -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        if let file = store.currentFile {
            VStack(spacing: 0) {
                contentArea(for: file)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)

                if store.hasMore || store.isTruncated || (store.isLoading && !store.text.isEmpty) {
                    chunkPaginationFooter
                }
            }
        }
    }

    @ViewBuilder
    private func contentArea(for file: PreviewFile) -> some View {
        if store.isLoading && store.text.isEmpty && store.binaryData == nil && store.contentURL == nil {
            VStack {
                Spacer()
                ProgressView()
                    .tint(tokens.ink3)
                    .accessibilityLabel("加载预览中")
                Spacer()
            }
        } else if let errorMessage = store.errorMessage, !errorMessage.isEmpty {
            errorState(message: errorMessage)
        } else if file.previewKind == .unsupported || !file.previewable {
            unsupportedState
        } else {
            switch file.previewKind {
            case .text:
                CodeLinesPreviewView(
                    text: store.text,
                    wrapText: store.wrapText,
                    initialLineAnchor: store.viewportSnapshot(for: file).lineAnchor,
                    onLineAnchorChange: { anchor in
                        store.updateViewportSnapshot(for: file) { $0.lineAnchor = anchor }
                    }
                )
            case .markdown:
                MarkdownPreviewScrollView(
                    text: store.text,
                    initialOffsetY: store.viewportSnapshot(for: file).markdownOffsetY,
                    onCopyCode: onCopyCode,
                    onOffsetChange: { offsetY in
                        store.updateViewportSnapshot(for: file) { $0.markdownOffsetY = offsetY }
                    }
                )
            case .image:
                if let data = store.binaryData, let uiImage = UIImage(data: data) {
                    ZoomablePreviewImageView(
                        image: uiImage,
                        accessibilityName: file.name,
                        initialSnapshot: store.viewportSnapshot(for: file),
                        onViewportChange: { scale, offsetX, offsetY in
                            store.updateViewportSnapshot(for: file) {
                                $0.imageScale = scale
                                $0.imageOffsetX = offsetX
                                $0.imageOffsetY = offsetY
                            }
                        }
                    )
                } else {
                    unsupportedState
                }
            case .pdf:
                if let data = store.binaryData {
                    PDFPreviewRepresentable(
                        data: data,
                        backgroundColor: tokens.uiCanvas,
                        initialSnapshot: store.viewportSnapshot(for: file),
                        onViewportChange: { pageIndex, scaleFactor, pointX, pointY in
                            store.updateViewportSnapshot(for: file) {
                                $0.pdfPageIndex = pageIndex
                                $0.pdfScaleFactor = scaleFactor
                                $0.pdfPointX = pointX
                                $0.pdfPointY = pointY
                            }
                        }
                    )
                    .ignoresSafeArea(edges: .horizontal)
                } else {
                    unsupportedState
                }
            case .audio, .video:
                MediaPreviewPlayerView(store: store, file: file)
            case .unsupported:
                unsupportedState
            }
        }
    }

    private func errorState(message: String) -> some View {
        VStack(spacing: 12) {
            Spacer()
            MochyHugeicon(.alertCircle, size: 28)
                .foregroundStyle(tokens.dangerInk)
            VStack(spacing: 4) {
                Text("无法预览")
                    .font(MochyFont.bodyMedium)
                    .foregroundStyle(tokens.ink)
                Text(message)
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink2)
                    .multilineTextAlignment(.center)
                    .frame(maxWidth: 280)
            }
            Button {
                Task { await store.reload() }
            } label: {
                HStack(spacing: 6) {
                    MochyHugeicon(.refreshCw, size: 14)
                    Text("重试")
                }
            }
            .buttonStyle(MochyButtonStyle(.quiet, size: .sm))
            Spacer()
        }
        .padding(24)
    }

    private var unsupportedState: some View {
        VStack(spacing: 12) {
            Spacer()
            MochyHugeicon(.fileQuestion, size: 32)
                .foregroundStyle(tokens.ink3)
            Text("暂不支持在线预览此文件")
                .font(MochyFont.bodyMedium)
                .foregroundStyle(tokens.ink)
            Button(action: onDownload) {
                HStack(spacing: 6) {
                    MochyHugeicon(.download, size: 14)
                    Text("下载文件")
                }
            }
            .buttonStyle(MochyButtonStyle(.primary, size: .sm))
            Spacer()
        }
        .padding(24)
    }

    private var chunkPaginationFooter: some View {
        HStack(spacing: 8) {
            Text(
                "\(CloudSpaceFormatters.formatSize(store.loadedBytes)) / \(CloudSpaceFormatters.formatSize(store.totalBytes))"
            )
            .font(MochyFont.metaMono)
            .foregroundStyle(tokens.ink3)

            Spacer(minLength: 8)

            if store.isTruncated {
                Text("已达预览上限")
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.ink3)
            } else if store.hasMore {
                Button {
                    Task { await store.loadMore() }
                } label: {
                    Text(store.isLoading ? "加载中…" : "加载更多")
                }
                .buttonStyle(MochyButtonStyle(.quiet, size: .sm))
                .disabled(store.isLoading)
            }
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 6)
    }
}

// MARK: - Line-Numbered Code Viewer

private struct CodeLinesPreviewView: View {
    let text: String
    let wrapText: Bool
    let initialLineAnchor: Int
    let onLineAnchorChange: (Int) -> Void

    @Environment(\.mochyTokens) private var tokens
    @State private var visibleLines: Set<Int> = []
    @State private var didRestore = false

    private var lines: [String] {
        text.components(separatedBy: "\n")
    }

    var body: some View {
        if wrapText {
            codeScrollView(axes: .vertical, wrapped: true)
        } else {
            codeScrollView(axes: [.horizontal, .vertical], wrapped: false)
        }
    }

    private func codeScrollView(axes: Axis.Set, wrapped: Bool) -> some View {
        ScrollViewReader { proxy in
            ScrollView(axes) {
                linesStack(wrapped: wrapped)
            }
            .onAppear {
                restoreAnchorIfNeeded(proxy: proxy)
            }
            .onChange(of: lines.count) { _, _ in
                if !didRestore {
                    restoreAnchorIfNeeded(proxy: proxy)
                }
            }
        }
    }

    private func restoreAnchorIfNeeded(proxy: ScrollViewProxy) {
        guard !lines.isEmpty else { return }
        if initialLineAnchor > 0 {
            let target = min(initialLineAnchor, lines.count - 1)
            proxy.scrollTo(target, anchor: .top)
        }
        didRestore = true
    }

    private func linesStack(wrapped: Bool) -> some View {
        LazyVStack(alignment: .leading, spacing: 0) {
            ForEach(Array(lines.enumerated()), id: \.offset) { idx, line in
                HStack(alignment: .top, spacing: 0) {
                    Text("\(idx + 1)")
                        .font(MochyFont.metaMono)
                        .foregroundStyle(tokens.ink3)
                        .frame(width: 44, alignment: .trailing)
                        .padding(.trailing, 12)
                        .padding(.top, 2)

                    Text(line.isEmpty ? " " : line)
                        .font(MochyFont.code)
                        .foregroundStyle(tokens.inkSoft)
                        .lineSpacing(4)
                        .textSelection(.enabled)
                        .fixedSize(horizontal: !wrapped, vertical: true)
                        .frame(maxWidth: wrapped ? .infinity : nil, alignment: .leading)
                        .padding(.trailing, 16)
                }
                .padding(.vertical, 1)
                .id(idx)
                .onAppear {
                    visibleLines.insert(idx)
                    if didRestore, let top = visibleLines.min() {
                        onLineAnchorChange(top)
                    }
                }
                .onDisappear {
                    visibleLines.remove(idx)
                    if didRestore, let top = visibleLines.min() {
                        onLineAnchorChange(top)
                    }
                }
            }
        }
        .padding(.vertical, 12)
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

// MARK: - Scroll-Preserving Markdown Viewer

private struct MarkdownScrollMetrics: Equatable, Sendable {
    let visibleMinY: CGFloat
    let contentHeight: CGFloat
    let containerHeight: CGFloat
}

private struct MarkdownPreviewScrollView: View {
    let text: String
    let initialOffsetY: Double
    let onCopyCode: (String) -> Void
    let onOffsetChange: (Double) -> Void

    @State private var scrollPosition = ScrollPosition()
    @State private var pendingRestoreY: CGFloat?
    @State private var didInitRestore = false

    var body: some View {
        ScrollView {
            MarkdownTextView(
                text: text,
                isStreaming: false,
                isDocumentPreviewStyle: true,
                onCopyCode: onCopyCode
            )
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, 20)
            .padding(.vertical, 16)
        }
        .scrollPosition($scrollPosition)
        .onAppear {
            guard !didInitRestore else { return }
            didInitRestore = true
            if initialOffsetY > 0 {
                pendingRestoreY = CGFloat(initialOffsetY)
            }
        }
        .onScrollPhaseChange { _, newPhase in
            if newPhase == .tracking || newPhase == .interacting || newPhase == .decelerating {
                pendingRestoreY = nil
            }
        }
        .onScrollGeometryChange(for: MarkdownScrollMetrics.self) { geo in
            MarkdownScrollMetrics(
                visibleMinY: max(0, geo.visibleRect.minY),
                contentHeight: geo.contentSize.height,
                containerHeight: geo.containerSize.height
            )
        } action: { _, metrics in
            if let target = pendingRestoreY {
                let maxScroll = max(0, metrics.contentHeight - metrics.containerHeight)
                if maxScroll > 0 {
                    let clamped = min(target, maxScroll)
                    pendingRestoreY = nil
                    scrollPosition.scrollTo(y: clamped)
                }
                return
            }
            onOffsetChange(Double(metrics.visibleMinY))
        }
    }
}
