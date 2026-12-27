import Foundation
import MochyCore
import UniformTypeIdentifiers

enum CloudSpaceFormatters {
    private static let isoWithFractionalStyle = Date.ISO8601FormatStyle(includingFractionalSeconds: true)
    private static let isoBasicStyle = Date.ISO8601FormatStyle(includingFractionalSeconds: false)
    private static let shortDateStyle = Date.FormatStyle()
        .locale(Locale(identifier: "zh_CN"))
        .month(.defaultDigits)
        .day(.defaultDigits)

    static func formatSize(_ bytes: Int64) -> String {
        if bytes < 1024 { return "\(bytes) B" }
        let kb = Double(bytes) / 1024.0
        if bytes < 1024 * 1024 { return String(format: "%.1f KB", kb) }
        let mb = Double(bytes) / (1024.0 * 1024.0)
        if bytes < 1024 * 1024 * 1024 { return String(format: "%.1f MB", mb) }
        let gb = Double(bytes) / (1024.0 * 1024.0 * 1024.0)
        return String(format: "%.1f GB", gb)
    }

    static func formatModifiedDate(_ raw: String) -> String {
        guard !raw.isEmpty else { return "" }
        let parsed: Date?
        do {
            parsed = try isoWithFractionalStyle.parse(raw)
        } catch {
            do {
                parsed = try isoBasicStyle.parse(raw)
            } catch {
                parsed = nil
            }
        }
        guard let date = parsed else { return "" }
        return date.formatted(shortDateStyle)
    }

    static func isUUID(_ value: String) -> Bool {
        UUID(uuidString: value) != nil && value.count == 36
    }

    static func entryKey(_ entry: CloudFile) -> String {
        if !entry.isDir, let fileId = entry.fileId, !fileId.isEmpty {
            return fileId
        }
        return entry.id
    }

    static func makePreviewFile(for entry: CloudFile) -> PreviewFile {
        let kind = FilePreviewRules.normalizePreviewKind(
            entry.previewKind,
            name: entry.name,
            contentType: entry.contentType
        )
        return PreviewFile(
            source: .cloudSpace,
            id: entryKey(entry),
            name: entry.name,
            path: entry.path,
            size: entry.size,
            contentType: entry.contentType,
            previewKind: kind,
            previewable: entry.previewable ?? (kind != .unsupported)
        )
    }

    static func folderIcon(for name: String) -> MochyIconName {
        switch name {
        case "Documents": .fileText
        case "Pictures": .image
        case "Projects": .code2
        case "Downloads": .download
        case "Uploads": .upload
        case "memories": .bookOpenText
        case "skills": .zap
        default: .folder
        }
    }

    static func resolveSessionTitle(
        for entry: CloudFile,
        conversations: [ConversationSummary]
    ) -> String? {
        guard entry.isDir, let treeId = entry.sessionTree, !treeId.isEmpty else {
            return nil
        }
        if let match = conversations.first(where: { $0.treeId == treeId && !$0.title.isEmpty }) {
            return match.title
        }
        if let title = entry.sessionTitle, !title.isEmpty {
            return title
        }
        return nil
    }

    static func mimeType(for url: URL) -> String {
        if let type = UTType(filenameExtension: url.pathExtension),
           let mime = type.preferredMIMEType {
            return mime
        }
        return "application/octet-stream"
    }

    static func parentDirectory(of raw: String) -> String {
        let clean = CloudSpacePathRules.normalize(raw)
        guard let slash = clean.lastIndex(of: "/") else { return "" }
        return String(clean[..<slash])
    }
}

struct ShareExportItem: Identifiable {
    let id = UUID()
    let url: URL
}
