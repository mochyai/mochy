import Foundation
import Observation

@Observable
@MainActor
public final class EnvironmentsStore {
    public internal(set) var containers: [ContainerDetail] = []
    public internal(set) var hostMachine: MachineInfo?
    public internal(set) var pairedMachines: [MachineInfo] = []
    public internal(set) var pairingSupported: Bool = false
    public internal(set) var defaultMachineId: String = ""
    public internal(set) var defaultHostId: String = ""
    public internal(set) var sandboxAvailable: Bool = false

    public internal(set) var isLoading: Bool = false
    public internal(set) var creating: Bool = false
    public internal(set) var globalError: String?
    public internal(set) var busyOps: [String: EnvironmentOperation] = [:]
    public internal(set) var envErrors: [String: String] = [:]

    public internal(set) var currentFilesPath: String = "/"
    public internal(set) var parentFilesPath: String = "/"
    public internal(set) var fileEntries: [ContainerFileEntry] = []
    public internal(set) var filesNextCursor: String = ""
    public internal(set) var filesTruncated: Bool = false
    public internal(set) var isFilesLoading: Bool = false
    public internal(set) var filesError: String?

    public internal(set) var previewsByEnv: [String: [PreviewGrant]] = [:]
    public internal(set) var previewsLoading: [String: Bool] = [:]
    public internal(set) var previewErrors: [String: String] = [:]
    public internal(set) var revokedPreviewIds: Set<String> = []

    let client: EnvironmentsClient
    var loadGeneration: Int = 0
    var mutationEpoch: Int = 0
    var filesGeneration: Int = 0
    var previewLoadGenerations: [String: Int] = [:]
    var previewMutationEpochs: [String: Int] = [:]

    public init(session: AppSessionStore) {
        self.client = EnvironmentsClient(session: session.apiSession)
    }

    public init(client: EnvironmentsClient) {
        self.client = client
    }

    /// Creates a new L2 interactive terminal session controller bound to this store's API session.
    public func makeTerminalSession(bufferCapacityBytes: Int = 512 * 1024) -> TerminalSessionController {
        TerminalSessionController(apiSession: client.session, bufferCapacityBytes: bufferCapacityBytes)
    }

    // MARK: - Grouped Views

    /// Host machine (if present) followed by paired machines deduplicated by id.
    public var computers: [MachineInfo] {
        var result: [MachineInfo] = []
        var seen: Set<String> = []
        if let hostMachine {
            result.append(hostMachine)
            seen.insert(hostMachine.id)
        }
        for machine in pairedMachines where seen.insert(machine.id).inserted {
            result.append(machine)
        }
        return result
    }

    public var persistentWorkspaces: [ContainerDetail] {
        containers
            .filter(\.isPersistentWorkspace)
            .sorted { a, b in
                let aDef = a.isDefault == true
                let bDef = b.isDefault == true
                if aDef != bDef { return aDef }
                return a.created < b.created
            }
    }

    public var ephemeralSandboxes: [ContainerDetail] {
        containers
            .filter(\.isEphemeralSandbox)
            .sorted { $0.created > $1.created }
    }

    public func activePreviews(for environmentKey: String) -> [PreviewGrant] {
        (previewsByEnv[environmentKey] ?? []).filter { !revokedPreviewIds.contains($0.id) }
    }

    // MARK: - Loading

    public func loadAll() async {
        isLoading = true
        defer { isLoading = false }
        await loadMachinesAndDefault()
        await loadEnvironments()
    }

    public func loadEnvironments() async {
        loadGeneration &+= 1
        let gen = loadGeneration
        let epoch = mutationEpoch
        isLoading = true
        defer {
            if gen == loadGeneration { isLoading = false }
        }
        do {
            let list = try await client.fetchEnvironments()
            guard gen == loadGeneration && epoch == mutationEpoch else { return }
            containers = list
            globalError = nil
        } catch {
            if error is CancellationError { return }
            guard gen == loadGeneration && epoch == mutationEpoch else { return }
            globalError = error.localizedDescription
        }
    }

    public func loadMachinesAndDefault() async {
        do {
            async let machinesTask = client.fetchMachines()
            async let hostTask = client.fetchHostMachine()
            async let defaultTask = client.fetchDefaultEnvironment()
            let (machines, hostResp, defaultEnv) = try await (machinesTask, hostTask, defaultTask)
            pairedMachines = machines
            hostMachine = hostResp.host
            pairingSupported = hostResp.pairing
            defaultMachineId = defaultEnv.machineId
            defaultHostId = defaultEnv.hostId
            sandboxAvailable = defaultEnv.sandbox
        } catch {
            if error is CancellationError { return }
            globalError = error.localizedDescription
        }
    }

    // MARK: - Lifecycle Mutations

    @discardableResult
    public func createWorkspace(
        name: String? = nil,
        profile: String? = nil,
        capabilityTier: String? = nil,
        confirmAdditionalPersistent: Bool? = nil
    ) async throws -> ContainerDetail {
        mutationEpoch &+= 1
        creating = true
        globalError = nil
        defer { creating = false }
        do {
            let hasExisting = !persistentWorkspaces.isEmpty
            let req = CreateEnvironmentRequest(
                name: name,
                trust: .personal,
                persistent: true,
                confirmAdditionalPersistent: confirmAdditionalPersistent ?? hasExisting,
                profile: profile,
                capabilityTier: capabilityTier
            )
            let created = try await client.createEnvironment(req)
            upsertContainer(created)
            return created
        } catch {
            globalError = error.localizedDescription
            throw error
        }
    }

    @discardableResult
    public func createIsolated(
        name: String? = nil,
        profile: String? = nil,
        capabilityTier: String? = nil
    ) async throws -> ContainerDetail {
        mutationEpoch &+= 1
        creating = true
        globalError = nil
        defer { creating = false }
        do {
            let req = CreateEnvironmentRequest(
                name: name,
                trust: .isolated,
                persistent: false,
                profile: profile,
                capabilityTier: capabilityTier
            )
            let created = try await client.createEnvironment(req)
            upsertContainer(created)
            return created
        } catch {
            globalError = error.localizedDescription
            throw error
        }
    }

    @discardableResult
    public func renameEnvironment(id: String, name: String) async throws -> ContainerDetail {
        let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else {
            throw MochyAPIError.invalidRequest("名称不能为空")
        }
        return try await runEnvOp(id: id, op: .renaming) {
            let updated = try await self.client.renameEnvironment(id: id, name: trimmed)
            self.upsertContainer(updated)
            return updated
        }
    }

    @discardableResult
    public func wake(id: String) async throws -> ContainerDetail {
        try await runEnvOp(id: id, op: .waking) {
            let updated = try await self.client.wake(id: id)
            self.upsertContainer(updated)
            return updated
        }
    }

    @discardableResult
    public func sleep(id: String) async throws -> ContainerDetail {
        try await runEnvOp(id: id, op: .sleeping) {
            let updated = try await self.client.sleep(id: id)
            self.upsertContainer(updated)
            return updated
        }
    }

    @discardableResult
    public func upgradeSpec(
        id: String,
        request: UpgradeEnvironmentSpecRequest
    ) async throws -> ContainerDetail {
        try await runEnvOp(id: id, op: .upgrading) {
            let updated = try await self.client.upgradeSpec(id: id, request: request)
            self.upsertContainer(updated)
            return updated
        }
    }

    public func deleteEnvironment(id: String) async throws {
        try await runEnvOp(id: id, op: .deleting) {
            try await self.client.deleteEnvironment(id: id)
            self.removeContainer(key: id)
        }
    }

    public func resetForScopeChange() {
        loadGeneration &+= 1
        mutationEpoch &+= 1
        filesGeneration &+= 1
        previewLoadGenerations.removeAll()
        previewMutationEpochs.removeAll()
        containers = []
        hostMachine = nil
        pairedMachines = []
        pairingSupported = false
        defaultMachineId = ""
        defaultHostId = ""
        sandboxAvailable = false
        isLoading = false
        creating = false
        globalError = nil
        busyOps.removeAll()
        envErrors.removeAll()
        currentFilesPath = "/"
        parentFilesPath = "/"
        fileEntries = []
        filesNextCursor = ""
        filesTruncated = false
        isFilesLoading = false
        filesError = nil
        previewsByEnv.removeAll()
        previewsLoading.removeAll()
        previewErrors.removeAll()
        revokedPreviewIds.removeAll()
    }

    // MARK: - Private Helpers

    private func runEnvOp<T>(
        id: String,
        op: EnvironmentOperation,
        body: () async throws -> T
    ) async throws -> T {
        mutationEpoch &+= 1
        busyOps[id] = op
        envErrors[id] = nil
        defer { busyOps.removeValue(forKey: id) }
        do {
            return try await body()
        } catch {
            envErrors[id] = error.localizedDescription
            throw error
        }
    }

    private func upsertContainer(_ detail: ContainerDetail) {
        mutationEpoch &+= 1
        if let idx = containers.firstIndex(where: {
            $0.id == detail.id || (detail.worldId != nil && $0.worldId == detail.worldId)
        }) {
            containers[idx] = detail
        } else {
            containers.append(detail)
        }
    }

    private func removeContainer(key: String) {
        mutationEpoch &+= 1
        containers.removeAll { $0.id == key || $0.worldId == key }
    }
}
