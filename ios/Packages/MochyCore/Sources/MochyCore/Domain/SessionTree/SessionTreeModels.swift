import Foundation

// MARK: - Branch Files & Attachment Resolution

public struct BranchFileItem: Codable, Identifiable, Equatable, Hashable, Sendable {
    public var id: String
    public var fileId: String?
    public var ref: String?
    public var name: String
    public var path: String?
    public var mime: String?
    public var contentType: String?
    public var size: Int64
    public var source: String // "uploaded" | "delivered" | "referenced"
    public var nodeId: String?
    public var deleted: Bool
    public var createdAt: Date?

    public init(
        id: String,
        fileId: String? = nil,
        ref: String? = nil,
        name: String,
        path: String? = nil,
        mime: String? = nil,
        contentType: String? = nil,
        size: Int64 = 0,
        source: String = "uploaded",
        nodeId: String? = nil,
        deleted: Bool = false,
        createdAt: Date? = nil
    ) {
        self.id = id
        self.fileId = fileId
        self.ref = ref
        self.name = name
        self.path = path
        self.mime = mime
        self.contentType = contentType
        self.size = size
        self.source = source
        self.nodeId = nodeId
        self.deleted = deleted
        self.createdAt = createdAt
    }

    private enum CodingKeys: String, CodingKey {
        case id
        case fileId = "file_id"
        case ref
        case name
        case path
        case mime
        case contentType = "content_type"
        case size
        case source
        case nodeId = "node_id"
        case deleted
        case createdAt = "created_at"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.id = try c.decodeIfPresent(String.self, forKey: .id) ?? ""
        self.fileId = try c.decodeIfPresent(String.self, forKey: .fileId)
        self.ref = try c.decodeIfPresent(String.self, forKey: .ref)
        self.name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        self.path = try c.decodeIfPresent(String.self, forKey: .path)
        self.mime = try c.decodeIfPresent(String.self, forKey: .mime)
        self.contentType = try c.decodeIfPresent(String.self, forKey: .contentType)
        self.size = try c.decodeIfPresent(Int64.self, forKey: .size) ?? 0
        self.source = try c.decodeIfPresent(String.self, forKey: .source) ?? "uploaded"
        self.nodeId = try c.decodeIfPresent(String.self, forKey: .nodeId)
        self.deleted = try c.decodeIfPresent(Bool.self, forKey: .deleted) ?? false
        if let rawDate = try c.decodeIfPresent(String.self, forKey: .createdAt), !rawDate.isEmpty {
            self.createdAt = MochyJSON.parseISO8601(rawDate)
        } else {
            self.createdAt = nil
        }
    }
}

public struct ResolvedAttachmentItem: Codable, Equatable, Hashable, Sendable {
    public var key: String
    public var fileId: String?
    public var mime: String
    public var size: Int64?
    public var url: String?
    public var data: String?
    public var sourceRef: String?
    public var originKey: String
    public var expiresIn: Int?
    public var deleted: Bool

    public init(
        key: String = "",
        fileId: String? = nil,
        mime: String = "",
        size: Int64? = nil,
        url: String? = nil,
        data: String? = nil,
        sourceRef: String? = nil,
        originKey: String = "",
        expiresIn: Int? = nil,
        deleted: Bool = false
    ) {
        self.key = key
        self.fileId = fileId
        self.mime = mime
        self.size = size
        self.url = url
        self.data = data
        self.sourceRef = sourceRef
        self.originKey = originKey
        self.expiresIn = expiresIn
        self.deleted = deleted
    }

    private enum CodingKeys: String, CodingKey {
        case key
        case fileId = "file_id"
        case mime
        case size
        case url
        case data
        case sourceRef = "source_ref"
        case originKey = "origin_key"
        case expiresIn = "expires_in"
        case deleted
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.key = try c.decodeIfPresent(String.self, forKey: .key) ?? ""
        self.fileId = try c.decodeIfPresent(String.self, forKey: .fileId)
        self.mime = try c.decodeIfPresent(String.self, forKey: .mime) ?? ""
        self.size = try c.decodeIfPresent(Int64.self, forKey: .size)
        self.url = try c.decodeIfPresent(String.self, forKey: .url)
        self.data = try c.decodeIfPresent(String.self, forKey: .data)
        self.sourceRef = try c.decodeIfPresent(String.self, forKey: .sourceRef)
        self.originKey = try c.decodeIfPresent(String.self, forKey: .originKey) ?? ""
        self.expiresIn = try c.decodeIfPresent(Int.self, forKey: .expiresIn)
        self.deleted = try c.decodeIfPresent(Bool.self, forKey: .deleted) ?? false
    }
}

// MARK: - Background Tasks & Subagents

public enum BackgroundTaskStatus: String, Codable, Equatable, Hashable, Sendable {
    case running
    case completed
    case failed
    case cancelled
    case timedOut = "timed_out"
    case interrupted

    public var displayLabel: String {
        switch self {
        case .running: return "后台运行中"
        case .completed: return "已完成"
        case .failed: return "失败"
        case .cancelled: return "已取消"
        case .timedOut: return "已超时"
        case .interrupted: return "已中断"
        }
    }
}

public struct BackgroundTaskItem: Codable, Identifiable, Equatable, Hashable, Sendable {
    public var id: String
    public var sessionId: String?
    public var callId: String
    public var runId: String
    public var tool: String
    public var status: BackgroundTaskStatus
    public var failureReason: String?
    public var createdAt: Date?
    public var startedAt: Date?
    public var finishedAt: Date?
    public var cancelRequestedAt: Date?
    public var rounds: Int?

    public init(
        id: String,
        sessionId: String? = nil,
        callId: String = "",
        runId: String = "",
        tool: String = "",
        status: BackgroundTaskStatus = .running,
        failureReason: String? = nil,
        createdAt: Date? = nil,
        startedAt: Date? = nil,
        finishedAt: Date? = nil,
        cancelRequestedAt: Date? = nil,
        rounds: Int? = nil
    ) {
        self.id = id
        self.sessionId = sessionId
        self.callId = callId
        self.runId = runId
        self.tool = tool
        self.status = status
        self.failureReason = failureReason
        self.createdAt = createdAt
        self.startedAt = startedAt
        self.finishedAt = finishedAt
        self.cancelRequestedAt = cancelRequestedAt
        self.rounds = rounds
    }

    private enum CodingKeys: String, CodingKey {
        case id
        case sessionId = "session_id"
        case callId = "call_id"
        case runId = "run_id"
        case tool
        case status
        case failureReason = "failure_reason"
        case createdAt = "created_at"
        case startedAt = "started_at"
        case finishedAt = "finished_at"
        case cancelRequestedAt = "cancel_requested_at"
        case rounds
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.id = try c.decodeIfPresent(String.self, forKey: .id) ?? ""
        self.sessionId = try c.decodeIfPresent(String.self, forKey: .sessionId)
        self.callId = try c.decodeIfPresent(String.self, forKey: .callId) ?? ""
        self.runId = try c.decodeIfPresent(String.self, forKey: .runId) ?? ""
        self.tool = try c.decodeIfPresent(String.self, forKey: .tool) ?? ""
        let rawStatus = try c.decodeIfPresent(String.self, forKey: .status) ?? "running"
        self.status = BackgroundTaskStatus(rawValue: rawStatus) ?? .running
        self.failureReason = try c.decodeIfPresent(String.self, forKey: .failureReason)
        self.createdAt = (try c.decodeIfPresent(String.self, forKey: .createdAt)).flatMap(MochyJSON.parseISO8601)
        self.startedAt = (try c.decodeIfPresent(String.self, forKey: .startedAt)).flatMap(MochyJSON.parseISO8601)
        self.finishedAt = (try c.decodeIfPresent(String.self, forKey: .finishedAt)).flatMap(MochyJSON.parseISO8601)
        self.cancelRequestedAt = (try c.decodeIfPresent(String.self, forKey: .cancelRequestedAt)).flatMap(MochyJSON.parseISO8601)
        self.rounds = try c.decodeIfPresent(Int.self, forKey: .rounds)
    }
}

public struct TaskAgentItem: Codable, Identifiable, Equatable, Hashable, Sendable {
    public var id: String { "\(sessionId):\(callId)" }
    public var parentSessionId: String
    public var parentRunId: String
    public var sessionId: String
    public var callId: String
    public var startedAt: Date?
    public var activeId: String?

    public init(
        parentSessionId: String,
        parentRunId: String,
        sessionId: String,
        callId: String,
        startedAt: Date? = nil,
        activeId: String? = nil
    ) {
        self.parentSessionId = parentSessionId
        self.parentRunId = parentRunId
        self.sessionId = sessionId
        self.callId = callId
        self.startedAt = startedAt
        self.activeId = activeId
    }

    private enum CodingKeys: String, CodingKey {
        case parentSessionId = "parent_session_id"
        case parentRunId = "parent_run_id"
        case sessionId = "session_id"
        case callId = "call_id"
        case startedAt = "started_at"
        case activeId = "active_id"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.parentSessionId = try c.decodeIfPresent(String.self, forKey: .parentSessionId) ?? ""
        self.parentRunId = try c.decodeIfPresent(String.self, forKey: .parentRunId) ?? ""
        self.sessionId = try c.decodeIfPresent(String.self, forKey: .sessionId) ?? ""
        self.callId = try c.decodeIfPresent(String.self, forKey: .callId) ?? ""
        self.startedAt = (try c.decodeIfPresent(String.self, forKey: .startedAt)).flatMap(MochyJSON.parseISO8601)
        self.activeId = try c.decodeIfPresent(String.self, forKey: .activeId)
    }
}

public struct TreeTasksSnapshot: Codable, Equatable, Sendable {
    public var tasks: [BackgroundTaskItem]
    public var agents: [TaskAgentItem]

    public init(tasks: [BackgroundTaskItem] = [], agents: [TaskAgentItem] = []) {
        self.tasks = tasks
        self.agents = agents
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.tasks = try c.decodeIfPresent([BackgroundTaskItem].self, forKey: .tasks) ?? []
        self.agents = try c.decodeIfPresent([TaskAgentItem].self, forKey: .agents) ?? []
    }
}

public struct TreeMessagesSnapshot: Equatable, Sendable {
    public var treeId: String
    public var messages: [ChatMessageItem]

    public init(treeId: String, messages: [ChatMessageItem]) {
        self.treeId = treeId
        self.messages = messages
    }
}
