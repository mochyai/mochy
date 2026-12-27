import Foundation
import os

/// Stateless REST client for chat run admission, history/inbox/question reads, and control actions.
@MainActor
struct ChatAPIClient {
    static let logger = Logger(subsystem: "ai.mochy.ios", category: "ChatAPIClient")
    let session: APISession

    init(session: APISession) {
        self.session = session
    }

    // MARK: - Payloads & Responses

    struct QuotedRefPayload: Encodable, Equatable {
        let node: String
        let idx: Int
    }

    struct WirePartPayload: Encodable, Equatable {
        let t: String
        var text: String? = nil
        var key: String? = nil
        var data: String? = nil
        var mime: String? = nil
        var name: String? = nil
        var size: Int64? = nil
        var quoted: QuotedRefPayload? = nil
    }

    struct MessagePayload: Encodable {
        let content: String?
        let parts: [WirePartPayload]?
    }

    struct AdmitResponse: Decodable {
        let run: String?
        let exec: String?
        let tree: String
        let branch: String
        let item: String?
        let queued: Bool
        let seq: Int64?
        let deliver: String?
        let status: String?
        let key: String?
        let messageId: String?
        let message: InboxMessageDTO?
        let queuedAt: Date?
        let isolated: Bool?

        private enum CodingKeys: String, CodingKey {
            case run, exec, tree, branch, item, queued, seq, deliver, status, key, message, isolated
            case messageId = "message_id"
            case queuedAt = "queued_at"
        }
    }

    struct InboxMessageDTO: Decodable {
        let text: String?
        let images: [InboxImageDTO]?
    }

    struct InboxImageDTO: Decodable {
        let key: String?
        let url: String?
        let data: String?
        let mimeType: String?
        let quotedRef: String?

        private enum CodingKeys: String, CodingKey {
            case key, url, data
            case mimeType = "mime_type"
            case quotedRef = "quoted_ref"
        }
    }

    // MARK: - Message Payload Builder (`web-messages.json`)

    static func buildMessagePayload(text: String, attachments: [MessageAttachment]) -> MessagePayload {
        if attachments.isEmpty { return MessagePayload(content: text, parts: nil) }
        var parts: [WirePartPayload] = []
        if !text.isEmpty { parts.append(WirePartPayload(t: "text", text: text)) }
        for att in attachments {
            if att.kind == "file" {
                if let key = att.key, !key.isEmpty {
                    let size = att.size.flatMap { $0 > 0 ? $0 : nil }
                    parts.append(WirePartPayload(t: "file", key: key, mime: att.mimeType, name: att.filename, size: size))
                }
            } else if let quoted = parseQuotedAttachmentRef(att.quotedRef) {
                parts.append(WirePartPayload(t: "image", quoted: quoted))
            } else if let key = att.key, !key.isEmpty {
                parts.append(WirePartPayload(t: "image", key: key, mime: att.mimeType))
            } else if let data = att.inlineBase64, !data.isEmpty {
                parts.append(WirePartPayload(t: "image", data: data, mime: att.mimeType))
            }
        }
        return MessagePayload(content: nil, parts: parts)
    }

    static func parseQuotedAttachmentRef(_ raw: String?) -> QuotedRefPayload? {
        guard let raw else { return nil }
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard trimmed.hasPrefix("attachment:/") else { return nil }
        let pieces = trimmed.dropFirst("attachment:/".count).split(separator: "/", omittingEmptySubsequences: false)
        guard pieces.count == 2, !pieces[0].isEmpty, let idx = Int(pieces[1]), idx >= 0 else { return nil }
        return QuotedRefPayload(node: String(pieces[0]), idx: idx)
    }

    static func isEncodableQuotedAttachmentRef(_ raw: String?) -> Bool { parseQuotedAttachmentRef(raw) != nil }

    // MARK: - Branch AG-UI Event Stream

    func makeEventStreamRequest(
        branchId: String,
        fromRound: Bool,
        cursor: String?,
        runId: String?
    ) throws -> URLRequest {
        let encodedBranch = HTTPHelper.encodePathSegment(branchId)
        var items = [
            URLQueryItem(name: "profile", value: "3"),
            URLQueryItem(name: "remnant", value: "1"),
        ]
        if fromRound && cursor == nil {
            items.append(URLQueryItem(name: "from", value: "round"))
        }
        if let cursor, !cursor.isEmpty {
            items.append(URLQueryItem(name: "cursor", value: cursor))
        }
        if let runId, !runId.isEmpty {
            items.append(URLQueryItem(name: "run", value: runId))
        }
        var request = try session.authorizedRequest(
            path: "/api/branches/\(encodedBranch)/events",
            method: "GET",
            queryItems: items
        )
        if let cursor, !cursor.isEmpty {
            request.setValue(cursor, forHTTPHeaderField: "Last-Event-ID")
        }
        return request
    }

    func streamBranchEvents(
        branchId: String,
        fromRound: Bool,
        cursor: String?,
        runId: String?,
        sseClient: SSEClient
    ) throws -> AsyncThrowingStream<SSEEvent, Error> {
        let request = try makeEventStreamRequest(
            branchId: branchId,
            fromRound: fromRound,
            cursor: cursor,
            runId: runId
        )
        return sseClient.stream(request: request)
    }

    // MARK: - Reads

    func fetchBranchMessages(branchId: String) async throws -> (treeId: String?, messages: [ChatMessageItem]) {
        let req = try session.authorizedRequest(path: "/api/branches/\(branchId)/messages", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HistoryMapper.decodeBranchMessages(from: data)
    }

    func fetchPendingQuestions(branchId: String) async throws -> [PendingQuestionItem] {
        struct QuestionsEnvelope: Decodable {
            let questions: [PendingQuestionItem]
        }
        let req = try session.authorizedRequest(path: "/api/branches/\(branchId)/questions", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        if resp.statusCode == 404 { return [] }
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(QuestionsEnvelope.self, from: data).questions
    }

    func fetchBranchInbox(branchId: String) async throws -> [InboxQueuedItem] {
        struct InboxEnvelope: Decodable {
            let items: [InboxTurnDTO]
        }
        struct InboxTurnDTO: Decodable {
            let item: String
            let branch: String?
            let seq: Int64?
            let deliver: String?
            let status: String?
            let key: String?
            let messageId: String?
            let message: InboxMessageDTO?
            let queuedAt: Date?
            let isolated: Bool?

            private enum CodingKeys: String, CodingKey {
                case item, branch, seq, deliver, status, key, message, isolated
                case messageId = "message_id"
                case queuedAt = "queued_at"
            }
        }

        let req = try session.authorizedRequest(path: "/api/branches/\(branchId)/inbox", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        if resp.statusCode == 404 { return [] }
        try HTTPHelper.validate(data: data, response: resp)
        let decoded = try HTTPHelper.decode(InboxEnvelope.self, from: data)
        return decoded.items.map { dto in
            let imgs = (dto.message?.images ?? []).map { img in
                MessageAttachment(
                    id: img.key ?? img.url ?? UUID().uuidString,
                    kind: "image",
                    key: img.key,
                    mimeType: img.mimeType ?? "image/png",
                    url: img.url,
                    inlineBase64: img.data,
                    quotedRef: img.quotedRef
                )
            }
            return InboxQueuedItem(
                item: dto.item,
                branchId: dto.branch ?? branchId,
                seq: dto.seq ?? 0,
                deliver: dto.deliver ?? "next_call",
                status: dto.status ?? "queued",
                key: dto.key,
                messageId: dto.messageId,
                text: dto.message?.text ?? "",
                images: imgs,
                queuedAt: dto.queuedAt ?? Date(),
                isolated: dto.isolated ?? false
            )
        }
    }

    // MARK: - Admissions & Run Controls

    func admitNewTree(
        key: String,
        clientId: String,
        message: MessagePayload,
        agent: RunOverrides?
    ) async throws -> AdmitResponse {
        struct Body: Encodable {
            let key: String
            let message: MessagePayload
            let clientId: String
            let agent: RunOverrides?
            private enum CodingKeys: String, CodingKey {
                case key, message, agent
                case clientId = "client_id"
            }
        }
        let body = try MochyJSON.makeEncoder().encode(Body(key: key, message: message, clientId: clientId, agent: agent))
        let req = try session.authorizedRequest(path: "/api/trees", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(AdmitResponse.self, from: data)
    }

    func sendToBranch(
        branchId: String,
        key: String,
        clientId: String,
        message: MessagePayload,
        agent: RunOverrides?,
        queue: Bool
    ) async throws -> AdmitResponse {
        struct Body: Encodable {
            let key: String
            let message: MessagePayload
            let clientId: String
            let agent: RunOverrides?
            let queue: Bool?
            private enum CodingKeys: String, CodingKey {
                case key, message, agent, queue
                case clientId = "client_id"
            }
        }
        let body = try MochyJSON.makeEncoder().encode(
            Body(key: key, message: message, clientId: clientId, agent: agent, queue: queue ? true : nil)
        )
        let req = try session.authorizedRequest(path: "/api/branches/\(branchId)/messages", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(AdmitResponse.self, from: data)
    }

    func cancelBranch(branchId: String) async throws {
        let req = try session.authorizedRequest(path: "/api/branches/\(branchId)/cancel", method: "POST")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    func stopRunByKey(key: String) async throws {
        struct StopBody: Encodable { let key: String }
        let body = try JSONEncoder().encode(StopBody(key: key))
        let req = try session.authorizedRequest(path: "/api/runs/stop", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    func continueBranch(branchId: String, key: String, agent: RunOverrides?) async throws -> AdmitResponse {
        struct ContinueBody: Encodable {
            let key: String
            let agent: RunOverrides?
        }
        let body = try MochyJSON.makeEncoder().encode(ContinueBody(key: key, agent: agent))
        let req = try session.authorizedRequest(path: "/api/branches/\(branchId)/continue", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(AdmitResponse.self, from: data)
    }

    func regenerateBranch(
        branchId: String,
        treeId: String?,
        atNo: Int64?,
        key: String,
        agent: RunOverrides?
    ) async throws -> AdmitResponse {
        struct RegenBody: Encodable {
            let key: String
            let tree: String?
            let atNo: Int64?
            let agent: RunOverrides?
            private enum CodingKeys: String, CodingKey {
                case key, tree, agent
                case atNo = "at_no"
            }
        }
        let body = try MochyJSON.makeEncoder().encode(
            RegenBody(key: key, tree: treeId, atNo: atNo, agent: agent)
        )
        let req = try session.authorizedRequest(path: "/api/branches/\(branchId)/regenerate", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(AdmitResponse.self, from: data)
    }

    func forkTree(
        treeId: String,
        parentNodeId: String?,
        fromRoot: Bool = false,
        key: String,
        message: MessagePayload,
        agent: RunOverrides?
    ) async throws -> AdmitResponse {
        struct ForkBody: Encodable {
            let key: String
            let message: MessagePayload
            let from: String?
            let fromRoot: Bool?
            let agent: RunOverrides?

            private enum CodingKeys: String, CodingKey {
                case key, message, from, agent
                case fromRoot = "from_root"
            }
        }
        let body = try MochyJSON.makeEncoder().encode(
            ForkBody(
                key: key,
                message: message,
                from: fromRoot ? nil : parentNodeId,
                fromRoot: fromRoot ? true : nil,
                agent: agent
            )
        )
        let req = try session.authorizedRequest(path: "/api/trees/\(treeId)/fork", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(AdmitResponse.self, from: data)
    }

    func compactBranch(
        branchId: String,
        key: String,
        agent: RunOverrides? = nil
    ) async throws -> AdmitResponse {
        struct CompactBody: Encodable {
            let key: String
            let agent: RunOverrides?
        }
        let encodedBranch = HTTPHelper.encodePathSegment(branchId)
        let body = try MochyJSON.makeEncoder().encode(CompactBody(key: key, agent: agent))
        let req = try session.authorizedRequest(
            path: "/api/branches/\(encodedBranch)/compact",
            method: "POST",
            body: body
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(AdmitResponse.self, from: data)
    }
}
