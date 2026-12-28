import Foundation
import MochyCore

/// Branch environment mount/focus/lock projections and mutations for `SessionPanelController`
/// (`CAP-01`, `PNL-03`, `PNL-04`).
@MainActor
extension SessionPanelController {
    func isEnvLocked(branchId: String?) -> Bool {
        if branchId != nil, let env = branchEnv {
            return env.envLocked
        }
        return draftEnvLocked
    }

    func choosesMount(environments env: EnvironmentsStore, capabilities caps: CapabilitiesStore) -> Bool {
        let machineCount = env.computers.count
        let hasSandbox = env.sandboxAvailable || !caps.sandboxes.isEmpty
        if hasSandbox {
            return machineCount > 0 || env.persistentWorkspaces.count > 1
        }
        return machineCount > 1
    }

    func mountedMachineIds(environments envStore: EnvironmentsStore, branchId: String?) -> [String] {
        if branchId != nil, let env = branchEnv {
            return env.mounts.map(\.machineId)
        }
        return effectiveDraftMachineIds(environments: envStore)
    }

    func mountedWorlds(environments envStore: EnvironmentsStore, branchId: String?) -> [BranchWorldMount] {
        if branchId == nil {
            return effectiveDraftWorlds(environments: envStore)
        }
        return (branchEnv?.mountedWorlds ?? []).map { w in
            if let name = w.name, !name.isEmpty { return w }
            let resolved = envStore.persistentWorkspaces.first(where: { $0.targetId == w.worldId })?.displayName
            return BranchWorldMount(worldId: w.worldId, name: resolved, lifecycle: w.lifecycle)
        }
    }

    func focusMachineId(environments envStore: EnvironmentsStore, branchId: String?) -> String? {
        if branchId != nil, let env = branchEnv {
            if env.focus?.kind == "machine", let mid = env.focus?.machineId, !mid.isEmpty {
                return mid
            }
            return nil
        }
        if case .machine(let mid) = effectiveDraftFocus(environments: envStore), !mid.isEmpty {
            return mid
        }
        return nil
    }

    func focusWorldId(environments envStore: EnvironmentsStore, branchId: String?) -> String? {
        if branchId != nil, let env = branchEnv {
            if env.focus?.kind == "sandbox", let wid = env.focus?.worldId, !wid.isEmpty {
                return wid
            }
            return nil
        }
        if case .sandbox(let wid) = effectiveDraftFocus(environments: envStore), !wid.isEmpty {
            return wid
        }
        return nil
    }

    func hasActiveSessionFocus(
        environments envStore: EnvironmentsStore,
        capabilities caps: CapabilitiesStore,
        branchId: String?
    ) -> Bool {
        BranchEnvironmentFocus.hasActiveFocus(
            mountedMachineIds: mountedMachineIds(environments: envStore, branchId: branchId),
            mountedWorlds: mountedWorlds(environments: envStore, branchId: branchId),
            focusMachineId: focusMachineId(environments: envStore, branchId: branchId),
            focusWorldId: focusWorldId(environments: envStore, branchId: branchId),
            hasSandbox: envStore.sandboxAvailable || !caps.sandboxes.isEmpty
        )
    }

    func mountedComputerBadge(
        environments: EnvironmentsStore,
        capabilities: CapabilitiesStore,
        branchId: String?
    ) -> SessionMountedBadge? {
        guard choosesMount(environments: environments, capabilities: capabilities) else { return nil }
        guard let targetId = focusMachineId(environments: environments, branchId: branchId) else {
            return nil
        }
        let computers = environments.computers
        if let m = computers.first(where: { $0.id == targetId }) {
            let name = m.name.isEmpty ? m.hostname : m.name
            return SessionMountedBadge(id: m.id, name: name.isEmpty ? m.id : name, online: m.online)
        }
        return SessionMountedBadge(id: targetId, name: targetId, online: true)
    }

    func focusLabel(environments: EnvironmentsStore, branchId: String?) -> String {
        let locked = isEnvLocked(branchId: branchId)
        let computers = environments.computers
        if let mid = focusMachineId(environments: environments, branchId: branchId) {
            if let m = computers.first(where: { $0.id == mid }) {
                let name = m.name.isEmpty ? m.hostname : m.name
                return name.isEmpty ? mid : name
            }
            return mid
        }
        if let wid = focusWorldId(environments: environments, branchId: branchId) {
            if let w = mountedWorlds(environments: environments, branchId: branchId).first(where: { $0.worldId == wid }) {
                if let name = w.name, !name.isEmpty { return name }
                return w.lifecycle == "ephemeral_sandbox" ? "独立沙箱" : "工作区"
            }
            if let name = branchEnv?.focus?.name, !name.isEmpty { return name }
            if let ws = environments.persistentWorkspaces.first(where: { $0.targetId == wid }) {
                return ws.displayName
            }
        }
        return locked ? "独立沙箱" : "工作区"
    }

    func mountedCount(
        environments: EnvironmentsStore,
        capabilities: CapabilitiesStore,
        branchId: String?
    ) -> Int {
        let machinesCount = mountedMachineIds(environments: environments, branchId: branchId).count
        let worldsCount = mountedWorlds(environments: environments, branchId: branchId).count
        let hasBaseSandbox = (environments.sandboxAvailable || !capabilities.sandboxes.isEmpty)
            && worldsCount == 0
        return machinesCount + worldsCount + (hasBaseSandbox ? 1 : 0)
    }

    func envTileNote(environments env: EnvironmentsStore, capabilities: CapabilitiesStore) -> String? {
        guard envLoaded else { return nil }
        if choosesMount(environments: env, capabilities: capabilities) { return nil }
        if !env.defaultHostId.isEmpty { return "仅本机" }
        if !env.pairedMachines.isEmpty { return "仅一台设备" }
        let hasSandbox = env.sandboxAvailable || !capabilities.sandboxes.isEmpty
        return hasSandbox ? "仅工作区" : "没有设备"
    }

    func presetLockActive(responder: ResponderStore, admin: SettingsAdminStore) -> Bool {
        guard let presetId = responder.selectedPresetId,
              let managed = admin.agents.first(where: { $0.id == presetId }) else {
            return false
        }
        return managed.envPolicy == .isolated
    }

    func lockUnavailableNotice(
        responder: ResponderStore,
        admin: SettingsAdminStore,
        capabilities: CapabilitiesStore,
        branchId: String?
    ) -> Bool {
        presetLockActive(responder: responder, admin: admin)
            && branchId == nil
            && capabilities.loaded
            && capabilities.sandboxes.isEmpty
    }

    func canToggleLock(
        responder: ResponderStore,
        capabilities: CapabilitiesStore,
        branchId: String?
    ) -> Bool {
        if responder.mode == .chat { return false }
        if branchId == nil {
            return !capabilities.sandboxes.isEmpty || isEnvLocked(branchId: nil)
        }
        return true
    }

    func mountedEnvRows(
        environments env: EnvironmentsStore,
        capabilities: CapabilitiesStore,
        branchId: String?
    ) -> [SessionMountedEnvRow] {
        let locked = isEnvLocked(branchId: branchId)
        let focusMachine = focusMachineId(environments: env, branchId: branchId)
        let focusWorld = focusWorldId(environments: env, branchId: branchId)
        var rows: [SessionMountedEnvRow] = []

        for id in mountedMachineIds(environments: env, branchId: branchId) {
            let isHost = id == env.defaultHostId || id == env.hostMachine?.id
            let record = env.computers.first(where: { $0.id == id })
            let name = record.map { $0.name.isEmpty ? $0.hostname : $0.name } ?? id
            let subtitle: String
            if isHost {
                subtitle = "本机"
            } else if let record {
                let status = record.online ? "在线" : "离线"
                let platform = [record.os, record.arch].filter { !$0.isEmpty }.joined(separator: "/")
                subtitle = platform.isEmpty ? status : "\(status) · \(platform)"
            } else {
                subtitle = "个人电脑"
            }
            rows.append(
                SessionMountedEnvRow(
                    key: "machine:\(id)",
                    kind: .machine,
                    targetId: id,
                    name: name.isEmpty ? id : name,
                    subtitle: subtitle,
                    online: record?.online ?? true,
                    focused: focusMachine == id,
                    removable: true
                )
            )
        }

        let worlds = mountedWorlds(environments: env, branchId: branchId)
        for world in worlds {
            let isEphemeral = world.lifecycle == "ephemeral_sandbox"
            let name = (world.name?.isEmpty == false) ? world.name! : (isEphemeral ? "独立沙箱" : "工作区")
            rows.append(
                SessionMountedEnvRow(
                    key: "world:\(world.worldId)",
                    kind: .world,
                    targetId: world.worldId,
                    name: name,
                    subtitle: isEphemeral ? "临时环境" : "虚拟环境",
                    online: nil,
                    focused: focusMachine == nil && focusWorld == world.worldId,
                    removable: true
                )
            )
        }

        let hasSandbox = env.sandboxAvailable || !capabilities.sandboxes.isEmpty
        if hasSandbox && worlds.isEmpty {
            rows.append(
                SessionMountedEnvRow(
                    key: "base_sandbox",
                    kind: .baseSandbox,
                    targetId: "",
                    name: locked ? "独立沙箱" : "工作区",
                    subtitle: locked ? "临时环境" : "云端虚拟环境",
                    online: nil,
                    focused: focusMachine == nil && focusWorld == nil,
                    removable: false
                )
            )
        }
        return rows
    }

    func addableEnvRows(environments env: EnvironmentsStore, branchId: String?) -> [SessionAddableEnvRow] {
        let mountedMachines = Set(mountedMachineIds(environments: env, branchId: branchId))
        let mountedWorldSet = Set(mountedWorlds(environments: env, branchId: branchId).map(\.worldId))
        var rows: [SessionAddableEnvRow] = []

        if let host = env.hostMachine, !mountedMachines.contains(host.id) {
            rows.append(
                SessionAddableEnvRow(
                    key: "add:\(host.id)",
                    kind: .machine,
                    targetId: host.id,
                    name: host.name.isEmpty ? "本机" : host.name,
                    subtitle: "运行 Mochy 的这台电脑",
                    online: true
                )
            )
        }
        for m in env.pairedMachines where !mountedMachines.contains(m.id) && m.id != env.hostMachine?.id {
            let status = m.online ? "在线" : "离线"
            let platform = [m.os, m.arch].filter { !$0.isEmpty }.joined(separator: "/")
            rows.append(
                SessionAddableEnvRow(
                    key: "add:\(m.id)",
                    kind: .machine,
                    targetId: m.id,
                    name: m.name.isEmpty ? m.hostname : m.name,
                    subtitle: platform.isEmpty ? status : "\(status) · \(platform)",
                    online: m.online
                )
            )
        }
        for ws in env.persistentWorkspaces {
            let wid = ws.targetId
            guard !wid.isEmpty, !mountedWorldSet.contains(wid) else { continue }
            rows.append(
                SessionAddableEnvRow(
                    key: "add:world:\(wid)",
                    kind: .world,
                    targetId: wid,
                    name: ws.displayName,
                    subtitle: ws.isDefault == true ? "默认虚拟环境" : "虚拟环境",
                    online: true
                )
            )
        }
        return rows
    }
}
