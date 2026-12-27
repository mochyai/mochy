import Foundation
import Synchronization
import XCTest
@testable import MochyCore

final class PKCEAndSessionStoreTests: XCTestCase {
    func testPKCERFC7636Vector() throws {
        // RFC 7636 Appendix B official test vector
        let verifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
        let expectedChallenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
        XCTAssertEqual(PKCE.s256Challenge(for: verifier), expectedChallenge)

        let session = try PKCE.makeSession(
            origin: URL(string: "https://chat.example.test")!,
            verifier: verifier,
            state: "st_123"
        )
        let comps = try XCTUnwrap(URLComponents(url: session.authorizeURL, resolvingAgainstBaseURL: false))
        XCTAssertEqual(comps.path, "/api/auth/authorize")
        let map = Dictionary(uniqueKeysWithValues: (comps.queryItems ?? []).map { ($0.name, $0.value ?? "") })
        XCTAssertEqual(map["response_type"], "code")
        XCTAssertEqual(map["client_id"], "mochy-ios")
        XCTAssertEqual(map["redirect_uri"], "mochy://auth/callback")
        XCTAssertEqual(map["code_challenge"], expectedChallenge)
        XCTAssertEqual(map["code_challenge_method"], "S256")
        XCTAssertEqual(map["state"], "st_123")
    }

    func testCapabilitiesResilientDecodingWithoutPush() throws {
        let legacyJSON = """
        {
          "form": "single",
          "identity": "builtin",
          "sandboxes": ["docker"],
          "web_search": true,
          "blob_public_url": false,
          "cloud_space": true,
          "memory": true
        }
        """.data(using: .utf8)!

        let caps = try MochyJSON.makeDecoder().decode(DeploymentCapabilities.self, from: legacyJSON)
        XCTAssertEqual(caps.form, "single")
        XCTAssertEqual(caps.identity, "builtin")
        XCTAssertEqual(caps.sandboxes, ["docker"])
        XCTAssertTrue(caps.webSearch)
        XCTAssertTrue(caps.cloudSpace)
        XCTAssertTrue(caps.memory)
        XCTAssertFalse(caps.push)

        let withPushJSON = """
        {"form":"cloud","identity":"oidc","sandboxes":[],"web_search":false,"blob_public_url":true,"cloud_space":false,"memory":false,"push":true}
        """.data(using: .utf8)!
        let capsPush = try MochyJSON.makeDecoder().decode(DeploymentCapabilities.self, from: withPushJSON)
        XCTAssertTrue(capsPush.push)
        XCTAssertTrue(capsPush.blobPublicURL)
    }

    @MainActor
    func testNormalizeOriginAndRejectLocalMode() async throws {
        let host = "local-probe-\(UUID().uuidString.prefix(8).lowercased()).test"
        MockURLProtocol.register(host: host) { req in
            let body = #"{"form":"desktop","identity":"local","sandboxes":[]}"#.data(using: .utf8)!
            return (makeHTTPResponse(url: req.url!, statusCode: 200), body)
        }
        defer { MockURLProtocol.unregister(host: host) }

        let defaults = UserDefaults(suiteName: "mochy.test.\(UUID().uuidString)")!
        let store = AppSessionStore(
            credentialStore: InMemoryCredentialStore(),
            userDefaults: defaults,
            apiSession: APISession(urlSession: MockURLProtocol.makeSession()),
            storageKeyPrefix: "test"
        )

        let normalized = try store.normalizeOrigin("  \(host)/chat?x=1  ")
        XCTAssertEqual(normalized.absoluteString, "https://\(host)")
        XCTAssertThrowsError(try store.normalizeOrigin("ftp://example.com"))
        XCTAssertThrowsError(try store.normalizeOrigin("https://user:pass@example.com"))

        do {
            _ = try await store.probeServer(normalized)
            XCTFail("Expected localModeUnsupported")
        } catch let error as ServerConnectError {
            XCTAssertEqual(error, .localModeUnsupported)
        }
    }

    @MainActor
    func testCompletePKCELoginAndRefresh401VsNetworkError() async throws {
        let host = "pkce-\(UUID().uuidString.prefix(8)).test"
        let userInfoStatus = LockedBox<Int>(200)
        let shouldThrowNetwork = LockedBox<Bool>(false)

        MockURLProtocol.register(host: host) { req in
            let path = req.url?.path ?? ""
            switch path {
            case "/api/auth/token":
                let body = #"{"access_token":"tok_abc123","token_type":"Bearer","expires_in":86400}"#.data(using: .utf8)!
                return (makeHTTPResponse(url: req.url!, statusCode: 200), body)
            case "/api/capabilities":
                let body = #"{"form":"single","identity":"builtin","sandboxes":[],"push":true}"#.data(using: .utf8)!
                return (makeHTTPResponse(url: req.url!, statusCode: 200), body)
            case "/api/auth/userinfo":
                if shouldThrowNetwork.get() {
                    throw URLError(.timedOut)
                }
                let status = userInfoStatus.get()
                if status == 401 {
                    return (makeHTTPResponse(url: req.url!, statusCode: 401), #"{"error":"unauthenticated"}"#.data(using: .utf8)!)
                }
                let body = #"{"sub":"u_1","email":"alice@example.com","email_verified":true,"name":"Alice","is_admin":true}"#.data(using: .utf8)!
                return (makeHTTPResponse(url: req.url!, statusCode: 200), body)
            case "/api/auth/logout":
                return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let creds = InMemoryCredentialStore()
        let defaults = UserDefaults(suiteName: "mochy.test.\(UUID().uuidString)")!
        let store = AppSessionStore(
            credentialStore: creds,
            userDefaults: defaults,
            apiSession: APISession(urlSession: MockURLProtocol.makeSession()),
            storageKeyPrefix: "test"
        )
        var probedCaps: DeploymentCapabilities?
        store.onCapabilitiesProbed = { caps, _ in probedCaps = caps }

        let origin = URL(string: "https://\(host)")!
        let pkce = try store.beginPKCELogin(for: origin)

        // State mismatch must fail.
        let badCallback = URL(string: "mochy://auth/callback?code=c1&state=wrong")!
        do {
            try await store.completePKCELogin(session: pkce, callbackURL: badCallback)
            XCTFail("Expected state mismatch error")
        } catch let err as ServerConnectError {
            guard case .authFailed = err else { return XCTFail("Wrong error: \(err)") }
        }

        // Valid callback succeeds.
        let goodCallback = URL(string: "mochy://auth/callback?code=c1&state=\(pkce.state)")!
        try await store.completePKCELogin(session: pkce, callbackURL: goodCallback, serverName: "Home")

        XCTAssertEqual(store.currentBearerToken(), "tok_abc123")
        XCTAssertEqual(probedCaps?.push, true)
        XCTAssertEqual(probedCaps?.cloudSpace, true)
        XCTAssertEqual(store.servers.count, 1)
        guard case .ready(let profile, let user, let isProvisional) = store.state else {
            return XCTFail("Expected .ready state")
        }
        XCTAssertEqual(profile.name, "Home")
        XCTAssertEqual(user.sub, "u_1")
        XCTAssertFalse(isProvisional)

        // Network error on background refresh MUST keep cached user (navigation.md §4).
        shouldThrowNetwork.set(true)
        await store.refreshIdentityInBackground()
        guard case .ready(_, let keptUser, let provisional) = store.state else {
            return XCTFail("Network error must NOT sign out")
        }
        XCTAssertEqual(keptUser.sub, "u_1")
        XCTAssertTrue(provisional)

        // HTTP 401 MUST sign out and clear credential.
        shouldThrowNetwork.set(false)
        userInfoStatus.set(401)
        await store.refreshIdentityInBackground()
        guard case .signedOut(let signedOutServer, _) = store.state else {
            return XCTFail("Expected .signedOut on 401")
        }
        XCTAssertEqual(signedOutServer.id, profile.id)
        XCTAssertNil(store.currentBearerToken())
    }
}

final class LockedBox<T: Sendable>: Sendable {
    private let storage: Mutex<T>

    init(_ value: T) {
        self.storage = Mutex(value)
    }

    func get() -> T {
        storage.withLock { $0 }
    }

    func set(_ newValue: T) {
        storage.withLock { $0 = newValue }
    }
}
