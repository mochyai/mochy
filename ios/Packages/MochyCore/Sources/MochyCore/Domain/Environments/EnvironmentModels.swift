import Foundation

public enum EnvironmentKind: String, Codable, Equatable, Hashable, Sendable {
    case container
    case userMachine = "user_machine"
}

public enum EnvironmentTrust: String, Codable, Equatable, Hashable, Sendable {
    case personal
    case isolated
}

public enum EnvironmentLifecycle: String, Codable, Equatable, Hashable, Sendable {
    case persistentWorkspace = "persistent_workspace"
    case ephemeralSandbox = "ephemeral_sandbox"
}

public enum EnvironmentOperation: String, Codable, Equatable, Hashable, Sendable {
    case waking
    case sleeping
    case upgrading
    case renaming
    case deleting
}

public struct ContainerDetail: Codable, Identifiable, Equatable, Hashable, Sendable {
    public var id: String
    public var worldId: String?
    public var kind: String?
    public var lifecycle: String?
    public var trust: String?
    public var tier: String?
    public var persistent: Bool?
    public var isDefault: Bool?
    public var cpuCores: Double?
    public var memoryBytes: Int64?
    public var machinePreview: Bool?
    public var profile: String?
    public var capabilityTier: String?
    public var image: String
    public var state: String
    public var status: String
    public var created: Int64
    public var lastActiveAt: Int64?
    public var stoppedAt: Int64?
    public var reclaimAt: Int64?
    public var idleTimeoutSec: Int64?
    public var idleSleepAt: Int64?
    public var stoppedRetentionSec: Int64?
    public var autoDestroyAt: Int64?
    public var neverAutoDestroy: Bool?
    public var sourceTreeId: String?
    public var sourceBranchId: String?
    public var sourceTitle: String?
    public var startupCmd: String?
    public var availableTiers: [String]?
    public var activeHolds: [String]?
    public var canUpgradeSpec: Bool?
    public var name: String?
    public var os: String?
    public var arch: String?
    public var hostname: String?
    public var workDir: String
    public var networkMode: String
    public var ownerId: String?
    public var treeId: String?

    public init(
        id: String,
        worldId: String? = nil,
        kind: String? = nil,
        lifecycle: String? = nil,
        trust: String? = nil,
        tier: String? = nil,
        persistent: Bool? = nil,
        isDefault: Bool? = nil,
        cpuCores: Double? = nil,
        memoryBytes: Int64? = nil,
        machinePreview: Bool? = nil,
        profile: String? = nil,
        capabilityTier: String? = nil,
        image: String = "",
        state: String = "",
        status: String = "",
        created: Int64 = 0,
        lastActiveAt: Int64? = nil,
        stoppedAt: Int64? = nil,
        reclaimAt: Int64? = nil,
        idleTimeoutSec: Int64? = nil,
        idleSleepAt: Int64? = nil,
        stoppedRetentionSec: Int64? = nil,
        autoDestroyAt: Int64? = nil,
        neverAutoDestroy: Bool? = nil,
        sourceTreeId: String? = nil,
        sourceBranchId: String? = nil,
        sourceTitle: String? = nil,
        startupCmd: String? = nil,
        availableTiers: [String]? = nil,
        activeHolds: [String]? = nil,
        canUpgradeSpec: Bool? = nil,
        name: String? = nil,
        os: String? = nil,
        arch: String? = nil,
        hostname: String? = nil,
        workDir: String = "/",
        networkMode: String = "",
        ownerId: String? = nil,
        treeId: String? = nil
    ) {
        self.id = id
        self.worldId = worldId
        self.kind = kind
        self.lifecycle = lifecycle
        self.trust = trust
        self.tier = tier
        self.persistent = persistent
        self.isDefault = isDefault
        self.cpuCores = cpuCores
        self.memoryBytes = memoryBytes
        self.machinePreview = machinePreview
        self.profile = profile
        self.capabilityTier = capabilityTier
        self.image = image
        self.state = state
        self.status = status
        self.created = created
        self.lastActiveAt = lastActiveAt
        self.stoppedAt = stoppedAt
        self.reclaimAt = reclaimAt
        self.idleTimeoutSec = idleTimeoutSec
        self.idleSleepAt = idleSleepAt
        self.stoppedRetentionSec = stoppedRetentionSec
        self.autoDestroyAt = autoDestroyAt
        self.neverAutoDestroy = neverAutoDestroy
        self.sourceTreeId = sourceTreeId
        self.sourceBranchId = sourceBranchId
        self.sourceTitle = sourceTitle
        self.startupCmd = startupCmd
        self.availableTiers = availableTiers
        self.activeHolds = activeHolds
        self.canUpgradeSpec = canUpgradeSpec
        self.name = name
        self.os = os
        self.arch = arch
        self.hostname = hostname
        self.workDir = workDir
        self.networkMode = networkMode
        self.ownerId = ownerId
        self.treeId = treeId
    }

    public var targetId: String {
        if let worldId, !worldId.isEmpty { return worldId }
        return id
    }

    public var isUserMachine: Bool {
        kind == EnvironmentKind.userMachine.rawValue
    }

    public var isEphemeralSandbox: Bool {
        guard !isUserMachine else { return false }
        if lifecycle == EnvironmentLifecycle.ephemeralSandbox.rawValue { return true }
        if lifecycle == nil {
            return trust == "isolated" || tier == "isolated" || persistent == false
        }
        return false
    }

    public var isPersistentWorkspace: Bool {
        !isUserMachine && !isEphemeralSandbox
    }

    public var isRunning: Bool {
        state == "running"
    }

    public var isStopped: Bool {
        state == "stopped" || state == "exited" || state == "paused"
    }

    public var displayName: String {
        let trimmed = name?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        if !trimmed.isEmpty { return trimmed }
        if isUserMachine {
            let host = hostname?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            return host.isEmpty ? String(id.prefix(8)) : host
        }
        if isEphemeralSandbox {
            let title = sourceTitle?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            return title.isEmpty ? "临时沙箱" : "临时沙箱 · \(title)"
        }
        return isDefault == true ? "工作区" : "工作区 · \(String(id.prefix(6)))"
    }

    private enum CodingKeys: String, CodingKey {
        case id, kind, lifecycle, trust, tier, persistent, profile, image, state, status, created
        case name, os, arch, hostname
        case worldId = "world_id"
        case isDefault = "is_default"
        case cpuCores = "cpu_cores"
        case memoryBytes = "memory_bytes"
        case machinePreview = "machine_preview"
        case capabilityTier = "capability_tier"
        case lastActiveAt = "last_active_at"
        case stoppedAt = "stopped_at"
        case reclaimAt = "reclaim_at"
        case idleTimeoutSec = "idle_timeout_sec"
        case idleSleepAt = "idle_sleep_at"
        case stoppedRetentionSec = "stopped_retention_sec"
        case autoDestroyAt = "auto_destroy_at"
        case neverAutoDestroy = "never_auto_destroy"
        case sourceTreeId = "source_tree_id"
        case sourceBranchId = "source_branch_id"
        case sourceTitle = "source_title"
        case startupCmd = "startup_cmd"
        case availableTiers = "available_tiers"
        case activeHolds = "active_holds"
        case canUpgradeSpec = "can_upgrade_spec"
        case workDir = "work_dir"
        case networkMode = "network_mode"
        case ownerId = "owner_id"
        case treeId = "tree_id"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.id = try c.decode(String.self, forKey: .id)
        self.worldId = try c.decodeIfPresent(String.self, forKey: .worldId)
        self.kind = try c.decodeIfPresent(String.self, forKey: .kind)
        self.lifecycle = try c.decodeIfPresent(String.self, forKey: .lifecycle)
        self.trust = try c.decodeIfPresent(String.self, forKey: .trust)
        self.tier = try c.decodeIfPresent(String.self, forKey: .tier)
        self.persistent = try c.decodeIfPresent(Bool.self, forKey: .persistent)
        self.isDefault = try c.decodeIfPresent(Bool.self, forKey: .isDefault)
        self.cpuCores = try c.decodeIfPresent(Double.self, forKey: .cpuCores)
        self.memoryBytes = try c.decodeIfPresent(Int64.self, forKey: .memoryBytes)
        self.machinePreview = try c.decodeIfPresent(Bool.self, forKey: .machinePreview)
        self.profile = try c.decodeIfPresent(String.self, forKey: .profile)
        self.capabilityTier = try c.decodeIfPresent(String.self, forKey: .capabilityTier)
        self.image = try c.decodeIfPresent(String.self, forKey: .image) ?? ""
        self.state = try c.decodeIfPresent(String.self, forKey: .state) ?? ""
        self.status = try c.decodeIfPresent(String.self, forKey: .status) ?? ""
        self.created = try c.decodeIfPresent(Int64.self, forKey: .created) ?? 0
        self.lastActiveAt = try c.decodeIfPresent(Int64.self, forKey: .lastActiveAt)
        self.stoppedAt = try c.decodeIfPresent(Int64.self, forKey: .stoppedAt)
        self.reclaimAt = try c.decodeIfPresent(Int64.self, forKey: .reclaimAt)
        self.idleTimeoutSec = try c.decodeIfPresent(Int64.self, forKey: .idleTimeoutSec)
        self.idleSleepAt = try c.decodeIfPresent(Int64.self, forKey: .idleSleepAt)
        self.stoppedRetentionSec = try c.decodeIfPresent(Int64.self, forKey: .stoppedRetentionSec)
        self.autoDestroyAt = try c.decodeIfPresent(Int64.self, forKey: .autoDestroyAt)
        self.neverAutoDestroy = try c.decodeIfPresent(Bool.self, forKey: .neverAutoDestroy)
        self.sourceTreeId = try c.decodeIfPresent(String.self, forKey: .sourceTreeId)
        self.sourceBranchId = try c.decodeIfPresent(String.self, forKey: .sourceBranchId)
        self.sourceTitle = try c.decodeIfPresent(String.self, forKey: .sourceTitle)
        self.startupCmd = try c.decodeIfPresent(String.self, forKey: .startupCmd)
        self.availableTiers = try c.decodeIfPresent([String].self, forKey: .availableTiers)
        self.activeHolds = try c.decodeIfPresent([String].self, forKey: .activeHolds)
        self.canUpgradeSpec = try c.decodeIfPresent(Bool.self, forKey: .canUpgradeSpec)
        self.name = try c.decodeIfPresent(String.self, forKey: .name)
        self.os = try c.decodeIfPresent(String.self, forKey: .os)
        self.arch = try c.decodeIfPresent(String.self, forKey: .arch)
        self.hostname = try c.decodeIfPresent(String.self, forKey: .hostname)
        self.workDir = try c.decodeIfPresent(String.self, forKey: .workDir) ?? "/"
        self.networkMode = try c.decodeIfPresent(String.self, forKey: .networkMode) ?? ""
        self.ownerId = try c.decodeIfPresent(String.self, forKey: .ownerId)
        self.treeId = try c.decodeIfPresent(String.self, forKey: .treeId)
    }
}

public enum EnvironmentHoldFormatter {
    private static let labels: [String: String] = [
        "run": "对话运行中",
        "bg_exec": "后台命令",
        "monitor_stream": "流式监控",
        "monitor_clock": "定时监控",
        "terminal": "终端会话",
        "preview_ws": "预览连接",
        "io": "文件/网络传输",
    ]

    public static func label(for hold: String) -> String {
        labels[hold] ?? hold
    }

    public static func formatReasons(_ holds: [String]) -> String {
        var seen: Set<String> = []
        var unique: [String] = []
        for h in holds where seen.insert(h).inserted {
            unique.append(label(for: h))
        }
        return unique.joined(separator: "、")
    }
}

public struct WorldBusyError: LocalizedError, Equatable, Sendable {
    public let message: String
    public let activeHolds: [String]

    public init(message: String, activeHolds: [String]) {
        self.message = message
        self.activeHolds = activeHolds
    }

    public var formattedHoldReasons: String {
        EnvironmentHoldFormatter.formatReasons(activeHolds)
    }

    public var errorDescription: String? {
        let reasons = formattedHoldReasons
        if !reasons.isEmpty {
            return "环境正在使用中（\(reasons)），请结束后再试"
        }
        return message.isEmpty ? "环境正在使用中，请结束后再试" : message
    }
}

public struct CreateEnvironmentRequest: Codable, Equatable, Sendable {
    public var name: String?
    public var trust: EnvironmentTrust?
    public var persistent: Bool?
    public var confirmAdditionalPersistent: Bool?
    public var profile: String?
    public var capabilityTier: String?
    public var image: String?
    public var startupCmd: String?

    public init(
        name: String? = nil,
        trust: EnvironmentTrust? = nil,
        persistent: Bool? = nil,
        confirmAdditionalPersistent: Bool? = nil,
        profile: String? = nil,
        capabilityTier: String? = nil,
        image: String? = nil,
        startupCmd: String? = nil
    ) {
        self.name = name
        self.trust = trust
        self.persistent = persistent
        self.confirmAdditionalPersistent = confirmAdditionalPersistent
        self.profile = profile
        self.capabilityTier = capabilityTier
        self.image = image
        self.startupCmd = startupCmd
    }

    private enum CodingKeys: String, CodingKey {
        case name, trust, persistent, profile, image
        case confirmAdditionalPersistent = "confirm_additional_persistent"
        case capabilityTier = "capability_tier"
        case startupCmd = "startup_cmd"
    }
}

public struct UpgradeEnvironmentSpecRequest: Codable, Equatable, Sendable {
    public var profile: String?
    public var capabilityTier: String?
    public var image: String?
    public var startupCmd: String?

    public init(
        profile: String? = nil,
        capabilityTier: String? = nil,
        image: String? = nil,
        startupCmd: String? = nil
    ) {
        self.profile = profile
        self.capabilityTier = capabilityTier
        self.image = image
        self.startupCmd = startupCmd
    }

    private enum CodingKeys: String, CodingKey {
        case profile, image
        case capabilityTier = "capability_tier"
        case startupCmd = "startup_cmd"
    }
}
