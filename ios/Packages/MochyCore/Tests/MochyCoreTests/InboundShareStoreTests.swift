import Foundation
import Synchronization
import XCTest
@testable import MochyCore

final class InboundShareStoreTests: XCTestCase {
    private func makeTempDirectory() throws -> URL {
        let url = FileManager.default.temporaryDirectory
            .appendingPathComponent("mochy-inbound-share-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: url, withIntermediateDirectories: true)
        return url
    }

    private func removeIfExists(_ url: URL) {
        guard FileManager.default.fileExists(atPath: url.path) else { return }
        do {
            try FileManager.default.removeItem(at: url)
        } catch {
            XCTFail("Failed to remove temporary directory \(url.path): \(error)")
        }
    }

    @MainActor
    func testStageAttachmentsSanitizesPathTraversalReadsBytesAndCleansUpBatch() throws {
        let tempDir = try makeTempDirectory()
        defer { removeIfExists(tempDir) }

        let store = InboundShareStore(baseDirectoryURL: tempDir)
        let batchID = "batch-\(UUID().uuidString)"
        let imageBytes = Data([0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A])
        let fileBytes = Data("confidential report payload".utf8)

        let stagedImage = try store.stageAttachment(
            batchID: batchID,
            data: imageBytes,
            filename: "../../secret.png",
            mimeType: "image/png",
            kind: .image
        )
        let stagedFile = try store.stageAttachment(
            batchID: batchID,
            data: fileBytes,
            filename: "..\\..\\nested/report..final.txt",
            mimeType: "text/plain",
            kind: .file
        )

        XCTAssertEqual(stagedImage.kind, .image)
        XCTAssertEqual(stagedImage.filename, "secret.png")
        XCTAssertEqual(stagedImage.mimeType, "image/png")
        XCTAssertEqual(stagedImage.byteSize, imageBytes.count)
        XCTAssertTrue(stagedImage.relativePath.hasPrefix("files/\(batchID)/"))
        XCTAssertFalse(stagedImage.relativePath.contains(".."))

        XCTAssertEqual(stagedFile.kind, .file)
        XCTAssertEqual(stagedFile.filename, "report_final.txt")
        XCTAssertEqual(stagedFile.mimeType, "text/plain")
        XCTAssertEqual(stagedFile.byteSize, fileBytes.count)
        XCTAssertFalse(stagedFile.relativePath.contains(".."))
        XCTAssertFalse(stagedFile.relativePath.contains("\\"))

        XCTAssertEqual(try store.loadAttachmentData(stagedImage), imageBytes)
        XCTAssertEqual(try store.loadAttachmentData(stagedFile), fileBytes)

        let traversalAttempt = SharedStagedAttachment(
            id: "escape-1",
            kind: .file,
            relativePath: "../../etc/passwd",
            filename: "passwd",
            mimeType: "text/plain",
            byteSize: 0
        )
        XCTAssertThrowsError(try store.loadAttachmentData(traversalAttempt)) { error in
            XCTAssertEqual(error as? SharedInboundError, .invalidAttachmentPath("../../etc/passwd"))
        }

        let absoluteAttempt = SharedStagedAttachment(
            id: "escape-2",
            kind: .file,
            relativePath: "/etc/passwd",
            filename: "passwd",
            mimeType: "text/plain",
            byteSize: 0
        )
        XCTAssertThrowsError(try store.loadAttachmentData(absoluteAttempt)) { error in
            XCTAssertEqual(error as? SharedInboundError, .invalidAttachmentPath("/etc/passwd"))
        }

        let item = SharedInboundItem(
            id: "item-cleanup",
            source: .shareExtension,
            text: "See attached",
            targetBranchId: nil,
            autoSend: false,
            attachments: [stagedImage, stagedFile],
            createdAt: Date()
        )
        let batchDir = tempDir.appendingPathComponent("files/\(batchID)", isDirectory: true)
        XCTAssertTrue(FileManager.default.fileExists(atPath: batchDir.path))

        store.cleanupFiles(for: item)
        XCTAssertFalse(FileManager.default.fileExists(atPath: batchDir.path))
        XCTAssertThrowsError(try store.loadAttachmentData(stagedImage))
    }

    @MainActor
    func testEnqueuePostsNotificationDrainAllIsFIFOAndConsumeIsIdempotent() throws {
        let tempDir = try makeTempDirectory()
        defer { removeIfExists(tempDir) }

        let store = InboundShareStore(baseDirectoryURL: tempDir)
        let observedIDs = Mutex<[String]>([])
        let token = NotificationCenter.default.addObserver(
            forName: SharedInboundNotification.enqueuedName,
            object: nil,
            queue: nil
        ) { notification in
            if let id = notification.userInfo?["id"] as? String {
                observedIDs.withLock { $0.append(id) }
            }
        }
        defer { NotificationCenter.default.removeObserver(token) }

        let baseDate = Date(timeIntervalSince1970: 1_760_000_000)
        let intentItem = SharedInboundItem(
            id: "intent-later",
            source: .appIntent,
            text: "Summarize today's notes",
            targetBranchId: "branch-42",
            autoSend: true,
            attachments: [],
            createdAt: baseDate.addingTimeInterval(15)
        )
        let shareItem = SharedInboundItem(
            id: "share-earlier",
            source: .shareExtension,
            text: "Check out this link",
            targetBranchId: nil,
            autoSend: false,
            attachments: [],
            createdAt: baseDate
        )

        // Enqueue out of chronological order to verify FIFO sorting by createdAt.
        try store.enqueue(intentItem)
        try store.enqueue(shareItem)

        XCTAssertEqual(observedIDs.withLock { $0 }, ["intent-later", "share-earlier"])

        let drained = store.drainAll()
        XCTAssertEqual(drained, [shareItem, intentItem])
        XCTAssertTrue(store.drainAll().isEmpty)

        // Targeted consume and idempotent double-consume.
        let first = SharedInboundItem(
            id: "target-a",
            source: .shareExtension,
            text: "First",
            targetBranchId: "b1",
            autoSend: false,
            attachments: [],
            createdAt: baseDate.addingTimeInterval(30)
        )
        let second = SharedInboundItem(
            id: "target-b",
            source: .appIntent,
            text: "Second",
            targetBranchId: "b2",
            autoSend: true,
            attachments: [],
            createdAt: baseDate.addingTimeInterval(40)
        )
        try store.enqueue(first)
        try store.enqueue(second)

        XCTAssertEqual(store.consume(id: "target-a"), first)
        XCTAssertNil(store.consume(id: "target-a"))
        XCTAssertEqual(store.drainAll(), [second])

        let badItem = SharedInboundItem(
            id: "../escape",
            source: .shareExtension,
            text: "bad",
            targetBranchId: nil,
            autoSend: false,
            attachments: [],
            createdAt: baseDate
        )
        XCTAssertThrowsError(try store.enqueue(badItem)) { error in
            XCTAssertEqual(error as? SharedInboundError, .invalidIdentifier("../escape"))
        }
    }

    @MainActor
    func testRecentSnapshotCapsToTwentyReloadsAcrossInstancesAndClears() throws {
        let tempDir = try makeTempDirectory()
        defer { removeIfExists(tempDir) }

        let baseDate = Date(timeIntervalSince1970: 1_760_000_000)
        let conversations = (0..<25).map { idx in
            SharedConversationSummary(
                branchId: "branch-\(idx)",
                title: "Conversation \(idx)",
                updatedAt: baseDate.addingTimeInterval(Double(-idx * 60))
            )
        }

        let writerStore = InboundShareStore(baseDirectoryURL: tempDir)
        XCTAssertNil(writerStore.recentSnapshot)

        writerStore.updateRecentSnapshot(
            serverName: "Home Server",
            serverOrigin: "https://mochy.example.test",
            conversations: conversations
        )

        let written = try XCTUnwrap(writerStore.recentSnapshot)
        XCTAssertEqual(written.serverName, "Home Server")
        XCTAssertEqual(written.serverOrigin, "https://mochy.example.test")
        XCTAssertEqual(written.conversations.count, 20)
        XCTAssertEqual(written.conversations.first?.branchId, "branch-0")
        XCTAssertEqual(written.conversations.last?.branchId, "branch-19")
        XCTAssertEqual(written.conversations.first?.id, "branch-0")

        let readerStore = InboundShareStore(baseDirectoryURL: tempDir)
        XCTAssertEqual(readerStore.recentSnapshot, written)

        writerStore.updateRecentSnapshot(
            serverName: "Work Server",
            serverOrigin: "https://work.example.test",
            conversations: Array(conversations.prefix(3))
        )
        readerStore.reloadRecentSnapshot()
        XCTAssertEqual(readerStore.recentSnapshot?.serverName, "Work Server")
        XCTAssertEqual(readerStore.recentSnapshot?.conversations.count, 3)

        writerStore.clearRecentSnapshot()
        XCTAssertNil(writerStore.recentSnapshot)

        readerStore.reloadRecentSnapshot()
        XCTAssertNil(readerStore.recentSnapshot)
    }

    @MainActor
    func testCleanupBatchRemovesOnlyTargetBatchAndLazyRecentSnapshotLoadsOnFirstRead() throws {
        let tempDir = try makeTempDirectory()
        defer { removeIfExists(tempDir) }

        let queueStore = SharedInboundQueueStore(baseDirectoryURL: tempDir)
        let stagedA = try queueStore.stageAttachment(
            batchID: "batch-a",
            data: Data("alpha".utf8),
            filename: "a.txt",
            mimeType: "text/plain",
            kind: .file
        )
        let stagedB = try queueStore.stageAttachment(
            batchID: "batch-b",
            data: Data("beta".utf8),
            filename: "b.txt",
            mimeType: "text/plain",
            kind: .file
        )

        queueStore.cleanupBatch(batchID: "batch-a")
        XCTAssertThrowsError(try queueStore.loadAttachmentData(stagedA))
        XCTAssertEqual(try queueStore.loadAttachmentData(stagedB), Data("beta".utf8))

        // Verify InboundShareStore defers reading recent-conversations.json until first property access.
        let lazyReader = InboundShareStore(baseDirectoryURL: tempDir)
        let seededSnapshot = SharedRecentConversationsSnapshot(
            serverName: "Late Seeded",
            serverOrigin: "https://seed.example.test",
            conversations: [SharedConversationSummary(branchId: "b-late", title: "Late", updatedAt: Date())],
            updatedAt: Date()
        )
        queueStore.saveRecentSnapshot(seededSnapshot)
        XCTAssertEqual(lazyReader.recentSnapshot?.serverName, "Late Seeded")
        XCTAssertEqual(lazyReader.recentSnapshot?.conversations.first?.branchId, "b-late")

        lazyReader.cleanupBatch(batchID: "batch-b")
        XCTAssertThrowsError(try lazyReader.loadAttachmentData(stagedB))
    }

    @MainActor
    func testPreferencesStoreSyncsAndLoadsSharedThemeSnapshot() {
        let localSuite = "mochy.pref.local.\(UUID().uuidString)"
        let sharedSuite = "mochy.pref.shared.\(UUID().uuidString)"
        let localDefaults = UserDefaults(suiteName: localSuite)!
        let sharedDefaults = UserDefaults(suiteName: sharedSuite)!
        defer {
            localDefaults.removePersistentDomain(forName: localSuite)
            sharedDefaults.removePersistentDomain(forName: sharedSuite)
        }

        // Pre-populate existing local preferences before PreferencesStore initializes.
        localDefaults.set(MochyAccentPresetID.pine.rawValue, forKey: "mochy.pref.accentPreset")
        localDefaults.set(MochyLightStyle.classic.rawValue, forKey: "mochy.pref.lightStyle")

        let prefs = PreferencesStore(
            userDefaults: localDefaults,
            sharedUserDefaults: sharedDefaults
        )
        let seeded = PreferencesStore.loadSharedThemeSnapshot(
            suiteName: sharedSuite,
            fallback: localDefaults
        )
        XCTAssertEqual(seeded.preset, .pine)
        XCTAssertEqual(seeded.lightStyle, .classic)

        // Updating either property syncs immediately into the shared App Group suite.
        prefs.accentPreset = .champagne
        prefs.lightStyle = .clear
        let updated = PreferencesStore.loadSharedThemeSnapshot(
            suiteName: sharedSuite,
            fallback: localDefaults
        )
        XCTAssertEqual(updated.preset, .champagne)
        XCTAssertEqual(updated.lightStyle, .clear)
    }
}
