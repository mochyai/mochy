import Foundation
import Observation
import os

public struct FilePreviewViewportSnapshot: Equatable, Sendable {
    public var lineAnchor: Int = 0
    public var markdownOffsetY: Double = 0
    public var imageScale: Double = 1.0
    public var imageOffsetX: Double = 0
    public var imageOffsetY: Double = 0
    public var pdfPageIndex: Int = 0
    public var pdfScaleFactor: Double?
    public var pdfPointX: Double?
    public var pdfPointY: Double?

    public init(
        lineAnchor: Int = 0, markdownOffsetY: Double = 0,
        imageScale: Double = 1.0, imageOffsetX: Double = 0,
        imageOffsetY: Double = 0, pdfPageIndex: Int = 0,
        pdfScaleFactor: Double? = nil, pdfPointX: Double? = nil, pdfPointY: Double? = nil
    ) {
        self.lineAnchor = lineAnchor; self.markdownOffsetY = markdownOffsetY
        self.imageScale = imageScale; self.imageOffsetX = imageOffsetX
        self.imageOffsetY = imageOffsetY; self.pdfPageIndex = pdfPageIndex
        self.pdfScaleFactor = pdfScaleFactor; self.pdfPointX = pdfPointX; self.pdfPointY = pdfPointY
    }
}

public struct ToolSourceViewportSnapshot: Equatable, Sendable {
    public var activeIndex: Int = 0
    public var legendOpen: Bool = false
    public var scrollOffsetY: Double = 0

    public init(activeIndex: Int = 0, legendOpen: Bool = false, scrollOffsetY: Double = 0) {
        self.activeIndex = activeIndex; self.legendOpen = legendOpen; self.scrollOffsetY = scrollOffsetY
    }
}

@Observable
@MainActor
public final class FilePreviewStore {
    private static let logger = Logger(subsystem: "ai.mochy.ios", category: "FilePreviewStore")
    public private(set) var currentFile: PreviewFile?
    public private(set) var loadedFileKey: String?
    public private(set) var isLoading: Bool = false
    public private(set) var errorCode: String?
    public private(set) var errorMessage: String?
    public private(set) var rawBytes: Data = Data()
    public private(set) var text: String = ""
    public private(set) var encoding: String = ""
    public private(set) var loadedBytes: Int64 = 0
    public private(set) var totalBytes: Int64 = 0
    public private(set) var binaryData: Data?
    public private(set) var binaryContentType: String?
    public private(set) var contentURL: URL?
    public private(set) var exportedTempURL: URL?
    public var wrapText: Bool = false

    private let client: FilePreviewClient
    private var requestVersion: Int = 0
    private var scopeGeneration: UInt64 = 0
    private var activeLoadTasks: [String: (version: Int, task: Task<Void, Never>)] = [:]
    @ObservationIgnored private var fileViewports: [String: FilePreviewViewportSnapshot] = [:]
    @ObservationIgnored private var toolSourceViewports: [String: ToolSourceViewportSnapshot] = [:]

    public init(session: AppSessionStore) {
        self.client = FilePreviewClient(session: session.apiSession)
    }

    public init(client: FilePreviewClient) {
        self.client = client
    }

    public var hasMore: Bool {
        guard let file = currentFile else { return false }
        guard file.previewKind == .text || file.previewKind == .markdown else { return false }
        return loadedBytes < totalBytes && loadedBytes < FilePreviewRules.maxTextBytes
    }

    public var isTruncated: Bool {
        totalBytes > loadedBytes && loadedBytes >= FilePreviewRules.maxTextBytes
    }

    public static func fileKey(for file: PreviewFile) -> String {
        "\(file.source.rawValue):\(file.id):\(file.path):\(file.size)"
    }

    public static func toolSourceKey(for calls: [ToolCallItem]) -> String {
        calls.map(\.id).joined(separator: "|")
    }

    public func open(_ file: PreviewFile) async {
        await beginTrackedOpen(file, assignCurrent: true)
    }

    /// Ensures `file` has finished loading without getting stranded when a previous view `.task`
    /// cancels concurrently during a Compact<->Regular remount.
    public func ensureLoaded(_ file: PreviewFile) async {
        let targetKey = Self.fileKey(for: file)
        if currentFile == file && loadedFileKey == targetKey { return }
        if currentFile == file, let existing = activeLoadTasks[targetKey] {
            let awaitedVersion = existing.version
            await existing.task.value
            guard !Task.isCancelled, currentFile == file, requestVersion == awaitedVersion else { return }
            if loadedFileKey == targetKey || errorMessage != nil { return }
        }
        guard !Task.isCancelled else { return }
        await open(file)
    }

    public func close() {
        if let closing = currentFile {
            fileViewports.removeValue(forKey: Self.fileKey(for: closing))
        }
        cancelActiveLoadTasks()
        requestVersion &+= 1
        resetContent()
        currentFile = nil
    }

    public func reload() async {
        guard let file = currentFile else { return }
        await beginTrackedOpen(file, assignCurrent: false)
    }

    private func beginTrackedOpen(_ file: PreviewFile, assignCurrent: Bool) async {
        cancelActiveLoadTasks()
        requestVersion &+= 1
        let version = requestVersion
        let key = Self.fileKey(for: file)
        resetContent()
        if file.source == .cloudSpace { client.invalidateCloudPreviewURL(fileId: file.id) }
        if assignCurrent { currentFile = file }
        await runTrackedLoad(forKey: key, version: version)
    }

    private func cancelActiveLoadTasks() {
        let tasks = activeLoadTasks.values.map(\.task)
        activeLoadTasks.removeAll()
        for task in tasks {
            task.cancel()
        }
    }

    private func runTrackedTask(
        forKey key: String,
        version: Int,
        operation: @escaping @MainActor (FilePreviewStore) async -> Void
    ) async {
        let task = Task { @MainActor [weak self] in
            guard let self else { return }
            defer {
                if self.activeLoadTasks[key]?.version == version {
                    self.activeLoadTasks.removeValue(forKey: key)
                }
            }
            guard !Task.isCancelled, self.requestVersion == version else { return }
            await operation(self)
        }
        activeLoadTasks[key] = (version, task)
        await withTaskCancellationHandler {
            await task.value
        } onCancel: {
            task.cancel()
        }
    }

    private func runTrackedLoad(forKey key: String, version: Int) async {
        await runTrackedTask(forKey: key, version: version) { store in
            await store.loadCurrent(expectedVersion: version)
        }
    }

    public func loadMore() async {
        guard let file = currentFile, !isLoading, loadedBytes < FilePreviewRules.maxTextBytes else { return }
        let version = requestVersion
        let moreKey = "\(Self.fileKey(for: file)):more"
        guard activeLoadTasks[moreKey] == nil else { return }
        await runTrackedTask(forKey: moreKey, version: version) { store in
            await store.loadTextChunk(expectedVersion: version, isPagination: true)
        }
    }

    public func viewportSnapshot(for file: PreviewFile) -> FilePreviewViewportSnapshot {
        fileViewports[Self.fileKey(for: file)] ?? FilePreviewViewportSnapshot()
    }

    public func updateViewportSnapshot(
        for file: PreviewFile,
        _ mutate: (inout FilePreviewViewportSnapshot) -> Void
    ) {
        let key = Self.fileKey(for: file)
        guard currentFile.map(Self.fileKey) == key else { return }
        var snapshot = fileViewports[key] ?? FilePreviewViewportSnapshot()
        mutate(&snapshot)
        fileViewports[key] = snapshot
    }

    public func toolSourceViewport(for key: String) -> ToolSourceViewportSnapshot? {
        toolSourceViewports[key]
    }

    public func setToolSourceViewport(_ snapshot: ToolSourceViewportSnapshot, for key: String) {
        toolSourceViewports[key] = snapshot
    }

    public func clearToolSourceViewport(for key: String) {
        toolSourceViewports.removeValue(forKey: key)
    }

    public func buildContentURL(for file: PreviewFile, download: Bool = false) throws -> URL {
        try client.buildContentURL(for: file, download: download)
    }

    public func resolveDownloadTarget(for target: PreviewFile? = nil) async throws -> PreviewDownloadTarget {
        guard let file = target ?? currentFile else {
            throw MochyAPIError.invalidRequest("没有可下载的文件")
        }
        return try await client.resolveDownloadTarget(for: file)
    }

    public func exportTemporaryFile(for target: PreviewFile? = nil) async throws -> URL {
        guard let file = target ?? currentFile else {
            throw MochyAPIError.invalidRequest("没有可导出的文件")
        }
        let capturedScope = scopeGeneration
        let previous = exportedTempURL
        let url = try await client.exportToTemporaryFile(for: file)
        guard scopeGeneration == capturedScope else {
            client.cleanupTemporaryExport(at: url)
            throw CancellationError()
        }
        if let previous, previous != url {
            client.cleanupTemporaryExport(at: previous)
        }
        exportedTempURL = url
        return url
    }

    public func cleanupExportedTemporaryFile(at url: URL? = nil) {
        if let url {
            client.cleanupTemporaryExport(at: url)
            if exportedTempURL == url {
                exportedTempURL = nil
            }
        } else if let existing = exportedTempURL {
            exportedTempURL = nil
            client.cleanupTemporaryExport(at: existing)
        }
    }

    public func resetForScopeChange() {
        scopeGeneration &+= 1
        fileViewports.removeAll()
        toolSourceViewports.removeAll()
        close()
        client.cleanupStaleTemporaryExports(olderThan: 0)
        client.invalidateCloudPreviewURL()
    }

    // MARK: - Loading

    private func loadCurrent(expectedVersion: Int) async {
        guard !Task.isCancelled,
              expectedVersion == requestVersion,
              let file = currentFile else { return }
        guard file.previewKind != .unsupported && file.previewable else {
            loadedFileKey = Self.fileKey(for: file)
            return
        }

        switch file.previewKind {
        case .text, .markdown:
            if file.size == 0 {
                text = ""
                encoding = "utf-8"
                loadedFileKey = Self.fileKey(for: file)
                return
            }
            await loadTextChunk(expectedVersion: expectedVersion, isPagination: false)
        case .image, .pdf, .audio, .video:
            await loadBinary(expectedVersion: expectedVersion)
        case .unsupported:
            loadedFileKey = Self.fileKey(for: file)
        }
    }

    private func loadTextChunk(expectedVersion: Int, isPagination: Bool) async {
        guard !Task.isCancelled,
              expectedVersion == requestVersion,
              let file = currentFile,
              loadedBytes < FilePreviewRules.maxTextBytes else { return }
        if isPagination && isLoading { return }
        let start = loadedBytes
        let end = min(start + FilePreviewRules.textChunkBytes - 1, FilePreviewRules.maxTextBytes - 1)

        isLoading = true
        errorCode = nil
        errorMessage = nil
        defer {
            if expectedVersion == requestVersion {
                isLoading = false
            }
        }

        do {
            let chunk = try await client.fetchRange(for: file, start: start, end: end)
            guard !Task.isCancelled, expectedVersion == requestVersion, currentFile == file else { return }
            var merged = rawBytes
            merged.append(chunk.bytes)
            let nextLoaded = Int64(merged.count)
            let allowTrailingPartial = nextLoaded < chunk.total && nextLoaded < FilePreviewRules.maxTextBytes
            guard let decoded = FilePreviewRules.decodePreviewText(
                merged,
                allowTrailingPartial: allowTrailingPartial
            ) else {
                errorCode = "unsupported_text_encoding"
                errorMessage = "不支持此文本文件的字符编码。"
                return
            }
            rawBytes = merged
            text = decoded.text
            encoding = decoded.encoding
            loadedBytes = nextLoaded
            totalBytes = chunk.total
            loadedFileKey = Self.fileKey(for: file)
        } catch {
            if error is CancellationError || Task.isCancelled || (error as? URLError)?.code == .cancelled { return }
            guard expectedVersion == requestVersion else { return }
            applyError(error)
        }
    }

    private func loadBinary(expectedVersion: Int) async {
        guard !Task.isCancelled,
              expectedVersion == requestVersion,
              let file = currentFile else { return }
        if file.source == .container && file.size > FilePreviewRules.maxBinaryPreviewBytes {
            errorCode = "preview_too_large"
            errorMessage = "文件体积超过在线预览上限（50 MB）。"
            loadedFileKey = Self.fileKey(for: file)
            return
        }

        isLoading = true
        errorCode = nil
        errorMessage = nil
        defer {
            if expectedVersion == requestVersion {
                isLoading = false
            }
        }

        do {
            if file.previewKind == .audio || file.previewKind == .video {
                let target = try await client.resolveDownloadTarget(for: file)
                guard !Task.isCancelled, expectedVersion == requestVersion, currentFile == file else { return }
                contentURL = target.url
                totalBytes = file.size
                loadedFileKey = Self.fileKey(for: file)
                return
            }

            let (data, mime) = try await client.fetchBlob(for: file, download: false)
            guard !Task.isCancelled, expectedVersion == requestVersion, currentFile == file else { return }
            binaryData = data
            binaryContentType = mime
            loadedBytes = Int64(data.count)
            totalBytes = max(file.size, Int64(data.count))
            do {
                contentURL = try client.buildContentURL(for: file, download: false)
            } catch {
                Self.logger.debug("Unable to build direct preview URL for \(file.id): \(error.localizedDescription)")
                contentURL = nil
            }
            loadedFileKey = Self.fileKey(for: file)
        } catch {
            if error is CancellationError || Task.isCancelled || (error as? URLError)?.code == .cancelled { return }
            guard expectedVersion == requestVersion else { return }
            applyError(error)
        }
    }

    private func resetContent() {
        loadedFileKey = nil; isLoading = false; errorCode = nil; errorMessage = nil
        rawBytes = Data(); text = ""; encoding = ""; loadedBytes = 0; totalBytes = 0
        binaryData = nil; binaryContentType = nil; contentURL = nil
        cleanupExportedTemporaryFile()
    }

    private func applyError(_ error: Error) {
        if let apiError = error as? MochyAPIError {
            errorCode = apiError.errorCode ?? "preview_failed"
            errorMessage = apiError.localizedDescription
        } else {
            errorCode = "preview_failed"
            errorMessage = error.localizedDescription
        }
    }
}
