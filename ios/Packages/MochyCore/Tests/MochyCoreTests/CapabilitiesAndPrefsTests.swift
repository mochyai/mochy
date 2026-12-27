import Foundation
import XCTest
@testable import MochyCore

final class CapabilitiesAndPrefsTests: XCTestCase {
    private func makeDefaults() -> UserDefaults {
        UserDefaults(suiteName: "mochy.test.capsprefs.\(UUID().uuidString)")!
    }

    @MainActor
    private func makeSignedInSession(host: String) async throws -> AppSessionStore {
        let store = AppSessionStore(
            credentialStore: InMemoryCredentialStore(),
            userDefaults: makeDefaults(),
            apiSession: APISession(urlSession: MockURLProtocol.makeSession()),
            storageKeyPrefix: "test.\(UUID().uuidString.prefix(6))"
        )
        try await store.signInWithToken(origin: URL(string: "https://\(host)")!, token: "tok_test_123")
        return store
    }

    // MARK: - Capabilities Decoding, Unauthenticated Request & Per-Server Cache

    @MainActor
    func testCapabilitiesDecodingAndStorePerServerCaching() async throws {
        let hostA = "caps-a-\(UUID().uuidString.prefix(8).lowercased()).test"
        let hostB = "caps-b-\(UUID().uuidString.prefix(8).lowercased()).test"
        let sawAuthHeader = LockedBox<Bool>(false)
        let shouldFailA = LockedBox<Bool>(false)

        MockURLProtocol.register(host: hostA) { req in
            if req.value(forHTTPHeaderField: "Authorization") != nil { sawAuthHeader.set(true) }
            if shouldFailA.get() { throw URLError(.notConnectedToInternet) }
            let json = #"{"form":"cloud","identity":"oidc","sandboxes":["docker","vm"],"sandbox_tiers":["small","large"],"sandbox_profiles":["base"],"preview_mode":"isolated_proxy","isolation_available":true,"strong_isolation":true,"web_search":true,"blob_public_url":true,"cloud_space":true,"machines_enabled":false,"memory":true,"push":true}"#.data(using: .utf8)!
            return (makeHTTPResponse(url: req.url!), json)
        }
        MockURLProtocol.register(host: hostB) { req in
            let json = #"{"form":"single","identity":"builtin","sandboxes":[],"machines_enabled":false}"#.data(using: .utf8)!
            return (makeHTTPResponse(url: req.url!), json)
        }
        defer {
            MockURLProtocol.unregister(host: hostA)
            MockURLProtocol.unregister(host: hostB)
        }

        let defaults = makeDefaults()
        let client = CapabilitiesClient(urlSession: MockURLProtocol.makeSession())
        let store = CapabilitiesStore(client: client, userDefaults: defaults, storageKeyPrefix: "testcaps")
        let originA = URL(string: "https://\(hostA)")!
        let originB = URL(string: "https://\(hostB)")!

        store.applyOrigin(originA)
        XCTAssertFalse(store.showCloudSpace)
        XCTAssertFalse(store.showEnvironments)

        await store.load()
        XCTAssertFalse(sawAuthHeader.get())
        XCTAssertTrue(store.loaded)
        XCTAssertTrue(store.showCloudSpace)
        XCTAssertTrue(store.showEnvironments)
        XCTAssertEqual(store.previewMode, .isolatedProxy)
        XCTAssertEqual(store.sandboxTiers, ["small", "large"])
        XCTAssertTrue(store.strongIsolation)
        XCTAssertTrue(store.memory)

        shouldFailA.set(true)
        let restarted = CapabilitiesStore(client: client, userDefaults: defaults, storageKeyPrefix: "testcaps")
        restarted.applyOrigin(originA)
        XCTAssertTrue(restarted.showCloudSpace)
        XCTAssertTrue(restarted.showEnvironments)
        XCTAssertFalse(restarted.loaded)
        await restarted.refreshOnReconnectOrForeground()
        XCTAssertFalse(restarted.loaded)
        XCTAssertTrue(restarted.showCloudSpace)
        XCTAssertNotNil(restarted.lastError)

        restarted.applyOrigin(originB)
        XCTAssertFalse(restarted.showCloudSpace)
        await restarted.load(force: true)
        XCTAssertTrue(restarted.loaded)
        XCTAssertTrue(restarted.showCloudSpace)
        XCTAssertFalse(restarted.showEnvironments)
    }

    // MARK: - Local Display Preferences Persistence & Server Preference Sync

    @MainActor
    func testLocalPreferencesDefaultsAndPersistence() {
        let defaults = makeDefaults()
        let shared = makeDefaults()
        let store = PreferencesStore(userDefaults: defaults, sharedUserDefaults: shared, storageKeyPrefix: "p")

        XCTAssertEqual(store.theme, .system)
        XCTAssertEqual(store.accentPreset, .violet)
        XCTAssertEqual(MochyAccentPresetID.allCases.count, 9)
        XCTAssertEqual(store.lightStyle, .clear)
        XCTAssertTrue(store.secondaryLongContentAutoCollapse)
        XCTAssertFalse(store.reasoningShowHeader)
        XCTAssertFalse(store.hideTimestamp)
        XCTAssertTrue(store.immersiveChat)
        XCTAssertFalse(store.conversationListCompact)
        XCTAssertTrue(store.conversationRunningHalo)
        XCTAssertTrue(store.conversationPeek)
        XCTAssertFalse(store.hideSubagentConversations)
        XCTAssertTrue(store.showShadow)
        XCTAssertTrue(store.toolCallCompact)
        XCTAssertFalse(store.mergeToolCalls)
        XCTAssertTrue(store.autoExpandStreamingTools)
        XCTAssertEqual(store.sessionPanelLayout, .tiles)
        XCTAssertEqual(store.fileInspectorStyle, .inset)
        XCTAssertFalse(store.systemNotifications)
        XCTAssertTrue(store.openLinksInNewTab)
        XCTAssertTrue(store.hapticsEnabled)
        XCTAssertTrue(store.ambientSoundEnabled)

        store.theme = .dark; store.accentPreset = .pine; store.lightStyle = .classic
        store.secondaryLongContentAutoCollapse = false; store.reasoningShowHeader = true
        store.hideTimestamp = true; store.immersiveChat = false
        store.conversationListCompact = true; store.conversationRunningHalo = false
        store.conversationPeek = false; store.hideSubagentConversations = true
        store.showShadow = false; store.toolCallCompact = false
        store.mergeToolCalls = true; store.autoExpandStreamingTools = false
        store.sessionPanelLayout = .drawer; store.fileInspectorStyle = .tapered
        store.systemNotifications = true; store.openLinksInNewTab = false
        store.hapticsEnabled = false; store.ambientSoundEnabled = false

        let reloaded = PreferencesStore(userDefaults: defaults, sharedUserDefaults: shared, storageKeyPrefix: "p")
        XCTAssertEqual(reloaded.theme, .dark)
        XCTAssertEqual(reloaded.accentPreset, .pine)
        XCTAssertEqual(shared.string(forKey: "mochy.theme.accent"), "pine")
        XCTAssertEqual(reloaded.lightStyle, .classic)
        XCTAssertFalse(reloaded.secondaryLongContentAutoCollapse)
        XCTAssertTrue(reloaded.reasoningShowHeader)
        XCTAssertTrue(reloaded.hideTimestamp)
        XCTAssertFalse(reloaded.immersiveChat)
        XCTAssertTrue(reloaded.conversationListCompact)
        XCTAssertFalse(reloaded.conversationRunningHalo)
        XCTAssertFalse(reloaded.conversationPeek)
        XCTAssertTrue(reloaded.hideSubagentConversations)
        XCTAssertFalse(reloaded.showShadow)
        XCTAssertFalse(reloaded.toolCallCompact)
        XCTAssertTrue(reloaded.mergeToolCalls)
        XCTAssertFalse(reloaded.autoExpandStreamingTools)
        XCTAssertEqual(reloaded.sessionPanelLayout, .drawer)
        XCTAssertEqual(reloaded.fileInspectorStyle, .tapered)
        XCTAssertTrue(reloaded.systemNotifications)
        XCTAssertFalse(reloaded.openLinksInNewTab)
        XCTAssertFalse(reloaded.hapticsEnabled)
        XCTAssertFalse(reloaded.ambientSoundEnabled)
    }

    @MainActor
    func testServerPreferenceSyncAndExplicitErrorReporting() async throws {
        let host = "prefs-\(UUID().uuidString.prefix(8).lowercased()).test"
        let failConsentPut = LockedBox<Bool>(false)
        let consentEnabled = LockedBox<Bool>(true)
        let memEnabled = LockedBox<Bool>(false)
        let defaultImgModel = LockedBox<String>("img-v1")

        MockURLProtocol.register(host: host) { req in
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/capabilities"):
                return (makeHTTPResponse(url: req.url!), #"{"form":"single","identity":"builtin","sandboxes":[]}"#.data(using: .utf8)!)
            case ("GET", "/api/auth/userinfo"):
                return (makeHTTPResponse(url: req.url!), #"{"sub":"u1","name":"Test"}"#.data(using: .utf8)!)
            case ("GET", "/api/memory/settings"):
                return (makeHTTPResponse(url: req.url!), #"{"enabled":\#(memEnabled.get()),"model":"m-mem","default_model":"m-def","retry_at":""}"#.data(using: .utf8)!)
            case ("PUT", "/api/memory/settings"):
                if let b = req.httpBody, let obj = try? JSONSerialization.jsonObject(with: b) as? [String: Any], let v = obj["enabled"] as? Bool { memEnabled.set(v) }
                return (makeHTTPResponse(url: req.url!), #"{"enabled":\#(memEnabled.get()),"model":"m-mem","default_model":"m-def"}"#.data(using: .utf8)!)
            case ("GET", "/api/experience/consent"):
                return (makeHTTPResponse(url: req.url!), #"{"enabled":\#(consentEnabled.get())}"#.data(using: .utf8)!)
            case ("PUT", "/api/experience/consent"):
                if failConsentPut.get() {
                    return (makeHTTPResponse(url: req.url!, statusCode: 500), #"{"error":"write_failed","message":"db busy"}"#.data(using: .utf8)!)
                }
                consentEnabled.set(false)
                return (makeHTTPResponse(url: req.url!), #"{"enabled":false}"#.data(using: .utf8)!)
            case ("GET", "/api/model/settings"):
                return (makeHTTPResponse(url: req.url!), #"{"manual_channel_switch":true,"default_image_model":"\#(defaultImgModel.get())","title_summary_enabled":false,"title_summary_model":"fast-1"}"#.data(using: .utf8)!)
            case ("PUT", "/api/model/settings"):
                if let b = req.httpBody, let obj = try? JSONSerialization.jsonObject(with: b) as? [String: Any], let img = obj["default_image_model"] as? String { defaultImgModel.set(img) }
                return (makeHTTPResponse(url: req.url!), #"{"manual_channel_switch":true,"default_image_model":"\#(defaultImgModel.get())","title_summary_enabled":false,"title_summary_model":"fast-1"}"#.data(using: .utf8)!)
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeSignedInSession(host: host)
        let prefs = PreferencesStore(session: session, userDefaults: makeDefaults(), storageKeyPrefix: "srv")

        let ok = await prefs.loadServerPreferences()
        XCTAssertTrue(ok)
        XCTAssertTrue(prefs.memoryLoaded)
        XCTAssertFalse(prefs.memoryEnabled)
        XCTAssertEqual(prefs.memoryModel, "m-mem")
        XCTAssertTrue(prefs.experienceImprovementEnabled)
        XCTAssertTrue(prefs.manualChannelSwitch)
        XCTAssertEqual(prefs.defaultImageModel, "img-v1")
        XCTAssertFalse(prefs.titleSummaryEnabled)

        try await prefs.setMemoryEnabled(true)
        XCTAssertTrue(prefs.memoryEnabled)
        try await prefs.setDefaultImageModel("img-v2")
        XCTAssertEqual(prefs.defaultImageModel, "img-v2")

        failConsentPut.set(true)
        do {
            try await prefs.setExperienceImprovementEnabled(false)
            XCTFail("Expected server error to propagate")
        } catch let err as MochyAPIError {
            XCTAssertEqual(err.statusCode, 500)
        }
        XCTAssertTrue(prefs.experienceImprovementEnabled)

        prefs.resetServerPreferences()
        XCTAssertFalse(prefs.memoryLoaded)
        XCTAssertEqual(prefs.defaultImageModel, "")
    }

    // MARK: - Conversation Tree, Environment, Compaction, Tasks, Monitors & Search

    @MainActor
    func testTreeEnvironmentCompactionTasksMonitorsAndSearchEndpoints() async throws {
        let host = "tree-\(UUID().uuidString.prefix(8).lowercased()).test"
        let recorded = LockedBox<[String]>([])

        MockURLProtocol.register(host: host) { req in
            let method = req.httpMethod ?? "GET"
            let path = req.url?.path ?? ""
            recorded.set(recorded.get() + ["\(method) \(path)"])
            switch (method, path) {
            case ("GET", "/api/capabilities"):
                return (makeHTTPResponse(url: req.url!), #"{"form":"cloud","identity":"builtin","sandboxes":["docker"]}"#.data(using: .utf8)!)
            case ("GET", "/api/auth/userinfo"):
                return (makeHTTPResponse(url: req.url!), #"{"sub":"u1","name":"Alice"}"#.data(using: .utf8)!)
            case ("GET", "/api/trees/t1/messages"):
                let body = #"{"tree_id":"t1","branches":[{"branch_id":"b1","messages":[{"no":1,"parent_no":0,"branch_id":"b1","created_at":"2026-01-01T00:00:00Z","node":{"id":"n1","role":"user","parts":[{"t":"text","text":"hi"}]}},{"no":2,"parent_no":1,"branch_id":"b1","created_at":"2026-01-01T00:00:05Z","node":{"id":"n2","role":"assistant","parts":[{"t":"text","text":"hello"}]}}]},{"branch_id":"b2","messages":[{"no":1,"parent_no":0,"branch_id":"b1","created_at":"2026-01-01T00:00:00Z","node":{"id":"n1","role":"user","parts":[{"t":"text","text":"hi"}]}},{"no":3,"parent_no":1,"branch_id":"b2","created_at":"2026-01-01T00:00:09Z","node":{"id":"n3","role":"assistant","parts":[{"t":"text","text":"alt"}]}}]}]}"#.data(using: .utf8)!
                return (makeHTTPResponse(url: req.url!), body)
            case ("GET", "/api/branches/b1/leaf"):
                return (makeHTTPResponse(url: req.url!), #"{"branch_id":"b2"}"#.data(using: .utf8)!)
            case ("GET", "/api/branches/b1/files"):
                return (makeHTTPResponse(url: req.url!), #"{"files":[{"id":"f1","name":"report.md","size":512,"source":"delivered","mime":"text/markdown"}]}"#.data(using: .utf8)!)
            case ("POST", "/api/branches/b1/attachments/resolve"):
                return (makeHTTPResponse(url: req.url!), #"{"resolved":{"attachment:/n1/0":{"key":"k1","mime":"image/png","origin_key":"ok1","url":"https://cdn.example/k1"}}}"#.data(using: .utf8)!)
            case ("GET", "/api/branches/b1/attachments/content"):
                return (makeHTTPResponse(url: req.url!, headers: ["Content-Type": "image/png"]), Data([0x89, 0x50]))
            case ("POST", "/api/branches/b1/switch-channel"):
                return (makeHTTPResponse(url: req.url!), #"{"channel":"p2"}"#.data(using: .utf8)!)
            case ("GET", "/api/branches/b1/environment"):
                let body = #"{"branch_id":"b1","tree_id":"t1","trust":"personal","env_locked":false,"focus":{"kind":"machine","machine_id":"m1"},"mounts":[{"machine_id":"m1","attached_at":"2026-01-01T00:00:00Z"}],"mounted_worlds":["w1",{"world_id":"w2","name":"Workspace","lifecycle":"persistent_workspace"}]}"#.data(using: .utf8)!
                return (makeHTTPResponse(url: req.url!), body)
            case ("POST", "/api/branches/b1/environment/mounts"),
                 ("DELETE", "/api/branches/b1/environment/mounts/m1"),
                 ("DELETE", "/api/branches/b1/environment/world-mounts/w1"),
                 ("PUT", "/api/branches/b1/environment/focus"):
                return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            case ("PUT", "/api/branches/b1/environment/lock"):
                return (makeHTTPResponse(url: req.url!), #"{"branch_id":"b1","tree_id":"t1","trust":"isolated","env_locked":true,"mounts":[]}"#.data(using: .utf8)!)
            case ("POST", "/api/branches/b1/compact"):
                return (makeHTTPResponse(url: req.url!, statusCode: 202), #"{"tree":"t1","branch":"b1","run":"r_cmp","queued":false}"#.data(using: .utf8)!)
            case ("GET", "/api/branches/b1/events"):
                return (makeHTTPResponse(url: req.url!, headers: ["Content-Type": "text/event-stream"]), "event: message\ndata: {\"type\":\"RUN_FINISHED\",\"threadId\":\"t1\",\"runId\":\"r_cmp\"}\n\n".data(using: .utf8)!)
            case ("GET", "/api/branches/b1/messages"):
                let body = #"{"tree_id":"t1","branch_id":"b1","messages":[{"no":1,"parent_no":0,"branch_id":"b1","created_at":"2026-01-01T00:00:00Z","node":{"id":"n1","role":"user","parts":[{"t":"text","text":"hi"}]}},{"no":2,"parent_no":1,"branch_id":"b1","created_at":"2026-01-01T00:00:05Z","node":{"id":"n2","role":"assistant","parts":[{"t":"text","text":"done"}]}}]}"#.data(using: .utf8)!
                return (makeHTTPResponse(url: req.url!), body)
            case ("GET", "/api/branches/b1/questions"), ("GET", "/api/branches/b1/inbox"):
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            case ("GET", "/api/trees/t1/tasks"):
                return (makeHTTPResponse(url: req.url!), #"{"tasks":[{"id":"tk1","call_id":"c1","run_id":"r1","tool":"bash","status":"running","rounds":2}],"agents":[{"parent_session_id":"b1","parent_run_id":"r1","session_id":"b_sub","call_id":"c2"}]}"#.data(using: .utf8)!)
            case ("POST", "/api/trees/t1/tasks/tk1/cancel"):
                return (makeHTTPResponse(url: req.url!), #"{"id":"tk1","call_id":"c1","run_id":"r1","tool":"bash","status":"cancelled"}"#.data(using: .utf8)!)
            case ("GET", "/api/trees/t1/monitors"):
                return (makeHTTPResponse(url: req.url!), #"{"monitors":[{"id":"mon1","description":"Deploy check","prompt":"check","interval_ms":600000,"has_command":true,"recurring":true,"status":"active","fires":2,"check_errors":0,"next_at":"2026-06-01T10:10:00Z","expires_at":"2026-06-01T12:00:00Z","created_at":"2026-06-01T10:00:00Z","branch":"b1"}]}"#.data(using: .utf8)!)
            case ("POST", "/api/trees/t1/monitors/mon1/cancel"):
                return (makeHTTPResponse(url: req.url!), #"{"id":"mon1","description":"Deploy check","status":"cancelled","branch":"b1"}"#.data(using: .utf8)!)
            case ("GET", "/api/activity/search"):
                return (makeHTTPResponse(url: req.url!), #"{"branches":[{"branch_id":"b1","tree_id":"t1","title":"Final Title","previous_titles":["Old Draft Name"],"last_message":"ok","pinned":false,"updated_at":"2026-01-01T00:00:00Z","running":false,"has_unread":false}]}"#.data(using: .utf8)!)
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeSignedInSession(host: host)
        let client = ConversationTreeClient(session: session.apiSession)

        let treeSnap = try await client.fetchTreeMessages(treeOrBranchId: "t1")
        XCTAssertEqual(treeSnap.treeId, "t1")
        XCTAssertEqual(treeSnap.messages.count, 3)
        let leaf = try await client.fetchBranchLeaf(branchId: "b1")
        XCTAssertEqual(leaf, "b2")
        let files = try await client.fetchBranchFiles(branchId: "b1")
        XCTAssertEqual(files.first?.name, "report.md")

        let resolved = try await client.resolveBranchAttachments(branchId: "b1", refs: ["attachment:/n1/0", "attachment:/n1/0"])
        XCTAssertEqual(resolved["attachment:/n1/0"]?.originKey, "ok1")
        let (bytes, mime) = try await client.fetchAttachmentContent(branchId: "b1", ref: "attachment:/n1/0")
        XCTAssertEqual(bytes, Data([0x89, 0x50]))
        XCTAssertEqual(mime, "image/png")

        try await client.switchChannel(branchId: "b1", to: "p2", from: "p1")
        let env = try await client.fetchBranchEnvironment(branchId: "b1")
        XCTAssertEqual(env.mountedWorlds.count, 2)
        XCTAssertEqual(env.mountedWorlds[0].worldId, "w1")
        XCTAssertEqual(env.mountedWorlds[1].name, "Workspace")
        try await client.mountBranchMachine(branchId: "b1", machineId: "m1")
        try await client.unmountBranchMachine(branchId: "b1", machineId: "m1")
        try await client.unmountBranchWorld(branchId: "b1", worldId: "w1")
        try await client.setBranchEnvironmentFocus(branchId: "b1", focus: .sandbox(worldId: "w2"))
        let lockedState = try await client.setBranchEnvironmentLock(branchId: "b1", locked: true)
        XCTAssertEqual(lockedState?.envLocked, true)

        let tasks = try await client.fetchTreeTasks(treeId: "t1", includeAgents: true)
        XCTAssertEqual(tasks.tasks.first?.status, .running)
        XCTAssertEqual(tasks.agents.first?.sessionId, "b_sub")
        let cancelledTask = try await client.cancelTreeTask(treeId: "t1", taskId: "tk1")
        XCTAssertEqual(cancelledTask.status, .cancelled)

        let monitors = try await client.fetchTreeMonitors(treeId: "t1")
        XCTAssertEqual(monitors.count, 1)
        XCTAssertEqual(MonitorStatus.checkFailing.endLabel, "检查连续失败")
        let now = MochyJSON.parseISO8601("2026-06-01T10:15:00Z")!
        if case .at(let nextFire) = MonitorSchedule.nextFire(for: monitors[0], now: now) {
            XCTAssertEqual(nextFire, MochyJSON.parseISO8601("2026-06-01T10:20:00Z"))
        } else {
            XCTFail("Expected interval monitor to step forward to 10:20:00Z")
        }
        let cancelledMonitor = try await client.cancelTreeMonitor(treeId: "t1", monitorId: "mon1")
        XCTAssertEqual(cancelledMonitor.status, .cancelled)

        let search = try await client.searchConversations(query: "old draft", limit: 100)
        XCTAssertEqual(search.first?.matchedPreviousTitle(for: "old draft"), "Old Draft Name")

        let streamReq = try client.makeActivityStreamRequest(limit: 50, known: ["t1": 4])
        XCTAssertEqual(streamReq.httpMethod, "POST")
        XCTAssertEqual(streamReq.url?.path, "/api/activity/stream")
        XCTAssertEqual(ActivityStreamHelper.parseEvent(SSEEvent(event: "pref-changed", data: #"{"topic":"memory"}"#)), .prefChanged(.memory))
        XCTAssertEqual(ActivityStreamHelper.parseEvent(SSEEvent(event: "pref-changed", data: #"{"topic":"agent.branch_selection:b1"}"#)), .branchSelectionChanged(branchId: "b1"))

        let chatStore = ChatSessionStore(session: session, userDefaults: makeDefaults())
        await chatStore.openBranch("b1")
        XCTAssertTrue(chatStore.canCompactContext)
        await chatStore.compactContext()
        XCTAssertTrue(recorded.get().contains("POST /api/branches/b1/compact"))
    }

    // MARK: - Conversation Map Work Groups, Tool Stacks & 2D Layout

    func testConversationMapLayoutWorkGroupsStacksAndLivePlaceholders() {
        let base = Date(timeIntervalSince1970: 1_700_000_000)
        let u1 = ChatMessageItem(id: "u1", rowNo: 1, parentNo: 0, branchId: "b1", role: .user, content: "Investigate", createdAt: base)
        let t1 = ChatMessageItem(id: "a1", rowNo: 2, parentNo: 1, branchId: "b1", role: .assistant, content: "", toolCalls: [ToolCallItem(id: "tc1", name: "read_file", status: .completed)], createdAt: base.addingTimeInterval(2))
        let t2 = ChatMessageItem(id: "a2", rowNo: 3, parentNo: 2, branchId: "b1", role: .assistant, content: "", toolCalls: [ToolCallItem(id: "tc2", name: "grep", status: .completed)], createdAt: base.addingTimeInterval(4))
        let a3 = ChatMessageItem(id: "a3", rowNo: 4, parentNo: 3, branchId: "b1", role: .assistant, content: "Found root cause", createdAt: base.addingTimeInterval(6))
        let u2Alt = ChatMessageItem(id: "u2", rowNo: 5, parentNo: 1, branchId: "b2", role: .assistant, content: "Direct single reply", createdAt: base.addingTimeInterval(8))
        let live = ConversationMapLiveRun(sessionId: "b2", runId: "r_live", status: .running)

        let raw = ConversationMapLayoutEngine.buildNodes(
            from: [u1, t1, t2, a3, u2Alt],
            liveRuns: [live],
            liveParentBySession: ["b2": "u2"],
            branchNames: ["b1": "Main", "b2": "Alt"]
        )
        let collapsed = ConversationMapLayoutEngine.collapseTools(raw)
        let stacked = collapsed.first { $0.id == "a3" }
        XCTAssertEqual(stacked?.stack?.count, 3)
        XCTAssertEqual(stacked?.stackLayerCount, 2)
        XCTAssertEqual(stacked?.cardWidth, 180)
        XCTAssertEqual(ConversationMapLayoutEngine.stackOffset(in: stacked!, for: "a1"), 2)

        let overview = ConversationMapLayoutEngine.workGroups(from: collapsed, activeMessageId: "a3")
        let workNode = overview.first { $0.id == "work:a3" }
        XCTAssertNotNil(workNode)
        XCTAssertEqual(workNode?.cardWidth, 244)
        XCTAssertEqual(workNode?.work?.toolCount, 2)
        XCTAssertEqual(workNode?.work?.messageCount, 3)
        XCTAssertEqual(workNode?.work?.status, .done)
        XCTAssertTrue(overview.contains { $0.id == "u2" && $0.work == nil })
        XCTAssertTrue(overview.contains { $0.isLivePlaceholder && $0.parentId == "u2" })

        let laidOut = ConversationMapLayoutEngine.layout(nodes: overview, activeId: "work:a3")
        XCTAssertEqual(laidOut.laneWidth, 290)
        XCTAssertEqual(laidOut.activePath, ["u1", "work:a3"])
        XCTAssertEqual(laidOut.positions["u1"]?.x ?? 999, 0, accuracy: 0.001)
        XCTAssertEqual(laidOut.positions["work:a3"]?.x ?? 999, 0, accuracy: 0.001)
        XCTAssertEqual(laidOut.positions[live.nodeId]?.y ?? 0, 104 + 104 + 144, accuracy: 0.001)

        let detail = ConversationMapLayoutEngine.workDetail(for: workNode!, in: raw)
        XCTAssertEqual(detail.first?.id, "u1")
        XCTAssertNil(detail.first?.parentId)
    }
}
