import Foundation

extension AppSessionStore {
    // MARK: - Active Session Scope

    public var activeOrigin: URL? { activeServer?.origin }

    public func currentBearerToken() -> String? {
        guard let server = activeServer else { return nil }
        return credentialStore.loadToken(for: server.id)
    }

    func syncAPISessionScope() {
        apiSession.updateScope(origin: activeServer?.origin, authEpoch: authEpoch) { [weak self] in
            self?.currentBearerToken()
        }
        apiSession.setUnauthorizedHandler { [weak self] epoch, authorization in
            self?.handleUnauthorized(epoch: epoch, authorization: authorization)
        }
    }

    // MARK: - Persistence

    func updateServer(_ profile: ServerProfile) {
        if let idx = servers.firstIndex(where: { $0.id == profile.id }) {
            servers[idx] = profile
        }
    }

    func loadPersistedState() {
        if let data = userDefaults.data(forKey: serversKey) {
            do {
                servers = try MochyJSON.makeDecoder().decode([ServerProfile].self, from: data)
            } catch {
                Self.logger.error("Failed to decode persisted server list: \(error.localizedDescription)")
            }
        }
        let activeID = userDefaults.string(forKey: activeServerIDKey).flatMap(UUID.init(uuidString:))
        if let activeID, let matched = servers.first(where: { $0.id == activeID }) {
            activeServer = matched
        } else {
            activeServer = servers.first
        }

        guard let server = activeServer else {
            state = .unconfigured
            syncAPISessionScope()
            return
        }
        if let token = credentialStore.loadToken(for: server.id), !token.isEmpty {
            if let user = server.lastUser {
                state = .ready(server, user, isProvisional: true)
            } else {
                state = .ready(server, UserInfo(sub: ""), isProvisional: true)
            }
        } else {
            state = .signedOut(server, reason: nil)
        }
        syncAPISessionScope()
    }

    func persistState() {
        do {
            let data = try MochyJSON.makeEncoder().encode(servers)
            userDefaults.set(data, forKey: serversKey)
        } catch {
            Self.logger.error("Failed to encode server list: \(error.localizedDescription)")
        }
        if let activeID = activeServer?.id {
            userDefaults.set(activeID.uuidString, forKey: activeServerIDKey)
        } else {
            userDefaults.removeObject(forKey: activeServerIDKey)
        }
    }
}
