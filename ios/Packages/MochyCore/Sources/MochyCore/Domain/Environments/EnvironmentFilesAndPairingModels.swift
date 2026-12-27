import Foundation

public struct UploadEnvironmentFileResponse: Codable, Equatable, Sendable {
    public struct Meta: Codable, Equatable, Sendable {
        public var name: String
        public var path: String
        public var size: Int64
        public var contentType: String

        private enum CodingKeys: String, CodingKey {
            case name, path, size
            case contentType = "content_type"
        }
    }

    public var meta: Meta
    public var message: String
}

public struct ContainerFileEntry: Codable, Identifiable, Equatable, Hashable, Sendable {
    public var name: String
    public var path: String
    public var isDir: Bool
    public var size: Int64
    public var modifiedAt: String
    public var contentType: String
    public var previewKind: String
    public var previewable: Bool

    public var id: String { path }

    public init(
        name: String,
        path: String,
        isDir: Bool,
        size: Int64 = 0,
        modifiedAt: String = "",
        contentType: String = "",
        previewKind: String = "",
        previewable: Bool = false
    ) {
        self.name = name
        self.path = path
        self.isDir = isDir
        self.size = size
        self.modifiedAt = modifiedAt
        self.contentType = contentType
        self.previewKind = previewKind
        self.previewable = previewable
    }

    private enum CodingKeys: String, CodingKey {
        case name, path, size, previewable
        case isDir = "is_dir"
        case modifiedAt = "modified_at"
        case contentType = "content_type"
        case previewKind = "preview_kind"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        self.path = try c.decodeIfPresent(String.self, forKey: .path) ?? ""
        self.isDir = try c.decodeIfPresent(Bool.self, forKey: .isDir) ?? false
        self.size = try c.decodeIfPresent(Int64.self, forKey: .size) ?? 0
        self.modifiedAt = try c.decodeIfPresent(String.self, forKey: .modifiedAt) ?? ""
        self.contentType = try c.decodeIfPresent(String.self, forKey: .contentType) ?? ""
        self.previewKind = try c.decodeIfPresent(String.self, forKey: .previewKind) ?? ""
        self.previewable = try c.decodeIfPresent(Bool.self, forKey: .previewable) ?? false
    }
}

public extension PreviewFile {
    init(containerEntry: ContainerFileEntry, containerId: String) {
        let kind = FilePreviewRules.normalizePreviewKind(
            containerEntry.previewKind.isEmpty ? nil : containerEntry.previewKind,
            name: containerEntry.name,
            contentType: containerEntry.contentType
        )
        self.init(
            source: .container,
            id: containerEntry.path,
            containerId: containerId,
            name: containerEntry.name,
            path: containerEntry.path,
            size: containerEntry.size,
            contentType: containerEntry.contentType,
            previewKind: kind,
            previewable: containerEntry.previewable
        )
    }
}

public struct ContainerFileListResponse: Codable, Equatable, Sendable {
    public var currentPath: String
    public var parentPath: String
    public var entries: [ContainerFileEntry]
    public var nextCursor: String
    public var truncated: Bool

    private enum CodingKeys: String, CodingKey {
        case entries, truncated
        case currentPath = "current_path"
        case parentPath = "parent_path"
        case nextCursor = "next_cursor"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.currentPath = try c.decodeIfPresent(String.self, forKey: .currentPath) ?? "/"
        self.parentPath = try c.decodeIfPresent(String.self, forKey: .parentPath) ?? "/"
        self.entries = try c.decodeIfPresent([ContainerFileEntry].self, forKey: .entries) ?? []
        self.nextCursor = try c.decodeIfPresent(String.self, forKey: .nextCursor) ?? ""
        self.truncated = try c.decodeIfPresent(Bool.self, forKey: .truncated) ?? false
    }
}

public struct PreviewGrant: Codable, Identifiable, Equatable, Hashable, Sendable {
    public var id: String
    public var targetKind: String
    public var worldId: String?
    public var machineId: String?
    public var port: Int
    public var initialPath: String
    public var title: String?
    public var expiresAt: String
    public var createdAt: String

    public init(
        id: String,
        targetKind: String = "sandbox",
        worldId: String? = nil,
        machineId: String? = nil,
        port: Int,
        initialPath: String = "/",
        title: String? = nil,
        expiresAt: String = "",
        createdAt: String = ""
    ) {
        self.id = id
        self.targetKind = targetKind
        self.worldId = worldId
        self.machineId = machineId
        self.port = port
        self.initialPath = initialPath
        self.title = title
        self.expiresAt = expiresAt
        self.createdAt = createdAt
    }

    private enum CodingKeys: String, CodingKey {
        case id, port, title
        case targetKind = "target_kind"
        case worldId = "world_id"
        case machineId = "machine_id"
        case initialPath = "initial_path"
        case expiresAt = "expires_at"
        case createdAt = "created_at"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.id = try c.decode(String.self, forKey: .id)
        self.targetKind = try c.decodeIfPresent(String.self, forKey: .targetKind) ?? "sandbox"
        self.worldId = try c.decodeIfPresent(String.self, forKey: .worldId)
        self.machineId = try c.decodeIfPresent(String.self, forKey: .machineId)
        self.port = try c.decodeIfPresent(Int.self, forKey: .port) ?? 0
        self.initialPath = try c.decodeIfPresent(String.self, forKey: .initialPath) ?? "/"
        self.title = try c.decodeIfPresent(String.self, forKey: .title)
        self.expiresAt = try c.decodeIfPresent(String.self, forKey: .expiresAt) ?? ""
        self.createdAt = try c.decodeIfPresent(String.self, forKey: .createdAt) ?? ""
    }
}

public struct CreatePreviewRequest: Codable, Equatable, Sendable {
    public var targetKind: String?
    public var worldId: String?
    public var machineId: String?
    public var port: Int
    public var initialPath: String?
    public var title: String?
    public var ttlSeconds: Int?

    public init(
        targetKind: String? = nil,
        worldId: String? = nil,
        machineId: String? = nil,
        port: Int,
        initialPath: String? = nil,
        title: String? = nil,
        ttlSeconds: Int? = nil
    ) {
        self.targetKind = targetKind
        self.worldId = worldId
        self.machineId = machineId
        self.port = port
        self.initialPath = initialPath
        self.title = title
        self.ttlSeconds = ttlSeconds
    }

    private enum CodingKeys: String, CodingKey {
        case port, title
        case targetKind = "target_kind"
        case worldId = "world_id"
        case machineId = "machine_id"
        case initialPath = "initial_path"
        case ttlSeconds = "ttl_seconds"
    }
}

public struct OpenTicketResult: Codable, Equatable, Sendable {
    public var url: String
    public var expiresAt: String

    private enum CodingKeys: String, CodingKey {
        case url
        case expiresAt = "expires_at"
    }
}

public struct PairPreview: Codable, Equatable, Sendable {
    public var code: String
    public var hostname: String
    public var os: String
    public var arch: String
    public var fingerprint: String
    public var clientVersion: String
    public var expiresAt: String

    private enum CodingKeys: String, CodingKey {
        case code, hostname, os, arch, fingerprint
        case clientVersion = "client_version"
        case expiresAt = "expires_at"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.code = try c.decodeIfPresent(String.self, forKey: .code) ?? ""
        self.hostname = try c.decodeIfPresent(String.self, forKey: .hostname) ?? ""
        self.os = try c.decodeIfPresent(String.self, forKey: .os) ?? ""
        self.arch = try c.decodeIfPresent(String.self, forKey: .arch) ?? ""
        self.fingerprint = try c.decodeIfPresent(String.self, forKey: .fingerprint) ?? ""
        self.clientVersion = try c.decodeIfPresent(String.self, forKey: .clientVersion) ?? ""
        self.expiresAt = try c.decodeIfPresent(String.self, forKey: .expiresAt) ?? ""
    }
}

public struct PairConfirmResponse: Codable, Equatable, Sendable {
    public var status: String

    public init(status: String = "") {
        self.status = status
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.status = try c.decodeIfPresent(String.self, forKey: .status) ?? ""
    }
}

public struct DefaultEnvironmentResponse: Codable, Equatable, Sendable {
    public var machineId: String
    public var hostId: String
    public var sandbox: Bool

    public init(machineId: String = "", hostId: String = "", sandbox: Bool = false) {
        self.machineId = machineId
        self.hostId = hostId
        self.sandbox = sandbox
    }

    private enum CodingKeys: String, CodingKey {
        case machineId = "machine_id"
        case hostId = "host_id"
        case sandbox
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.machineId = try c.decodeIfPresent(String.self, forKey: .machineId) ?? ""
        self.hostId = try c.decodeIfPresent(String.self, forKey: .hostId) ?? ""
        self.sandbox = try c.decodeIfPresent(Bool.self, forKey: .sandbox) ?? false
    }
}

/// Strips non-alphanumerics, uppercases, and inserts a dash when length is 8 (`"abcd efgh"` -> `"ABCD-EFGH"`).
public func normalizePairCode(_ input: String) -> String {
    let raw = input.uppercased().filter { ch in
        guard let ascii = ch.asciiValue else { return false }
        return (0x41...0x5A).contains(ascii) || (0x30...0x39).contains(ascii)
    }
    guard raw.count == 8 else { return raw }
    let splitIdx = raw.index(raw.startIndex, offsetBy: 4)
    return "\(raw[..<splitIdx])-\(raw[splitIdx...])"
}

public func isValidPairCode(_ input: String) -> Bool {
    let normalized = normalizePairCode(input)
    guard normalized.count == 9 else { return false }
    let splitIdx = normalized.index(normalized.startIndex, offsetBy: 4)
    return normalized[splitIdx] == "-"
}
