import Foundation

/// Pure Swift 6 reducer and 2D layout engine matching `conversationMapLayout.ts`.
public enum ConversationMapLayoutEngine {
    public static let overviewWorkCardWidth: Double = 244
    public static let detailNodeCardWidth: Double = 180
    public static let overviewLaneWidth: Double = 290
    public static let detailLaneWidth: Double = 238
    public static let rowStepHeight: Double = 104
    public static let workExtraRowHeight: Double = 144
    public static let stackLayerExtraHeight: Double = 5
    public static let maxStackLayers: Int = 3
    public static let stackOffsetStep: Double = 2.5

    public static func liveNodeId(sessionId: String, runId: String) -> String {
        "live:\(sessionId):\(runId)"
    }

    public static func isLivePlaceholder(_ id: String) -> Bool {
        id.hasPrefix("live:")
    }

    /// Converts flat tree `ChatMessageItem`s (with `rowNo` / `parentNo`) and optional live runs
    /// into base `ConversationMapNode`s ready for tool collapsing or work-group projection.
    public static func buildNodes(
        from messages: [ChatMessageItem],
        liveRuns: [ConversationMapLiveRun] = [],
        liveParentBySession: [String: String] = [:],
        branchNames: [String: String] = [:]
    ) -> [ConversationMapNode] {
        var idByRowNo: [Int64: String] = [:]
        for msg in messages {
            if let no = msg.rowNo {
                idByRowNo[no] = msg.id
            }
        }
        var nodes: [ConversationMapNode] = messages.map { msg in
            let parentId = msg.parentNo.flatMap { $0 > 0 ? idByRowNo[$0] : nil }
            let summary = msg.content.trimmingCharacters(in: .whitespacesAndNewlines)
            let branchLabel = msg.branchId.flatMap { branchNames[$0] }
            return ConversationMapNode(
                id: msg.id,
                parentId: parentId,
                summary: summary,
                parentSourceId: parentId,
                orderTimestamp: msg.createdAt.timeIntervalSince1970,
                branchName: branchLabel,
                message: msg
            )
        }
        for run in liveRuns {
            let liveId = run.nodeId
            let parentId = liveParentBySession[run.sessionId]
            let placeholder = ChatMessageItem(
                id: liveId,
                branchId: run.sessionId,
                role: .assistant,
                content: "",
                isStreaming: run.status == .running
            )
            nodes.append(
                ConversationMapNode(
                    id: liveId,
                    parentId: parentId,
                    summary: run.status.label,
                    parentSourceId: parentId,
                    orderTimestamp: Date.distantFuture.timeIntervalSince1970,
                    branchName: branchNames[run.sessionId],
                    message: placeholder,
                    live: run
                )
            )
        }
        return nodes
    }

    public static func path(in nodes: [ConversationMapNode], to endId: String) -> [String] {
        let lookup = Dictionary(uniqueKeysWithValues: nodes.map { ($0.id, $0) })
        var seen = Set<String>()
        var result: [String] = []
        var cursor = lookup[endId]
        while let node = cursor, !seen.contains(node.id) {
            seen.insert(node.id)
            result.append(node.id)
            cursor = node.parentId.flatMap { lookup[$0] }
        }
        return result.reversed()
    }

    public static func owner(in nodes: [ConversationMapNode], of messageId: String) -> String {
        nodes.first { $0.id == messageId || ($0.sourceIds?.contains(messageId) == true) }?.id ?? messageId
    }

    public static func stackOffset(in node: ConversationMapNode, for sourceId: String) -> Int {
        if sourceId == node.id { return 0 }
        guard let stack = node.stack,
              let index = stack.firstIndex(where: { $0.id == sourceId || ($0.sourceIds?.contains(sourceId) == true) }) else {
            return 0
        }
        return min(maxStackLayers, stack.count - 1 - index)
    }

    /// Exact port of `layoutConversationMap`: stable post-order leaf lanes with active-path straightening.
    public static func layout(
        nodes: [ConversationMapNode],
        activeId: String
    ) -> ConversationMapLayoutResult {
        let activePath = path(in: nodes, to: activeId)
        var children: [String?: [ConversationMapNode]] = [:]
        for node in nodes {
            children[node.parentId, default: []].append(node)
        }
        for key in children.keys {
            children[key]?.sort { $0.effectiveOrder < $1.effectiveOrder }
        }

        let laneWidth = nodes.contains { $0.work != nil } ? overviewLaneWidth : detailLaneWidth
        var positions: [String: ConversationMapPoint] = [:]
        var depthById: [String: Int] = [:]
        var lane = 0

        struct Frame {
            let node: ConversationMapNode
            let depth: Int
            let visited: Bool
        }
        var pending: [Frame] = (children[nil] ?? []).reversed().map { Frame(node: $0, depth: 0, visited: false) }
        while let item = pending.popLast() {
            let descendants = children[item.node.id] ?? []
            if !item.visited && !descendants.isEmpty {
                pending.append(Frame(node: item.node, depth: item.depth, visited: true))
                for child in descendants.reversed() {
                    pending.append(Frame(node: child, depth: item.depth + 1, visited: false))
                }
                continue
            }
            let x: Double
            if let first = descendants.first, let last = descendants.last,
               let fx = positions[first.id]?.x, let lx = positions[last.id]?.x {
                x = (fx + lx) / 2.0
            } else {
                x = Double(lane) * laneWidth
                lane += 1
            }
            positions[item.node.id] = ConversationMapPoint(x: x, y: Double(item.depth) * rowStepHeight)
            depthById[item.node.id] = item.depth
        }

        var extraByDepth: [Int: Double] = [:]
        for node in nodes {
            guard let depth = depthById[node.id] else { continue }
            if node.work != nil {
                extraByDepth[depth + 1] = max(extraByDepth[depth + 1] ?? 0, workExtraRowHeight)
            } else if node.stackLayerCount > 0 {
                extraByDepth[depth + 1] = max(
                    extraByDepth[depth + 1] ?? 0,
                    Double(node.stackLayerCount) * stackLayerExtraHeight
                )
            }
        }

        let maxDepth = depthById.values.max() ?? 0
        var rowY = [Double](repeating: 0, count: maxDepth + 1)
        if maxDepth >= 1 {
            for depth in 1...maxDepth {
                rowY[depth] = rowY[depth - 1] + rowStepHeight + (extraByDepth[depth] ?? 0)
            }
        }
        for (id, depth) in depthById {
            positions[id]?.y = rowY[depth]
        }

        let focusX = positions[activeId]?.x ?? 0
        for id in activePath {
            positions[id]?.x = focusX
        }
        for id in positions.keys {
            positions[id]?.x -= focusX
        }

        return ConversationMapLayoutResult(
            nodes: nodes,
            positions: positions,
            activePath: activePath,
            laneWidth: laneWidth
        )
    }
}
