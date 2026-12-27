import Foundation

public struct CloudFile: Codable, Identifiable, Equatable, Hashable, Sendable {
    public var id: String
    public var fileId: String?
    public var sessionTree: String?
    public var sessionTitle: String?
    public var sessionVersion: Int?
    public var name: String
    public var path: String
    public var isDir: Bool
    public var size: Int64
    public var contentType: String
    public var createdAt: String
    public var previewKind: String?
    public var previewable: Bool?

    public init(
        id: String,
        fileId: String? = nil,
        sessionTree: String? = nil,
        sessionTitle: String? = nil,
        sessionVersion: Int? = nil,
        name: String,
        path: String,
        isDir: Bool,
        size: Int64 = 0,
        contentType: String = "",
        createdAt: String = "",
        previewKind: String? = nil,
        previewable: Bool? = nil
    ) {
        self.id = id
        self.fileId = fileId
        self.sessionTree = sessionTree
        self.sessionTitle = sessionTitle
        self.sessionVersion = sessionVersion
        self.name = name
        self.path = path
        self.isDir = isDir
        self.size = size
        self.contentType = contentType
        self.createdAt = createdAt
        self.previewKind = previewKind
        self.previewable = previewable
    }

    private enum CodingKeys: String, CodingKey {
        case id, name, path, size, previewable
        case fileId = "file_id"
        case sessionTree = "session_tree"
        case sessionTitle = "session_title"
        case sessionVersion = "session_version"
        case isDir = "is_dir"
        case contentType = "content_type"
        case createdAt = "created_at"
        case previewKind = "preview_kind"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.id = try c.decode(String.self, forKey: .id)
        self.fileId = try c.decodeIfPresent(String.self, forKey: .fileId)
        self.sessionTree = try c.decodeIfPresent(String.self, forKey: .sessionTree)
        self.sessionTitle = try c.decodeIfPresent(String.self, forKey: .sessionTitle)
        self.sessionVersion = try c.decodeIfPresent(Int.self, forKey: .sessionVersion)
        self.name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        self.path = try c.decodeIfPresent(String.self, forKey: .path) ?? ""
        self.isDir = try c.decodeIfPresent(Bool.self, forKey: .isDir) ?? false
        self.size = try c.decodeIfPresent(Int64.self, forKey: .size) ?? 0
        self.contentType = try c.decodeIfPresent(String.self, forKey: .contentType) ?? ""
        self.createdAt = try c.decodeIfPresent(String.self, forKey: .createdAt) ?? ""
        self.previewKind = try c.decodeIfPresent(String.self, forKey: .previewKind)
        self.previewable = try c.decodeIfPresent(Bool.self, forKey: .previewable)
    }
}

public struct CloudFileListResponse: Codable, Equatable, Sendable {
    public var files: [CloudFile]
    public var total: Int
    public var limit: Int
    public var offset: Int
    public var currentPath: String

    public init(
        files: [CloudFile] = [],
        total: Int = 0,
        limit: Int = 100,
        offset: Int = 0,
        currentPath: String = ""
    ) {
        self.files = files
        self.total = total
        self.limit = limit
        self.offset = offset
        self.currentPath = currentPath
    }

    private enum CodingKeys: String, CodingKey {
        case files, total, limit, offset
        case currentPath = "current_path"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.files = try c.decodeIfPresent([CloudFile].self, forKey: .files) ?? []
        self.total = try c.decodeIfPresent(Int.self, forKey: .total) ?? self.files.count
        self.limit = try c.decodeIfPresent(Int.self, forKey: .limit) ?? 100
        self.offset = try c.decodeIfPresent(Int.self, forKey: .offset) ?? 0
        self.currentPath = try c.decodeIfPresent(String.self, forKey: .currentPath) ?? ""
    }
}

public struct MoveFolderResponse: Codable, Equatable, Sendable {
    public var path: String
    public var movedCount: Int
    public var folder: CloudFile

    public init(path: String, movedCount: Int, folder: CloudFile) {
        self.path = path
        self.movedCount = movedCount
        self.folder = folder
    }

    private enum CodingKeys: String, CodingKey {
        case path, folder
        case movedCount = "moved_count"
    }
}

public struct DeleteImpact: Codable, Equatable, Hashable, Sendable {
    public var affectedFiles: Int
    public var sessionCount: Int
    public var totalRefs: Int
    public var siblingCopies: Int
    public var impactToken: String

    public init(
        affectedFiles: Int,
        sessionCount: Int,
        totalRefs: Int,
        siblingCopies: Int,
        impactToken: String
    ) {
        self.affectedFiles = affectedFiles
        self.sessionCount = sessionCount
        self.totalRefs = totalRefs
        self.siblingCopies = siblingCopies
        self.impactToken = impactToken
    }

    private enum CodingKeys: String, CodingKey {
        case affectedFiles = "affected_files"
        case sessionCount = "session_count"
        case totalRefs = "total_refs"
        case siblingCopies = "sibling_copies"
        case impactToken = "impact_token"
    }
}

public struct CloudDeleteConflictError: LocalizedError, Equatable, Sendable {
    public let impact: DeleteImpact
    public let drifted: Bool
    public let message: String

    public init(impact: DeleteImpact, drifted: Bool, message: String) {
        self.impact = impact
        self.drifted = drifted
        self.message = message
    }

    public var errorDescription: String? {
        if !message.isEmpty { return message }
        return drifted
            ? "引用状态已更新，请核对上方提示后重新确认删除。"
            : "删除操作需要确认会话引用影响。"
    }
}

public struct FileReference: Codable, Identifiable, Equatable, Hashable, Sendable {
    public var treeId: String
    public var branchId: String
    public var title: String
    public var nodeId: String
    public var createdAt: String

    public var id: String { "\(branchId):\(nodeId)" }

    public init(
        treeId: String,
        branchId: String,
        title: String,
        nodeId: String,
        createdAt: String = ""
    ) {
        self.treeId = treeId
        self.branchId = branchId
        self.title = title
        self.nodeId = nodeId
        self.createdAt = createdAt
    }

    private enum CodingKeys: String, CodingKey {
        case title
        case treeId = "tree_id"
        case branchId = "branch_id"
        case nodeId = "node_id"
        case createdAt = "created_at"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.treeId = try c.decodeIfPresent(String.self, forKey: .treeId) ?? ""
        self.branchId = try c.decodeIfPresent(String.self, forKey: .branchId) ?? ""
        self.title = try c.decodeIfPresent(String.self, forKey: .title) ?? ""
        self.nodeId = try c.decodeIfPresent(String.self, forKey: .nodeId) ?? ""
        self.createdAt = try c.decodeIfPresent(String.self, forKey: .createdAt) ?? ""
    }
}

public struct SaveAttachmentRequest: Codable, Equatable, Sendable {
    public var branchId: String
    public var ref: String
    public var destPath: String

    public init(branchId: String, ref: String, destPath: String) {
        self.branchId = branchId
        self.ref = ref
        self.destPath = destPath
    }

    private enum CodingKeys: String, CodingKey {
        case ref
        case branchId = "branch_id"
        case destPath = "dest_path"
    }
}

public struct DownloadUrlResponse: Codable, Equatable, Sendable {
    public var url: String
    public var expiresIn: Int
    public var mode: String?
    public var size: Int64?
    public var contentType: String?

    public init(
        url: String,
        expiresIn: Int,
        mode: String? = nil,
        size: Int64? = nil,
        contentType: String? = nil
    ) {
        self.url = url
        self.expiresIn = expiresIn
        self.mode = mode
        self.size = size
        self.contentType = contentType
    }

    private enum CodingKeys: String, CodingKey {
        case url, mode, size
        case expiresIn = "expires_in"
        case contentType = "content_type"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.url = try c.decodeIfPresent(String.self, forKey: .url) ?? ""
        self.expiresIn = try c.decodeIfPresent(Int.self, forKey: .expiresIn) ?? 0
        self.mode = try c.decodeIfPresent(String.self, forKey: .mode)
        self.size = try c.decodeIfPresent(Int64.self, forKey: .size)
        self.contentType = try c.decodeIfPresent(String.self, forKey: .contentType)
    }
}

public enum FileSpaceModalDraftKind: Equatable, Sendable {
    case newFolder(parentPath: String, name: String)
    case rename(target: CloudFile, inputValue: String)
    case move(target: CloudFile, inputValue: String)
    case delete(target: CloudFile, impact: DeleteImpact?, impactDrifted: Bool)
}

public enum FileSpaceUploadPickerKind: String, Equatable, Hashable, Sendable {
    case files
    case photos
}

/// Store-owned presentation intent for Cloud Space upload pickers (Files / Photos)
/// so Compact<->Regular shell transitions preserve the active picker and target directory.
public struct FileSpaceActivePickerIntent: Equatable, Sendable {
    public let kind: FileSpaceUploadPickerKind
    public let targetDirectory: String

    public init(kind: FileSpaceUploadPickerKind, targetDirectory: String) {
        self.kind = kind
        self.targetDirectory = targetDirectory
    }
}

/// Store-owned draft for an active Cloud Space modal (new folder, rename, move, or delete)
/// surviving Compact<->Regular shell transitions and carrying optimistic revision and submit lock.
public struct FileSpacePendingModalDraft: Equatable, Sendable {
    public let sessionId: UUID
    public var kind: FileSpaceModalDraftKind
    public var errorMessage: String?
    public var isSubmitting: Bool
    public var revision: Int

    public init(
        sessionId: UUID = UUID(),
        kind: FileSpaceModalDraftKind,
        errorMessage: String? = nil,
        isSubmitting: Bool = false,
        revision: Int = 0
    ) {
        self.sessionId = sessionId
        self.kind = kind
        self.errorMessage = errorMessage
        self.isSubmitting = isSubmitting
        self.revision = revision
    }
}
