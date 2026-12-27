import Foundation
import MochyCore
import Observation
import os
import PhotosUI
import SwiftUI
import UIKit
import UniformTypeIdentifiers

/// Encapsulates Cloud Space detail-view URI copy feedback, share/download export,
/// and Photos/Files upload pipelines.
@Observable
@MainActor
final class FileSpaceDetailController {
    private static let logger = Logger(subsystem: "ai.mochy.ios", category: "FileSpaceDetailController")

    var downloadingEntryId: String?
    var shareItem: ShareExportItem?

    var pathCopied = false
    var uploadProgress: (done: Int, total: Int)?
    private var uploadBatchID: UInt64 = 0
    private var copyPathTask: Task<Void, Never>?

    func copyURI(_ uri: String, tactile: TactileEngine) {
        UIPasteboard.general.string = uri
        tactile.branchSwitchTick()
        pathCopied = true
        copyPathTask?.cancel()
        copyPathTask = Task { @MainActor [weak self] in
            do { try await Task.sleep(for: .milliseconds(1800)) } catch { return }
            self?.pathCopied = false
        }
    }

    func cancelTimers() {
        copyPathTask?.cancel()
    }

    // MARK: - Download / Share

    func downloadAndShare(
        _ entry: CloudFile,
        store: CloudSpaceStore,
        previewStore: FilePreviewStore,
        tactile: TactileEngine
    ) {
        guard downloadingEntryId == nil else { return }
        downloadingEntryId = entry.id
        store.actionError = nil
        tactile.modeToggle()
        Task { @MainActor [weak self] in
            guard let self else { return }
            defer { self.downloadingEntryId = nil }
            do {
                let preview = CloudSpaceFormatters.makePreviewFile(for: entry)
                let url = try await previewStore.exportTemporaryFile(for: preview)
                self.shareItem = ShareExportItem(url: url)
            } catch {
                store.actionError = error.localizedDescription
                tactile.runEnded(succeeded: false)
            }
        }
    }

    // MARK: - Native Files & Photos Uploads

    private static func readSecurityScopedFile(url: URL) async -> Result<Data, any Error> {
        await Task.detached(priority: .userInitiated) {
            let accessed = url.startAccessingSecurityScopedResource()
            defer {
                if accessed { url.stopAccessingSecurityScopedResource() }
            }
            do {
                return .success(try Data(contentsOf: url))
            } catch {
                return .failure(error)
            }
        }.value
    }

    func handleFileImportResult(
        _ result: Result<[URL], any Error>,
        path: String,
        store: CloudSpaceStore,
        tactile: TactileEngine
    ) {
        switch result {
        case .failure(let error):
            store.actionError = error.localizedDescription
        case .success(let urls):
            guard !urls.isEmpty else { return }
            guard let target = store.captureUploadTarget(path: path) else {
                store.actionError = MochyAPIError.notAuthenticated.localizedDescription
                return
            }
            Task { @MainActor [weak self] in
                guard let self else { return }
                await self.uploadImportedFiles(urls, target: target, store: store, tactile: tactile)
            }
        }
    }

    private func uploadImportedFiles(
        _ urls: [URL],
        target: CloudSpaceUploadTarget,
        store: CloudSpaceStore,
        tactile: TactileEngine
    ) async {
        uploadBatchID &+= 1
        let batchID = uploadBatchID
        let total = urls.count
        var uploadedCount = 0
        uploadProgress = (done: 0, total: total)
        defer {
            if uploadBatchID == batchID {
                uploadProgress = nil
            }
        }

        for url in urls {
            guard !Task.isCancelled, store.isCurrentUploadTarget(target) else { return }
            let filename = url.lastPathComponent
            let mimeType = CloudSpaceFormatters.mimeType(for: url)
            let readResult = await Self.readSecurityScopedFile(url: url)
            guard !Task.isCancelled, store.isCurrentUploadTarget(target) else { return }
            let data: Data
            switch readResult {
            case .success(let loaded):
                data = loaded
            case .failure(let error):
                Self.logger.warning(
                    "Failed to read imported file \(filename, privacy: .private): \(error.localizedDescription)"
                )
                continue
            }
            do {
                try await store.uploadFiles([(data: data, filename: filename, mimeType: mimeType)], to: target)
                uploadedCount += 1
                if uploadBatchID == batchID {
                    uploadProgress = (done: uploadedCount, total: total)
                }
            } catch {
                if !(error is CancellationError), store.isCurrentUploadTarget(target) {
                    tactile.runEnded(succeeded: false)
                }
                return
            }
        }

        guard !Task.isCancelled, store.isCurrentUploadTarget(target) else { return }
        if uploadedCount == 0 {
            store.actionError = "无法读取所选文件"
            tactile.runEnded(succeeded: false)
        } else {
            tactile.runEnded(succeeded: true)
        }
    }

    func uploadPickedPhotos(
        _ pickerItems: [PhotosPickerItem],
        target: CloudSpaceUploadTarget,
        store: CloudSpaceStore,
        tactile: TactileEngine
    ) async {
        uploadBatchID &+= 1
        let batchID = uploadBatchID
        let total = pickerItems.count
        var uploadedCount = 0
        let stamp = Int(Date().timeIntervalSince1970)
        uploadProgress = (done: 0, total: total)
        defer {
            if uploadBatchID == batchID {
                uploadProgress = nil
            }
        }

        for (idx, item) in pickerItems.enumerated() {
            guard !Task.isCancelled, store.isCurrentUploadTarget(target) else { return }
            let data: Data
            do {
                guard let loaded = try await item.loadTransferable(type: Data.self) else { continue }
                data = loaded
            } catch {
                Self.logger.warning("Failed to load picked photo #\(idx): \(error.localizedDescription)")
                continue
            }
            guard !Task.isCancelled, store.isCurrentUploadTarget(target) else { return }
            let utType = item.supportedContentTypes.first
            let ext = utType?.preferredFilenameExtension ?? "jpg"
            let mime = utType?.preferredMIMEType ?? "application/octet-stream"
            let prefix = utType?.conforms(to: .movie) == true ? "video" : "photo"
            let filename = "\(prefix)_\(stamp)_\(idx + 1).\(ext)"
            do {
                try await store.uploadFiles([(data: data, filename: filename, mimeType: mime)], to: target)
                uploadedCount += 1
                if uploadBatchID == batchID {
                    uploadProgress = (done: uploadedCount, total: total)
                }
            } catch {
                if !(error is CancellationError), store.isCurrentUploadTarget(target) {
                    tactile.runEnded(succeeded: false)
                }
                return
            }
        }

        guard !Task.isCancelled, store.isCurrentUploadTarget(target) else { return }
        if uploadedCount == 0 {
            store.actionError = "无法读取所选照片或视频"
            tactile.runEnded(succeeded: false)
        } else {
            tactile.runEnded(succeeded: true)
        }
    }
}
