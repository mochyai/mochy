import Foundation
import os
import Synchronization

/// App Group file-backed persistence for inbound share items, staged attachments, and
/// recent conversation snapshots shared between the main app, Share Extension, and App Intents.
public final class SharedInboundQueueStore: Sendable {
    static let logger = Logger(subsystem: "ai.mochy.ios", category: "SharedInboundQueueStore")
    private static let recentSnapshotFilename = "recent-conversations.json"
    private static let itemsDirectoryName = "items"
    static let filesDirectoryName = "files"

    struct LockState: Sendable {}

    public let baseDirectoryURL: URL
    let lock = Mutex(LockState())

    public init(
        baseDirectoryURL: URL? = nil,
        appGroupSuiteName: String = ThemeDefaultsStore.appGroupSuiteName
    ) {
        let resolvedBase: URL
        if let baseDirectoryURL {
            resolvedBase = baseDirectoryURL
        } else if let containerURL = FileManager.default.containerURL(
            forSecurityApplicationGroupIdentifier: appGroupSuiteName
        ) {
            resolvedBase = containerURL.appendingPathComponent("InboundShares", isDirectory: true)
        } else {
            resolvedBase = FileManager.default.temporaryDirectory
                .appendingPathComponent("ai.mochy.ios.inbound", isDirectory: true)
        }
        self.baseDirectoryURL = resolvedBase.standardizedFileURL
    }

    // MARK: - Recent Conversations Snapshot

    public func saveRecentSnapshot(_ snapshot: SharedRecentConversationsSnapshot?) {
        lock.withLock { _ in
            let url = recentSnapshotURL
            guard let snapshot else {
                guard FileManager.default.fileExists(atPath: url.path) else { return }
                do {
                    try FileManager.default.removeItem(at: url)
                } catch {
                    Self.logger.error("Failed to remove recent conversations snapshot: \(error.localizedDescription)")
                }
                return
            }

            do {
                try FileManager.default.createDirectory(at: baseDirectoryURL, withIntermediateDirectories: true)
                let data = try JSONEncoder().encode(snapshot)
                try data.write(to: url, options: [.atomic])
            } catch {
                Self.logger.error("Failed to save recent conversations snapshot: \(error.localizedDescription)")
            }
        }
    }

    public func loadRecentSnapshot() -> SharedRecentConversationsSnapshot? {
        lock.withLock { _ in
            let url = recentSnapshotURL
            guard FileManager.default.fileExists(atPath: url.path) else { return nil }
            do {
                let data = try Data(contentsOf: url)
                return try JSONDecoder().decode(SharedRecentConversationsSnapshot.self, from: data)
            } catch {
                Self.logger.error("Failed to load recent conversations snapshot: \(error.localizedDescription)")
                return nil
            }
        }
    }

    // MARK: - Inbound Queue Items

    public func enqueue(_ item: SharedInboundItem) throws {
        let safeID = try validateIdentifier(item.id)
        let fileURL = itemsDirectoryURL.appendingPathComponent("\(safeID).json", isDirectory: false)
        guard isContained(fileURL, inside: itemsDirectoryURL) else {
            throw SharedInboundError.invalidIdentifier(item.id)
        }

        try lock.withLock { _ in
            try FileManager.default.createDirectory(at: itemsDirectoryURL, withIntermediateDirectories: true)
            let data = try JSONEncoder().encode(item)
            try data.write(to: fileURL, options: [.atomic])
        }
    }

    public func loadPendingItems() -> [SharedInboundItem] {
        lock.withLock { _ in
            loadPendingItemsLocked().map(\.item)
        }
    }

    public func hasPendingItems(
        forAccountKey accountKey: String? = nil,
        skipIds: Set<String> = []
    ) -> Bool {
        lock.withLock { _ in
            let items = loadPendingItemsLocked().map(\.item).filter { !skipIds.contains($0.id) }
            guard let accountKey, !accountKey.isEmpty else {
                return !items.isEmpty
            }
            return items.contains { item in
                if item.isUnbound { return true }
                return item.boundAccountKey == accountKey
            }
        }
    }

    public func consumeItem(id: String) -> SharedInboundItem? {
        guard isValidIdentifier(id) else {
            Self.logger.warning("Refusing to consume invalid inbound item ID: \(id)")
            return nil
        }
        return lock.withLock { _ in
            let fileURL = itemsDirectoryURL.appendingPathComponent("\(id).json", isDirectory: false)
            guard isContained(fileURL, inside: itemsDirectoryURL),
                  FileManager.default.fileExists(atPath: fileURL.path)
            else {
                return nil
            }
            do {
                let data = try Data(contentsOf: fileURL)
                let item = try JSONDecoder().decode(SharedInboundItem.self, from: data)
                do {
                    try FileManager.default.removeItem(at: fileURL)
                } catch {
                    Self.logger.error("Failed to remove consumed inbound item \(id): \(error.localizedDescription)")
                    return nil
                }
                return item
            } catch {
                Self.logger.error("Failed to decode inbound item \(id): \(error.localizedDescription)")
                return nil
            }
        }
    }

    public func drainAllPendingItems() -> [SharedInboundItem] {
        lock.withLock { _ in
            let loaded = loadPendingItemsLocked()
            for entry in loaded {
                do {
                    try FileManager.default.removeItem(at: entry.fileURL)
                } catch {
                    Self.logger.error(
                        "Failed to remove drained inbound item \(entry.item.id): \(error.localizedDescription)"
                    )
                }
            }
            return loaded.map(\.item)
        }
    }

    /// Deletes the persisted queue JSON entry for `id`, returning `true` only when the
    /// queue file has been removed (or was already absent) so callers never delete staged
    /// attachment files while a live queue entry remains on disk.
    @discardableResult
    public func removeItemEntry(id: String) -> Bool {
        guard isValidIdentifier(id) else {
            Self.logger.warning("Refusing to remove invalid inbound item ID: \(id)")
            return false
        }
        return lock.withLock { _ in
            let fileURL = itemsDirectoryURL.appendingPathComponent("\(id).json", isDirectory: false)
            guard isContained(fileURL, inside: itemsDirectoryURL) else { return false }
            guard FileManager.default.fileExists(atPath: fileURL.path) else { return true }
            do {
                try FileManager.default.removeItem(at: fileURL)
                return true
            } catch {
                Self.logger.error("Failed to remove completed inbound item \(id): \(error.localizedDescription)")
                return false
            }
        }
    }

    /// Atomically persists an updated prepared item (including durable `admitKey`,
    /// `uploadedAttachments`, `resolvedSelection`, or rewritten overflow attachments) to disk.
    public func updatePreparedItem(_ item: SharedInboundItem) throws {
        try enqueue(item)
    }

    /// Atomically selects and prepares the single next eligible pending item for `accountKey`
    /// while leaving both it and all subsequent items safely persisted on disk until explicit
    /// completion removes the item. Unbound items that carry text, attachments, a target branch,
    /// or `autoSend == true` are never claimed silently and must go through explicit confirmation.
    public func prepareNextPendingItem(
        forAccountKey accountKey: String,
        preferredID: String? = nil,
        skipIds: Set<String> = []
    ) -> SharedInboundPrepareOutcome {
        lock.withLock { _ in
            guard let entry = eligibleEntriesLocked(
                forAccountKey: accountKey,
                preferredID: preferredID,
                skipIds: skipIds
            ).first else {
                return .empty
            }
            let prepared = prepareClaimedItem(entry.item, accountKey: accountKey)
            if prepared != entry.item {
                do {
                    let data = try JSONEncoder().encode(prepared)
                    try data.write(to: entry.fileURL, options: [.atomic])
                } catch {
                    Self.logger.error(
                        "Failed to persist prepared inbound item \(prepared.id): \(error.localizedDescription)"
                    )
                    return .failedItem(id: entry.item.id, error: error)
                }
            }
            return .ready(prepared)
        }
    }

    /// Returns the next unbound pending item requiring explicit user confirmation before
    /// binding to an account, without modifying or claiming the item on disk.
    public func nextUnscopedConfirmationItem(
        preferredID: String? = nil,
        skipIds: Set<String> = []
    ) -> SharedInboundItem? {
        lock.withLock { _ in
            var candidates = loadPendingItemsLocked()
                .map(\.item)
                .filter { $0.requiresExplicitAccountConfirmation && !skipIds.contains($0.id) }
            if let preferredID, !preferredID.isEmpty,
               let idx = candidates.firstIndex(where: { $0.id == preferredID }),
               idx > 0 {
                let prioritized = candidates.remove(at: idx)
                candidates.insert(prioritized, at: 0)
            }
            return candidates.first
        }
    }

    /// Explicitly binds a previously unbound pending item to `accountKey` after user confirmation,
    /// forcing `autoSend = false` so confirmed items stage into the composer for review.
    @discardableResult
    public func confirmUnscopedItem(
        id: String,
        forAccountKey accountKey: String
    ) throws -> SharedInboundItem? {
        let safeID = try validateIdentifier(id)
        let fileURL = itemsDirectoryURL.appendingPathComponent("\(safeID).json", isDirectory: false)
        guard isContained(fileURL, inside: itemsDirectoryURL) else {
            throw SharedInboundError.invalidIdentifier(id)
        }
        return try lock.withLock { _ in
            guard FileManager.default.fileExists(atPath: fileURL.path) else { return nil }
            let data = try Data(contentsOf: fileURL)
            var item = try JSONDecoder().decode(SharedInboundItem.self, from: data)
            guard item.isUnbound else {
                return item.boundAccountKey == accountKey ? item : nil
            }
            item.boundAccountKey = accountKey
            item.autoSend = false
            let encoded = try JSONEncoder().encode(item)
            try encoded.write(to: fileURL, options: [.atomic])
            return item
        }
    }

    private func eligibleEntriesLocked(
        forAccountKey accountKey: String,
        preferredID: String?,
        skipIds: Set<String>
    ) -> [(item: SharedInboundItem, fileURL: URL)] {
        let loaded = loadPendingItemsLocked()
        var eligible = loaded.filter { entry in
            guard !skipIds.contains(entry.item.id) else { return false }
            if entry.item.isUnbound {
                return !entry.item.requiresExplicitAccountConfirmation
            }
            return entry.item.boundAccountKey == accountKey
        }
        if let preferredID, !preferredID.isEmpty,
           let idx = eligible.firstIndex(where: { $0.item.id == preferredID }),
           idx > 0 {
            let prioritized = eligible.remove(at: idx)
            eligible.insert(prioritized, at: 0)
        }
        return eligible
    }

    private func prepareClaimedItem(
        _ item: SharedInboundItem,
        accountKey: String
    ) -> SharedInboundItem {
        var claimed = item
        if claimed.isUnbound {
            claimed.autoSend = false
            claimed.boundAccountKey = accountKey
        }
        if claimed.autoSend && (claimed.admitKey == nil || claimed.admitKey?.isEmpty == true) {
            claimed.admitKey = UUID().uuidString.lowercased()
        }
        return claimed
    }

    // MARK: - Private Helpers

    private var recentSnapshotURL: URL {
        baseDirectoryURL.appendingPathComponent(Self.recentSnapshotFilename, isDirectory: false)
    }

    private var itemsDirectoryURL: URL {
        baseDirectoryURL.appendingPathComponent(Self.itemsDirectoryName, isDirectory: true)
    }

    var filesDirectoryURL: URL {
        baseDirectoryURL.appendingPathComponent(Self.filesDirectoryName, isDirectory: true)
    }

    private func loadPendingItemsLocked() -> [(item: SharedInboundItem, fileURL: URL)] {
        guard FileManager.default.fileExists(atPath: itemsDirectoryURL.path) else { return [] }
        let urls: [URL]
        do {
            urls = try FileManager.default.contentsOfDirectory(
                at: itemsDirectoryURL,
                includingPropertiesForKeys: nil,
                options: [.skipsHiddenFiles]
            )
        } catch {
            Self.logger.error("Failed to list pending inbound items: \(error.localizedDescription)")
            return []
        }

        var loaded: [(item: SharedInboundItem, fileURL: URL)] = []
        let decoder = JSONDecoder()
        for url in urls where url.pathExtension == "json" {
            do {
                let data = try Data(contentsOf: url)
                let item = try decoder.decode(SharedInboundItem.self, from: data)
                loaded.append((item, url))
            } catch {
                Self.logger.error(
                    "Skipping unreadable inbound item \(url.lastPathComponent): \(error.localizedDescription)"
                )
            }
        }

        loaded.sort { lhs, rhs in
            if lhs.item.createdAt != rhs.item.createdAt {
                return lhs.item.createdAt < rhs.item.createdAt
            }
            return lhs.item.id < rhs.item.id
        }
        return loaded
    }
}
