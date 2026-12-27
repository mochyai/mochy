import Foundation
import Synchronization
import XCTest
@testable import MochyCore

final class HardeningTests: XCTestCase {
    // MARK: - Duplicate Probed Models Deduplication

    @MainActor
    func testProbeChannelDeduplicatesUpstreamModelsPreservingFirstOccurrence() async throws {
        let host = "probe-dedupe-\(UUID().uuidString.prefix(8).lowercased()).test"
        MockURLProtocol.register(host: host) { req in
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/capabilities"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case ("GET", "/api/auth/userinfo"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"Admin","is_admin":true}"#.utf8))
            case ("POST", "/api/channels/probe"):
                let body = """
                {
                  "auth": "ok",
                  "models": [
                    {"id": "gpt-5", "name": "First GPT-5", "context_window": 200000},
                    {"id": "claude-sonnet", "name": "Claude", "context_window": 200000},
                    {"id": "gpt-5", "name": "Duplicate GPT-5", "context_window": 128000}
                  ]
                }
                """
                return (makeHTTPResponse(url: req.url!), Data(body.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeSession(host: host)
        let store = SettingsAdminStore(session: session)
        let probe = try await store.probeChannel(.saved(providerId: "openai", channelId: "ch_1"))

        XCTAssertEqual(probe.models.map(\.id), ["gpt-5", "claude-sonnet"])
        XCTAssertEqual(probe.models.first?.name, "First GPT-5")
        XCTAssertEqual(probe.models.first?.contextWindow, 200_000)

        let keyed = Dictionary(uniqueKeysWithValues: probe.models.map { ($0.id, $0) })
        XCTAssertEqual(keyed.count, 2)
    }

    // MARK: - ClearComposerDraft: false Upload Isolation & Fork Lock

    @MainActor
    func testSendMessageWithClearComposerDraftFalseDoesNotMigrateNewDraftUploads() async throws {
        let host = "draft-iso-\(UUID().uuidString.prefix(8).lowercased()).test"
        MockURLProtocol.register(host: host) { req in
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/capabilities"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case ("GET", "/api/auth/userinfo"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"User","is_admin":false}"#.utf8))
            case ("POST", "/api/files/presign-upload"):
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            case ("POST", "/api/files/upload"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"s3_key":"s3/draft-file","name":"draft.txt","mime":"text/plain","size":5}"#.utf8))
            case ("POST", "/api/trees"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t_new","branch":"b_new","run":"r1","queued":true,"item":"inb1","seq":1,"deliver":"next_call","status":"queued"}"#.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeSession(host: host)
        let suite = "mochy.hardening.iso.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }

        let chat = ChatSessionStore(session: session, userDefaults: defaults)
        var adoptedBranches: [String] = []
        chat.onDraftAdopted = { adoptedBranches.append($0) }

        chat.draftText = "unsent draft text"
        let uploaded = await chat.uploadFileAttachment(
            data: Data("hello".utf8),
            filename: "draft.txt",
            mimeType: "text/plain",
            ownerKey: ChatSessionStore.draftKeyNew
        )
        XCTAssertNotNil(uploaded)

        let sent = await chat.sendMessage(text: "auto-sent inbound share", clearComposerDraft: false)
        XCTAssertTrue(sent)
        XCTAssertEqual(chat.activeBranchId, "b_new")
        XCTAssertTrue(adoptedBranches.isEmpty)
        XCTAssertEqual(chat.pendingFileUploads(forBranchId: nil).count, 1)
        XCTAssertEqual(chat.pendingFileUploads(forBranchId: "b_new").count, 0)

        // Fork submission lock and branch state cleanup.
        XCTAssertFalse(chat.isSubmittingFork(forBranchId: "b_new"))
        XCTAssertTrue(chat.beginForkSubmission(forBranchId: "b_new"))
        XCTAssertTrue(chat.isSubmittingFork(forBranchId: "b_new"))
        XCTAssertFalse(chat.beginForkSubmission(forBranchId: "b_new"))
        chat.endForkSubmission(forBranchId: "b_new")
        XCTAssertFalse(chat.isSubmittingFork(forBranchId: "b_new"))

        let branchUpload = await chat.uploadFileAttachment(
            data: Data("branch-only".utf8),
            filename: "b.txt",
            mimeType: "text/plain",
            ownerKey: "b_new"
        )
        XCTAssertNotNil(branchUpload)
        XCTAssertEqual(chat.pendingFileUploads(forBranchId: "b_new").count, 1)
        chat.clearBranchState(forBranchId: "b_new")
        XCTAssertEqual(chat.pendingFileUploads(forBranchId: "b_new").count, 0)
    }

    // MARK: - FilePreviewStore Cancelled-Load Recovery & Scope Export Guard

    @MainActor
    func testFilePreviewEnsureLoadedRecoversFromCancelledLoadAndGuardsExportScope() async throws {
        let host = "preview-cancel-\(UUID().uuidString.prefix(8).lowercased()).test"
        let cdnHost = "cdn-cancel-\(UUID().uuidString.prefix(8).lowercased()).test"
        let rangeRequests = Mutex<Int>(0)
        let (startedStream, startedCont) = AsyncStream<Void>.makeStream()
        let releaseFirst = DispatchSemaphore(value: 0)
        let (exportStartedStream, exportStartedCont) = AsyncStream<Void>.makeStream()
        let releaseExport = DispatchSemaphore(value: 0)

        MockURLProtocol.register(host: host) { req in
            switch req.url?.path ?? "" {
            case "/api/capabilities":
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case "/api/auth/userinfo":
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"User","is_admin":false}"#.utf8))
            case "/api/cloud-space/files/cf1/download-url":
                let json = #"{"url":"https://\#(cdnHost)/blob","expires_in":300,"mode":"direct","size":11,"content_type":"text/plain"}"#
                return (makeHTTPResponse(url: req.url!), Data(json.utf8))
            case "/api/branches/b1/attachments/content":
                exportStartedCont.yield(())
                exportStartedCont.finish()
                _ = releaseExport.wait(timeout: .now() + 2)
                return (makeHTTPResponse(url: req.url!, headers: ["Content-Type": "text/plain"]), Data("export-body".utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        MockURLProtocol.register(host: cdnHost) { req in
            let attempt = rangeRequests.withLock { count -> Int in
                count += 1
                return count
            }
            if attempt == 1 {
                startedCont.yield(())
                startedCont.finish()
                _ = releaseFirst.wait(timeout: .now() + 2)
            }
            let headers = ["Content-Type": "text/plain", "Content-Range": "bytes 0-10/11"]
            return (makeHTTPResponse(url: req.url!, statusCode: 206, headers: headers), Data("hello world".utf8))
        }
        defer {
            MockURLProtocol.unregister(host: host)
            MockURLProtocol.unregister(host: cdnHost)
        }

        let session = try await makeSession(host: host)
        let store = FilePreviewStore(session: session)
        let file = PreviewFile(
            source: .cloudSpace,
            id: "cf1",
            name: "a.txt",
            path: "a.txt",
            size: 11,
            contentType: "text/plain",
            previewKind: .text,
            previewable: true
        )

        let cancelledTask = Task { @MainActor in
            await store.open(file)
        }
        for await _ in startedStream { break }
        cancelledTask.cancel()
        releaseFirst.signal()
        await cancelledTask.value

        XCTAssertEqual(store.currentFile, file)
        XCTAssertNil(store.loadedFileKey)

        // ensureLoaded detects loadedFileKey == nil and recovers cleanly.
        await store.ensureLoaded(file)
        XCTAssertEqual(store.text, "hello world")
        XCTAssertEqual(store.loadedFileKey, FilePreviewStore.fileKey(for: file))
        XCTAssertEqual(rangeRequests.withLock { $0 }, 2)

        // Second ensureLoaded is a no-op once loadedFileKey matches.
        await store.ensureLoaded(file)
        XCTAssertEqual(rangeRequests.withLock { $0 }, 2)

        // Export aborted across scope change cleans up stale temp file and throws CancellationError.
        let exportFile = PreviewFile(
            source: .attachment,
            id: "att1",
            branchId: "b1",
            ref: "ref1",
            name: "doc.txt",
            path: "doc.txt",
            size: 11,
            contentType: "text/plain",
            previewKind: .text,
            previewable: true
        )
        let exportTask = Task { @MainActor in
            try await store.exportTemporaryFile(for: exportFile)
        }
        for await _ in exportStartedStream { break }
        store.resetForScopeChange()
        releaseExport.signal()
        do {
            _ = try await exportTask.value
            XCTFail("Expected export to cancel after scope change")
        } catch is CancellationError {
            XCTAssertNil(store.exportedTempURL)
        }
    }

    // MARK: - SettingsEditorDraftStore Versioning, Scoped Clear & Binding Drafts

    @MainActor
    func testSettingsEditorDraftStoreBaseVersionRevisionsAndScopedDiscard() {
        let store = SettingsEditorDraftStore()
        let channelRoute = SettingsRoute.channelDetail(channelId: "ch1")
        let modelRoute = SettingsRoute.modelDetail(modelId: "m1")
        let newChannelRoute = SettingsRoute.channelNew(presetId: "openai")
        let bindingKey = SettingsChannelBindingKey(channelId: "ch1", modelId: "m1", upstreamId: "gpt-5")

        let chDraft = SettingsChannelEditDraft(name: "Primary", didHydrate: true, baseVersion: 4)
        let rev1 = store.setDraft(.channelDetail(chDraft), for: channelRoute, isDirty: true)
        XCTAssertEqual(rev1, 1)
        XCTAssertEqual(store.channelEditDraft(for: channelRoute)?.baseVersion, 4)
        XCTAssertTrue(store.isDirty(for: channelRoute))

        let modelDraft = SettingsModelEditDraft(nameInput: "GPT 5", didHydrate: true, baseVersion: 7)
        let mRev1 = store.setDraft(.model(modelDraft), for: modelRoute, isDirty: true)
        XCTAssertEqual(mRev1, 1)
        XCTAssertEqual(store.modelEditDraft(for: modelRoute)?.baseVersion, 7)

        let newDraft = SettingsChannelNewDraft(
            name: "New",
            createdChannel: AdminChannel(id: "ch_new", channelId: "ch_new", version: 1, name: "New", baseUrl: "https://a.test"),
            probeSignature: "sig-1"
        )
        let nRev = store.setDraft(.channelNew(newDraft), for: newChannelRoute, isDirty: true)
        XCTAssertEqual(store.channelNewDraft(for: newChannelRoute)?.createdChannel?.channelId, "ch_new")
        XCTAssertEqual(store.channelNewDraft(for: newChannelRoute)?.probeSignature, "sig-1")

        // Concurrent edit advances revision; stale clearDraftIfUnchanged must NOT clear.
        var updatedCh = chDraft
        updatedCh.name = "Primary Edited"
        let rev2 = store.setDraft(.channelDetail(updatedCh), for: channelRoute, isDirty: true)
        XCTAssertEqual(rev2, 2)
        XCTAssertFalse(store.clearDraftIfUnchanged(for: channelRoute, expectedRevision: rev1))
        XCTAssertEqual(store.channelEditDraft(for: channelRoute)?.name, "Primary Edited")

        // Matching revision clears cleanly without disturbing sibling routes.
        XCTAssertTrue(store.clearDraftIfUnchanged(for: newChannelRoute, expectedRevision: nRev))
        XCTAssertNil(store.draft(for: newChannelRoute))
        XCTAssertTrue(store.isDirty(for: channelRoute))

        // Scoped clearDraft bumps discardRevision for that route while preserving parent route.
        let beforeDiscard = store.discardRevision
        store.clearDraft(for: modelRoute)
        XCTAssertEqual(store.discardRevision, beforeDiscard + 1)
        XCTAssertEqual(store.discardRevision(for: modelRoute), 1)
        XCTAssertEqual(store.discardRevision(for: channelRoute), 0)
        XCTAssertNil(store.draft(for: modelRoute))
        XCTAssertNotNil(store.draft(for: channelRoute))

        // Binding draft tracks dirtiness and revision independently.
        let bRev = store.setChannelBindingDraft(
            SettingsChannelBindingDraft(upstreamID: "gpt-5-new", targetModelID: "m1", baseChannelVersion: 4, baseModelVersion: 7, didHydrate: true),
            for: bindingKey,
            isDirty: true
        )
        XCTAssertEqual(bRev, 1)
        XCTAssertTrue(store.isChannelBindingDirty(for: bindingKey))
        XCTAssertTrue(store.clearChannelBindingDraftIfUnchanged(for: bindingKey, expectedRevision: bRev))
        XCTAssertFalse(store.isChannelBindingDirty(for: bindingKey))

        // clearAll resets remaining routes and bumps discardRevision.
        store.clearAll()
        XCTAssertFalse(store.hasAnyDirtyDraft)
        XCTAssertEqual(store.discardRevision(for: channelRoute), 1)
    }

    // MARK: - CloudSpaceStore Move Destination Cache Invalidation

    @MainActor
    func testCloudSpaceMoveInvalidatesDestinationSnapshotCache() async throws {
        let host = "cloud-move-\(UUID().uuidString.prefix(8).lowercased()).test"
        let movedFlag = Mutex<Bool>(false)

        MockURLProtocol.register(host: host) { req in
            let method = req.httpMethod ?? "GET"
            let path = req.url?.path ?? ""
            let query = req.url?.query ?? ""
            switch (method, path) {
            case ("GET", "/api/capabilities"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin","cloud_space":true}"#.utf8))
            case ("GET", "/api/auth/userinfo"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"Admin","is_admin":true}"#.utf8))
            case ("GET", "/api/cloud-space/files"):
                let moved = movedFlag.withLock { $0 }
                if query.contains("path=Documents") {
                    let body = moved
                        ? #"{"files":[{"id":"f1","name":"notes.md","path":"Documents/notes.md","is_dir":false,"size":10,"content_type":"text/markdown","created_at":"2026-11-01T00:00:00Z"}],"total":1,"limit":100,"offset":0,"current_path":"Documents"}"#
                        : #"{"files":[],"total":0,"limit":100,"offset":0,"current_path":"Documents"}"#
                    return (makeHTTPResponse(url: req.url!), Data(body.utf8))
                }
                let rootBody = moved
                    ? #"{"files":[{"id":"d1","name":"Documents","path":"Documents","is_dir":true,"size":0,"content_type":"","created_at":"2026-11-01T00:00:00Z"}],"total":1,"limit":100,"offset":0,"current_path":""}"#
                    : #"{"files":[{"id":"d1","name":"Documents","path":"Documents","is_dir":true,"size":0,"content_type":"","created_at":"2026-11-01T00:00:00Z"},{"id":"f1","name":"notes.md","path":"notes.md","is_dir":false,"size":10,"content_type":"text/markdown","created_at":"2026-11-01T00:00:00Z"}],"total":2,"limit":100,"offset":0,"current_path":""}"#
                return (makeHTTPResponse(url: req.url!), Data(rootBody.utf8))
            case ("POST", "/api/cloud-space/entries/f1/move"):
                movedFlag.withLock { $0 = true }
                return (makeHTTPResponse(url: req.url!), Data(#"{"id":"f1","name":"notes.md","path":"Documents/notes.md","is_dir":false,"size":10,"content_type":"text/markdown","created_at":"2026-11-01T00:00:00Z"}"#.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeSession(host: host)
        let store = CloudSpaceStore(session: session)
        await store.loadDirectory(path: "Documents")
        XCTAssertTrue(store.snapshot(for: "Documents").files.isEmpty)

        await store.loadDirectory(path: "")
        let note = try XCTUnwrap(store.snapshot(for: "").files.first(where: { $0.id == "f1" }))
        try await store.move(note, to: "Documents/notes.md", path: "")

        XCTAssertEqual(store.snapshot(for: "Documents").files.map(\.id), ["f1"])
    }

    // MARK: - Inbound Account Isolation, Per-Item Claim & Deferred Batch Preservation

    @MainActor
    func testInboundAccountIsolationDeferredBatchPreservationAndIdempotentPersistence() throws {
        let tempDir = FileManager.default.temporaryDirectory
            .appendingPathComponent("mochy-inbound-hardening-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: tempDir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: tempDir) }

        let store = InboundShareStore(baseDirectoryURL: tempDir)
        let baseDate = Date(timeIntervalSince1970: 1_760_100_000)

        // Snapshot persists accountKey and clears on logout.
        store.updateRecentSnapshot(
            serverName: "Main",
            serverOrigin: "https://a.test",
            accountKey: "srvA:userA",
            conversations: [SharedConversationSummary(branchId: "b1", title: "Alpha", updatedAt: baseDate)]
        )
        XCTAssertEqual(store.recentSnapshot?.accountKey, "srvA:userA")
        let reloaded = InboundShareStore(baseDirectoryURL: tempDir)
        XCTAssertEqual(reloaded.recentSnapshot?.accountKey, "srvA:userA")
        store.clearRecentSnapshot()
        XCTAssertNil(store.recentSnapshot)

        // Unscoped Share Extension autoSend item (and unbound attachment item) must NEVER be
        // silently claimed or bound by prepareNextPendingItem on login.
        let unscopedShare = SharedInboundItem(
            id: "share-unscoped",
            source: .shareExtension,
            text: "Should never auto-send cross-account",
            autoSend: true,
            createdAt: baseDate,
            boundAccountKey: nil
        )
        let stagedAccepted = try store.stageAttachment(
            batchID: "share-a1",
            data: Data("ok".utf8),
            filename: "accepted.txt",
            mimeType: "text/plain",
            kind: .file
        )
        let stagedOverflow = try store.stageAttachment(
            batchID: "share-a1",
            data: Data("overflow".utf8),
            filename: "overflow.txt",
            mimeType: "text/plain",
            kind: .file
        )
        // Account-A bound autoSend items + subsequent batch item.
        let itemA1 = SharedInboundItem(
            id: "share-a1",
            source: .shareExtension,
            text: "First for A",
            autoSend: true,
            attachments: [stagedAccepted, stagedOverflow],
            createdAt: baseDate.addingTimeInterval(1),
            boundAccountKey: "srvA:userA"
        )
        let itemA2 = SharedInboundItem(
            id: "share-a2",
            source: .shareExtension,
            text: "Second for A",
            autoSend: true,
            createdAt: baseDate.addingTimeInterval(2),
            boundAccountKey: "srvA:userA"
        )
        try store.enqueue(unscopedShare)
        try store.enqueue(itemA1)
        try store.enqueue(itemA2)

        // Account B cannot silently claim unscopedShare or Account A's items.
        XCTAssertNil(store.prepareNextPendingItem(forAccountKey: "srvB:userB").item)
        let pendingConfirm = try XCTUnwrap(store.nextUnscopedConfirmationItem())
        XCTAssertEqual(pendingConfirm.id, "share-unscoped")
        XCTAssertTrue(pendingConfirm.isUnbound)

        // Explicit user confirmation binds unscopedShare to Account B with autoSend forced false.
        let confirmed = try XCTUnwrap(try store.confirmUnscopedItem(id: "share-unscoped", forAccountKey: "srvB:userB"))
        XCTAssertEqual(confirmed.boundAccountKey, "srvB:userB")
        XCTAssertFalse(confirmed.autoSend)
        let claimedForB = try XCTUnwrap(store.prepareNextPendingItem(forAccountKey: "srvB:userB").item)
        XCTAssertEqual(claimedForB.id, "share-unscoped")
        XCTAssertFalse(claimedForB.autoSend)
        XCTAssertTrue(store.completeItem(claimedForB))
        XCTAssertNil(store.prepareNextPendingItem(forAccountKey: "srvB:userB").item)

        // Account A prepares itemA1 without deleting itemA1 or itemA2 from disk.
        var preparedA1 = try XCTUnwrap(store.prepareNextPendingItem(forAccountKey: "srvA:userA").item)
        XCTAssertEqual(preparedA1.id, "share-a1")
        XCTAssertTrue(preparedA1.autoSend)
        let admitKeyA1 = try XCTUnwrap(preparedA1.admitKey)
        XCTAssertEqual(store.pendingItems().map(\.id), ["share-a1", "share-a2"])

        // Non-blocking deferred drain: skipping share-a1 yields share-a2 immediately.
        let skippedNext = try XCTUnwrap(store.prepareNextPendingItem(forAccountKey: "srvA:userA", skipIds: ["share-a1"]).item)
        XCTAssertEqual(skippedNext.id, "share-a2")

        // Selective cleanup deletes only accepted staged files while preserving overflow files.
        store.cleanupAttachments([stagedAccepted])
        XCTAssertThrowsError(try store.loadAttachmentData(stagedAccepted))
        XCTAssertEqual(try store.loadAttachmentData(stagedOverflow), Data("overflow".utf8))

        // Persist uploadedAttachments and resolvedSelection via updatePreparedItem before send.
        preparedA1.uploadedAttachments = [
            MessageAttachment(id: "att1", kind: "file", key: "s3/doc.pdf", mimeType: "application/pdf", filename: "doc.pdf", size: 512)
        ]
        preparedA1.resolvedSelection = RunOverrides(presetID: "ag1", model: "gpt-5", thinking: "high")
        try store.updatePreparedItem(preparedA1)

        // Simulating a retry pass yields the exact same admitKey, uploadedAttachments, and resolvedSelection.
        let retriedA1 = try XCTUnwrap(store.prepareNextPendingItem(forAccountKey: "srvA:userA").item)
        XCTAssertEqual(retriedA1.id, "share-a1")
        XCTAssertEqual(retriedA1.admitKey, admitKeyA1)
        XCTAssertEqual(retriedA1.uploadedAttachments?.first?.key, "s3/doc.pdf")
        XCTAssertEqual(retriedA1.resolvedSelection?.model, "gpt-5")

        // Disk-persist failure (read-only items directory) throws on update, refuses to delete staged files on completeItem,
        // and reports .failedItem when preparing an unpersisted item so callers skip it instead of stalling.
        let itemsDir = tempDir.appendingPathComponent("items", isDirectory: true)
        try FileManager.default.setAttributes([.posixPermissions: 0o500], ofItemAtPath: itemsDir.path)
        defer { _ = try? FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: itemsDir.path) }
        XCTAssertThrowsError(try store.updatePreparedItem(retriedA1))
        XCTAssertFalse(store.completeItem(retriedA1))
        XCTAssertEqual(try store.loadAttachmentData(stagedOverflow), Data("overflow".utf8))
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: itemsDir.path)

        // Completing A1 removes only A1, leaving A2 ready for consumption.
        XCTAssertTrue(store.completeItem(retriedA1))
        let preparedA2 = try XCTUnwrap(store.prepareNextPendingItem(forAccountKey: "srvA:userA").item)
        XCTAssertEqual(preparedA2.id, "share-a2")
        XCTAssertTrue(store.completeItem(preparedA2))
        XCTAssertTrue(store.pendingItems().isEmpty)
    }

    // MARK: - File Wire Encoding & Quoted Attachment Ref

    @MainActor
    func testBuildMessagePayloadEncodesFileAndQuotedPartsMatchingBackendWire() throws {
        let attachments = [
            MessageAttachment(
                id: "f1",
                kind: "file",
                key: "u/o1/files/report.pdf",
                mimeType: "application/pdf",
                filename: "report.pdf",
                size: 2048
            ),
            MessageAttachment(
                id: "i1",
                kind: "image",
                key: "u/o1/images/pic.png",
                mimeType: "image/png"
            ),
            MessageAttachment(
                id: "q1",
                kind: "image",
                mimeType: "image/jpeg",
                quotedRef: "attachment:/node_42/1"
            ),
        ]

        let payload = ChatAPIClient.buildMessagePayload(text: "Please inspect", attachments: attachments)
        let data = try MochyJSON.makeEncoder().encode(payload)
        let obj = try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [String: Any])
        XCTAssertNil(obj["content"])
        let parts = try XCTUnwrap(obj["parts"] as? [[String: Any]])
        XCTAssertEqual(parts.count, 4)

        XCTAssertEqual(parts[0]["t"] as? String, "text")
        XCTAssertEqual(parts[0]["text"] as? String, "Please inspect")

        XCTAssertEqual(parts[1]["t"] as? String, "file")
        XCTAssertEqual(parts[1]["key"] as? String, "u/o1/files/report.pdf")
        XCTAssertEqual(parts[1]["name"] as? String, "report.pdf")
        XCTAssertEqual(parts[1]["mime"] as? String, "application/pdf")
        XCTAssertEqual(parts[1]["size"] as? Int, 2048)

        XCTAssertEqual(parts[2]["t"] as? String, "image")
        XCTAssertEqual(parts[2]["key"] as? String, "u/o1/images/pic.png")
        XCTAssertEqual(parts[2]["mime"] as? String, "image/png")

        XCTAssertEqual(parts[3]["t"] as? String, "image")
        XCTAssertNil(parts[3]["key"])
        let quoted = try XCTUnwrap(parts[3]["quoted"] as? [String: Any])
        XCTAssertEqual(quoted["node"] as? String, "node_42")
        XCTAssertEqual(quoted["idx"] as? Int, 1)
    }

    // MARK: - Settings Channel New Wizard Session & Probe Generation Isolation

    @MainActor
    func testChannelNewWizardSessionIdAndProbeGenerationIsolation() {
        let store = SettingsEditorDraftStore()
        let route = SettingsRoute.channelNew(presetId: "preset-a")
        let session1 = UUID()
        let session2 = UUID()

        var draft1 = SettingsChannelNewDraft(wizardSessionId: session1, probeGeneration: 1, name: "First", didSeedPreset: true)
        let rev1 = store.setDraft(.channelNew(draft1), for: route, isDirty: true)

        // Superseded probe generation is ignored even on the same wizardSessionId.
        draft1.probeGeneration = 2
        _ = store.setDraft(.channelNew(draft1), for: route, isDirty: true)
        let staleProbeApplied = store.recordProbeOutcome(
            result: ChannelProbeResult(auth: "ok", models: [ChannelProbedModel(id: "stale-model")]),
            error: nil,
            signature: "sig-same",
            for: route,
            wizardSessionId: session1,
            probeGeneration: 1
        )
        XCTAssertFalse(staleProbeApplied)
        XCTAssertNil(store.channelNewDraft(for: route)?.probeResult)

        // Matching wizardSessionId + probeGeneration applies cleanly.
        let currentProbeApplied = store.recordProbeOutcome(
            result: ChannelProbeResult(auth: "ok", models: [ChannelProbedModel(id: "fresh-model", match: "fresh-model")]),
            error: nil,
            signature: "sig-same",
            for: route,
            wizardSessionId: session1,
            probeGeneration: 2
        )
        XCTAssertTrue(currentProbeApplied)
        XCTAssertEqual(store.channelNewDraft(for: route)?.probeResult?.models.map(\.id), ["fresh-model"])

        // User discards wizard session1 and reopens the exact same preset route under session2.
        store.clearDraft(for: route)
        let draft2 = SettingsChannelNewDraft(wizardSessionId: session2, probeGeneration: 2, name: "Reopened", didSeedPreset: true)
        _ = store.setDraft(.channelNew(draft2), for: route, isDirty: true)

        // Abandoned create from session1 must NEVER write createdChannel into session2.
        let staleChannel = AdminChannel(id: "ch_stale", channelId: "ch_stale", version: 1, name: "Stale", baseUrl: "https://stale.test")
        _ = store.recordCreatedChannel(staleChannel, for: route, expectedRevision: rev1, wizardSessionId: session1)
        XCTAssertNil(store.channelNewDraft(for: route)?.createdChannel)

        // Stale probe from session1 must NEVER write into session2 even with matching probeGeneration.
        let crossSessionProbe = store.recordProbeOutcome(
            result: ChannelProbeResult(auth: "ok", models: [ChannelProbedModel(id: "leaked")]),
            error: nil,
            signature: "sig-same",
            for: route,
            wizardSessionId: session1,
            probeGeneration: 2
        )
        XCTAssertFalse(crossSessionProbe)
        XCTAssertNil(store.channelNewDraft(for: route)?.probeResult)
    }

    // MARK: - ResponderStore Scope Generation Guard

    @MainActor
    func testResponderStoreDiscardsStaleCatalogWriteAfterScopeChange() async throws {
        let host = "responder-scope-\(UUID().uuidString.prefix(8).lowercased()).test"
        let (modelsStartedStream, modelsStartedCont) = AsyncStream<Void>.makeStream()
        let releaseModels = DispatchSemaphore(value: 0)

        MockURLProtocol.register(host: host) { req in
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/capabilities"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case ("GET", "/api/auth/userinfo"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"User","is_admin":false}"#.utf8))
            case ("GET", "/api/models"):
                modelsStartedCont.yield(())
                modelsStartedCont.finish()
                _ = releaseModels.wait(timeout: .now() + 2)
                return (makeHTTPResponse(url: req.url!), Data(#"[{"id":"m_old","key":"m_old","name":"Old Model"}]"#.utf8))
            case ("GET", "/api/agents"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"agents":[{"id":"ag_old","version":1,"spec":{"name":"Old Agent","mode":"agent"}}]}"#.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeSession(host: host)
        let suite = "mochy.responder.scope.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }

        let responder = ResponderStore(session: session, userDefaults: defaults)
        let loadTask = Task { @MainActor in
            await responder.load()
        }
        for await _ in modelsStartedStream { break }
        responder.resetForScopeChange()
        releaseModels.signal()
        await loadTask.value

        XCTAssertTrue(responder.models.isEmpty)
        XCTAssertTrue(responder.presets.isEmpty)
    }

    // MARK: - Pinned Upload AuthGeneration, Admin Scope Guard & Probe Reset

    @MainActor
    func testAttachmentUploaderAbortsOnAuthGenerationChangeBeforeMultipartFallback() async throws {
        let hostA = "upload-a-\(UUID().uuidString.prefix(8).lowercased()).test"
        let hostB = "upload-b-\(UUID().uuidString.prefix(8).lowercased()).test"
        let (presignStarted, presignCont) = AsyncStream<Void>.makeStream()
        let releasePresign = DispatchSemaphore(value: 0)
        let serverBRequests = Mutex<Int>(0)

        MockURLProtocol.register(host: hostA) { req in
            if req.url?.path == "/api/files/presign-upload" {
                presignCont.yield(())
                presignCont.finish()
                _ = releasePresign.wait(timeout: .now() + 2)
                return (makeHTTPResponse(url: req.url!, statusCode: 500), Data(#"{"error":"presign failed"}"#.utf8))
            }
            return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
        }
        MockURLProtocol.register(host: hostB) { req in
            serverBRequests.withLock { $0 += 1 }
            return (makeHTTPResponse(url: req.url!), Data(#"{"s3_key":"leaked","name":"a.png","mime":"image/png","size":4}"#.utf8))
        }
        defer {
            releasePresign.signal()
            MockURLProtocol.unregister(host: hostA)
            MockURLProtocol.unregister(host: hostB)
        }

        let api = APISession(urlSession: MockURLProtocol.makeSession())
        api.updateScope(origin: URL(string: "https://\(hostA)")!, authEpoch: 1) { "tok_a" }
        let genA = api.authGeneration
        let uploader = AttachmentUploader(session: api)
        let img = NormalizedChatImage(data: Data([1, 2, 3, 4]), mimeType: "image/png", filename: "a.png", wasTranscoded: false)

        let uploadTask = Task { @MainActor in
            try await uploader.upload(itemId: UUID(), normalized: img) { _ in }
        }
        for await _ in presignStarted { break }

        // Switch active server mid-upload before presign failure triggers multipart fallback.
        api.updateScope(origin: URL(string: "https://\(hostB)")!, authEpoch: 2) { "tok_b" }
        XCTAssertGreaterThan(api.authGeneration, genA)
        releasePresign.signal()

        do {
            _ = try await uploadTask.value
            XCTFail("Expected CancellationError when authGeneration changed mid-upload")
        } catch is CancellationError {
            XCTAssertEqual(serverBRequests.withLock { $0 }, 0)
        }
    }

    @MainActor
    func testSettingsAdminStoreScopeGuardAndProbeIsProbingResetAndUnlinkedVersionSync() async throws {
        let host = "admin-scope-\(UUID().uuidString.prefix(8).lowercased()).test"
        let (createStarted, createCont) = AsyncStream<Void>.makeStream()
        let releaseCreate = DispatchSemaphore(value: 0)

        MockURLProtocol.register(host: host) { req in
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/capabilities"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin"}"#.utf8))
            case ("GET", "/api/auth/userinfo"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","name":"Admin","is_admin":true}"#.utf8))
            case ("POST", "/api/agents"):
                createCont.yield(())
                createCont.finish()
                _ = releaseCreate.wait(timeout: .now() + 2)
                return (makeHTTPResponse(url: req.url!), Data(#"{"id":"ag_a","version":1,"spec":{"name":"Account A Agent","mode":"agent"}}"#.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer {
            releaseCreate.signal()
            MockURLProtocol.unregister(host: host)
        }

        let session = try await makeSession(host: host)
        let admin = SettingsAdminStore(session: session)
        let createTask = Task { @MainActor in
            try await admin.createAgent(CreateAgentRequest(name: "Account A Agent", mode: .agent, systemPrompt: ""))
        }
        for await _ in createStarted { break }
        // Simulate account switch clearing the shared SettingsAdminStore mid-request:
        // mutation MUST throw CancellationError so callers abort without touching Account B drafts.
        admin.resetForScopeChange()
        releaseCreate.signal()
        do {
            _ = try await createTask.value
            XCTFail("Expected CancellationError after scope change mid-mutation")
        } catch is CancellationError {
            XCTAssertTrue(admin.agents.isEmpty)
        }

        // Editing connection fields while probing immediately resets isProbing and increments probeGeneration.
        var isProbing = true
        let oldDraft = SettingsChannelNewDraft(
            probeGeneration: 1,
            baseUrl: "https://old.test",
            apiKey: "sk-old",
            selectedFormats: ["openai-chat"],
            probeResult: ChannelProbeResult(auth: "ok", models: [ChannelProbedModel(id: "m1")]),
            didSeedPreset: true,
            probeSignature: "https://old.test|openai-chat|server||0"
        )
        var editedDraft = oldDraft
        editedDraft.baseUrl = "https://new.test"
        XCTAssertTrue(editedDraft.applyConnectionEdit(from: oldDraft, isProbing: &isProbing))
        XCTAssertFalse(isProbing)
        XCTAssertEqual(editedDraft.probeGeneration, 2)
        XCTAssertNil(editedDraft.probeResult)

        // Unlinked channel version sync updates parent draft ONLY when baseVersion matches sent version.
        let drafts = SettingsEditorDraftStore()
        let route = SettingsRoute.channelDetail(channelId: "ch1")
        _ = drafts.setDraft(.channelDetail(SettingsChannelEditDraft(name: "Ch", didHydrate: true, baseVersion: 4)), for: route, isDirty: true)
        drafts.advanceChannelVersion(channelId: "ch1", to: 5, onlyIfMatching: 3)
        XCTAssertEqual(drafts.channelEditDraft(for: route)?.baseVersion, 4)
        drafts.advanceChannelVersion(channelId: "ch1", to: 5, onlyIfMatching: 4)
        XCTAssertEqual(drafts.channelEditDraft(for: route)?.baseVersion, 5)
    }

    func testRequiresAgentModeForInboundAutoSendPredicate() {
        XCTAssertTrue(requiresAgentModeForInboundAutoSend(selection: RunOverrides(chat: true), hasFileAttachments: true))
        XCTAssertTrue(requiresAgentModeForInboundAutoSend(selection: RunOverrides(presetID: "builtin:chat"), hasFileAttachments: true))
        XCTAssertFalse(requiresAgentModeForInboundAutoSend(selection: RunOverrides(chat: true), hasFileAttachments: false))
        XCTAssertFalse(requiresAgentModeForInboundAutoSend(selection: RunOverrides(presetID: "builtin:chat"), hasFileAttachments: false))
        XCTAssertFalse(requiresAgentModeForInboundAutoSend(selection: RunOverrides(presetID: "ag_custom"), hasFileAttachments: true))
        XCTAssertFalse(requiresAgentModeForInboundAutoSend(selection: RunOverrides(chat: false), hasFileAttachments: true))
    }

    @MainActor
    private func makeSession(host: String) async throws -> AppSessionStore {
        let suite = "mochy.hardening.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        let session = AppSessionStore(
            credentialStore: InMemoryCredentialStore(),
            userDefaults: defaults,
            apiSession: APISession(urlSession: MockURLProtocol.makeSession()),
            storageKeyPrefix: "hardening"
        )
        try await session.signInWithToken(origin: URL(string: "https://\(host)")!, token: "tok_test")
        return session
    }
}
