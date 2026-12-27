import Foundation
import Synchronization
import XCTest
@testable import MochyCore

final class QueuedRecallAndInboundHardeningTests: XCTestCase {
    // MARK: - Task 1: Ambiguous Transport File-Cache Retention & Empty-Inbox Pruning

    @MainActor
    func testAmbiguousErrorsRetainPersistedQueuedFileCacheAndEmptyInboxReconcilePrunes() async throws {
        // Verify definitive client rejection vs ambiguous transport error classification.
        let definitiveErrors: [Error] = [
            MochyAPIError.httpStatus(400, code: nil, message: "bad"), MochyAPIError.httpStatus(401, code: nil, message: "unauth"),
            MochyAPIError.httpStatus(403, code: nil, message: "forbidden"), MochyAPIError.httpStatus(404, code: nil, message: "not found"),
            MochyAPIError.httpStatus(422, code: nil, message: "invalid"), MochyAPIError.notAuthenticated, MochyAPIError.invalidRequest("bad"),
        ]
        for err in definitiveErrors { XCTAssertTrue(ChatSessionStore.isDefinitiveNonAdmittedError(err)) }
        let ambiguousErrors: [Error] = [
            MochyAPIError.httpStatus(408, code: nil, message: "timeout"), MochyAPIError.httpStatus(429, code: nil, message: "rate"),
            MochyAPIError.httpStatus(500, code: nil, message: "err"), MochyAPIError.httpStatus(502, code: nil, message: "gw"),
            MochyAPIError.httpStatus(503, code: nil, message: "unavail"), MochyAPIError.transport("timed out"),
            MochyAPIError.decodingFailed("corrupt"), URLError(.timedOut), CancellationError(),
        ]
        for err in ambiguousErrors { XCTAssertFalse(ChatSessionStore.isDefinitiveNonAdmittedError(err)) }

        let host = "qcache-ambig-\(UUID().uuidString.prefix(8).lowercased()).test"
        let postBehavior = Mutex<String>("500")
        let inboxByBranch = Mutex<[String: String]>(["b1": #"{"items":[]}"#, "b2": #"{"items":[]}"#])
        let (inflightStarted, inflightCont) = AsyncStream<Void>.makeStream()
        let releaseInflight = DispatchSemaphore(value: 0)

        AsyncMockURLProtocol.register(host: host) { req in
            if let auth = Self.authBootstrapResponse(for: req) { return auth }
            if let read = Self.emptyBranchReadResponse(for: req, branches: ["b1", "b2"], includeInbox: false) { return read }
            let path = req.url?.path ?? ""
            switch (req.httpMethod ?? "GET", path) {
            case ("GET", "/api/branches/b1/inbox"): return (makeHTTPResponse(url: req.url!), Data((inboxByBranch.withLock { $0["b1"] } ?? #"{"items":[]}"#).utf8))
            case ("GET", "/api/branches/b2/inbox"): return (makeHTTPResponse(url: req.url!), Data((inboxByBranch.withLock { $0["b2"] } ?? #"{"items":[]}"#).utf8))
            case ("POST", "/api/branches/b1/messages"), ("POST", "/api/branches/b2/messages"):
                switch postBehavior.withLock({ $0 }) {
                case "400": return (makeHTTPResponse(url: req.url!, statusCode: 400), Data(#"{"error":"invalid"}"#.utf8))
                case "408": return (makeHTTPResponse(url: req.url!, statusCode: 408), Data(#"{"error":"timeout"}"#.utf8))
                case "429": return (makeHTTPResponse(url: req.url!, statusCode: 429), Data(#"{"error":"rate"}"#.utf8))
                case "500": return (makeHTTPResponse(url: req.url!, statusCode: 500), Data(#"{"error":"boom"}"#.utf8))
                case "url_timeout": throw URLError(.timedOut)
                case "url_lost": throw URLError(.networkConnectionLost)
                case "gated_inflight":
                    inflightCont.yield(()); inflightCont.finish()
                    _ = releaseInflight.wait(timeout: .now() + 2)
                    return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"b1","run":"r1","queued":true,"item":"inb_live","key":"k_inflight","seq":9,"deliver":"next_call","status":"queued"}"#.utf8))
                default:
                    let key = postBehavior.withLock { $0 }, branch = path.contains("/b2/") ? "b2" : "b1"
                    return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"\#(branch)","run":"r1","queued":true,"item":"inb_\#(key)","key":"\#(key)","seq":1,"deliver":"next_call","status":"queued"}"#.utf8))
                }
            default: return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { releaseInflight.signal(); AsyncMockURLProtocol.unregister(host: host) }

        let (chat, session, defaults, cleanup) = try await makeChatStore(host: host, suitePrefix: "mochy.qcache.ambig")
        defer { cleanup() }
        let accountKey = try XCTUnwrap(chat.currentAccountKey)
        let storageKey = ChatSessionStore.queuedFilesStorageKey(for: accountKey)
        let doc = MessageAttachment(id: "f1", kind: "file", key: "s3/report.pdf", mimeType: "application/pdf", filename: "report.pdf", size: 512)

        await chat.openBranch("b1")
        chat.isStreaming = true

        // Definitive 400 deletes pre-cached file entry immediately.
        postBehavior.withLock { $0 = "400" }
        let r400 = await chat.sendMessageDetailed(text: "q400", attachments: [doc], admitKey: "k_400")
        XCTAssertFalse(r400.admitted)
        XCTAssertNil(chat.cachedQueuedFileAttachmentsByAdmitKey["k_400"])

        // Ambiguous failures (500, 408, 429, URLError.timedOut, URLError.networkConnectionLost) retain persisted cache.
        for (mode, key) in [("500", "k_500"), ("408", "k_408"), ("429", "k_429"), ("url_timeout", "k_to"), ("url_lost", "k_lost")] {
            postBehavior.withLock { $0 = mode }
            let res = await chat.sendMessageDetailed(text: "q_\(mode)", attachments: [doc], admitKey: key)
            XCTAssertFalse(res.admitted)
            XCTAssertEqual(chat.cachedQueuedFileAttachmentsByAdmitKey[key]?.map(\.key), ["s3/report.pdf"], "Expected retain for \(mode)")
            XCTAssertEqual(chat.cachedQueuedFileBranchByAdmitKey[key], "b1")
        }
        XCTAssertNotNil(defaults.data(forKey: storageKey))

        // Add a cached queued file entry on a separate branch b2 to verify cross-branch isolation during empty prune.
        await chat.openBranch("b2")
        chat.isStreaming = true
        postBehavior.withLock { $0 = "k_b2" }
        let rb2 = await chat.sendMessageDetailed(text: "q_b2", attachments: [doc], admitKey: "k_b2")
        XCTAssertTrue(rb2.admitted)
        XCTAssertEqual(chat.cachedQueuedFileBranchByAdmitKey["k_b2"], "b2")

        // Cold-start recovery: server actually admitted k_500, did not admit k_408/k_429/k_to/k_lost.
        inboxByBranch.withLock {
            $0["b1"] = #"{"items":[{"item":"inb_500","branch":"b1","seq":1,"deliver":"next_call","status":"queued","key":"k_500","message":{"text":"q_500"}}]}"#
        }
        let coldChat = ChatSessionStore(session: session, userDefaults: defaults)
        await coldChat.openBranch("b1")
        XCTAssertEqual(coldChat.inboxItems.first(where: { $0.item == "inb_500" })?.images.map(\.key), ["s3/report.pdf"])
        XCTAssertNil(coldChat.cachedQueuedFileAttachmentsByAdmitKey["k_408"])
        XCTAssertNil(coldChat.cachedQueuedFileAttachmentsByAdmitKey["k_429"])
        XCTAssertNil(coldChat.cachedQueuedFileAttachmentsByAdmitKey["k_to"])
        XCTAssertNil(coldChat.cachedQueuedFileAttachmentsByAdmitKey["k_lost"])
        XCTAssertEqual(coldChat.cachedQueuedFileAttachmentsByAdmitKey["k_b2"]?.map(\.key), ["s3/report.pdf"])

        // Authoritative empty inbox response for b1 prunes settled k_500 while preserving in-flight k_inflight and branch b2's k_b2.
        coldChat.isStreaming = true
        postBehavior.withLock { $0 = "gated_inflight" }
        let inflightTask = Task { @MainActor in
            await coldChat.sendMessageDetailed(text: "live queued", attachments: [doc], admitKey: "k_inflight")
        }
        for await _ in inflightStarted { break }
        XCTAssertNotNil(coldChat.cachedQueuedFileAttachmentsByAdmitKey["k_inflight"])

        inboxByBranch.withLock { $0["b1"] = #"{"items":[]}"# }
        await coldChat.reconcileBranch(branchId: "b1", expectedGen: coldChat.openGeneration)
        XCTAssertNil(coldChat.cachedQueuedFileAttachmentsByAdmitKey["k_500"])
        XCTAssertEqual(coldChat.cachedQueuedFileAttachmentsByAdmitKey["k_inflight"]?.map(\.key), ["s3/report.pdf"])
        XCTAssertEqual(coldChat.cachedQueuedFileAttachmentsByAdmitKey["k_b2"]?.map(\.key), ["s3/report.pdf"])

        releaseInflight.signal()
        _ = await inflightTask.value

        // Once both b1 and b2 return authoritative empty inbox with nothing in flight, persisted storage is removed.
        await coldChat.reconcileBranch(branchId: "b1", expectedGen: coldChat.openGeneration)
        XCTAssertNil(coldChat.cachedQueuedFileAttachmentsByAdmitKey["k_inflight"])
        await coldChat.openBranch("b2")
        XCTAssertNil(coldChat.cachedQueuedFileAttachmentsByAdmitKey["k_b2"])
        XCTAssertNil(defaults.data(forKey: storageKey))
    }

    // MARK: - Task 2: Detached New Draft Send Failure Preserves Post-Submit Edits

    @MainActor
    func testDetachedNewDraftFailurePreservesPostSubmitTextEditsAndFallsBackWhenBlank() async throws {
        let host = "detached-edit-\(UUID().uuidString.prefix(8).lowercased()).test"
        let attemptCounter = Mutex<Int>(0)
        let enteredSignals = Mutex<[AsyncStream<Void>.Continuation]>([])
        let releaseSem = DispatchSemaphore(value: 0)

        AsyncMockURLProtocol.register(host: host) { req in
            if let auth = Self.authBootstrapResponse(for: req) { return auth }
            if (req.httpMethod ?? "GET") == "POST" && req.url?.path == "/api/trees" {
                let idx = attemptCounter.withLock { $0 += 1; return $0 - 1 }
                enteredSignals.withLock { list in
                    if idx < list.count {
                        list[idx].yield(())
                        list[idx].finish()
                    }
                }
                _ = releaseSem.wait(timeout: .now() + 2)
                return (makeHTTPResponse(url: req.url!, statusCode: 500), Data(#"{"error":"transient"}"#.utf8))
            }
            return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
        }
        defer {
            for _ in 0..<3 { releaseSem.signal() }
            AsyncMockURLProtocol.unregister(host: host)
        }

        let s1 = AsyncStream<Void>.makeStream()
        let s2 = AsyncStream<Void>.makeStream()
        let s3 = AsyncStream<Void>.makeStream()
        enteredSignals.withLock { $0 = [s1.continuation, s2.continuation, s3.continuation] }

        let (chat, _, _, cleanup) = try await makeChatStore(host: host, suitePrefix: "mochy.detached.edit")
        defer { cleanup() }

        // Case 1: Post-submit edit A -> X, then ⌘N and type B -> failure restores X merged with B.
        chat.draftText = "submitted A"
        let task1 = Task { @MainActor in await chat.sendMessageDetailed(text: "submitted A") }
        for await _ in s1.stream { break }
        chat.draftText = "edited X"; chat.openNewDraft(); chat.draftText = "fresh B"; releaseSem.signal()
        let res1 = await task1.value; XCTAssertFalse(res1.admitted); XCTAssertEqual(chat.draftText, "edited X\nfresh B")

        // Case 2: Post-submit edit A -> X, then ⌘N with empty fresh draft -> failure restores X cleanly.
        chat.draftText = "submitted A2"
        let task2 = Task { @MainActor in await chat.sendMessageDetailed(text: "submitted A2") }
        for await _ in s2.stream { break }
        chat.draftText = "edited X2"; chat.openNewDraft(); releaseSem.signal()
        let res2 = await task2.value; XCTAssertFalse(res2.admitted); XCTAssertEqual(chat.draftText, "edited X2")

        // Case 3: Post-submit blank clear A -> "   ", then ⌘N and type B -> falls back to submitted A merged with B.
        chat.draftText = "submitted A3"
        let task3 = Task { @MainActor in await chat.sendMessageDetailed(text: "submitted A3") }
        for await _ in s3.stream { break }
        chat.draftText = "   "; chat.openNewDraft(); chat.draftText = "fresh B3"; releaseSem.signal()
        let res3 = await task3.value; XCTAssertFalse(res3.admitted); XCTAssertEqual(chat.draftText, "submitted A3\nfresh B3")
    }

    // MARK: - Recall Capacity Guard, Dedupe, Encodable Quoted Ref & Remote Withdrawn Tombstone

    @MainActor
    func testWithdrawQueuedCapacityGuardDedupeAndEncodableQuotedRef() async throws {
        // Shared quoted-ref predicate validation.
        XCTAssertTrue(ChatAPIClient.isEncodableQuotedAttachmentRef("attachment:/node_1/0"))
        XCTAssertTrue(ChatAPIClient.isEncodableQuotedAttachmentRef("  attachment:/node_42/7  "))
        for bad in [nil, "", "invalid-ref", "attachment:/node_1/-1", "attachment://0", "attachment:/node_1", "attachment:/node_1/0/extra"] {
            XCTAssertFalse(ChatAPIClient.isEncodableQuotedAttachmentRef(bad))
        }
        XCTAssertFalse(ChatSessionStore.isRestorableQueuedAttachment(MessageAttachment(kind: "image", quotedRef: "bad-ref")))
        XCTAssertFalse(ChatSessionStore.isRestorableQueuedAttachment(MessageAttachment(kind: "image", quotedRef: "attachment:/n1/-1")))
        XCTAssertFalse(ChatSessionStore.isRestorableQueuedAttachment(MessageAttachment(kind: "file", quotedRef: "attachment:/n1/0")))
        XCTAssertFalse(ChatSessionStore.isRestorableQueuedAttachment(MessageAttachment(kind: "file", inlineBase64: "AAAA")))
        XCTAssertTrue(ChatSessionStore.isRestorableQueuedAttachment(MessageAttachment(kind: "image", quotedRef: "attachment:/n1/2")))
        XCTAssertTrue(ChatSessionStore.isRestorableQueuedAttachment(MessageAttachment(kind: "image", key: "s3/ok.png", quotedRef: "bad-ref")))

        let host = "recall-cap-\(UUID().uuidString.prefix(8).lowercased()).test"
        let deletedIDs = Mutex<[String]>([])
        let uploadIdx = Mutex<Int>(0)

        AsyncMockURLProtocol.register(host: host) { req in
            if let auth = Self.authBootstrapResponse(for: req) { return auth }
            if let read = Self.emptyBranchReadResponse(for: req, branches: ["b1"], includeInbox: true) { return read }
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("POST", "/api/files/presign-upload"): return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            case ("POST", "/api/files/upload"):
                let n = uploadIdx.withLock { $0 += 1; return $0 }
                return (makeHTTPResponse(url: req.url!), Data(#"{"s3_key":"s3/existing_\#(n)","name":"f\#(n).txt","mime":"text/plain","size":4}"#.utf8))
            case ("DELETE", let p) where p.hasPrefix("/api/inbox/"):
                deletedIDs.withLock { $0.append(String(p.dropFirst("/api/inbox/".count))) }
                return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { AsyncMockURLProtocol.unregister(host: host) }

        let (chat, _, _, cleanup) = try await makeChatStore(host: host, suitePrefix: "mochy.recall.cap")
        defer { cleanup() }
        await chat.openBranch("b1")

        // Stage 3 existing pending files on branch b1 (keys s3/existing_1..3).
        let up1 = await chat.uploadFileAttachment(data: Data("1".utf8), filename: "1.txt", mimeType: "text/plain", ownerKey: "b1"); let existing1 = try XCTUnwrap(up1)
        let up2 = await chat.uploadFileAttachment(data: Data("2".utf8), filename: "2.txt", mimeType: "text/plain", ownerKey: "b1"); _ = try XCTUnwrap(up2)
        let up3 = await chat.uploadFileAttachment(data: Data("3".utf8), filename: "3.txt", mimeType: "text/plain", ownerKey: "b1"); _ = try XCTUnwrap(up3)
        XCTAssertEqual(chat.pendingFileUploads(forBranchId: "b1").count, 3)

        chat.inboxItems = [
            InboxQueuedItem(item: "inb_bad_ref", branchId: "b1", seq: 1, text: "bad quoted ref", images: [MessageAttachment(id: "qbad", kind: "image", quotedRef: "attachment:/broken")]),
            InboxQueuedItem(item: "inb_over", branchId: "b1", seq: 2, text: "too many", images: [
                MessageAttachment(id: "new1", kind: "image", key: "s3/new1.png"),
                MessageAttachment(id: "new2", kind: "image", key: "s3/new2.png"),
            ]),
            InboxQueuedItem(item: "inb_dedupe_key", branchId: "b1", seq: 3, text: "fits via key dedupe", images: [
                MessageAttachment(id: "other_id", kind: "file", key: "s3/existing_1"),
                MessageAttachment(id: "new_ok", kind: "image", key: "s3/new_ok.png"),
                MessageAttachment(id: "new_ok_dup", kind: "image", key: "s3/new_ok.png"),
            ]),
            InboxQueuedItem(item: "inb_dedupe_id", branchId: "b1", seq: 4, text: "fits via id dedupe", images: [
                MessageAttachment(id: existing1.id, kind: "file", key: "s3/different_key"),
            ]),
        ]

        // Malformed quotedRef is rejected BEFORE DELETE.
        let badRefResult = await chat.withdrawQueued(itemId: "inb_bad_ref")
        XCTAssertNil(badRefResult)
        XCTAssertTrue(deletedIDs.withLock { $0 }.isEmpty)

        // 3 existing + 2 net new = 5 > 4 -> rejected BEFORE DELETE with clear errorMessage.
        let overResult = await chat.withdrawQueued(itemId: "inb_over")
        XCTAssertNil(overResult)
        XCTAssertNotNil(chat.errorMessage)
        XCTAssertTrue(chat.errorMessage?.contains("4") == true)
        XCTAssertTrue(deletedIDs.withLock { $0 }.isEmpty)

        // 3 existing + 1 net new (s3/existing_1 deduped against target branch, s3/new_ok.png deduped internally) = 4 <= 4 -> succeeds!
        let dedupeKeyResult = await chat.withdrawQueued(itemId: "inb_dedupe_key")
        XCTAssertEqual(dedupeKeyResult?.item, "inb_dedupe_key")
        XCTAssertEqual(deletedIDs.withLock { $0 }, ["inb_dedupe_key"])

        // Fill 4th slot so target branch is at 4/4; item matching existing upload by id adds 0 net new -> succeeds!
        let rawExisting4 = await chat.uploadFileAttachment(data: Data("4".utf8), filename: "4.txt", mimeType: "text/plain", ownerKey: "b1")
        _ = try XCTUnwrap(rawExisting4)
        XCTAssertEqual(chat.pendingFileUploads(forBranchId: "b1").count, 4)
        let dedupeIdResult = await chat.withdrawQueued(itemId: "inb_dedupe_id")
        XCTAssertEqual(dedupeIdResult?.item, "inb_dedupe_id")
        XCTAssertEqual(deletedIDs.withLock { $0 }, ["inb_dedupe_key", "inb_dedupe_id"])
    }

    @MainActor
    func testRemoteSSEInboxWithdrawnTombstonePreventsDelayedPostResurrectionAndRecaching() async throws {
        let host = "remote-wd-\(UUID().uuidString.prefix(8).lowercased()).test"
        let (postStarted, postCont) = AsyncStream<Void>.makeStream()
        let releasePost = DispatchSemaphore(value: 0)

        AsyncMockURLProtocol.register(host: host) { req in
            if let auth = Self.authBootstrapResponse(for: req) { return auth }
            if let read = Self.emptyBranchReadResponse(for: req, branches: ["b1"], includeInbox: true) { return read }
            if (req.httpMethod ?? "GET") == "POST" && req.url?.path == "/api/branches/b1/messages" {
                postCont.yield(()); postCont.finish()
                _ = releasePost.wait(timeout: .now() + 2)
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"b1","run":"r1","queued":true,"item":"inb_remote","key":"k_remote","seq":3,"deliver":"next_call","status":"queued"}"#.utf8))
            }
            return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
        }
        defer { releasePost.signal(); AsyncMockURLProtocol.unregister(host: host) }

        let (chat, _, defaults, cleanup) = try await makeChatStore(host: host, suitePrefix: "mochy.remote.wd")
        defer { cleanup() }
        let accountKey = try XCTUnwrap(chat.currentAccountKey)
        let storageKey = ChatSessionStore.queuedFilesStorageKey(for: accountKey)

        await chat.openBranch("b1")
        chat.isStreaming = true
        let doc = MessageAttachment(id: "f1", kind: "file", key: "s3/doc.pdf", mimeType: "application/pdf", filename: "doc.pdf", size: 64)

        let sendTask = Task { @MainActor in
            await chat.sendMessageDetailed(text: "queued remotely withdrawn", attachments: [doc], admitKey: "k_remote")
        }
        for await _ in postStarted { break }
        XCTAssertNotNil(chat.cachedQueuedFileAttachmentsByAdmitKey["k_remote"])

        // Remote device withdraws inb_remote via SSE BEFORE delayed POST response arrives.
        var reducer = AGUIStreamReducer()
        try reducer.apply(sseEvent: SSEEvent(
            event: "inbox_withdrawn",
            data: #"{"type":"CUSTOM","name":"inbox_withdrawn","value":[{"item":"inb_remote"}]}"#,
            id: "ev_wd_1"
        ))
        chat.applyReducerState(reducer)
        XCTAssertTrue(chat.isItemRecalled("inb_remote"))

        releasePost.signal()
        let result = await sendTask.value
        XCTAssertTrue(result.admitted)
        XCTAssertTrue(chat.inboxItems.isEmpty, "Delayed POST must not resurrect remotely withdrawn item")
        XCTAssertNil(chat.cachedQueuedFileAttachmentsByItemId["inb_remote"])
        XCTAssertNil(chat.cachedQueuedFileAttachmentsByAdmitKey["k_remote"])
        XCTAssertNil(defaults.data(forKey: storageKey))
    }

    // MARK: - Task 4: Unscoped Inbound Deferral SkipIds

    @MainActor
    func testUnscopedConfirmationItemRespectsSkipIdsWithoutDroppingDeferredItems() throws {
        let tempDir = FileManager.default.temporaryDirectory
            .appendingPathComponent("mochy-unscoped-skip-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: tempDir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: tempDir) }

        let store = InboundShareStore(baseDirectoryURL: tempDir)
        let baseDate = Date(timeIntervalSince1970: 1_760_200_000)
        for (idx, id) in ["u1", "u2", "u3"].enumerated() {
            try store.enqueue(SharedInboundItem(id: id, source: .shareExtension, text: "Unscoped \(id)", autoSend: true, createdAt: baseDate.addingTimeInterval(Double(idx)), boundAccountKey: nil))
        }
        XCTAssertEqual(store.nextUnscopedConfirmationItem()?.id, "u1")
        XCTAssertEqual(store.nextUnscopedConfirmationItem(preferredID: "u1", skipIds: ["u1"])?.id, "u2")
        XCTAssertEqual(store.nextUnscopedConfirmationItem(skipIds: ["u1", "u2"])?.id, "u3")
        XCTAssertNil(store.nextUnscopedConfirmationItem(skipIds: ["u1", "u2", "u3"]))
        XCTAssertEqual(store.pendingItems().map(\.id), ["u1", "u2", "u3"])

        try store.enqueue(SharedInboundItem(id: "b_other", source: .shareExtension, text: "Other account", autoSend: false, createdAt: baseDate.addingTimeInterval(10), boundAccountKey: "accB"))
        let queueStore = SharedInboundQueueStore(baseDirectoryURL: tempDir)
        XCTAssertTrue(store.hasPendingItems(forAccountKey: "accA", skipIds: ["u1", "u2"]))
        XCTAssertFalse(store.hasPendingItems(forAccountKey: "accA", skipIds: ["u1", "u2", "u3"]))
        XCTAssertTrue(store.hasPendingItems(forAccountKey: "accB", skipIds: ["u1", "u2", "u3"]))
        XCTAssertTrue(queueStore.hasPendingItems(forAccountKey: nil, skipIds: ["u1", "u2", "u3"]))
        XCTAssertFalse(queueStore.hasPendingItems(forAccountKey: nil, skipIds: ["u1", "u2", "u3", "b_other"]))
    }

    // MARK: - Task 5: Full-Tray Recall Closure, QuotedRef Dedupe & New-Draft Slot Budget

    @MainActor
    func testWithdrawQueuedDelegatesToCanFitClosureAndNewDraftRestoreRespectsAvailableSlots() async throws {
        let existing = [
            MessageAttachment(id: "ID-1", kind: "image", key: "s3/k1.png"),
            MessageAttachment(id: "id-2", kind: "image", quotedRef: "attachment:/n1/0"),
            MessageAttachment(id: "id-3", kind: "image", quotedRef: "attachment:/n1/0"), // internal quotedRef dup
            MessageAttachment(id: "id-4", kind: "image", key: "s3/new.png"),
            MessageAttachment(id: "id-5", kind: "image", key: "s3/new.png"), // internal key dup
            MessageAttachment(id: "id-6", kind: "image", quotedRef: "bad-ref"), // unrestorable
        ]
        let unique = ChatSessionStore.uniqueRestorableAttachments(
            existing,
            existingIds: ["id-1"],
            existingKeys: ["s3/already.png"],
            existingQuotedRefs: ["attachment:/n1/0"]
        )
        XCTAssertEqual(unique.map(\.id), ["id-4"])

        let host = "tray-closures-\(UUID().uuidString.prefix(8).lowercased()).test"
        let deletedIDs = Mutex<[String]>([])
        let uploadIdx = Mutex<Int>(0)
        let (postStarted, postCont) = AsyncStream<Void>.makeStream()
        let releasePost = DispatchSemaphore(value: 0)

        AsyncMockURLProtocol.register(host: host) { req in
            if let auth = Self.authBootstrapResponse(for: req) { return auth }
            if let read = Self.emptyBranchReadResponse(for: req, branches: ["b1"], includeInbox: true) { return read }
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("POST", "/api/files/presign-upload"): return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            case ("POST", "/api/files/upload"):
                let n = uploadIdx.withLock { $0 += 1; return $0 }
                return (makeHTTPResponse(url: req.url!), Data(#"{"s3_key":"s3/up_\#(n)","name":"u\#(n).txt","mime":"text/plain","size":4}"#.utf8))
            case ("DELETE", let p) where p.hasPrefix("/api/inbox/"):
                deletedIDs.withLock { $0.append(String(p.dropFirst("/api/inbox/".count))) }
                return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            case ("POST", "/api/trees"):
                postCont.yield(()); postCont.finish()
                _ = releasePost.wait(timeout: .now() + 2)
                return (makeHTTPResponse(url: req.url!, statusCode: 500), Data(#"{"error":"boom"}"#.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { releasePost.signal(); AsyncMockURLProtocol.unregister(host: host) }

        let (chat, _, _, cleanup) = try await makeChatStore(host: host, suitePrefix: "mochy.tray.closures")
        defer { cleanup() }
        await chat.openBranch("b1")

        let item = InboxQueuedItem(
            item: "inb_quote", branchId: "b1", seq: 1, text: "hello",
            images: [MessageAttachment(id: "q1", kind: "image", quotedRef: "attachment:/n9/0")]
        )
        chat.inboxItems = [item]

        var capturedBranch: String?
        var allowFit = false
        chat.canFitRestoredAttachments = { _, branchId in
            capturedBranch = branchId
            return allowFit
        }

        // Blocked by coordinator full-tray closure BEFORE DELETE even with 0 store pending uploads.
        let blocked = await chat.withdrawQueued(itemId: "inb_quote")
        XCTAssertNil(blocked)
        XCTAssertEqual(capturedBranch, "b1")
        XCTAssertTrue(deletedIDs.withLock { $0 }.isEmpty)

        // Allowed when coordinator closure approves fit.
        allowFit = true
        let allowed = await chat.withdrawQueued(itemId: "inb_quote")
        XCTAssertEqual(allowed?.item, "inb_quote")
        XCTAssertEqual(deletedIDs.withLock { $0 }, ["inb_quote"])

        // Detached new-draft failure restore respects availableNewDraftAttachmentSlots (e.g. 3 quoted/reserved -> 1 left).
        chat.openNewDraft()
        for i in 1...3 {
            let up = await chat.uploadFileAttachment(data: Data("\(i)".utf8), filename: "f\(i).txt", mimeType: "text/plain", ownerKey: ChatSessionStore.draftKeyNew)
            _ = try XCTUnwrap(up)
        }
        chat.availableNewDraftAttachmentSlots = { 1 }
        var restoredNotices: [String?] = []
        chat.onDetachedDraftRestored = { _, msg in restoredNotices.append(msg) }

        chat.draftText = "draft A"
        let sendTask = Task { @MainActor in await chat.sendMessageDetailed(text: "draft A") }
        for await _ in postStarted { break }
        chat.openNewDraft()
        releasePost.signal()
        let sendRes = await sendTask.value
        XCTAssertFalse(sendRes.admitted)
        XCTAssertEqual(chat.pendingFileUploads(forBranchId: nil).count, 1)
        XCTAssertTrue(restoredNotices.last??.contains("2 个附件未能恢复") == true)
    }

    // MARK: - Task 6: Late Queued POST wasRecalled, Non-Queuing Pre-Cache & Mutation-Seq Fence

    @MainActor
    func testLateQueuedPostWasRecalledNonQueuingPreCacheAndReconcileMutationSeqFence() async throws {
        let host = "fence-recalled-\(UUID().uuidString.prefix(8).lowercased()).test"
        let mode = Mutex<String>("late_recalled")
        let inboxBody = Mutex<String>(#"{"items":[]}"#)
        let gateInbox = Mutex<Bool>(false)
        let (postEntered, postCont) = AsyncStream<Void>.makeStream()
        let releasePost = DispatchSemaphore(value: 0)
        let (inboxEntered, inboxCont) = AsyncStream<Void>.makeStream()
        let releaseInbox = DispatchSemaphore(value: 0)

        AsyncMockURLProtocol.register(host: host) { req in
            if let auth = Self.authBootstrapResponse(for: req) { return auth }
            if let read = Self.emptyBranchReadResponse(for: req, branches: ["b1"], includeInbox: false) { return read }
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/branches/b1/inbox"):
                if gateInbox.withLock({ $0 }) {
                    gateInbox.withLock { $0 = false }
                    inboxCont.yield(()); inboxCont.finish()
                    _ = releaseInbox.wait(timeout: .now() + 2)
                }
                return (makeHTTPResponse(url: req.url!), Data(inboxBody.withLock({ $0 }).utf8))
            case ("DELETE", "/api/inbox/inb_late"): return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            case ("POST", "/api/branches/b1/messages"):
                switch mode.withLock({ $0 }) {
                case "late_recalled":
                    postCont.yield(()); postCont.finish()
                    _ = releasePost.wait(timeout: .now() + 2)
                    return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"b1","run":"r1","queued":true,"item":"inb_late","key":"k_late","seq":1,"deliver":"next_call","status":"queued"}"#.utf8))
                case "immediate_ok": return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"b1","run":"r2","queued":false}"#.utf8))
                case "definitive_400": return (makeHTTPResponse(url: req.url!, statusCode: 400), Data(#"{"error":"bad"}"#.utf8))
                case "auto_queue_lost": throw URLError(.networkConnectionLost)
                case "queued_fast": return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"b1","run":"r1","queued":true,"item":"inb_fast","key":"k_fast","seq":2,"deliver":"next_call","status":"queued"}"#.utf8))
                default: return (makeHTTPResponse(url: req.url!, statusCode: 500), Data())
                }
            default: return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer {
            releasePost.signal()
            releaseInbox.signal()
            AsyncMockURLProtocol.unregister(host: host)
        }

        let (chat, session, defaults, cleanup) = try await makeChatStore(host: host, suitePrefix: "mochy.fence.recalled")
        defer { cleanup() }
        let storageKey = ChatSessionStore.queuedFilesStorageKey(for: try XCTUnwrap(chat.currentAccountKey))
        let doc = MessageAttachment(id: "f1", kind: "file", key: "s3/spec.pdf", mimeType: "application/pdf", filename: "spec.pdf", size: 128)
        await chat.openBranch("b1")

        // 1. Late queued POST return reports wasRecalled == true when recalled before POST returns.
        chat.isStreaming = true
        let lateTask = Task { @MainActor in await chat.sendMessageDetailed(text: "late", attachments: [doc], admitKey: "k_late") }
        for await _ in postEntered { break }
        chat.inboxItems = [InboxQueuedItem(item: "inb_late", branchId: "b1", seq: 1, key: "k_late", text: "late", images: [doc])]
        let withdrawn = await chat.withdrawQueued(itemId: "inb_late")
        XCTAssertEqual(withdrawn?.item, "inb_late")
        releasePost.signal()
        let lateRes = await lateTask.value
        XCTAssertTrue(lateRes.admitted)
        XCTAssertTrue(lateRes.queued)
        XCTAssertTrue(lateRes.wasRecalled)

        // 2. Non-queuing (isStreaming == false) branch sends pre-cache files and clean up on queued == false or 400.
        chat.stopStream()
        XCTAssertFalse(chat.isStreaming)
        mode.withLock { $0 = "immediate_ok" }
        let immRes = await chat.sendMessageDetailed(text: "imm", attachments: [doc], admitKey: "k_imm")
        XCTAssertTrue(immRes.admitted)
        XCTAssertFalse(immRes.queued)
        XCTAssertFalse(immRes.wasRecalled)
        XCTAssertNil(chat.cachedQueuedFileAttachmentsByAdmitKey["k_imm"])
        XCTAssertNil(defaults.data(forKey: storageKey))

        chat.stopStream()
        mode.withLock { $0 = "definitive_400" }
        let badRes = await chat.sendMessageDetailed(text: "bad", attachments: [doc], admitKey: "k_bad400")
        XCTAssertFalse(badRes.admitted)
        XCTAssertNil(chat.cachedQueuedFileAttachmentsByAdmitKey["k_bad400"])

        // 3. Non-queuing branch send hitting ambiguous network loss retains persisted cache for cold-start auto-queue recovery.
        chat.stopStream()
        mode.withLock { $0 = "auto_queue_lost" }
        let lostRes = await chat.sendMessageDetailed(text: "autoq", attachments: [doc], admitKey: "k_autoq")
        XCTAssertFalse(lostRes.admitted)
        XCTAssertEqual(chat.cachedQueuedFileAttachmentsByAdmitKey["k_autoq"]?.map(\.key), ["s3/spec.pdf"])
        XCTAssertNotNil(defaults.data(forKey: storageKey))

        inboxBody.withLock {
            $0 = #"{"items":[{"item":"inb_autoq","branch":"b1","seq":1,"deliver":"next_call","status":"queued","key":"k_autoq","message":{"text":"autoq"}}]}"#
        }
        let coldChat = ChatSessionStore(session: session, userDefaults: defaults)
        await coldChat.openBranch("b1")
        XCTAssertEqual(coldChat.inboxItems.first(where: { $0.item == "inb_autoq" })?.images.map(\.key), ["s3/spec.pdf"])

        // 4. Stale reconcileBranch (captured fetchStartCacheSeq before write) must NOT absence-prune newer entry;
        //    explicit settled status still prunes unconditionally.
        inboxBody.withLock { $0 = #"{"items":[]}"# }
        gateInbox.withLock { $0 = true }
        let staleReconcile = Task { @MainActor in
            await coldChat.reconcileBranch(branchId: "b1", expectedGen: coldChat.openGeneration)
        }
        for await _ in inboxEntered { break }

        coldChat.isStreaming = true
        mode.withLock { $0 = "queued_fast" }
        let fastRes = await coldChat.sendMessageDetailed(text: "fast", attachments: [doc], admitKey: "k_fast")
        XCTAssertTrue(fastRes.admitted && fastRes.queued && !fastRes.wasRecalled)
        XCTAssertEqual(coldChat.cachedQueuedFileAttachmentsByAdmitKey["k_fast"]?.map(\.key), ["s3/spec.pdf"])

        releaseInbox.signal()
        await staleReconcile.value
        // Older k_autoq (mutationSeq <= fetchStartCacheSeq) pruned by empty snapshot, while newer k_fast survives!
        XCTAssertEqual(coldChat.inboxItems.map(\.item), ["inb_fast"])
        XCTAssertNil(coldChat.cachedQueuedFileAttachmentsByAdmitKey["k_autoq"])
        XCTAssertEqual(coldChat.cachedQueuedFileAttachmentsByAdmitKey["k_fast"]?.map(\.key), ["s3/spec.pdf"])

        // Explicit settled status in fetchedInbox prunes unconditionally.
        inboxBody.withLock {
            $0 = #"{"items":[{"item":"inb_fast","branch":"b1","seq":2,"deliver":"next_call","status":"delivered","key":"k_fast","message":{"text":"fast"}}]}"#
        }
        await coldChat.reconcileBranch(branchId: "b1", expectedGen: coldChat.openGeneration)
        XCTAssertNil(coldChat.cachedQueuedFileAttachmentsByAdmitKey["k_fast"])
        XCTAssertNil(defaults.data(forKey: storageKey))
    }

    // MARK: - Per-Branch Recall Serialization & Ambiguous Timeout Withdraw Dedupe

    @MainActor
    func testPerBranchRecallSerializationAndWithdrawTextDedupe() async throws {
        let host = "recall-ser-\(UUID().uuidString.prefix(8).lowercased()).test"
        let deletedIDs = Mutex<[String]>([])
        let (delEntered, delCont) = AsyncStream<Void>.makeStream()
        let releaseDel = DispatchSemaphore(value: 0)
        AsyncMockURLProtocol.register(host: host) { req in
            if let auth = Self.authBootstrapResponse(for: req) { return auth }
            if let read = Self.emptyBranchReadResponse(for: req, branches: ["b1"], includeInbox: true) { return read }
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("POST", "/api/branches/b1/messages"): throw URLError(.timedOut)
            case ("DELETE", let p) where p.hasPrefix("/api/inbox/"):
                let id = String(p.dropFirst("/api/inbox/".count))
                deletedIDs.withLock { $0.append(id) }
                if id == "inb_a" { delCont.yield(()); delCont.finish(); _ = releaseDel.wait(timeout: .now() + 2) }
                return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            default: return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { releaseDel.signal(); AsyncMockURLProtocol.unregister(host: host) }

        let (chat, _, _, cleanup) = try await makeChatStore(host: host, suitePrefix: "mochy.recall.ser")
        defer { cleanup() }
        await chat.openBranch("b1")
        let img1 = MessageAttachment(id: "i1", kind: "image", key: "s3/1.png")
        let img2 = MessageAttachment(id: "i2", kind: "image", key: "s3/2.png")
        chat.inboxItems = [
            InboxQueuedItem(item: "inb_a", branchId: "b1", seq: 1, text: "first", images: [img1]),
            InboxQueuedItem(item: "inb_b", branchId: "b1", seq: 2, text: "second", images: [img2]),
        ]
        var fitChecks = 0
        chat.canFitRestoredAttachments = { _, _ in fitChecks += 1; return fitChecks == 1 }

        let recallA = Task { @MainActor in await chat.withdrawQueued(itemId: "inb_a") }
        for await _ in delEntered { break }
        XCTAssertEqual(chat.recallingBranchKeys, ["b1"])
        let recallB = await chat.withdrawQueued(itemId: "inb_b")
        XCTAssertNil(recallB, "Concurrent recall on same branch must be serialized before capacity check")
        XCTAssertEqual(fitChecks, 1)
        XCTAssertEqual(deletedIDs.withLock { $0 }, ["inb_a"])

        releaseDel.signal()
        let recalledA = await recallA.value; XCTAssertEqual(recalledA?.item, "inb_a")
        XCTAssertTrue(chat.recallingBranchKeys.isEmpty)

        // Ambiguous timeout leaves draft text intact; recalling the queued item must not duplicate "T\nT".
        chat.draftText = "hello timeout"
        let timedOut = await chat.sendMessageDetailed(text: "hello timeout", admitKey: "k_to_dup")
        XCTAssertFalse(timedOut.admitted)
        XCTAssertFalse(chat.lastSendWasDefinitiveRejection)
        chat.inboxItems = [InboxQueuedItem(item: "inb_dup", branchId: "b1", seq: 3, key: "k_to_dup", text: "hello timeout")]
        chat.canFitRestoredAttachments = { _, _ in true }
        let recalledDup = await chat.withdrawQueued(itemId: "inb_dup"); XCTAssertEqual(recalledDup?.item, "inb_dup")
        XCTAssertEqual(chat.draftText, "hello timeout")

        // clearForLogout clears recallingBranchKeys.
        _ = chat.beginRecall(itemId: "inb_x", branchKey: "b1")
        XCTAssertEqual(chat.recallingBranchKeys, ["b1"])
        chat.clearForLogout()
        XCTAssertTrue(chat.recallingBranchKeys.isEmpty)
    }

    // MARK: - Auto-Queued Cleanup, Terminal Status Guard & Ambiguous Retry Key Reuse

    @MainActor
    func testAutoQueuedCleanupTerminalStatusGuardAndAmbiguousRetryKey() async throws {
        let host = "autoq-retry-\(UUID().uuidString.prefix(8).lowercased()).test"
        let branchMode = Mutex<String>("autoq")
        let treeMode = Mutex<String>("timeout")
        let inboxResp = Mutex<String>(#"{"items":[]}"#)
        let capturedTreeKeys = Mutex<[String]>([])
        let (gatedEntered, gatedCont) = AsyncStream<Void>.makeStream()
        let releaseGated = DispatchSemaphore(value: 0)
        AsyncMockURLProtocol.register(host: host) { req in
            if let auth = Self.authBootstrapResponse(for: req) { return auth }
            if let read = Self.emptyBranchReadResponse(for: req, branches: ["b1"], includeInbox: false) { return read }
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/branches/b1/inbox"): return (makeHTTPResponse(url: req.url!), Data(inboxResp.withLock({ $0 }).utf8))
            case ("DELETE", "/api/inbox/inb_pre"): return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            case ("POST", "/api/branches/b1/messages"):
                switch branchMode.withLock({ $0 }) {
                case "autoq": return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"b1","queued":true,"item":"inb_aq","key":"k_aq","seq":1,"status":"queued"}"#.utf8))
                case "gated_autoq":
                    gatedCont.yield(()); gatedCont.finish(); _ = releaseGated.wait(timeout: .now() + 2)
                    return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"b1","queued":true,"item":"inb_pre","key":"k_pre","seq":2,"status":"queued"}"#.utf8))
                default: return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"b1","queued":true,"item":"inb_deliv","key":"k_deliv","seq":3,"status":"delivered"}"#.utf8))
                }
            case ("POST", "/api/trees"):
                if let body = Self.readRequestBody(req), let json = try? JSONSerialization.jsonObject(with: body) as? [String: Any], let key = json["key"] as? String {
                    capturedTreeKeys.withLock { $0.append(key) }
                }
                switch treeMode.withLock({ $0 }) {
                case "timeout": throw URLError(.timedOut)
                case "400": return (makeHTTPResponse(url: req.url!, statusCode: 400), Data(#"{"error":"invalid"}"#.utf8))
                default: return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t2","branch":"b2","run":"r2","queued":false}"#.utf8))
                }
            default: return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { releaseGated.signal(); AsyncMockURLProtocol.unregister(host: host) }

        let (chat, _, _, cleanup) = try await makeChatStore(host: host, suitePrefix: "mochy.autoq.retry")
        defer { cleanup() }
        await chat.openBranch("b1")

        // 1. Server auto-queues idle send (!queuing && admitted.queued): optimistic message & streaming cleared.
        let aq = await chat.sendMessageDetailed(text: "autoq", admitKey: "k_aq")
        XCTAssertTrue(aq.admitted && aq.queued)
        XCTAssertTrue(chat.messages.isEmpty)
        XCTAssertFalse(chat.isStreaming)
        XCTAssertNil(chat.activeAdmitKey)
        XCTAssertEqual(chat.inboxItems.map(\.item), ["inb_aq"])

        // 2. Idle branch send recalled before POST settles does not duplicate draft text.
        chat.draftText = "pre_recall"
        branchMode.withLock { $0 = "gated_autoq" }
        let preTask = Task { @MainActor in await chat.sendMessageDetailed(text: "pre_recall", admitKey: "k_pre") }
        for await _ in gatedEntered { break }
        chat.inboxItems = [InboxQueuedItem(item: "inb_pre", branchId: "b1", seq: 2, key: "k_pre", text: "pre_recall")]
        let recalledPre = await chat.withdrawQueued(itemId: "inb_pre"); XCTAssertEqual(recalledPre?.item, "inb_pre")
        XCTAssertEqual(chat.draftText, "pre_recall")
        releaseGated.signal()
        let preRes = await preTask.value
        XCTAssertTrue(preRes.admitted && preRes.queued && preRes.wasRecalled)
        XCTAssertTrue(chat.messages.isEmpty && !chat.isStreaming)

        // 3. Terminal status != "queued" is neither appended nor cached, and preservePendingInbox skips it.
        let doc = MessageAttachment(id: "f1", kind: "file", key: "s3/t.pdf", mimeType: "application/pdf", filename: "t.pdf", size: 8)
        branchMode.withLock { $0 = "delivered" }
        let deliv = await chat.sendMessageDetailed(text: "done", attachments: [doc], admitKey: "k_deliv")
        XCTAssertTrue(deliv.admitted && deliv.queued)
        XCTAssertFalse(chat.inboxItems.contains(where: { $0.item == "inb_deliv" }))
        XCTAssertNil(chat.cachedQueuedFileAttachmentsByAdmitKey["k_deliv"])

        chat.inboxItems = [InboxQueuedItem(item: "inb_settled", branchId: "b1", seq: 9, key: "k_settled", text: "old")]
        inboxResp.withLock { $0 = #"{"items":[{"item":"inb_settled","branch":"b1","seq":9,"status":"delivered","key":"k_settled"}]}"# }
        await chat.reconcileBranch(branchId: "b1", expectedGen: chat.openGeneration, preservePendingInbox: true)
        XCTAssertTrue(chat.inboxItems.isEmpty)

        // 4. Ambiguous failure on NEW draft caches admitKey; unchanged retry reuses it; edit or 400 invalidates it.
        chat.openNewDraft()
        chat.draftText = "tree_once"
        treeMode.withLock { $0 = "timeout" }
        let t1 = await chat.sendMessageDetailed(text: "tree_once"); XCTAssertFalse(t1.admitted)
        XCTAssertFalse(chat.lastSendWasDefinitiveRejection)
        let t2 = await chat.sendMessageDetailed(text: "tree_once"); XCTAssertFalse(t2.admitted)
        chat.draftText = "tree_edited"
        treeMode.withLock { $0 = "400" }
        let t3 = await chat.sendMessageDetailed(text: "tree_edited"); XCTAssertFalse(t3.admitted)
        XCTAssertTrue(chat.lastSendWasDefinitiveRejection)
        treeMode.withLock { $0 = "ok" }
        let t4 = await chat.sendMessageDetailed(text: "tree_edited"); XCTAssertTrue(t4.admitted)
        let keys = capturedTreeKeys.withLock { $0 }
        XCTAssertEqual(keys.count, 4)
        XCTAssertEqual(keys[0], keys[1], "Unchanged NEW draft retry after timeout must reuse admitKey")
        XCTAssertNotEqual(keys[1], keys[2], "Edited draft must generate fresh admitKey")
        XCTAssertNotEqual(keys[2], keys[3], "Definitive 4xx rejection must not reuse admitKey")
    }

    // MARK: - Helpers

    private static func emptyBranchReadResponse(for req: URLRequest, branches: Set<String>, includeInbox: Bool) -> (HTTPURLResponse, Data)? {
        guard (req.httpMethod ?? "GET") == "GET", let path = req.url?.path else { return nil }
        for b in branches {
            if path == "/api/branches/\(b)/messages" { return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","messages":[]}"#.utf8)) }
            if path == "/api/branches/\(b)/questions" { return (makeHTTPResponse(url: req.url!), Data(#"{"questions":[]}"#.utf8)) }
            if includeInbox && path == "/api/branches/\(b)/inbox" { return (makeHTTPResponse(url: req.url!), Data(#"{"items":[]}"#.utf8)) }
        }
        return nil
    }

    private static func readRequestBody(_ req: URLRequest) -> Data? {
        if let body = req.httpBody { return body }
        guard let stream = req.httpBodyStream else { return nil }
        stream.open(); defer { stream.close() }
        var out = Data(); var buf = [UInt8](repeating: 0, count: 4096)
        while case let n = stream.read(&buf, maxLength: 4096), n > 0 { out.append(buf, count: n) }
        return out
    }

    private static func authBootstrapResponse(for req: URLRequest) -> (HTTPURLResponse, Data)? {
        switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
        case ("GET", "/api/capabilities"): return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin","sandboxes":[]}"#.utf8))
        case ("GET", "/api/auth/userinfo"): return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","email":"u@test","email_verified":true,"name":"User","is_admin":false}"#.utf8))
        default: return nil
        }
    }

    @MainActor
    private func makeChatStore(host: String, suitePrefix: String) async throws -> (ChatSessionStore, AppSessionStore, UserDefaults, () -> Void) {
        let authSuite = "mochy.auth.\(UUID().uuidString)"
        let authDefaults = UserDefaults(suiteName: authSuite)!
        let session = AppSessionStore(
            credentialStore: InMemoryCredentialStore(),
            userDefaults: authDefaults,
            apiSession: APISession(urlSession: AsyncMockURLProtocol.makeSession()),
            storageKeyPrefix: "test"
        )
        try await session.signInWithToken(origin: URL(string: "https://\(host)")!, token: "tok_test")

        let suiteName = "\(suitePrefix).\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        let chat = ChatSessionStore(session: session, userDefaults: defaults)
        return (chat, session, defaults, {
            defaults.removePersistentDomain(forName: suiteName)
            authDefaults.removePersistentDomain(forName: authSuite)
        })
    }
}
