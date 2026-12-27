import Foundation

public struct MachineInfo: Codable, Identifiable, Equatable, Hashable, Sendable {
    public var id: String
    public var name: String
    public var os: String
    public var arch: String
    public var hostname: String
    public var fingerprint: String
    public var clientVersion: String
    public var online: Bool
    public var supportsModelRequests: Bool
    public var createdAt: Date
    public var lastSeenAt: Date?

    public init(
        id: String,
        name: String,
        os: String = "",
        arch: String = "",
        hostname: String = "",
        fingerprint: String = "",
        clientVersion: String = "",
        online: Bool = false,
        supportsModelRequests: Bool = false,
        createdAt: Date = Date(),
        lastSeenAt: Date? = nil
    ) {
        self.id = id
        self.name = name
        self.os = os
        self.arch = arch
        self.hostname = hostname
        self.fingerprint = fingerprint
        self.clientVersion = clientVersion
        self.online = online
        self.supportsModelRequests = supportsModelRequests
        self.createdAt = createdAt
        self.lastSeenAt = lastSeenAt
    }

    private enum CodingKeys: String, CodingKey {
        case id
        case name
        case os
        case arch
        case hostname
        case fingerprint
        case clientVersion = "client_version"
        case online
        case supportsModelRequests = "supports_model_requests"
        case createdAt = "created_at"
        case lastSeenAt = "last_seen_at"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.id = try c.decode(String.self, forKey: .id)
        self.hostname = try c.decodeIfPresent(String.self, forKey: .hostname) ?? ""
        let rawName = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        self.name = rawName.isEmpty ? self.hostname : rawName
        self.os = try c.decodeIfPresent(String.self, forKey: .os) ?? ""
        self.arch = try c.decodeIfPresent(String.self, forKey: .arch) ?? ""
        self.fingerprint = try c.decodeIfPresent(String.self, forKey: .fingerprint) ?? ""
        self.clientVersion = try c.decodeIfPresent(String.self, forKey: .clientVersion) ?? ""
        self.online = try c.decodeIfPresent(Bool.self, forKey: .online) ?? false
        self.supportsModelRequests = try c.decodeIfPresent(Bool.self, forKey: .supportsModelRequests) ?? false
        self.createdAt = try c.decodeIfPresent(Date.self, forKey: .createdAt) ?? Date.distantPast
        self.lastSeenAt = try c.decodeIfPresent(Date.self, forKey: .lastSeenAt)
    }
}

public struct HostMachineResponse: Codable, Equatable, Sendable {
    public var pairing: Bool
    public var host: MachineInfo?

    public init(pairing: Bool = false, host: MachineInfo? = nil) {
        self.pairing = pairing
        self.host = host
    }
}
