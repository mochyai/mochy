import Foundation
import Observation

/// Pinned upload scope and destination path captured synchronously at pick time.
public struct CloudSpaceUploadTarget: Equatable, Sendable {
    public let path: String
    let scopeGeneration: UInt64
    let authContext: RequestAuthContext
}

/// Per-directory snapshot cached by normalized path so popped/underlying views retain
/// their own entries, breadcrumbs, and pagination state during interactive swipe-back.
public struct CloudSpaceDirectorySnapshot: Equatable, Sendable {
    public let path: String
    public var files: [CloudFile]
    public var total: Int
    public var page: Int
    public var pageSize: Int
    public var searchQuery: String
    public var isLoading: Bool
    public var loadError: String?

    public init(
        path: String,
        files: [CloudFile] = [],
        total: Int = 0,
        page: Int = 1,
        pageSize: Int = 100,
        searchQuery: String = "",
        isLoading: Bool = false,
        loadError: String? = nil
    ) {
        self.path = path
        self.files = files
        self.total = total
        self.page = page
        self.pageSize = pageSize
        self.searchQuery = searchQuery
        self.isLoading = isLoading
        self.loadError = loadError
    }

    public var totalPages: Int {
        max(1, Int(ceil(Double(total) / Double(max(1, pageSize)))))
    }

    public var breadcrumbs: [CloudSpaceBreadcrumb] {
        let parts = CloudSpacePathRules.split(path)
        return parts.enumerated().map { idx, name in
            CloudSpaceBreadcrumb(name: name, path: parts[0...idx].joined(separator: "/"))
        }
    }

    public func visibleFiles(showHidden: Bool) -> [CloudFile] {
        let filtered = files.filter { CloudSpacePathRules.isVisible($0, includeHidden: showHidden) }
        return CloudSpacePathRules.sortEntries(filtered, isRoot: path.isEmpty)
    }

    public func hiddenCount(showHidden: Bool) -> Int {
        guard !showHidden else { return 0 }
        return files.reduce(into: 0) { count, entry in
            if !CloudSpacePathRules.isVisible(entry, includeHidden: false) {
                count += 1
            }
        }
    }
}

@Observable
@MainActor
public final class CloudSpaceStore {
    public var actionError: String?
    public var pageSize: Int = 100
    public internal(set) var currentPath: String = ""
    public var showHidden: Bool = false
    public internal(set) var treeRevision: Int = 0
    public internal(set) var snapshotsByPath: [String: CloudSpaceDirectorySnapshot] = [:]

    public internal(set) var rootFolders: [CloudFile] = []
    public internal(set) var isLoadingRootTree: Bool = false
    public internal(set) var expandedPaths: Set<String> = []
    public internal(set) var childrenByPath: [String: [CloudFile]] = [:]

    public internal(set) var activeReferences: [FileReference] = []
    public internal(set) var activeReferenceFileId: String?
    public internal(set) var referencesLoading: Bool = false

    public internal(set) var isUploading: Bool = false
    public internal(set) var uploadDone: Int = 0
    public internal(set) var uploadTotal: Int = 0
    public private(set) var pendingModalDraft: FileSpacePendingModalDraft?
    public private(set) var activePickerIntent: FileSpaceActivePickerIntent?

    let client: CloudSpaceClient
    var scopeGeneration: UInt64 = 0
    var nextRequestID: UInt64 = 0
    var pathRequestIDs: [String: UInt64] = [:]
    var directoryRequestIDs: [String: UInt64] = [:]
    var referencesRequestID: UInt64 = 0
    var uploadGeneration: UInt64 = 0
    var activeUploadTasks: [UInt64: Task<[CloudFile], Error>] = [:]

    public init(session: AppSessionStore) {
        self.client = CloudSpaceClient(session: session.apiSession)
    }

    public init(client: CloudSpaceClient) {
        self.client = client
    }

    private var currentSnapshot: CloudSpaceDirectorySnapshot {
        snapshotsByPath[currentPath] ?? CloudSpaceDirectorySnapshot(path: currentPath, pageSize: pageSize)
    }

    public var files: [CloudFile] { currentSnapshot.files }
    public var isLoading: Bool { currentSnapshot.isLoading }
    public var loadError: String? { currentSnapshot.loadError }
    public var searchQuery: String { currentSnapshot.searchQuery }
    public var total: Int { currentSnapshot.total }
    public var page: Int { currentSnapshot.page }
    public var totalPages: Int { currentSnapshot.totalPages }
    public var breadcrumbs: [CloudSpaceBreadcrumb] { currentSnapshot.breadcrumbs }

    public var visibleFiles: [CloudFile] {
        currentSnapshot.visibleFiles(showHidden: showHidden)
    }

    public var hiddenCount: Int {
        currentSnapshot.hiddenCount(showHidden: showHidden)
    }

    public func snapshot(for rawPath: String) -> CloudSpaceDirectorySnapshot {
        let norm = CloudSpacePathRules.normalize(rawPath)
        return snapshotsByPath[norm] ?? CloudSpaceDirectorySnapshot(path: norm, pageSize: pageSize)
    }

    func invalidateSnapshot(for rawPath: String) {
        let norm = CloudSpacePathRules.normalize(rawPath)
        snapshotsByPath.removeValue(forKey: norm)
        pathRequestIDs.removeValue(forKey: norm)
        directoryRequestIDs.removeValue(forKey: norm)
    }

    func invalidateSnapshots(atOrUnder rawPath: String) {
        let norm = CloudSpacePathRules.normalize(rawPath)
        guard !norm.isEmpty else {
            snapshotsByPath.removeAll()
            pathRequestIDs.removeAll()
            directoryRequestIDs.removeAll()
            return
        }
        let prefix = norm + "/"
        let keep: (String) -> Bool = { key in key != norm && !key.hasPrefix(prefix) }
        snapshotsByPath = snapshotsByPath.filter { keep($0.key) }
        pathRequestIDs = pathRequestIDs.filter { keep($0.key) }
        directoryRequestIDs = directoryRequestIDs.filter { keep($0.key) }
    }

    func pruneTreeEntries(atOrUnder rawPath: String) {
        let norm = CloudSpacePathRules.normalize(rawPath)
        guard !norm.isEmpty else {
            expandedPaths.removeAll()
            childrenByPath.removeAll()
            return
        }
        let prefix = norm + "/"
        let keep: (String) -> Bool = { key in key != norm && !key.hasPrefix(prefix) }
        expandedPaths = expandedPaths.filter(keep)
        childrenByPath = childrenByPath.filter { keep($0.key) }
    }

    // MARK: - Modal Draft Continuity & Submit Lock

    @discardableResult
    public func setPendingModalDraft(_ draft: FileSpacePendingModalDraft?) -> Int {
        guard var draft else {
            pendingModalDraft = nil
            return 0
        }
        let nextRevision: Int
        if let existing = pendingModalDraft, existing.sessionId == draft.sessionId {
            nextRevision = existing.revision &+ 1
        } else {
            nextRevision = max(1, draft.revision &+ 1)
        }
        draft.revision = nextRevision
        pendingModalDraft = draft
        return nextRevision
    }

    public func setModalSubmitting(_ submitting: Bool, for sessionId: UUID? = nil) {
        guard var current = pendingModalDraft else { return }
        if let sessionId, current.sessionId != sessionId { return }
        current.isSubmitting = submitting
        pendingModalDraft = current
    }

    @discardableResult
    public func clearPendingModalDraft(
        ifMatching sessionId: UUID? = nil,
        expectedRevision: Int? = nil
    ) -> Bool {
        guard let current = pendingModalDraft else { return false }
        if let sessionId, current.sessionId != sessionId { return false }
        if let expectedRevision, current.revision != expectedRevision { return false }
        pendingModalDraft = nil
        return true
    }

    public func presentUploadPicker(_ kind: FileSpaceUploadPickerKind, targetDirectory: String? = nil) {
        let normalized = CloudSpacePathRules.normalize(targetDirectory ?? currentPath)
        activePickerIntent = FileSpaceActivePickerIntent(kind: kind, targetDirectory: normalized)
    }

    public func dismissUploadPicker(ifMatching kind: FileSpaceUploadPickerKind? = nil) {
        if let kind, activePickerIntent?.kind != kind { return }
        activePickerIntent = nil
    }

    func allocateRequestID() -> UInt64 {
        nextRequestID &+= 1
        return nextRequestID
    }

    func isActiveScope(_ capturedScope: UInt64, auth: RequestAuthContext?) -> Bool {
        guard scopeGeneration == capturedScope else { return false }
        if let auth {
            return client.currentAuthContext() == auth
        }
        return true
    }

    public func captureUploadTarget(path rawPath: String? = nil) -> CloudSpaceUploadTarget? {
        guard let auth = client.currentAuthContext() else { return nil }
        return CloudSpaceUploadTarget(
            path: CloudSpacePathRules.normalize(rawPath ?? currentPath),
            scopeGeneration: scopeGeneration,
            authContext: auth
        )
    }

    public func isCurrentUploadTarget(_ target: CloudSpaceUploadTarget) -> Bool {
        isActiveScope(target.scopeGeneration, auth: target.authContext)
    }

    // MARK: - Navigation & Listing

    public func navigateTo(_ path: String) {
        let norm = CloudSpacePathRules.normalize(path)
        currentPath = norm
        actionError = nil
        if snapshotsByPath[norm] == nil {
            snapshotsByPath[norm] = CloudSpaceDirectorySnapshot(path: norm, pageSize: pageSize)
        }
    }

    /// Re-points `currentPath` to a visible directory without clearing its cached snapshot.
    public func activatePath(_ path: String) {
        let norm = CloudSpacePathRules.normalize(path)
        currentPath = norm
    }

    public func navigateUp() {
        var parts = CloudSpacePathRules.split(currentPath)
        guard !parts.isEmpty else { return }
        parts.removeLast()
        navigateTo(parts.joined(separator: "/"))
    }

    public func setSearchQuery(_ query: String, for rawPath: String? = nil) {
        let norm = CloudSpacePathRules.normalize(rawPath ?? currentPath)
        var snap = snapshotsByPath[norm] ?? CloudSpaceDirectorySnapshot(path: norm, pageSize: pageSize)
        snap.searchQuery = query
        snap.page = 1
        snapshotsByPath[norm] = snap
    }

    public func setPage(_ nextPage: Int, for rawPath: String? = nil) {
        let norm = CloudSpacePathRules.normalize(rawPath ?? currentPath)
        var snap = snapshotsByPath[norm] ?? CloudSpaceDirectorySnapshot(path: norm, pageSize: pageSize)
        snap.pageSize = pageSize
        snap.page = max(1, min(nextPage, snap.totalPages))
        snapshotsByPath[norm] = snap
    }

    public func loadCurrentDirectory() async {
        await loadDirectory(path: currentPath)
    }

    public func loadDirectory(path rawPath: String) async {
        let norm = CloudSpacePathRules.normalize(rawPath)
        let capturedScope = scopeGeneration
        let capturedAuth = client.currentAuthContext()
        let requestID = allocateRequestID()
        pathRequestIDs[norm] = requestID

        var snap = snapshotsByPath[norm] ?? CloudSpaceDirectorySnapshot(path: norm, pageSize: pageSize)
        snap.pageSize = pageSize
        snap.isLoading = true
        snap.loadError = nil
        snapshotsByPath[norm] = snap

        defer {
            if isActiveScope(capturedScope, auth: capturedAuth),
               pathRequestIDs[norm] == requestID,
               var current = snapshotsByPath[norm] {
                current.isLoading = false
                snapshotsByPath[norm] = current
            }
        }

        do {
            let offset = max(0, (snap.page - 1) * snap.pageSize)
            let response = try await client.fetchFiles(
                query: snap.searchQuery.isEmpty ? nil : snap.searchQuery,
                limit: snap.pageSize,
                offset: offset,
                path: norm.isEmpty ? nil : norm
            )
            guard isActiveScope(capturedScope, auth: capturedAuth),
                  pathRequestIDs[norm] == requestID else { return }
            snap.files = response.files
            snap.total = response.total
            snap.isLoading = false
            snap.loadError = nil
            snapshotsByPath[norm] = snap
        } catch {
            if error is CancellationError { return }
            guard isActiveScope(capturedScope, auth: capturedAuth),
                  pathRequestIDs[norm] == requestID else { return }
            snap.isLoading = false
            snap.loadError = error.localizedDescription
            snapshotsByPath[norm] = snap
        }
    }

    public func resetForScopeChange() {
        scopeGeneration &+= 1
        let tasks = activeUploadTasks.values
        activeUploadTasks.removeAll()
        for task in tasks {
            task.cancel()
        }
        uploadGeneration &+= 1
        pathRequestIDs.removeAll()
        directoryRequestIDs.removeAll()
        referencesRequestID = allocateRequestID()
        snapshotsByPath.removeAll()
        actionError = nil
        currentPath = ""
        showHidden = false
        rootFolders = []
        isLoadingRootTree = false
        expandedPaths.removeAll()
        childrenByPath.removeAll()
        activeReferences = []
        activeReferenceFileId = nil
        referencesLoading = false
        isUploading = false
        uploadDone = 0
        uploadTotal = 0
        pendingModalDraft = nil
        activePickerIntent = nil
    }
}
