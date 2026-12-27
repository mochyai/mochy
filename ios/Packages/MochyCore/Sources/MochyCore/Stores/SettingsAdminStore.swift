import Foundation
import Observation
import os

@Observable
@MainActor
public final class SettingsAdminStore {
    static let logger = Logger(subsystem: "ai.mochy.ios", category: "SettingsAdminStore")
    // Channels & Routing
    public internal(set) var channels: [AdminChannel] = []
    public internal(set) var officialChannels: [OfficialChannel] = []
    public internal(set) var channelPresets: [ChannelPreset] = []
    public internal(set) var requestFormats: [String] = []
    public internal(set) var routingPolicy: RoutingPolicy = .defaultPolicy
    public internal(set) var balancesByChannelId: [String: ChannelBalance] = [:]
    public internal(set) var isLoadingChannels: Bool = false

    // Models
    public internal(set) var models: [CatalogModel] = []
    public internal(set) var modelPresets: [ModelPreset] = []
    public internal(set) var isLoadingModels: Bool = false

    // Agents & Registry
    public internal(set) var agents: [ManagedAgent] = []
    public internal(set) var defaultAgentConfig: ManagedAgentConfiguration?
    public internal(set) var toolGroups: [String] = []
    public internal(set) var skills: [SkillCatalogEntry] = []
    public internal(set) var memorySections: [MemorySection] = []
    public internal(set) var isLoadingAgents: Bool = false

    // Web Search
    public internal(set) var searchSettings: WebSearchSettings?
    public internal(set) var isLoadingSearch: Bool = false

    // Usage Stats
    public internal(set) var usageCells: [UsageCell] = []
    public internal(set) var usageRollup: UsageRollup = .empty
    public internal(set) var isLoadingUsage: Bool = false

    // Account Avatar
    public internal(set) var avatarVersion: Int = 0
    public internal(set) var isUploadingAvatar: Bool = false

    public var errorMessage: String?

    let client: SettingsAdminClient
    private weak var session: AppSessionStore?
    var scopeGeneration: UInt64 = 0

    public init(session: AppSessionStore) {
        self.session = session
        self.client = SettingsAdminClient(session: session.apiSession)
    }

    public init(client: SettingsAdminClient) {
        self.session = nil
        self.client = client
    }

    /// Opaque scope token capturing the active server/account and scope-reset generation
    /// so views can verify post-mutation reloads still belong to the originating account scope.
    public struct ScopeToken: Equatable, Sendable {
        let generation: UInt64
        let accountKey: String?
    }

    var currentAccountKey: String? {
        guard let session, let server = session.activeServer else { return nil }
        let sub = session.state.user?.sub ?? server.lastUser?.sub ?? "anon"
        return "\(server.id.uuidString):\(sub)"
    }

    public func captureScopeToken() -> ScopeToken {
        ScopeToken(generation: scopeGeneration, accountKey: currentAccountKey)
    }

    public func isCurrentScopeToken(_ token: ScopeToken) -> Bool {
        scopeGeneration == token.generation && currentAccountKey == token.accountKey
    }

    func runScopedMutation<T>(
        _ scope: ScopeToken,
        _ operation: () async throws -> T
    ) async throws -> T {
        do {
            let value = try await operation()
            guard isCurrentScopeToken(scope) else { throw CancellationError() }
            return value
        } catch {
            guard isCurrentScopeToken(scope) else { throw CancellationError() }
            throw error
        }
    }

    private func runScopedBindingMutation<T>(
        _ scope: ScopeToken,
        refreshModels: Bool,
        _ operation: () async throws -> T
    ) async throws -> T {
        errorMessage = nil
        do {
            return try await runScopedMutation(scope) {
                let value = try await operation()
                guard isCurrentScopeToken(scope) else { throw CancellationError() }
                await refreshAfterBindingMutation(refreshModels: refreshModels, expectedScope: scope)
                return value
            }
        } catch {
            if isCurrentScopeToken(scope), case MochyAPIError.httpStatus(409, _, _) = error {
                await refreshAfterBindingMutation(
                    refreshModels: refreshModels,
                    expectedScope: scope,
                    invalidateModelsOnFailure: true
                )
            }
            if isCurrentScopeToken(scope), !(error is CancellationError) {
                errorMessage = error.localizedDescription
            }
            throw error
        }
    }

    public var hasExhaustedOfficialChannel: Bool {
        officialChannels.contains(where: \.isExhausted)
    }

    // MARK: - Channels

    public func loadChannelsBundle() async {
        let scope = captureScopeToken()
        isLoadingChannels = true
        errorMessage = nil
        defer { if isCurrentScopeToken(scope) { isLoadingChannels = false } }
        do {
            async let chTask = client.fetchChannels()
            async let offTask = client.fetchOfficialChannels()
            async let fmtTask = client.fetchRequestFormats()
            async let polTask = client.fetchRoutingPolicy()
            let (ch, off, fmts, pol) = try await (chTask, offTask, fmtTask, polTask)
            guard isCurrentScopeToken(scope) else { return }
            channels = ch
            officialChannels = off
            requestFormats = fmts
            routingPolicy = pol
        } catch {
            if error is CancellationError { return }
            guard isCurrentScopeToken(scope) else { return }
            errorMessage = error.localizedDescription
        }
    }

    public func loadChannelPresets() async {
        let scope = captureScopeToken()
        do {
            let loaded = try await client.fetchChannelPresets()
            guard isCurrentScopeToken(scope) else { return }
            channelPresets = loaded
        } catch {
            if error is CancellationError { return }
            guard isCurrentScopeToken(scope) else { return }
            errorMessage = error.localizedDescription
        }
    }

    @discardableResult
    public func createChannel(_ request: CreateChannelRequest) async throws -> AdminChannel {
        let scope = captureScopeToken()
        let created = try await runScopedMutation(scope) { try await client.createChannel(request) }
        channels.append(created)
        return created
    }

    @discardableResult
    public func updateChannel(id: String, _ request: UpdateChannelRequest) async throws -> AdminChannel {
        let scope = captureScopeToken()
        let updated = try await runScopedMutation(scope) { try await client.updateChannel(id: id, request) }
        if let idx = channels.firstIndex(where: { $0.channelId == updated.channelId || $0.id == updated.id }) {
            channels[idx] = updated
        }
        return updated
    }

    public func deleteChannel(id: String, version: Int = 1) async throws {
        let scope = captureScopeToken()
        try await runScopedMutation(scope) { try await client.deleteChannel(id: id, version: version) }
        channels.removeAll { $0.channelId == id || $0.id == id }
    }

    public func reorderChannels(ids: [String]) async throws {
        let scope = captureScopeToken()
        let refreshed = try await runScopedMutation(scope) {
            try await client.reorderChannels(ids: ids)
            guard isCurrentScopeToken(scope) else { throw CancellationError() }
            return try await client.fetchChannels()
        }
        channels = refreshed
    }

    public func resetChannels() async throws {
        let scope = captureScopeToken()
        let refreshed = try await runScopedMutation(scope) { try await client.resetChannels() }
        channels = refreshed
    }

    @discardableResult
    public func refreshChannelBalance(channelId: String) async throws -> ChannelBalance {
        let scope = captureScopeToken()
        let balance = try await runScopedMutation(scope) { try await client.fetchBalance(channelId: channelId) }
        balancesByChannelId[channelId] = balance
        return balance
    }

    public func probeChannel(_ target: ChannelProbeTarget) async throws -> ChannelProbeResult {
        let scope = captureScopeToken()
        return try await runScopedMutation(scope) { try await client.probeChannel(target) }
    }

    @discardableResult
    public func addChannelBinding(
        providerId: String,
        modelId: String,
        overrideApiId: String? = nil,
        supportedFormats: [String]? = nil,
        target: BindingTarget = BindingTarget()
    ) async throws -> Int? {
        try await runScopedBindingMutation(captureScopeToken(), refreshModels: !modelId.isEmpty) {
            try await client.addBinding(
                providerId: providerId, modelId: modelId,
                overrideApiId: overrideApiId, supportedFormats: supportedFormats, target: target
            )
        }
    }

    @discardableResult
    public func updateChannelBinding(
        providerId: String,
        modelId: String,
        overrideApiId: String,
        supportedFormats: [String],
        target: BindingTarget = BindingTarget()
    ) async throws -> Int? {
        try await runScopedBindingMutation(captureScopeToken(), refreshModels: !modelId.isEmpty) {
            try await client.updateBinding(
                providerId: providerId, modelId: modelId,
                overrideApiId: overrideApiId, supportedFormats: supportedFormats, target: target
            )
        }
    }

    @discardableResult
    public func replaceChannelBinding(
        channel: String,
        request: ReplaceBindingRequest
    ) async throws -> ReplaceBindingResponse {
        try await runScopedBindingMutation(captureScopeToken(), refreshModels: true) {
            try await client.replaceBinding(channel: channel, request: request)
        }
    }

    @discardableResult
    public func deleteChannelBinding(
        providerId: String,
        modelId: String,
        overrideApiId: String? = nil,
        target: BindingTarget = BindingTarget()
    ) async throws -> Int? {
        try await runScopedBindingMutation(captureScopeToken(), refreshModels: !modelId.isEmpty) {
            try await client.deleteBinding(
                providerId: providerId, modelId: modelId,
                overrideApiId: overrideApiId, target: target
            )
        }
    }

    public func fetchModelRoutePreview(modelId: String, branchId: String? = nil) async throws -> [ModelRouteHop] {
        try await client.fetchModelRoutePreview(modelId: modelId, branchId: branchId)
    }

    public func matchUpstreamModel(_ upstream: String) async throws -> String {
        try await client.matchUpstreamModel(upstream)
    }

    public func userAvatarURL(sub: String, version: Int? = nil) -> URL? {
        client.userAvatarURL(sub: sub, version: version)
    }

    @discardableResult
    public func updateRoutingPolicy(_ patch: RoutingPolicyOverride) async throws -> RoutingPolicy {
        let scope = captureScopeToken()
        let updated = try await runScopedMutation(scope) { try await client.updateRoutingPolicy(patch) }
        routingPolicy = updated
        return updated
    }

    // MARK: - Models

    public func loadModelsBundle() async {
        let scope = captureScopeToken()
        isLoadingModels = true
        errorMessage = nil
        defer { if isCurrentScopeToken(scope) { isLoadingModels = false } }
        do {
            async let mTask = client.fetchModels()
            async let pTask = client.fetchModelPresets()
            let (m, p) = try await (mTask, pTask)
            guard isCurrentScopeToken(scope) else { return }
            models = m
            modelPresets = p
        } catch {
            if error is CancellationError { return }
            guard isCurrentScopeToken(scope) else { return }
            errorMessage = error.localizedDescription
        }
    }

    /// Ensures the model catalog is populated before resolving channel bindings.
    /// Throws on fetch failure (or scope change via `CancellationError`) so callers
    /// never silently route matched upstreams to `/unlinked`.
    public func ensureModelsLoadedForBinding() async throws {
        guard models.isEmpty else { return }
        let scope = captureScopeToken()
        let loaded = try await runScopedMutation(scope) { try await client.fetchModels() }
        models = loaded
    }

    @discardableResult
    public func createModel(_ request: CreateCatalogModelRequest) async throws -> CatalogModel {
        let scope = captureScopeToken()
        let created = try await runScopedMutation(scope) { try await client.createCatalogModel(request) }
        models.append(created)
        return created
    }

    @discardableResult
    public func updateModel(id: String, _ request: UpdateCatalogModelRequest) async throws -> CatalogModel {
        let scope = captureScopeToken()
        let updated = try await runScopedMutation(scope) { try await client.updateCatalogModel(id: id, request) }
        if let idx = models.firstIndex(where: { $0.catalogId == updated.catalogId || $0.id == updated.id }) {
            models[idx] = updated
        }
        return updated
    }

    public func deleteModel(id: String, version: Int = 1) async throws {
        let scope = captureScopeToken()
        try await runScopedMutation(scope) { try await client.deleteCatalogModel(id: id, version: version) }
        models.removeAll { $0.catalogId == id || $0.id == id }
    }

    public func reorderModels(ids: [String]) async throws {
        let scope = captureScopeToken()
        let refreshed = try await runScopedMutation(scope) {
            try await client.reorderCatalogModels(ids: ids)
            guard isCurrentScopeToken(scope) else { throw CancellationError() }
            return try await client.fetchModels()
        }
        models = refreshed
    }

    public func resetModels() async throws {
        let scope = captureScopeToken()
        let refreshed = try await runScopedMutation(scope) { try await client.resetCatalogModels() }
        models = refreshed
    }

    private func refreshAfterBindingMutation(
        refreshModels: Bool,
        expectedScope: ScopeToken,
        invalidateModelsOnFailure: Bool = false
    ) async {
        do {
            let refreshedChannels = try await client.fetchChannels()
            guard isCurrentScopeToken(expectedScope) else { return }
            channels = refreshedChannels
        } catch {
            if !(error is CancellationError) {
                Self.logger.debug("Channel refresh after binding mutation failed: \(error.localizedDescription)")
            }
        }
        if refreshModels {
            guard isCurrentScopeToken(expectedScope) else { return }
            do {
                let refreshedModels = try await client.fetchModels()
                guard isCurrentScopeToken(expectedScope) else { return }
                models = refreshedModels
            } catch {
                if invalidateModelsOnFailure, isCurrentScopeToken(expectedScope) {
                    models = []
                }
                if !(error is CancellationError) {
                    Self.logger.debug("Model refresh after binding mutation failed: \(error.localizedDescription)")
                }
            }
        }
    }
}
