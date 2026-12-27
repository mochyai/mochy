import CryptoKit
import Foundation
import Security

public enum PKCE {
    public static let defaultClientID = "mochy-ios"
    public static let nativeRedirectURI = "mochy://auth/callback"

    /// Generates a cryptographically random URL-safe base64 string (RFC 7636) from `byteCount` random bytes.
    public static func generateRandomBase64URL(byteCount: Int = 32) -> String {
        var bytes = [UInt8](repeating: 0, count: max(16, byteCount))
        let status = SecRandomCopyBytes(kSecRandomDefault, bytes.count, &bytes)
        if status != errSecSuccess {
            for i in bytes.indices {
                bytes[i] = UInt8.random(in: 0...255)
            }
        }
        return base64URLEncode(Data(bytes))
    }

    /// Computes RFC 7636 S256 code challenge: BASE64URL-ENCODE(SHA256(ASCII(verifier))).
    public static func s256Challenge(for verifier: String) -> String {
        let digest = SHA256.hash(data: Data(verifier.utf8))
        return base64URLEncode(Data(digest))
    }

    public static func base64URLEncode(_ data: Data) -> String {
        data.base64EncodedString()
            .replacingOccurrences(of: "+", with: "-")
            .replacingOccurrences(of: "/", with: "_")
            .replacingOccurrences(of: "=", with: "")
    }

    public static func makeSession(
        origin: URL,
        clientID: String = defaultClientID,
        redirectURI: String = nativeRedirectURI,
        verifier: String? = nil,
        state: String? = nil
    ) throws -> PKCELoginSession {
        let codeVerifier = verifier ?? generateRandomBase64URL(byteCount: 32)
        let csrfState = state ?? generateRandomBase64URL(byteCount: 24)
        let challenge = s256Challenge(for: codeVerifier)

        guard var components = URLComponents(url: origin, resolvingAgainstBaseURL: false) else {
            throw ServerConnectError.invalidURL
        }
        components.path = "/api/auth/authorize"
        components.queryItems = [
            URLQueryItem(name: "response_type", value: "code"),
            URLQueryItem(name: "client_id", value: clientID),
            URLQueryItem(name: "redirect_uri", value: redirectURI),
            URLQueryItem(name: "code_challenge", value: challenge),
            URLQueryItem(name: "code_challenge_method", value: "S256"),
            URLQueryItem(name: "state", value: csrfState),
        ]
        guard let authorizeURL = components.url else {
            throw ServerConnectError.invalidURL
        }
        return PKCELoginSession(
            origin: origin,
            authorizeURL: authorizeURL,
            state: csrfState,
            codeVerifier: codeVerifier,
            clientID: clientID,
            redirectURI: redirectURI
        )
    }

    public static func extractAuthorizationCode(
        from callbackURL: URL,
        expectedState: String
    ) throws -> String {
        guard let components = URLComponents(url: callbackURL, resolvingAgainstBaseURL: false) else {
            throw ServerConnectError.authFailed("回调地址无效")
        }
        let items = components.queryItems ?? []
        func value(_ name: String) -> String? {
            items.first(where: { $0.name == name })?.value
        }

        if let error = value("error"), !error.isEmpty {
            let desc = value("error_description")
            throw ServerConnectError.authFailed(desc?.isEmpty == false ? desc! : error)
        }
        guard let returnedState = value("state"), returnedState == expectedState else {
            throw ServerConnectError.authFailed("登录状态校验失败，请重试")
        }
        guard let code = value("code"), !code.isEmpty else {
            throw ServerConnectError.authFailed("缺少授权码")
        }
        return code
    }
}
