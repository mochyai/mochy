import Foundation

// MARK: - Branch Environment Mounts, Focus & Lock

public enum BranchEnvironmentTrust: String, Codable, Equatable, Hashable, Sendable {
    case personal
    case isolated
}

public struct BranchEnvironmentMount: Codable, Equatable, Hashable, Sendable {
    public var machineId: String
    public var attachedAt: Date?

    public init(machineId: String, attachedAt: Date? = nil) {
        self.machineId = machineId
        self.attachedAt = attachedAt
    }

    private enum CodingKeys: String, CodingKey {
        case machineId = "machine_id"
        case attachedAt = "attached_at"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.machineId = try c.decodeIfPresent(String.self, forKey: .machineId) ?? ""
        if let raw = try c.decodeIfPresent(String.self, forKey: .attachedAt), !raw.isEmpty {
            self.attachedAt = MochyJSON.parseISO8601(raw)
        } else {
            self.attachedAt = nil
        }
    }
}

public struct BranchWorldMount: Codable, Equatable, Hashable, Sendable {
    public var worldId: String
    public var name: String?
    public var lifecycle: String? // "persistent_workspace" | "ephemeral_sandbox"

    public init(worldId: String, name: String? = nil, lifecycle: String? = nil) {
        self.worldId = worldId
        self.name = name
        self.lifecycle = lifecycle
    }

    private enum CodingKeys: String, CodingKey {
        case worldId = "world_id"
        case name
        case lifecycle
    }

    public init(from decoder: Decoder) throws {
        do {
            let single = try decoder.singleValueContainer()
            let worldId = try single.decode(String.self)
            self.worldId = worldId
            self.name = nil
            self.lifecycle = nil
            return
        } catch {
            // Fall through to keyed object decoding when mount is an object rather than a bare ID string.
        }
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.worldId = try c.decodeIfPresent(String.self, forKey: .worldId) ?? ""
        self.name = try c.decodeIfPresent(String.self, forKey: .name)
        self.lifecycle = try c.decodeIfPresent(String.self, forKey: .lifecycle)
    }
}

public struct BranchEnvironmentFocus: Codable, Equatable, Hashable, Sendable {
    public var kind: String? // "none" | "machine" | "sandbox"
    public var machineId: String?
    public var environmentId: String?
    public var worldId: String?
    public var name: String?

    public init(
        kind: String? = nil,
        machineId: String? = nil,
        environmentId: String? = nil,
        worldId: String? = nil,
        name: String? = nil
    ) {
        self.kind = kind
        self.machineId = machineId
        self.environmentId = environmentId
        self.worldId = worldId
        self.name = name
    }

    private enum CodingKeys: String, CodingKey {
        case kind
        case machineId = "machine_id"
        case environmentId = "environment_id"
        case worldId = "world_id"
        case name
    }
}

public struct BranchEnvironmentState: Codable, Equatable, Hashable, Sendable {
    public var branchId: String
    public var treeId: String
    public var trust: BranchEnvironmentTrust?
    public var envLocked: Bool
    public var focus: BranchEnvironmentFocus?
    public var mounts: [BranchEnvironmentMount]
    public var mountedWorlds: [BranchWorldMount]
    public var unmountedMachines: [String]

    public init(
        branchId: String,
        treeId: String = "",
        trust: BranchEnvironmentTrust? = nil,
        envLocked: Bool = false,
        focus: BranchEnvironmentFocus? = nil,
        mounts: [BranchEnvironmentMount] = [],
        mountedWorlds: [BranchWorldMount] = [],
        unmountedMachines: [String] = []
    ) {
        self.branchId = branchId
        self.treeId = treeId
        self.trust = trust
        self.envLocked = envLocked
        self.focus = focus
        self.mounts = mounts
        self.mountedWorlds = mountedWorlds
        self.unmountedMachines = unmountedMachines
    }

    private enum CodingKeys: String, CodingKey {
        case branchId = "branch_id"
        case treeId = "tree_id"
        case trust
        case envLocked = "env_locked"
        case focus
        case mounts
        case mountedWorlds = "mounted_worlds"
        case unmountedMachines = "unmounted_machines"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.branchId = try c.decodeIfPresent(String.self, forKey: .branchId) ?? ""
        self.treeId = try c.decodeIfPresent(String.self, forKey: .treeId) ?? ""
        if let rawTrust = try c.decodeIfPresent(String.self, forKey: .trust) {
            self.trust = BranchEnvironmentTrust(rawValue: rawTrust)
        } else {
            self.trust = nil
        }
        self.envLocked = try c.decodeIfPresent(Bool.self, forKey: .envLocked) ?? false
        self.focus = try c.decodeIfPresent(BranchEnvironmentFocus.self, forKey: .focus)
        self.mounts = try c.decodeIfPresent([BranchEnvironmentMount].self, forKey: .mounts) ?? []
        self.mountedWorlds = try c.decodeIfPresent([BranchWorldMount].self, forKey: .mountedWorlds) ?? []
        self.unmountedMachines = try c.decodeIfPresent([String].self, forKey: .unmountedMachines) ?? []
    }
}

public enum BranchFocusRequest: Equatable, Hashable, Sendable {
    case none
    case machine(String)
    case sandbox(worldId: String)
}

public struct InitialBranchFocusRequest: Encodable, Equatable, Hashable, Sendable {
    public var kind: String
    public var machineId: String?
    public var worldId: String?

    public init(kind: String, machineId: String? = nil, worldId: String? = nil) {
        self.kind = kind
        self.machineId = machineId
        self.worldId = worldId
    }

    private enum CodingKeys: String, CodingKey {
        case kind
        case machineId = "machine_id"
        case worldId = "world_id"
    }
}

public struct InitialBranchEnvironmentRequest: Encodable, Equatable, Hashable, Sendable {
    public var machineIds: [String]?
    public var worldIds: [String]?
    public var unmountedMachineIds: [String]?
    public var focus: InitialBranchFocusRequest?

    public init(
        machineIds: [String]? = nil,
        worldIds: [String]? = nil,
        unmountedMachineIds: [String]? = nil,
        focus: InitialBranchFocusRequest? = nil
    ) {
        self.machineIds = machineIds
        self.worldIds = worldIds
        self.unmountedMachineIds = unmountedMachineIds
        self.focus = focus
    }

    private enum CodingKeys: String, CodingKey {
        case machineIds = "machine_ids"
        case worldIds = "world_ids"
        case unmountedMachineIds = "unmounted_machine_ids"
        case focus
    }
}

public enum StreamEnvironmentFocus: Equatable, Hashable, Sendable {
    case machine(String)
    case sandbox(worldId: String, name: String?)

    public static func parseToolResult(toolName: String, resultText: String) -> StreamEnvironmentFocus? {
        let normalized = toolName
            .components(separatedBy: .whitespacesAndNewlines)
            .joined()
            .lowercased()
        guard normalized == "environment" || normalized == "use_environment" else { return nil }
        let rawObj: Any
        do {
            rawObj = try JSONSerialization.jsonObject(with: Data(resultText.utf8))
        } catch {
            return nil
        }
        guard let dict = rawObj as? [String: Any],
              dict["error"] == nil,
              let envId = (dict["environment_id"] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines),
              !envId.isEmpty,
              let info = dict["info"] as? [String: Any] else {
            return nil
        }
        let infoType = info["type"] as? String ?? ""
        if infoType == "user_machine" {
            return .machine(envId)
        }
        let meta = info["meta"] as? [String: Any]
        let rawName = (meta?["name"] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines)
        return .sandbox(worldId: envId, name: (rawName?.isEmpty == false) ? rawName : nil)
    }
}

public extension BranchEnvironmentFocus {
    static func hasActiveFocus(
        mountedMachineIds: [String],
        mountedWorlds: [BranchWorldMount],
        focusMachineId: String?,
        focusWorldId: String?,
        hasSandbox: Bool
    ) -> Bool {
        if let mid = focusMachineId, !mid.isEmpty, mountedMachineIds.contains(mid) {
            return true
        }
        if let wid = focusWorldId, !wid.isEmpty {
            return true
        }
        return hasSandbox && mountedWorlds.isEmpty
    }
}
