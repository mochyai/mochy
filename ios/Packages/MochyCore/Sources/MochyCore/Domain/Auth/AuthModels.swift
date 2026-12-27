import Foundation

public struct ServerProfile: Codable, Identifiable, Equatable, Sendable {
    public var id: UUID
    public var name: String
    public var origin: URL
    public var lastUser: UserInfo?
    public var addedAt: Date

    public init(
        id: UUID = UUID(),
        name: String,
        origin: URL,
        lastUser: UserInfo? = nil,
        addedAt: Date = Date()
    ) {
        self.id = id
        self.name = name
        self.origin = origin
        self.lastUser = lastUser
        self.addedAt = addedAt
    }
}

public struct UserInfo: Codable, Equatable, Sendable {
    public var sub: String
    public var email: String
    public var emailVerified: Bool
    public var name: String
    public var isAdmin: Bool

    public init(
        sub: String,
        email: String = "",
        emailVerified: Bool = false,
        name: String = "",
        isAdmin: Bool = false
    ) {
        self.sub = sub
        self.email = email
        self.emailVerified = emailVerified
        self.name = name
        self.isAdmin = isAdmin
    }

    private enum CodingKeys: String, CodingKey {
        case sub
        case email
        case emailVerified = "email_verified"
        case name
        case isAdmin = "is_admin"
    }

    public init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        self.sub = try container.decodeIfPresent(String.self, forKey: .sub) ?? ""
        self.email = try container.decodeIfPresent(String.self, forKey: .email) ?? ""
        self.emailVerified = try container.decodeIfPresent(Bool.self, forKey: .emailVerified) ?? false
        self.name = try container.decodeIfPresent(String.self, forKey: .name) ?? ""
        self.isAdmin = try container.decodeIfPresent(Bool.self, forKey: .isAdmin) ?? false
    }
}

public enum AuthState: Equatable, Sendable {
    case unconfigured
    case signedOut(ServerProfile, reason: String?)
    case ready(ServerProfile, UserInfo, isProvisional: Bool)

    public var server: ServerProfile? {
        switch self {
        case .unconfigured:
            return nil
        case .signedOut(let profile, _), .ready(let profile, _, _):
            return profile
        }
    }

    public var user: UserInfo? {
        switch self {
        case .ready(_, let user, _):
            return user
        case .unconfigured, .signedOut:
            return nil
        }
    }
}

public enum ServerConnectError: LocalizedError, Equatable, Sendable {
    case invalidURL
    case localModeUnsupported
    case unreachable(String)
    case authFailed(String)

    public var errorDescription: String? {
        switch self {
        case .invalidURL:
            return "请输入有效的服务器地址（例如 https://mochy.example.com）"
        case .localModeUnsupported:
            return "该服务端运行在本地桌面模式（identity: local），未开启远程登录"
        case .unreachable(let detail):
            return detail.isEmpty ? "无法连接到服务器" : "无法连接到服务器：\(detail)"
        case .authFailed(let detail):
            return detail.isEmpty ? "登录验证失败" : "登录验证失败：\(detail)"
        }
    }
}

public struct PKCELoginSession: Equatable, Sendable {
    public let origin: URL
    public let authorizeURL: URL
    public let state: String
    public let codeVerifier: String
    public let clientID: String
    public let redirectURI: String

    public init(
        origin: URL,
        authorizeURL: URL,
        state: String,
        codeVerifier: String,
        clientID: String,
        redirectURI: String
    ) {
        self.origin = origin
        self.authorizeURL = authorizeURL
        self.state = state
        self.codeVerifier = codeVerifier
        self.clientID = clientID
        self.redirectURI = redirectURI
    }
}
