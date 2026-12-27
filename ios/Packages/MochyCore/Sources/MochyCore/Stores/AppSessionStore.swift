import Foundation
import Observation
import os

@Observable
@MainActor
public final class AppSessionStore {
    static let logger = Logger(subsystem: "ai.mochy.ios", category: "AppSessionStore")
    public internal(set) var state: AuthState = .unconfigured
    public internal(set) var servers: [ServerProfile] = []
    public internal(set) var activeServer: ServerProfile? {
        didSet { syncAPISessionScope() }
    }
    public internal(set) var isCheckingAuth: Bool = false

    public var isCurrentUserAdmin: Bool {
        state.user?.isAdmin == true
    }

    /// Notified whenever `signInWithToken` probes `/api/capabilities` so `CapabilitiesStore`
    /// can seed its cache without issuing a second request.
    public var onCapabilitiesProbed: (@MainActor (DeploymentCapabilities, URL) -> Void)?
    /// Optional host callback invoked after a global epoch-guarded HTTP 401 signs out the active session.
    public var onUnauthorized: (@MainActor (UInt64) -> Void)?

    internal let apiSession: APISession
    let authClient: AuthAPIClient
    let mediaClient: MediaDataClient
    let pushClient: PushRegistrationClient
    let credentialStore: any CredentialStore
    let userDefaults: UserDefaults
    let storageKeyPrefix: String
    var authEpoch: UInt64 = 0

    var serversKey: String { "\(storageKeyPrefix).servers.v1" }
    var activeServerIDKey: String { "\(storageKeyPrefix).activeServerID.v1" }

    public init(
        credentialStore: any CredentialStore = KeychainCredentialStore(),
        userDefaults: UserDefaults = .standard,
        apiSession: APISession = APISession(),
        storageKeyPrefix: String = "mochy.ios"
    ) {
        self.credentialStore = credentialStore
        self.userDefaults = userDefaults
        self.apiSession = apiSession
        self.authClient = AuthAPIClient(session: apiSession)
        self.mediaClient = MediaDataClient(session: apiSession)
        self.pushClient = PushRegistrationClient(session: apiSession)
        self.storageKeyPrefix = storageKeyPrefix
        loadPersistedState()
        syncAPISessionScope()
    }

    // MARK: - Origin Normalization & Capability Probe

    public func normalizeOrigin(_ raw: String) throws -> URL {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else {
            throw ServerConnectError.invalidURL
        }
        let withScheme: String
        if trimmed.contains("://") {
            withScheme = trimmed
        } else {
            withScheme = "https://\(trimmed)"
        }
        guard var components = URLComponents(string: withScheme),
              let scheme = components.scheme?.lowercased(),
              scheme == "http" || scheme == "https",
              let host = components.host,
              !host.isEmpty else {
            throw ServerConnectError.invalidURL
        }
        if components.user != nil || components.password != nil {
            throw ServerConnectError.invalidURL
        }
        components.scheme = scheme
        components.host = host.lowercased()
        components.path = ""
        components.query = nil
        components.fragment = nil
        guard let url = components.url else {
            throw ServerConnectError.invalidURL
        }
        return url
    }

    public func probeServer(_ origin: URL) async throws -> DeploymentCapabilities {
        let normalized = try normalizeOrigin(origin.absoluteString)
        let client = CapabilitiesClient(session: apiSession)
        let caps: DeploymentCapabilities
        do {
            caps = try await client.fetch(origin: normalized)
        } catch let apiError as MochyAPIError {
            switch apiError {
            case .decodingFailed:
                throw ServerConnectError.unreachable("服务端能力响应无法解析")
            case .httpStatus(let code, _, _):
                throw ServerConnectError.unreachable("HTTP \(code)")
            case .invalidRequest:
                throw ServerConnectError.invalidURL
            default:
                throw ServerConnectError.unreachable(apiError.localizedDescription)
            }
        } catch {
            if error is CancellationError { throw error }
            throw ServerConnectError.unreachable(error.localizedDescription)
        }
        if caps.identity == "local" {
            throw ServerConnectError.localModeUnsupported
        }
        return caps
    }

    // MARK: - PKCE Login & Direct Token Sign-In

    public func beginPKCELogin(for origin: URL) throws -> PKCELoginSession {
        let normalized = try normalizeOrigin(origin.absoluteString)
        return try PKCE.makeSession(origin: normalized)
    }

    public func completePKCELogin(
        session: PKCELoginSession,
        callbackURL: URL,
        serverName: String? = nil
    ) async throws {
        let code = try PKCE.extractAuthorizationCode(from: callbackURL, expectedState: session.state)
        let token = try await authClient.exchangeAuthorizationCode(session: session, code: code)
        try await signInWithToken(origin: session.origin, token: token, serverName: serverName)
    }

    public func signInWithToken(
        origin: URL,
        token: String,
        serverName: String? = nil
    ) async throws {
        let normalized = try normalizeOrigin(origin.absoluteString)
        let trimmedToken = token.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmedToken.isEmpty else {
            throw ServerConnectError.authFailed("访问令牌为空")
        }

        let caps = try await probeServer(normalized)
        let user = try await authClient.fetchUserInfo(origin: normalized, token: trimmedToken)

        let existingIndex = servers.firstIndex(where: { $0.origin == normalized })
        let profile: ServerProfile
        if let idx = existingIndex {
            var updated = servers[idx]
            if let serverName, !serverName.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                updated.name = serverName.trimmingCharacters(in: .whitespacesAndNewlines)
            }
            updated.lastUser = user
            servers[idx] = updated
            profile = updated
        } else {
            let resolvedName = serverName?.trimmingCharacters(in: .whitespacesAndNewlines)
            let defaultName = normalized.host ?? normalized.absoluteString
            profile = ServerProfile(
                name: (resolvedName?.isEmpty == false ? resolvedName! : defaultName),
                origin: normalized,
                lastUser: user,
                addedAt: Date()
            )
            servers.append(profile)
        }

        do {
            try credentialStore.saveToken(trimmedToken, for: profile.id)
        } catch {
            throw ServerConnectError.authFailed(error.localizedDescription)
        }

        authEpoch &+= 1
        activeServer = profile
        state = .ready(profile, user, isProvisional: false)
        syncAPISessionScope()
        persistState()
        onCapabilitiesProbed?(caps, normalized)
    }

    // MARK: - Background Identity Verification (navigation.md §4)

    public func refreshIdentityInBackground() async {
        guard let server = activeServer else { return }
        guard let token = credentialStore.loadToken(for: server.id), !token.isEmpty else {
            authEpoch &+= 1
            state = .signedOut(server, reason: nil)
            syncAPISessionScope()
            return
        }

        let epoch = authEpoch
        isCheckingAuth = true
        defer {
            if authEpoch == epoch {
                isCheckingAuth = false
            }
        }

        // Retry userinfo up to 2 times with 400ms delay on network/timeout errors (navigation.md §4).
        var lastError: Error?
        for attempt in 0..<3 {
            do {
                let user = try await authClient.fetchUserInfo(origin: server.origin, token: token)
                guard authEpoch == epoch else { return }
                if let prevSub = server.lastUser?.sub, !prevSub.isEmpty, prevSub != user.sub {
                    authEpoch &+= 1
                }
                var updated = server
                updated.lastUser = user
                updateServer(updated)
                activeServer = updated
                state = .ready(updated, user, isProvisional: false)
                persistState()
                return
            } catch let apiError as MochyAPIError where apiError.isUnauthorized {
                guard authEpoch == epoch else { return }
                isCheckingAuth = false
                authEpoch &+= 1
                deleteTokenBestEffort(for: server.id)
                state = .signedOut(server, reason: "登录已失效，请重新登录")
                syncAPISessionScope()
                return
            } catch let connectError as ServerConnectError {
                if case .authFailed(let msg) = connectError {
                    guard authEpoch == epoch else { return }
                    isCheckingAuth = false
                    authEpoch &+= 1
                    deleteTokenBestEffort(for: server.id)
                    state = .signedOut(server, reason: msg)
                    syncAPISessionScope()
                    return
                }
                lastError = connectError
            } catch {
                if error is CancellationError { return }
                lastError = error
            }

            if attempt < 2 {
                do {
                    try await Task.sleep(for: .milliseconds(400))
                } catch {
                    return
                }
                if authEpoch != epoch { return }
            }
        }

        // Network/timeout failure: ONLY HTTP 401 signs out; keep cached userinfo (or provisional).
        guard authEpoch == epoch, lastError != nil else { return }
        if let cached = server.lastUser {
            state = .ready(server, cached, isProvisional: true)
        } else if case .ready(let profile, let user, _) = state {
            state = .ready(profile, user, isProvisional: true)
        }
    }

    // MARK: - Multi-Server Management

    public func switchServer(id: UUID) async {
        guard let target = servers.first(where: { $0.id == id }) else { return }
        authEpoch &+= 1
        activeServer = target
        persistState()

        if let token = credentialStore.loadToken(for: target.id), !token.isEmpty {
            let provisionalUser = target.lastUser ?? UserInfo(sub: "")
            state = .ready(target, provisionalUser, isProvisional: true)
            await refreshIdentityInBackground()
        } else {
            state = .signedOut(target, reason: nil)
        }
    }

    public func removeServer(id: UUID) async {
        deleteTokenBestEffort(for: id)
        servers.removeAll(where: { $0.id == id })
        if activeServer?.id == id {
            authEpoch &+= 1
            if let next = servers.first {
                activeServer = next
                persistState()
                await switchServer(id: next.id)
            } else {
                activeServer = nil
                state = .unconfigured
                persistState()
            }
        } else {
            persistState()
        }
    }

    public func signOut() async {
        guard let server = activeServer else { return }
        authEpoch &+= 1
        let token = credentialStore.loadToken(for: server.id)

        // Best-effort server logout before clearing local token.
        if let token, !token.isEmpty {
            await authClient.postLogout(origin: server.origin, token: token)
        }

        deleteTokenBestEffort(for: server.id)
        state = .signedOut(server, reason: nil)
        syncAPISessionScope()
        persistState()
    }

    // MARK: - Media & Push Facades

    public func fetchMediaData(
        from url: URL,
        requiresAuth: Bool = true,
        cachePolicy: MediaCachePolicy = .useProtocolCachePolicy
    ) async throws -> (Data, URLResponse) {
        try await mediaClient.fetchData(from: url, requiresAuth: requiresAuth, cachePolicy: cachePolicy)
    }

    public func registerPushDevice(
        deviceID: String,
        deviceTokenHex: String,
        environment: APNsEnvironment = .production
    ) async throws {
        try await pushClient.registerDevice(
            deviceID: deviceID,
            deviceTokenHex: deviceTokenHex,
            environment: environment
        )
    }

    public func unregisterPushDevice(deviceID: String) async throws {
        try await pushClient.unregisterDevice(deviceID: deviceID)
    }

    public func registerLiveActivityToken(
        branchID: String,
        deviceID: String,
        activityTokenHex: String,
        environment: APNsEnvironment = .production
    ) async throws {
        try await pushClient.registerLiveActivityToken(
            branchID: branchID,
            deviceID: deviceID,
            activityTokenHex: activityTokenHex,
            environment: environment
        )
    }

    /// Epoch-guarded sign-out triggered when any authenticated HTTP/SSE response returns HTTP 401.
    public func handleUnauthorized(epoch: UInt64, authorization: String? = nil) {
        guard epoch == authEpoch, case .ready(let server, _, _) = state else { return }
        if let authorization,
           let current = currentBearerToken(),
           !current.isEmpty,
           authorization != "Bearer \(current)" {
            return
        }
        authEpoch &+= 1
        deleteTokenBestEffort(for: server.id)
        state = .signedOut(server, reason: "登录已失效，请重新登录")
        syncAPISessionScope()
        onUnauthorized?(authEpoch)
    }

    private func deleteTokenBestEffort(for serverID: UUID) {
        do {
            try credentialStore.deleteToken(for: serverID)
        } catch {
            Self.logger.error("Failed to delete stored token for server \(serverID.uuidString): \(error.localizedDescription)")
        }
    }
}
