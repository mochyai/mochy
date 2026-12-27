import Foundation
import Synchronization
import XCTest
@testable import MochyCore

final class ChatSessionDraftAndUploadTests: XCTestCase {
    @MainActor
    func testAppendDraftTextTargetsBranchWithoutClobberingActiveDraft() async throws {
        let host = "draft-\(UUID().uuidString.prefix(8)).test"
        MockURLProtocol.register(host: host) { req in
            Self.authBootstrapResponse(for: req)
                ?? Self.emptyBranchResponse(for: req, branches: ["b1", "b2"])
                ?? (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
        }
        defer { MockURLProtocol.unregister(host: host) }

        let (chat, cleanup) = try await makeChatStore(host: host, suitePrefix: "mochy.chat.draft")
        defer { cleanup() }
        await chat.openBranch("b1")
        XCTAssertEqual(chat.loadedBranchId, "b1")
        chat.draftText = "active branch draft"

        chat.appendDraftText("quoted into b2", forBranchId: "b2")
        XCTAssertEqual(chat.draftText, "active branch draft")
        chat.appendDraftText("second quote", forBranchId: "b2")
        chat.appendDraftText("second quote", forBranchId: "b2")
        chat.appendDraftText("new draft line", forBranchId: nil)

        await chat.openBranch("b2")
        XCTAssertEqual(chat.loadedBranchId, "b2")
        XCTAssertEqual(chat.draftText, "quoted into b2\n\nsecond quote")

        chat.openNewDraft()
        XCTAssertNil(chat.loadedBranchId)
        XCTAssertEqual(chat.draftText, "new draft line")
    }

    @MainActor
    func testSendMessageWithClearComposerDraftFalsePreservesExistingDraftAndRestoresOnFailure() async throws {
        let host = "autosend-\(UUID().uuidString.prefix(8)).test"
        let shouldFail = Mutex<Bool>(false)
        MockURLProtocol.register(host: host) { req in
            if let r = Self.authBootstrapResponse(for: req) ?? Self.emptyBranchResponse(for: req, branches: ["b1"]) { return r }
            if (req.httpMethod ?? "GET") == "POST" && req.url?.path == "/api/branches/b1/messages" {
                if shouldFail.withLock({ $0 }) { return (makeHTTPResponse(url: req.url!, statusCode: 500), Data(#"{"error":"server busy"}"#.utf8)) }
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"b1","run":"r1","queued":true,"item":"inb1","seq":1,"deliver":"next_call","status":"queued"}"#.utf8))
            }
            return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
        }
        defer { MockURLProtocol.unregister(host: host) }

        let (chat, cleanup) = try await makeChatStore(host: host, suitePrefix: "mochy.chat.autosend")
        defer { cleanup() }
        await chat.openBranch("b1")
        chat.draftText = "my unfinished reply"

        await chat.sendMessage(text: "shared auto-send", clearComposerDraft: false)
        XCTAssertEqual(chat.draftText, "my unfinished reply")

        shouldFail.withLock { $0 = true }
        await chat.sendMessage(text: "failed inbound send", clearComposerDraft: false)
        XCTAssertEqual(chat.draftText, "my unfinished reply\n\nfailed inbound send")
    }

    @MainActor
    func testPendingFileUploadsRetryRemoveAndCombinedMaxAttachmentsLimit() async throws {
        let host = "uploads-\(UUID().uuidString.prefix(8)).test"
        let uploadAttempt = Mutex<Int>(0)
        MockURLProtocol.register(host: host) { req in
            if let auth = Self.authBootstrapResponse(for: req) { return auth }
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("POST", "/api/files/presign-upload"): return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            case ("POST", "/api/files/upload"):
                let count = uploadAttempt.withLock { $0 += 1; return $0 }
                if count == 1 { return (makeHTTPResponse(url: req.url!, statusCode: 500), Data(#"{"error":"temporary failure"}"#.utf8)) }
                return (makeHTTPResponse(url: req.url!), Data(#"{"s3_key":"s3/obj-\#(count)","name":"item-\#(count)","mime":"application/octet-stream","size":8}"#.utf8))
            default: return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let (chat, cleanup) = try await makeChatStore(host: host, suitePrefix: "mochy.chat.uploads")
        defer { cleanup() }
        let pngHeader = Data([0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A])
        let txtBytes = Data("hello!".utf8)

        let failedResult = await chat.uploadFileAttachment(data: txtBytes, filename: "notes.txt", mimeType: "text/plain")
        XCTAssertNil(failedResult)
        XCTAssertEqual(chat.pendingFileUploads.count, 1)
        let fileID = try XCTUnwrap(chat.pendingFileUploads.first?.id)
        if case .failed = chat.pendingFileUploads[0].status {} else { XCTFail("Expected failed status on initial upload") }
        XCTAssertNil(chat.pendingFileUploads[0].toMessageAttachment())

        let retried = await chat.retryPendingFileUpload(id: fileID)
        XCTAssertEqual(retried?.kind, "file")
        XCTAssertEqual(retried?.key, "s3/obj-2")
        XCTAssertEqual(chat.pendingFileUploads[0].s3Key, "s3/obj-2")
        XCTAssertEqual(chat.pendingFileUploads[0].toMessageAttachment()?.key, "s3/obj-2")

        let img1 = await chat.uploadAttachment(data: pngHeader, filename: "one.png", mimeType: "image/png")
        let img2 = await chat.uploadAttachment(data: pngHeader, filename: "two.png", mimeType: "image/png")
        let file2 = await chat.uploadFileAttachment(data: txtBytes, filename: "spec.md", mimeType: "text/markdown")
        XCTAssertNotNil(img1); XCTAssertNotNil(img2); XCTAssertNotNil(file2)
        XCTAssertEqual(chat.totalPendingAttachmentsCount, ChatSessionStore.maxAttachments)

        let overflowImage = await chat.uploadAttachment(data: pngHeader, filename: "three.png", mimeType: "image/png")
        let overflowFile = await chat.uploadFileAttachment(data: txtBytes, filename: "extra.pdf", mimeType: "application/pdf")
        XCTAssertNil(overflowImage); XCTAssertNil(overflowFile)
        XCTAssertEqual(chat.totalPendingAttachmentsCount, ChatSessionStore.maxAttachments)

        chat.removePendingFileUpload(id: fileID)
        XCTAssertEqual(chat.totalPendingAttachmentsCount, ChatSessionStore.maxAttachments - 1)
        let afterRemoval = await chat.uploadFileAttachment(data: txtBytes, filename: "extra.pdf", mimeType: "application/pdf")
        XCTAssertNotNil(afterRemoval)
        XCTAssertEqual(chat.totalPendingAttachmentsCount, ChatSessionStore.maxAttachments)
    }

    @MainActor
    func testCanceledOpenBranchLeavesReconciledBranchUnsetAndRetriesCleanly() async throws {
        let host = "reconcile-\(UUID().uuidString.prefix(8)).test"
        let fetchCount = Mutex<Int>(0)
        let (startedStream, startedCont) = AsyncStream<Void>.makeStream()
        let releaseFirstFetch = DispatchSemaphore(value: 0)

        MockURLProtocol.register(host: host) { req in
            if let auth = Self.authBootstrapResponse(for: req) { return auth }
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/branches/b1/messages"):
                let attempt = fetchCount.withLock { $0 += 1; return $0 }
                if attempt == 1 { startedCont.yield(()); startedCont.finish(); _ = releaseFirstFetch.wait(timeout: .now() + 2) }
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree_id":"t1","branch_id":"b1","messages":[{"no":1,"parent_no":0,"branch_id":"b1","created_at":"2026-01-01T00:00:00Z","node":{"id":"n1","role":"user","parts":[{"t":"text","text":"hello"}]}}]}"#.utf8))
            case ("GET", "/api/branches/b1/questions"): return (makeHTTPResponse(url: req.url!), Data(#"{"questions":[]}"#.utf8))
            case ("GET", "/api/branches/b1/inbox"): return (makeHTTPResponse(url: req.url!), Data(#"{"items":[]}"#.utf8))
            default: return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { releaseFirstFetch.signal(); MockURLProtocol.unregister(host: host) }

        let (chat, cleanup) = try await makeChatStore(host: host, suitePrefix: "mochy.chat.reconcile")
        defer { cleanup() }
        let firstTask = Task { @MainActor in await chat.openBranch("b1") }
        for await _ in startedStream { break }
        firstTask.cancel()
        releaseFirstFetch.signal()
        await firstTask.value

        XCTAssertNil(chat.reconciledBranchId)
        XCTAssertFalse(chat.isBranchReconciled("b1"))
        XCTAssertNil(chat.loadedBranchId)

        await chat.openBranch("b1")
        XCTAssertEqual(chat.reconciledBranchId, "b1")
        XCTAssertTrue(chat.isBranchReconciled("b1"))
        XCTAssertEqual(chat.loadedBranchId, "b1")
        XCTAssertEqual(chat.messages.count, 1)
    }

    @MainActor
    func testInFlightSubmissionTracksBranchAndBlocksDuplicateSnapshotSend() async throws {
        let host = "admit-\(UUID().uuidString.prefix(8)).test"
        let sendCalls = Mutex<Int>(0)
        let (enteredStream, enteredCont) = AsyncStream<Void>.makeStream()
        let releaseFirstSend = DispatchSemaphore(value: 0)

        MockURLProtocol.register(host: host) { req in
            if let r = Self.authBootstrapResponse(for: req) ?? Self.emptyBranchResponse(for: req, branches: ["b1"]) { return r }
            if (req.httpMethod ?? "GET") == "POST" && req.url?.path == "/api/branches/b1/messages" {
                let count = sendCalls.withLock { $0 += 1; return $0 }
                if count == 1 { enteredCont.yield(()); enteredCont.finish(); _ = releaseFirstSend.wait(timeout: .now() + 2) }
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"b1","run":"r1","queued":true,"item":"inb-\#(count)","seq":\#(count),"deliver":"next_call","status":"queued"}"#.utf8))
            }
            return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
        }
        defer { releaseFirstSend.signal(); MockURLProtocol.unregister(host: host) }

        let (chat, cleanup) = try await makeChatStore(host: host, suitePrefix: "mochy.chat.admit")
        defer { cleanup() }
        await chat.openBranch("b1")
        chat.draftText = "same message"

        let firstSend = Task { @MainActor in await chat.sendMessage(text: "same message") }
        for await _ in enteredStream { break }
        XCTAssertTrue(chat.isSubmittingBranch(branchId: "b1"))
        XCTAssertTrue(chat.isSubmittingCurrentDraft(forBranchId: "b1"))
        XCTAssertFalse(chat.isSubmittingBranch(branchId: "b2"))

        let duplicateResult = await chat.sendMessage(text: "same message")
        XCTAssertFalse(duplicateResult)

        chat.draftText = "edited follow-up"
        XCTAssertFalse(chat.isSubmittingCurrentDraft(forBranchId: "b1"))

        releaseFirstSend.signal()
        let firstResult = await firstSend.value
        XCTAssertTrue(firstResult)
        XCTAssertFalse(chat.isSubmittingBranch(branchId: "b1"))
        XCTAssertEqual(sendCalls.withLock { $0 }, 1)
    }

    @MainActor
    func testPendingUploadsIsolateByOwnerKeyAndTransferOnDraftAdoption() async throws {
        let host = "owner-\(UUID().uuidString.prefix(8)).test"
        MockURLProtocol.register(host: host) { req in
            Self.authBootstrapResponse(for: req) ?? Self.fileUploadResponse(for: req, key: "s3/key-1")
                ?? (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
        }
        defer { MockURLProtocol.unregister(host: host) }

        let (chat, cleanup) = try await makeChatStore(host: host, suitePrefix: "mochy.chat.owner")
        defer { cleanup() }
        _ = try await uploadFile(on: chat, name: "a.txt", ownerKey: ChatSessionStore.draftKeyNew)
        XCTAssertEqual(chat.pendingFileUploads(forBranchId: nil).count, 1)
        XCTAssertEqual(chat.pendingFileUploads(forBranchId: "b2").count, 0)

        chat.transferPendingAttachmentOwnership(from: ChatSessionStore.draftKeyNew, to: "b1")
        XCTAssertEqual(chat.pendingFileUploads(forBranchId: nil).count, 0)
        XCTAssertEqual(chat.pendingFileUploads(forBranchId: "b1").count, 1)
        XCTAssertEqual(chat.pendingFileUploads(forBranchId: "b2").count, 0)
    }

    @MainActor
    func testNewDraftEpochProtectsFreshDraftFromLateSendResponseAndRestoreDraftOnFailureFalse() async throws {
        let host = "draft-epoch-\(UUID().uuidString.prefix(8).lowercased()).test"
        let (sendEnteredStream, sendEnteredCont) = AsyncStream<Void>.makeStream()
        let releaseSend = DispatchSemaphore(value: 0)
        let shouldFailBranchSend = Mutex<Bool>(false)

        MockURLProtocol.register(host: host) { req in
            if let r = Self.authBootstrapResponse(for: req)
                ?? Self.fileUploadResponse(for: req, key: "s3/ephemeral-file")
                ?? Self.emptyBranchResponse(for: req, branches: ["b_old"]) { return r }
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("POST", "/api/trees"):
                sendEnteredCont.yield(()); sendEnteredCont.finish(); _ = releaseSend.wait(timeout: .now() + 2)
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t_old","branch":"b_old","run":"r1","queued":true,"item":"inb1","seq":1,"deliver":"next_call","status":"queued"}"#.utf8))
            case ("POST", "/api/branches/b_old/messages"):
                if shouldFailBranchSend.withLock({ $0 }) { return (makeHTTPResponse(url: req.url!, statusCode: 503), Data(#"{"error":"unavailable"}"#.utf8)) }
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t_old","branch":"b_old","run":"r2","queued":true}"#.utf8))
            default: return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { releaseSend.signal(); MockURLProtocol.unregister(host: host) }

        let (chat, cleanup) = try await makeChatStore(host: host, suitePrefix: "mochy.chat.epoch")
        defer { cleanup() }
        var detachedKeys: [String] = []
        var releasedKeys: [String] = []
        chat.onNewDraftDetachedForInFlight = { detachedKeys.append($0) }
        chat.onDraftSlotReleased = { releasedKeys.append($0) }
        chat.draftText = "first draft prompt"
        let firstUpload = try await uploadFile(on: chat, name: "old.txt", ownerKey: ChatSessionStore.draftKeyNew)
        let epochBefore = chat.newDraftEpoch

        let sendTask = Task { @MainActor in await chat.sendMessageDetailed(text: "first draft prompt", attachments: [firstUpload]) }
        for await _ in sendEnteredStream { break }

        chat.isLoadingHistory = true
        chat.openNewDraft()
        XCTAssertFalse(chat.isLoadingHistory)
        XCTAssertEqual(chat.newDraftEpoch, epochBefore + 1)
        XCTAssertEqual(detachedKeys.count, 1)
        let ephemeralKey = try XCTUnwrap(detachedKeys.first)
        XCTAssertEqual(chat.draftText, "")
        XCTAssertFalse(chat.isSubmittingBranch(branchId: nil))
        XCTAssertTrue(chat.pendingFileUploads(forBranchId: nil).isEmpty)

        chat.draftText = "brand new conversation text"
        let secondUpload = try await uploadFile(on: chat, name: "new.txt", ownerKey: ChatSessionStore.draftKeyNew)

        releaseSend.signal()
        let result = await sendTask.value
        XCTAssertTrue(result.admitted)
        XCTAssertFalse(result.appliedToCurrentView)
        XCTAssertNil(chat.activeBranchId)
        XCTAssertEqual(chat.draftText, "brand new conversation text")
        XCTAssertEqual(chat.pendingFileUploads(forBranchId: nil).map(\.id.uuidString), [secondUpload.id])
        XCTAssertTrue(chat.pendingFileUploads(forBranchId: ephemeralKey).isEmpty)
        XCTAssertEqual(releasedKeys, [ephemeralKey])

        await chat.openBranch("b_old")
        XCTAssertEqual(chat.draftText, "")

        chat.draftText = "composer text"
        shouldFailBranchSend.withLock { $0 = true }
        let failedAuto = await chat.sendMessageDetailed(text: "inbound auto-send payload", clearComposerDraft: false, restoreDraftOnFailure: false)
        XCTAssertFalse(failedAuto.admitted)
        XCTAssertEqual(chat.draftText, "composer text")
    }

    @MainActor
    func testForkFromRootSendsFromRootTrueAndOmitsFromField() async throws {
        let host = "fork-root-\(UUID().uuidString.prefix(8).lowercased()).test"
        let capturedBody = Mutex<Data?>(nil)

        MockURLProtocol.register(host: host) { req in
            if let auth = Self.authBootstrapResponse(for: req) { return auth }
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/branches/b1/messages"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree_id":"t_root","branch_id":"b1","messages":[{"no":1,"parent_no":0,"branch_id":"b1","created_at":"2026-01-01T00:00:00Z","node":{"id":"n1","role":"user","parts":[{"t":"text","text":"original first"}]}}]}"#.utf8))
            case ("GET", "/api/branches/b1/questions"), ("GET", "/api/branches/b_root_fork/questions"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"questions":[]}"#.utf8))
            case ("GET", "/api/branches/b1/inbox"), ("GET", "/api/branches/b_root_fork/inbox"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"items":[]}"#.utf8))
            case ("POST", "/api/trees/t_root/fork"):
                capturedBody.withLock { $0 = req.httpBody ?? Self.readStream(req.httpBodyStream) }
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t_root","branch":"b_root_fork","run":"r_fork","queued":false}"#.utf8))
            case ("GET", "/api/branches/b_root_fork/messages"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree_id":"t_root","branch_id":"b_root_fork","messages":[]}"#.utf8))
            default: return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let (chat, cleanup) = try await makeChatStore(host: host, suitePrefix: "mochy.chat.forkroot")
        defer { cleanup() }
        await chat.openBranch("b1")
        XCTAssertEqual(chat.activeTreeId, "t_root")

        let ok = await chat.forkAndSend(fromRoot: true, text: "edited first prompt")
        XCTAssertTrue(ok)
        XCTAssertEqual(chat.activeBranchId, "b_root_fork")
        XCTAssertEqual(chat.messages.map(\.content), ["edited first prompt"])

        let raw = try XCTUnwrap(capturedBody.withLock { $0 })
        let json = try XCTUnwrap(JSONSerialization.jsonObject(with: raw) as? [String: Any])
        XCTAssertEqual(json["from_root"] as? Bool, true)
        XCTAssertNil(json["from"])
        XCTAssertNil(json["from_no"])
    }

    @MainActor
    func testQueuedTurnImageRecallChecksRestorabilityRestoresItemAndTogglesDelivery() async throws {
        let host = "inbox-recall-\(UUID().uuidString.prefix(8).lowercased()).test"
        let deletedIDs = Mutex<[String]>([])
        let patchedDeliveries = Mutex<[String]>([])

        MockURLProtocol.register(host: host) { req in
            if let auth = Self.authBootstrapResponse(for: req) { return auth }
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/branches/b1/messages"): return (makeHTTPResponse(url: req.url!), Data(#"{"tree_id":"t1","branch_id":"b1","messages":[]}"#.utf8))
            case ("GET", "/api/branches/b1/questions"): return (makeHTTPResponse(url: req.url!), Data(#"{"questions":[]}"#.utf8))
            case ("GET", "/api/branches/b1/inbox"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"items":[{"item":"inb_good","branch":"b1","seq":1,"deliver":"next_call","status":"queued","message":{"text":"recalled turn","images":[{"key":"s3/img1.png","mime_type":"image/png"}]}},{"item":"inb_bad","branch":"b1","seq":2,"deliver":"next_call","status":"queued","message":{"text":"broken attachment","images":[{"mime_type":"image/png"}]}}]}"#.utf8))
            case ("PATCH", "/api/inbox/inb_good/delivery"):
                let data = req.httpBody ?? Self.readStream(req.httpBodyStream) ?? Data()
                if let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any], let deliver = obj["deliver"] as? String {
                    patchedDeliveries.withLock { $0.append(deliver) }
                }
                return (makeHTTPResponse(url: req.url!), Data(#"{"ok":true}"#.utf8))
            case ("DELETE", "/api/inbox/inb_good"):
                deletedIDs.withLock { $0.append("inb_good") }; return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            case ("DELETE", "/api/inbox/inb_bad"):
                deletedIDs.withLock { $0.append("inb_bad") }; return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            default: return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { MockURLProtocol.unregister(host: host) }

        let (chat, cleanup) = try await makeChatStore(host: host, suitePrefix: "mochy.chat.recall")
        defer { cleanup() }
        await chat.openBranch("b1")
        XCTAssertEqual(chat.inboxItems.count, 2)

        await chat.toggleQueuedItemDelivery(itemId: "inb_good")
        XCTAssertEqual(chat.inboxItems.first(where: { $0.item == "inb_good" })?.deliver, "run_end")
        await chat.toggleQueuedItemDelivery(itemId: "inb_good")
        XCTAssertEqual(chat.inboxItems.first(where: { $0.item == "inb_good" })?.deliver, "next_call")
        XCTAssertEqual(patchedDeliveries.withLock { $0 }, ["run_end", "next_call"])

        let blocked = await chat.withdrawQueued(itemId: "inb_bad")
        XCTAssertNil(blocked)
        XCTAssertTrue(deletedIDs.withLock { $0 }.isEmpty)
        XCTAssertEqual(chat.inboxItems.count, 2)

        chat.draftText = "existing draft"
        let recalledRaw = await chat.withdrawQueued(itemId: "inb_good")
        let recalled = try XCTUnwrap(recalledRaw)
        XCTAssertEqual(deletedIDs.withLock { $0 }, ["inb_good"])
        XCTAssertEqual(chat.draftText, "recalled turn\nexisting draft")
        XCTAssertEqual(recalled.images.count, 1)
        XCTAssertEqual(recalled.images.first?.key, "s3/img1.png")
    }

    @MainActor
    func testOpenBranchCoalescesDuplicateInFlightLoad() async throws {
        let host = "coalesce-\(UUID().uuidString.prefix(8).lowercased()).test"
        let fetchCount = Mutex<Int>(0)
        let (startedStream, startedCont) = AsyncStream<Void>.makeStream()
        let releaseFetch = DispatchSemaphore(value: 0)

        MockURLProtocol.register(host: host) { req in
            if let auth = Self.authBootstrapResponse(for: req) { return auth }
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/branches/b_same/messages"):
                let count = fetchCount.withLock { $0 += 1; return $0 }
                if count == 1 { startedCont.yield(()); startedCont.finish(); _ = releaseFetch.wait(timeout: .now() + 2) }
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree_id":"t1","branch_id":"b_same","messages":[{"no":1,"parent_no":0,"branch_id":"b_same","created_at":"2026-01-01T00:00:00Z","node":{"id":"n1","role":"user","parts":[{"t":"text","text":"coalesced"}]}}]}"#.utf8))
            case ("GET", "/api/branches/b_same/questions"): return (makeHTTPResponse(url: req.url!), Data(#"{"questions":[]}"#.utf8))
            case ("GET", "/api/branches/b_same/inbox"): return (makeHTTPResponse(url: req.url!), Data(#"{"items":[]}"#.utf8))
            default: return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { releaseFetch.signal(); MockURLProtocol.unregister(host: host) }

        let (chat, cleanup) = try await makeChatStore(host: host, suitePrefix: "mochy.chat.coalesce")
        defer { cleanup() }
        let first = Task { @MainActor in await chat.openBranch("b_same") }
        for await _ in startedStream { break }
        let second = Task { @MainActor in await chat.openBranch("b_same") }
        releaseFetch.signal()
        await first.value; await second.value

        XCTAssertEqual(fetchCount.withLock { $0 }, 1)
        XCTAssertEqual(chat.loadedBranchId, "b_same")
        XCTAssertEqual(chat.messages.map(\.content), ["coalesced"])
    }

    @MainActor
    func testSiblingBranchRegenerateMarksStreamingBeforeAwaitAndPreservesQueuedTurns() async throws {
        let host = "sibling-retry-\(UUID().uuidString.prefix(8).lowercased()).test"
        let (regenStartedStream, regenStartedCont) = AsyncStream<Void>.makeStream()
        let releaseRegen = DispatchSemaphore(value: 0)
        let (reconcileStartedStream, reconcileStartedCont) = AsyncStream<Void>.makeStream()
        let releaseReconcile = DispatchSemaphore(value: 0)

        MockURLProtocol.register(host: host) { req in
            if let auth = Self.authBootstrapResponse(for: req) { return auth }
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/branches/b_a/messages"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree_id":"t1","branch_id":"b_a","messages":[{"no":1,"parent_no":0,"branch_id":"b_a","created_at":"2026-01-01T00:00:00Z","node":{"id":"n1","role":"user","parts":[{"t":"text","text":"Q1"}]}}]}"#.utf8))
            case ("GET", "/api/branches/b_a/questions"), ("GET", "/api/branches/b_b/questions"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"questions":[]}"#.utf8))
            case ("GET", "/api/branches/b_a/inbox"), ("GET", "/api/branches/b_b/inbox"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"items":[]}"#.utf8))
            case ("POST", "/api/branches/b_a/regenerate"):
                regenStartedCont.yield(()); regenStartedCont.finish(); _ = releaseRegen.wait(timeout: .now() + 2)
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"b_b","run":"r2","queued":false}"#.utf8))
            case ("GET", "/api/branches/b_b/messages"):
                reconcileStartedCont.yield(()); reconcileStartedCont.finish(); _ = releaseReconcile.wait(timeout: .now() + 2)
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree_id":"t1","branch_id":"b_b","messages":[{"no":1,"parent_no":0,"branch_id":"b_b","created_at":"2026-01-01T00:00:00Z","node":{"id":"n1","role":"user","parts":[{"t":"text","text":"Q1"}]}}]}"#.utf8))
            case ("POST", "/api/branches/b_b/messages"):
                return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"b_b","run":"r2","queued":true,"item":"inb_mid","seq":1,"deliver":"next_call","status":"queued","message":{"text":"queued mid-reconcile"}}"#.utf8))
            default: return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { releaseRegen.signal(); releaseReconcile.signal(); MockURLProtocol.unregister(host: host) }

        let (chat, cleanup) = try await makeChatStore(host: host, suitePrefix: "mochy.chat.sibretry")
        defer { cleanup() }
        await chat.openBranch("b_a")

        let regenTask = Task { @MainActor in await chat.regenerate(atNo: 1) }
        for await _ in regenStartedStream { break }
        XCTAssertTrue(chat.isStreaming)
        releaseRegen.signal()

        for await _ in reconcileStartedStream { break }
        XCTAssertEqual(chat.activeBranchId, "b_b")
        XCTAssertTrue(chat.isStreaming)
        let queuedResult = await chat.sendMessageDetailed(text: "queued mid-reconcile")
        XCTAssertTrue(queuedResult.admitted)
        XCTAssertTrue(queuedResult.queued)
        XCTAssertEqual(chat.inboxItems.map(\.item), ["inb_mid"])

        releaseReconcile.signal()
        await regenTask.value
        XCTAssertEqual(chat.inboxItems.map(\.item), ["inb_mid"])
    }

    // MARK: - Detached Draft Lifecycle, Overflow & Non-Composer Auto-Send Isolation

    @MainActor
    func testAutoSendNeverDetachesNewDraftAndDetachedSuccessPreservesPostSubmitEdits() async throws {
        let host = "detached-adv-\(UUID().uuidString.prefix(8).lowercased()).test"
        let treeCalls = Mutex<Int>(0)
        let (autoStarted, autoCont) = AsyncStream<Void>.makeStream()
        let releaseAuto = DispatchSemaphore(value: 0)
        let (firstStarted, firstCont) = AsyncStream<Void>.makeStream()
        let releaseFirst = DispatchSemaphore(value: 0)
        let (secondStarted, secondCont) = AsyncStream<Void>.makeStream()
        let releaseSecond = DispatchSemaphore(value: 0)

        AsyncMockURLProtocol.register(host: host) { req in
            if let r = Self.authBootstrapResponse(for: req)
                ?? Self.fileUploadResponse(for: req, key: "s3/f-\(UUID().uuidString.prefix(4))")
                ?? Self.emptyBranchResponse(for: req, branches: ["b_first"]) { return r }
            if (req.httpMethod ?? "GET") == "POST" && req.url?.path == "/api/trees" {
                let call = treeCalls.withLock { $0 += 1; return $0 }
                if call == 1 {
                    autoCont.yield(()); autoCont.finish(); _ = releaseAuto.wait(timeout: .now() + 2)
                    return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t_auto","branch":"b_auto","run":"r0","queued":true}"#.utf8))
                } else if call == 2 {
                    firstCont.yield(()); firstCont.finish(); _ = releaseFirst.wait(timeout: .now() + 2)
                    return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"b_first","run":"r1","queued":true}"#.utf8))
                } else {
                    secondCont.yield(()); secondCont.finish(); _ = releaseSecond.wait(timeout: .now() + 2)
                    return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t2","branch":"b_second","run":"r2","queued":true}"#.utf8))
                }
            }
            return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
        }
        defer { releaseAuto.signal(); releaseFirst.signal(); releaseSecond.signal(); AsyncMockURLProtocol.unregister(host: host) }

        let (chat, cleanup) = try await makeChatStore(host: host, suitePrefix: "mochy.chat.detached.adv", useAsyncProtocol: true)
        defer { cleanup() }
        var detached: [String] = []
        var released: [String] = []
        chat.onNewDraftDetachedForInFlight = { detached.append($0) }
        chat.onDraftSlotReleased = { released.append($0) }

        chat.draftText = "unsent user draft"
        let preFile = try await uploadFile(on: chat, name: "pre.txt")
        let autoTask = Task { @MainActor in
            await chat.sendMessageDetailed(text: "auto inbound", clearComposerDraft: false, restoreDraftOnFailure: false)
        }
        for await _ in autoStarted { break }
        XCTAssertFalse(chat.isSubmittingBranch(branchId: nil))
        chat.openNewDraft()
        XCTAssertTrue(detached.isEmpty)
        XCTAssertEqual(chat.draftText, "unsent user draft")
        XCTAssertEqual(chat.pendingFileUploads(forBranchId: nil).map(\.id.uuidString), [preFile.id])
        releaseAuto.signal()
        let autoRes = await autoTask.value
        XCTAssertTrue(autoRes.admitted)
        XCTAssertEqual(chat.draftText, "unsent user draft")
        XCTAssertTrue(released.isEmpty)

        chat.draftText = "prompt 1"
        let send1 = Task { @MainActor in await chat.sendMessageDetailed(text: "prompt 1", attachments: [preFile]) }
        for await _ in firstStarted { break }
        chat.draftText = "post-submit edit"
        let postFile = try await uploadFile(on: chat, name: "post.txt")
        chat.openNewDraft()
        let ephKey = try XCTUnwrap(detached.first)
        chat.draftText = "second fresh prompt"
        let send2 = Task { @MainActor in await chat.sendMessageDetailed(text: "second fresh prompt") }
        for await _ in secondStarted { break }
        XCTAssertTrue(chat.isSubmittingBranch(branchId: nil))

        releaseFirst.signal()
        let res1 = await send1.value
        XCTAssertTrue(res1.admitted)
        XCTAssertEqual(released, [ephKey])
        XCTAssertTrue(chat.isSubmittingBranch(branchId: nil))
        XCTAssertEqual(chat.draftText, "second fresh prompt")

        releaseSecond.signal()
        _ = await send2.value
        XCTAssertFalse(chat.isSubmittingBranch(branchId: nil))

        await chat.openBranch("b_first")
        XCTAssertEqual(chat.draftText, "post-submit edit")
        XCTAssertEqual(chat.pendingFileUploads(forBranchId: "b_first").map(\.id.uuidString), [postFile.id])
    }

    @MainActor
    func testDetachedFailureRestoresToDraftKeyNewNotActiveBranchAndReportsAttachmentOverflow() async throws {
        let host = "detached-ovf-\(UUID().uuidString.prefix(8).lowercased()).test"
        let (started, cont) = AsyncStream<Void>.makeStream()
        let release = DispatchSemaphore(value: 0)

        AsyncMockURLProtocol.register(host: host) { req in
            if let r = Self.authBootstrapResponse(for: req)
                ?? Self.fileUploadResponse(for: req, key: "s3/k")
                ?? Self.emptyBranchResponse(for: req, branches: ["b_other"]) { return r }
            if (req.httpMethod ?? "GET") == "POST" && req.url?.path == "/api/trees" {
                cont.yield(()); cont.finish(); _ = release.wait(timeout: .now() + 2)
                return (makeHTTPResponse(url: req.url!, statusCode: 500), Data(#"{"error":"send failed"}"#.utf8))
            }
            return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
        }
        defer { release.signal(); AsyncMockURLProtocol.unregister(host: host) }

        let (chat, cleanup) = try await makeChatStore(host: host, suitePrefix: "mochy.chat.det.ovf", useAsyncProtocol: true)
        defer { cleanup() }
        var restoredNotices: [(String, String?)] = []
        var released: [String] = []
        chat.onDetachedDraftRestored = { restoredNotices.append(($0, $1)) }
        chat.onDraftSlotReleased = { released.append($0) }

        chat.draftText = "failed new draft"
        let f1 = try await uploadFile(on: chat, name: "1.txt")
        let f2 = try await uploadFile(on: chat, name: "2.txt")
        let failTask = Task { @MainActor in await chat.sendMessageDetailed(text: "failed new draft", attachments: [f1, f2]) }
        for await _ in started { break }

        chat.openNewDraft()
        chat.draftText = "fresh new draft"
        for idx in 3...5 { _ = try await uploadFile(on: chat, name: "\(idx).txt") }
        await chat.openBranch("b_other")
        chat.draftText = "unrelated branch draft"

        release.signal()
        let res = await failTask.value
        XCTAssertFalse(res.admitted)
        XCTAssertEqual(chat.draftText, "unrelated branch draft")
        XCTAssertTrue(chat.errorMessage?.contains("1 个附件未能恢复") == true)
        chat.openNewDraft()
        XCTAssertEqual(chat.draftText, "failed new draft\nfresh new draft")
        XCTAssertEqual(chat.pendingFileUploads(forBranchId: nil).count, ChatSessionStore.maxAttachments)
        XCTAssertEqual(released.count, 1)
        XCTAssertEqual(restoredNotices.count, 1)
        XCTAssertTrue(restoredNotices[0].1?.contains("1 个附件未能恢复") == true)
    }

    // MARK: - Persistent Queued File Cache & Recall/Delivery Races

    @MainActor
    func testColdStartPersistentQueuedFileCacheAndRecallDeliveryRaces() async throws {
        let host = "queued-cache-\(UUID().uuidString.prefix(8).lowercased()).test"
        let inboxResponse = Mutex<String>(#"{"items":[]}"#)
        let postMode = Mutex<String>("ok")
        let (gatedStarted, gatedCont) = AsyncStream<Void>.makeStream()
        let releaseGated = DispatchSemaphore(value: 0)
        let (delivStarted, delivCont) = AsyncStream<Void>.makeStream()
        let releaseDeliv = DispatchSemaphore(value: 0)

        AsyncMockURLProtocol.register(host: host) { req in
            if let auth = Self.authBootstrapResponse(for: req) { return auth }
            switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
            case ("GET", "/api/branches/b1/messages"): return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","messages":[]}"#.utf8))
            case ("GET", "/api/branches/b1/questions"): return (makeHTTPResponse(url: req.url!), Data(#"{"questions":[]}"#.utf8))
            case ("GET", "/api/branches/b1/inbox"): return (makeHTTPResponse(url: req.url!), Data(inboxResponse.withLock { $0 }.utf8))
            case ("DELETE", "/api/inbox/inb_k1"), ("DELETE", "/api/inbox/inb_race"):
                return (makeHTTPResponse(url: req.url!, statusCode: 204), Data())
            case ("POST", "/api/branches/b1/messages"):
                switch postMode.withLock({ $0 }) {
                case "fail": return (makeHTTPResponse(url: req.url!, statusCode: 400), Data(#"{"error":"bad request"}"#.utf8))
                case "direct": return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"b1","run":"r1","queued":false}"#.utf8))
                case "race_recall":
                    gatedCont.yield(()); gatedCont.finish(); _ = releaseGated.wait(timeout: .now() + 2)
                    return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"b1","run":"r1","queued":true,"item":"inb_race","key":"k_race","seq":5,"deliver":"next_call","status":"queued"}"#.utf8))
                case "race_deliver":
                    delivCont.yield(()); delivCont.finish(); _ = releaseDeliv.wait(timeout: .now() + 2)
                    return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"b1","run":"r1","queued":true,"item":"inb_deliv","key":"k_deliv","seq":6,"deliver":"next_call","status":"queued"}"#.utf8))
                default:
                    let key = postMode.withLock { $0 }
                    return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","branch":"b1","run":"r1","queued":true,"item":"inb_\#(key)","key":"\#(key)","seq":1,"deliver":"next_call","status":"queued"}"#.utf8))
                }
            default: return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        defer { releaseGated.signal(); releaseDeliv.signal(); AsyncMockURLProtocol.unregister(host: host) }

        XCTAssertFalse(ChatSessionStore.isRestorableQueuedAttachment(MessageAttachment(kind: "image", url: "https://cdn.test/img.png")))
        XCTAssertTrue(ChatSessionStore.isRestorableQueuedAttachment(MessageAttachment(kind: "file", key: "s3/doc.pdf")))
        XCTAssertTrue(ChatSessionStore.isRestorableQueuedAttachment(MessageAttachment(kind: "image", inlineBase64: "AAAA")))
        XCTAssertTrue(ChatSessionStore.isRestorableQueuedAttachment(MessageAttachment(kind: "image", quotedRef: "attachment:/n1/0")))

        let session = try await makeAuthenticatedSession(host: host, useAsyncProtocol: true)
        let suiteName = "mochy.chat.qcache.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        defer { defaults.removePersistentDomain(forName: suiteName) }

        let chat = ChatSessionStore(session: session, userDefaults: defaults)
        let accountKey = try XCTUnwrap(chat.currentAccountKey)
        let storageKey = ChatSessionStore.queuedFilesStorageKey(for: accountKey)
        await chat.openBranch("b1")
        chat.isStreaming = true

        let doc1 = MessageAttachment(id: "f1", kind: "file", key: "s3/doc1.pdf", mimeType: "application/pdf", filename: "doc1.pdf", size: 100)
        let doc2 = MessageAttachment(id: "f2", kind: "file", key: "s3/doc2.pdf", mimeType: "application/pdf", filename: "doc2.pdf", size: 200)
        let doc3 = MessageAttachment(id: "f3", kind: "file", key: "s3/doc3.pdf", mimeType: "application/pdf", filename: "doc3.pdf", size: 300)

        postMode.withLock { $0 = "k1" }; _ = await chat.sendMessageDetailed(text: "q1", attachments: [doc1], admitKey: "k1")
        postMode.withLock { $0 = "k2" }; _ = await chat.sendMessageDetailed(text: "q2", attachments: [doc2], admitKey: "k2")
        postMode.withLock { $0 = "k3" }; _ = await chat.sendMessageDetailed(text: "q3", attachments: [doc3], admitKey: "k3")
        postMode.withLock { $0 = "fail" }; _ = await chat.sendMessageDetailed(text: "qerr", attachments: [doc1], admitKey: "k_err")
        postMode.withLock { $0 = "direct" }; _ = await chat.sendMessageDetailed(text: "qdir", attachments: [doc1], admitKey: "k_dir")
        chat.isStreaming = true
        XCTAssertNotNil(defaults.data(forKey: storageKey))
        XCTAssertNil(chat.cachedQueuedFileAttachmentsByAdmitKey["k_err"])
        XCTAssertNil(chat.cachedQueuedFileAttachmentsByAdmitKey["k_dir"])

        inboxResponse.withLock {
            $0 = #"{"items":[{"item":"inb_k1","branch":"b1","seq":1,"deliver":"next_call","status":"queued","key":"k1","message":{"text":"q1"}},{"item":"inb_k2","branch":"b1","seq":2,"deliver":"next_call","status":"queued","key":"k2","message":{"text":"q2"}}]}"#
        }
        let coldChat = ChatSessionStore(session: session, userDefaults: defaults)
        await coldChat.openBranch("b1")
        XCTAssertEqual(coldChat.inboxItems.first(where: { $0.item == "inb_k1" })?.images.map(\.key), ["s3/doc1.pdf"])
        XCTAssertNil(coldChat.cachedQueuedFileAttachmentsByAdmitKey["k3"])

        let recalledRaw = await coldChat.withdrawQueued(itemId: "inb_k1")
        let recalled = try XCTUnwrap(recalledRaw)
        XCTAssertEqual(recalled.images.map(\.key), ["s3/doc1.pdf"])
        XCTAssertNil(coldChat.cachedQueuedFileAttachmentsByAdmitKey["k1"])

        var reducer = AGUIStreamReducer()
        try reducer.apply(sseEvent: SSEEvent(event: "inbox_delivered", data: #"{"type":"CUSTOM","name":"inbox_delivered","value":{"item":"inb_k2"}}"#, id: "e1"))
        coldChat.applyReducerState(reducer)
        XCTAssertNil(coldChat.cachedQueuedFileAttachmentsByAdmitKey["k2"])
        XCTAssertNil(defaults.data(forKey: storageKey))

        coldChat.isStreaming = true
        postMode.withLock { $0 = "k_logout" }; _ = await coldChat.sendMessageDetailed(text: "q_logout", attachments: [doc1], admitKey: "k_logout")
        coldChat.clearForLogout()
        XCTAssertTrue(coldChat.cachedQueuedFileAttachmentsByAdmitKey.isEmpty)
        coldChat.activateAccountScope(accountKey)
        XCTAssertEqual(coldChat.cachedQueuedFileAttachmentsByAdmitKey["k_logout"]?.map(\.key), ["s3/doc1.pdf"])

        inboxResponse.withLock { $0 = #"{"items":[]}"# }
        await coldChat.openBranch("b1")
        coldChat.isStreaming = true
        coldChat.draftText = "race text"
        postMode.withLock { $0 = "race_recall" }
        let raceTask = Task { @MainActor in await coldChat.sendMessageDetailed(text: "race text", attachments: [doc1], admitKey: "k_race") }
        for await _ in gatedStarted { break }
        XCTAssertNotNil(coldChat.cachedQueuedFileAttachmentsByAdmitKey["k_race"])
        coldChat.inboxItems = [InboxQueuedItem(item: "inb_race", branchId: "b1", seq: 5, key: "k_race", text: "race text")]
        let raceRecalled = await coldChat.withdrawQueued(itemId: "inb_race")
        XCTAssertEqual(raceRecalled?.images.map(\.key), ["s3/doc1.pdf"])
        XCTAssertEqual(coldChat.draftText, "race text")
        releaseGated.signal()
        _ = await raceTask.value
        XCTAssertEqual(coldChat.draftText, "race text")
        XCTAssertTrue(coldChat.inboxItems.isEmpty)

        coldChat.draftText = "delivered fast"
        postMode.withLock { $0 = "race_deliver" }
        let delivTask = Task { @MainActor in await coldChat.sendMessageDetailed(text: "delivered fast", admitKey: "k_deliv") }
        for await _ in delivStarted { break }
        var delivReducer = AGUIStreamReducer()
        try delivReducer.apply(sseEvent: SSEEvent(event: "inbox_delivered", data: #"{"type":"CUSTOM","name":"inbox_delivered","value":{"item":"inb_deliv"}}"#, id: "e2"))
        coldChat.applyReducerState(delivReducer)
        releaseDeliv.signal()
        _ = await delivTask.value
        XCTAssertEqual(coldChat.draftText, "")
        XCTAssertTrue(coldChat.inboxItems.isEmpty)
    }

    // MARK: - Helpers

    private static func authBootstrapResponse(for req: URLRequest) -> (HTTPURLResponse, Data)? {
        switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
        case ("GET", "/api/capabilities"): return (makeHTTPResponse(url: req.url!), Data(#"{"form":"single","identity":"builtin","sandboxes":[]}"#.utf8))
        case ("GET", "/api/auth/userinfo"): return (makeHTTPResponse(url: req.url!), Data(#"{"sub":"u1","email":"u@test","email_verified":true,"name":"User","is_admin":false}"#.utf8))
        default: return nil
        }
    }

    private static func emptyBranchResponse(for req: URLRequest, branches: [String]) -> (HTTPURLResponse, Data)? {
        guard (req.httpMethod ?? "GET") == "GET", let path = req.url?.path else { return nil }
        for b in branches {
            if path == "/api/branches/\(b)/messages" { return (makeHTTPResponse(url: req.url!), Data(#"{"tree":"t1","messages":[]}"#.utf8)) }
            if path == "/api/branches/\(b)/questions" { return (makeHTTPResponse(url: req.url!), Data(#"{"questions":[]}"#.utf8)) }
            if path == "/api/branches/\(b)/inbox" { return (makeHTTPResponse(url: req.url!), Data(#"{"items":[]}"#.utf8)) }
        }
        return nil
    }

    private static func fileUploadResponse(for req: URLRequest, key: String) -> (HTTPURLResponse, Data)? {
        switch (req.httpMethod ?? "GET", req.url?.path ?? "") {
        case ("POST", "/api/files/presign-upload"): return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
        case ("POST", "/api/files/upload"): return (makeHTTPResponse(url: req.url!), Data(#"{"s3_key":"\#(key)","name":"f.txt","mime":"text/plain","size":3}"#.utf8))
        default: return nil
        }
    }

    private static func readStream(_ stream: InputStream?) -> Data? {
        guard let stream else { return nil }
        stream.open(); defer { stream.close() }
        var data = Data()
        var buffer = [UInt8](repeating: 0, count: 4096)
        while stream.hasBytesAvailable {
            let count = stream.read(&buffer, maxLength: buffer.count)
            if count > 0 { data.append(buffer, count: count) } else { break }
        }
        return data
    }

    @MainActor
    private func uploadFile(on chat: ChatSessionStore, name: String, ownerKey: String? = nil) async throws -> MessageAttachment {
        let raw = await chat.uploadFileAttachment(data: Data(name.utf8), filename: name, mimeType: "text/plain", ownerKey: ownerKey)
        return try XCTUnwrap(raw)
    }

    @MainActor
    private func makeChatStore(host: String, suitePrefix: String, useAsyncProtocol: Bool = false) async throws -> (ChatSessionStore, () -> Void) {
        let session = try await makeAuthenticatedSession(host: host, useAsyncProtocol: useAsyncProtocol)
        let suiteName = "\(suitePrefix).\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        return (ChatSessionStore(session: session, userDefaults: defaults), { defaults.removePersistentDomain(forName: suiteName) })
    }

    @MainActor
    private func makeAuthenticatedSession(host: String, useAsyncProtocol: Bool = false) async throws -> AppSessionStore {
        let suiteName = "mochy.auth.\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suiteName)!
        let urlSession = useAsyncProtocol ? AsyncMockURLProtocol.makeSession() : MockURLProtocol.makeSession()
        let session = AppSessionStore(
            credentialStore: InMemoryCredentialStore(),
            userDefaults: defaults,
            apiSession: APISession(urlSession: urlSession),
            storageKeyPrefix: "test"
        )
        try await session.signInWithToken(origin: URL(string: "https://\(host)")!, token: "tok_test")
        return session
    }
}
