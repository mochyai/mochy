import Foundation
import XCTest
@testable import MochyCore

final class TransportAndPersistenceTests: XCTestCase {
    @MainActor
    private func makeSignedInSession(host: String, token: String = "tok_test") async throws -> AppSessionStore {
        let defaults = UserDefaults(suiteName: "mochy.tp.\(UUID().uuidString)")!
        let session = AppSessionStore(
            credentialStore: InMemoryCredentialStore(),
            userDefaults: defaults,
            apiSession: APISession(urlSession: MockURLProtocol.makeSession()),
            storageKeyPrefix: "tp.\(UUID().uuidString.prefix(6))"
        )
        try await session.signInWithToken(origin: URL(string: "https://\(host)")!, token: token)
        return session
    }

    // MARK: - APISession Concrete Transport Scope

    @MainActor
    func testAPISessionScopeAndAuthorizedRequests() throws {
        let apiSession = APISession(
            urlSession: MockURLProtocol.makeSession(),
            activeOrigin: URL(string: "https://mock.mochy.local"),
            tokenProvider: { "test-bearer-token" }
        )

        let streamReq = try ActivityStreamHelper.makeStreamRequest(session: apiSession, limit: 25)
        XCTAssertEqual(streamReq.httpMethod, "POST")
        XCTAssertEqual(streamReq.value(forHTTPHeaderField: "Authorization"), "Bearer test-bearer-token")
        XCTAssertEqual(streamReq.value(forHTTPHeaderField: "Accept"), "text/event-stream")

        let adminClient = SettingsAdminClient(session: apiSession)
        let avatarURL = adminClient.userAvatarURL(sub: "user-1", version: 3)
        XCTAssertEqual(avatarURL?.absoluteString, "https://mock.mochy.local/api/user/user-1/avatar?v=3")

        apiSession.updateScope(origin: nil, tokenProvider: { nil })
        XCTAssertThrowsError(try apiSession.authorizedRequest(path: "/api/models")) { err in
            XCTAssertEqual(err as? MochyAPIError, .notAuthenticated)
        }
    }

    // MARK: - MediaDataClient, CapabilitiesClient Health Version & Store Facades

    @MainActor
    func testMediaDataAndCapabilitiesHealthVersionFacades() async throws {
        let host = "media-\(UUID().uuidString.prefix(8).lowercased()).test"
        MockURLProtocol.register(host: host) { req in
            switch req.url?.path ?? "" {
            case "/api/capabilities":
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin","push":true}"#.utf8))
            case "/api/auth/userinfo":
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"Alice"}"#.utf8))
            case "/api/user/u1/avatar":
                let auth = req.value(forHTTPHeaderField: "Authorization")
                if auth == "Bearer tok_media" {
                    return (makeHTTPResponse(url: req.url!, headers: ["Content-Type": "image/png"]), Data([0x89, 0x50]))
                }
                return (makeHTTPResponse(url: req.url!, statusCode: 401), Data())
            case "/public/img.png":
                XCTAssertNil(req.value(forHTTPHeaderField: "Authorization"))
                return (makeHTTPResponse(url: req.url!, headers: ["Content-Type": "image/png"]), Data([0x01, 0x02]))
            case "/api/health":
                return (makeHTTPResponse(url: req.url!), Data(#"{"status":"ok","version":"  abc1234def  "}"#.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeSignedInSession(host: host, token: "tok_media")

        let (avatarBytes, avatarResp) = try await session.fetchMediaData(
            from: URL(string: "https://\(host)/api/user/u1/avatar")!,
            requiresAuth: true
        )
        XCTAssertEqual((avatarResp as? HTTPURLResponse)?.statusCode, 200)
        XCTAssertEqual(avatarBytes, Data([0x89, 0x50]))

        let (pubBytes, _) = try await session.fetchMediaData(
            from: URL(string: "https://\(host)/public/img.png")!,
            requiresAuth: false,
            cachePolicy: .returnCacheDataElseLoad
        )
        XCTAssertEqual(pubBytes, Data([0x01, 0x02]))

        let capsStore = CapabilitiesStore(
            session: session,
            userDefaults: UserDefaults(suiteName: "mochy.capsver.\(UUID().uuidString)")!
        )
        let version = await capsStore.fetchServerVersion()
        XCTAssertEqual(version, "abc1234def")
    }

    // MARK: - AttachmentUploader Raw Upload Sanitization & ChatSessionStore Facade

    @MainActor
    func testAttachmentUploaderRawFileSanitizesFilenameAndValidatesHTTP() async throws {
        let host = "upload-\(UUID().uuidString.prefix(8).lowercased()).test"
        let capturedBody = LockedBox<Data?>(nil)
        MockURLProtocol.register(host: host) { req in
            switch req.url?.path ?? "" {
            case "/api/capabilities":
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case "/api/auth/userinfo":
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"Alice"}"#.utf8))
            case "/api/files/upload":
                XCTAssertTrue((req.value(forHTTPHeaderField: "Content-Type") ?? "").hasPrefix("multipart/form-data; boundary="))
                capturedBody.set(req.httpBody)
                return (makeHTTPResponse(url: req.url!), Data(#"{"s3_key":"u/o1/doc.txt"}"#.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeSignedInSession(host: host, token: "tok_up")
        let chatStore = ChatSessionStore(
            session: session,
            userDefaults: UserDefaults(suiteName: "mochy.rawup.\(UUID().uuidString)")!
        )
        let trickyName = "bad\\file\"name\r\ninject.txt"
        let key = try await chatStore.uploadRawAttachment(
            data: Data("hello".utf8),
            filename: trickyName,
            mimeType: "text/plain"
        )
        XCTAssertEqual(key, "u/o1/doc.txt")

        let bodyText = try XCTUnwrap(String(data: try XCTUnwrap(capturedBody.get()), encoding: .utf8))
        XCTAssertTrue(bodyText.contains(#"filename="bad_file_name__inject.txt""#))
        XCTAssertFalse(bodyText.contains("name\r\ninject"))
    }

    // MARK: - Route-Preview Encoding for Model IDs Containing `/`

    @MainActor
    func testResponderAPIClientRoutePreviewEncodesSlashInModelID() async throws {
        let host = "route-\(UUID().uuidString.prefix(8).lowercased()).test"
        let capturedURLString = LockedBox<String?>(nil)
        MockURLProtocol.register(host: host) { req in
            let urlString = req.url?.absoluteString ?? ""
            if urlString.contains("/route-preview") {
                capturedURLString.set(urlString)
                let body = #"{"hops":[{"channel":"ch_1","key":"openai","name":"OpenAI","upstream":"gpt-5","available":true}],"thinking":"high"}"#
                return (makeHTTPResponse(url: req.url!), Data(body.utf8))
            }
            return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
        }
        defer { MockURLProtocol.unregister(host: host) }

        let apiSession = APISession(
            urlSession: MockURLProtocol.makeSession(),
            activeOrigin: URL(string: "https://\(host)")!,
            tokenProvider: { "tok_route" }
        )
        let client = ResponderAPIClient(session: apiSession)
        let preview = try await client.fetchRoutePreview(
            modelId: "openai/gpt-5",
            branchId: "b1",
            thinking: "high"
        )
        XCTAssertEqual(preview.hops.first?.name, "OpenAI")
        let sentURL = try XCTUnwrap(capturedURLString.get())
        XCTAssertTrue(
            sentURL.contains("/api/models/openai%2Fgpt-5/route-preview"),
            "Expected slash-encoded model ID in URL, got: \(sentURL)"
        )
    }

    // MARK: - Pure L0 ToolSourceDecoding

    func testToolSourceDecodingUnescapesValidJSONStringsAndUnicode() {
        XCTAssertEqual(
            ToolSourceDecoding.unescapeJSONString(#""line1\nline2\t\"ok\"\\\/\b\f\r""#),
            "line1\nline2\t\"ok\"\\/\u{0008}\u{000C}\r"
        )
        XCTAssertEqual(ToolSourceDecoding.unescapeJSONString(#""\u4E2D\u6587""#), "中文")
        XCTAssertEqual(ToolSourceDecoding.unescapeJSONString(#""rocket:\uD83D\uDE80""#), "rocket:🚀")
        XCTAssertEqual(ToolSourceDecoding.unescapeJSONString(#""""#), "")
        XCTAssertNil(ToolSourceDecoding.unescapeJSONString("not-a-json-string"))
        XCTAssertNil(ToolSourceDecoding.unescapeJSONString(#""unterminated"#))
        XCTAssertNil(ToolSourceDecoding.unescapeJSONString(#""bad\xescape""#))
        XCTAssertNil(ToolSourceDecoding.unescapeJSONString(#""\uD83D""#))
        XCTAssertNil(ToolSourceDecoding.unescapeJSONString(#""\uDE80""#))
        XCTAssertNil(ToolSourceDecoding.unescapeJSONString("\"raw\nnewline\""))
    }

    // MARK: - AskUser Draft Store, ChatSessionStore Facade & ThemeDefaultsStore

    @MainActor
    func testAskUserDraftsViaChatStoreAndThemeDefaultsStore() {
        let suiteName = "mochy.draft.test.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        defer { defaults.removePersistentDomain(forName: suiteName) }

        let session = AppSessionStore(
            credentialStore: InMemoryCredentialStore(),
            userDefaults: defaults,
            apiSession: APISession(urlSession: MockURLProtocol.makeSession())
        )
        let chatStore = ChatSessionStore(session: session, userDefaults: defaults)
        XCTAssertNil(chatStore.loadAskUserDraft(questionId: "q_42"))

        let record = AskUserDraftRecord(
            selected: [0: ["Option A", "Option B"]],
            otherChosen: [1: true],
            customText: [1: "Custom answer"]
        )
        chatStore.saveAskUserDraft(record, questionId: "q_42")
        XCTAssertEqual(chatStore.loadAskUserDraft(questionId: "q_42"), record)

        chatStore.clearAskUserDraft(questionId: "q_42")
        XCTAssertNil(chatStore.loadAskUserDraft(questionId: "q_42"))

        let themeSuite = "mochy.theme.test.\(UUID().uuidString)"
        let fallbackSuite = "mochy.theme.fallback.\(UUID().uuidString)"
        let fallbackDefaults = UserDefaults(suiteName: fallbackSuite)!
        defer {
            UserDefaults(suiteName: themeSuite)?.removePersistentDomain(forName: themeSuite)
            fallbackDefaults.removePersistentDomain(forName: fallbackSuite)
        }
        XCTAssertEqual(ThemeDefaultsStore.loadAccentPreset(suiteName: themeSuite, fallback: fallbackDefaults), .violet)
        ThemeDefaultsStore.saveAccentPreset(.pine, suiteName: themeSuite)
        XCTAssertEqual(ThemeDefaultsStore.loadAccentPreset(suiteName: themeSuite, fallback: fallbackDefaults), .pine)
    }

    // MARK: - Store State Sync (EnvironmentsStore.confirmPair & SettingsAdminStore Bindings)

    @MainActor
    func testEnvironmentsConfirmPairRefreshesMachinesAndMakesTerminalController() async throws {
        let host = "pair-\(UUID().uuidString.prefix(8).lowercased()).test"
        let paired = LockedBox<Bool>(false)
        MockURLProtocol.register(host: host) { req in
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/capabilities"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin","machines_enabled":true}"#.utf8))
            case ("GET", "/api/auth/userinfo"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"Alice"}"#.utf8))
            case ("GET", "/api/environments"):
                return (makeHTTPResponse(url: req.url!), Data("[]".utf8))
            case ("GET", "/api/machines/host"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"pairing":true}"#.utf8))
            case ("GET", "/api/environment/default"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"machine_id":"","host_id":"","sandbox":false}"#.utf8))
            case ("GET", "/api/machines"):
                if paired.get() {
                    let body = #"{"machines":[{"id":"m_new","name":"Paired Mac","os":"darwin","arch":"arm64","hostname":"mac","fingerprint":"fp2","client_version":"1.0","online":true,"created_at":"2026-11-01T00:00:00Z"}]}"#
                    return (makeHTTPResponse(url: req.url!), Data(body.utf8))
                }
                return (makeHTTPResponse(url: req.url!), Data(#"{"machines":[]}"#.utf8))
            case ("POST", "/api/machines/pair/confirm"):
                paired.set(true)
                return (makeHTTPResponse(url: req.url!), Data(#"{"status":"paired"}"#.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeSignedInSession(host: host)
        let store = EnvironmentsStore(session: session)
        await store.loadAll()
        XCTAssertTrue(store.pairedMachines.isEmpty)

        _ = try await store.confirmPair(code: "ABCD-EFGH", name: "Paired Mac")
        XCTAssertEqual(store.pairedMachines.map(\.id), ["m_new"])

        let terminal = store.makeTerminalSession()
        XCTAssertEqual(terminal.state, .idle)
        XCTAssertEqual(terminal.cols, 80)
        XCTAssertEqual(terminal.rows, 24)
    }

    @MainActor
    func testSettingsAdminBindingMutationsClearErrorAndRefreshState() async throws {
        let host = "bind-\(UUID().uuidString.prefix(8).lowercased()).test"
        let bindingCount = LockedBox<Int>(0)
        MockURLProtocol.register(host: host) { req in
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/capabilities"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case ("GET", "/api/auth/userinfo"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"Admin","is_admin":true}"#.utf8))
            case ("POST", "/api/catalog/mdl_1/bind"):
                bindingCount.set(1)
                return (makeHTTPResponse(url: req.url!), Data(#"{"version":2}"#.utf8))
            case ("PUT", "/api/catalog/mdl_1/bindings"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"version":3}"#.utf8))
            case ("POST", "/api/catalog/mdl_1/unbind"):
                bindingCount.set(0)
                return (makeHTTPResponse(url: req.url!), Data(#"{"version":4}"#.utf8))
            case ("GET", "/api/channels"):
                let bindings = bindingCount.get() == 1
                    ? #"[{"model":"mdl_1","model_key":"gpt-5","upstream":"gpt-5","formats":["responses"]}]"#
                    : "[]"
                let body = #"[{"id":"ch_1","key":"openai","name":"OpenAI","base_url":"https://api.example.test","formats":["responses"],"location":{"kind":"server"},"state":"enabled","version":2,"has_api_key":true,"bindings":\#(bindings)}]"#
                return (makeHTTPResponse(url: req.url!), Data(body.utf8))
            case ("GET", "/api/models"):
                let body = #"[{"id":"mdl_1","key":"gpt-5","name":"GPT 5","version":\#(bindingCount.get() + 1)}]"#
                return (makeHTTPResponse(url: req.url!), Data(body.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeSignedInSession(host: host)
        let admin = SettingsAdminStore(session: session)
        admin.errorMessage = "stale error"

        let v2 = try await admin.addChannelBinding(providerId: "ch_1", modelId: "mdl_1")
        XCTAssertEqual(v2, 2)
        XCTAssertNil(admin.errorMessage)
        XCTAssertEqual(admin.channels.first?.bindings.count, 1)
        XCTAssertEqual(admin.models.first?.version, 2)

        admin.errorMessage = "another stale error"
        let v3 = try await admin.updateChannelBinding(
            providerId: "ch_1",
            modelId: "mdl_1",
            overrideApiId: "gpt-5",
            supportedFormats: ["responses"]
        )
        XCTAssertEqual(v3, 3)
        XCTAssertNil(admin.errorMessage)

        let v4 = try await admin.deleteChannelBinding(providerId: "ch_1", modelId: "mdl_1")
        XCTAssertEqual(v4, 4)
        XCTAssertTrue(admin.channels.first?.bindings.isEmpty == true)
    }

    @MainActor
    func testAppSessionStorePushFacadesAndChatStoreTreeFacades() async throws {
        let host = "facades-\(UUID().uuidString.prefix(8).lowercased()).test"
        let recorded = LockedBox<[String]>([])
        MockURLProtocol.register(host: host) { req in
            let method = req.httpMethod ?? "GET"
            let path = req.url?.path ?? ""
            recorded.set(recorded.get() + ["\(method) \(path)"])
            switch (method, path) {
            case ("GET", "/api/capabilities"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin","push":true}"#.utf8))
            case ("GET", "/api/auth/userinfo"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"Alice"}"#.utf8))
            case ("PUT", "/api/push/devices/dev-1"),
                 ("DELETE", "/api/push/devices/dev-1"),
                 ("PUT", "/api/push/branches/b1/live-activity"),
                 ("POST", "/api/branches/b_sub/cancel"):
                return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            case ("GET", "/api/activity/list"):
                let body = #"{"trees":{"t1":{"version":1,"branches":[{"branch_id":"b1","tree_id":"t1","title":"Main","last_message":"hi","pinned":false,"updated_at":"2026-11-01T10:00:00Z","running":false,"has_unread":false}]}}}"#
                return (makeHTTPResponse(url: req.url!), Data(body.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeSignedInSession(host: host)
        let hex = String(repeating: "ab", count: 32)
        try await session.registerPushDevice(deviceID: "dev-1", deviceTokenHex: hex, environment: .sandbox)
        try await session.registerLiveActivityToken(branchID: "b1", deviceID: "dev-1", activityTokenHex: hex, environment: .production)
        try await session.unregisterPushDevice(deviceID: "dev-1")

        let chatStore = ChatSessionStore(
            session: session,
            userDefaults: UserDefaults(suiteName: "mochy.treefac.\(UUID().uuidString)")!
        )
        let snap = try await chatStore.fetchActivityTree(treeId: "t1")
        XCTAssertEqual(snap.trees["t1"]?.branches.first?.branchId, "b1")
        try await chatStore.cancelBranchRun(branchId: "b_sub", activeId: "act_1")

        let calls = recorded.get()
        XCTAssertTrue(calls.contains("PUT /api/push/devices/dev-1"))
        XCTAssertTrue(calls.contains("PUT /api/push/branches/b1/live-activity"))
        XCTAssertTrue(calls.contains("DELETE /api/push/devices/dev-1"))
        XCTAssertTrue(calls.contains("POST /api/branches/b_sub/cancel"))
    }
}
