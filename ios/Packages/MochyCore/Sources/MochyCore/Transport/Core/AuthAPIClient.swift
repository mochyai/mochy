import Foundation
import os

/// L1 transport client for PKCE token exchange, userinfo verification, and best-effort server logout.
@MainActor
public struct AuthAPIClient {
    private static let logger = Logger(subsystem: "ai.mochy.ios", category: "AuthAPIClient")
    private let session: APISession

    public init(session: APISession) {
        self.session = session
    }

    private struct TokenExchangeResponse: Decodable {
        let accessToken: String
        let tokenType: String?
        let expiresIn: Int?

        private enum CodingKeys: String, CodingKey {
            case accessToken = "access_token"
            case tokenType = "token_type"
            case expiresIn = "expires_in"
        }
    }

    public func exchangeAuthorizationCode(
        session pkceSession: PKCELoginSession,
        code: String
    ) async throws -> String {
        guard let url = URL(string: "/api/auth/token", relativeTo: pkceSession.origin)?.absoluteURL else {
            throw ServerConnectError.invalidURL
        }
        var request = URLRequest(url: url)
        request.httpMethod = "POST"
        request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        request.setValue("application/json", forHTTPHeaderField: "Accept")
        let payload: [String: String] = [
            "grant_type": "authorization_code",
            "code": code,
            "code_verifier": pkceSession.codeVerifier,
            "redirect_uri": pkceSession.redirectURI,
            "client_id": pkceSession.clientID,
        ]
        request.httpBody = try JSONSerialization.data(withJSONObject: payload)

        let data: Data
        let response: HTTPURLResponse
        do {
            (data, response) = try await HTTPHelper.perform(session: session.urlSession, request: request)
        } catch {
            if error is CancellationError { throw error }
            throw ServerConnectError.unreachable(error.localizedDescription)
        }
        guard (200..<300).contains(response.statusCode) else {
            let envelope: APIErrorEnvelope?
            do {
                envelope = try JSONDecoder().decode(APIErrorEnvelope.self, from: data)
            } catch {
                envelope = nil
            }
            throw ServerConnectError.authFailed(envelope?.message ?? envelope?.error ?? "HTTP \(response.statusCode)")
        }
        let parsed = try HTTPHelper.decode(TokenExchangeResponse.self, from: data)
        guard !parsed.accessToken.isEmpty else {
            throw ServerConnectError.authFailed("服务端未返回访问令牌")
        }
        return parsed.accessToken
    }

    public func fetchUserInfo(origin: URL, token: String) async throws -> UserInfo {
        guard let url = URL(string: "/api/auth/userinfo", relativeTo: origin)?.absoluteURL else {
            throw ServerConnectError.invalidURL
        }
        var request = URLRequest(url: url)
        request.httpMethod = "GET"
        request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        request.setValue("application/json", forHTTPHeaderField: "Accept")

        let (data, response) = try await HTTPHelper.perform(session: session.urlSession, request: request)
        if response.statusCode == 401 {
            throw MochyAPIError.httpStatus(401, code: "unauthenticated", message: "未登录")
        }
        try HTTPHelper.validate(data: data, response: response)
        return try HTTPHelper.decode(UserInfo.self, from: data)
    }

    /// Best-effort `POST /api/auth/logout` before clearing local credentials.
    public func postLogout(origin: URL, token: String) async {
        guard !token.isEmpty,
              let url = URL(string: "/api/auth/logout", relativeTo: origin)?.absoluteURL else {
            return
        }
        var request = URLRequest(url: url)
        request.httpMethod = "POST"
        request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        do {
            let (_, response) = try await session.urlSession.data(for: request)
            if let http = response as? HTTPURLResponse, !(200..<300).contains(http.statusCode) {
                Self.logger.debug("Best-effort server logout returned HTTP \(http.statusCode)")
            }
        } catch {
            Self.logger.debug("Best-effort server logout failed: \(error.localizedDescription)")
        }
    }
}
