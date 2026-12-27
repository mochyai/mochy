import Foundation

/// Concrete L1 authenticated HTTP/SSE/WebSocket session scope holding the shared `URLSession`,
/// active server origin, bearer token lookup closure, and request-scoped epoch-guarded 401 hook.
@MainActor
public final class APISession {
    public let urlSession: URLSession
    public private(set) var activeOrigin: URL?
    public private(set) var authEpoch: UInt64 = 0
    /// Monotonic generation bumped whenever session origin, auth epoch, or bearer credential
    /// changes so multi-step uploads can abort before falling back onto another account's scope.
    public private(set) var authGeneration: UInt64 = 0
    private let sessionID = UUID()
    private var tokenProvider: () -> String?
    private var onUnauthorized: (@MainActor (_ epoch: UInt64, _ authorization: String?) -> Void)?

    public init(
        urlSession: URLSession = .shared,
        activeOrigin: URL? = nil,
        tokenProvider: @escaping () -> String? = { nil }
    ) {
        self.urlSession = urlSession
        self.activeOrigin = activeOrigin
        self.tokenProvider = tokenProvider
    }

    public func updateScope(
        origin: URL?,
        authEpoch: UInt64 = 0,
        tokenProvider: @escaping () -> String?
    ) {
        let previousOrigin = self.activeOrigin
        let previousEpoch = self.authEpoch
        let previousToken = self.tokenProvider()
        self.activeOrigin = origin
        self.authEpoch = authEpoch
        self.tokenProvider = tokenProvider
        let nextToken = tokenProvider()
        if previousOrigin != origin || previousEpoch != authEpoch || previousToken != nextToken {
            self.authGeneration &+= 1
        }
    }

    public func setUnauthorizedHandler(
        _ handler: (@MainActor (_ epoch: UInt64, _ authorization: String?) -> Void)?
    ) {
        self.onUnauthorized = handler
    }

    public func reportUnauthorized(epoch: UInt64, authorization: String? = nil) {
        guard epoch == authEpoch else { return }
        onUnauthorized?(epoch, authorization)
    }

    public func currentBearerToken() -> String? {
        tokenProvider()
    }

    func currentAuthContext() -> RequestAuthContext? {
        guard activeOrigin != nil,
              let token = tokenProvider(),
              !token.isEmpty else {
            return nil
        }
        return RequestAuthContext(
            sessionID: sessionID,
            epoch: authEpoch,
            authorization: "Bearer \(token)"
        )
    }

    private func unauthorizedReporter() -> @Sendable (UInt64, String) -> Void {
        { [weak self] epoch, authorization in
            Task { @MainActor [weak self] in
                self?.reportUnauthorized(epoch: epoch, authorization: authorization)
            }
        }
    }

    public func authorizedRequest(
        path: String,
        method: String = "GET",
        queryItems: [URLQueryItem] = [],
        body: Data? = nil
    ) throws -> URLRequest {
        guard let origin = activeOrigin else {
            throw MochyAPIError.notAuthenticated
        }
        let normalizedPath = path.hasPrefix("/") ? path : "/\(path)"
        guard var url = URL(string: normalizedPath, relativeTo: origin)?.absoluteURL else {
            throw MochyAPIError.invalidRequest("无效请求路径：\(path)")
        }
        if !queryItems.isEmpty, var comps = URLComponents(url: url, resolvingAgainstBaseURL: true) {
            comps.queryItems = (comps.queryItems ?? []) + queryItems
            if let composed = comps.url {
                url = composed
            }
        }
        return try authorizedRequest(url: url, method: method, body: body)
    }

    public func authorizedRequest(
        url: URL,
        method: String = "GET",
        cachePolicy: URLRequest.CachePolicy = .useProtocolCachePolicy,
        body: Data? = nil
    ) throws -> URLRequest {
        guard let origin = activeOrigin,
              let authContext = currentAuthContext() else {
            throw MochyAPIError.notAuthenticated
        }
        guard Self.sameOrigin(url, origin) else {
            throw MochyAPIError.invalidRequest("拒绝向非当前服务端地址发送认证凭据")
        }
        var request = URLRequest(url: url, cachePolicy: cachePolicy)
        request.httpMethod = method
        request.setValue(authContext.authorization, forHTTPHeaderField: "Authorization")
        if let body {
            request.httpBody = body
            if request.value(forHTTPHeaderField: "Content-Type") == nil {
                request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            }
        }
        HTTPHelper.attachAuthBox(
            RequestAuthBox(
                sessionID: authContext.sessionID,
                epoch: authContext.epoch,
                report: unauthorizedReporter()
            ),
            to: &request
        )
        return request
    }

    private static func sameOrigin(_ lhs: URL, _ rhs: URL) -> Bool {
        let lScheme = lhs.scheme?.lowercased()
        let rScheme = rhs.scheme?.lowercased()
        let lHost = lhs.host?.lowercased()
        let rHost = rhs.host?.lowercased()
        let lPort = lhs.port ?? defaultPort(for: lScheme)
        let rPort = rhs.port ?? defaultPort(for: rScheme)
        return lScheme != nil && lScheme == rScheme && lHost != nil && lHost == rHost && lPort == rPort
    }

    private static func defaultPort(for scheme: String?) -> Int? {
        switch scheme {
        case "http": return 80
        case "https": return 443
        default: return nil
        }
    }
}
