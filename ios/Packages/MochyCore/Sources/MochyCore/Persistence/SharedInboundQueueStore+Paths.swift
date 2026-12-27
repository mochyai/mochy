import Foundation
import os

extension SharedInboundQueueStore {
    static let maxSanitizedFilenameLength = 120

    // MARK: - Staged Attachments

    public func stageAttachment(
        batchID: String,
        data: Data,
        filename: String,
        mimeType: String,
        kind: SharedStagedAttachment.Kind
    ) throws -> SharedStagedAttachment {
        let safeBatchID = try validateIdentifier(batchID)
        let sanitizedFilename = Self.sanitizeFilename(filename)
        let attachmentID = UUID().uuidString
        let storedFilename = "\(attachmentID)-\(sanitizedFilename)"
        let relativePath = "\(Self.filesDirectoryName)/\(safeBatchID)/\(storedFilename)"

        let batchDirURL = filesDirectoryURL.appendingPathComponent(safeBatchID, isDirectory: true)
        let fileURL = batchDirURL.appendingPathComponent(storedFilename, isDirectory: false)
        guard isContained(fileURL, inside: baseDirectoryURL) else {
            throw SharedInboundError.invalidAttachmentPath(relativePath)
        }

        try lock.withLock { _ in
            try FileManager.default.createDirectory(at: batchDirURL, withIntermediateDirectories: true)
            try data.write(to: fileURL, options: [.atomic])
        }

        return SharedStagedAttachment(
            id: attachmentID,
            kind: kind,
            relativePath: relativePath,
            filename: sanitizedFilename,
            mimeType: mimeType,
            byteSize: data.count
        )
    }

    public func loadAttachmentData(_ attachment: SharedStagedAttachment) throws -> Data {
        let relativePath = attachment.relativePath
        guard isSafeRelativePath(relativePath) else {
            throw SharedInboundError.invalidAttachmentPath(relativePath)
        }
        let candidateURL = baseDirectoryURL.appendingPathComponent(relativePath, isDirectory: false)
        guard isContained(candidateURL, inside: baseDirectoryURL) else {
            throw SharedInboundError.invalidAttachmentPath(relativePath)
        }
        return try lock.withLock { _ in
            try Data(contentsOf: candidateURL)
        }
    }

    public func cleanupBatch(batchID: String) {
        guard isValidIdentifier(batchID) else {
            Self.logger.warning("Skipping cleanup for invalid inbound batch ID: \(batchID)")
            return
        }
        lock.withLock { _ in
            let batchDirURL = filesDirectoryURL.appendingPathComponent(batchID, isDirectory: true)
            guard isContained(batchDirURL, inside: filesDirectoryURL) else {
                Self.logger.warning("Refusing to clean up path outside files directory for batch ID: \(batchID)")
                return
            }
            guard FileManager.default.fileExists(atPath: batchDirURL.path) else { return }
            do {
                try FileManager.default.removeItem(at: batchDirURL)
            } catch {
                Self.logger.error("Failed to clean up batch files for \(batchID): \(error.localizedDescription)")
            }
        }
    }

    public func cleanupFiles(for item: SharedInboundItem) {
        var batchIDs: Set<String> = [item.id]
        for attachment in item.attachments {
            if let batchID = batchID(fromRelativePath: attachment.relativePath) {
                batchIDs.insert(batchID)
            }
        }
        for batchID in batchIDs.sorted() {
            cleanupBatch(batchID: batchID)
        }
    }

    /// Removes only the staged files corresponding to `attachments` (leaving any sibling
    /// overflow attachments intact in the same batch directory).
    public func cleanupAttachments(_ attachments: [SharedStagedAttachment]) {
        guard !attachments.isEmpty else { return }
        lock.withLock { _ in
            var touchedBatchIDs = Set<String>()
            for attachment in attachments {
                let relativePath = attachment.relativePath
                guard isSafeRelativePath(relativePath) else { continue }
                let fileURL = baseDirectoryURL.appendingPathComponent(relativePath, isDirectory: false)
                guard isContained(fileURL, inside: filesDirectoryURL) else { continue }
                if let batchID = batchID(fromRelativePath: relativePath) {
                    touchedBatchIDs.insert(batchID)
                }
                guard FileManager.default.fileExists(atPath: fileURL.path) else { continue }
                do {
                    try FileManager.default.removeItem(at: fileURL)
                } catch {
                    Self.logger.error(
                        "Failed to remove staged attachment \(attachment.filename): \(error.localizedDescription)"
                    )
                }
            }
            for batchID in touchedBatchIDs.sorted() {
                let batchDirURL = filesDirectoryURL.appendingPathComponent(batchID, isDirectory: true)
                guard isContained(batchDirURL, inside: filesDirectoryURL),
                      FileManager.default.fileExists(atPath: batchDirURL.path) else { continue }
                do {
                    let remaining = try FileManager.default.contentsOfDirectory(
                        at: batchDirURL,
                        includingPropertiesForKeys: nil,
                        options: [.skipsHiddenFiles]
                    )
                    if remaining.isEmpty {
                        try FileManager.default.removeItem(at: batchDirURL)
                    }
                } catch {
                    Self.logger.error(
                        "Failed to inspect or prune batch directory \(batchID): \(error.localizedDescription)"
                    )
                }
            }
        }
    }

    func validateIdentifier(_ raw: String) throws -> String {
        guard isValidIdentifier(raw) else {
            throw SharedInboundError.invalidIdentifier(raw)
        }
        return raw
    }

    func isValidIdentifier(_ raw: String) -> Bool {
        guard !raw.isEmpty, raw != ".", raw != "..", !raw.contains("..") else {
            return false
        }
        for scalar in raw.unicodeScalars {
            if scalar.value < 0x20 || scalar.value == 0x7F {
                return false
            }
            if scalar == "/" || scalar == "\\" || scalar == ":" {
                return false
            }
        }
        return true
    }

    func isSafeRelativePath(_ relativePath: String) -> Bool {
        guard !relativePath.isEmpty,
              !relativePath.hasPrefix("/"),
              !relativePath.hasPrefix("\\"),
              !relativePath.contains("\0")
        else {
            return false
        }
        let segments = relativePath
            .replacingOccurrences(of: "\\", with: "/")
            .split(separator: "/", omittingEmptySubsequences: false)
        return !segments.contains("..") && !segments.contains(".")
    }

    func isContained(_ candidate: URL, inside root: URL) -> Bool {
        let rootPath = root.resolvingSymlinksInPath().standardizedFileURL.path
        let candidatePath = candidate.resolvingSymlinksInPath().standardizedFileURL.path
        let normalizedRoot = rootPath.hasSuffix("/") ? rootPath : rootPath + "/"
        return candidatePath.hasPrefix(normalizedRoot)
    }

    func batchID(fromRelativePath relativePath: String) -> String? {
        guard isSafeRelativePath(relativePath) else { return nil }
        let candidateURL = baseDirectoryURL.appendingPathComponent(relativePath, isDirectory: false)
        guard isContained(candidateURL, inside: filesDirectoryURL) else { return nil }
        let filesRoot = filesDirectoryURL.resolvingSymlinksInPath().standardizedFileURL.path
        let candidatePath = candidateURL.resolvingSymlinksInPath().standardizedFileURL.path
        let prefix = filesRoot.hasSuffix("/") ? filesRoot : filesRoot + "/"
        guard candidatePath.hasPrefix(prefix) else { return nil }
        let remainder = candidatePath.dropFirst(prefix.count)
        guard let firstSegment = remainder.split(separator: "/", maxSplits: 1).first,
              !firstSegment.isEmpty
        else {
            return nil
        }
        let candidateBatch = String(firstSegment)
        return isValidIdentifier(candidateBatch) ? candidateBatch : nil
    }

    static func sanitizeFilename(_ raw: String) -> String {
        let normalized = raw.replacingOccurrences(of: "\\", with: "/")
        let lastComponent = normalized
            .split(separator: "/", omittingEmptySubsequences: true)
            .last
            .map(String.init) ?? ""

        let strippedScalars = lastComponent.unicodeScalars.filter { scalar in
            scalar.value >= 0x20 && scalar.value != 0x7F && scalar != "/" && scalar != "\\" && scalar != ":"
        }
        var cleaned = String(String.UnicodeScalarView(strippedScalars))
            .trimmingCharacters(in: .whitespacesAndNewlines)

        while cleaned.contains("..") {
            cleaned = cleaned.replacingOccurrences(of: "..", with: "_")
        }
        while cleaned.hasPrefix(".") {
            cleaned.removeFirst()
        }
        cleaned = cleaned.trimmingCharacters(in: .whitespacesAndNewlines)

        guard !cleaned.isEmpty, cleaned != "." else {
            return "attachment"
        }

        if cleaned.count <= maxSanitizedFilenameLength {
            return cleaned
        }

        let ns = cleaned as NSString
        let ext = ns.pathExtension
        if !ext.isEmpty, ext.count < maxSanitizedFilenameLength - 1 {
            let maxStem = maxSanitizedFilenameLength - ext.count - 1
            let stem = String(ns.deletingPathExtension.prefix(maxStem))
            return "\(stem).\(ext)"
        }
        return String(cleaned.prefix(maxSanitizedFilenameLength))
    }
}
