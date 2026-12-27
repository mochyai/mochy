import Foundation

public struct UploadPlanFile: Codable, Equatable, Sendable {
    public var rel: String
    public var size: Int64
    public var md5: String?
    public var sha256: String?
    public var contentType: String?

    public init(
        rel: String,
        size: Int64,
        md5: String? = nil,
        sha256: String? = nil,
        contentType: String? = nil
    ) {
        self.rel = rel
        self.size = size
        self.md5 = md5
        self.sha256 = sha256
        self.contentType = contentType
    }

    private enum CodingKeys: String, CodingKey {
        case rel, size, md5, sha256
        case contentType = "content_type"
    }
}

public enum UploadPlanStatus: String, Codable, Equatable, Sendable {
    case upload
    case unchanged
    case rejected
}

public struct UploadPlanEntry: Codable, Equatable, Sendable {
    public var rel: String
    public var status: UploadPlanStatus
    public var s3Key: String?
    public var objectId: String?
    public var uploadUrl: String?
    public var headers: [String: String]?
    public var mode: String?
    public var contentType: String?
    public var error: String?

    private enum CodingKeys: String, CodingKey {
        case rel, status, headers, mode, error
        case s3Key = "s3_key"
        case objectId = "object_id"
        case uploadUrl = "upload_url"
        case contentType = "content_type"
    }
}

public struct UploadPlanResponse: Codable, Equatable, Sendable {
    public var files: [UploadPlanEntry]
    public var expiresIn: Int

    private enum CodingKeys: String, CodingKey {
        case files
        case expiresIn = "expires_in"
    }
}

public struct CloudSpaceCommitResponse: Codable, Equatable, Sendable {
    public var files: [CloudFile]
}

public struct CloudSpaceBreadcrumb: Identifiable, Equatable, Hashable, Sendable {
    public var name: String
    public var path: String

    public var id: String { path }

    public init(name: String, path: String) {
        self.name = name
        self.path = path
    }
}

public enum CloudSpaceAgentKind: String, Equatable, Sendable {
    case memories
    case skills
}

public enum CloudSpacePathRules {
    public static let homeFolderOrder: [String] = [
        "Documents", "Pictures", "Projects", "Downloads", "Uploads",
    ]
    public static let uploadPlanBatchSize: Int = 1000

    public static func normalize(_ raw: String?) -> String {
        guard let raw else { return "" }
        return raw.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
    }

    public static func split(_ raw: String?) -> [String] {
        let norm = normalize(raw)
        guard !norm.isEmpty else { return [] }
        return norm.split(separator: "/").map(String.init)
    }

    public static func formatURI(_ raw: String?) -> String {
        let norm = normalize(raw)
        return norm.isEmpty ? "space:/" : "space:/\(norm)"
    }

    public static func isHiddenSegment(_ name: String) -> Bool {
        name.hasPrefix(".")
    }

    public static func isHiddenPath(_ raw: String?) -> Bool {
        split(raw).contains(where: isHiddenSegment)
    }

    public static func agentSpaceKind(_ raw: String?) -> CloudSpaceAgentKind? {
        let segs = split(raw)
        guard segs.count >= 2, segs[0] == ".agents" else { return nil }
        if segs[1] == "memories" { return .memories }
        if segs[1] == "skills" { return .skills }
        return nil
    }

    public static func isVisible(_ entry: CloudFile, includeHidden: Bool) -> Bool {
        if includeHidden { return true }
        if isHiddenSegment(entry.name) { return false }
        if agentSpaceKind(entry.path) != nil {
            let segs = split(entry.path)
            return !segs.dropFirst(2).contains(where: isHiddenSegment)
        }
        return !isHiddenPath(entry.path)
    }

    public static func sortEntries(_ entries: [CloudFile], isRoot: Bool) -> [CloudFile] {
        let locale = Locale(identifier: "zh-CN")
        return entries.sorted { a, b in
            if a.isDir != b.isDir { return a.isDir }
            let aHidden = isHiddenSegment(a.name)
            let bHidden = isHiddenSegment(b.name)
            if aHidden != bHidden { return !aHidden }
            if isRoot && a.isDir && !aHidden {
                let ai = homeFolderOrder.firstIndex(of: a.name)
                let bi = homeFolderOrder.firstIndex(of: b.name)
                if ai != nil || bi != nil {
                    guard let ai else { return false }
                    guard let bi else { return true }
                    return ai < bi
                }
            }
            return a.name.compare(b.name, locale: locale) == .orderedAscending
        }
    }
}
