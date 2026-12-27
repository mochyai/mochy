import Foundation
import Observation

/// Observable L2 facade over the App Group inbound share queue and recent conversation snapshot.
/// Used by the main app, Share Extension, and App Intents without exposing L1 persistence types.
@Observable
@MainActor
public final class InboundShareStore {
    public static let maxRecentConversations = 20

    private let queueStore: SharedInboundQueueStore
    @ObservationIgnored private var cachedRecentSnapshot: SharedRecentConversationsSnapshot?
    @ObservationIgnored private var hasLoadedRecentSnapshot = false

    public var recentSnapshot: SharedRecentConversationsSnapshot? {
        access(keyPath: \.recentSnapshot)
        if !hasLoadedRecentSnapshot {
            hasLoadedRecentSnapshot = true
            cachedRecentSnapshot = queueStore.loadRecentSnapshot()
        }
        return cachedRecentSnapshot
    }

    public init(
        baseDirectoryURL: URL? = nil,
        appGroupSuiteName: String = ThemeDefaultsStore.appGroupSuiteName
    ) {
        self.queueStore = SharedInboundQueueStore(
            baseDirectoryURL: baseDirectoryURL,
            appGroupSuiteName: appGroupSuiteName
        )
    }

    public static func makeDefault() -> InboundShareStore {
        InboundShareStore()
    }

    public func reloadRecentSnapshot() {
        let loaded = queueStore.loadRecentSnapshot()
        withMutation(keyPath: \.recentSnapshot) {
            hasLoadedRecentSnapshot = true
            cachedRecentSnapshot = loaded
        }
    }

    public func updateRecentSnapshot(
        serverName: String,
        serverOrigin: String,
        accountKey: String? = nil,
        conversations: [SharedConversationSummary]
    ) {
        let normalizedKey = accountKey?.trimmingCharacters(in: .whitespacesAndNewlines)
        let snapshot = SharedRecentConversationsSnapshot(
            serverName: serverName,
            serverOrigin: serverOrigin,
            accountKey: (normalizedKey?.isEmpty == false) ? normalizedKey : nil,
            conversations: Array(conversations.prefix(Self.maxRecentConversations)),
            updatedAt: Date()
        )
        queueStore.saveRecentSnapshot(snapshot)
        withMutation(keyPath: \.recentSnapshot) {
            hasLoadedRecentSnapshot = true
            cachedRecentSnapshot = snapshot
        }
    }

    public func clearRecentSnapshot() {
        queueStore.saveRecentSnapshot(nil)
        withMutation(keyPath: \.recentSnapshot) {
            hasLoadedRecentSnapshot = true
            cachedRecentSnapshot = nil
        }
    }

    public func stageAttachment(
        batchID: String,
        data: Data,
        filename: String,
        mimeType: String,
        kind: SharedStagedAttachment.Kind
    ) throws -> SharedStagedAttachment {
        try queueStore.stageAttachment(
            batchID: batchID,
            data: data,
            filename: filename,
            mimeType: mimeType,
            kind: kind
        )
    }

    public func loadAttachmentData(_ attachment: SharedStagedAttachment) throws -> Data {
        try queueStore.loadAttachmentData(attachment)
    }

    public func enqueue(_ item: SharedInboundItem) throws {
        try queueStore.enqueue(item)
        NotificationCenter.default.post(
            name: SharedInboundNotification.enqueuedName,
            object: nil,
            userInfo: ["id": item.id]
        )
    }

    /// Durably persists an updated prepared item (`admitKey`, `uploadedAttachments`,
    /// `resolvedSelection`, or rewritten overflow attachments) to disk.
    public func updatePreparedItem(_ item: SharedInboundItem) throws {
        try queueStore.updatePreparedItem(item)
    }

    /// Re-persists an inbound item on disk for a later retry without posting an immediate notification.
    public func persistForRetry(_ item: SharedInboundItem) throws {
        try queueStore.updatePreparedItem(item)
    }

    public func pendingItems() -> [SharedInboundItem] {
        queueStore.loadPendingItems()
    }

    public func hasPendingItems(
        forAccountKey accountKey: String? = nil,
        skipIds: Set<String> = []
    ) -> Bool {
        queueStore.hasPendingItems(forAccountKey: accountKey, skipIds: skipIds)
    }

    public func consume(id: String) -> SharedInboundItem? {
        queueStore.consumeItem(id: id)
    }

    public func drainAll() -> [SharedInboundItem] {
        queueStore.drainAllPendingItems()
    }

    public func prepareNextPendingItem(
        forAccountKey accountKey: String,
        preferredID: String? = nil,
        skipIds: Set<String> = []
    ) -> SharedInboundPrepareOutcome {
        queueStore.prepareNextPendingItem(
            forAccountKey: accountKey,
            preferredID: preferredID,
            skipIds: skipIds
        )
    }

    public func nextUnscopedConfirmationItem(
        preferredID: String? = nil,
        skipIds: Set<String> = []
    ) -> SharedInboundItem? {
        queueStore.nextUnscopedConfirmationItem(preferredID: preferredID, skipIds: skipIds)
    }

    @discardableResult
    public func confirmUnscopedItem(
        id: String,
        forAccountKey accountKey: String
    ) throws -> SharedInboundItem? {
        try queueStore.confirmUnscopedItem(id: id, forAccountKey: accountKey)
    }

    @discardableResult
    public func completeItem(_ item: SharedInboundItem) -> Bool {
        guard queueStore.removeItemEntry(id: item.id) else {
            return false
        }
        queueStore.cleanupFiles(for: item)
        return true
    }

    public func cleanupAttachments(_ attachments: [SharedStagedAttachment]) {
        queueStore.cleanupAttachments(attachments)
    }

    public func cleanupFiles(for item: SharedInboundItem) {
        queueStore.cleanupFiles(for: item)
    }

    public func cleanupBatch(batchID: String) {
        queueStore.cleanupBatch(batchID: batchID)
    }
}
