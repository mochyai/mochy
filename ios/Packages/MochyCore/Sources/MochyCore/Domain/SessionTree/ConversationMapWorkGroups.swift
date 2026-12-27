import Foundation

/// Tool-stack collapsing and overview work-group projection matching
/// `collapseConversationTools.ts` and `conversationWorkGroups.ts`.
public extension ConversationMapLayoutEngine {
    /// Merges consecutive non-failed, image-free tool-only assistant nodes along the earliest
    /// child while keeping branch anchors intact.
    static func collapseTools(_ nodes: [ConversationMapNode]) -> [ConversationMapNode] {
        var children: [String: [ConversationMapNode]] = [:]
        for node in nodes {
            if let parentId = node.parentId {
                children[parentId, default: []].append(node)
            }
        }
        for key in children.keys {
            children[key]?.sort { $0.effectiveOrder < $1.effectiveOrder }
        }

        var owners: [String: String] = [:]
        var result: [ConversationMapNode] = []
        for node in nodes {
            if owners[node.id] != nil { continue }
            var group = [node]
            var end = node
            while isToolOnly(end) && !isFailedNode(end) {
                guard let child = children[end.id]?.first,
                      child.message.role == .assistant,
                      !isFailedNode(child),
                      !hasToolImages(child),
                      owners[child.id] == nil else {
                    break
                }
                group.append(child)
                end = child
            }
            let sourceIds = group.flatMap { $0.sourceIds ?? [$0.id] }
            for member in group {
                owners[member.id] = end.id
            }
            let tools = group.flatMap { $0.message.toolCalls }
            var projected = end
            projected.parentId = node.parentId
            projected.parentSourceId = node.parentId
            projected.sourceIds = sourceIds
            projected.stack = (group.count > 1 || isToolOnly(end)) ? group : nil
            projected.orderTimestamp = node.effectiveOrder
            if isToolOnly(end) {
                var seenNames = Set<String>()
                let uniqueNames = tools.map(\.name).filter { seenNames.insert($0).inserted }
                projected.summary = "\(tools.count) 次工具调用 · \(uniqueNames.joined(separator: " · "))"
                projected.message.toolCalls = tools
            }
            result.append(projected)
        }

        return result.map { node in
            var copy = node
            if let parentId = copy.parentId {
                copy.parentId = owners[parentId] ?? parentId
            }
            return copy
        }
    }

    /// Groups contiguous assistant replies between user messages into overview work cards (`244pt`),
    /// leaving single non-stacked replies unwrapped.
    static func workGroups(
        from nodes: [ConversationMapNode],
        activeMessageId: String
    ) -> [ConversationMapNode] {
        let lookup = Dictionary(uniqueKeysWithValues: nodes.map { ($0.id, $0) })
        var roots: [String: String] = [:]
        var groups: [String: [ConversationMapNode]] = [:]

        for node in nodes {
            if node.message.role != .assistant || isLivePlaceholder(node.id) { continue }
            var root = node
            var seen: Set<String> = [root.id]
            var trail = [node]
            while let parentId = root.parentId,
                  let parent = lookup[parentId],
                  parent.message.role == .assistant,
                  !seen.contains(parent.id) {
                seen.insert(parent.id)
                if let cached = roots[parent.id],
                   cached.hasPrefix("work:"),
                   let cachedRoot = lookup[String(cached.dropFirst(5))] {
                    root = cachedRoot
                    break
                }
                trail.append(parent)
                root = parent
            }
            let workId = "work:\(root.id)"
            for member in trail {
                roots[member.id] = workId
            }
            groups[root.id, default: []].append(node)
        }

        for members in groups.values {
            if members.count == 1, let only = members.first, (only.stack ?? [only]).count == 1 {
                roots[only.id] = only.id
            }
        }

        var childCounts: [String: Int] = [:]
        for node in nodes {
            if let parentId = node.parentId {
                childCounts[parentId, default: 0] += 1
            }
        }

        var activePath = Set<String>()
        var cursor = nodes.first { $0.id == activeMessageId || ($0.sourceIds?.contains(activeMessageId) == true) }
        while let current = cursor, !activePath.contains(current.id) {
            activePath.insert(current.id)
            cursor = current.parentId.flatMap { lookup[$0] }
        }

        var result: [ConversationMapNode] = nodes
            .filter { $0.message.role != .assistant || isLivePlaceholder($0.id) }
            .map { node in
                var copy = node
                if let parentId = copy.parentId {
                    copy.parentId = roots[parentId] ?? parentId
                }
                return copy
            }

        for (rootId, unsorted) in groups {
            let members = unsorted.sorted { $0.effectiveOrder < $1.effectiveOrder }
            guard let root = lookup[rootId] else { continue }
            if roots[rootId] == rootId {
                result.append(root)
                continue
            }
            guard let latest = members.last else { continue }
            let raw = members.flatMap { $0.stack ?? [$0] }
            let active = members.reversed().first { activePath.contains($0.id) }
            let final: ConversationMapNode
            if let active, !active.message.content.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                final = active
            } else {
                final = members.reversed().first {
                    !$0.message.content.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                } ?? latest
            }

            var toolsById: [String: ToolCallItem] = [:]
            for rawNode in raw {
                for tool in rawNode.message.toolCalls {
                    toolsById[tool.id] = tool
                }
            }
            let running = raw.contains { $0.message.isStreaming }
            let failed = raw.contains { $0.message.errorText != nil }
                || toolsById.values.contains { $0.status == .failed }
            let workStatus: ConversationMapWorkStatus = running ? .running : (failed ? .error : .done)

            let uniqueMessageIds = Set(raw.flatMap { $0.sourceIds ?? [$0.id] })
            let branchCount = members.reduce(0) { acc, member in
                acc + max(0, (childCounts[member.id] ?? 0) - 1)
            }
            let workId = "work:\(rootId)"
            var messageCopy = final.message
            messageCopy.id = workId

            result.append(
                ConversationMapNode(
                    id: workId,
                    parentId: root.parentId,
                    summary: final.summary,
                    sourceIds: members.flatMap { $0.sourceIds ?? [$0.id] },
                    parentSourceId: root.parentSourceId,
                    stack: nil,
                    orderTimestamp: root.effectiveOrder,
                    branchName: final.branchName,
                    message: messageCopy,
                    live: final.live,
                    work: ConversationMapWorkGroup(
                        nodes: members,
                        entryId: root.parentId,
                        finalId: final.id,
                        messageCount: uniqueMessageIds.count,
                        toolCount: toolsById.count,
                        branchCount: branchCount,
                        status: workStatus
                    )
                )
            )
        }

        return result.sorted { $0.effectiveOrder < $1.effectiveOrder }
    }

    /// Includes the entry user node (`parentId: nil`) plus the work group's internal nodes.
    static func workDetail(
        for group: ConversationMapNode,
        in allNodes: [ConversationMapNode]
    ) -> [ConversationMapNode] {
        guard let work = group.work else { return [] }
        var out: [ConversationMapNode] = []
        if let entryId = work.entryId, var entry = allNodes.first(where: { $0.id == entryId }) {
            entry.parentId = nil
            entry.parentSourceId = nil
            out.append(entry)
        }
        out.append(contentsOf: work.nodes)
        return out
    }

    private static func hasToolImages(_ node: ConversationMapNode) -> Bool {
        node.message.toolCalls.contains { !$0.resultImages.isEmpty }
    }

    private static func isToolOnly(_ node: ConversationMapNode) -> Bool {
        node.message.role == .assistant
            && node.message.content.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            && node.message.attachments.isEmpty
            && !hasToolImages(node)
            && !node.message.toolCalls.isEmpty
    }

    private static func isFailedNode(_ node: ConversationMapNode) -> Bool {
        node.message.errorText != nil || node.message.toolCalls.contains { $0.status == .failed }
    }
}
