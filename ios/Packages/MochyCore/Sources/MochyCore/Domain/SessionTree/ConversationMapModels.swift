import Foundation

public enum ConversationMapLiveStatus: String, Codable, Equatable, Hashable, Sendable {
    case running
    case succeeded
    case failed
    case cancelled
    case interrupted

    public var label: String {
        switch self {
        case .running: return "进行中"
        case .succeeded: return "已完成"
        case .failed: return "失败"
        case .cancelled, .interrupted: return "已终止"
        }
    }
}

public struct ConversationMapLiveRun: Codable, Equatable, Hashable, Sendable {
    public var sessionId: String
    public var runId: String
    public var status: ConversationMapLiveStatus

    public init(sessionId: String, runId: String, status: ConversationMapLiveStatus) {
        self.sessionId = sessionId
        self.runId = runId
        self.status = status
    }

    public var nodeId: String {
        ConversationMapLayoutEngine.liveNodeId(sessionId: sessionId, runId: runId)
    }
}

public enum ConversationMapWorkStatus: String, Codable, Equatable, Hashable, Sendable {
    case running
    case error
    case done
}

public struct ConversationMapWorkGroup: Equatable, Sendable {
    public var nodes: [ConversationMapNode]
    public var entryId: String?
    public var finalId: String
    public var messageCount: Int
    public var toolCount: Int
    public var branchCount: Int
    public var status: ConversationMapWorkStatus

    public init(
        nodes: [ConversationMapNode],
        entryId: String?,
        finalId: String,
        messageCount: Int,
        toolCount: Int,
        branchCount: Int,
        status: ConversationMapWorkStatus
    ) {
        self.nodes = nodes
        self.entryId = entryId
        self.finalId = finalId
        self.messageCount = messageCount
        self.toolCount = toolCount
        self.branchCount = branchCount
        self.status = status
    }
}

public struct ConversationMapNode: Identifiable, Equatable, Sendable {
    public var id: String
    public var parentId: String?
    public var summary: String
    public var sourceIds: [String]?
    public var parentSourceId: String?
    public var stack: [ConversationMapNode]?
    public var orderTimestamp: TimeInterval?
    public var branchName: String?
    public var message: ChatMessageItem
    public var live: ConversationMapLiveRun?
    public var work: ConversationMapWorkGroup?

    public init(
        id: String,
        parentId: String?,
        summary: String,
        sourceIds: [String]? = nil,
        parentSourceId: String? = nil,
        stack: [ConversationMapNode]? = nil,
        orderTimestamp: TimeInterval? = nil,
        branchName: String? = nil,
        message: ChatMessageItem,
        live: ConversationMapLiveRun? = nil,
        work: ConversationMapWorkGroup? = nil
    ) {
        self.id = id
        self.parentId = parentId
        self.summary = summary
        self.sourceIds = sourceIds
        self.parentSourceId = parentSourceId
        self.stack = stack
        self.orderTimestamp = orderTimestamp
        self.branchName = branchName
        self.message = message
        self.live = live
        self.work = work
    }

    public var isLivePlaceholder: Bool {
        ConversationMapLayoutEngine.isLivePlaceholder(id)
    }

    public var cardWidth: Double {
        work != nil
            ? ConversationMapLayoutEngine.overviewWorkCardWidth
            : ConversationMapLayoutEngine.detailNodeCardWidth
    }

    public var stackLayerCount: Int {
        guard let stack, !stack.isEmpty else { return 0 }
        return min(ConversationMapLayoutEngine.maxStackLayers, max(1, stack.count - 1))
    }

    var effectiveOrder: TimeInterval {
        orderTimestamp ?? message.createdAt.timeIntervalSince1970
    }
}

public struct ConversationMapPoint: Equatable, Sendable {
    public var x: Double
    public var y: Double

    public init(x: Double, y: Double) {
        self.x = x
        self.y = y
    }
}

public struct ConversationMapLayoutResult: Equatable, Sendable {
    public var nodes: [ConversationMapNode]
    public var positions: [String: ConversationMapPoint]
    public var activePath: [String]
    public var laneWidth: Double

    public init(
        nodes: [ConversationMapNode],
        positions: [String: ConversationMapPoint],
        activePath: [String],
        laneWidth: Double
    ) {
        self.nodes = nodes
        self.positions = positions
        self.activePath = activePath
        self.laneWidth = laneWidth
    }
}
