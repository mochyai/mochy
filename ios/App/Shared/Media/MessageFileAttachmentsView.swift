import MochyCore
import os
import SwiftUI

/// Non-image file attachment chips displayed beneath or beside chat messages (`MessageFileAttachments.vue`).
///
/// Serializes download export and share-sheet presentation across the attachment group so
/// concurrent taps cannot delete an active activity controller's temporary file, and cancels
/// in-flight downloads with unpresented export cleanup on view disappearance.
struct MessageFileAttachmentsView: View {
    private static let logger = Logger(subsystem: "ai.mochy.ios", category: "MessageFileAttachments")

    let files: [ChatMediaItem]
    let alignment: HorizontalAlignment
    let branchId: String?

    @Environment(AppSessionStore.self) private var sessionStore
    @Environment(ChatSessionStore.self) private var chatSessionStore
    @Environment(\.mochyTokens) private var tokens

    @State private var activeShareExport: ShareExportItem?
    @State private var loadingFileId: String?
    @State private var exportTask: Task<Void, Never>?

    private var isShareBusy: Bool {
        loadingFileId != nil || activeShareExport != nil
    }

    var body: some View {
        VStack(alignment: alignment, spacing: 6) {
            ForEach(files) { file in
                fileChip(file)
            }
        }
        .sheet(item: $activeShareExport) { item in
            MochyActivityShareSheet(items: [item.url]) { _ in
                finishShareExport(item)
            }
        }
        .onDisappear {
            exportTask?.cancel()
            exportTask = nil
            loadingFileId = nil
        }
    }

    private func fileChip(_ file: ChatMediaItem) -> some View {
        let lower = file.mimeType.lowercased()
        let isTextual = lower.hasPrefix("text/")
            || lower == "application/pdf"
            || lower == "application/json"

        return Button {
            startExportAndShare(file)
        } label: {
            HStack(spacing: 8) {
                if loadingFileId == file.id {
                    ProgressView().controlSize(.mini).tint(tokens.ink2)
                } else {
                    MochyHugeicon(file.deleted ? .fileQuestion : (isTextual ? .fileText : .file), size: 16)
                        .foregroundStyle(file.deleted ? tokens.ink3 : tokens.ink2)
                }

                VStack(alignment: .leading, spacing: 1) {
                    Text(file.deleted ? "[附件已删除]" : (file.filename ?? "文件"))
                        .font(MochyFont.captionMedium)
                        .foregroundStyle(file.deleted ? tokens.ink3 : tokens.ink)
                        .lineLimit(1)
                        .truncationMode(.middle)

                    if let size = file.size, size > 0, !file.deleted {
                        Text(MediaByteFormatter.format(size))
                            .font(MochyFont.metaMono)
                            .foregroundStyle(tokens.ink3)
                    }
                }
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 8)
            .frame(minWidth: 120, maxWidth: 240, alignment: .leading)
            .background(tokens.fill1, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 10, style: .continuous)
                    .strokeBorder(tokens.edge, lineWidth: 1)
            )
        }
        .buttonStyle(.plain)
        .disabled(file.deleted || isShareBusy)
    }

    private func startExportAndShare(_ file: ChatMediaItem) {
        guard !file.deleted, !isShareBusy else { return }
        loadingFileId = file.id
        exportTask = Task { @MainActor in
            defer {
                if loadingFileId == file.id {
                    loadingFileId = nil
                }
                exportTask = nil
            }
            await exportAndShare(file)
        }
    }

    private func exportAndShare(_ file: ChatMediaItem) async {
        var payload: Data? = file.localData
        if payload == nil, let ref = file.ref ?? file.sourceRef {
            do {
                payload = try await chatSessionStore.fetchAttachmentContent(ref: ref, branchId: branchId).data
            } catch {
                if Task.isCancelled { return }
                Self.logger.debug("Attachment proxy fetch failed: \(error.localizedDescription, privacy: .public)")
            }
        }
        if payload == nil, !Task.isCancelled, let urlStr = file.url, let url = URL(string: urlStr) {
            do {
                let (data, response) = try await sessionStore.fetchMediaData(
                    from: url,
                    requiresAuth: false
                )
                if let http = response as? HTTPURLResponse, (200...299).contains(http.statusCode) {
                    payload = data
                }
            } catch {
                if Task.isCancelled { return }
                Self.logger.debug("Attachment URL fetch failed: \(error.localizedDescription, privacy: .public)")
            }
        }
        guard !Task.isCancelled, let payload else { return }

        let safeName = (file.filename ?? "attachment")
            .replacingOccurrences(of: "/", with: "_")
            .replacingOccurrences(of: ":", with: "_")
        let exportDir = FileManager.default.temporaryDirectory
            .appendingPathComponent("mochy-share-exports", isDirectory: true)
            .appendingPathComponent(UUID().uuidString, isDirectory: true)
        let tmpURL = exportDir.appendingPathComponent(safeName.isEmpty ? "attachment" : safeName)
        do {
            try FileManager.default.createDirectory(at: exportDir, withIntermediateDirectories: true)
            if Task.isCancelled {
                Self.removeExportDirectory(for: tmpURL)
                return
            }
            try payload.write(to: tmpURL, options: .atomic)
            if Task.isCancelled {
                Self.removeExportDirectory(for: tmpURL)
                return
            }
            activeShareExport = ShareExportItem(url: tmpURL)
        } catch {
            Self.removeExportDirectory(for: tmpURL)
            Self.logger.error("Attachment temporary file export failed: \(error.localizedDescription, privacy: .public)")
        }
    }

    private func finishShareExport(_ item: ShareExportItem) {
        if activeShareExport?.id == item.id {
            activeShareExport = nil
        }
        Self.removeExportDirectory(for: item.url)
    }

    private static func removeExportDirectory(for fileURL: URL) {
        let dir = fileURL.deletingLastPathComponent()
        guard FileManager.default.fileExists(atPath: dir.path) else { return }
        do {
            try FileManager.default.removeItem(at: dir)
        } catch {
            logger.debug("Attachment temporary export cleanup failed: \(error.localizedDescription, privacy: .public)")
        }
    }
}
