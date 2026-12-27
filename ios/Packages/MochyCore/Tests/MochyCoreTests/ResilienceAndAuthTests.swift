import Foundation
import Synchronization
import XCTest
@testable import MochyCore

final class ResilienceAndAuthTests: XCTestCase {
    // MARK: - (a) Empty delivered attachment sets must not wipe uploads

    @MainActor
    func testSendMessageWithEmptyAttachmentsPreservesPendingUploadsAndRollsBackOnFailure() async throws {
        let host = "attach-\(UUID().uuidString.prefix(8).lowercased()).test"
        let shouldFailAdmit = Mutex<Bool>(false)
        MockURLProtocol.register(host: host) { req in
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/capabilities"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin","sandboxes":[]}"#.utf8))
            case ("GET", "/api/auth/userinfo"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"User","is_admin":false}"#.utf8))
            case ("GET", "/api/branches/b1/messages"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","messages":[]}"#.utf8))
            case ("GET", "/api/branches/b1/questions"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"questions":[]}"#.utf8))
            case ("GET", "/api/branches/b1/inbox"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"items":[]}"#.utf8))
            case ("POST", "/api/files/presign-upload"):
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            case ("POST", "/api/files/upload"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"s3_key":"s3/keep-1","name":"keep.png","mime":"image/png","size":8}"#.utf8))
            case ("POST", "/api/branches/b1/messages"):
                if shouldFailAdmit.withLock({ $0 }) {
                    return (makeHTTPResponse(url: req.url!, statusCode: 500), Data(#"{"error":"admit failed"}"#.utf8))
                }
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"b1","run":"r1","queued":true,"item":"inb1","seq":1,"deliver":"next_call","status":"queued"}"#.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeAuthenticatedSession(host: host)
        let suite = "mochy.resilience.attach.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }

        let chat = ChatSessionStore(session: session, userDefaults: defaults)
        await chat.openBranch("b1")

        let pngHeader = Data([0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A])
        let img = await chat.uploadAttachment(data: pngHeader, filename: "keep.png", mimeType: "image/png")
        let file = await chat.uploadFileAttachment(data: Data("doc".utf8), filename: "keep.txt", mimeType: "text/plain")
        XCTAssertNotNil(img)
        XCTAssertNotNil(file)
        XCTAssertEqual(chat.pendingUploads.count, 1)
        XCTAssertEqual(chat.pendingFileUploads.count, 1)

        // Failed non-queuing send must roll back the optimistic user message matching clientID.
        shouldFailAdmit.withLock { $0 = true }
        let beforeCount = chat.messages.count
        let failed = await chat.sendMessage(text: "should roll back", attachments: [], clearComposerDraft: true)
        XCTAssertFalse(failed)
        XCTAssertEqual(chat.messages.count, beforeCount)
        XCTAssertFalse(chat.isStreaming)
        XCTAssertEqual(chat.pendingUploads.count, 1)
        XCTAssertEqual(chat.pendingFileUploads.count, 1)

        // Text-only send has empty deliveredImageIds and deliveredFileIds — must remove ZERO uploads.
        shouldFailAdmit.withLock { $0 = false }
        let sent = await chat.sendMessage(text: "hello without attachments", attachments: [], clearComposerDraft: true)
        XCTAssertTrue(sent)
        XCTAssertEqual(chat.pendingUploads.count, 1)
        XCTAssertEqual(chat.pendingFileUploads.count, 1)
    }

    // MARK: - (b) Request-scoped auth epoch 401 guard under A -> B -> A token reuse

    @MainActor
    func testRequestScopedAuthEpochIgnoresStale401AfterABATokenReuse() async throws {
        let host = "epoch-\(UUID().uuidString.prefix(8).lowercased()).test"
        struct StartedState: Sendable {
            var didStart = false
            var continuation: CheckedContinuation<Void, Never>?
        }
        let gate = DispatchSemaphore(value: 0)
        let started = Mutex(StartedState())

        MockURLProtocol.register(host: host) { req in
            if req.url?.path == "/api/slow-401" {
                let cont: CheckedContinuation<Void, Never>? = started.withLock { state in
                    state.didStart = true
                    let pending = state.continuation
                    state.continuation = nil
                    return pending
                }
                cont?.resume()
                gate.wait()
            }
            return (makeHTTPResponse(url: req.url!, statusCode: 401), Data(#"{"error":"unauthenticated"}"#.utf8))
        }
        defer {
            gate.signal()
            MockURLProtocol.unregister(host: host)
        }

        let urlSession = MockURLProtocol.makeSession()
        let origin = URL(string: "https://\(host)")!
        let apiA = APISession(urlSession: urlSession)
        let apiOther = APISession(urlSession: urlSession)

        var reportedEpochs: [UInt64] = []
        var otherReported = false
        var handlerContinuation: CheckedContinuation<Void, Never>?

        var activeToken = "tok_A"
        apiA.updateScope(origin: origin, authEpoch: 1) { activeToken }
        apiA.setUnauthorizedHandler { epoch, _ in
            reportedEpochs.append(epoch)
            handlerContinuation?.resume()
            handlerContinuation = nil
        }

        // Sharing the same URLSession must not overwrite or hijack apiA's handler.
        apiOther.updateScope(origin: origin, authEpoch: 99) { "tok_other" }
        apiOther.setUnauthorizedHandler { _, _ in
            otherReported = true
        }

        let staleRequest = try apiA.authorizedRequest(path: "/api/slow-401")
        let inFlightTask = Task.detached {
            try await HTTPHelper.perform(session: urlSession, request: staleRequest)
        }
        await withCheckedContinuation { (cont: CheckedContinuation<Void, Never>) in
            let alreadyStarted = started.withLock { state -> Bool in
                if state.didStart { return true }
                state.continuation = cont
                return false
            }
            if alreadyStarted {
                cont.resume()
            }
        }

        // Switch A -> B -> A while reusing the exact same token value.
        activeToken = "tok_B"
        apiA.updateScope(origin: origin, authEpoch: 2) { activeToken }
        activeToken = "tok_A"
        apiA.updateScope(origin: origin, authEpoch: 3) { activeToken }

        // Release the stale epoch-1 401 response and flush main-actor delivery before firing epoch 3.
        gate.signal()
        _ = try await inFlightTask.value
        await Task.yield()

        // A fresh epoch-3 request with the same token MUST fire the handler; if epoch 1 also fired, reportedEpochs will contain 1.
        let freshRequest = try apiA.authorizedRequest(path: "/api/fresh-401")
        let handlerFired = Task { @MainActor in
            await withCheckedContinuation { (cont: CheckedContinuation<Void, Never>) in
                if !reportedEpochs.isEmpty {
                    cont.resume()
                } else {
                    handlerContinuation = cont
                }
            }
        }
        _ = try await HTTPHelper.perform(session: urlSession, request: freshRequest)
        await handlerFired.value
        XCTAssertEqual(reportedEpochs, [3], "Stale epoch-1 401 must be ignored after A->B->A reuse")
        XCTAssertFalse(otherReported, "Shared URLSession must not cross-route 401 to another APISession")
    }

    // MARK: - (c) CloudSpaceStore per-path snapshot isolation

    @MainActor
    func testCloudSpaceStorePerPathSnapshotIsolation() async throws {
        let host = "cs-snap-\(UUID().uuidString.prefix(8).lowercased()).test"
        MockURLProtocol.register(host: host) { req in
            let path = URLComponents(url: req.url!, resolvingAgainstBaseURL: false)?
                .queryItems?.first(where: { $0.name == "path" })?.value ?? ""
            let body: String
            switch path {
            case "a":
                body = #"{"files":[{"id":"fa","name":"alpha.txt","path":"a/alpha.txt","is_dir":false,"size":10,"content_type":"text/plain","created_at":"2026-11-01T00:00:00Z"}],"total":1,"limit":100,"offset":0,"current_path":"a"}"#
            case "a/b":
                body = #"{"files":[{"id":"fb","name":"beta.txt","path":"a/b/beta.txt","is_dir":false,"size":20,"content_type":"text/plain","created_at":"2026-11-01T00:00:00Z"}],"total":250,"limit":100,"offset":0,"current_path":"a/b"}"#
            default:
                body = #"{"files":[],"total":0,"limit":100,"offset":0,"current_path":""}"#
            }
            return (makeHTTPResponse(url: req.url!), Data(body.utf8))
        }
        defer { MockURLProtocol.unregister(host: host) }

        let api = APISession(urlSession: MockURLProtocol.makeSession(), activeOrigin: URL(string: "https://\(host)")!) { "tok" }
        let store = CloudSpaceStore(client: CloudSpaceClient(session: api))

        store.navigateTo("a")
        await store.loadDirectory(path: "a")
        store.navigateTo("a/b")
        await store.loadDirectory(path: "a/b")

        let snapA = store.snapshot(for: "/a")
        let snapAB = store.snapshot(for: "/a/b")
        XCTAssertEqual(snapA.files.map(\.name), ["alpha.txt"])
        XCTAssertEqual(snapA.breadcrumbs.map(\.path), ["a"])
        XCTAssertEqual(snapA.total, 1)
        XCTAssertEqual(snapA.totalPages, 1)

        XCTAssertEqual(snapAB.files.map(\.name), ["beta.txt"])
        XCTAssertEqual(snapAB.breadcrumbs.map(\.path), ["a", "a/b"])
        XCTAssertEqual(snapAB.total, 250)
        XCTAssertEqual(snapAB.totalPages, 3)

        // Activating /a restores /a into current view while preserving /a/b snapshot.
        store.activatePath("a")
        XCTAssertEqual(store.files.map(\.name), ["alpha.txt"])
        XCTAssertEqual(store.snapshot(for: "a/b").files.map(\.name), ["beta.txt"])
    }

    // MARK: - (d) streamTask cleared on terminal/auth break

    @MainActor
    func testStreamTaskClearedOnTerminalEventAndAuthBreak() async throws {
        let host = "stream-clear-\(UUID().uuidString.prefix(8).lowercased()).test"
        let mode = Mutex<String>("terminal")
        let sseAttempts = Mutex<Int>(0)

        MockURLProtocol.register(host: host) { req in
            switch req.url?.path ?? "" {
            case "/api/capabilities":
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin","sandboxes":[]}"#.utf8))
            case "/api/auth/userinfo":
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"User","is_admin":false}"#.utf8))
            case "/api/branches/b1/messages":
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","messages":[]}"#.utf8))
            case "/api/branches/b1/questions":
                return (makeHTTPResponse(url: req.url!), Data(#"{"questions":[]}"#.utf8))
            case "/api/branches/b1/inbox":
                return (makeHTTPResponse(url: req.url!), Data(#"{"items":[]}"#.utf8))
            case "/api/branches/b1/events":
                sseAttempts.withLock { $0 += 1 }
                if mode.withLock({ $0 }) == "terminal" {
                    let wire = "id: 1.0\ndata: {\"type\":\"RUN_STARTED\",\"threadId\":\"t1\",\"runId\":\"r1\",\"metadata\":{\"mochy.profile\":3}}\n\nid: 1.1\ndata: {\"type\":\"RUN_FINISHED\",\"threadId\":\"t1\",\"runId\":\"r1\"}\n\n"
                    return (makeHTTPResponse(url: req.url!, statusCode: 200, headers: ["Content-Type": "text/event-stream"]), Data(wire.utf8))
                } else {
                    return (makeHTTPResponse(url: req.url!, statusCode: 403), Data(#"{"error":"forbidden"}"#.utf8))
                }
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeAuthenticatedSession(host: host)
        let suite = "mochy.resilience.stream.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }

        let chat = ChatSessionStore(session: session, userDefaults: defaults)
        await chat.openBranch("b1")

        // 1. Terminal event clears streamTask.
        chat.startStream(branchId: "b1", fromRound: false, cursor: nil, runId: "r1")
        let termTask = try XCTUnwrap(chat.streamTask)
        await termTask.value
        XCTAssertNil(chat.streamTask)
        XCTAssertFalse(chat.isStreaming)

        // 2. 403 auth break clears streamTask immediately without retry loop.
        mode.withLock { $0 = "forbidden" }
        sseAttempts.withLock { $0 = 0 }
        chat.startStream(branchId: "b1", fromRound: false, cursor: nil, runId: "r2")
        let authTask = try XCTUnwrap(chat.streamTask)
        await authTask.value
        XCTAssertNil(chat.streamTask)
        XCTAssertFalse(chat.isStreaming)
        XCTAssertEqual(sseAttempts.withLock({ $0 }), 1)

        // 3. notAuthenticated breaks immediately without retrying 8 times.
        sseAttempts.withLock { $0 = 0 }
        await session.signOut()
        chat.startStream(branchId: "b1", fromRound: false, cursor: nil, runId: "r3")
        let unauthTask = try XCTUnwrap(chat.streamTask)
        await unauthTask.value
        XCTAssertNil(chat.streamTask)
        XCTAssertFalse(chat.isStreaming)
        XCTAssertEqual(sseAttempts.withLock({ $0 }), 0)
    }

    @MainActor
    private func makeAuthenticatedSession(host: String) async throws -> AppSessionStore {
        let suite = "mochy.resilience.auth.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        let session = AppSessionStore(
            credentialStore: InMemoryCredentialStore(),
            userDefaults: defaults,
            apiSession: APISession(urlSession: MockURLProtocol.makeSession()),
            storageKeyPrefix: "res"
        )
        try await session.signInWithToken(origin: URL(string: "https://\(host)")!, token: "tok_test")
        return session
    }
}
