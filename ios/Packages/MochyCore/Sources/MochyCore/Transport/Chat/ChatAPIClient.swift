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

}
