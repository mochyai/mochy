import Foundation
import os

@MainActor
public final class FilePreviewClient {
    private static let logger = Logger(subsystem: "ai.mochy.ios", category: "FilePreviewClient")
    public static let temporaryExportsRootDirectory: URL = FileManager.default.temporaryDirectory
        .appendingPathComponent("mochy-preview-exports", isDirectory: true)
    private struct CachedCloudURL {
        let url: URL
        let expiresAt: Date
        let mode: String
        let size: Int64?
        let contentType: String?
    }

    private static let refreshMarginSeconds: TimeInterval = 30
    private static let proxyMetaTTLSeconds: TimeInterval = 60

    private let session: APISession
    private let cloudSpaceClient: CloudSpaceClient
    private var cloudURLCache: [String: CachedCloudURL] = [:]

    public init(session: APISession) {
        self.session = session
        self.cloudSpaceClient = CloudSpaceClient(session: session)
    }

    public func invalidateCloudPreviewURL(fileId: String? = nil) {
        if let fileId {
            cloudURLCache.removeValue(forKey: fileId)
        } else {
            cloudURLCache.removeAll()
        }
    }

    public func buildContentURL(for file: PreviewFile, download: Bool = false) throws -> URL {
        guard let origin = session.activeOrigin else {
            throw MochyAPIError.notAuthenticated
        }
        let path = try contentPath(for: file)
        guard let baseURL = URL(string: path, relativeTo: origin)?.absoluteURL,
              var comps = URLComponents(url: baseURL, resolvingAgainstBaseURL: true) else {
            throw MochyAPIError.invalidRequest("无法构造预览内容地址")
        }
        let items = contentQueryItems(for: file, download: download)
        if !items.isEmpty {
            comps.queryItems = items
        }
        guard let finalURL = comps.url else {
            throw MochyAPIError.invalidRequest("无法构造预览内容地址")
        }
        return finalURL
    }

    public func fetchRange(for file: PreviewFile, start: Int64, end: Int64) async throws -> PreviewChunk {
        if file.source == .cloudSpace,
           let cloudInfo = try await resolveCloudPreviewURL(fileId: file.id),
           cloudInfo.mode == "direct" {
            do {
                var directReq = URLRequest(url: cloudInfo.url)
                directReq.httpMethod = "GET"
                directReq.setValue("bytes=\(start)-\(end)", forHTTPHeaderField: "Range")
                let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: directReq)
                try HTTPHelper.validate(data: data, response: resp)
                return makePreviewChunk(
                    data: data,
                    response: resp,
                    file: file,
                    start: start,
                    end: end,
                    knownTotal: cloudInfo.size ?? file.size
                )
            } catch {
                if error is CancellationError { throw error }
                invalidateCloudPreviewURL(fileId: file.id)
            }
        }
        return try await fetchAuthenticatedRange(for: file, start: start, end: end)
    }

    public func fetchBlob(
        for file: PreviewFile,
        download: Bool = false
    ) async throws -> (data: Data, contentType: String) {
        if file.source == .cloudSpace && !download,
           let cloudInfo = try await resolveCloudPreviewURL(fileId: file.id),
           cloudInfo.mode == "direct" {
            do {
                var directReq = URLRequest(url: cloudInfo.url)
                directReq.httpMethod = "GET"
                let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: directReq)
                try HTTPHelper.validate(data: data, response: resp)
                let contentType = resolveDirectContentType(
                    response: resp,
                    cloudInfo: cloudInfo,
                    file: file
                )
                return (data, contentType)
            } catch {
                if error is CancellationError { throw error }
                invalidateCloudPreviewURL(fileId: file.id)
            }
        }

        let path = try contentPath(for: file)
        let items = contentQueryItems(for: file, download: download)
        let req = try session.authorizedRequest(path: path, method: "GET", queryItems: items)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        let contentType = resp.value(forHTTPHeaderField: "Content-Type") ?? file.contentType
        return (data, contentType)
    }

    /// Resolves a download URL target (direct signed URL when available for cloud-space, else authenticated content URL).
    public func resolveDownloadTarget(for file: PreviewFile) async throws -> PreviewDownloadTarget {
        if file.source == .cloudSpace,
           let cloudInfo = try await resolveCloudPreviewURL(fileId: file.id),
           cloudInfo.mode == "direct" {
            return PreviewDownloadTarget(
                url: cloudInfo.url,
                isDirect: true,
                expiresAt: cloudInfo.expiresAt,
                headers: [:]
            )
        }
        let url = try buildContentURL(for: file, download: true)
        guard let token = session.currentBearerToken(), !token.isEmpty else {
            throw MochyAPIError.notAuthenticated
        }
        return PreviewDownloadTarget(
            url: url,
            isDirect: false,
            expiresAt: nil,
            headers: ["Authorization": "Bearer \(token)"]
        )
    }

    /// Downloads the file bytes into a temporary file URL suitable for iOS QuickLook / Share Sheet export.
    public func exportToTemporaryFile(for file: PreviewFile) async throws -> URL {
        cleanupStaleTemporaryExports()
        let (data, _) = try await fetchBlob(for: file, download: true)
        let dir = Self.temporaryExportsRootDirectory
            .appendingPathComponent(UUID().uuidString, isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let rawName = file.name.trimmingCharacters(in: .whitespacesAndNewlines)
        let safeName = (rawName.isEmpty ? "download" : rawName)
            .replacingOccurrences(of: "/", with: "_")
            .replacingOccurrences(of: ":", with: "_")
        let dest = dir.appendingPathComponent(safeName)
        try data.write(to: dest, options: .atomic)
        return dest
    }

    /// Removes a previously exported temporary file and its unique export directory when owned by this client.
    public func cleanupTemporaryExport(at url: URL) {
        let root = Self.temporaryExportsRootDirectory.standardizedFileURL
        let standardized = url.standardizedFileURL
        let parent = standardized.deletingLastPathComponent()
        let target: URL
        if parent.deletingLastPathComponent().path == root.path {
            target = parent
        } else if parent.path == root.path {
            target = standardized
        } else {
            return
        }
        guard FileManager.default.fileExists(atPath: target.path) else { return }
        do {
            try FileManager.default.removeItem(at: target)
        } catch {
            Self.logger.debug("Temporary preview export cleanup failed: \(error.localizedDescription, privacy: .public)")
        }
    }

    /// Reclaims stale export directories older than `maxAge` left behind by interrupted shares.
    public func cleanupStaleTemporaryExports(olderThan maxAge: TimeInterval = 3600) {
        let root = Self.temporaryExportsRootDirectory
        guard FileManager.default.fileExists(atPath: root.path) else { return }
        let entries: [URL]
        do {
            entries = try FileManager.default.contentsOfDirectory(
                at: root,
                includingPropertiesForKeys: [.contentModificationDateKey],
                options: [.skipsHiddenFiles]
            )
        } catch {
            Self.logger.debug("Listing preview export directory failed: \(error.localizedDescription, privacy: .public)")
            return
        }
        let cutoff = Date().addingTimeInterval(-max(0, maxAge))
        for entry in entries {
            do {
                let values = try entry.resourceValues(forKeys: [.contentModificationDateKey])
                if let modified = values.contentModificationDate, modified < cutoff {
                    try FileManager.default.removeItem(at: entry)
                }
            } catch {
                Self.logger.debug("Reclaiming stale preview export failed: \(error.localizedDescription, privacy: .public)")
            }
        }
    }

    // MARK: - Private Helpers

    private func fetchAuthenticatedRange(
        for file: PreviewFile,
        start: Int64,
        end: Int64
    ) async throws -> PreviewChunk {
        let path = try contentPath(for: file)
        let items = contentQueryItems(for: file, download: false)
        var req = try session.authorizedRequest(path: path, method: "GET", queryItems: items)
        req.setValue("bytes=\(start)-\(end)", forHTTPHeaderField: "Range")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return makePreviewChunk(data: data, response: resp, file: file, start: start, end: end)
    }

    private func makePreviewChunk(
        data: Data,
        response: HTTPURLResponse,
        file: PreviewFile,
        start: Int64,
        end: Int64,
        knownTotal: Int64? = nil
    ) -> PreviewChunk {
        let contentType = response.value(forHTTPHeaderField: "Content-Type") ?? file.contentType
        let rangeHeader = response.value(forHTTPHeaderField: "Content-Range")
        let hasContentRange = rangeHeader?.lowercased().hasPrefix("bytes ") == true

        if response.statusCode != 206 && !hasContentRange {
            let total = Int64(data.count)
            let sliceStart = Int(min(start, total))
            let sliceEnd = Int(min(end + 1, total))
            let sliced = sliceStart < sliceEnd ? data.subdata(in: sliceStart..<sliceEnd) : Data()
            let actualEnd = sliced.isEmpty ? Int64(sliceStart) - 1 : Int64(sliceStart + sliced.count - 1)
            return PreviewChunk(
                bytes: sliced,
                contentType: contentType,
                start: Int64(sliceStart),
                end: actualEnd,
                total: total
            )
        }

        let range = FilePreviewRules.parseContentRange(
            header: rangeHeader,
            byteCount: Int64(data.count),
            contentLengthHeader: response.value(forHTTPHeaderField: "Content-Length"),
            requestedStart: start,
            knownTotal: knownTotal
        )
        return PreviewChunk(
            bytes: data,
            contentType: contentType,
            start: range.start,
            end: range.end,
            total: range.total
        )
    }

    private func resolveCloudPreviewURL(fileId: String) async throws -> CachedCloudURL? {
        if let cached = cloudURLCache[fileId] {
            if cached.expiresAt.addingTimeInterval(-Self.refreshMarginSeconds) > Date() {
                return cached
            }
            cloudURLCache.removeValue(forKey: fileId)
        }

        let resp: DownloadUrlResponse
        do {
            resp = try await cloudSpaceClient.getDownloadURL(id: fileId)
        } catch let apiError as MochyAPIError {
            if apiError.isUnauthorized || apiError.isForbidden || apiError.isNotFound || apiError.statusCode == 410 {
                throw apiError
            }
            return nil
        } catch {
            if error is CancellationError { throw error }
            return nil
        }

        guard let parsed = URL(string: resp.url),
              let scheme = parsed.scheme?.lowercased(),
              scheme == "http" || scheme == "https" else {
            return nil
        }
        let isDirect = resp.mode == "direct" && resp.expiresIn > 0
        let ttl = isDirect ? TimeInterval(resp.expiresIn) : Self.proxyMetaTTLSeconds
        let expiresAt = Date().addingTimeInterval(ttl)
        let info = CachedCloudURL(
            url: parsed,
            expiresAt: expiresAt,
            mode: isDirect ? "direct" : "proxy",
            size: resp.size,
            contentType: resp.contentType
        )
        if expiresAt.addingTimeInterval(-Self.refreshMarginSeconds) > Date() {
            cloudURLCache[fileId] = info
        }
        return info
    }

    private func resolveDirectContentType(
        response: HTTPURLResponse,
        cloudInfo: CachedCloudURL,
        file: PreviewFile
    ) -> String {
        let headerType = (response.value(forHTTPHeaderField: "Content-Type") ?? "")
            .split(separator: ";", maxSplits: 1)
            .first
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) } ?? ""
        if !headerType.isEmpty && headerType != "application/octet-stream" {
            return headerType
        }
        if let infoType = cloudInfo.contentType, !infoType.isEmpty {
            return infoType
        }
        return file.contentType.isEmpty ? "application/octet-stream" : file.contentType
    }

    private func contentPath(for file: PreviewFile) throws -> String {
        switch file.source {
        case .cloudSpace:
            return "/api/cloud-space/files/\(HTTPHelper.encodePathSegment(file.id))/content"
        case .attachment:
            guard let branchId = file.branchId, !branchId.isEmpty else {
                throw MochyAPIError.invalidRequest("Attachment preview requires a branch id")
            }
            return "/api/branches/\(HTTPHelper.encodePathSegment(branchId))/attachments/content"
        case .container:
            guard let containerId = file.containerId, !containerId.isEmpty else {
                throw MochyAPIError.invalidRequest("Container preview requires a container id")
            }
            return "/api/environments/\(HTTPHelper.encodePathSegment(containerId))/files/content"
        }
    }

    private func contentQueryItems(for file: PreviewFile, download: Bool) -> [URLQueryItem] {
        var items: [URLQueryItem] = []
        switch file.source {
        case .container:
            items.append(URLQueryItem(name: "path", value: file.path))
        case .attachment:
            if let ref = file.ref, !ref.isEmpty {
                items.append(URLQueryItem(name: "ref", value: ref))
            }
            if !download && file.previewKind == .pdf {
                items.append(URLQueryItem(name: "inline", value: "1"))
            }
        case .cloudSpace:
            break
        }
        if download {
            items.append(URLQueryItem(name: "download", value: "1"))
        }
        return items
    }
}
