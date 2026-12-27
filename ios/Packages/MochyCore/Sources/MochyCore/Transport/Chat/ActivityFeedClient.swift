import Foundation

/// L1 transport client for conversation activity list pagination, live SSE stream, and branch mutations.
@MainActor
public struct ActivityFeedClient {
    private let session: APISession

    public init(session: APISession) {
        self.session = session
    }

    public func fetchActivityList(
        limit: Int = ActivityStreamHelper.defaultPageLimit,
        after cursor: String? = nil
    ) async throws -> ActivitySnapshotResponse {
        var items = [URLQueryItem(name: "limit", value: String(limit))]
        if let cursor, !cursor.isEmpty {
            items.append(URLQueryItem(name: "after", value: cursor))
        }
        let request = try session.authorizedRequest(
            path: "/api/activity/list",
            method: "GET",
            queryItems: items
        )
        let (data, response) = try await HTTPHelper.perform(session: session.urlSession, request: request)
        try HTTPHelper.validate(data: data, response: response)
        return try HTTPHelper.decode(ActivitySnapshotResponse.self, from: data)
    }

    public func streamActivity(
        limit: Int = ActivityStreamHelper.defaultPageLimit,
        known: [String: Int64] = [:],
        sseClient: SSEClient
    ) throws -> AsyncThrowingStream<SSEEvent, Error> {
        let request = try ActivityStreamHelper.makeStreamRequest(
            session: session,
            limit: limit,
            known: known
        )
        return sseClient.stream(request: request)
    }

    public func setBranchPinned(branchId: String, pinned: Bool) async throws {
        struct PatchBody: Encodable { let pinned: Bool }
        let body = try JSONEncoder().encode(PatchBody(pinned: pinned))
        let encoded = HTTPHelper.encodePathSegment(branchId)
        let req = try session.authorizedRequest(path: "/api/branches/\(encoded)", method: "PATCH", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    public func renameBranch(branchId: String, title: String) async throws {
        struct PatchBody: Encodable { let title: String }
        let body = try JSONEncoder().encode(PatchBody(title: title))
        let encoded = HTTPHelper.encodePathSegment(branchId)
        let req = try session.authorizedRequest(path: "/api/branches/\(encoded)", method: "PATCH", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    public func markBranchRead(branchId: String, upTo: Int64) async throws {
        struct ReadBody: Encodable {
            let upTo: Int64
            private enum CodingKeys: String, CodingKey { case upTo = "up_to" }
        }
        let body = try JSONEncoder().encode(ReadBody(upTo: upTo))
        let encoded = HTTPHelper.encodePathSegment(branchId)
        let req = try session.authorizedRequest(
            path: "/api/activity/branches/\(encoded)/read",
            method: "POST",
            body: body
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    public func markBranchUnread(branchId: String) async throws {
        let encoded = HTTPHelper.encodePathSegment(branchId)
        let req = try session.authorizedRequest(
            path: "/api/activity/branches/\(encoded)/unread",
            method: "POST"
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    public func deleteBranch(branchId: String) async throws {
        let encoded = HTTPHelper.encodePathSegment(branchId)
        let req = try session.authorizedRequest(path: "/api/branches/\(encoded)", method: "DELETE")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }
}
