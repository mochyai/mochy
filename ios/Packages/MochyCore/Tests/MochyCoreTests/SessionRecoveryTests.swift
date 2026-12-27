import Foundation
import Synchronization
import XCTest
@testable import MochyCore

final class SessionRecoveryTests: XCTestCase {
    @MainActor
    func testForkAndSendAdvancesOpenGenerationAndIgnoresOldBranchReconcile() async throws {
        let host = "fork-gen-\(UUID().uuidString.prefix(8).lowercased()).test"
        let blockB1Messages = Mutex(false)
        let started = Mutex(GateState())
        let gate = DispatchSemaphore(value: 0)

        AsyncMockURLProtocol.register(host: host) { req in
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/capabilities"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin","sandboxes":[]}"#.utf8))
            case ("GET", "/api/auth/userinfo"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"User","is_admin":false}"#.utf8))
            case ("GET", "/api/branches/b1/messages"):
                if blockB1Messages.withLock({ $0 }) {
                    let cont = started.withLock { state -> CheckedContinuation<Void, Never>? in
                        state.didStart = true
                        let pending = state.continuation
                        state.continuation = nil
                        return pending
                    }
                    cont?.resume()
                    gate.wait()
                    let oldBody = #"{"tree_id":"t1","branch_id":"b1","messages":[{"no":1,"parent_no":0,"branch_id":"b1","node":{"id":"n_old","role":"assistant","parts":[{"t":"text","text":"old-branch-msg"}]}}]}"#
                    return (makeHTTPResponse(url: req.url!), Data(oldBody.utf8))
                }
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree_id":"t1","branch_id":"b1","messages":[]}"#.utf8))
            case ("GET", "/api/branches/b1/questions"),
                 ("GET", "/api/branches/b2/questions"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"questions":[]}"#.utf8))
            case ("GET", "/api/branches/b1/inbox"),
                 ("GET", "/api/branches/b2/inbox"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"items":[]}"#.utf8))
            case ("POST", "/api/trees/t1/fork"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"b2","run":"r2","queued":false}"#.utf8))
            case ("GET", "/api/branches/b2/events"):
                let wire = "id: 1.0\ndata: {\"type\":\"RUN_STARTED\",\"threadId\":\"t1\",\"runId\":\"r2\"}\n\n"
                return (makeHTTPResponse(url: req.url!, statusCode: 200, headers: ["Content-Type": "text/event-stream"]), Data(wire.utf8))
            case ("GET", "/api/branches/b2/messages"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree_id":"t1","branch_id":"b2","messages":[]}"#.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer {
            gate.signal()
            AsyncMockURLProtocol.unregister(host: host)
        }

        let session = try await makeAuthenticatedSession(host: host, urlSession: AsyncMockURLProtocol.makeSession())
        let suite = "mochy.iso.fork.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }

        let chat = ChatSessionStore(session: session, userDefaults: defaults)
        await chat.openBranch("b1")
        let genBeforeFork = chat.openGeneration

        blockB1Messages.withLock { $0 = true }
        let staleReconcile = Task { await chat.reconcileBranch(branchId: "b1", expectedGen: genBeforeFork) }
        await waitForGate(started)

        let forked = await chat.forkAndSend(parentNodeId: "n1", text: "forked prompt")
        XCTAssertTrue(forked)
        XCTAssertEqual(chat.activeBranchId, "b2")
        XCTAssertGreaterThan(chat.openGeneration, genBeforeFork)

        gate.signal()
        await staleReconcile.value
        chat.stopStream()

        XCTAssertEqual(chat.activeBranchId, "b2")
        XCTAssertFalse(chat.messages.contains(where: { $0.content == "old-branch-msg" }))
    }

    @MainActor
    func testSendMessageDraftEditDuringInFlightPreservesNewText() async throws {
        let host = "draft-ver-\(UUID().uuidString.prefix(8).lowercased()).test"
        let started = Mutex(GateState())
        let gate = DispatchSemaphore(value: 0)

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
            case ("POST", "/api/branches/b1/messages"):
                let cont = started.withLock { state -> CheckedContinuation<Void, Never>? in
                    state.didStart = true
                    let pending = state.continuation
                    state.continuation = nil
                    return pending
                }
                cont?.resume()
                gate.wait()
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"b1","run":"r1","queued":true,"item":"i1","seq":1,"deliver":"next_call","status":"queued"}"#.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer {
            gate.signal()
            MockURLProtocol.unregister(host: host)
        }

        let session = try await makeAuthenticatedSession(host: host)
        let suite = "mochy.iso.draft.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }

        let chat = ChatSessionStore(session: session, userDefaults: defaults)
        await chat.openBranch("b1")
        chat.draftText = "1"

        let sendTask = Task { await chat.sendMessage(text: "1", clearComposerDraft: true) }
        await waitForGate(started)
        chat.draftText = "123"
        gate.signal()

        let sent = await sendTask.value
        XCTAssertTrue(sent)
        XCTAssertEqual(chat.draftText, "123")
    }

    @MainActor
    func testFeedBreaksImmediatelyOnNotAuthenticated() async throws {
        let host = "feed-auth-\(UUID().uuidString.prefix(8).lowercased()).test"
        let streamHits = Mutex(0)

        MockURLProtocol.register(host: host) { req in
            switch req.url?.path ?? "" {
            case "/api/capabilities":
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case "/api/auth/userinfo":
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"User","is_admin":false}"#.utf8))
            case "/api/activity/stream":
                streamHits.withLock { $0 += 1 }
                return (makeHTTPResponse(url: req.url!, statusCode: 401), Data())
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeAuthenticatedSession(host: host)
        await session.signOut()

        let suite = "mochy.iso.feed.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }

        let listStore = ConversationListStore(session: session, userDefaults: defaults)
        await listStore.syncFeed()

        XCTAssertEqual(listStore.feedStatus, .offline)
        XCTAssertEqual(streamHits.withLock { $0 }, 0)
    }

    @MainActor
    func testBackgroundRefresh401IncrementsAuthEpochAndClearsCheckingFlag() async throws {
        let host = "bg-401-\(UUID().uuidString.prefix(8).lowercased()).test"
        let failUserInfo = Mutex(false)

        MockURLProtocol.register(host: host) { req in
            switch req.url?.path ?? "" {
            case "/api/capabilities":
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case "/api/auth/userinfo":
                if failUserInfo.withLock({ $0 }) {
                    return (makeHTTPResponse(url: req.url!, statusCode: 401), Data(#"{"error":"expired"}"#.utf8))
                }
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"User","is_admin":false}"#.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeAuthenticatedSession(host: host)
        let epochBefore = session.authEpoch
        failUserInfo.withLock { $0 = true }

        await session.refreshIdentityInBackground()

        XCTAssertEqual(session.authEpoch, epochBefore &+ 1)
        XCTAssertFalse(session.isCheckingAuth)
        if case .signedOut = session.state {
            // Expected state after background 401.
        } else {
            XCTFail("Expected signedOut state after background 401, got \(session.state)")
        }
    }

    private struct GateState: Sendable {
        var didStart = false
        var continuation: CheckedContinuation<Void, Never>?
    }

    @MainActor
    private func waitForGate(_ state: borrowing Mutex<GateState>) async {
        await withCheckedContinuation { (cont: CheckedContinuation<Void, Never>) in
            let alreadyStarted = state.withLock { current -> Bool in
                if current.didStart { return true }
                current.continuation = cont
                return false
            }
            if alreadyStarted {
                cont.resume()
            }
        }
    }

    @MainActor
    private func makeAuthenticatedSession(
        host: String,
        urlSession: URLSession = MockURLProtocol.makeSession()
    ) async throws -> AppSessionStore {
        let suite = "mochy.iso.auth.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        let session = AppSessionStore(
            credentialStore: InMemoryCredentialStore(),
            userDefaults: defaults,
            apiSession: APISession(urlSession: urlSession),
            storageKeyPrefix: "iso"
        )
        try await session.signInWithToken(origin: URL(string: "https://\(host)")!, token: "tok_test")
        return session
    }
}
