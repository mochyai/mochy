import Foundation

/// Cache policy alias exposed to L2 Stores without leaking raw `URLRequest` tokens outside Transport.
public typealias MediaCachePolicy = URLRequest.CachePolicy

/// L1 transport client for raw media and avatar byte fetches.
@MainActor
public struct MediaDataClient {
    private let session: APISession

    public init(session: APISession) {
        self.session = session
    }

    /// Fetches raw bytes from `url`, routing first-party authenticated requests through
    /// `APISession` and `HTTPHelper` while leaving external unauthenticated URLs untouched.
    public func fetchData(
        from url: URL,
        requiresAuth: Bool = true,
        cachePolicy: MediaCachePolicy = .useProtocolCachePolicy
    ) async throws -> (Data, URLResponse) {
        if requiresAuth {
            let request = try session.authorizedRequest(url: url, method: "GET", cachePolicy: cachePolicy)
            return try await HTTPHelper.perform(session: session.urlSession, request: request)
        }
        var request = URLRequest(url: url)
        request.cachePolicy = cachePolicy
        return try await session.urlSession.data(for: request)
    }
}
