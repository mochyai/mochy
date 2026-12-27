import Foundation

/// Decodes backend `GET /api/branches/{id}/messages` (and raw `/history`) responses into `ChatMessageItem`s.
enum HistoryMapper {
    struct BranchMessagesResponse: Decodable {
        let branchId: String?
        let treeId: String?
        let messages: [RowDTO]?
        let more: Bool?

        private enum CodingKeys: String, CodingKey {
            case branchId = "branch_id"
            case treeId = "tree_id"
            case messages
            case more
        }
    }

    struct RowDTO: Decodable {
        let no: Int64
        let parentNo: Int64
        let branchId: String
        let createdAt: String?
        let siblings: BranchSiblingInfo?
        let node: NodeDTO

        private enum CodingKeys: String, CodingKey {
            case no
            case parentNo = "parent_no"
            case branchId = "branch_id"
            case createdAt = "created_at"
            case siblings
            case node
        }
    }

    struct NodeDTO: Decodable {
        let id: String
        let role: String
        let parts: [PartDTO]?
        let incomplete: Bool?
        let superseded: Bool?
        let usage: RoundUsage?
        let reasoningMs: Int64?
        let origin: OriginDTO?
        let display: JSONValue?
        let view: NodeViewDTO?

        private enum CodingKeys: String, CodingKey {
            case id
            case role
            case parts
            case incomplete
            case superseded
            case usage
            case reasoningMs = "reasoning_ms"
            case origin
            case display
            case view
        }
    }

    struct OriginDTO: Decodable {
        let agentId: String?
        let agentName: String?
        let model: String?
        let mode: String?

        private enum CodingKeys: String, CodingKey {
            case agentId = "agent_id"
            case agentName = "agent_name"
            case model
            case mode
        }
    }

    struct NodeViewDTO: Decodable {
        let uid: String?
        let notice: Bool?
        let inboxSeq: Int64?

        private enum CodingKeys: String, CodingKey {
            case uid
            case notice
            case inboxSeq = "inbox_seq"
        }
    }

    struct PartDTO: Decodable {
        let t: String
        let text: String?
        let key: String?
        let name: String?
        let mime: String?
        let size: Int64?
        let data: String?
        let url: String?
        let ref: String?
        let sourceRef: String?
        let quotedRef: String?
        let deleted: Bool?
        let call: String?
        let args: String?
        let status: String?

        private enum CodingKeys: String, CodingKey {
            case t, text, key, name, mime, size, data, url, ref
            case sourceRef = "source_ref"
            case quotedRef = "quoted_ref"
            case deleted, call, args, status
        }
    }

    static func decodeBranchMessages(from data: Data) throws -> (treeId: String?, messages: [ChatMessageItem]) {
        let resp = try HTTPHelper.decode(BranchMessagesResponse.self, from: data)
        guard let rows = resp.messages else {
            return (resp.treeId, [])
        }
        return (resp.treeId, mapRows(rows))
    }

    static func mapRows(_ rows: [RowDTO]) -> [ChatMessageItem] {
        var result: [ChatMessageItem] = []
        var toolCallLocation: [String: (msgIdx: Int, toolIdx: Int)] = [:]

        for row in rows {
            let node = row.node
            let uid = (node.view?.uid?.isEmpty == false ? node.view?.uid : nil) ?? node.id
            let createdAt = row.createdAt.flatMap(MochyJSON.parseISO8601) ?? Date()
            let parts = node.parts ?? []

            if node.role == "tool" {
                // Fold tool_result rows directly into the matching toolCallItem on the preceding assistant message.
                let displayJSON = node.display?.toJSONString()
                for part in parts where part.t == "tool_result" {
                    guard let callId = part.call, let loc = toolCallLocation[callId] else { continue }
                    result[loc.msgIdx].toolCalls[loc.toolIdx].resultText = part.text ?? ""
                    result[loc.msgIdx].toolCalls[loc.toolIdx].status = mapToolStatus(part.status)
                    if let displayJSON {
                        result[loc.msgIdx].toolCalls[loc.toolIdx].displayJSON = displayJSON
                    }
                }
                let resultImages = extractAttachments(from: parts)
                if !resultImages.isEmpty, let firstCall = parts.first(where: { $0.t == "tool_result" })?.call,
                   let loc = toolCallLocation[firstCall] {
                    result[loc.msgIdx].toolCalls[loc.toolIdx].resultImages.append(contentsOf: resultImages)
                }
                continue
            }

            let role = MessageRole(rawValue: node.role) ?? .assistant
            var textParts: [String] = []
            var reasoningParts: [String] = []
            var toolCalls: [ToolCallItem] = []

            for part in parts {
                switch part.t {
                case "text":
                    if let t = part.text { textParts.append(t) }
                case "reasoning":
                    if let t = part.text { reasoningParts.append(t) }
                case "tool_call":
                    let callId = part.call ?? UUID().uuidString
                    let callStatus: ToolCallStatus = (node.superseded == true) ? .notExecuted : .completed
                    toolCalls.append(
                        ToolCallItem(
                            id: callId,
                            name: part.name ?? "",
                            argumentsJSON: part.args ?? "",
                            status: callStatus
                        )
                    )
                default:
                    break
                }
            }

            let attachments = extractAttachments(from: parts)
            let msg = ChatMessageItem(
                id: uid,
                nodeId: node.id,
                rowNo: row.no,
                parentNo: row.parentNo,
                branchId: row.branchId,
                role: role,
                content: textParts.joined(),
                reasoning: reasoningParts.joined(),
                isReasoningStreaming: false,
                reasoningDurationMs: node.reasoningMs,
                attachments: attachments,
                toolCalls: toolCalls,
                usage: node.usage,
                createdAt: createdAt,
                isStreaming: false,
                isIncomplete: node.incomplete ?? false,
                isSuperseded: node.superseded ?? false,
                isHidden: false,
                isNotice: node.view?.notice ?? false,
                senderName: node.origin?.agentName,
                senderModel: node.origin?.model,
                senderMode: node.origin?.mode,
                senderAgentId: node.origin?.agentId,
                siblings: row.siblings
            )
            let msgIdx = result.count
            result.append(msg)
            for (tIdx, tc) in toolCalls.enumerated() {
                toolCallLocation[tc.id] = (msgIdx, tIdx)
            }
        }
        return result
    }

    private static func extractAttachments(from parts: [PartDTO]) -> [MessageAttachment] {
        var out: [MessageAttachment] = []
        for part in parts where part.t == "image" || part.t == "file" {
            out.append(
                MessageAttachment(
                    id: part.ref ?? part.key ?? UUID().uuidString,
                    kind: part.t,
                    key: part.key,
                    mimeType: part.mime ?? (part.t == "image" ? "image/png" : "application/octet-stream"),
                    filename: part.name,
                    size: part.size,
                    url: part.url,
                    inlineBase64: part.data,
                    ref: part.ref,
                    sourceRef: part.sourceRef,
                    quotedRef: part.quotedRef,
                    deleted: part.deleted ?? false
                )
            )
        }
        return out
    }

    private static func mapToolStatus(_ raw: String?) -> ToolCallStatus {
        switch raw {
        case "error", "failed": return .failed
        case "aborted", "cancelled": return .aborted
        default: return .completed
        }
    }
}
