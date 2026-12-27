import Foundation

extension ConversationListStore {
    // MARK: - Initial Load & Cursor Pagination

    public func load() async {
        isLoading = true
        errorMessage = nil
        defer { isLoading = false }

        do {
            let snapshot = try await feedClient.fetchActivityList(limit: Self.pageLimit)
            applySnapshot(snapshot, authoritative: true)
        } catch {
            if error is CancellationError { return }
            errorMessage = error.localizedDescription
        }
    }

    public func loadMore() async {
        guard !isLoadingMore, hasMoreActivities, let cursor = nextCursor, !cursor.isEmpty else { return }
        isLoadingMore = true
        defer { isLoadingMore = false }

        do {
            let page = try await feedClient.fetchActivityList(limit: Self.pageLimit, after: cursor)
            for (treeId, entry) in page.trees {
                applyTree(treeId: treeId, entry: entry)
            }
            nextCursor = page.nextCursor
            hasMoreActivities = !(page.nextCursor ?? "").isEmpty
            rebuildList()
            persistCachedList()
        } catch {
            if error is CancellationError { return }
        }
    }

    // MARK: - Activity SSE Stream (`POST /api/activity/stream`)

    public func startFeed() {
        stopFeed()
        beginFeedStream()
    }

    private func beginFeedStream() {
        feedStatus = .syncing
        feedTask = Task { [weak self] in
            var backoffMs: Int = 1000
            while !Task.isCancelled {
                guard let self else { return }
                do {
                    let stream = try self.feedClient.streamActivity(
                        limit: Self.pageLimit,
                        known: self.treeVersions,
                        sseClient: self.sseClient
                    )
                    for try await sseEvent in stream {
                        if Task.isCancelled { break }
                        self.lastEventAt = Date()
                        if let parsed = ActivityStreamHelper.parseEvent(sseEvent) {
                            await self.handleStreamEvent(parsed)
                            if case .snapshot = parsed {
                                backoffMs = 1000
                            }
                        }
                    }
                    if !Task.isCancelled {
                        self.feedStatus = .syncing
                        self.resolveSyncWaiters()
                    }
                } catch MochyAPIError.notAuthenticated {
                    self.feedStatus = .offline
                    self.resolveSyncWaiters()
                    return
                } catch let sseErr as SSEError {
                    if case .httpStatus(let code, _) = sseErr, code == 401 || code == 403 {
                        self.feedStatus = .offline
                        self.resolveSyncWaiters()
                        return
                    }
                    self.feedStatus = .offline
                    self.resolveSyncWaiters()
                } catch {
                    if Task.isCancelled { break }
                    self.feedStatus = .offline
                    self.resolveSyncWaiters()
                }
                if Task.isCancelled { break }
                do {
                    try await Task.sleep(for: .milliseconds(backoffMs))
                } catch {
                    break
                }
                backoffMs = min(backoffMs * 2, 4000)
            }
        }
    }

    public func stopFeed() {
        feedTask?.cancel()
        feedTask = nil
        feedStatus = .idle
        resolveSyncWaiters()
    }

    /// Reconnects `POST /api/activity/stream` and waits for the authoritative `snapshot` (or failure).
    public func syncFeed() async {
        guard !manualSyncing else { return }
        manualSyncing = true
        defer { manualSyncing = false }

        await withCheckedContinuation { (continuation: CheckedContinuation<Void, Never>) in
            stopFeed()
            syncWaiters.append(continuation)
            beginFeedStream()
        }
    }

    /// Reconnects on foreground if offline, stopped, or silent for >= 20 seconds.
    public func handleForeground() {
        guard case .ready = session.state else { return }
        if feedStatus == .offline || feedTask == nil {
            startFeed()
            return
        }
        if let lastEventAt, Date().timeIntervalSince(lastEventAt) >= Self.silentReconnectThresholdSeconds {
            startFeed()
        }
    }

    // MARK: - Server Search (`?q=...&limit=100` with `previous_titles`)

    public func search(query: String, limit: Int = 100) async {
        let trimmed = query.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else {
            searchItems = []
            searchResults = []
            searchError = nil
            isSearching = false
            return
        }
        isSearching = true
        searchError = nil
        defer { isSearching = false }

        do {
            let results = try await treeClient.searchConversations(query: trimmed, limit: limit)
            if Task.isCancelled { return }
            searchItems = results
            searchResults = results.map { ConversationSummary(branch: $0.branch, endedRunIDs: endedRunIDs) }
            searchError = nil
        } catch {
            if error is CancellationError { return }
            searchItems = []
            searchResults = []
            searchError = (feedStatus == .offline || isTransportError(error)) ? .offline : .failed
            errorMessage = error.localizedDescription
        }
    }

    // MARK: - Stream Event Processing

    private func handleStreamEvent(_ event: ActivityStreamEvent) async {
        switch event {
        case .snapshot(let trees, let cursor):
            feedStatus = .live
            applyAuthoritativeDeltas(trees: trees, nextCursor: cursor)
            resolveSyncWaiters()
        case .trees(let deltas):
            feedStatus = .live
            applyTreeDeltas(deltas)
        case .prefChanged, .presetsChanged, .branchSelectionChanged:
            await onPreferenceEvent?(event)
        }
    }

    func applyAuthoritativeDeltas(trees: [String: ActivityTreeDelta], nextCursor cursor: String?) {
        let present = Set(trees.keys)
        for existing in Array(branchesByTree.keys) where !present.contains(existing) {
            branchesByTree.removeValue(forKey: existing)
            treeVersions.removeValue(forKey: existing)
        }
        nextCursor = cursor
        hasMoreActivities = !(cursor ?? "").isEmpty
        applyTreeDeltas(trees)
    }

    func applyTreeDeltas(_ deltas: [String: ActivityTreeDelta]) {
        for (treeId, delta) in deltas {
            if delta.deleted {
                branchesByTree.removeValue(forKey: treeId)
                treeVersions.removeValue(forKey: treeId)
                continue
            }
            if delta.unchanged { continue }
            if let currentVersion = treeVersions[treeId], delta.version < currentVersion {
                continue
            }
            treeVersions[treeId] = delta.version
            if delta.branches.isEmpty {
                branchesByTree.removeValue(forKey: treeId)
            } else {
                branchesByTree[treeId] = delta.branches
            }
        }
        rebuildList()
        persistCachedList()
    }
}
