import Foundation
import Observation
import os

/// Per-server cached capabilities store mirroring `web/src/shared/stores/capabilitiesStore.ts`.
/// Renders navigation tabs from the last known server answer on frame 1 and refreshes cleanly on
/// reconnect or foreground transitions without flashing unavailable destinations.
@Observable
@MainActor
public final class CapabilitiesStore {
    private static let logger = Logger(subsystem: "ai.mochy.ios", category: "CapabilitiesStore")
    public private(set) var currentOrigin: URL?
    public private(set) var form: String = ""
    public private(set) var identity: String = ""
    public private(set) var cloudSpace: Bool = false
    public private(set) var sandboxes: [String] = []
    public private(set) var machinesEnabled: Bool = false
    public private(set) var sandboxTiers: [String] = []
    public private(set) var sandboxProfiles: [String] = []
    public private(set) var previewMode: CapabilitiesPreviewMode = .disabled
    public private(set) var isolationAvailable: Bool = false
    public private(set) var strongIsolation: Bool = false
    public private(set) var webSearch: Bool = false
    public private(set) var blobPublicURL: Bool = false
    public private(set) var memory: Bool = false
    public private(set) var push: Bool = false
    public private(set) var loaded: Bool = false
    public private(set) var isLoading: Bool = false
    public private(set) var lastError: String?

    private weak var session: AppSessionStore?
    private let client: CapabilitiesClient
    private let userDefaults: UserDefaults
    private let storageKeyPrefix: String
    private var version: UInt64 = 0
    private var inflightTask: Task<Void, Never>?

    private struct LastKnownCapabilities: Codable, Equatable {
        var identity: String
        var cloudSpace: Bool
        var sandboxes: [String]
        var machinesEnabled: Bool
    }

    public init(
        session: AppSessionStore? = nil,
        client: CapabilitiesClient? = nil,
        userDefaults: UserDefaults = .standard,
        storageKeyPrefix: String = "mochy.ios"
    ) {
        self.session = session
        self.client = client ?? (session.map { CapabilitiesClient(session: $0.apiSession) } ?? CapabilitiesClient())
        self.userDefaults = userDefaults
        self.storageKeyPrefix = storageKeyPrefix
        if let origin = session?.activeServer?.origin {
            applyOrigin(origin)
        }
    }

    // MARK: - Navigation Gating

    public var showCloudSpace: Bool { cloudSpace }

    public var showEnvironments: Bool { !sandboxes.isEmpty || machinesEnabled }

    public var capabilities: DeploymentCapabilities {
        DeploymentCapabilities(
            form: form,
            identity: identity,
            sandboxes: sandboxes,
            sandboxTiers: sandboxTiers,
            sandboxProfiles: sandboxProfiles,
            previewMode: previewMode,
            isolationAvailable: isolationAvailable,
            strongIsolation: strongIsolation,
            webSearch: webSearch,
            blobPublicURL: blobPublicURL,
            cloudSpace: cloudSpace,
            memory: memory,
            push: push,
            machinesEnabled: machinesEnabled
        )
    }

    // MARK: - Origin Switching & Loading

    public func applyOrigin(_ origin: URL?) {
        version &+= 1
        inflightTask?.cancel()
        inflightTask = nil
        isLoading = false
        lastError = nil
        currentOrigin = origin
        loaded = false

        let cached = origin.flatMap { readLastKnown(for: $0) }
        form = ""
        identity = cached?.identity ?? ""
        cloudSpace = cached?.cloudSpace ?? false
        sandboxes = cached?.sandboxes ?? []
        machinesEnabled = cached?.machinesEnabled ?? false
        sandboxTiers = []
        sandboxProfiles = []
        previewMode = .disabled
        isolationAvailable = false
        strongIsolation = false
        webSearch = false
        blobPublicURL = false
        memory = false
        push = false
    }

    /// Loads capabilities for the active origin. Deduplicates concurrent non-force calls and
    /// preserves cached values across transient failures so navigation never flashes.
    public func load(force: Bool = false) async {
        let resolvedOrigin = currentOrigin ?? session?.activeServer?.origin
        if currentOrigin != resolvedOrigin {
            applyOrigin(resolvedOrigin)
        }
        guard let origin = currentOrigin else { return }
        if loaded && !force { return }
        if let inflightTask, !force {
            await inflightTask.value
            return
        }

        version &+= 1
        let expectedVersion = version
        inflightTask?.cancel()
        isLoading = true
        lastError = nil

        let task = Task { [weak self] in
            guard let self else { return }
            do {
                let fetched = try await self.client.fetch(origin: origin)
                guard !Task.isCancelled, self.version == expectedVersion, self.currentOrigin == origin else {
                    return
                }
                self.applyFetched(fetched, for: origin)
            } catch {
                guard !Task.isCancelled, self.version == expectedVersion, self.currentOrigin == origin else {
                    return
                }
                self.lastError = error.localizedDescription
            }
            if self.version == expectedVersion {
                self.isLoading = false
                self.inflightTask = nil
            }
        }
        inflightTask = task
        await task.value
    }

    /// Refreshes capabilities if this origin has not confirmed yet (e.g., on reconnect or foreground).
    public func refreshOnReconnectOrForeground() async {
        if let activeOrigin = session?.activeServer?.origin, activeOrigin != currentOrigin {
            applyOrigin(activeOrigin)
        }
        guard !loaded else { return }
        await load(force: false)
    }

    /// Seeds confirmed capabilities (e.g. from server probe / sign-in) and updates the per-origin cache.
    public func seed(_ caps: DeploymentCapabilities, for origin: URL) {
        if currentOrigin != origin {
            applyOrigin(origin)
        }
        version &+= 1
        inflightTask?.cancel()
        inflightTask = nil
        isLoading = false
        applyFetched(caps, for: origin)
    }

    public func clearCache(for origin: URL) {
        userDefaults.removeObject(forKey: cacheKey(for: origin))
    }

    /// Calls `GET /api/health` on the active origin and returns the trimmed server version if available.
    public func fetchServerVersion(timeoutInterval: TimeInterval = 3) async -> String? {
        guard let origin = currentOrigin ?? session?.activeOrigin else { return nil }
        do {
            return try await client.fetchHealthVersion(origin: origin, timeoutInterval: timeoutInterval)
        } catch {
            if !(error is CancellationError) {
                Self.logger.debug("Server version health check failed for \(origin.absoluteString): \(error.localizedDescription)")
            }
            return nil
        }
    }

    // MARK: - Private Helpers

    private func applyFetched(_ caps: DeploymentCapabilities, for origin: URL) {
        form = caps.form
        identity = caps.identity
        cloudSpace = caps.cloudSpace
        sandboxes = caps.sandboxes
        machinesEnabled = caps.machinesEnabled
        sandboxTiers = caps.sandboxTiers
        sandboxProfiles = caps.sandboxProfiles
        previewMode = caps.previewMode
        isolationAvailable = caps.isolationAvailable
        strongIsolation = caps.strongIsolation
        webSearch = caps.webSearch
        blobPublicURL = caps.blobPublicURL
        memory = caps.memory
        push = caps.push
        loaded = true
        lastError = nil
        writeLastKnown(
            LastKnownCapabilities(
                identity: caps.identity,
                cloudSpace: caps.cloudSpace,
                sandboxes: caps.sandboxes,
                machinesEnabled: caps.machinesEnabled
            ),
            for: origin
        )
    }

    private func cacheKey(for origin: URL) -> String {
        "\(storageKeyPrefix).capabilities.\(origin.absoluteString).v1"
    }

    private func readLastKnown(for origin: URL) -> LastKnownCapabilities? {
        guard let data = userDefaults.data(forKey: cacheKey(for: origin)) else { return nil }
        do {
            return try JSONDecoder().decode(LastKnownCapabilities.self, from: data)
        } catch {
            Self.logger.debug("Ignoring corrupted capabilities cache for \(origin.absoluteString): \(error.localizedDescription)")
            return nil
        }
    }

    private func writeLastKnown(_ value: LastKnownCapabilities, for origin: URL) {
        do {
            let data = try JSONEncoder().encode(value)
            userDefaults.set(data, forKey: cacheKey(for: origin))
        } catch {
            Self.logger.error("Failed to persist capabilities cache: \(error.localizedDescription)")
        }
    }
}
