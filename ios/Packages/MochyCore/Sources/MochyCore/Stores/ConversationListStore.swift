import Foundation
import Observation
import os

public enum ActivityFeedStatus: String, Equatable, Sendable {
    case idle
    case live
    case syncing
    case offline
}

/// Search failure kinds matching `web/src/features/chat/composables/useSidebarSearch.ts`.
public enum ActivitySearchErrorKind: Equatable, Sendable {
    case offline
    case failed

    public var message: String {
        switch self {
        case .offline: "当前未连接，无法搜索历史对话"
        case .failed: "搜索失败，请稍后重试"
        }
    }
}

/// Sole source of truth for conversation activity: owns `POST /api/activity/stream`
/// (incremental `known` versions, `pref-changed` / `presetsChanged` dispatch),
/// cursor pagination (`GET /api/activity/list?after=...`), `previous_titles` search,
/// subagent-retaining tree storage, and optimistic branch mutations.
@Observable
@MainActor
public final class ConversationListStore {
    public static let pageLimit = ActivityStreamHelper.defaultPageLimit
    static let silentReconnectThresholdSeconds: TimeInterval = 20
    private static let logger = Logger(subsystem: "ai.mochy.ios", category: "ConversationListStore")

    /// Non-subagent conversations sorted by pinned -> updatedAt -> branchId.
    public internal(set) var conversations: [ConversationSummary] = []
    /// All branches (including subagent branches) sorted by pinned -> updatedAt -> branchId.
    public internal(set) var allBranches: [ConversationSummary] = []
    /// Server search hits preserving `previous_titles`.
    public internal(set) var searchItems: [ActivitySearchResultItem] = []
    public internal(set) var searchResults: [ConversationSummary] = []
    public internal(set) var searchError: ActivitySearchErrorKind?
    public internal(set) var isLoading: Bool = false
    public internal(set) var isSearching: Bool = false
    public internal(set) var isLoadingMore: Bool = false
    public internal(set) var hasMoreActivities: Bool = false
    public internal(set) var manualSyncing: Bool = false
    public internal(set) var feedStatus: ActivityFeedStatus = .idle
    public internal(set) var errorMessage: String?

    public var lastOpenedBranchId: String? {
        didSet {
            if !suppressLastBranchPersist {
                persistLastOpenedBranch()
            }
        }
    }

    /// Invoked on `pref-changed`, `presetsChanged`, or `branchSelectionChanged` SSE events.
    public var onPreferenceEvent: (@MainActor (ActivityStreamEvent) async -> Void)?

    let session: AppSessionStore
    let feedClient: ActivityFeedClient
    let treeClient: ConversationTreeClient
    let sseClient: SSEClient
    let userDefaults: UserDefaults
    let storageKeyPrefix: String

    var treeVersions: [String: Int64] = [:]
    var branchesByTree: [String: [BranchBrief]] = [:]
    var knownBranchTrees: [String: String] = [:]
    var endedRunIDs: Set<String> = []
    var nextCursor: String?
    var feedTask: Task<Void, Never>?
    var lastEventAt: Date?
    var syncWaiters: [CheckedContinuation<Void, Never>] = []
    private var suppressLastBranchPersist = false

    public init(
        session: AppSessionStore,
        sseClient: SSEClient? = nil,
        userDefaults: UserDefaults = .standard,
        storageKeyPrefix: String = "mochy.ios"
    ) {
        self.session = session
        self.feedClient = ActivityFeedClient(session: session.apiSession)
        self.treeClient = ConversationTreeClient(session: session.apiSession)
        self.sseClient = sseClient ?? SSEClient(session: session.apiSession, keepaliveTimeout: .seconds(20))
        self.userDefaults = userDefaults
        self.storageKeyPrefix = storageKeyPrefix
        restoreCachedState()
    }

    // MARK: - Snapshot & Scope Reset

    /// Marks a run as locally finished so a lagging activity feed does not report it as running.
    public func markRunEnded(runId: String) {
        guard !runId.isEmpty else { return }
        endedRunIDs.insert(runId)
        rebuildList()
    }

    public func recordSelectedSearchResult(_ item: ActivitySearchResultItem) {
        if !item.branch.treeId.isEmpty {
            knownBranchTrees[item.branch.branchId] = item.branch.treeId
        }
    }

    public func treeId(forBranchId branchId: String) -> String? {
        knownBranchTrees[branchId]
    }

    public func applySnapshot(_ snapshot: ActivitySnapshotResponse, authoritative: Bool) {
        if authoritative {
            let presentTreeIds = Set(snapshot.trees.keys)
            for existingTreeId in Array(branchesByTree.keys) where !presentTreeIds.contains(existingTreeId) {
                branchesByTree.removeValue(forKey: existingTreeId)
                treeVersions.removeValue(forKey: existingTreeId)
            }
            nextCursor = snapshot.nextCursor
            hasMoreActivities = !(snapshot.nextCursor ?? "").isEmpty
        }
        for (treeId, entry) in snapshot.trees {
            applyTree(treeId: treeId, entry: entry)
        }
        rebuildList()
        persistCachedList()
    }

    public func applyTree(treeId: String, entry: ActivityTreeEntry) {
        if let currentVersion = treeVersions[treeId], entry.version < currentVersion {
            return
        }
        treeVersions[treeId] = entry.version
        if entry.branches.isEmpty {
            branchesByTree.removeValue(forKey: treeId)
        } else {
            branchesByTree[treeId] = entry.branches
        }
    }

    public func resetForScopeChange() {
        stopFeed()
        conversations = []
        allBranches = []
        searchItems = []
        searchResults = []
        searchError = nil
        treeVersions = [:]
        branchesByTree = [:]
        knownBranchTrees = [:]
        endedRunIDs = []
        nextCursor = nil
        hasMoreActivities = false
        isLoadingMore = false
        lastEventAt = nil
        errorMessage = nil
        suppressLastBranchPersist = true
        lastOpenedBranchId = nil
        suppressLastBranchPersist = false
        restoreCachedState()
    }

    public func reset() {
        stopFeed()
        conversations = []
        allBranches = []
        searchItems = []
        searchResults = []
        searchError = nil
        treeVersions = [:]
        branchesByTree = [:]
        knownBranchTrees = [:]
        endedRunIDs = []
        nextCursor = nil
        hasMoreActivities = false
        isLoadingMore = false
        lastEventAt = nil
        errorMessage = nil
        lastOpenedBranchId = nil
        if let key = cacheKey {
            userDefaults.removeObject(forKey: key)
        }
    }

    // MARK: - Persistence & Rebuild

    func rebuildList() {
        var all: [ConversationSummary] = []
        for list in branchesByTree.values {
            for branch in list {
                if !branch.treeId.isEmpty {
                    knownBranchTrees[branch.branchId] = branch.treeId
                }
                all.append(ConversationSummary(branch: branch, endedRunIDs: endedRunIDs))
            }
        }
        all.sort { lhs, rhs in
            if lhs.pinned != rhs.pinned { return lhs.pinned && !rhs.pinned }
            if lhs.updatedAt != rhs.updatedAt { return lhs.updatedAt > rhs.updatedAt }
            return lhs.branchId > rhs.branchId
        }
        allBranches = all
        conversations = all.filter { !$0.isSubagent }
    }

    private var accountScopeKey: String? {
        guard let server = session.activeServer else { return nil }
        let sub = session.state.user?.sub ?? server.lastUser?.sub ?? "anon"
        return "\(server.id.uuidString).\(sub)"
    }

    private var cacheKey: String? {
        accountScopeKey.map { "\(storageKeyPrefix).conversations.\($0).v1" }
    }

    private var lastBranchKey: String? {
        accountScopeKey.map { "\(storageKeyPrefix).lastBranch.\($0).v1" }
    }

    private func restoreCachedState() {
        suppressLastBranchPersist = true
        lastOpenedBranchId = lastBranchKey.flatMap { userDefaults.string(forKey: $0) }
        suppressLastBranchPersist = false
        guard let key = cacheKey,
              let data = userDefaults.data(forKey: key) else {
            return
        }
        let cached: [BranchBrief]
        do {
            cached = try MochyJSON.makeDecoder().decode([BranchBrief].self, from: data)
        } catch {
            Self.logger.debug("Ignoring corrupted conversation list cache: \(error.localizedDescription)")
            return
        }
        var grouped: [String: [BranchBrief]] = [:]
        for branch in cached {
            grouped[branch.treeId, default: []].append(branch)
        }
        branchesByTree = grouped
        rebuildList()
    }

    func persistCachedList() {
        guard let key = cacheKey else { return }
        let branches = allBranches.map(\.branch)
        do {
            let data = try MochyJSON.makeEncoder().encode(branches)
            userDefaults.set(data, forKey: key)
        } catch {
            Self.logger.error("Failed to persist conversation list cache: \(error.localizedDescription)")
        }
    }

    private func persistLastOpenedBranch() {
        guard let key = lastBranchKey else { return }
        if let branchId = lastOpenedBranchId, !branchId.isEmpty {
            userDefaults.set(branchId, forKey: key)
        } else {
            userDefaults.removeObject(forKey: key)
        }
    }
}
