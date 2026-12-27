import Foundation

public enum MessageRole: String, Codable, Equatable, Hashable, Sendable {
    case user
    case assistant
    case system
    case tool
}

public struct MessageAttachment: Codable, Identifiable, Equatable, Hashable, Sendable {
    public var id: String
    public var kind: String // "image" | "file"
    public var key: String?
    public var mimeType: String
    public var filename: String?
    public var size: Int64?
    public var url: String?
    public var inlineBase64: String?
    public var ref: String?
    public var sourceRef: String?
    public var quotedRef: String?
    public var deleted: Bool

    public init(
        id: String = UUID().uuidString,
        kind: String = "image",
        key: String? = nil,
        mimeType: String = "image/jpeg",
        filename: String? = nil,
        size: Int64? = nil,
        url: String? = nil,
        inlineBase64: String? = nil,
        ref: String? = nil,
        sourceRef: String? = nil,
        quotedRef: String? = nil,
        deleted: Bool = false
    ) {
        self.id = id
        self.kind = kind
        self.key = key
        self.mimeType = mimeType
        self.filename = filename
        self.size = size
        self.url = url
        self.inlineBase64 = inlineBase64
        self.ref = ref
        self.sourceRef = sourceRef
        self.quotedRef = quotedRef
        self.deleted = deleted
    }
}

public enum ToolCallStatus: String, Codable, Equatable, Hashable, Sendable {
    case running
    case completed
    case failed
    case aborted
    case notExecuted
}

public struct ToolCallItem: Codable, Identifiable, Equatable, Hashable, Sendable {
    public var id: String
    public var name: String
    public var argumentsJSON: String
    public var status: ToolCallStatus
    public var resultText: String?
    public var resultImages: [MessageAttachment]
    public var displayJSON: String?
    public var diffAdded: Int?
    public var diffRemoved: Int?
    public var summary: String?
    public var isArgumentsIncomplete: Bool

    public init(
        id: String,
        name: String,
        argumentsJSON: String = "",
        status: ToolCallStatus = .running,
        resultText: String? = nil,
        resultImages: [MessageAttachment] = [],
        displayJSON: String? = nil,
        diffAdded: Int? = nil,
        diffRemoved: Int? = nil,
        summary: String? = nil,
        isArgumentsIncomplete: Bool = false
    ) {
        self.id = id
        self.name = name
        self.argumentsJSON = argumentsJSON
        self.status = status
        self.resultText = resultText
        self.resultImages = resultImages
        self.displayJSON = displayJSON
        self.diffAdded = diffAdded
        self.diffRemoved = diffRemoved
        self.summary = summary
        self.isArgumentsIncomplete = isArgumentsIncomplete
    }
}

public struct RoundUsage: Codable, Equatable, Hashable, Sendable {
    public var inputTokens: Int64
    public var cacheReadTokens: Int64
    public var cacheWriteTokens: Int64
    public var outputTokens: Int64
    public var reasoningTokens: Int64
    public var totalTokens: Int64
    public var generatedImages: Int

    public init(
        inputTokens: Int64 = 0,
        cacheReadTokens: Int64 = 0,
        cacheWriteTokens: Int64 = 0,
        outputTokens: Int64 = 0,
        reasoningTokens: Int64 = 0,
        totalTokens: Int64 = 0,
        generatedImages: Int = 0
    ) {
        self.inputTokens = inputTokens
        self.cacheReadTokens = cacheReadTokens
        self.cacheWriteTokens = cacheWriteTokens
        self.outputTokens = outputTokens
        self.reasoningTokens = reasoningTokens
        self.totalTokens = totalTokens
        self.generatedImages = generatedImages
    }

    public var contextTokens: Int64 {
        max(0, inputTokens) + max(0, outputTokens)
    }

    private enum CodingKeys: String, CodingKey {
        case inputTokens = "input"
        case cacheReadTokens = "cache_read"
        case cacheWriteTokens = "cache_write"
        case outputTokens = "output"
        case reasoningTokens = "reasoning"
        case totalTokens = "total"
        case generatedImages = "generated_images"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.inputTokens = try c.decodeIfPresent(Int64.self, forKey: .inputTokens) ?? 0
        self.cacheReadTokens = try c.decodeIfPresent(Int64.self, forKey: .cacheReadTokens) ?? 0
        self.cacheWriteTokens = try c.decodeIfPresent(Int64.self, forKey: .cacheWriteTokens) ?? 0
        self.outputTokens = try c.decodeIfPresent(Int64.self, forKey: .outputTokens) ?? 0
        self.reasoningTokens = try c.decodeIfPresent(Int64.self, forKey: .reasoningTokens) ?? 0
        self.totalTokens = try c.decodeIfPresent(Int64.self, forKey: .totalTokens) ?? 0
        self.generatedImages = try c.decodeIfPresent(Int.self, forKey: .generatedImages) ?? 0
    }
}

/// Unified context-window meter derived from `RoundUsage`, model context window, and active
/// compaction threshold, matching `web/src/features/chat/usage.ts`.
public struct ContextUsageMetrics: Equatable, Sendable {
    public static let warnThreshold: Double = 0.8

    public let contextTokens: Int64
    public let window: Int64?
    public let threshold: Int64?
    public let effectiveCap: Int64?
    public let share: Double?
    public let isWarn: Bool
    public let cacheRate: Double?

    public static func resolve(
        usage: RoundUsage,
        contextWindow: Int,
        compactionThreshold: Int? = nil
    ) -> ContextUsageMetrics {
        let context = usage.contextTokens
        let realWindow: Int64? = contextWindow > 0 ? Int64(contextWindow) : nil
        let threshold: Int64? = {
            guard let t = compactionThreshold, t > 0 else { return nil }
            let t64 = Int64(t)
            return realWindow.map { min($0, t64) } ?? t64
        }()
        let cap = threshold ?? realWindow
        let share: Double? = {
            guard let cap, cap > 0 else { return nil }
            return min(1.0, max(0.0, Double(context) / Double(cap)))
        }()
        let cacheRate: Double? = {
            guard usage.cacheReadTokens > 0, usage.inputTokens > 0 else { return nil }
            return min(1.0, max(0.0, Double(usage.cacheReadTokens) / Double(usage.inputTokens)))
        }()
        return ContextUsageMetrics(
            contextTokens: context,
            window: realWindow,
            threshold: threshold,
            effectiveCap: cap,
            share: share,
            isWarn: (share ?? 0) >= warnThreshold,
            cacheRate: cacheRate
        )
    }
}

public struct BranchSiblingOption: Codable, Equatable, Hashable, Sendable {
    public var no: Int64
    public var branchId: String

    public init(no: Int64, branchId: String) {
        self.no = no
        self.branchId = branchId
    }

    private enum CodingKeys: String, CodingKey {
        case no
        case branchId = "branch_id"
    }
}

public struct BranchSiblingInfo: Codable, Equatable, Hashable, Sendable {
    public var current: Int
    public var total: Int
    public var options: [BranchSiblingOption]

    public init(current: Int, total: Int, options: [BranchSiblingOption]) {
        self.current = current
        self.total = total
        self.options = options
    }
}

public struct RunTroubleState: Codable, Equatable, Hashable, Sendable {
    public enum Kind: String, Codable, Equatable, Hashable, Sendable {
        case retrying
        case fallback
        case stopped
        case error
    }

    public var kind: Kind
    public var title: String
    public var detail: String
    public var channel: String?
    public var providerId: String?
    public var attempt: Int?
    public var maxRetries: Int?
    public var switchable: Bool
    public var delayMs: Int64?

    public init(
        kind: Kind,
        title: String,
        detail: String = "",
        channel: String? = nil,
        providerId: String? = nil,
        attempt: Int? = nil,
        maxRetries: Int? = nil,
        switchable: Bool = false,
        delayMs: Int64? = nil
    ) {
        self.kind = kind
        self.title = title
        self.detail = detail
        self.channel = channel
        self.providerId = providerId
        self.attempt = attempt
        self.maxRetries = maxRetries
        self.switchable = switchable
        self.delayMs = delayMs
    }
}

public struct ChatMessageItem: Codable, Identifiable, Equatable, Hashable, Sendable {
    public var id: String
    public var nodeId: String?
    public var rowNo: Int64?
    public var parentNo: Int64?
    public var branchId: String?
    public var role: MessageRole
    public var content: String
    public var reasoning: String
    public var isReasoningStreaming: Bool
    public var reasoningDurationMs: Int64?
    public var attachments: [MessageAttachment]
    public var toolCalls: [ToolCallItem]
    public var usage: RoundUsage?
    public var createdAt: Date
    public var isStreaming: Bool
    public var isIncomplete: Bool
    public var isSuperseded: Bool
    public var isHidden: Bool
    public var isNotice: Bool
    public var errorText: String?
    public var senderName: String?
    public var senderModel: String?
    public var senderMode: String?
    public var senderAgentId: String?
    public var siblings: BranchSiblingInfo?
    public var trouble: RunTroubleState?

    public init(
        id: String = UUID().uuidString,
        nodeId: String? = nil,
        rowNo: Int64? = nil,
        parentNo: Int64? = nil,
        branchId: String? = nil,
        role: MessageRole,
        content: String = "",
        reasoning: String = "",
        isReasoningStreaming: Bool = false,
        reasoningDurationMs: Int64? = nil,
        attachments: [MessageAttachment] = [],
        toolCalls: [ToolCallItem] = [],
        usage: RoundUsage? = nil,
        createdAt: Date = Date(),
        isStreaming: Bool = false,
        isIncomplete: Bool = false,
        isSuperseded: Bool = false,
        isHidden: Bool = false,
        isNotice: Bool = false,
        errorText: String? = nil,
        senderName: String? = nil,
        senderModel: String? = nil,
        senderMode: String? = nil,
        senderAgentId: String? = nil,
        siblings: BranchSiblingInfo? = nil,
        trouble: RunTroubleState? = nil
    ) {
        self.id = id
        self.nodeId = nodeId
        self.rowNo = rowNo
        self.parentNo = parentNo
        self.branchId = branchId
        self.role = role
        self.content = content
        self.reasoning = reasoning
        self.isReasoningStreaming = isReasoningStreaming
        self.reasoningDurationMs = reasoningDurationMs
        self.attachments = attachments
        self.toolCalls = toolCalls
        self.usage = usage
        self.createdAt = createdAt
        self.isStreaming = isStreaming
        self.isIncomplete = isIncomplete
        self.isSuperseded = isSuperseded
        self.isHidden = isHidden
        self.isNotice = isNotice
        self.errorText = errorText
        self.senderName = senderName
        self.senderModel = senderModel
        self.senderMode = senderMode
        self.senderAgentId = senderAgentId
        self.siblings = siblings
        self.trouble = trouble
    }

    public var isInterrupted: Bool {
        role == .assistant && (isIncomplete || isSuperseded || errorText != nil)
    }
}
