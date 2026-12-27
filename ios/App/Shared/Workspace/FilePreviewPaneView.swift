import MochyCore
import SwiftUI
import UIKit

/// Shared full-screen mobile flat preview pane over `MochyWindowCanvas()` (CS-06).
/// Reused by Cloud Space, Environments, and Chat SessionPanel.
struct FilePreviewPaneView: View {
    let isDocked: Bool
    let allowHeaderDrag: Bool
    let onClose: () -> Void
    let onOpenInDestination: ((PreviewDestinationTarget) -> Void)?
    let onQuoteFile: ((String) -> Void)?
    let onOpenConversation: ((String) -> Void)?

    @Environment(FilePreviewStore.self) var previewStore
    @Environment(CloudSpaceStore.self) private var cloudSpaceStore
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var downloadError: String?
    @State private var isExporting = false
    @State private var shareItem: ShareExportItem?
    @State private var copiedContent = false
    @State private var copiedPath = false
    @State private var swapDimmed = false
    @State private var copyContentTask: Task<Void, Never>?
    @State private var copyPathTask: Task<Void, Never>?
    @State private var exportTask: Task<Void, Never>?
    @State private var exportGeneration: UInt64 = 0

    init(
        isDocked: Bool = false,
        allowHeaderDrag: Bool = true,
        onClose: @escaping () -> Void,
        onOpenInDestination: ((PreviewDestinationTarget) -> Void)? = nil,
        onQuoteFile: ((String) -> Void)? = nil,
        onOpenConversation: ((String) -> Void)? = nil
    ) {
        self.isDocked = isDocked
        self.allowHeaderDrag = allowHeaderDrag
        self.onClose = onClose
        self.onOpenInDestination = onOpenInDestination
        self.onQuoteFile = onQuoteFile
        self.onOpenConversation = onOpenConversation
    }

    private var fileKey: String {
        guard let file = previewStore.currentFile else { return "" }
        return "\(file.source.rawValue):\(file.id):\(file.path)"
    }

    var body: some View {
        ZStack {
            if !isDocked {
                MochyWindowCanvas()
                    .ignoresSafeArea()
            }

            if let file = previewStore.currentFile {
                VStack(spacing: 0) {
                    headerBar(for: file)

                    if let downloadError, !downloadError.isEmpty {
                        Text(downloadError)
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.dangerInk)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .padding(.horizontal, 16)
                            .padding(.vertical, 8)
                            .background(tokens.dangerSoft)
                    }

                    FilePreviewBodyView(
                        store: previewStore,
                        onDownload: { triggerDownloadShare(for: file) },
                        onCopyCode: { code in
                            UIPasteboard.general.string = code
                            tactile.branchSwitchTick()
                        }
                    )
                    .opacity(swapDimmed ? 0.45 : 1.0)
                    .animation(reduceMotion ? nil : MochyMotion.fade, value: swapDimmed)

                    if file.source == .cloudSpace, let onOpenConversation {
                        FileSpaceReferencesBarView(
                            references: cloudSpaceStore.activeReferences,
                            isLoading: cloudSpaceStore.referencesLoading,
                            onOpenConversation: onOpenConversation
                        )
                    }

                    if !displayPath(for: file).isEmpty || (openInTarget(for: file) != nil && onOpenInDestination != nil) {
                        footerBar(for: file)
                    }
                }
            }
        }
        .onChange(of: fileKey) { oldValue, newValue in
            exportGeneration &+= 1
            exportTask?.cancel()
            exportTask = nil
            isExporting = false
            downloadError = nil
            copiedContent = false
            copiedPath = false
            guard !reduceMotion, !oldValue.isEmpty, !newValue.isEmpty, oldValue != newValue else { return }
            swapDimmed = true
            Task { @MainActor in
                do { try await Task.sleep(for: .milliseconds(40)) } catch { return }
                swapDimmed = false
            }
        }
        .task(id: fileKey) {
            guard let file = previewStore.currentFile, file.source == .cloudSpace else { return }
            if cloudSpaceStore.activeReferenceFileId != file.id {
                await cloudSpaceStore.loadReferences(fileId: file.id)
            }
        }
        .sheet(item: $shareItem) { item in
            MochyActivityShareSheet(items: [item.url]) { _ in
                previewStore.cleanupExportedTemporaryFile(at: item.url)
                if shareItem?.id == item.id {
                    shareItem = nil
                }
            }
            .presentationDetents([.medium, .large])
        }
        .onDisappear {
            exportGeneration &+= 1
            exportTask?.cancel()
            exportTask = nil
            isExporting = false
            copyContentTask?.cancel()
            copyPathTask?.cancel()
        }
        .paneInteractiveDismiss(allowHeaderDrag: allowHeaderDrag) {
            tactile.modeToggle()
            onClose()
        }
    }

    // MARK: - Header (48pt + gradient hairline)

    private func headerBar(for file: PreviewFile) -> some View {
        VStack(spacing: 0) {
            HStack(spacing: 8) {
                VStack(alignment: .leading, spacing: 1) {
                    Text(file.name)
                        .font(MochyFont.bodyMedium)
                        .foregroundStyle(tokens.ink)
                        .lineLimit(1)

                    Text(subtitleText(for: file))
                        .font(MochyFont.meta)
                        .foregroundStyle(tokens.ink3)
                        .lineLimit(1)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .opacity(swapDimmed ? 0.45 : 1.0)

                HStack(spacing: 2) {
                    if let onQuoteFile {
                        headerActionButton(
                            icon: .messageSquare,
                            label: "引用到对话",
                            isActive: false
                        ) {
                            tactile.branchSwitchTick()
                            let uri = displayPath(for: file)
                            onQuoteFile(uri.isEmpty ? file.path : uri)
                        }
                    }

                    if file.previewKind == .text {
                        headerActionButton(
                            icon: .textWrap,
                            label: "自动换行",
                            isActive: previewStore.wrapText
                        ) {
                            tactile.branchSwitchTick()
                            previewStore.wrapText.toggle()
                        }
                    }

                    if canCopyText(for: file) {
                        headerActionButton(
                            icon: copiedContent ? .check : .copy,
                            label: copiedContent ? "已复制" : "复制内容",
                            isActive: false,
                            tintOverride: copiedContent ? tokens.okInk : nil
                        ) {
                            copyTextContent()
                        }
                    }

                    Button {
                        triggerDownloadShare(for: file)
                    } label: {
                        Group {
                            if isExporting {
                                ProgressView()
                                    .controlSize(.small)
                                    .tint(tokens.ink2)
                            } else {
                                MochyHugeicon(.download, size: 17)
                                    .foregroundStyle(tokens.ink2)
                            }
                        }
                        .frame(width: 44, height: 44)
                        .contentShape(Circle())
                    }
                    .buttonStyle(FilePreviewCircularActionButtonStyle(isActive: false))
                    .disabled(isExporting)
                    .accessibilityLabel("下载或分享")

                    headerActionButton(
                        icon: .x,
                        label: "关闭预览",
                        isActive: false
                    ) {
                        tactile.modeToggle()
                        onClose()
                    }
                }
            }
            .padding(.leading, 16)
            .padding(.trailing, 8)
            .frame(minHeight: 48)

            MochyGradientHairline(axis: .horizontal, inset: 18)
        }
        .paneDismissHeader()
    }

    private func headerActionButton(
        icon: MochyIconName,
        label: String,
        isActive: Bool,
        tintOverride: Color? = nil,
        action: @escaping () -> Void
    ) -> some View {
        Button(action: action) {
            MochyHugeicon(icon, size: 17)
                .foregroundStyle(tintOverride ?? (isActive ? tokens.accentInk : tokens.ink2))
                .frame(width: 44, height: 44)
                .contentShape(Circle())
        }
        .buttonStyle(FilePreviewCircularActionButtonStyle(isActive: isActive))
        .accessibilityLabel(label)
    }

    // MARK: - Footer

    private func footerBar(for file: PreviewFile) -> some View {
        let pathText = displayPath(for: file)
        return HStack(spacing: 12) {
            if !pathText.isEmpty {
                Button {
                    copyPath(pathText)
                } label: {
                    HStack(spacing: 4) {
                        if copiedPath {
                            MochyHugeicon(.check, size: 12)
                                .foregroundStyle(tokens.okInk)
                        }
                        Text(copiedPath ? "已复制路径" : pathText)
                            .font(MochyFont.metaMono)
                            .foregroundStyle(copiedPath ? tokens.okInk : tokens.ink3)
                            .lineLimit(1)
                            .truncationMode(.middle)
                    }
                    .frame(minWidth: 44, minHeight: 44, alignment: .leading)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .frame(maxWidth: .infinity, alignment: .leading)
                .accessibilityLabel("复制路径 \(pathText)")
            } else {
                Spacer(minLength: 0)
            }

            if let onOpenInDestination,
               let target = openInTarget(for: file),
               let label = openInLabel(for: file) {
                Button {
                    tactile.branchSwitchTick()
                    onOpenInDestination(target)
                } label: {
                    Text(label)
                        .font(MochyFont.metaMedium)
                        .foregroundStyle(tokens.accentInk)
                        .lineLimit(1)
                        .frame(minWidth: 44, minHeight: 44)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
            }
        }
        .padding(.horizontal, 16)
        .padding(.top, 4)
        .padding(.bottom, 8)
    }

    // MARK: - Actions

    private func copyTextContent() {
        guard !previewStore.text.isEmpty else { return }
        UIPasteboard.general.string = previewStore.text
        tactile.branchSwitchTick()
        copiedContent = true
        copyContentTask?.cancel()
        copyContentTask = Task { @MainActor in
            do { try await Task.sleep(for: .milliseconds(1500)) } catch { return }
            copiedContent = false
        }
    }

    private func copyPath(_ path: String) {
        UIPasteboard.general.string = path
        tactile.branchSwitchTick()
        copiedPath = true
        copyPathTask?.cancel()
        copyPathTask = Task { @MainActor in
            do { try await Task.sleep(for: .milliseconds(1500)) } catch { return }
            copiedPath = false
        }
    }

    private func triggerDownloadShare(for file: PreviewFile) {
        guard !isExporting else { return }
        downloadError = nil
        isExporting = true
        exportGeneration &+= 1
        let expectedGen = exportGeneration
        let expectedKey = fileKey
        tactile.modeToggle()
        exportTask = Task { @MainActor in
            defer {
                if exportGeneration == expectedGen {
                    isExporting = false
                    exportTask = nil
                }
            }
            do {
                let url = try await previewStore.exportTemporaryFile(for: file)
                guard !Task.isCancelled,
                      exportGeneration == expectedGen,
                      fileKey == expectedKey else {
                    previewStore.cleanupExportedTemporaryFile(at: url)
                    return
                }
                shareItem = ShareExportItem(url: url)
            } catch {
                if error is CancellationError { return }
                guard exportGeneration == expectedGen, fileKey == expectedKey else { return }
                downloadError = error.localizedDescription
                tactile.runEnded(succeeded: false)
            }
        }
    }
}
