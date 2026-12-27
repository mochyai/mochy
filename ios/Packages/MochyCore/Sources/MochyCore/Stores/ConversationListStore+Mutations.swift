import Foundation

extension ConversationListStore {
    // MARK: - Branch Mutations

    @discardableResult
    public func togglePin(branchId: String) async -> Bool {
        errorMessage = nil
        guard let current = branchSnapshot(branchId: branchId) else { return false }
        let nextPinned = !current.pinned
        updateBranchLocally(branchId: branchId) { $0.pinned = nextPinned }

        do {
            try await feedClient.setBranchPinned(branchId: branchId, pinned: nextPinned)
            return true
        } catch {
            updateBranchLocally(branchId: branchId) { $0.pinned = !nextPinned }
            errorMessage = error.localizedDescription
            return false
        }
    }

    @discardableResult
    public func rename(branchId: String, title: String) async -> Bool {
        errorMessage = nil
        let trimmed = title.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return false }
        let oldTitle = branchSnapshot(branchId: branchId)?.title
        updateBranchLocally(branchId: branchId) { $0.title = trimmed }

        do {
            try await feedClient.renameBranch(branchId: branchId, title: trimmed)
            return true
        } catch {
            if let oldTitle {
                updateBranchLocally(branchId: branchId) { $0.title = oldTitle }
            }
            errorMessage = error.localizedDescription
            return false
        }
    }

    @discardableResult
    public func markRead(branchId: String) async -> Bool {
        errorMessage = nil
        guard let snapshot = branchSnapshot(branchId: branchId) else { return false }
        let upTo = max(snapshot.pathEnd, snapshot.readUpTo)
        updateBranchLocally(branchId: branchId) {
            $0.hasUnread = false
            $0.markedUnread = false
            $0.readUpTo = upTo
            $0.unreadRuns = []
        }

        do {
            try await feedClient.markBranchRead(branchId: branchId, upTo: upTo)
            return true
        } catch {
            restoreBranchLocally(snapshot)
            if error is CancellationError { return false }
            errorMessage = error.localizedDescription
            return false
        }
    }

    @discardableResult
    public func markUnread(branchId: String) async -> Bool {
        errorMessage = nil
        let snapshot = branchSnapshot(branchId: branchId)
        updateBranchLocally(branchId: branchId) {
            $0.hasUnread = true
            $0.markedUnread = true
        }
        do {
            try await feedClient.markBranchUnread(branchId: branchId)
            return true
        } catch {
            if let snapshot { restoreBranchLocally(snapshot) }
            if error is CancellationError { return false }
            errorMessage = error.localizedDescription
            return false
        }
    }

    @discardableResult
    public func deleteBranch(branchId: String) async -> Bool {
        errorMessage = nil
        do {
            try await feedClient.deleteBranch(branchId: branchId)
            removeBranchLocally(branchId: branchId)
            searchItems.removeAll(where: { $0.branch.branchId == branchId })
            searchResults.removeAll(where: { $0.branchId == branchId })
            if lastOpenedBranchId == branchId {
                lastOpenedBranchId = nil
            }
            return true
        } catch {
            if error is CancellationError { return false }
            errorMessage = error.localizedDescription
            return false
        }
    }

    // MARK: - Internal Helpers

    func branchSnapshot(branchId: String) -> BranchBrief? {
        for list in branchesByTree.values {
            if let found = list.first(where: { $0.branchId == branchId }) {
                return found
            }
        }
        return nil
    }

    func updateBranchLocally(branchId: String, mutate: (inout BranchBrief) -> Void) {
        for (treeId, var list) in branchesByTree {
            if let idx = list.firstIndex(where: { $0.branchId == branchId }) {
                mutate(&list[idx])
                branchesByTree[treeId] = list
                rebuildList()
                persistCachedList()
                return
            }
        }
    }

    func restoreBranchLocally(_ branch: BranchBrief) {
        updateBranchLocally(branchId: branch.branchId) { $0 = branch }
    }

    func removeBranchLocally(branchId: String) {
        for (treeId, var list) in branchesByTree {
            if let idx = list.firstIndex(where: { $0.branchId == branchId }) {
                list.remove(at: idx)
                if list.isEmpty {
                    branchesByTree.removeValue(forKey: treeId)
                } else {
                    branchesByTree[treeId] = list
                }
                rebuildList()
                persistCachedList()
                return
            }
        }
    }

    func resolveSyncWaiters() {
        guard !syncWaiters.isEmpty else { return }
        let waiters = syncWaiters
        syncWaiters.removeAll()
        for waiter in waiters {
            waiter.resume()
        }
    }

    func isTransportError(_ error: Error) -> Bool {
        if let apiError = error as? MochyAPIError {
            return apiError.isTransportOrRecoverable
        }
        return (error as NSError).domain == NSURLErrorDomain
    }
}
