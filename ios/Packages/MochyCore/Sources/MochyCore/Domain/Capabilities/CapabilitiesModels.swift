import Foundation

/// Preview proxy mode advertised by `GET /api/capabilities`.
public enum CapabilitiesPreviewMode: String, Codable, Equatable, Hashable, Sendable {
    case isolatedProxy = "isolated_proxy"
    case disabled
}

/// Full deployment metadata returned by unauthenticated `GET /api/capabilities`,
/// matching `web/src/shared/api/capabilitiesApi.ts`.
public struct DeploymentCapabilities: Codable, Equatable, Sendable {
    public var form: String
    public var identity: String
    public var sandboxes: [String]
    public var sandboxTiers: [String]
    public var sandboxProfiles: [String]
    public var previewMode: CapabilitiesPreviewMode
    public var isolationAvailable: Bool
    public var strongIsolation: Bool
    public var webSearch: Bool
    public var blobPublicURL: Bool
    public var cloudSpace: Bool
    public var memory: Bool
    public var push: Bool
    public var machinesEnabled: Bool

    public init(
        form: String = "single",
        identity: String = "builtin",
        sandboxes: [String] = [],
        sandboxTiers: [String] = [],
        sandboxProfiles: [String] = [],
        previewMode: CapabilitiesPreviewMode = .disabled,
        isolationAvailable: Bool = false,
        strongIsolation: Bool = false,
        webSearch: Bool = false,
        blobPublicURL: Bool = false,
        cloudSpace: Bool = true,
        memory: Bool = false,
        push: Bool = false,
        machinesEnabled: Bool = false
    ) {
        self.form = form
        self.identity = identity
        self.sandboxes = sandboxes
        self.sandboxTiers = sandboxTiers
        self.sandboxProfiles = sandboxProfiles
        self.previewMode = previewMode
        self.isolationAvailable = isolationAvailable
        self.strongIsolation = strongIsolation
        self.webSearch = webSearch
        self.blobPublicURL = blobPublicURL
        self.cloudSpace = cloudSpace
        self.memory = memory
        self.push = push
        self.machinesEnabled = machinesEnabled
    }

    public var showCloudSpace: Bool { cloudSpace }
    public var showEnvironments: Bool { !sandboxes.isEmpty || machinesEnabled }

    private enum CodingKeys: String, CodingKey {
        case form
        case identity
        case sandboxes
        case sandboxTiers = "sandbox_tiers"
        case sandboxProfiles = "sandbox_profiles"
        case previewMode = "preview_mode"
        case isolationAvailable = "isolation_available"
        case strongIsolation = "strong_isolation"
        case webSearch = "web_search"
        case blobPublicURL = "blob_public_url"
        case cloudSpace = "cloud_space"
        case memory
        case push
        case machinesEnabled = "machines_enabled"
    }

    public init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        self.form = try container.decodeIfPresent(String.self, forKey: .form) ?? ""
        self.identity = try container.decodeIfPresent(String.self, forKey: .identity) ?? ""
        self.sandboxes = try container.decodeIfPresent([String].self, forKey: .sandboxes) ?? []
        self.sandboxTiers = try container.decodeIfPresent([String].self, forKey: .sandboxTiers) ?? []
        self.sandboxProfiles = try container.decodeIfPresent([String].self, forKey: .sandboxProfiles) ?? []
        let rawPreview = try container.decodeIfPresent(String.self, forKey: .previewMode)
        self.previewMode = rawPreview == CapabilitiesPreviewMode.isolatedProxy.rawValue ? .isolatedProxy : .disabled
        self.isolationAvailable = try container.decodeIfPresent(Bool.self, forKey: .isolationAvailable) ?? false
        self.strongIsolation = try container.decodeIfPresent(Bool.self, forKey: .strongIsolation) ?? false
        self.webSearch = try container.decodeIfPresent(Bool.self, forKey: .webSearch) ?? false
        self.blobPublicURL = try container.decodeIfPresent(Bool.self, forKey: .blobPublicURL) ?? false
        // Older servers that pre-date the cloud_space flag always exposed cloud space.
        self.cloudSpace = try container.decodeIfPresent(Bool.self, forKey: .cloudSpace) ?? true
        self.memory = try container.decodeIfPresent(Bool.self, forKey: .memory) ?? false
        self.push = try container.decodeIfPresent(Bool.self, forKey: .push) ?? false
        self.machinesEnabled = try container.decodeIfPresent(Bool.self, forKey: .machinesEnabled) ?? false
    }
}
