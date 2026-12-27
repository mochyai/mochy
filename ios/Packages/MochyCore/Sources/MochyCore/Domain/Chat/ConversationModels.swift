import Foundation

public enum RunOutcomeStatus: String, Codable, Equatable, Hashable, Sendable {
    case running
    case succeeded
    case failed
    case interrupted
    case cancelled
}

public struct ResponderBrief: Codable, Equatable, Hashable, Sendable {
    public var mode: String
    public var model: String
    public var upstream: String?
    public var agentId: String?

    public init(mode: String, model: String, upstream: String? = nil, agentId: String? = nil) {
        self.mode = mode
        self.model = model
        self.upstream = upstream
        self.agentId = agentId
    }

    private enum CodingKeys: String, CodingKey {
        case mode
        case model
        case upstream
        case agentId = "agent_id"
    }
}

public struct RunStopInfo: Codable, Equatable, Hashable, Sendable {
    public var kind: String
    public var channel: String?
    public var providerId: String?
    public var error: String?
    public var at: Date?

    public init(
        kind: String,
        channel: String? = nil,
        providerId: String? = nil,
        error: String? = nil,
        at: Date? = nil
    ) {
        self.kind = kind
        self.channel = channel
        self.providerId = providerId
        self.error = error
        self.at = at
    }

    private enum CodingKeys: String, CodingKey {
        case kind
        case channel
        case providerId = "provider_id"
        case error
        case at
    }
}

public struct RunBrief: Codable, Equatable, Hashable, Sendable {
    public var runId: String
    public var status: RunOutcomeStatus
    public var finalMessageId: Int64
    public var stop: RunStopInfo?

    public init(
        runId: String,
        status: RunOutcomeStatus,
        finalMessageId: Int64 = 0,
        stop: RunStopInfo? = nil
    ) {
        self.runId = runId
        self.status = status
        self.finalMessageId = finalMessageId
        self.stop = stop
    }

    private enum CodingKeys: String, CodingKey {
        case runId = "run_id"
        case status
        case finalMessageId = "final_message_id"
        case stop
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.runId = try c.decodeIfPresent(String.self, forKey: .runId) ?? ""
        let rawStatus = try c.decodeIfPresent(String.self, forKey: .status) ?? "running"
        self.status = RunOutcomeStatus(rawValue: rawStatus) ?? .running
        self.finalMessageId = try c.decodeIfPresent(Int64.self, forKey: .finalMessageId) ?? 0
        self.stop = try c.decodeIfPresent(RunStopInfo.self, forKey: .stop)
    }
}

public struct BranchOrigin: Codable, Equatable, Hashable, Sendable {
    public var kind: String
    public var parentTreeId: String?
    public var parentBranchId: String?
    public var rootTreeId: String?
    public var depth: Int
    public var spawnedByToolCallId: String?
    public var spawnedByAgentId: String?
    public var spawnedByAgentName: String?
    public var task: String?

    public init(
        kind: String,
        parentTreeId: String? = nil,
        parentBranchId: String? = nil,
        rootTreeId: String? = nil,
        depth: Int = 0,
        spawnedByToolCallId: String? = nil,
        spawnedByAgentId: String? = nil,
        spawnedByAgentName: String? = nil,
        task: String? = nil
    ) {
        self.kind = kind
        self.parentTreeId = parentTreeId
        self.parentBranchId = parentBranchId
        self.rootTreeId = rootTreeId
        self.depth = depth
        self.spawnedByToolCallId = spawnedByToolCallId
        self.spawnedByAgentId = spawnedByAgentId
        self.spawnedByAgentName = spawnedByAgentName
        self.task = task
    }

    private enum CodingKeys: String, CodingKey {
        case kind
        case parentTreeId = "parent_tree_id"
        case parentBranchId = "parent_branch_id"
        case rootTreeId = "root_tree_id"
        case depth
        case spawnedByToolCallId = "spawned_by_tool_call_id"
        case spawnedByAgentId = "spawned_by_agent_id"
        case spawnedByAgentName = "spawned_by_agent_name"
        case task
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.kind = try c.decodeIfPresent(String.self, forKey: .kind) ?? ""
        self.parentTreeId = try c.decodeIfPresent(String.self, forKey: .parentTreeId)
        self.parentBranchId = try c.decodeIfPresent(String.self, forKey: .parentBranchId)
        self.rootTreeId = try c.decodeIfPresent(String.self, forKey: .rootTreeId)
        self.depth = try c.decodeIfPresent(Int.self, forKey: .depth) ?? 0
        self.spawnedByToolCallId = try c.decodeIfPresent(String.self, forKey: .spawnedByToolCallId)
        self.spawnedByAgentId = try c.decodeIfPresent(String.self, forKey: .spawnedByAgentId)
        self.spawnedByAgentName = try c.decodeIfPresent(String.self, forKey: .spawnedByAgentName)
        self.task = try c.decodeIfPresent(String.self, forKey: .task)
    }
}

public struct BranchBrief: Codable, Identifiable, Equatable, Hashable, Sendable {
    public var id: String { branchId }
    public var branchId: String
    public var treeId: String
    public var title: String
    public var lastMessage: String
    public var pinned: Bool
    public var createdAt: Date
    public var updatedAt: Date
    public var status: String
    public var responders: [ResponderBrief]
    public var group: String?
    public var isPrimary: Bool
    public var pathEnd: Int64
    public var markedUnread: Bool
    public var running: Bool
    public var hasUnread: Bool
    public var readUpTo: Int64
    public var origin: BranchOrigin?
    public var activeRun: RunBrief?
    public var latestRun: RunBrief?
    public var unreadRuns: [RunBrief]

    public init(
        branchId: String,
        treeId: String,
        title: String = "",
        lastMessage: String = "",
        pinned: Bool = false,
        createdAt: Date = Date(),
        updatedAt: Date = Date(),
        status: String = "idle",
        responders: [ResponderBrief] = [],
        group: String? = nil,
        isPrimary: Bool = false,
        pathEnd: Int64 = 0,
        markedUnread: Bool = false,
        running: Bool = false,
        hasUnread: Bool = false,
        readUpTo: Int64 = 0,
        origin: BranchOrigin? = nil,
        activeRun: RunBrief? = nil,
        latestRun: RunBrief? = nil,
        unreadRuns: [RunBrief] = []
    ) {
        self.branchId = branchId
        self.treeId = treeId
        self.title = title
        self.lastMessage = lastMessage
        self.pinned = pinned
        self.createdAt = createdAt
        self.updatedAt = updatedAt
        self.status = status
        self.responders = responders
        self.group = group
        self.isPrimary = isPrimary
        self.pathEnd = pathEnd
        self.markedUnread = markedUnread
        self.running = running
        self.hasUnread = hasUnread
        self.readUpTo = readUpTo
        self.origin = origin
        self.activeRun = activeRun
        self.latestRun = latestRun
        self.unreadRuns = unreadRuns
    }

    public var displayTitle: String {
        let trimmed = title.trimmingCharacters(in: .whitespacesAndNewlines)
        if !trimmed.isEmpty { return trimmed }
        let msg = lastMessage.trimmingCharacters(in: .whitespacesAndNewlines)
        if !msg.isEmpty { return String(msg.prefix(40)) }
        return "新对话"
    }

    public var isSubagent: Bool {
        origin?.kind == "delegation"
    }

    private enum CodingKeys: String, CodingKey {
        case branchId = "branch_id"
        case treeId = "tree_id"
        case title
        case lastMessage = "last_message"
        case pinned
        case createdAt = "created_at"
        case updatedAt = "updated_at"
        case status
        case responders
        case group
        case isPrimary = "primary"
        case pathEnd = "path_end"
        case markedUnread = "marked_unread"
        case running
        case hasUnread = "has_unread"
        case readUpTo = "read_up_to"
        case origin
        case activeRun = "active_run"
        case latestRun = "latest_run"
        case unreadRuns = "unread_runs"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.branchId = try c.decode(String.self, forKey: .branchId)
        self.treeId = try c.decodeIfPresent(String.self, forKey: .treeId) ?? ""
        self.title = try c.decodeIfPresent(String.self, forKey: .title) ?? ""
        self.lastMessage = try c.decodeIfPresent(String.self, forKey: .lastMessage) ?? ""
        self.pinned = try c.decodeIfPresent(Bool.self, forKey: .pinned) ?? false
        self.createdAt = try c.decodeIfPresent(Date.self, forKey: .createdAt) ?? Date.distantPast
        self.updatedAt = try c.decodeIfPresent(Date.self, forKey: .updatedAt) ?? self.createdAt
        self.status = try c.decodeIfPresent(String.self, forKey: .status) ?? "idle"
        self.responders = try c.decodeIfPresent([ResponderBrief].self, forKey: .responders) ?? []
        self.group = try c.decodeIfPresent(String.self, forKey: .group)
        self.isPrimary = try c.decodeIfPresent(Bool.self, forKey: .isPrimary) ?? false
        self.pathEnd = try c.decodeIfPresent(Int64.self, forKey: .pathEnd) ?? 0
        self.markedUnread = try c.decodeIfPresent(Bool.self, forKey: .markedUnread) ?? false
        self.running = try c.decodeIfPresent(Bool.self, forKey: .running) ?? false
        self.hasUnread = try c.decodeIfPresent(Bool.self, forKey: .hasUnread) ?? false
        self.readUpTo = try c.decodeIfPresent(Int64.self, forKey: .readUpTo) ?? 0
        self.origin = try c.decodeIfPresent(BranchOrigin.self, forKey: .origin)
        self.activeRun = try c.decodeIfPresent(RunBrief.self, forKey: .activeRun)
        self.latestRun = try c.decodeIfPresent(RunBrief.self, forKey: .latestRun)
        self.unreadRuns = try c.decodeIfPresent([RunBrief].self, forKey: .unreadRuns) ?? []
    }
}

public struct ConversationSummary: Codable, Identifiable, Equatable, Hashable, Sendable {
    public var id: String { branchId }
    public var branchId: String
    public var treeId: String
    public var title: String
    public var lastMessage: String
    public var pinned: Bool
    public var createdAt: Date
    public var updatedAt: Date
    public var isRunning: Bool
    public var hasUnread: Bool
    public var markedUnread: Bool
    public var readUpTo: Int64
    public var pathEnd: Int64
    public var responders: [ResponderBrief]
    public var latestRunOutcome: RunOutcomeStatus?
    public var unreadRunOutcome: RunOutcomeStatus?
    public var activeRunId: String?
    public var latestRunStop: RunStopInfo?
    public var isSubagent: Bool
    public var branch: BranchBrief

    public init(branch: BranchBrief, endedRunIDs: Set<String> = []) {
        self.branch = branch
        self.branchId = branch.branchId
        self.treeId = branch.treeId
        self.title = branch.displayTitle
        self.lastMessage = branch.lastMessage
        self.pinned = branch.pinned
        self.createdAt = branch.createdAt
        self.updatedAt = branch.updatedAt
        let activeStillRunning: Bool
        if let active = branch.activeRun, endedRunIDs.contains(active.runId) {
            activeStillRunning = false
        } else {
            activeStillRunning = branch.running
        }
        self.isRunning = activeStillRunning
        self.hasUnread = branch.hasUnread || branch.markedUnread
        self.markedUnread = branch.markedUnread
        self.readUpTo = branch.readUpTo
        self.pathEnd = branch.pathEnd
        self.responders = branch.responders
        self.latestRunOutcome = branch.latestRun?.status
        self.unreadRunOutcome = branch.unreadRuns.last?.status
        self.activeRunId = activeStillRunning ? branch.activeRun?.runId : nil
        self.latestRunStop = branch.latestRun?.stop
        self.isSubagent = branch.isSubagent
    }
}

public struct ActivityTreeEntry: Codable, Equatable, Sendable {
    public var version: Int64
    public var branches: [BranchBrief]

    public init(version: Int64 = 0, branches: [BranchBrief] = []) {
        self.version = version
        self.branches = branches
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.version = try c.decodeIfPresent(Int64.self, forKey: .version) ?? 0
        self.branches = try c.decodeIfPresent([BranchBrief].self, forKey: .branches) ?? []
    }
}

public struct ActivitySnapshotResponse: Codable, Equatable, Sendable {
    public var trees: [String: ActivityTreeEntry]
    public var nextCursor: String?

    public init(trees: [String: ActivityTreeEntry] = [:], nextCursor: String? = nil) {
        self.trees = trees
        self.nextCursor = nextCursor
    }

    private enum CodingKeys: String, CodingKey {
        case trees
        case nextCursor = "next_cursor"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.trees = try c.decodeIfPresent([String: ActivityTreeEntry].self, forKey: .trees) ?? [:]
        self.nextCursor = try c.decodeIfPresent(String.self, forKey: .nextCursor)
    }
}

public struct ActivitySearchResponse: Codable, Equatable, Sendable {
    public var branches: [BranchBrief]

    public init(branches: [BranchBrief] = []) {
        self.branches = branches
    }
}
