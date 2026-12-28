import Foundation
import MochyCore

/// New-conversation draft multi-mount/single-focus state and live AI focus tracking for `SessionPanelController`.
@MainActor
extension SessionPanelController {
    func resetDraftEnvironment() {
        draftMountedMachineIds = []
        draftMountedWorldIds = []
        draftUnmountedMachineIds = []
        draftFocus = .none
        draftEnvCustomized = false
        draftEnvLocked = false
        hasUserToggledDraftLock = false
    }

    func effectiveDraftMachineIds(environments envStore: EnvironmentsStore) -> [String] {
        if draftEnvCustomized { return draftMountedMachineIds }
        if draftEnvLocked { return [] }
        let def = envStore.defaultMachineId
        return def.isEmpty ? [] : [def]
    }

    func effectiveDraftWorlds(environments envStore: EnvironmentsStore) -> [BranchWorldMount] {
        guard draftEnvCustomized else { return [] }
        return draftMountedWorldIds.map { wid in
            let ws = envStore.persistentWorkspaces.first(where: { $0.targetId == wid })
            return BranchWorldMount(
                worldId: wid,
                name: ws?.displayName,
                lifecycle: "persistent_workspace"
            )
        }
    }

    func effectiveDraftFocus(environments envStore: EnvironmentsStore) -> BranchFocusRequest {
        if draftEnvCustomized { return draftFocus }
        if draftEnvLocked { return .none }
        let def = envStore.defaultMachineId
        guard !def.isEmpty else { return .none }
        let defOnline = envStore.computers.first(where: { $0.id == def })?.online ?? true
        return defOnline ? .machine(def) : .none
    }

    private func materializeDraftEnvironment(environments envStore: EnvironmentsStore) {
        guard !draftEnvCustomized else { return }
        draftMountedMachineIds = effectiveDraftMachineIds(environments: envStore)
        draftMountedWorldIds = []
        draftUnmountedMachineIds = []
        draftFocus = effectiveDraftFocus(environments: envStore)
        draftEnvCustomized = true
    }

    func mountDraftAddable(
        _ row: SessionAddableEnvRow,
        environments envStore: EnvironmentsStore,
        capabilities caps: CapabilitiesStore
    ) {
        materializeDraftEnvironment(environments: envStore)
        let hadFocus = hasActiveSessionFocus(environments: envStore, capabilities: caps, branchId: nil)
        switch row.kind {
        case .machine:
            if !draftMountedMachineIds.contains(row.targetId) {
                draftMountedMachineIds.append(row.targetId)
            }
            draftUnmountedMachineIds.removeAll { $0 == row.targetId }
            if !hadFocus && row.online {
                draftFocus = .machine(row.targetId)
            }
        case .world:
            let replacingBaseSandbox = draftMountedWorldIds.isEmpty && isImplicitBaseSandboxFocus(draftFocus)
            if !draftMountedWorldIds.contains(row.targetId) {
                draftMountedWorldIds.append(row.targetId)
            }
            if !hadFocus || replacingBaseSandbox {
                draftFocus = .sandbox(worldId: row.targetId)
            }
        }
    }

    func removeDraftRow(_ row: SessionMountedEnvRow, environments envStore: EnvironmentsStore) {
        materializeDraftEnvironment(environments: envStore)
        switch row.kind {
        case .machine:
            draftMountedMachineIds.removeAll { $0 == row.targetId }
            if !draftUnmountedMachineIds.contains(row.targetId) {
                draftUnmountedMachineIds.append(row.targetId)
            }
            if case .machine(let mid) = draftFocus, mid == row.targetId {
                draftFocus = fallbackDraftFocus(environments: envStore)
            }
        case .world:
            draftMountedWorldIds.removeAll { $0 == row.targetId }
            if case .sandbox(let wid) = draftFocus, wid == row.targetId {
                draftFocus = fallbackDraftFocus(environments: envStore)
            }
        case .baseSandbox:
            return
        }
    }

    func focusDraftRow(_ row: SessionMountedEnvRow, environments envStore: EnvironmentsStore) {
        materializeDraftEnvironment(environments: envStore)
        switch row.kind {
        case .machine:
            guard draftMountedMachineIds.contains(row.targetId) else { return }
            draftFocus = .machine(row.targetId)
        case .world:
            draftFocus = .sandbox(worldId: row.targetId)
        case .baseSandbox:
            draftFocus = .none
        }
    }

    private func isImplicitBaseSandboxFocus(_ focus: BranchFocusRequest) -> Bool {
        switch focus {
        case .none: return true
        case .sandbox(let wid): return wid.isEmpty
        case .machine: return false
        }
    }

    private func fallbackDraftFocus(environments envStore: EnvironmentsStore) -> BranchFocusRequest {
        if let firstOnline = draftMountedMachineIds.first(where: { mid in
            envStore.computers.first(where: { $0.id == mid })?.online ?? true
        }) {
            return .machine(firstOnline)
        }
        if let firstWorld = draftMountedWorldIds.first { return .sandbox(worldId: firstWorld) }
        return .none
    }

    func pendingInitialEnvironment(
        environments envStore: EnvironmentsStore
    ) -> InitialBranchEnvironmentRequest? {
        if !draftEnvCustomized {
            if draftEnvLocked { return nil }
            let def = envStore.defaultMachineId
            guard !def.isEmpty else { return nil }
            let defOnline = envStore.computers.first(where: { $0.id == def })?.online ?? true
            return InitialBranchEnvironmentRequest(
                machineIds: [def],
                focus: defOnline ? InitialBranchFocusRequest(kind: "machine", machineId: def) : InitialBranchFocusRequest(kind: "none")
            )
        }
        let focusReq: InitialBranchFocusRequest
        switch draftFocus {
        case .machine(let mid) where draftMountedMachineIds.contains(mid):
            focusReq = InitialBranchFocusRequest(kind: "machine", machineId: mid)
        case .sandbox(let wid) where !wid.isEmpty:
            focusReq = InitialBranchFocusRequest(kind: "sandbox", worldId: wid)
        default:
            focusReq = InitialBranchFocusRequest(kind: "none")
        }
        return InitialBranchEnvironmentRequest(
            machineIds: draftMountedMachineIds.isEmpty ? nil : draftMountedMachineIds,
            worldIds: draftMountedWorldIds.isEmpty ? nil : draftMountedWorldIds,
            unmountedMachineIds: draftUnmountedMachineIds.isEmpty ? nil : draftUnmountedMachineIds,
            focus: focusReq
        )
    }

    func commitDraftEnvironment(
        branchId: String,
        treeId: String,
        environments envStore: EnvironmentsStore,
        initialEnv: InitialBranchEnvironmentRequest?,
        locked: Bool
    ) {
        let machineMounts = (initialEnv?.machineIds ?? []).map { BranchEnvironmentMount(machineId: $0) }
        let worldMounts = (initialEnv?.worldIds ?? []).map { wid in
            let ws = envStore.persistentWorkspaces.first(where: { $0.targetId == wid })
            return BranchWorldMount(worldId: wid, name: ws?.displayName, lifecycle: "persistent_workspace")
        }
        let committedFocus: BranchEnvironmentFocus
        if let f = initialEnv?.focus {
            let worldName = f.worldId.flatMap { wid in
                envStore.persistentWorkspaces.first(where: { $0.targetId == wid })?.displayName
            }
            committedFocus = BranchEnvironmentFocus(
                kind: f.kind,
                machineId: f.machineId,
                environmentId: f.machineId ?? f.worldId,
                worldId: f.worldId,
                name: worldName
            )
        } else {
            committedFocus = BranchEnvironmentFocus(kind: "none")
        }
        envStateGeneration &+= 1
        lastLoadedBranchId = branchId
        branchEnv = BranchEnvironmentState(
            branchId: branchId,
            treeId: treeId,
            trust: locked ? .isolated : .personal,
            envLocked: locked,
            focus: committedFocus,
            mounts: machineMounts,
            mountedWorlds: worldMounts,
            unmountedMachines: initialEnv?.unmountedMachineIds ?? []
        )
        resetDraftEnvironment()
    }

    func applyLiveEnvironmentFocus(
        _ focus: StreamEnvironmentFocus?,
        branchId: String?,
        chat: ChatSessionStore,
        environments envStore: EnvironmentsStore
    ) {
        guard let branchId, !branchId.isEmpty, let focus else { return }
        envStateGeneration &+= 1
        var state = branchEnv ?? BranchEnvironmentState(branchId: branchId)
        switch focus {
        case .machine(let mid):
            if !state.mounts.contains(where: { $0.machineId == mid }) {
                state.mounts.append(BranchEnvironmentMount(machineId: mid))
            }
            state.unmountedMachines.removeAll { $0 == mid }
            state.focus = BranchEnvironmentFocus(kind: "machine", machineId: mid, environmentId: mid)
            branchEnv = state
        case .sandbox(let worldId, let name):
            let resolvedName = name
                ?? envStore.persistentWorkspaces.first(where: { $0.targetId == worldId })?.displayName
            let hadWorld = state.mountedWorlds.contains(where: { $0.worldId == worldId })
            if hadWorld {
                if let resolvedName, !resolvedName.isEmpty {
                    state.mountedWorlds = state.mountedWorlds.map { w in
                        w.worldId == worldId ? BranchWorldMount(worldId: w.worldId, name: resolvedName, lifecycle: w.lifecycle) : w
                    }
                }
            } else if !worldId.isEmpty {
                let isPersistent = envStore.persistentWorkspaces.contains(where: { $0.targetId == worldId })
                state.mountedWorlds.append(
                    BranchWorldMount(
                        worldId: worldId,
                        name: resolvedName,
                        lifecycle: isPersistent ? "persistent_workspace" : nil
                    )
                )
            }
            state.focus = BranchEnvironmentFocus(
                kind: "sandbox",
                environmentId: worldId,
                worldId: worldId,
                name: resolvedName
            )
            branchEnv = state
            if !worldId.isEmpty && !hadWorld {
                let genAtStart = envStateGeneration
                Task { [weak self] in
                    guard let self else { return }
                    do {
                        let refreshed = try await chat.fetchBranchEnvironment(branchId: branchId)
                        if chat.activeBranchId == branchId && self.envStateGeneration == genAtStart {
                            self.branchEnv = refreshed
                        }
                    } catch {
                        if !(error is CancellationError) {
                            Self.logger.debug("Failed to refresh branch environment after live focus: \(error.localizedDescription)")
                        }
                    }
                }
            }
        }
    }

    // MARK: - Environment Mutations

    func toggleLock(
        chat: ChatSessionStore,
        responder: ResponderStore,
        capabilities: CapabilitiesStore,
        branchId: String?
    ) async {
        guard !lockBusy,
              canToggleLock(responder: responder, capabilities: capabilities, branchId: branchId) else {
            return
        }
        let next = !isEnvLocked(branchId: branchId)
        if branchId == nil {
            hasUserToggledDraftLock = true
            draftEnvLocked = next
            return
        }
        guard let branchId else { return }
        lockBusy = true
        mountError = nil
        envStateGeneration &+= 1
        let genAtStart = envStateGeneration
        defer { lockBusy = false }
        do {
            let updated: BranchEnvironmentState
            if let direct = try await chat.setBranchEnvironmentLock(next, branchId: branchId) {
                updated = direct
            } else {
                updated = try await chat.fetchBranchEnvironment(branchId: branchId)
            }
            if envStateGeneration == genAtStart { branchEnv = updated }
        } catch {
            mountError = error.localizedDescription
        }
    }

    func focusRow(
        _ row: SessionMountedEnvRow,
        chat: ChatSessionStore,
        environments: EnvironmentsStore,
        branchId: String?
    ) async {
        guard !mountBusy, !row.focused else { return }
        if row.kind == .machine && row.online == false { return }
        mountBusy = true
        mountError = nil
        defer { mountBusy = false }
        do {
            if let branchId {
                envStateGeneration &+= 1
                let genAtStart = envStateGeneration
                let req: BranchFocusRequest = switch row.kind {
                case .machine: .machine(row.targetId)
                case .world: .sandbox(worldId: row.targetId)
                case .baseSandbox: .none
                }
                let updated = try await chat.focusBranchEnvironment(req, branchId: branchId)
                if envStateGeneration == genAtStart { branchEnv = updated }
            } else {
                focusDraftRow(row, environments: environments)
            }
        } catch {
            mountError = error.localizedDescription
        }
    }

    func removeRow(
        _ row: SessionMountedEnvRow,
        chat: ChatSessionStore,
        environments: EnvironmentsStore,
        branchId: String?
    ) async {
        guard !mountBusy, row.removable else { return }
        mountBusy = true
        mountError = nil
        defer { mountBusy = false }
        do {
            if let branchId {
                envStateGeneration &+= 1
                let genAtStart = envStateGeneration
                let updated: BranchEnvironmentState
                switch row.kind {
                case .machine:
                    updated = try await chat.unmountMachine(row.targetId, branchId: branchId)
                case .world:
                    updated = try await chat.unmountWorld(row.targetId, branchId: branchId)
                case .baseSandbox:
                    return
                }
                if envStateGeneration == genAtStart { branchEnv = updated }
            } else {
                removeDraftRow(row, environments: environments)
            }
        } catch {
            mountError = error.localizedDescription
        }
    }

    func mountAddable(
        _ row: SessionAddableEnvRow,
        chat: ChatSessionStore,
        environments: EnvironmentsStore,
        capabilities: CapabilitiesStore,
        branchId: String?
    ) async {
        guard !mountBusy else { return }
        mountBusy = true
        mountError = nil
        defer { mountBusy = false }
        do {
            if let branchId {
                envStateGeneration &+= 1
                let genAtStart = envStateGeneration
                switch row.kind {
                case .machine:
                    let mounted = try await chat.mountMachine(row.targetId, branchId: branchId)
                    guard envStateGeneration == genAtStart else { return }
                    branchEnv = mounted
                    let hasFocusAfter = hasActiveSessionFocus(environments: environments, capabilities: capabilities, branchId: branchId)
                    if !hasFocusAfter && row.online {
                        let focused = try await chat.focusBranchEnvironment(.machine(row.targetId), branchId: branchId)
                        if envStateGeneration == genAtStart { branchEnv = focused }
                    }
                case .world:
                    let mounted = try await chat.mountWorld(row.targetId, branchId: branchId)
                    guard envStateGeneration == genAtStart else { return }
                    let replacingBaseSandbox = mounted.mountedWorlds.count == 1
                        && mounted.mountedWorlds.first?.worldId == row.targetId
                        && (mounted.focus?.machineId ?? "").isEmpty
                        && (mounted.focus?.worldId ?? "").isEmpty
                    branchEnv = mounted
                    let hasFocusAfter = hasActiveSessionFocus(environments: environments, capabilities: capabilities, branchId: branchId)
                    if !hasFocusAfter || replacingBaseSandbox {
                        let focused = try await chat.focusBranchEnvironment(.sandbox(worldId: row.targetId), branchId: branchId)
                        if envStateGeneration == genAtStart { branchEnv = focused }
                    }
                }
            } else {
                mountDraftAddable(row, environments: environments, capabilities: capabilities)
            }
        } catch {
            mountError = error.localizedDescription
        }
    }
}
