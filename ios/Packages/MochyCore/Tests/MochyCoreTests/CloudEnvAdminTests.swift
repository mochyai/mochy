import Foundation
import Synchronization
import XCTest
@testable import MochyCore

final class CloudEnvAdminTests: XCTestCase {
    // MARK: - CloudSpace CRUD & 409 delete_impact_changed

    @MainActor
    func testCloudSpaceCRUDAndDeleteImpactConflict() async throws {
        let host = "cloud-\(UUID().uuidString.prefix(8).lowercased()).test"

        MockURLProtocol.register(host: host) { req in
            let method = req.httpMethod ?? "GET"
            let path = req.url?.path ?? ""
            let query = req.url?.query ?? ""

            switch (method, path) {
            case ("GET", "/api/capabilities"): return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin","cloud_space":true}"#.utf8))
            case ("GET", "/api/auth/userinfo"): return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"Admin","is_admin":true}"#.utf8))
            case ("GET", "/api/cloud-space/files"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"files":[{"id":"d1","name":"Projects","path":"Projects","is_dir":true,"size":0,"content_type":"","created_at":"2026-11-01T00:00:00Z"},{"id":"d2","name":"Documents","path":"Documents","is_dir":true,"size":0,"content_type":"","created_at":"2026-11-01T00:00:00Z"},{"id":"f1","name":".secret","path":".secret","is_dir":false,"size":10,"content_type":"text/plain","created_at":"2026-11-01T00:00:00Z"},{"id":"f2","name":"notes.md","path":"notes.md","is_dir":false,"size":42,"content_type":"text/markdown","created_at":"2026-11-01T00:00:00Z","preview_kind":"markdown","previewable":true}],"total":4,"limit":100,"offset":0,"current_path":""}"#.utf8))
            case ("POST", "/api/cloud-space/files"):
                XCTAssertTrue((req.value(forHTTPHeaderField: "Content-Type") ?? "").hasPrefix("multipart/form-data; boundary="))
                return (makeHTTPResponse(url: req.url!), Data(#"{"id":"f3","name":"up.txt","path":"Documents/up.txt","is_dir":false,"size":5,"content_type":"text/plain","created_at":"2026-11-01T00:00:00Z"}"#.utf8))
            case ("POST", "/api/cloud-space/folders"): return (makeHTTPResponse(url: req.url!), Data(#"{"id":"d3","name":"Work","path":"Work","is_dir":true,"size":0,"content_type":"","created_at":"2026-11-01T00:00:00Z"}"#.utf8))
            case ("POST", "/api/cloud-space/entries/f2/move"): return (makeHTTPResponse(url: req.url!), Data(#"{"id":"f2","name":"notes.md","path":"Documents/notes.md","is_dir":false,"size":42,"content_type":"text/markdown","created_at":"2026-11-01T00:00:00Z"}"#.utf8))
            case ("POST", "/api/cloud-space/folders/d1/move"): return (makeHTTPResponse(url: req.url!), Data(#"{"path":"Archive/Projects","moved_count":3,"folder":{"id":"d1","name":"Projects","path":"Archive/Projects","is_dir":true,"size":0,"content_type":"","created_at":"2026-11-01T00:00:00Z"}}"#.utf8))
            case ("GET", "/api/cloud-space/entries/f2/delete-impact"): return (makeHTTPResponse(url: req.url!), Data(#"{"affected_files":1,"session_count":2,"total_refs":3,"sibling_copies":1,"impact_token":"tok_1"}"#.utf8))
            case ("DELETE", "/api/cloud-space/entries/f2"):
                if query.contains("impact_token=tok_1") {
                    return (makeHTTPResponse(url: req.url!, statusCode: 409), Data(#"{"error":"delete_impact_changed","message":"impact drifted","impact":{"affected_files":1,"session_count":3,"total_refs":4,"sibling_copies":1,"impact_token":"tok_2"}}"#.utf8))
                }
                return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            case ("GET", "/api/cloud-space/entries/f2/references"): return (makeHTTPResponse(url: req.url!), Data(#"{"references":[{"tree_id":"t1","branch_id":"b1","title":"Refactor","node_id":"n1","created_at":"2026-11-01T00:00:00Z"}]}"#.utf8))
            case ("GET", "/api/cloud-space/files/f2/download-url"): return (makeHTTPResponse(url: req.url!), Data(#"{"url":"https://cdn.example.test/obj","expires_in":300,"mode":"direct","size":42,"content_type":"text/markdown"}"#.utf8))
            case ("POST", "/api/cloud-space/save-attachment"): return (makeHTTPResponse(url: req.url!), Data(#"{"id":"f9","name":"pic.png","path":"Pictures/pic.png","is_dir":false,"size":100,"content_type":"image/png","created_at":"2026-11-01T00:00:00Z"}"#.utf8))
            default: return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeSession(host: host)
        let client = CloudSpaceClient(session: session.apiSession)
        let store = CloudSpaceStore(client: client)

        await store.loadCurrentDirectory()
        XCTAssertEqual(store.visibleFiles.map(\.name), ["Documents", "Projects", "notes.md"])
        XCTAssertEqual(store.hiddenCount, 1)
        store.showHidden = true
        XCTAssertEqual(store.visibleFiles.count, 4)

        let uploaded = try await client.uploadFile(data: Data("hello".utf8), filename: "up.txt", mimeType: "text/plain", path: "Documents")
        let folder = try await store.createFolder(name: "Work")
        let movedFile = try await client.moveEntry(id: "f2", destPath: "Documents/notes.md")
        let movedDir = try await client.moveFolder(id: "d1", destPath: "Archive/Projects")
        let impact = try await client.getDeleteImpact(id: "f2", isDir: false)
        XCTAssertEqual([uploaded.path, folder.name, movedFile.path, impact.impactToken], ["Documents/up.txt", "Work", "Documents/notes.md", "tok_1"])
        XCTAssertEqual(movedDir.movedCount, 3)

        do {
            try await client.delete(id: "f2", isDir: false, force: true, impactToken: "tok_1")
            XCTFail("Expected 409 CloudDeleteConflictError")
        } catch let conflict as CloudDeleteConflictError {
            XCTAssertTrue(conflict.drifted)
            XCTAssertEqual(conflict.impact.impactToken, "tok_2")
            XCTAssertEqual(conflict.impact.sessionCount, 3)
        }
        try await client.delete(id: "f2", isDir: false, force: true, impactToken: "tok_2")

        await store.loadReferences(fileId: "f2")
        let dl = try await store.getDownloadURL(fileId: "f2")
        let saved = try await store.saveAttachment(SaveAttachmentRequest(branchId: "b1", ref: "r1", destPath: "Pictures/pic.png"))
        XCTAssertEqual(store.activeReferences.first?.branchId, "b1")
        XCTAssertEqual(dl.mode, "direct")
        XCTAssertEqual(saved.id, "f9")
    }

    // MARK: - FilePreview Kind, Encoding, Range & Export

    @MainActor
    func testFilePreviewKindEncodingRangeAndExport() async throws {
        XCTAssertEqual(FilePreviewRules.inferPreviewKind(name: "README.md", contentType: ""), .markdown)
        XCTAssertEqual(FilePreviewRules.inferPreviewKind(name: "photo.png", contentType: "image/png"), .image)
        XCTAssertEqual(FilePreviewRules.inferPreviewKind(name: "doc.pdf", contentType: "application/pdf"), .pdf)
        XCTAssertEqual(FilePreviewRules.inferPreviewKind(name: "clip.mp3", contentType: "audio/mpeg"), .audio)
        XCTAssertEqual(FilePreviewRules.inferPreviewKind(name: "demo.mp4", contentType: "video/mp4"), .video)
        XCTAssertEqual(FilePreviewRules.inferPreviewKind(name: "main.swift", contentType: ""), .text)
        XCTAssertEqual(FilePreviewRules.inferPreviewKind(name: "sheet.xlsx", contentType: ""), .unsupported)

        // Trailing partial UTF-8 multibyte sequence trimmed safely during chunked streaming.
        let fullBytes = Data("你好世界".utf8)
        let partial = fullBytes.prefix(fullBytes.count - 1)
        let decodedPartial = FilePreviewRules.decodePreviewText(partial, allowTrailingPartial: true)
        XCTAssertEqual(decodedPartial?.encoding, "utf-8")
        XCTAssertEqual(decodedPartial?.text, "你好世")
        XCTAssertNil(FilePreviewRules.decodePreviewText(Data([0x80, 0xFF, 0xFE, 0x80]), allowTrailingPartial: false))

        let host = "preview-\(UUID().uuidString.prefix(8).lowercased()).test"
        let cdnHost = "cdn-\(UUID().uuidString.prefix(8).lowercased()).test"
        let contentData = Data("hello range world".utf8)

        MockURLProtocol.register(host: host) { req in
            switch req.url?.path ?? "" {
            case "/api/capabilities": return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case "/api/auth/userinfo": return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"User","is_admin":false}"#.utf8))
            case "/api/cloud-space/files/cf1/download-url": return (makeHTTPResponse(url: req.url!), Data(#"{"url":"https://\#(cdnHost)/blob","expires_in":300,"mode":"direct","size":17,"content_type":"text/plain"}"#.utf8))
            case "/api/branches/b1/attachments/content": return (makeHTTPResponse(url: req.url!, headers: ["Content-Type": "application/pdf"]), Data("%PDF-1.7".utf8))
            case "/api/environments/c1/files/content": return (makeHTTPResponse(url: req.url!, headers: ["Content-Type": "text/plain"]), contentData)
            default: return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        MockURLProtocol.register(host: cdnHost) { req in
            let headers = ["Content-Type": "text/plain", "Content-Range": "bytes 0-16/17"]
            return (makeHTTPResponse(url: req.url!, statusCode: 206, headers: headers), contentData)
        }
        defer {
            MockURLProtocol.unregister(host: host)
            MockURLProtocol.unregister(host: cdnHost)
        }

        let session = try await makeSession(host: host)
        let store = FilePreviewStore(session: session)
        let cloudFile = PreviewFile(source: .cloudSpace, id: "cf1", name: "a.txt", path: "a.txt", size: 17, contentType: "text/plain", previewKind: .text, previewable: true)
        await store.open(cloudFile)
        XCTAssertEqual(store.text, "hello range world")
        XCTAssertEqual(store.encoding, "utf-8")
        XCTAssertEqual(store.totalBytes, 17)
        XCTAssertFalse(store.hasMore)

        let attachFile = PreviewFile(source: .attachment, id: "att1", branchId: "b1", ref: "ref_1", name: "spec.pdf", path: "spec.pdf", size: 8, contentType: "application/pdf", previewKind: .pdf)
        let attachURL = try store.buildContentURL(for: attachFile)
        XCTAssertTrue(attachURL.absoluteString.contains("/api/branches/b1/attachments/content"))
        XCTAssertTrue(attachURL.absoluteString.contains("ref=ref_1"))
        XCTAssertTrue(attachURL.absoluteString.contains("inline=1"))

        let envFile = PreviewFile(source: .container, id: "/app/a.txt", containerId: "c1", name: "a.txt", path: "/app/a.txt", size: 17, contentType: "text/plain")
        let exported = try await store.exportTemporaryFile(for: envFile)
        XCTAssertEqual(try Data(contentsOf: exported), contentData)
        try? FileManager.default.removeItem(at: exported.deletingLastPathComponent())
    }

    // MARK: - Environments, WorldBusy 409, Pairing & Grouping

    @MainActor
    func testEnvironmentsLifecycleWorldBusyPairingAndGrouping() async throws {
        XCTAssertEqual(normalizePairCode("abcd efgh"), "ABCD-EFGH")
        XCTAssertTrue(isValidPairCode("ab12cd34"))
        XCTAssertFalse(isValidPairCode("short"))

        let host = "env-\(UUID().uuidString.prefix(8).lowercased()).test"
        MockURLProtocol.register(host: host) { req in
            let method = req.httpMethod ?? "GET"
            let path = req.url?.path ?? ""
            let query = req.url?.query ?? ""
            switch (method, path) {
            case ("GET", "/api/capabilities"): return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin","sandboxes":["docker"]}"#.utf8))
            case ("GET", "/api/auth/userinfo"): return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"User","is_admin":true}"#.utf8))
            case ("GET", "/api/environments"): return (makeHTTPResponse(url: req.url!), Data(#"[{"id":"w1","world_id":"w1","lifecycle":"persistent_workspace","is_default":true,"state":"running","created":100,"work_dir":"/workspace"},{"id":"w2","world_id":"w2","lifecycle":"ephemeral_sandbox","source_title":"Fix","state":"stopped","created":200,"work_dir":"/workspace"}]"#.utf8))
            case ("POST", "/api/environments/w2/wake"): return (makeHTTPResponse(url: req.url!), Data(#"{"id":"w2","world_id":"w2","lifecycle":"ephemeral_sandbox","state":"running","created":200,"work_dir":"/workspace"}"#.utf8))
            case ("DELETE", "/api/environments/w1"):
                XCTAssertTrue(query.contains("confirm=true"))
                return (makeHTTPResponse(url: req.url!, statusCode: 409), Data(#"{"error":"world_busy","message":"active tasks","active_holds":["run","terminal"]}"#.utf8))
            case ("GET", "/api/environments/w1/files"): return (makeHTTPResponse(url: req.url!), Data(#"{"current_path":"/","parent_path":"/","entries":[{"name":"main.go","path":"/main.go","is_dir":false,"size":12,"modified_at":"2026-11-01","content_type":"text/plain","preview_kind":"text","previewable":true}],"next_cursor":"","truncated":false}"#.utf8))
            case ("GET", "/api/environments/w1/previews"): return (makeHTTPResponse(url: req.url!), Data(#"[{"id":"pv1","target_kind":"sandbox","port":3000,"initial_path":"/","expires_at":"2026-12-01T00:00:00Z","created_at":"2026-11-01T00:00:00Z"}]"#.utf8))
            case ("POST", "/api/environments/previews/pv1/open-ticket"): return (makeHTTPResponse(url: req.url!), Data(#"{"url":"https://preview.example.test/t","expires_at":"2026-12-01T00:00:00Z"}"#.utf8))
            case ("DELETE", "/api/environments/previews/pv1"): return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            case ("GET", "/api/machines"): return (makeHTTPResponse(url: req.url!), Data(#"{"machines":[{"id":"m1","name":"Laptop","os":"darwin","arch":"arm64","hostname":"mac","fingerprint":"fp1","client_version":"1.0","online":true,"created_at":"2026-11-01T00:00:00Z"}]}"#.utf8))
            case ("GET", "/api/machines/host"): return (makeHTTPResponse(url: req.url!), Data(#"{"pairing":true,"host":{"id":"m0","name":"Host","os":"linux","arch":"amd64","hostname":"srv","fingerprint":"fp0","client_version":"1.0","online":true,"created_at":"2026-11-01T00:00:00Z"}}"#.utf8))
            case ("GET", "/api/machines/pair/ABCD-EFGH"): return (makeHTTPResponse(url: req.url!), Data(#"{"code":"ABCD-EFGH","hostname":"devbox","os":"darwin","arch":"arm64","fingerprint":"fp9","client_version":"1.2","expires_at":"2026-11-01T01:00:00Z"}"#.utf8))
            case ("POST", "/api/machines/pair/confirm"): return (makeHTTPResponse(url: req.url!), Data(#"{"status":"pending"}"#.utf8))
            case ("GET", "/api/environment/default"): return (makeHTTPResponse(url: req.url!), Data(#"{"machine_id":"m1","host_id":"m0","sandbox":true}"#.utf8))
            case ("PUT", "/api/environment/default"): return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            default: return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeSession(host: host)
        let store = EnvironmentsStore(session: session)
        await store.loadAll()

        XCTAssertEqual(store.computers.map(\.id), ["m0", "m1"])
        XCTAssertEqual(store.persistentWorkspaces.map(\.id), ["w1"])
        XCTAssertEqual(store.ephemeralSandboxes.map(\.id), ["w2"])
        XCTAssertEqual(store.defaultMachineId, "m1")
        XCTAssertTrue(store.sandboxAvailable)

        let woken = try await store.wake(id: "w2")
        XCTAssertTrue(woken.isRunning)

        do {
            try await store.deleteEnvironment(id: "w1")
            XCTFail("Expected WorldBusyError")
        } catch let busy as WorldBusyError {
            XCTAssertEqual(busy.activeHolds, ["run", "terminal"])
            XCTAssertEqual(busy.formattedHoldReasons, "对话运行中、终端会话")
        }

        await store.loadFiles(environmentId: "w1")
        XCTAssertEqual(store.fileEntries.first?.name, "main.go")
        let previews = await store.loadPreviews(environmentKey: "w1")
        XCTAssertEqual(previews.first?.port, 3000)
        let ticket = try await store.mintOpenTicket(previewId: "pv1")
        XCTAssertEqual(ticket.url, "https://preview.example.test/t")
        try await store.revokePreview(previewId: "pv1", environmentKey: "w1")
        XCTAssertTrue(store.activePreviews(for: "w1").isEmpty)

        let pairPrev = try await store.fetchPairPreview(code: "abcd efgh")
        XCTAssertEqual(pairPrev.hostname, "devbox")
        let confirmed = try await store.confirmPair(code: "abcd efgh", name: "My Mac")
        XCTAssertEqual(confirmed.status, "pending")
        try await store.setDefaultMachine(machineId: "m0")
        XCTAssertEqual(store.defaultMachineId, "m0")
    }

    // MARK: - Terminal Protocol, Framing & Ring Buffer

    func testTerminalWebSocketRequestFramingAndRingBuffer() throws {
        let origin = URL(string: "https://chat.example.test")!
        let req = try TerminalProtocol.buildWebSocketRequest(origin: origin, bearerToken: "tok_secret", containerId: "env/1", cols: 1, rows: 999)
        XCTAssertEqual(req.url?.scheme, "wss")
        XCTAssertEqual(req.url?.absoluteString, "wss://chat.example.test/api/environments/env%2F1/terminal?cols=2&rows=300")
        XCTAssertEqual(req.value(forHTTPHeaderField: "Authorization"), "Bearer tok_secret")
        XCTAssertEqual(req.value(forHTTPHeaderField: "Sec-WebSocket-Protocol"), "terminal.v1")
        XCTAssertEqual(req.value(forHTTPHeaderField: "Origin"), "https://chat.example.test")

        let resizeJSON = try TerminalProtocol.encodeResizeFrame(cols: 120, rows: 40)
        let resizeObj = try XCTUnwrap(JSONSerialization.jsonObject(with: Data(resizeJSON.utf8)) as? [String: Any])
        XCTAssertEqual(resizeObj["type"] as? String, "resize")
        XCTAssertEqual(resizeObj["cols"] as? Int, 120)
        XCTAssertEqual(resizeObj["rows"] as? Int, 40)

        XCTAssertEqual(try TerminalProtocol.decodeServerMessage(#"{"type":"ready"}"#), .ready)
        XCTAssertEqual(try TerminalProtocol.decodeServerMessage(#"{"type":"exit","exitCode":130}"#), .exit(130))
        XCTAssertEqual(try TerminalProtocol.decodeServerMessage(#"{"type":"error","code":"terminal_idle_timeout","message":"idle"}"#), .error(code: "terminal_idle_timeout", message: "idle"))

        var ring = TerminalRingBuffer(capacityBytes: 8)
        ring.append(Data("12345".utf8))
        ring.append(Data("67890".utf8))
        XCTAssertEqual(String(data: ring.snapshot(), encoding: .utf8), "34567890")
    }

    // MARK: - SettingsAdmin Channels, Models, Agents, Search, Usage & Avatar

    @MainActor
    func testSettingsAdminChannelsModelsAgentsSearchUsageAndAvatar() async throws {
        let host = "admin-\(UUID().uuidString.prefix(8).lowercased()).test"
        let patchModelBody = LockedBox<Data?>(nil)

        MockURLProtocol.register(host: host) { req in
            let method = req.httpMethod ?? "GET"
            let path = req.url?.path ?? ""
            switch (method, path) {
            case ("GET", "/api/capabilities"): return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin","memory":true}"#.utf8))
            case ("GET", "/api/auth/userinfo"): return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"Admin","is_admin":true}"#.utf8))
            case ("GET", "/api/channels"): return (makeHTTPResponse(url: req.url!), Data(#"[{"id":"ch_1","key":"openai","name":"OpenAI","base_url":"https://api.example.test","formats":["responses"],"location":{"kind":"server"},"state":"enabled","version":2,"has_api_key":true,"bindings":[{"model":"mdl_1","model_key":"gpt-5","upstream":"gpt-5","formats":["responses"]}]}]"#.utf8))
            case ("GET", "/api/channels/official"): return (makeHTTPResponse(url: req.url!), Data(#"{"channels":[{"id":"managed:off","name":"Official","label":"官方","models":["gpt-5"],"balance":0,"position":0}]}"#.utf8))
            case ("GET", "/api/request-formats"): return (makeHTTPResponse(url: req.url!), Data(#"{"formats":["responses","chat_completions"]}"#.utf8))
            case ("GET", "/api/routing-policy"): return (makeHTTPResponse(url: req.url!), Data(#"{"sticky_ttl_sec":300,"slow_ttft_sec":20,"slow_ttft_auto":false,"first_frame_timeout_sec":120}"#.utf8))
            case ("POST", "/api/channels/probe"): return (makeHTTPResponse(url: req.url!), Data(#"{"auth":"ok","models":[{"id":"gpt-5","match":"gpt-5","context_window":200000}],"balance":{"kind":"account","amount":"12.50","currency":"USD"}}"#.utf8))
            case ("GET", "/api/models"): return (makeHTTPResponse(url: req.url!), Data(#"[{"id":"mdl_1","key":"gpt-5","name":"GPT 5","context_window":200000,"thinking_levels":["low","high"],"version":1},{"id":"mdl_off","name":"Hidden","official_only":true}]"#.utf8))
            case ("GET", "/api/models/presets"): return (makeHTTPResponse(url: req.url!), Data(#"[{"id":"gpt-5","name":"GPT 5","description":"Flagship","context_window":200000,"sweet_spot":120000,"official_thinking_levels":["off","low","high"]}]"#.utf8))
            case ("PATCH", "/api/catalog/mdl_1"):
                patchModelBody.set(req.httpBody)
                return (makeHTTPResponse(url: req.url!), Data(#"{"id":"mdl_1","key":"gpt-5","name":"GPT 5","version":2,"thinking_levels":null}"#.utf8))
            case ("GET", "/api/models/mdl_1/route-preview"): return (makeHTTPResponse(url: req.url!), Data(#"{"hops":[{"channel":"ch_1","key":"openai","name":"OpenAI","location":{"kind":"server"},"available":true,"sticky":true,"sticky_expires_in_ms":60000},{"channel":"ch_2","name":"Disabled","available":false,"reason":"disabled"}]}"#.utf8))
            case ("POST", "/api/models/match"): return (makeHTTPResponse(url: req.url!), Data(#"{"match":"gpt-5"}"#.utf8))
            case ("GET", "/api/agents"): return (makeHTTPResponse(url: req.url!), Data(#"{"agents":[{"id":"ag_1","version":3,"read_only":false,"spec":{"name":"Coder","instructions":"Code","model":"mdl_1","model_key":"gpt-5","thinking":"high","mode":"agent","tool_groups":["bash"],"default_lock_env":true}},{"id":"builtin:chat","version":1,"read_only":true,"spec":{"name":"Chat","instructions":"","mode":"chat"}}],"default_config":{"model_key":"gpt-5","thinking":"high","tool_groups":["bash"]}}"#.utf8))
            case ("GET", "/api/tools"): return (makeHTTPResponse(url: req.url!), Data(#"{"groups":["bash","files"]}"#.utf8))
            case ("GET", "/api/skills"): return (makeHTTPResponse(url: req.url!), Data(#"{"skills":[{"name":"pdf","description":"Read PDFs"},{"name":"internal","description":"Hidden","disable_model_invocation":true}]}"#.utf8))
            case ("GET", "/api/memory/sections"): return (makeHTTPResponse(url: req.url!), Data(#"{"sections":[{"name":"prefs","description":"Preferences"}]}"#.utf8))
            case ("GET", "/api/tools/web-settings"): return (makeHTTPResponse(url: req.url!), Data(#"{"method":"auto","model":"","provider":"","fetch_method":"direct","fetch_provider":"","keys":{"tavily":true},"deployment":"tavily","deployment_fetch":"","providers":["tavily"],"fetch_providers":["jina"]}"#.utf8))
            case ("GET", "/api/admin/usage/summary"): return (makeHTTPResponse(url: req.url!), Data(#"[{"user_id":"u1","user_name":"Alice","model":"gpt-5","calls":2,"prompt_tokens":100,"completion_tokens":50,"cached_tokens":10,"total_tokens":150,"avg_latency_ms":500,"failures":0,"cost_usd":0.1},{"user_id":"u1","user_name":"Alice","model":"mini","calls":1,"prompt_tokens":40,"completion_tokens":10,"cached_tokens":0,"total_tokens":50,"avg_latency_ms":200,"failures":1,"cost_usd":0.02},{"user_id":"u2","user_name":"","model":"gpt-5","calls":3,"prompt_tokens":200,"completion_tokens":100,"cached_tokens":0,"total_tokens":300,"avg_latency_ms":400,"failures":0,"cost_usd":0.2}]"#.utf8))
            case ("POST", "/api/user/avatar"):
                XCTAssertTrue((req.value(forHTTPHeaderField: "Content-Type") ?? "").hasPrefix("multipart/form-data; boundary="))
                return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            default: return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeSession(host: host)
        let store = SettingsAdminStore(session: session)

        await store.loadChannelsBundle()
        XCTAssertEqual(store.channels.first?.id, "openai")
        XCTAssertTrue(store.hasExhaustedOfficialChannel)
        XCTAssertEqual(store.requestFormats, ["responses", "chat_completions"])

        let probe = try await store.probeChannel(.saved(providerId: "openai", channelId: "ch_1"))
        XCTAssertEqual(probe.auth, "ok")
        XCTAssertEqual(probe.balance?.amount, "12.50")

        await store.loadModelsBundle()
        XCTAssertEqual(store.models.map(\.id), ["gpt-5"]) // official_only filtered
        let updatedModel = try await store.updateModel(id: "mdl_1", UpdateCatalogModelRequest(version: 1, thinkingLevels: .resetToOfficial))
        XCTAssertEqual(updatedModel.version, 2)
        let patchJSON = try XCTUnwrap(String(data: try XCTUnwrap(patchModelBody.get()), encoding: .utf8))
        XCTAssertTrue(patchJSON.contains(#""thinking_levels":null"#))

        let hops = try await store.fetchModelRoutePreview(modelId: "mdl_1")
        let matchedModel = try await store.matchUpstreamModel("gpt-5-preview")
        XCTAssertEqual(hops.count, 1)
        XCTAssertTrue(hops[0].sticky)
        XCTAssertEqual(matchedModel, "gpt-5")

        await store.loadAgentsBundle(includeMemorySections: true)
        XCTAssertEqual(store.agents.map(\.id), ["ag_1"]) // read_only filtered
        XCTAssertEqual(store.agents.first?.envPolicy, .isolated)
        XCTAssertEqual(store.toolGroups, ["bash", "files"])
        XCTAssertEqual(store.skills.map(\.name), ["pdf"]) // disable_model_invocation filtered
        XCTAssertEqual(store.memorySections.map(\.name), ["prefs"])

        await store.loadWebSearchSettings()
        XCTAssertEqual(store.searchSettings?.keys["tavily"], true)

        await store.loadUsageSummary()
        XCTAssertEqual(store.usageRollup.byUser.map(\.key), ["u2", "u1"]) // sorted by totalTokens desc
        XCTAssertEqual(store.usageRollup.byUser[0].label, "u2") // blank userName falls back to userId
        XCTAssertEqual(store.usageRollup.byModel.first?.key, "gpt-5")
        XCTAssertEqual(store.usageRollup.totals.totalTokens, 500)
        XCTAssertEqual(store.usageRollup.totals.costUsd, 0.32, accuracy: 0.0001)

        try await store.uploadAvatar(data: Data([0x89, 0x50, 0x4E, 0x47]), filename: "a.png", mimeType: "image/png")
        XCTAssertEqual(store.avatarVersion, 1)
        XCTAssertEqual(
            store.userAvatarURL(sub: "u1", version: 1)?.absoluteString,
            "https://\(host)/api/user/u1/avatar?v=1"
        )
    }

    @MainActor
    func testFilePreviewExportCleanupRemovesOnlyOwnedExports() async throws {
        let host = "preview-cleanup.\(UUID().uuidString.lowercased()).test"
        MockURLProtocol.register(host: host) { req in
            switch req.url?.path ?? "" {
            case "/api/capabilities": return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case "/api/auth/userinfo": return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"User","is_admin":false}"#.utf8))
            case "/api/branches/br_1/attachments/content":
                return (makeHTTPResponse(url: req.url!, statusCode: 200, headers: ["Content-Type": "text/plain"]), Data("hello export".utf8))
            default: return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeSession(host: host)
        let store = FilePreviewStore(session: session)
        let preview = PreviewFile(
            source: .attachment, id: "att_1", branchId: "br_1", ref: "ref_1",
            name: "notes.txt", path: "notes.txt", size: 12, contentType: "text/plain", previewKind: .text, previewable: true
        )
        let exportedURL = try await store.exportTemporaryFile(for: preview)
        let exportDir = exportedURL.deletingLastPathComponent()
        XCTAssertTrue(FileManager.default.fileExists(atPath: exportedURL.path))
        XCTAssertEqual(store.exportedTempURL, exportedURL)

        store.cleanupExportedTemporaryFile(at: exportedURL)
        XCTAssertFalse(FileManager.default.fileExists(atPath: exportedURL.path))
        XCTAssertFalse(FileManager.default.fileExists(atPath: exportDir.path))
        XCTAssertNil(store.exportedTempURL)

        let unrelatedURL = FileManager.default.temporaryDirectory.appendingPathComponent("mochy-unrelated-\(UUID().uuidString).txt")
        try Data("keep".utf8).write(to: unrelatedURL)
        defer { try? FileManager.default.removeItem(at: unrelatedURL) }
        store.cleanupExportedTemporaryFile(at: unrelatedURL)
        XCTAssertTrue(FileManager.default.fileExists(atPath: unrelatedURL.path))
    }

    // MARK: - Fix7: Logout->Login Isolation, Epoch Recall Fencing, Detached Send Recovery, Inbound & Settings

    @MainActor
    func testLogoutToLoginBDraftIsolationAndAccountScopeEpoch() async throws {
        let hostA = "iso-a-\(UUID().uuidString.prefix(8).lowercased()).test"
        let hostB = "iso-b-\(UUID().uuidString.prefix(8).lowercased()).test"
        for (host, sub) in [(hostA, "userA"), (hostB, "userB")] {
            MockURLProtocol.register(host: host) { req in
                switch req.url?.path ?? "" {
                case "/api/capabilities": return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
                case "/api/auth/userinfo": return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"\#(sub)","name":"\#(sub)","is_admin":false}"#.utf8))
                case "/api/auth/logout": return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
                default: return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
                }
            }
        }
        defer { MockURLProtocol.unregister(host: hostA); MockURLProtocol.unregister(host: hostB) }

        let suite = "mochy.fix7.logout.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }
        let session = AppSessionStore(
            credentialStore: InMemoryCredentialStore(), userDefaults: defaults,
            apiSession: APISession(urlSession: MockURLProtocol.makeSession()), storageKeyPrefix: "fix7"
        )

        try await session.signInWithToken(origin: URL(string: "https://\(hostA)")!, token: "tokA")
        let keyA = "\(try XCTUnwrap(session.activeServer?.id.uuidString)):userA"
        let chat = ChatSessionStore(session: session, userDefaults: defaults)
        XCTAssertEqual(chat.currentAccountKey, keyA)
        chat.draftText = "Account A secret draft"
        let epochAfterInit = chat.accountScopeEpoch

        // Logout clears in-memory state, bumps epoch, sets currentAccountKey = nil, and NEVER restores A's drafts.
        await session.signOut()
        chat.clearForLogout()
        XCTAssertEqual(chat.accountScopeEpoch, epochAfterInit + 1)
        XCTAssertNil(chat.currentAccountKey)
        XCTAssertEqual(chat.draftText, "")
        chat.resetForScopeChange()
        XCTAssertNil(chat.currentAccountKey)
        XCTAssertEqual(chat.draftText, "")

        // Transition nil -> Account B loads ONLY B's drafts (never A's).
        try await session.signInWithToken(origin: URL(string: "https://\(hostB)")!, token: "tokB")
        let keyB = "\(try XCTUnwrap(session.activeServer?.id.uuidString)):userB"
        chat.activateAccountScope(keyB)
        XCTAssertEqual(chat.currentAccountKey, keyB)
        XCTAssertEqual(chat.draftText, "")
        chat.draftText = "Account B draft"

        // Re-activating Account A restores ONLY A's persisted draft.
        chat.activateAccountScope(keyA)
        XCTAssertEqual(chat.draftText, "Account A secret draft")
    }

    @MainActor
    func testRecallAuthEpochFencingABARejectionPreEpochFileCacheAndUnrestorableGuard() async throws {
        let host = "epoch-recall-\(UUID().uuidString.prefix(8).lowercased()).test"
        let (enqueueStarted, enqueueCont) = AsyncStream<Void>.makeStream()
        let releaseEnqueue = DispatchSemaphore(value: 0)
        let (deleteStarted, deleteCont) = AsyncStream<Void>.makeStream()
        let releaseDelete = DispatchSemaphore(value: 0)
        let deleteIDs = Mutex<[String]>([])

        MockURLProtocol.register(host: host) { req in
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/capabilities"): return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case ("GET", "/api/auth/userinfo"): return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"uA","name":"A","is_admin":false}"#.utf8))
            case ("GET", "/api/branches/b1/messages"), ("GET", "/api/branches/b2/messages"): return (makeHTTPResponse(url: req.url!), Data(#"{"tree_id":"t1","messages":[]}"#.utf8))
            case ("GET", "/api/branches/b1/questions"), ("GET", "/api/branches/b2/questions"): return (makeHTTPResponse(url: req.url!), Data(#"{"questions":[]}"#.utf8))
            case ("GET", "/api/branches/b2/inbox"): return (makeHTTPResponse(url: req.url!), Data(#"{"items":[]}"#.utf8))
            case ("GET", "/api/branches/b1/inbox"):
                let body = #"{"items":[{"item":"inb_file","branch":"b1","seq":1,"deliver":"next_call","status":"queued","key":"k_file","message":{"text":""}},{"item":"inb_empty","branch":"b1","seq":2,"deliver":"next_call","status":"queued","message":{"text":"   "}},{"item":"inb_aba","branch":"b1","seq":3,"deliver":"next_call","status":"queued","message":{"text":"ABA turn"}}]}"#
                return (makeHTTPResponse(url: req.url!), Data(body.utf8))
            case ("POST", "/api/branches/b1/messages"):
                enqueueCont.yield(()); enqueueCont.finish(); _ = releaseEnqueue.wait(timeout: .now() + 2)
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"b1","run":"r1","queued":true,"item":"inb_file","seq":1,"deliver":"next_call","status":"queued","key":"k_file","message":{"text":""}}"#.utf8))
            case ("DELETE", "/api/inbox/inb_file"), ("DELETE", "/api/inbox/inb_empty"):
                deleteIDs.withLock { $0.append(String((req.url?.path ?? "").split(separator: "/").last ?? "")) }
                return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            case ("DELETE", "/api/inbox/inb_aba"):
                deleteIDs.withLock { $0.append("inb_aba") }; deleteCont.yield(()); deleteCont.finish()
                _ = releaseDelete.wait(timeout: .now() + 2)
                return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            default: return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { releaseEnqueue.signal(); releaseDelete.signal(); MockURLProtocol.unregister(host: host) }

        let session = try await makeSession(host: host)
        let suite = "mochy.fix7.recall.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }
        let chat = ChatSessionStore(session: session, userDefaults: defaults)
        let keyA = try XCTUnwrap(chat.currentAccountKey)

        // 1. Pre-epoch file caching: switch b1 -> b2 mid-enqueue; file cache still survives for b1 recall.
        await chat.openBranch("b1")
        chat.isStreaming = true
        let doc = MessageAttachment(id: "f1", kind: "file", key: "s3/doc.pdf", mimeType: "application/pdf", filename: "doc.pdf", size: 99)
        let sendTask = Task { @MainActor in
            await chat.sendMessageDetailed(text: "", attachments: [doc], admitKey: "k_file")
        }
        for await _ in enqueueStarted { break }
        await chat.openBranch("b2")
        releaseEnqueue.signal()
        let sendRes = await sendTask.value
        XCTAssertTrue(sendRes.admitted && !sendRes.appliedToCurrentView)

        await chat.openBranch("b1")
        // 2. Empty unrestorable item rejects BEFORE DELETE.
        let emptyRecall = await chat.withdrawQueued(itemId: "inb_empty")
        XCTAssertNil(emptyRecall)
        XCTAssertFalse(deleteIDs.withLock { $0.contains("inb_empty") })

        // 3. Cached file item succeeds and tombstone filters stale GET on reopen.
        let fileRecallRaw = await chat.withdrawQueued(itemId: "inb_file")
        let fileRecall = try XCTUnwrap(fileRecallRaw)
        XCTAssertEqual(fileRecall.images.first?.key, "s3/doc.pdf")
        await chat.openBranch("b1")
        XCTAssertFalse(chat.inboxItems.contains(where: { $0.item == "inb_file" }))

        // 4. A -> B -> A epoch fencing: epoch 1 -> 2 -> 3 rejects stale restore on same account key.
        let abaTask = Task { @MainActor in await chat.withdrawQueued(itemId: "inb_aba") }
        for await _ in deleteStarted { break }
        let epoch1 = chat.accountScopeEpoch
        chat.activateAccountScope("srvB:uB")
        XCTAssertEqual(chat.accountScopeEpoch, epoch1 + 1)
        chat.activateAccountScope(keyA)
        XCTAssertEqual(chat.accountScopeEpoch, epoch1 + 2)
        releaseDelete.signal()
        let abaResult = await abaTask.value
        XCTAssertNil(abaResult)
        XCTAssertEqual(chat.draftText, "")
    }

    @MainActor
    func testFailedDetachedNewDraftSendRecoversTextAndMediaWithoutLeak() async throws {
        let host = "detached-fail-\(UUID().uuidString.prefix(8).lowercased()).test"
        let gate1 = Mutex(false)
        let (started1, cont1) = AsyncStream<Void>.makeStream()
        let release1 = DispatchSemaphore(value: 0)
        let (started2, cont2) = AsyncStream<Void>.makeStream()
        let release2 = DispatchSemaphore(value: 0)

        MockURLProtocol.register(host: host) { req in
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/capabilities"): return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case ("GET", "/api/auth/userinfo"): return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"U","is_admin":false}"#.utf8))
            case ("POST", "/api/files/presign-upload"): return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            case ("POST", "/api/files/upload"): return (makeHTTPResponse(url: req.url!), Data(#"{"s3_key":"s3/f","name":"a.txt","mime":"text/plain","size":3}"#.utf8))
            case ("POST", "/api/trees"):
                let first = gate1.withLock { done -> Bool in if !done { done = true; return true }; return false }
                if first { cont1.yield(()); cont1.finish(); _ = release1.wait(timeout: .now() + 2) }
                else { cont2.yield(()); cont2.finish(); _ = release2.wait(timeout: .now() + 2) }
                return (makeHTTPResponse(url: req.url!, statusCode: 500), Data(#"{"error":"boom"}"#.utf8))
            default: return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { release1.signal(); release2.signal(); MockURLProtocol.unregister(host: host) }

        let session = try await makeSession(host: host)
        let suite = "mochy.fix7.detached.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }
        let chat = ChatSessionStore(session: session, userDefaults: defaults)
        var detached: [String] = []
        var restored: [String] = []
        var released: [String] = []
        chat.onNewDraftDetachedForInFlight = { detached.append($0) }
        chat.onDetachedDraftRestored = { key, _ in restored.append(key) }
        chat.onDraftSlotReleased = { released.append($0) }

        // Case 1: draftKeyNew is empty after ⌘N -> failed text & upload restore cleanly into draftKeyNew.
        chat.draftText = "failed prompt 1"
        let f1Raw = await chat.uploadFileAttachment(data: Data("1".utf8), filename: "1.txt", mimeType: "text/plain")
        let f1 = try XCTUnwrap(f1Raw)
        let t1 = Task { @MainActor in await chat.sendMessageDetailed(text: "failed prompt 1", attachments: [f1]) }
        for await _ in started1 { break }
        chat.openNewDraft()
        let eph1 = try XCTUnwrap(detached.last)
        release1.signal()
        let r1 = await t1.value
        XCTAssertFalse(r1.admitted)
        XCTAssertEqual(chat.draftText, "failed prompt 1")
        XCTAssertEqual(chat.pendingFileUploads(forBranchId: nil).map(\.id.uuidString), [f1.id])
        XCTAssertTrue(chat.pendingFileUploads(forBranchId: eph1).isEmpty)
        XCTAssertEqual(restored, [eph1])
        XCTAssertEqual(released, [eph1])
        XCTAssertNotNil(chat.errorMessage)

        // Case 2: user already typed & attached in draftKeyNew -> failed text prepends & both uploads preserved.
        let t2 = Task { @MainActor in await chat.sendMessageDetailed(text: "failed prompt 1", attachments: [f1]) }
        for await _ in started2 { break }
        chat.openNewDraft()
        let eph2 = try XCTUnwrap(detached.last)
        chat.draftText = "new draft text"
        let f2Raw = await chat.uploadFileAttachment(data: Data("2".utf8), filename: "2.txt", mimeType: "text/plain")
        let f2 = try XCTUnwrap(f2Raw)
        release2.signal()
        let r2 = await t2.value
        XCTAssertFalse(r2.admitted)
        XCTAssertEqual(chat.draftText, "failed prompt 1\nnew draft text")
        XCTAssertEqual(Set(chat.pendingFileUploads(forBranchId: nil).map(\.id.uuidString)), Set([f1.id, f2.id]))
        XCTAssertTrue(chat.pendingFileUploads(forBranchId: eph2).isEmpty)
        XCTAssertEqual(restored, [eph1, eph2])
        XCTAssertEqual(released, [eph1, eph2])
    }

    @MainActor
    func testInboundHeadWriteErrorSkipsWithoutStallingAndSettingsCatalogIdAndReprobe() async throws {
        // 1. Inbound head disk-write error returns .failedItem so later items drain without stalling.
        let tempDir = FileManager.default.temporaryDirectory
            .appendingPathComponent("mochy-fix7-inbound-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: tempDir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: tempDir) }
        let inbound = InboundShareStore(baseDirectoryURL: tempDir)
        let now = Date(timeIntervalSince1970: 1_760_200_000)
        let staged2 = try inbound.stageAttachment(
            batchID: "item-2", data: Data("payload".utf8), filename: "p.txt", mimeType: "text/plain", kind: .file
        )
        try inbound.enqueue(SharedInboundItem(id: "item-1", source: .shareExtension, text: "needs admitKey", autoSend: true, createdAt: now, boundAccountKey: "srv:u1"))
        try inbound.enqueue(SharedInboundItem(id: "item-2", source: .shareExtension, text: "ready item", autoSend: false, attachments: [staged2], createdAt: now.addingTimeInterval(1), boundAccountKey: "srv:u1"))

        let itemsDir = tempDir.appendingPathComponent("items", isDirectory: true)
        try FileManager.default.setAttributes([.posixPermissions: 0o500], ofItemAtPath: itemsDir.path)
        defer { _ = try? FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: itemsDir.path) }

        var skipped = Set<String>()
        if case .failedItem(let failedID, _) = inbound.prepareNextPendingItem(forAccountKey: "srv:u1", skipIds: skipped) {
            XCTAssertEqual(failedID, "item-1"); skipped.insert(failedID)
        } else { XCTFail("Expected .failedItem for read-only head item needing admitKey persistence") }
        guard case .ready(let secondItem) = inbound.prepareNextPendingItem(forAccountKey: "srv:u1", skipIds: skipped) else {
            return XCTFail("Expected .ready for item-2 after skipping failed head item")
        }
        XCTAssertEqual(secondItem.id, "item-2")
        // completeItem refuses to delete staged file while JSON deletion fails.
        XCTAssertFalse(inbound.completeItem(secondItem))
        XCTAssertEqual(try inbound.loadAttachmentData(staged2), Data("payload".utf8))
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: itemsDir.path)
        XCTAssertTrue(inbound.completeItem(secondItem))
        XCTAssertThrowsError(try inbound.loadAttachmentData(staged2))

        // 2. Settings catalogId binding lookup + fallback to /unlinked + cross-account CancellationError + re-probe intersection.
        let host = "settings-fix7-\(UUID().uuidString.prefix(8).lowercased()).test"
        let recordedPaths = Mutex<[String]>([])
        let (bindStarted, bindCont) = AsyncStream<Void>.makeStream()
        let releaseBind = DispatchSemaphore(value: 0)
        MockURLProtocol.register(host: host) { req in
            let path = req.url?.path ?? ""
            switch (req.httpMethod ?? "GET", path) {
            case ("GET", "/api/capabilities"): return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case ("GET", "/api/auth/userinfo"): return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"Admin","is_admin":true}"#.utf8))
            case ("POST", "/api/catalog/mdl_uuid_1/bind"): recordedPaths.withLock { $0.append(path) }; return (makeHTTPResponse(url: req.url!), Data(#"{"version":5}"#.utf8))
            case ("POST", "/api/channels/ch_1/unlinked"): recordedPaths.withLock { $0.append(path) }; return (makeHTTPResponse(url: req.url!), Data(#"{"version":2}"#.utf8))
            case ("POST", "/api/catalog/mdl_cancel/bind"):
                bindCont.yield(()); bindCont.finish(); _ = releaseBind.wait(timeout: .now() + 2)
                return (makeHTTPResponse(url: req.url!), Data(#"{"version":2}"#.utf8))
            case ("GET", "/api/channels"), ("GET", "/api/models"): return (makeHTTPResponse(url: req.url!), Data(#"[]"#.utf8))
            default: return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { releaseBind.signal(); MockURLProtocol.unregister(host: host) }

        let session = try await makeSession(host: host)
        let admin = SettingsAdminStore(session: session)
        let imported = [CatalogModel(id: "gpt-5", catalogId: "mdl_uuid_1", version: 4, name: "GPT-5")]
        let resolvedByKey = SettingsAdminStore.resolveCatalogModelForBinding(suggestedMatch: "gpt-5", upstreamId: "gpt-5-up", in: imported)
        XCTAssertEqual(resolvedByKey?.catalogId, "mdl_uuid_1")
        XCTAssertEqual(resolvedByKey?.version, 4)
        let resolvedByCatalogId = SettingsAdminStore.resolveCatalogModelForBinding(suggestedMatch: "mdl_uuid_1", upstreamId: "gpt-5-up", in: imported)
        XCTAssertEqual(resolvedByCatalogId?.catalogId, "mdl_uuid_1")
        let unresolved = SettingsAdminStore.resolveCatalogModelForBinding(suggestedMatch: "not-imported", upstreamId: "not-imported", in: imported)
        XCTAssertNil(unresolved)

        let boundVer = try await admin.addChannelBinding(
            providerId: "ch_1", modelId: resolvedByKey?.catalogId ?? "", overrideApiId: "gpt-5-up",
            target: BindingTarget(channelId: "ch_1", channelVersion: 1, catalogId: resolvedByKey?.catalogId, modelVersion: resolvedByKey?.version)
        )
        XCTAssertEqual(boundVer, 5)
        let unlinkedVer = try await admin.addChannelBinding(
            providerId: "ch_1", modelId: unresolved?.catalogId ?? "", overrideApiId: "custom-up",
            target: BindingTarget(channelId: "ch_1", channelVersion: 1, catalogId: nil, modelVersion: nil)
        )
        XCTAssertEqual(unlinkedVer, 2)
        XCTAssertEqual(recordedPaths.withLock { $0 }, ["/api/catalog/mdl_uuid_1/bind", "/api/channels/ch_1/unlinked"])

        // Cross-account scope reset during addChannelBinding throws CancellationError.
        let cancelTask = Task { @MainActor in try await admin.addChannelBinding(providerId: "ch_1", modelId: "mdl_cancel", overrideApiId: "up") }
        for await _ in bindStarted { break }
        admin.resetForScopeChange()
        releaseBind.signal()
        do { _ = try await cancelTask.value; XCTFail("Expected CancellationError on scope change during binding mutation") } catch is CancellationError {}

        // Re-probe refreshes remoteModels and intersects selectedUpstreamIDs to clear vanished models.
        let drafts = SettingsEditorDraftStore()
        let route = SettingsRoute.channelNew(presetId: "reprobe")
        let wizId = UUID()
        let initial = SettingsChannelNewDraft(
            wizardSessionId: wizId, probeGeneration: 1, selectedUpstreamIDs: ["m1", "m2", "vanished"], didSeedPreset: true, hasCompletedProbe: true
        )
        _ = drafts.setDraft(.channelNew(initial), for: route, isDirty: true)
        let applied = drafts.recordProbeOutcome(
            result: ChannelProbeResult(auth: "ok", models: [ChannelProbedModel(id: "m1", match: "m1"), ChannelProbedModel(id: "m4")]),
            error: nil, signature: "sig", for: route, wizardSessionId: wizId, probeGeneration: 1
        )
        XCTAssertTrue(applied)
        XCTAssertEqual(drafts.channelNewDraft(for: route)?.selectedUpstreamIDs, ["m1"])
    }

    @MainActor
    func testSettingsSubmitTokenScopeFencedMutationsProbeAndBindingResolution() async throws {
        // 1. Submit token prevents stale defer from clearing a newer submission after clearAll/clearDraft.
        let drafts = SettingsEditorDraftStore()
        let route = SettingsRoute.channelDetail(channelId: "ch_1")
        let tok1 = drafts.beginSubmitting(for: route)
        XCTAssertTrue(drafts.isSubmitting(for: route))
        drafts.clearAll()
        XCTAssertFalse(drafts.isSubmitting(for: route))
        let tok2 = drafts.beginSubmitting(for: route)
        drafts.endSubmitting(tok1, for: route)
        XCTAssertTrue(drafts.isSubmitting(for: route))
        drafts.endSubmitting(tok2, for: route)
        XCTAssertFalse(drafts.isSubmitting(for: route))

        // 2. First probe auto-selects ONLY imported catalog matches; manual deselect-all sticks on re-probe; failed re-probe clears all; connection edit resets flag.
        let newRoute = SettingsRoute.channelNew(presetId: "probe-parity")
        let wiz = UUID()
        let imported = [CatalogModel(id: "gpt-5", catalogId: "mdl_uuid_5", version: 7, name: "GPT-5")]
        let newDraft = SettingsChannelNewDraft(wizardSessionId: wiz, probeGeneration: 1, baseUrl: "https://a.test", selectedFormats: ["responses"], didSeedPreset: true)
        _ = drafts.setDraft(.channelNew(newDraft), for: newRoute, isDirty: true)
        let probed = ChannelProbeResult(auth: "ok", models: [
            ChannelProbedModel(id: "up-imported", match: "gpt-5"),
            ChannelProbedModel(id: "up-unimported", match: "claude-unimported"),
            ChannelProbedModel(id: "up-nomatch"),
        ])
        XCTAssertTrue(drafts.recordProbeOutcome(result: probed, error: nil, signature: "s1", for: newRoute, wizardSessionId: wiz, probeGeneration: 1, importedModels: imported))
        var afterFirst = try XCTUnwrap(drafts.channelNewDraft(for: newRoute))
        XCTAssertEqual(afterFirst.selectedUpstreamIDs, ["up-imported"])
        XCTAssertTrue(afterFirst.hasCompletedProbe)

        afterFirst.selectedUpstreamIDs = [] // User manually deselects all models
        _ = drafts.setDraft(.channelNew(afterFirst), for: newRoute, isDirty: true)
        XCTAssertTrue(drafts.recordProbeOutcome(result: probed, error: nil, signature: "s1", for: newRoute, wizardSessionId: wiz, probeGeneration: 1, importedModels: imported))
        XCTAssertEqual(drafts.channelNewDraft(for: newRoute)?.selectedUpstreamIDs, [])

        XCTAssertTrue(drafts.recordProbeOutcome(result: nil, error: "network failed", signature: nil, for: newRoute, wizardSessionId: wiz, probeGeneration: 1, importedModels: imported))
        let afterFail = try XCTUnwrap(drafts.channelNewDraft(for: newRoute))
        XCTAssertNil(afterFail.probeResult)
        XCTAssertNil(afterFail.probeSignature)
        XCTAssertEqual(afterFail.selectedUpstreamIDs, [])
        XCTAssertTrue(afterFail.hasCompletedProbe)

        var edited = afterFirst
        edited.baseUrl = "https://b.test"
        var probingFlag = true
        XCTAssertTrue(edited.applyConnectionEdit(from: afterFirst, isProbing: &probingFlag))
        XCTAssertFalse(edited.hasCompletedProbe)
        XCTAssertFalse(probingFlag)

        // 3. Detail probe switches from .saved to .draft when baseUrl, apiKey, or formats differ.
        let ch = AdminChannel(id: "openai", channelId: "ch_1", version: 3, name: "OAI", baseUrl: "https://api.test", supportedFormats: ["responses"])
        let cleanDetail = SettingsChannelEditDraft(name: "OAI", baseUrl: "https://api.test", selectedFormats: ["responses"], didHydrate: true, baseVersion: 3)
        XCTAssertEqual(SettingsAdminStore.resolveDetailProbeTarget(channel: ch, draft: cleanDetail), .saved(providerId: "openai", channelId: "ch_1", apiKey: nil))
        var dirtyDetail = cleanDetail; dirtyDetail.baseUrl = "https://mirror.test"; dirtyDetail.apiKeyDraft = "sk-new"
        if case .draft(let url, let fmts, _, let key, _, _) = SettingsAdminStore.resolveDetailProbeTarget(channel: ch, draft: dirtyDetail) {
            XCTAssertEqual(url, "https://mirror.test"); XCTAssertEqual(fmts, ["responses"]); XCTAssertEqual(key, "sk-new")
        } else { XCTFail("Expected .draft probe target for modified connection") }

        // 4. Binding replacement resolves both sides to real catalogId + real version (nil on unresolved model).
        let catalog2 = [imported[0], CatalogModel(id: "gpt-4o", catalogId: "mdl_uuid_4o", version: 9, name: "4o")]
        let replaceReq = try XCTUnwrap(SettingsAdminStore.buildReplaceBindingRequest(
            fromModelId: "gpt-5", fromUpstream: "up-old", fromBaseModelVersion: 7,
            toModelId: "gpt-4o", toUpstream: "up-new", channelVersion: 3, formats: ["responses"], catalogModels: catalog2
        ))
        XCTAssertEqual(replaceReq.from, BindingSide(model: "mdl_uuid_5", upstream: "up-old", version: 7))
        XCTAssertEqual(replaceReq.to, BindingSide(model: "mdl_uuid_4o", upstream: "up-new", version: 9))
        XCTAssertNil(SettingsAdminStore.buildReplaceBindingRequest(
            fromModelId: "missing", fromUpstream: "u", fromBaseModelVersion: nil,
            toModelId: "", toUpstream: "u", channelVersion: 3, formats: [], catalogModels: catalog2
        ))

        // 5. Scope-fenced mutations convert post-switch HTTP errors to CancellationError & scope token detects reset across loadChannelsBundle.
        let host = "scope-fence-\(UUID().uuidString.prefix(8).lowercased()).test"
        let (mutStarted, mutCont) = AsyncStream<Void>.makeStream()
        let releaseMut = DispatchSemaphore(value: 0)
        let (loadStarted, loadCont) = AsyncStream<Void>.makeStream()
        let releaseLoad = DispatchSemaphore(value: 0)
        MockURLProtocol.register(host: host) { req in
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/capabilities"): return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case ("GET", "/api/auth/userinfo"): return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"Admin","is_admin":true}"#.utf8))
            case ("PATCH", "/api/channels/ch_1"):
                mutCont.yield(()); mutCont.finish(); _ = releaseMut.wait(timeout: .now() + 2)
                return (makeHTTPResponse(url: req.url!, statusCode: 500), Data(#"{"error":"stale_server_err"}"#.utf8))
            case ("GET", "/api/channels"):
                loadCont.yield(()); loadCont.finish(); _ = releaseLoad.wait(timeout: .now() + 2)
                return (makeHTTPResponse(url: req.url!), Data("[]".utf8))
            case ("GET", "/api/channels/official"): return (makeHTTPResponse(url: req.url!), Data(#"{"channels":[]}"#.utf8))
            case ("GET", "/api/request-formats"): return (makeHTTPResponse(url: req.url!), Data(#"{"formats":[]}"#.utf8))
            case ("GET", "/api/routing-policy"): return (makeHTTPResponse(url: req.url!), Data(#"{"sticky_ttl_sec":300,"slow_ttft_sec":20,"slow_ttft_auto":false,"first_frame_timeout_sec":120}"#.utf8))
            default: return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { releaseMut.signal(); releaseLoad.signal(); MockURLProtocol.unregister(host: host) }

        let session = try await makeSession(host: host)
        let admin = SettingsAdminStore(session: session)
        let updateTask = Task { @MainActor in try await admin.updateChannel(id: "ch_1", UpdateChannelRequest(version: 1, name: "X")) }
        for await _ in mutStarted { break }
        admin.resetForScopeChange()
        releaseMut.signal()
        do { _ = try await updateTask.value; XCTFail("Expected CancellationError after scope change") } catch is CancellationError {}

        let scopeBeforeLoad = admin.captureScopeToken()
        let loadTask = Task { @MainActor in await admin.loadChannelsBundle() }
        for await _ in loadStarted { break }
        admin.resetForScopeChange(); releaseLoad.signal(); await loadTask.value
        XCTAssertFalse(admin.isCurrentScopeToken(scopeBeforeLoad))
    }

    @MainActor
    private func makeSession(host: String) async throws -> AppSessionStore {
        let defaults = UserDefaults(suiteName: "mochy.cea.\(UUID().uuidString)")!
        let session = AppSessionStore(credentialStore: InMemoryCredentialStore(), userDefaults: defaults, apiSession: APISession(urlSession: MockURLProtocol.makeSession()), storageKeyPrefix: "cea")
        try await session.signInWithToken(origin: URL(string: "https://\(host)")!, token: "tok_test")
        return session
    }
}
