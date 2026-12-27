import Foundation

/// Unauthenticated client for `GET /api/capabilities` and `GET /api/health`.
public struct CapabilitiesClient: Sendable {
    private let urlSession: URLSession

    public init(urlSession: URLSession = .shared) {
        self.urlSession = urlSession
    }

    @MainActor
    public init(session: APISession) {
        self.urlSession = session.urlSession
    }

    /// Fetches deployment metadata without credentials or cookies, matching `capabilitiesApi.ts`.
    public func fetch(origin: URL) async throws -> DeploymentCapabilities {
        guard let url = URL(string: "/api/capabilities", relativeTo: origin)?.absoluteURL else {
            throw MochyAPIError.invalidRequest("无效的服务器地址：\(origin.absoluteString)")
        }
        var request = URLRequest(url: url)
        request.httpMethod = "GET"
        request.httpShouldHandleCookies = false
        request.setValue("application/json", forHTTPHeaderField: "Accept")

        let (data, response) = try await HTTPHelper.perform(session: urlSession, request: request)
        try HTTPHelper.validate(data: data, response: response)
        return try HTTPHelper.decode(DeploymentCapabilities.self, from: data)
    }

    /// Calls `GET /api/health` on `origin` and returns the trimmed `version` string if present.
    public func fetchHealthVersion(
        origin: URL,
        timeoutInterval: TimeInterval = 3
    ) async throws -> String? {
        guard let url = URL(string: "/api/health", relativeTo: origin)?.absoluteURL else {
            return nil
        }
        var request = URLRequest(url: url)
        request.httpMethod = "GET"
        request.httpShouldHandleCookies = false
        request.timeoutInterval = timeoutInterval
        let (data, response) = try await HTTPHelper.perform(session: urlSession, request: request)
        try HTTPHelper.validate(data: data, response: response)
        struct HealthBody: Decodable {
            let version: String?
        }
        let body = try HTTPHelper.decode(HealthBody.self, from: data)
        let trimmed = body.version?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        return trimmed.isEmpty ? nil : trimmed
    }
}
