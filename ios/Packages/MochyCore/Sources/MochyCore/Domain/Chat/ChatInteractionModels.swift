import Foundation

// MARK: - Questions & Approvals

public struct QuestionOption: Codable, Identifiable, Equatable, Hashable, Sendable {
    public var id: String { label }
    public var label: String
    public var description: String?
    public var preview: String?

    public init(label: String, description: String? = nil, preview: String? = nil) {
        self.label = label
        self.description = description
        self.preview = preview
    }
}

public struct QuestionPrompt: Codable, Identifiable, Equatable, Hashable, Sendable {
    public var id: String { text }
    public var header: String?
    public var text: String
    public var options: [QuestionOption]
    public var multiSelect: Bool

    public init(
        header: String? = nil,
        text: String,
        options: [QuestionOption] = [],
        multiSelect: Bool = false
    ) {
        self.header = header
        self.text = text
        self.options = options
        self.multiSelect = multiSelect
    }

    private enum CodingKeys: String, CodingKey {
        case header
        case text
        case options
        case multiSelect = "multi_select"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.header = try c.decodeIfPresent(String.self, forKey: .header)
        self.text = try c.decodeIfPresent(String.self, forKey: .text) ?? ""
        self.options = try c.decodeIfPresent([QuestionOption].self, forKey: .options) ?? []
        self.multiSelect = try c.decodeIfPresent(Bool.self, forKey: .multiSelect) ?? false
    }
}

public struct ApprovalSubject: Codable, Equatable, Hashable, Sendable {
    public var kind: String
    public var target: String
    public var scope: String?
    public var label: String?

    public init(kind: String, target: String, scope: String? = nil, label: String? = nil) {
        self.kind = kind
        self.target = target
        self.scope = scope
        self.label = label
    }
}

public struct PendingQuestionItem: Codable, Identifiable, Equatable, Hashable, Sendable {
    public var id: String
    public var branchId: String
    public var rootBranchId: String
    public var runId: String
    public var rootRunId: String
    public var toolCallId: String
    public var kind: String // "question" | "approval"
    public var status: String // "pending" | "answered" | "timed_out" | "cancelled" | "superseded"
    public var prompts: [QuestionPrompt]
    public var subject: ApprovalSubject?
    public var askedAt: Date
    public var engaged: Bool
    public var expiresInMs: Int64?
    public var timeoutMs: Int64

    public init(
        id: String,
        branchId: String = "",
        rootBranchId: String = "",
        runId: String = "",
        rootRunId: String = "",
        toolCallId: String,
        kind: String = "question",
        status: String = "pending",
        prompts: [QuestionPrompt] = [],
        subject: ApprovalSubject? = nil,
        askedAt: Date = Date(),
        engaged: Bool = false,
        expiresInMs: Int64? = nil,
        timeoutMs: Int64 = 0
    ) {
        self.id = id
        self.branchId = branchId
        self.rootBranchId = rootBranchId
        self.runId = runId
        self.rootRunId = rootRunId
        self.toolCallId = toolCallId
        self.kind = kind
        self.status = status
        self.prompts = prompts
        self.subject = subject
        self.askedAt = askedAt
        self.engaged = engaged
        self.expiresInMs = expiresInMs
        self.timeoutMs = timeoutMs
    }

    public var isPending: Bool {
        status == "pending"
    }

    private enum CodingKeys: String, CodingKey {
        case id
        case branchId = "branch"
        case rootBranchId = "root_branch"
        case runId = "run"
        case rootRunId = "root_run"
        case toolCallId = "tool_call_id"
        case kind
        case status
        case prompts
        case subject
        case askedAt = "asked_at"
        case engaged
        case expiresInMs = "expires_in_ms"
        case timeoutMs = "timeout_ms"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.id = try c.decodeIfPresent(String.self, forKey: .id) ?? ""
        self.branchId = try c.decodeIfPresent(String.self, forKey: .branchId) ?? ""
        self.rootBranchId = try c.decodeIfPresent(String.self, forKey: .rootBranchId) ?? ""
        self.runId = try c.decodeIfPresent(String.self, forKey: .runId) ?? ""
        self.rootRunId = try c.decodeIfPresent(String.self, forKey: .rootRunId) ?? ""
        self.toolCallId = try c.decodeIfPresent(String.self, forKey: .toolCallId) ?? ""
        self.kind = try c.decodeIfPresent(String.self, forKey: .kind) ?? "question"
        self.status = try c.decodeIfPresent(String.self, forKey: .status) ?? "pending"
        self.prompts = try c.decodeIfPresent([QuestionPrompt].self, forKey: .prompts) ?? []
        self.subject = try c.decodeIfPresent(ApprovalSubject.self, forKey: .subject)
        self.askedAt = try c.decodeIfPresent(Date.self, forKey: .askedAt) ?? Date()
        self.engaged = try c.decodeIfPresent(Bool.self, forKey: .engaged) ?? false
        self.expiresInMs = try c.decodeIfPresent(Int64.self, forKey: .expiresInMs)
        self.timeoutMs = try c.decodeIfPresent(Int64.self, forKey: .timeoutMs) ?? 0
    }
}

public struct QuestionSelectionAnswer: Codable, Equatable, Hashable, Sendable {
    public var labels: [String]
    public var other: String?

    public init(labels: [String] = [], other: String? = nil) {
        self.labels = labels
        self.other = other
    }
}

public struct ApprovalVerdictAnswer: Codable, Equatable, Hashable, Sendable {
    public var approve: Bool
    public var scope: String?

    public init(approve: Bool, scope: String? = nil) {
        self.approve = approve
        self.scope = scope
    }
}

public struct QuestionAnswerPayload: Codable, Equatable, Hashable, Sendable {
    public var selections: [QuestionSelectionAnswer]?
    public var verdict: ApprovalVerdictAnswer?

    public init(
        selections: [QuestionSelectionAnswer]? = nil,
        verdict: ApprovalVerdictAnswer? = nil
    ) {
        self.selections = selections
        self.verdict = verdict
    }
}

// MARK: - Inbox & Uploads

public struct InboxQueuedItem: Codable, Identifiable, Equatable, Hashable, Sendable {
    public var id: String { item }
    public var item: String
    public var branchId: String
    public var seq: Int64
    public var deliver: String // "next_call" | "run_end" | "now"
    public var status: String // "queued" | "delivered" | "withdrawn"
    public var key: String?
    public var messageId: String?
    public var text: String
    public var images: [MessageAttachment]
    public var queuedAt: Date
    public var isolated: Bool

    public init(
        item: String,
        branchId: String = "",
        seq: Int64 = 0,
        deliver: String = "next_call",
        status: String = "queued",
        key: String? = nil,
        messageId: String? = nil,
        text: String,
        images: [MessageAttachment] = [],
        queuedAt: Date = Date(),
        isolated: Bool = false
    ) {
        self.item = item
        self.branchId = branchId
        self.seq = seq
        self.deliver = deliver
        self.status = status
        self.key = key
        self.messageId = messageId
        self.text = text
        self.images = images
        self.queuedAt = queuedAt
        self.isolated = isolated
    }
}

public enum PendingUploadStatus: Equatable, Sendable {
    case uploading(progress: Double)
    case uploaded(s3Key: String)
    case failed(String)
}

public struct PendingUploadItem: Identifiable, Equatable, Sendable {
    public typealias Status = PendingUploadStatus

    public var id: UUID
    public var filename: String
    public var mimeType: String
    public var data: Data
    public var status: PendingUploadStatus
    public var ownerKey: String?

    public init(
        id: UUID = UUID(),
        filename: String,
        mimeType: String,
        data: Data,
        status: PendingUploadStatus = .uploading(progress: 0),
        ownerKey: String? = nil
    ) {
        self.id = id
        self.filename = filename
        self.mimeType = mimeType
        self.data = data
        self.status = status
        self.ownerKey = ownerKey
    }

    public var s3Key: String? {
        if case .uploaded(let key) = status { return key }
        return nil
    }
}

public struct PendingFileUploadItem: Identifiable, Equatable, Sendable {
    public var id: UUID
    public var filename: String
    public var mimeType: String
    public var data: Data
    public var status: PendingUploadStatus
    public var ownerKey: String?

    public init(
        id: UUID = UUID(),
        filename: String,
        mimeType: String,
        data: Data,
        status: PendingUploadStatus = .uploading(progress: 0),
        ownerKey: String? = nil
    ) {
        self.id = id
        self.filename = filename
        self.mimeType = mimeType
        self.data = data
        self.status = status
        self.ownerKey = ownerKey
    }

    public var s3Key: String? {
        if case .uploaded(let key) = status { return key }
        return nil
    }

    public func toMessageAttachment() -> MessageAttachment? {
        guard let key = s3Key else { return nil }
        return MessageAttachment(
            id: id.uuidString,
            kind: "file",
            key: key,
            mimeType: mimeType,
            filename: filename,
            size: Int64(data.count)
        )
    }
}

/// Outcome of `ChatSessionStore.sendMessageDetailed(...)`, separating server admission success
/// from whether the originating UI generation was still active when the response arrived.
public struct SendMessageResult: Equatable, Sendable {
    public let admitted: Bool
    public let appliedToCurrentView: Bool
    public let branchId: String?
    public let treeId: String?
    public let runId: String?
    public let queued: Bool
    public let wasRecalled: Bool

    public init(
        admitted: Bool,
        appliedToCurrentView: Bool,
        branchId: String? = nil,
        treeId: String? = nil,
        runId: String? = nil,
        queued: Bool = false,
        wasRecalled: Bool = false
    ) {
        self.admitted = admitted
        self.appliedToCurrentView = appliedToCurrentView
        self.branchId = branchId
        self.treeId = treeId
        self.runId = runId
        self.queued = queued
        self.wasRecalled = wasRecalled
    }
}

/// Persisted in-progress selections for an interactive `AskUserQuestion` card so answers survive
/// view dismissal or backgrounding before submission.
public struct AskUserDraftRecord: Codable, Sendable, Equatable {
    public var selected: [Int: [String]]
    public var otherChosen: [Int: Bool]
    public var customText: [Int: String]

    public init(
        selected: [Int: [String]] = [:],
        otherChosen: [Int: Bool] = [:],
        customText: [Int: String] = [:]
    ) {
        self.selected = selected
        self.otherChosen = otherChosen
        self.customText = customText
    }
}
