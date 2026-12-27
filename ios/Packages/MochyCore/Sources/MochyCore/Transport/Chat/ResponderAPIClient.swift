import Foundation

/// Shared wire transport and decoding for `GET /api/models/{id}/route-preview` so both
/// `ResponderAPIClient` and `SettingsAdminClient` use identical path encoding and decoding.
@MainActor
enum RoutePreviewTransport {
    struct WireHop: Decodable {
        let channel: String
        let key: String?
        let name: String?
        let upstream: String?
        let location: APIChannelLocation?
        let available: Bool?
        let reason: String?
        let sticky: Bool?
        let stickyExpiresInMs: Int?

        private enum CodingKeys: String, CodingKey {
            case channel, key, name, upstream, location, available, reason, sticky
            case stickyExpiresInMs = "sticky_expires_in_ms"
        }
    }

    struct WireEnvelope: Decodable {
        let hops: [WireHop]?
        let thinking: String?
    }

    static func makeRequest(
        session: APISession,
        modelId: String,
        branchId: String? = nil,
        thinking: String? = nil
    ) throws -> URLRequest {
        var items: [URLQueryItem] = []
        if let branchId, !branchId.isEmpty {
            items.append(URLQueryItem(name: "branch", value: branchId))
        }
        if let thinking, !thinking.isEmpty {
            items.append(URLQueryItem(name: "thinking", value: thinking))
        }
        let encodedId = HTTPHelper.encodePathSegment(modelId)
        return try session.authorizedRequest(
            path: "/api/models/\(encodedId)/route-preview",
            method: "GET",
            queryItems: items
        )
    }

    static func fetchRaw(
        session: APISession,
        modelId: String,
        branchId: String? = nil,
        thinking: String? = nil,
        emptyOnNotFoundOrConflict: Bool = false
    ) async throws -> WireEnvelope {
        let request = try makeRequest(
            session: session,
            modelId: modelId,
            branchId: branchId,
            thinking: thinking
        )
        let (data, response) = try await HTTPHelper.perform(session: session.urlSession, request: request)
        if emptyOnNotFoundOrConflict && (response.statusCode == 404 || response.statusCode == 409) {
            return WireEnvelope(hops: [], thinking: nil)
        }
        try HTTPHelper.validate(data: data, response: response)
        return try HTTPHelper.decode(WireEnvelope.self, from: data)
    }
}

/// L1 transport client for composer responder catalogs (`/api/models`, `/api/agents`, and route previews).
@MainActor
public struct ResponderAPIClient {
    private let session: APISession

    public init(session: APISession) {
        self.session = session
    }

    public func fetchModels() async throws -> [ModelEntry] {
        let req = try session.authorizedRequest(path: "/api/models", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode([ModelEntry].self, from: data)
    }

    public func fetchAgents() async throws -> AgentsListResponse {
        let req = try session.authorizedRequest(path: "/api/agents", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(AgentsListResponse.self, from: data)
    }

    public func fetchRoutePreview(
        modelId: String,
        branchId: String? = nil,
        thinking: String? = nil
    ) async throws -> DraftRoutePreview {
        let wire = try await RoutePreviewTransport.fetchRaw(
            session: session,
            modelId: modelId,
            branchId: branchId,
            thinking: thinking
        )
        let hops = (wire.hops ?? []).map { hop in
            RouteHop(
                channel: hop.channel,
                key: hop.key ?? "",
                name: hop.name ?? hop.channel,
                upstream: hop.upstream ?? "",
                available: hop.available ?? false,
                reason: hop.reason,
                sticky: hop.sticky ?? false
            )
        }
        return DraftRoutePreview(hops: hops, thinking: wire.thinking)
    }
}
