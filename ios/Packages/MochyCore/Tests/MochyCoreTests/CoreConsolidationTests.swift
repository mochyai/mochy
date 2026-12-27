import Foundation
import Synchronization
import XCTest
@testable import MochyCore

final class CoreConsolidationTests: XCTestCase {
    // MARK: - FilePreviewStore Concurrent Cancel + EnsureLoaded Recovery

    @MainActor
    func testFilePreviewConcurrentEnsureLoadedRecoversWhenFirstTaskCancels() async throws {
        let host = "preview-race-\(UUID().uuidString.prefix(8).lowercased()).test"
        let cdnHost = "cdn-race-\(UUID().uuidString.prefix(8).lowercased()).test"
        let attemptCount = Mutex<Int>(0)
        let firstStarted = Mutex(GateState())
        let releaseFirst = DispatchSemaphore(value: 0)

        AsyncMockURLProtocol.register(host: host) { req in
            switch req.url?.path ?? "" {
            case "/api/capabilities":
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case "/api/auth/userinfo":
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"User","is_admin":false}"#.utf8))
            case "/api/cloud-space/files/cf-race/download-url":
                let json = #"{"url":"https://\#(cdnHost)/blob","expires_in":300,"mode":"direct","size":12,"content_type":"text/plain"}"#
                return (makeHTTPResponse(url: req.url!), Data(json.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        AsyncMockURLProtocol.register(host: cdnHost) { req in
            let attempt = attemptCount.withLock { count -> Int in
                count += 1
                return count
            }
            if attempt == 1 {
                Self.signalGate(firstStarted)
                _ = releaseFirst.wait(timeout: .now() + 2)
            }
            let headers = ["Content-Type": "text/plain", "Content-Range": "bytes 0-11/12"]
            return (makeHTTPResponse(url: req.url!, statusCode: 206, headers: headers), Data("hello reload".utf8))
        }
        defer {
            releaseFirst.signal()
            AsyncMockURLProtocol.unregister(host: host)
            AsyncMockURLProtocol.unregister(host: cdnHost)
        }

        let session = try await makeAsyncSession(host: host)
        let store = FilePreviewStore(session: session)
        let file = PreviewFile(
            source: .cloudSpace,
            id: "cf-race",
            name: "race.txt",
            path: "race.txt",
            size: 12,
            contentType: "text/plain",
            previewKind: .text,
            previewable: true
        )

        let firstTask = Task { @MainActor in
            await store.open(file)
        }
        await waitForGate(firstStarted)

        // Second caller calls ensureLoaded while firstTask is still in flight, then firstTask cancels.
        let secondTask = Task { @MainActor in
            await store.ensureLoaded(file)
        }
        await Task.yield()
        firstTask.cancel()
        releaseFirst.signal()

        await firstTask.value
        await secondTask.value

        XCTAssertEqual(store.text, "hello reload")
        XCTAssertEqual(store.loadedFileKey, FilePreviewStore.fileKey(for: file))
        XCTAssertFalse(store.isLoading)
        XCTAssertEqual(attemptCount.withLock { $0 }, 2)
    }

    @MainActor
    func testFilePreviewBackToBackOpenAndEnsureLoadedInSameTurnLoadsMarkdown() async throws {
        let host = "preview-same-turn-\(UUID().uuidString.prefix(8).lowercased()).test"
        let cdnHost = "cdn-same-turn-\(UUID().uuidString.prefix(8).lowercased()).test"
        let payload = "# Hello Markdown\nBody text.\n"

        AsyncMockURLProtocol.register(host: host) { req in
            switch req.url?.path ?? "" {
            case "/api/capabilities":
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case "/api/auth/userinfo":
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"User","is_admin":false}"#.utf8))
            case "/api/cloud-space/files/cf-md/download-url":
                let json = #"{"url":"https://\#(cdnHost)/md","expires_in":300,"mode":"direct","size":\#(payload.utf8.count),"content_type":"text/markdown"}"#
                return (makeHTTPResponse(url: req.url!), Data(json.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        AsyncMockURLProtocol.register(host: cdnHost) { req in
            let len = payload.utf8.count
            let headers = ["Content-Type": "text/markdown", "Content-Range": "bytes 0-\(len - 1)/\(len)"]
            return (makeHTTPResponse(url: req.url!, statusCode: 206, headers: headers), Data(payload.utf8))
        }
        defer {
            AsyncMockURLProtocol.unregister(host: host)
            AsyncMockURLProtocol.unregister(host: cdnHost)
        }

        let session = try await makeAsyncSession(host: host)
        let store = FilePreviewStore(session: session)
        let file = PreviewFile(
            source: .cloudSpace,
            id: "cf-md",
            name: "README.md",
            path: "README.md",
            size: Int64(payload.utf8.count),
            contentType: "text/markdown",
            previewKind: .markdown,
            previewable: true
        )

        // Back-to-back open + ensureLoaded scheduled in the same MainActor turn.
        let t1 = Task { @MainActor in await store.open(file) }
        let t2 = Task { @MainActor in await store.ensureLoaded(file) }
        await t1.value
        await t2.value
        XCTAssertEqual(store.text, payload)
        XCTAssertEqual(store.loadedFileKey, FilePreviewStore.fileKey(for: file))
        XCTAssertFalse(store.isLoading)
        XCTAssertNil(store.errorMessage)

        // Two back-to-back open calls in the same MainActor turn must not leave preview blank.
        store.close()
        let open1 = Task { @MainActor in await store.open(file) }
        let open2 = Task { @MainActor in await store.open(file) }
        await open1.value
        await open2.value
        XCTAssertEqual(store.text, payload)
        XCTAssertEqual(store.loadedFileKey, FilePreviewStore.fileKey(for: file))
        XCTAssertFalse(store.isLoading)
        XCTAssertNil(store.errorMessage)

        // Viewport continuity snapshots persist per file/tool-call and clear on close/scope reset.
        store.updateViewportSnapshot(for: file) {
            $0.markdownOffsetY = 312.5
            $0.lineAnchor = 24
        }
        XCTAssertEqual(store.viewportSnapshot(for: file).markdownOffsetY, 312.5)
        XCTAssertEqual(store.viewportSnapshot(for: file).lineAnchor, 24)
        store.setToolSourceViewport(ToolSourceViewportSnapshot(activeIndex: 1, legendOpen: true), for: "c1|c2")
        XCTAssertEqual(store.toolSourceViewport(for: "c1|c2"), ToolSourceViewportSnapshot(activeIndex: 1, legendOpen: true))
        store.close()
        XCTAssertEqual(store.viewportSnapshot(for: file), FilePreviewViewportSnapshot())
        store.resetForScopeChange()
        XCTAssertNil(store.toolSourceViewport(for: "c1|c2"))
    }

    @MainActor
    func testFilePreviewEnsureLoadedSuspendedWhileCloseRunsKeepsCurrentFileNil() async throws {
        let host = "preview-close-\(UUID().uuidString.prefix(8).lowercased()).test"
        let cdnHost = "cdn-close-\(UUID().uuidString.prefix(8).lowercased()).test"
        let fetchCount = Mutex<Int>(0)
        let firstStarted = Mutex(GateState())
        let releaseFirst = DispatchSemaphore(value: 0)

        AsyncMockURLProtocol.register(host: host) { req in
            switch req.url?.path ?? "" {
            case "/api/capabilities":
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case "/api/auth/userinfo":
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"User","is_admin":false}"#.utf8))
            case "/api/cloud-space/files/cf-close/download-url":
                let json = #"{"url":"https://\#(cdnHost)/blob","expires_in":300,"mode":"direct","size":5,"content_type":"text/plain"}"#
                return (makeHTTPResponse(url: req.url!), Data(json.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        AsyncMockURLProtocol.register(host: cdnHost) { req in
            fetchCount.withLock { $0 += 1 }
            Self.signalGate(firstStarted)
            _ = releaseFirst.wait(timeout: .now() + 2)
            let headers = ["Content-Type": "text/plain", "Content-Range": "bytes 0-4/5"]
            return (makeHTTPResponse(url: req.url!, statusCode: 206, headers: headers), Data("hello".utf8))
        }
        defer {
            releaseFirst.signal()
            AsyncMockURLProtocol.unregister(host: host)
            AsyncMockURLProtocol.unregister(host: cdnHost)
        }

        let session = try await makeAsyncSession(host: host)
        let store = FilePreviewStore(session: session)
        let fileA = PreviewFile(
            source: .cloudSpace,
            id: "cf-close",
            name: "a.txt",
            path: "a.txt",
            size: 5,
            contentType: "text/plain",
            previewKind: .text,
            previewable: true
        )

        let openTask = Task { @MainActor in await store.open(fileA) }
        await waitForGate(firstStarted)

        let ensureTask = Task { @MainActor in await store.ensureLoaded(fileA) }
        await Task.yield()

        store.close()
        releaseFirst.signal()

        await openTask.value
        await ensureTask.value

        XCTAssertNil(store.currentFile)
        XCTAssertNil(store.loadedFileKey)
        XCTAssertEqual(store.text, "")
        XCTAssertFalse(store.isLoading)
        XCTAssertEqual(fetchCount.withLock { $0 }, 1)
    }

    @MainActor
    func testFilePreviewCloseCancelsInFlightLoadMore() async throws {
        let host = "preview-more-\(UUID().uuidString.prefix(8).lowercased()).test"
        let cdnHost = "cdn-more-\(UUID().uuidString.prefix(8).lowercased()).test"
        let chunkAttempt = Mutex<Int>(0)
        let moreStarted = Mutex(GateState())
        let releaseMore = DispatchSemaphore(value: 0)

        AsyncMockURLProtocol.register(host: host) { req in
            switch req.url?.path ?? "" {
            case "/api/capabilities":
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case "/api/auth/userinfo":
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"User","is_admin":false}"#.utf8))
            case "/api/cloud-space/files/cf-more/download-url":
                let json = #"{"url":"https://\#(cdnHost)/big","expires_in":300,"mode":"direct","size":400000,"content_type":"text/plain"}"#
                return (makeHTTPResponse(url: req.url!), Data(json.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        AsyncMockURLProtocol.register(host: cdnHost) { req in
            let attempt = chunkAttempt.withLock { count -> Int in
                count += 1
                return count
            }
            if attempt == 1 {
                let headers = ["Content-Type": "text/plain", "Content-Range": "bytes 0-9/400000"]
                return (makeHTTPResponse(url: req.url!, statusCode: 206, headers: headers), Data("0123456789".utf8))
            }
            Self.signalGate(moreStarted)
            _ = releaseMore.wait(timeout: .now() + 2)
            let headers = ["Content-Type": "text/plain", "Content-Range": "bytes 10-19/400000"]
            return (makeHTTPResponse(url: req.url!, statusCode: 206, headers: headers), Data("abcdefghij".utf8))
        }
        defer {
            releaseMore.signal()
            AsyncMockURLProtocol.unregister(host: host)
            AsyncMockURLProtocol.unregister(host: cdnHost)
        }

        let session = try await makeAsyncSession(host: host)
        let store = FilePreviewStore(session: session)
        let file = PreviewFile(
            source: .cloudSpace,
            id: "cf-more",
            name: "big.log",
            path: "big.log",
            size: 400_000,
            contentType: "text/plain",
            previewKind: .text,
            previewable: true
        )

        await store.open(file)
        XCTAssertEqual(store.text, "0123456789")
        XCTAssertTrue(store.hasMore)

        let moreTask = Task { @MainActor in await store.loadMore() }
        await waitForGate(moreStarted)

        store.close()
        releaseMore.signal()
        await moreTask.value

        XCTAssertNil(store.currentFile)
        XCTAssertEqual(store.text, "")
        XCTAssertEqual(store.loadedBytes, 0)
        XCTAssertFalse(store.isLoading)
    }

    // MARK: - Unified SettingsDraftSlot, Version Advancement & WebSearch Keys

    @MainActor
    func testSettingsDraftStoreUnifiedSlotsAdvanceVersionsRecordCreatedChannelAndWebSearchKeys() {
        let store = SettingsEditorDraftStore()
        let chRoute = SettingsRoute.channelDetail(channelId: "ch1")
        let modelRoute = SettingsRoute.modelDetail(modelId: "m1")
        let agentRoute = SettingsRoute.agentDetail(agentId: "a1")
        let newRoute = SettingsRoute.channelNew(presetId: "openai")
        let bindingKey = SettingsChannelBindingKey(channelId: "ch1", modelId: "m1", upstreamId: "gpt-5")

        let chRev = store.setDraft(
            .channelDetail(SettingsChannelEditDraft(name: "Edited", didHydrate: true, baseVersion: 2)),
            for: chRoute,
            isDirty: true
        )
        _ = store.setDraft(
            .model(SettingsModelEditDraft(nameInput: "Model", didHydrate: true, baseVersion: 3)),
            for: modelRoute,
            isDirty: true
        )
        _ = store.setDraft(
            .agent(SettingsAgentEditDraft(name: "Agent", didHydrate: true, baseVersion: 4)),
            for: agentRoute,
            isDirty: true
        )
        _ = store.setChannelBindingDraft(
            SettingsChannelBindingDraft(
                upstreamID: "gpt-5",
                targetModelID: "m1",
                baseChannelVersion: 2,
                baseModelVersion: 3,
                didHydrate: true
            ),
            for: bindingKey,
            isDirty: true
        )

        // In-place version advancement updates base versions without clearing edits or bumping discard revision.
        store.advanceChannelVersion(channelId: "ch1", to: 5)
        store.advanceModelVersion(modelId: "m1", to: 7)
        store.advanceAgentVersion(agentId: "a1", to: 9)

        XCTAssertEqual(store.channelEditDraft(for: chRoute)?.baseVersion, 5)
        XCTAssertEqual(store.channelEditDraft(for: chRoute)?.name, "Edited")
        XCTAssertEqual(store.revision(for: chRoute), chRev)
        XCTAssertEqual(store.discardRevision(for: chRoute), 0)
        XCTAssertEqual(store.modelEditDraft(for: modelRoute)?.baseVersion, 7)
        XCTAssertEqual(store.agentEditDraft(for: agentRoute)?.baseVersion, 9)
        XCTAssertEqual(store.channelBindingDraft(for: bindingKey)?.baseChannelVersion, 5)
        XCTAssertEqual(store.channelBindingDraft(for: bindingKey)?.baseModelVersion, 7)

        // Older versions never regress baseVersion.
        store.advanceChannelVersion(channelId: "ch1", to: 3)
        XCTAssertEqual(store.channelEditDraft(for: chRoute)?.baseVersion, 5)

        // recordCreatedChannel updates unchanged draft and advances expectedRevision.
        let created = AdminChannel(id: "ch_new", channelId: "ch_new", version: 1, name: "New", baseUrl: "https://a.test")
        let rev1 = store.setDraft(.channelNew(SettingsChannelNewDraft(name: "New", apiKeyRevision: 1)), for: newRoute, isDirty: true)
        let revAfterCreate = store.recordCreatedChannel(created, for: newRoute, expectedRevision: rev1)
        XCTAssertEqual(revAfterCreate, rev1 + 1)
        XCTAssertEqual(store.channelNewDraft(for: newRoute)?.createdChannel?.channelId, "ch_new")

        // When user edits concurrently, recordCreatedChannel still records createdChannel without losing newer edits.
        var newer = store.channelNewDraft(for: newRoute)!
        newer.name = "Newer Edit"
        newer.createdChannel = nil
        let revNewer = store.setDraft(.channelNew(newer), for: newRoute, isDirty: true)
        let returnedRev = store.recordCreatedChannel(created, for: newRoute, expectedRevision: revAfterCreate)
        XCTAssertEqual(returnedRev, revAfterCreate)
        XCTAssertEqual(store.channelNewDraft(for: newRoute)?.createdChannel?.channelId, "ch_new")
        XCTAssertEqual(store.channelNewDraft(for: newRoute)?.name, "Newer Edit")
        XCTAssertFalse(store.clearDraftIfUnchanged(for: newRoute, expectedRevision: returnedRev))
        XCTAssertEqual(store.revision(for: newRoute), revNewer)

        // Discarded new-channel draft is never resurrected by recordCreatedChannel.
        store.clearDraft(for: newRoute)
        _ = store.recordCreatedChannel(created, for: newRoute, expectedRevision: revNewer)
        XCTAssertNil(store.channelNewDraft(for: newRoute))

        // Per-provider webSearch key drafts live in the unified slot map.
        store.clearAll()
        XCTAssertFalse(store.hasAnyDirtyDraft)
        _ = store.setWebSearchKey("tvly-secret", for: "tavily")
        _ = store.setWebSearchKey("brv-secret", for: "brave")
        XCTAssertTrue(store.hasAnyDirtyDraft)
        XCTAssertTrue(store.isDirty(for: .webSearch))
        XCTAssertEqual(store.webSearchKey(for: "tavily"), "tvly-secret")
        XCTAssertEqual(store.webSearchKey(for: "brave"), "brv-secret")
        store.clearWebSearchKeyIfUnchanged(for: "tavily", expectedValue: "other")
        XCTAssertEqual(store.webSearchKey(for: "tavily"), "tvly-secret")
        store.clearWebSearchKeyIfUnchanged(for: "tavily", expectedValue: "tvly-secret")
        XCTAssertEqual(store.webSearchKey(for: "tavily"), "")
        XCTAssertTrue(store.hasAnyDirtyDraft)
        store.clearWebSearchKey(for: "brave")
        XCTAssertFalse(store.hasAnyDirtyDraft)
    }

    // MARK: - CloudSpaceStore Rename Request Invalidation & Modal Draft Ownership

    @MainActor
    func testCloudSpaceRenameInvalidatesLateDescendantPaginationAndOwnsModalDraft() async throws {
        let host = "cs-rename-inv-\(UUID().uuidString.prefix(8).lowercased()).test"
        let subStarted = Mutex(GateState())
        let releaseSub = DispatchSemaphore(value: 0)

        AsyncMockURLProtocol.register(host: host) { req in
            let method = req.httpMethod ?? "GET"
            let path = req.url?.path ?? ""
            let query = req.url?.query ?? ""
            switch (method, path) {
            case ("GET", "/api/capabilities"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin","cloud_space":true}"#.utf8))
            case ("GET", "/api/auth/userinfo"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"Admin","is_admin":true}"#.utf8))
            case ("GET", "/api/cloud-space/files"):
                if query.contains("path=Docs%2FSub") || query.contains("path=Docs/Sub") {
                    Self.signalGate(subStarted)
                    _ = releaseSub.wait(timeout: .now() + 2)
                    let stale = #"{"files":[{"id":"stale-1","name":"ghost.txt","path":"Docs/Sub/ghost.txt","is_dir":false,"size":5,"content_type":"text/plain","created_at":"2026-11-01T00:00:00Z"}],"total":1,"limit":100,"offset":0,"current_path":"Docs/Sub"}"#
                    return (makeHTTPResponse(url: req.url!), Data(stale.utf8))
                }
                let rootBody = #"{"files":[{"id":"d-archive","name":"Archive","path":"Archive","is_dir":true,"size":0,"content_type":"","created_at":"2026-11-01T00:00:00Z"}],"total":1,"limit":100,"offset":0,"current_path":""}"#
                return (makeHTTPResponse(url: req.url!), Data(rootBody.utf8))
            case ("POST", "/api/cloud-space/folders/d-docs/move"):
                let moved = #"{"path":"Archive","moved_count":1,"folder":{"id":"d-docs","name":"Archive","path":"Archive","is_dir":true,"size":0,"content_type":"","created_at":"2026-11-01T00:00:00Z"}}"#
                return (makeHTTPResponse(url: req.url!), Data(moved.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer {
            releaseSub.signal()
            AsyncMockURLProtocol.unregister(host: host)
        }

        let session = try await makeAsyncSession(host: host)
        let store = CloudSpaceStore(session: session)

        // Start a descendant pagination fetch on Docs/Sub that stalls in flight.
        let lateSubLoad = Task { @MainActor in
            await store.loadDirectory(path: "Docs/Sub")
        }
        await waitForGate(subStarted)

        // Rename parent folder Docs -> Archive while Docs/Sub request is in flight.
        let docsFolder = CloudFile(id: "d-docs", name: "Docs", path: "Docs", isDir: true)
        try await store.move(docsFolder, to: "Archive", path: "")

        // Release late Docs/Sub response and verify it does NOT repopulate invalidated snapshot.
        releaseSub.signal()
        await lateSubLoad.value
        XCTAssertTrue(store.snapshot(for: "Docs/Sub").files.isEmpty)

        // Modal draft ownership, submit lock, optimistic revision check, and scope reset.
        let draft = FileSpacePendingModalDraft(kind: .newFolder(parentPath: "Archive", name: "Notes"))
        let rev1 = store.setPendingModalDraft(draft)
        XCTAssertEqual(rev1, 1)
        store.setModalSubmitting(true, for: draft.sessionId)
        XCTAssertEqual(store.pendingModalDraft?.isSubmitting, true)
        XCTAssertFalse(store.clearPendingModalDraft(ifMatching: draft.sessionId, expectedRevision: rev1 + 1))
        XCTAssertTrue(store.clearPendingModalDraft(ifMatching: draft.sessionId, expectedRevision: rev1))
        XCTAssertNil(store.pendingModalDraft)

        _ = store.setPendingModalDraft(draft)
        store.resetForScopeChange()
        XCTAssertNil(store.pendingModalDraft)
    }

    @MainActor
    func testCloudSpaceMoveAndDeleteReturnFalseWhenScopeChangesMidFlight() async throws {
        let host = "cs-scope-mut-\(UUID().uuidString.prefix(8).lowercased()).test"
        let moveStarted = Mutex(GateState())
        let releaseMove = DispatchSemaphore(value: 0)
        let deleteStarted = Mutex(GateState())
        let releaseDelete = DispatchSemaphore(value: 0)

        AsyncMockURLProtocol.register(host: host) { req in
            let method = req.httpMethod ?? "GET"
            let path = req.url?.path ?? ""
            switch (method, path) {
            case ("GET", "/api/capabilities"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin","cloud_space":true}"#.utf8))
            case ("GET", "/api/auth/userinfo"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"Admin","is_admin":true}"#.utf8))
            case ("POST", "/api/cloud-space/entries/f-1/move"):
                Self.signalGate(moveStarted)
                _ = releaseMove.wait(timeout: .now() + 2)
                return (makeHTTPResponse(url: req.url!), Data(#"{"id":"f-1","name":"b.txt","path":"b.txt","is_dir":false,"size":4,"content_type":"text/plain","created_at":"2026-11-01T00:00:00Z"}"#.utf8))
            case ("DELETE", "/api/cloud-space/entries/f-2"):
                Self.signalGate(deleteStarted)
                _ = releaseDelete.wait(timeout: .now() + 2)
                return (makeHTTPResponse(url: req.url!), Data(#"{"deleted":true}"#.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer {
            releaseMove.signal()
            releaseDelete.signal()
            AsyncMockURLProtocol.unregister(host: host)
        }

        let session = try await makeAsyncSession(host: host)
        let store = CloudSpaceStore(session: session)
        let file1 = CloudFile(id: "f-1", name: "a.txt", path: "a.txt", isDir: false)
        let file2 = CloudFile(id: "f-2", name: "c.txt", path: "c.txt", isDir: false)

        let moveTask = Task { @MainActor in try await store.move(file1, to: "b.txt", path: "") }
        await waitForGate(moveStarted)
        store.resetForScopeChange()
        releaseMove.signal()
        let moveApplied = try await moveTask.value
        XCTAssertFalse(moveApplied)

        let deleteTask = Task { @MainActor in try await store.delete(file2, path: "") }
        await waitForGate(deleteStarted)
        store.resetForScopeChange()
        releaseDelete.signal()
        let deleteApplied = try await deleteTask.value
        XCTAssertFalse(deleteApplied)
    }

    // MARK: - Scoped Inbound Claim, Idempotent AdmitKey & Sibling Branch Retry

    @MainActor
    func testScopedInboundClaimAndIdempotentSendMessageAndSiblingRegenerate() async throws {
        let tempDir = FileManager.default.temporaryDirectory
            .appendingPathComponent("mochy-claim-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: tempDir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: tempDir) }

        let inbound = InboundShareStore(baseDirectoryURL: tempDir)
        let unscoped = SharedInboundItem(id: "item-1", source: .shareExtension, text: "Hello", autoSend: true)
        let boundToA = SharedInboundItem(
            id: "item-a",
            source: .appIntent,
            text: "Account A private",
            autoSend: true,
            boundAccountKey: "srv:accountA",
            admitKey: "admit-fixed-a"
        )
        try inbound.enqueue(unscoped)
        try inbound.enqueue(boundToA)

        // Unscoped item requires explicit confirmation and is never silently claimed by Account B.
        XCTAssertNil(inbound.prepareNextPendingItem(forAccountKey: "srv:accountB").item)
        XCTAssertEqual(inbound.nextUnscopedConfirmationItem()?.id, "item-1")
        _ = try inbound.confirmUnscopedItem(id: "item-1", forAccountKey: "srv:accountB")
        let claimedByB = try XCTUnwrap(inbound.prepareNextPendingItem(forAccountKey: "srv:accountB").item)
        XCTAssertEqual(claimedByB.id, "item-1")
        XCTAssertEqual(claimedByB.boundAccountKey, "srv:accountB")
        XCTAssertFalse(claimedByB.autoSend)
        inbound.completeItem(claimedByB)
        XCTAssertEqual(inbound.pendingItems().map(\.id), ["item-a"])

        // Account A prepares its bound item with original admitKey preserved.
        let claimedByA = try XCTUnwrap(inbound.prepareNextPendingItem(forAccountKey: "srv:accountA").item)
        XCTAssertEqual(claimedByA.id, "item-a")
        XCTAssertEqual(claimedByA.admitKey, "admit-fixed-a")
        inbound.completeItem(claimedByA)

        // Verify sendMessageDetailed sends explicit admitKey and separates admission from view generation.
        let host = "send-admit-\(UUID().uuidString.prefix(8).lowercased()).test"
        let sendStarted = Mutex(GateState())
        let releaseSend = DispatchSemaphore(value: 0)
        let capturedKey = Mutex<String?>(nil)

        AsyncMockURLProtocol.register(host: host) { req in
            let path = req.url?.path ?? ""
            switch (req.httpMethod ?? "GET", path) {
            case ("GET", "/api/capabilities"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case ("GET", "/api/auth/userinfo"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"User","is_admin":false}"#.utf8))
            case ("POST", "/api/trees"):
                if let body = req.httpBody ?? Self.readBodyStream(req.httpBodyStream),
                   let obj = try? JSONSerialization.jsonObject(with: body) as? [String: Any],
                   let key = obj["key"] as? String {
                    capturedKey.withLock { $0 = key }
                }
                Self.signalGate(sendStarted)
                _ = releaseSend.wait(timeout: .now() + 2)
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"b1","run":"r1","queued":true,"item":"i1","seq":1,"deliver":"next_call","status":"queued"}"#.utf8))
            case ("GET", "/api/branches/b_a/messages"):
                let body = #"{"branch_id":"b_a","tree_id":"t1","messages":[{"no":1,"parent_no":0,"branch_id":"b_a","node":{"id":"n1","role":"user","parts":[{"t":"text","text":"A question"}]}},{"no":2,"parent_no":1,"branch_id":"b_a","node":{"id":"n2","role":"assistant","parts":[{"t":"text","text":"A answer"}]}}]}"#
                return (makeHTTPResponse(url: req.url!), Data(body.utf8))
            case ("GET", "/api/branches/b_b/messages"):
                let body = #"{"branch_id":"b_b","tree_id":"t1","messages":[{"no":1,"parent_no":0,"branch_id":"b_b","node":{"id":"n10","role":"user","parts":[{"t":"text","text":"B question"}]}}]}"#
                return (makeHTTPResponse(url: req.url!), Data(body.utf8))
            case ("GET", "/api/branches/b_a/questions"), ("GET", "/api/branches/b_b/questions"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"questions":[]}"#.utf8))
            case ("GET", "/api/branches/b_a/inbox"), ("GET", "/api/branches/b_b/inbox"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"items":[]}"#.utf8))
            case ("POST", "/api/branches/b_a/regenerate"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"b_b","run":"r2","queued":false}"#.utf8))
            case ("GET", "/api/branches/b_b/events"):
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer {
            releaseSend.signal()
            AsyncMockURLProtocol.unregister(host: host)
        }

        let session = try await makeAsyncSession(host: host)
        let suite = "mochy.consolidation.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }
        let chat = ChatSessionStore(session: session, userDefaults: defaults)

        let sendTask = Task { @MainActor in
            await chat.sendMessageDetailed(
                text: "Auto sent",
                clearComposerDraft: false,
                admitKey: "admit-fixed-a"
            )
        }
        await waitForGate(sendStarted)
        // Bump openGeneration mid-flight before server replies.
        chat.openNewDraft()
        releaseSend.signal()
        let result = await sendTask.value

        XCTAssertEqual(capturedKey.withLock { $0 }, "admit-fixed-a")
        XCTAssertTrue(result.admitted)
        XCTAssertFalse(result.appliedToCurrentView)
        XCTAssertEqual(result.branchId, "b1")

        // Sibling-branch regenerate replaces branch A messages with branch B's prefix before streaming.
        await chat.openBranch("b_a")
        XCTAssertEqual(chat.messages.map(\.content), ["A question", "A answer"])
        await chat.regenerate(atNo: 1)
        XCTAssertEqual(chat.activeBranchId, "b_b")
        XCTAssertEqual(chat.messages.map(\.content), ["B question"])
    }

    // MARK: - Single-Flight Account-Isolated Recall & Same-Session File Cache

    @MainActor
    func testWithdrawQueuedSingleFlightAccountIsolationAndSameSessionFileCache() async throws {
        let hostA = "recall-iso-a-\(UUID().uuidString.prefix(8).lowercased()).test"
        let hostB = "recall-iso-b-\(UUID().uuidString.prefix(8).lowercased()).test"
        let deleteStarted = Mutex(GateState())
        let releaseDelete = DispatchSemaphore(value: 0)
        let deleteCount = Mutex<Int>(0)

        AsyncMockURLProtocol.register(host: hostA) { req in
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/capabilities"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case ("GET", "/api/auth/userinfo"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"uA","name":"A","is_admin":false}"#.utf8))
            case ("GET", "/api/branches/b1/messages"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree_id":"t1","branch_id":"b1","messages":[]}"#.utf8))
            case ("GET", "/api/branches/b1/questions"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"questions":[]}"#.utf8))
            case ("GET", "/api/branches/b1/inbox"):
                let body = #"{"items":[{"item":"inb_file","branch":"b1","seq":1,"deliver":"next_call","status":"queued","key":"admit-file-1","message":{"text":"with file"}}]}"#
                return (makeHTTPResponse(url: req.url!), Data(body.utf8))
            case ("POST", "/api/branches/b1/messages"):
                let body = #"{"tree":"t1","branch":"b1","run":"r1","queued":true,"item":"inb_file","seq":1,"deliver":"next_call","status":"queued","key":"admit-file-1","message":{"text":"with file"}}"#
                return (makeHTTPResponse(url: req.url!), Data(body.utf8))
            case ("DELETE", "/api/inbox/inb_file"):
                let count = deleteCount.withLock { c -> Int in c += 1; return c }
                if count == 2 {
                    Self.signalGate(deleteStarted)
                    _ = releaseDelete.wait(timeout: .now() + 2)
                }
                return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        AsyncMockURLProtocol.register(host: hostB) { req in
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/capabilities"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case ("GET", "/api/auth/userinfo"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"uB","name":"B","is_admin":false}"#.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer {
            releaseDelete.signal()
            AsyncMockURLProtocol.unregister(host: hostA)
            AsyncMockURLProtocol.unregister(host: hostB)
        }

        let session = try await makeAsyncSession(host: hostA)
        let suite = "mochy.recall.iso.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }

        let chat = ChatSessionStore(session: session, userDefaults: defaults)
        await chat.openBranch("b1")
        chat.isStreaming = true
        let fileAtt = MessageAttachment(id: "f1", kind: "file", key: "s3/spec.pdf", mimeType: "application/pdf", filename: "spec.pdf", size: 42)
        let sent = await chat.sendMessageDetailed(text: "with file", attachments: [fileAtt], admitKey: "admit-file-1")
        XCTAssertTrue(sent.admitted && sent.queued)

        // Even after reconcileBranch reloads inbox without server file parts, same-session cache restores the file.
        await chat.openBranch("b1")
        let recalledRaw = await chat.withdrawQueued(itemId: "inb_file")
        let recalled = try XCTUnwrap(recalledRaw)
        XCTAssertEqual(recalled.images.first?.kind, "file")
        XCTAssertEqual(recalled.images.first?.key, "s3/spec.pdf")
        XCTAssertFalse(chat.recallingItemIds.contains("inb_file"))
        // Tombstone filters stale GET so reopening b1 cannot resurrect already-recalled inb_file.
        await chat.openBranch("b1")
        XCTAssertTrue(chat.inboxItems.isEmpty)

        // Fresh scope clears tombstones; verify single-flight + cross-account guard.
        chat.activateAccountScope(try XCTUnwrap(chat.currentAccountKey))
        await chat.openBranch("b1")
        let firstRecall = Task { @MainActor in await chat.withdrawQueued(itemId: "inb_file") }
        await waitForGate(deleteStarted)
        XCTAssertTrue(chat.recallingItemIds.contains("inb_file"))
        let duplicateRecall = await chat.withdrawQueued(itemId: "inb_file")
        XCTAssertNil(duplicateRecall)

        try await session.signInWithToken(origin: URL(string: "https://\(hostB)")!, token: "tok_b")
        chat.resetForScopeChange()
        releaseDelete.signal()
        let lateRecalled = await firstRecall.value
        XCTAssertNil(lateRecalled)
        XCTAssertEqual(chat.draftText, "")
        XCTAssertEqual(deleteCount.withLock { $0 }, 2)
    }

    // MARK: - Helpers

    private struct GateState: Sendable {
        var didStart = false
        var continuation: CheckedContinuation<Void, Never>?
    }

    private static func signalGate(_ state: borrowing Mutex<GateState>) {
        let cont = state.withLock { current -> CheckedContinuation<Void, Never>? in
            current.didStart = true
            let pending = current.continuation
            current.continuation = nil
            return pending
        }
        cont?.resume()
    }

    @MainActor
    private func waitForGate(_ state: borrowing Mutex<GateState>) async {
        await withCheckedContinuation { (cont: CheckedContinuation<Void, Never>) in
            let alreadyStarted = state.withLock { current -> Bool in
                if current.didStart { return true }
                current.continuation = cont
                return false
            }
            if alreadyStarted { cont.resume() }
        }
    }

    private static func readBodyStream(_ stream: InputStream?) -> Data? {
        guard let stream else { return nil }
        stream.open()
        defer { stream.close() }
        var data = Data()
        var buffer = [UInt8](repeating: 0, count: 4096)
        while stream.hasBytesAvailable {
            let read = stream.read(&buffer, maxLength: buffer.count)
            if read <= 0 { break }
            data.append(buffer, count: read)
        }
        return data
    }

    @MainActor
    private func makeAsyncSession(host: String) async throws -> AppSessionStore {
        let suite = "mochy.consolidation.sess.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        let session = AppSessionStore(
            credentialStore: InMemoryCredentialStore(),
            userDefaults: defaults,
            apiSession: APISession(urlSession: AsyncMockURLProtocol.makeSession()),
            storageKeyPrefix: "consolidation"
        )
        try await session.signInWithToken(origin: URL(string: "https://\(host)")!, token: "tok_test")
        return session
    }
}
