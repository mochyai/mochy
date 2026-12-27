import Foundation
import XCTest
@testable import MochyCore

final class StoresIntegrationTests: XCTestCase {
    // MARK: - Activity Fixture & ConversationListStore

    @MainActor
    func testConversationListDecodesSharedActivityFixture() async throws {
        let fixtureData = try FixtureLoader.loadData("internal/activity/httpapi/testdata/web-list.json")
        struct FixtureRoot: Decodable {
            let page: ActivitySnapshotResponse
            let search: ActivitySearchResponse
            let tree: ActivitySnapshotResponse
        }
        let parsed = try MochyJSON.makeDecoder().decode(FixtureRoot.self, from: fixtureData)
        XCTAssertEqual(parsed.page.trees.count, 2)
        XCTAssertEqual(parsed.search.branches.count, 2)
        XCTAssertEqual(parsed.tree.trees["t1"]?.branches.count, 2)

        let host = "list-\(UUID().uuidString.prefix(8)).test"
        let pageData = try MochyJSON.makeEncoder().encode(parsed.tree)
        let searchData = try MochyJSON.makeEncoder().encode(parsed.search)
        MockURLProtocol.register(host: host) { req in
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/capabilities"):
                return (makeHTTPResponse(url: req.url!), #"{"form":"single","identity":"builtin","sandboxes":[]}"#.data(using: .utf8)!)
            case ("GET", "/api/auth/userinfo"):
                return (makeHTTPResponse(url: req.url!), #"{"sub":"u1","email":"u@test","email_verified":true,"name":"User","is_admin":false}"#.data(using: .utf8)!)
            case ("GET", "/api/activity/list"):
                return (makeHTTPResponse(url: req.url!), pageData)
            case ("GET", "/api/activity/search"):
                return (makeHTTPResponse(url: req.url!), searchData)
            case ("PATCH", "/api/branches/b1"):
                return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            case ("DELETE", "/api/branches/b2"):
                return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeAuthenticatedSession(host: host)
        let defaults = UserDefaults(suiteName: "mochy.list.\(UUID().uuidString)")!
        let listStore = ConversationListStore(session: session, userDefaults: defaults)

        await listStore.load()
        XCTAssertEqual(listStore.conversations.count, 2)
        XCTAssertEqual(listStore.conversations[0].branchId, "b2") // newer updated_at
        XCTAssertEqual(listStore.conversations[0].latestRunOutcome, .failed)
        XCTAssertEqual(listStore.conversations[0].latestRunStop?.kind, "all_channels_failed")

        await listStore.togglePin(branchId: "b1")
        XCTAssertEqual(listStore.conversations[0].branchId, "b1")
        XCTAssertTrue(listStore.conversations[0].pinned)

        await listStore.search(query: "Deploy")
        XCTAssertEqual(listStore.searchResults.count, 2)

        await listStore.deleteBranch(branchId: "b2")
        XCTAssertEqual(listStore.conversations.count, 1)
    }

    // MARK: - ResponderStore & Provider Fixture

    @MainActor
    func testResponderStoreDecodesSharedProviderFixtureAndChatDecoupling() async throws {
        let fixtureData = try FixtureLoader.loadData("internal/model/httpapi/testdata/web-provider.json")
        struct ProviderFixture: Decodable {
            let models: [ModelEntry]
        }
        let provider = try MochyJSON.makeDecoder().decode(ProviderFixture.self, from: fixtureData)
        XCTAssertEqual(provider.models.count, 3)

        let host = "resp-\(UUID().uuidString.prefix(8)).test"
        let modelsData = try MochyJSON.makeEncoder().encode(provider.models)
        let agentsJSON = """
        {
          "agents": [
            {
              "id": "ag_1",
              "kind": "user",
              "version": 1,
              "read_only": false,
              "spec": {
                "name": "Coder",
                "description": "",
                "instructions": "Write clean code",
                "model": "mdl_1",
                "model_key": "model-a",
                "thinking": "high",
                "mode": "agent",
                "tool_groups": ["bash"],
                "skills": []
              }
            }
          ],
          "default_config": {
            "model": "mdl_1",
            "model_key": "model-a",
            "thinking": "low",
            "instructions": "",
            "tool_groups": [],
            "skills": []
          }
        }
        """.data(using: .utf8)!
        let routeJSON = """
        {
          "hops": [
            {"channel": "ch_1", "key": "ch_1", "name": "Primary", "upstream": "model-a", "available": false, "reason": "offline"},
            {"channel": "ch_2", "key": "ch_2", "name": "Backup", "upstream": "model-a", "available": true}
          ],
          "thinking": "high"
        }
        """.data(using: .utf8)!

        MockURLProtocol.register(host: host) { req in
            switch req.url?.path ?? "" {
            case "/api/capabilities":
                return (makeHTTPResponse(url: req.url!), #"{"form":"single","identity":"builtin","sandboxes":[]}"#.data(using: .utf8)!)
            case "/api/auth/userinfo":
                return (makeHTTPResponse(url: req.url!), #"{"sub":"u1","email":"u@test","email_verified":true,"name":"User","is_admin":false}"#.data(using: .utf8)!)
            case "/api/models":
                return (makeHTTPResponse(url: req.url!), modelsData)
            case "/api/agents":
                return (makeHTTPResponse(url: req.url!), agentsJSON)
            case "/api/models/mdl_1/route-preview":
                return (makeHTTPResponse(url: req.url!), routeJSON)
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeAuthenticatedSession(host: host)
        let defaults = UserDefaults(suiteName: "mochy.resp.\(UUID().uuidString)")!
        let responder = ResponderStore(session: session, userDefaults: defaults)

        await responder.load()
        XCTAssertEqual(responder.models.count, 3)
        XCTAssertEqual(responder.selectablePresets.count, 1)
        XCTAssertEqual(responder.thinkingLadder, ["off", "low", "high"])

        responder.selectPreset(id: "ag_1")
        XCTAssertEqual(responder.buildSelectionOverrides().presetID, "ag_1")

        // Switching to Chat decouples from saved preset (`composer.md` §4).
        responder.setMode(.chat)
        let chatSel = responder.buildSelectionOverrides()
        XCTAssertEqual(chatSel.presetID, "builtin:chat")
        XCTAssertEqual(chatSel.chat, true)
        XCTAssertNil(chatSel.tools)

        // Draft route hint formats fallback correctly (`composer.md` §5).
        await responder.queryDraftRoute(forBranch: "b1")
        XCTAssertEqual(responder.draftRouteHint, "将从 Primary 切换到 Backup")
        let routeHops = try await responder.fetchDraftRouteHops(forBranch: "b1")
        XCTAssertEqual(routeHops.map(\.name), ["Primary", "Backup"])
    }

    // MARK: - ChatSessionStore (Cache, CanContinue, Withdraw Prepend, Question Presence, Devices, Push)

    @MainActor
    func testChatSessionStoreCacheCanContinueWithdrawAndPresence() async throws {
        let host = "chat-\(UUID().uuidString.prefix(8)).test"
        let presenceReports = LockedBox<[(String, Bool)]>([])
        let answerShouldFail = LockedBox<Bool>(false)

        let historyJSON = """
        {
          "branch_id": "b1",
          "tree_id": "t1",
          "messages": [
            {
              "no": 1,
              "parent_no": 0,
              "branch_id": "b1",
              "created_at": "2026-11-01T10:00:00Z",
              "starts_branch": true,
              "node": {
                "id": "n1",
                "role": "user",
                "parts": [{"t": "text", "text": "Hello"}],
                "view": {"uid": "u_msg_1"}
              }
            },
            {
              "no": 2,
              "parent_no": 1,
              "branch_id": "b1",
              "created_at": "2026-11-01T10:00:02Z",
              "starts_branch": false,
              "node": {
                "id": "n2",
                "role": "assistant",
                "incomplete": true,
                "parts": [{"t": "text", "text": "Partial answer"}],
                "view": {"uid": "a_msg_1"}
              }
            }
          ]
        }
        """.data(using: .utf8)!

        let questionsJSON = """
        {
          "questions": [
            {
              "id": "q1",
              "branch": "b1",
              "root_branch": "b1",
              "run": "r1",
              "root_run": "r1",
              "tool_call_id": "tc1",
              "kind": "question",
              "status": "pending",
              "prompts": [{"text": "Proceed?", "options": [{"label": "Yes"}, {"label": "No"}]}],
              "asked_at": "2026-11-01T10:00:03Z",
              "timeout_ms": 60000,
              "expires_in_ms": 50000
            },
            {
              "id": "q2",
              "branch": "b1",
              "root_branch": "b1",
              "run": "r1",
              "root_run": "r1",
              "tool_call_id": "tc2",
              "kind": "question",
              "status": "pending",
              "prompts": [{"text": "Mount?", "options": [{"label": "Once"}, {"label": "Deny"}]}],
              "asked_at": "2026-11-01T10:00:03Z",
              "timeout_ms": 60000,
              "expires_in_ms": 50000
            }
          ]
        }
        """.data(using: .utf8)!

        let inboxJSON = """
        {
          "items": [
            {
              "item": "in_1",
              "branch": "b1",
              "seq": 1,
              "deliver": "next_call",
              "status": "queued",
              "message": {"text": "Queued follow-up"},
              "queued_at": "2026-11-01T10:00:04Z"
            }
          ]
        }
        """.data(using: .utf8)!

        MockURLProtocol.register(host: host) { req in
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/capabilities"):
                return (makeHTTPResponse(url: req.url!), #"{"form":"single","identity":"builtin","sandboxes":[],"push":true}"#.data(using: .utf8)!)
            case ("GET", "/api/auth/userinfo"):
                return (makeHTTPResponse(url: req.url!), #"{"sub":"u1","email":"u@test","email_verified":true,"name":"User","is_admin":false}"#.data(using: .utf8)!)
            case ("GET", "/api/branches/b1/messages"):
                return (makeHTTPResponse(url: req.url!), historyJSON)
            case ("GET", "/api/branches/b1/questions"):
                return (makeHTTPResponse(url: req.url!), questionsJSON)
            case ("GET", "/api/branches/b1/inbox"):
                return (makeHTTPResponse(url: req.url!), inboxJSON)
            case ("DELETE", "/api/inbox/in_1"):
                return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            case ("POST", "/api/questions/q1/presence"), ("POST", "/api/questions/q2/presence"):
                let qid = req.url?.path.contains("/q1/") == true ? "q1" : "q2"
                if let body = req.httpBody,
                   let obj = try? JSONSerialization.jsonObject(with: body) as? [String: Any],
                   let watching = obj["watching"] as? Bool {
                    var list = presenceReports.get()
                    list.append((qid, watching))
                    presenceReports.set(list)
                }
                return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            case ("POST", "/api/questions/q1/answer"):
                if answerShouldFail.get() {
                    return (makeHTTPResponse(url: req.url!, statusCode: 500), #"{"error":"internal"}"#.data(using: .utf8)!)
                }
                return (makeHTTPResponse(url: req.url!, statusCode: 200), #"{"outcome":"answered"}"#.data(using: .utf8)!)
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeAuthenticatedSession(host: host)
        let defaults = UserDefaults(suiteName: "mochy.chat.\(UUID().uuidString)")!
        let chat = ChatSessionStore(
            session: session,
            userDefaults: defaults,
            presenceInterval: .milliseconds(50)
        )

        var openedBranches: [String] = []
        chat.onBranchOpened = { openedBranches.append($0) }
        chat.lookupBranchTitle = { _ in "Deploy" }

        await chat.openBranch("b1")
        XCTAssertEqual(openedBranches, ["b1"])
        XCTAssertEqual(chat.messages.count, 2)
        XCTAssertEqual(chat.pendingQuestions.count, 2)
        XCTAssertEqual(chat.inboxItems.count, 1)
        // Tail message is incomplete -> canContinue MUST be true (runs.md §3).
        XCTAssertTrue(chat.canContinue)

        // Withdraw queued item must prepend ahead of typed draft text (composer.md §1).
        chat.draftText = "currently typing"
        await chat.withdrawQueued(itemId: "in_1")
        XCTAssertTrue(chat.inboxItems.isEmpty)
        XCTAssertEqual(chat.draftText, "Queued follow-up\ncurrently typing")

        // Per-question presence heartbeat: leaving q1 sends watching=false ONLY for q1 while q2 stays active.
        chat.setQuestionViewing(questionId: "q1", viewing: true)
        chat.setQuestionViewing(questionId: "q2", viewing: true)
        await waitUntil {
            let reports = presenceReports.get()
            return reports.contains(where: { $0.0 == "q1" && $0.1 == true })
                && reports.contains(where: { $0.0 == "q2" && $0.1 == true })
        }
        chat.setQuestionViewing(questionId: "q1", viewing: false)
        await waitUntil {
            let reports = presenceReports.get()
            return reports.contains(where: { $0.0 == "q1" && $0.1 == false })
                && reports.filter({ $0.0 == "q2" && $0.1 == true }).count >= 2
        }
        let midReports = presenceReports.get()
        XCTAssertTrue(midReports.contains(where: { $0.0 == "q1" && $0.1 == false }))
        XCTAssertFalse(midReports.contains(where: { $0.0 == "q2" && $0.1 == false }))
        XCTAssertTrue(midReports.contains(where: { $0.0 == "q2" && $0.1 == true }))

        chat.setQuestionViewing(questionId: "q2", viewing: false)
        await waitUntil {
            presenceReports.get().contains(where: { $0.0 == "q2" && $0.1 == false })
        }
        XCTAssertTrue(presenceReports.get().contains(where: { $0.0 == "q2" && $0.1 == false }))

        // Failed answer submission MUST throw and keep pending question intact.
        answerShouldFail.set(true)
        do {
            try await chat.answerQuestion(
                id: "q1",
                answers: QuestionAnswerPayload(selections: [QuestionSelectionAnswer(labels: ["Yes"])])
            )
            XCTFail("Expected answerQuestion error to propagate")
        } catch {
            XCTAssertEqual(chat.pendingQuestions.count, 2)
        }

        // Successful answer settles q1 locally.
        answerShouldFail.set(false)
        try await chat.answerQuestion(
            id: "q1",
            answers: QuestionAnswerPayload(selections: [QuestionSelectionAnswer(labels: ["Yes"])])
        )
        XCTAssertEqual(chat.pendingQuestions.map(\.id), ["q2"])
    }

    func testMochyRunActivityStateAPNsContentStateCodable() throws {
        struct FixtureCase: Decodable {
            let name: String
            let event: String
            let timestamp: Int64
            let contentState: MochyRunActivityState

            private enum CodingKeys: String, CodingKey {
                case name, event, timestamp
                case contentState = "content_state"
            }
        }

        // Read shared Go fixture when present (integrated branch / main); fall back to mirrored payload on standalone ios-core branch.
        let fixtureURL = FixtureLoader.repoURL("internal/push/apns/testdata/live-activity-state.json")
        let data: Data
        if FileManager.default.fileExists(atPath: fixtureURL.path) {
            data = try Data(contentsOf: fixtureURL)
        } else {
            data = """
            [
              {
                "name": "waiting_question",
                "event": "update",
                "timestamp": 1764590460,
                "content_state": {
                  "branchId": "br-01",
                  "title": "重构部署流水线",
                  "phase": "waitingQuestion",
                  "statusText": "正在等待你的回复",
                  "startedAt": 1764590400,
                  "updatedAt": 1764590460,
                  "hasPendingQuestion": true
                }
              },
              {
                "name": "run_succeeded",
                "event": "end",
                "timestamp": 1764590520,
                "content_state": {
                  "branchId": "br-01",
                  "title": "重构部署流水线",
                  "phase": "succeeded",
                  "statusText": "已完成",
                  "startedAt": 1764590400,
                  "updatedAt": 1764590520,
                  "hasPendingQuestion": false
                }
              },
              {
                "name": "run_failed",
                "event": "end",
                "timestamp": 1764590580,
                "content_state": {
                  "branchId": "br-02",
                  "title": "分析日志报错",
                  "phase": "failed",
                  "statusText": "运行失败：upstream timeout",
                  "startedAt": 1764590400,
                  "updatedAt": 1764590580,
                  "hasPendingQuestion": false
                }
              }
            ]
            """.data(using: .utf8)!
        }

        let cases = try JSONDecoder().decode([FixtureCase].self, from: data)
        XCTAssertEqual(cases.count, 3)

        let waiting = try XCTUnwrap(cases.first(where: { $0.name == "waiting_question" }))
        XCTAssertEqual(waiting.contentState.branchId, "br-01")
        XCTAssertEqual(waiting.contentState.phase, .waitingQuestion)
        XCTAssertTrue(waiting.contentState.hasPendingQuestion)
        XCTAssertEqual(waiting.contentState.startedAt.timeIntervalSince1970, 1_764_590_400, accuracy: 0.001)
        XCTAssertEqual(waiting.contentState.updatedAt.timeIntervalSince1970, 1_764_590_460, accuracy: 0.001)

        let succeeded = try XCTUnwrap(cases.first(where: { $0.name == "run_succeeded" }))
        XCTAssertEqual(succeeded.contentState.phase, .succeeded)
        XCTAssertFalse(succeeded.contentState.hasPendingQuestion)

        let failed = try XCTUnwrap(cases.first(where: { $0.name == "run_failed" }))
        XCTAssertEqual(failed.contentState.phase, .failed)
        XCTAssertFalse(failed.contentState.hasPendingQuestion)

        // Round-trip encodes startedAt/updatedAt as Unix epoch numbers, not Apple reference-date seconds.
        let reencoded = try JSONEncoder().encode(waiting.contentState)
        let dict = try XCTUnwrap(JSONSerialization.jsonObject(with: reencoded) as? [String: Any])
        XCTAssertEqual(dict["branchId"] as? String, "br-01")
        XCTAssertEqual(dict["phase"] as? String, "waitingQuestion")
        XCTAssertEqual((dict["startedAt"] as? NSNumber)?.doubleValue ?? 0, 1_764_590_400, accuracy: 0.001)
        XCTAssertEqual((dict["updatedAt"] as? NSNumber)?.doubleValue ?? 0, 1_764_590_460, accuracy: 0.001)
        XCTAssertEqual(dict["hasPendingQuestion"] as? Bool, true)
    }

    @MainActor
    func testResetForScopeChangeIsolatesMultiServerState() async throws {
        let hostA = "scope-a-\(UUID().uuidString.prefix(8).lowercased()).test"
        let hostB = "scope-b-\(UUID().uuidString.prefix(8).lowercased()).test"
        for (host, sub) in [(hostA, "user_a"), (hostB, "user_b")] {
            MockURLProtocol.register(host: host) { req in
                switch req.url?.path ?? "" {
                case "/api/capabilities":
                    return (makeHTTPResponse(url: req.url!), #"{"form":"single","identity":"builtin","sandboxes":[]}"#.data(using: .utf8)!)
                case "/api/auth/userinfo":
                    return (makeHTTPResponse(url: req.url!), "{\"sub\":\"\(sub)\",\"email\":\"\(sub)@test\",\"email_verified\":true,\"name\":\"\(sub)\",\"is_admin\":false}".data(using: .utf8)!)
                default:
                    return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
                }
            }
        }
        defer {
            MockURLProtocol.unregister(host: hostA)
            MockURLProtocol.unregister(host: hostB)
        }

        let defaults = UserDefaults(suiteName: "mochy.scope.\(UUID().uuidString)")!
        let session = AppSessionStore(
            credentialStore: InMemoryCredentialStore(),
            userDefaults: defaults,
            apiSession: APISession(urlSession: MockURLProtocol.makeSession()),
            storageKeyPrefix: "scope"
        )
        try await session.signInWithToken(origin: URL(string: "https://\(hostA)")!, token: "tok_a", serverName: "A")
        let serverA = try XCTUnwrap(session.activeServer)

        let listStore = ConversationListStore(session: session, userDefaults: defaults, storageKeyPrefix: "scope")
        let chatStore = ChatSessionStore(session: session, userDefaults: defaults)
        let responder = ResponderStore(session: session, userDefaults: defaults, storageKeyPrefix: "scope")
        let environments = EnvironmentsStore(session: session)

        listStore.lastOpenedBranchId = "branch_a"
        chatStore.draftText = "draft on A"
        responder.setMode(.chat)

        // Sign in to server B and reset all stores for the new scope.
        try await session.signInWithToken(origin: URL(string: "https://\(hostB)")!, token: "tok_b", serverName: "B")
        listStore.resetForScopeChange()
        chatStore.resetForScopeChange()
        responder.resetForScopeChange()
        environments.resetForScopeChange()

        XCTAssertNil(listStore.lastOpenedBranchId)
        XCTAssertEqual(chatStore.draftText, "")
        XCTAssertEqual(responder.mode, .agent)
        XCTAssertTrue(environments.pairedMachines.isEmpty)
        XCTAssertNil(environments.hostMachine)

        // Switch back to server A -> A's persisted lastOpenedBranchId, draftText, and responder mode return cleanly.
        await session.switchServer(id: serverA.id)
        listStore.resetForScopeChange()
        chatStore.resetForScopeChange()
        responder.resetForScopeChange()
        XCTAssertEqual(listStore.lastOpenedBranchId, "branch_a")
        XCTAssertEqual(chatStore.draftText, "draft on A")
        XCTAssertEqual(responder.mode, .chat)
    }

    @MainActor
    func testSendMessageMatchesWebMessagesFixtureContract() async throws {
        let host = "send-\(UUID().uuidString.prefix(8).lowercased()).test"
        let capturedBodies = LockedBox<[Data]>([])

        MockURLProtocol.register(host: host) { req in
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/capabilities"):
                return (makeHTTPResponse(url: req.url!), #"{"form":"single","identity":"builtin","sandboxes":[]}"#.data(using: .utf8)!)
            case ("GET", "/api/auth/userinfo"):
                return (makeHTTPResponse(url: req.url!), #"{"sub":"u1","email":"u@test","email_verified":true,"name":"User","is_admin":false}"#.data(using: .utf8)!)
            case ("POST", "/api/trees"):
                if let body = req.httpBody {
                    var list = capturedBodies.get()
                    list.append(body)
                    capturedBodies.set(list)
                }
                return (makeHTTPResponse(url: req.url!, statusCode: 202), #"{"run":"r1","tree":"t1","branch":"b1","queued":false}"#.data(using: .utf8)!)
            case ("POST", "/api/branches/b1/messages"):
                if let body = req.httpBody {
                    var list = capturedBodies.get()
                    list.append(body)
                    capturedBodies.set(list)
                }
                return (makeHTTPResponse(url: req.url!, statusCode: 202), #"{"run":"r2","tree":"t1","branch":"b1","queued":false}"#.data(using: .utf8)!)
            case ("GET", "/api/branches/b1/events"):
                let sse = "data: {\"type\":\"RUN_STARTED\",\"threadId\":\"t1\",\"runId\":\"r1\",\"metadata\":{\"mochy.profile\":3}}\n\ndata: {\"type\":\"RUN_FINISHED\",\"threadId\":\"t1\",\"runId\":\"r1\"}\n\n"
                return (makeHTTPResponse(url: req.url!, statusCode: 200, headers: ["Content-Type": "text/event-stream"]), Data(sse.utf8))
            case ("GET", "/api/branches/b1/messages"):
                return (makeHTTPResponse(url: req.url!), #"{"branch_id":"b1","tree_id":"t1","messages":[]}"#.data(using: .utf8)!)
            case ("GET", "/api/branches/b1/questions"):
                return (makeHTTPResponse(url: req.url!), #"{"questions":[]}"#.data(using: .utf8)!)
            case ("GET", "/api/branches/b1/inbox"):
                return (makeHTTPResponse(url: req.url!), #"{"items":[]}"#.data(using: .utf8)!)
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeAuthenticatedSession(host: host)
        let defaults = UserDefaults(suiteName: "mochy.send.\(UUID().uuidString)")!
        let chat = ChatSessionStore(session: session, userDefaults: defaults)

        // 1. Plain text message on new draft -> POST /api/trees with message: {"content": "look"}
        await chat.sendMessage(text: "look")
        await waitUntil { chat.activeBranchId == "b1" && !chat.isStreaming }
        XCTAssertEqual(chat.activeBranchId, "b1")

        // 2. Text + uploaded image -> POST /api/branches/b1/messages with message: {"parts": [...]}
        await chat.sendMessage(
            text: "look",
            attachments: [MessageAttachment(kind: "image", key: "u/o1/images/uploaded/sample.png", mimeType: "image/png")]
        )
        await waitUntil { capturedBodies.get().count == 2 && !chat.isStreaming }

        let bodies = capturedBodies.get()
        XCTAssertEqual(bodies.count, 2)
        let first = try XCTUnwrap(JSONSerialization.jsonObject(with: bodies[0]) as? [String: Any])
        let firstMsg = try XCTUnwrap(first["message"] as? [String: Any])
        XCTAssertEqual(firstMsg["content"] as? String, "look")
        XCTAssertNil(firstMsg["parts"])

        let second = try XCTUnwrap(JSONSerialization.jsonObject(with: bodies[1]) as? [String: Any])
        let secondMsg = try XCTUnwrap(second["message"] as? [String: Any])
        XCTAssertNil(secondMsg["content"])
        let parts = try XCTUnwrap(secondMsg["parts"] as? [[String: Any]])
        XCTAssertEqual(parts.count, 2)
        XCTAssertEqual(parts[0]["t"] as? String, "text")
        XCTAssertEqual(parts[0]["text"] as? String, "look")
        XCTAssertEqual(parts[1]["t"] as? String, "image")
        XCTAssertEqual(parts[1]["key"] as? String, "u/o1/images/uploaded/sample.png")
        XCTAssertEqual(parts[1]["mime"] as? String, "image/png")
    }

    @MainActor
    func testEnvironmentsMachinesAndPushRegistrationClientContracts() async throws {
        let host = "push-\(UUID().uuidString.prefix(8)).test"
        let capturedDeviceBody = LockedBox<Data?>(nil)
        let capturedLiveActivityBody = LockedBox<Data?>(nil)

        MockURLProtocol.register(host: host) { req in
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/capabilities"):
                return (makeHTTPResponse(url: req.url!), #"{"form":"single","identity":"builtin","sandboxes":[],"machines_enabled":true,"push":true}"#.data(using: .utf8)!)
            case ("GET", "/api/auth/userinfo"):
                return (makeHTTPResponse(url: req.url!), #"{"sub":"u1","email":"u@test","email_verified":true,"name":"User","is_admin":false}"#.data(using: .utf8)!)
            case ("GET", "/api/environments"):
                return (makeHTTPResponse(url: req.url!), Data("[]".utf8))
            case ("GET", "/api/environment/default"):
                return (makeHTTPResponse(url: req.url!), #"{"machine_id":"","host_id":"m_host","sandbox":false}"#.data(using: .utf8)!)
            case ("GET", "/api/machines"):
                let body = #"{"machines":[{"id":"m1","name":"Work Mac","os":"darwin","arch":"arm64","hostname":"mac.local","fingerprint":"fp1","client_version":"1.0","online":true,"supports_model_requests":true,"created_at":"2026-10-30T12:00:00Z"}]}"#.data(using: .utf8)!
                return (makeHTTPResponse(url: req.url!), body)
            case ("GET", "/api/machines/host"):
                let body = #"{"pairing":true,"host":{"id":"m_host","name":"Server","os":"linux","arch":"amd64","hostname":"srv","fingerprint":"fp0","client_version":"1.0","online":true,"supports_model_requests":false,"created_at":"2026-10-30T11:00:00Z"}}"#.data(using: .utf8)!
                return (makeHTTPResponse(url: req.url!), body)
            case ("PUT", "/api/push/devices/dev-1"):
                capturedDeviceBody.set(req.httpBody)
                return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            case ("DELETE", "/api/push/devices/dev-1"):
                return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            case ("PUT", "/api/push/branches/b1/live-activity"):
                capturedLiveActivityBody.set(req.httpBody)
                return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeAuthenticatedSession(host: host)
        let environments = EnvironmentsStore(session: session)
        await environments.loadAll()
        XCTAssertEqual(environments.hostMachine?.id, "m_host")
        XCTAssertEqual(environments.pairedMachines.count, 1)
        XCTAssertTrue(environments.pairingSupported)

        let push = PushRegistrationClient(session: session.apiSession)
        let hexToken = String(repeating: "ab", count: 32)
        try await push.registerDevice(deviceID: "dev-1", deviceTokenHex: hexToken.uppercased(), environment: .sandbox)
        let deviceDict = try XCTUnwrap(
            JSONSerialization.jsonObject(with: try XCTUnwrap(capturedDeviceBody.get())) as? [String: String]
        )
        XCTAssertEqual(deviceDict["platform"], "ios")
        XCTAssertEqual(deviceDict["environment"], "sandbox")
        XCTAssertEqual(deviceDict["device_token"], hexToken)

        try await push.registerLiveActivityToken(
            branchID: "b1",
            deviceID: "dev-1",
            activityTokenHex: hexToken,
            environment: .production
        )
        let liveDict = try XCTUnwrap(
            JSONSerialization.jsonObject(with: try XCTUnwrap(capturedLiveActivityBody.get())) as? [String: String]
        )
        XCTAssertEqual(liveDict["device_id"], "dev-1")
        XCTAssertEqual(liveDict["environment"], "production")
        XCTAssertEqual(liveDict["activity_token"], hexToken)

        try await push.unregisterDevice(deviceID: "dev-1")
    }

    func testLastConversationCacheIsolatesAccountsAndCapsAtOneMillionChars() {
        let defaults = UserDefaults(suiteName: "mochy.cache.\(UUID().uuidString)")!
        let cache = LastConversationCache()
        let fixedDate = Date(timeIntervalSince1970: 1_760_000_000)
        let msgs = [ChatMessageItem(id: "m1", role: .assistant, content: "Cached reply", createdAt: fixedDate)]

        cache.write(accountKey: "srv1:u1", branchId: "b1", messages: msgs, to: defaults)
        XCTAssertEqual(cache.read(accountKey: "srv1:u1", branchId: "b1", from: defaults), msgs)
        XCTAssertNil(cache.read(accountKey: "srv1:u2", branchId: "b1", from: defaults))
        XCTAssertNil(cache.read(accountKey: "srv1:u1", branchId: "b2", from: defaults))

        let huge = [ChatMessageItem(id: "m_big", role: .assistant, content: String(repeating: "x", count: 1_000_001))]
        cache.write(accountKey: "srv1:u1", branchId: "b1", messages: huge, to: defaults)
        XCTAssertNil(cache.read(accountKey: "srv1:u1", branchId: "b1", from: defaults))
    }

    @MainActor
    func testConversationListMutationsClearStaleErrorMessage() async throws {
        let host = "mut-\(UUID().uuidString.prefix(8).lowercased()).test"
        let failPatch = LockedBox<Bool>(true)
        MockURLProtocol.register(host: host) { req in
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/capabilities"):
                return (makeHTTPResponse(url: req.url!), #"{"form":"single","identity":"builtin","sandboxes":[]}"#.data(using: .utf8)!)
            case ("GET", "/api/auth/userinfo"):
                return (makeHTTPResponse(url: req.url!), #"{"sub":"u1","name":"User"}"#.data(using: .utf8)!)
            case ("GET", "/api/activity/list"):
                let body = #"{"trees":{"t1":{"version":1,"branches":[{"branch_id":"b1","tree_id":"t1","title":"Orig","last_message":"hi","pinned":false,"updated_at":"2026-11-01T10:00:00Z","running":false,"has_unread":false}]}}}"#.data(using: .utf8)!
                return (makeHTTPResponse(url: req.url!), body)
            case ("PATCH", "/api/branches/b1"):
                if failPatch.get() {
                    return (makeHTTPResponse(url: req.url!, statusCode: 500), #"{"error":"boom"}"#.data(using: .utf8)!)
                }
                return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeAuthenticatedSession(host: host)
        let list = ConversationListStore(session: session, userDefaults: UserDefaults(suiteName: "mochy.mut.\(UUID().uuidString)")!)
        await list.load()

        let failedPin = await list.togglePin(branchId: "b1")
        XCTAssertFalse(failedPin)
        XCTAssertNotNil(list.errorMessage)
        XCTAssertFalse(list.conversations[0].pinned)

        // Subsequent mutation must clear stale errorMessage first and succeed.
        failPatch.set(false)
        let succeededPin = await list.togglePin(branchId: "b1")
        XCTAssertTrue(succeededPin)
        XCTAssertNil(list.errorMessage)
        XCTAssertTrue(list.conversations[0].pinned)
    }

    func testToolNameCatalogNormalizationAndLabels() {
        XCTAssertEqual(MochyToolNameCatalog.normalize("mcp.server.Read-File"), "read_file")
        XCTAssertEqual(MochyToolNameCatalog.displayName(for: "bash"), "运行命令")
        XCTAssertEqual(MochyToolNameCatalog.displayName(for: "ls"), "列出目录")
        XCTAssertEqual(MochyToolNameCatalog.displayName(for: "web_search"), "搜索网页")
        XCTAssertEqual(MochyToolNameCatalog.displayName(for: "subagent"), "子 Agent")
        XCTAssertEqual(MochyToolNameCatalog.displayName(for: "cloud_tree"), "查看云端文件")
        XCTAssertEqual(MochyToolNameCatalog.displayName(for: "custom_tool"), "custom_tool")
    }

    @MainActor
    private func waitUntil(
        timeout: Duration = .seconds(3),
        file: StaticString = #filePath,
        line: UInt = #line,
        condition: () -> Bool
    ) async {
        let deadline = ContinuousClock.now + timeout
        while !condition() && ContinuousClock.now < deadline {
            await Task.yield()
        }
        XCTAssertTrue(condition(), "Timed out waiting for expected state", file: file, line: line)
    }

    @MainActor
    private func makeAuthenticatedSession(host: String) async throws -> AppSessionStore {
        let defaults = UserDefaults(suiteName: "mochy.auth.\(UUID().uuidString)")!
        let session = AppSessionStore(
            credentialStore: InMemoryCredentialStore(),
            userDefaults: defaults,
            apiSession: APISession(urlSession: MockURLProtocol.makeSession()),
            storageKeyPrefix: "test"
        )
        try await session.signInWithToken(origin: URL(string: "https://\(host)")!, token: "tok_test")
        return session
    }
}
