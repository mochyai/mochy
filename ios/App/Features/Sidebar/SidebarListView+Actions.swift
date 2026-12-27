import MochyCore
import SwiftUI

extension SidebarListView {
    // MARK: - Escape & Actions

    func registerSearchEscapeHandler() {
        let navRouter = router
        let isRegularShell = adaptiveMetrics.isRegularShell
        let isOverlayMasterOpen = adaptiveMetrics.prefersOverlayMasterWhenExpanded
            && !navRouter.isMasterCollapsed(for: .chat)
        let priority = isOverlayMasterOpen
            ? EscapeHandlerPriority.overlayMasterSearch
            : EscapeHandlerPriority.searchSelection
        navRouter.registerEscapeHandler(
            id: searchEscapeId,
            priority: priority,
            tab: .chat
        ) { [weak navRouter] in
            guard let navRouter,
                  navRouter.effectiveActiveTab == .chat,
                  !navRouter.isGlobalSearchSuppressed,
                  renameTarget == nil else { return false }
            if !isRegularShell && !navRouter.chatPath.isEmpty {
                return false
            }
            guard !searchQuery.isEmpty || searchFocused else { return false }
            searchQuery = ""
            searchFocused = false
            openRowId = nil
            return true
        }
    }

    func toggleLine(_ key: String) {
        let mutate = {
            if expandedLines.remove(key) == nil {
                expandedLines.insert(key)
            }
        }
        if reduceMotion {
            mutate()
        } else {
            withAnimation(MochyMotion.layout) { mutate() }
        }
    }

    func handleTogglePin(branchId: String, willPin: Bool) async {
        if willPin && !reduceMotion { pendingPinIds.insert(branchId) }
        let ok = await activity.togglePin(branchId: branchId, listStore: listStore)
        guard ok && willPin && !reduceMotion else {
            pendingPinIds.remove(branchId)
            animatingPinIds.remove(branchId)
            return
        }
        defer { pendingPinIds.remove(branchId); animatingPinIds.remove(branchId) }
        do {
            try await Task.sleep(for: .milliseconds(260))
            pendingPinIds.remove(branchId)
            animatingPinIds.insert(branchId)
            try await Task.sleep(for: .milliseconds(420))
        } catch { return }
    }

    func commitRename() {
        if let target = renameTarget {
            let title = renameDraft.trimmingCharacters(in: .whitespacesAndNewlines)
            if !title.isEmpty {
                Task { await activity.rename(branchId: target.branchId, title: title, listStore: listStore) }
            }
        }
        renameTarget = nil
    }

    func autoFillShortFilteredListIfNeeded() async {
        guard !isSearching, hideSubagents, listStore.hasMoreActivities, !listStore.isLoadingMore else {
            return
        }
        let visibleRowCount = listItems.reduce(into: 0) { count, item in
            if case .row = item { count += 1 }
        }
        if visibleRowCount < 12 {
            await listStore.loadMore()
        }
    }

    func consumePendingSearchFocusIfNeeded() {
        guard router.consumePendingSearchFocus() else { return }
        searchFocused = true
        focusSearchTask?.cancel()
        focusSearchTask = Task { @MainActor in
            await Task.yield()
            guard !Task.isCancelled else { return }
            searchFocused = true
        }
    }

    func collapseOverlayMasterIfNeeded() {
        guard adaptiveMetrics.prefersOverlayMasterWhenExpanded else { return }
        router.collapseRegularMaster(for: .chat, reduceMotion: reduceMotion)
    }

    func scrollToTop(proxy: ScrollViewProxy) {
        if reduceMotion {
            proxy.scrollTo(topAnchorId, anchor: .top)
        } else {
            withAnimation(MochyMotion.layout) {
                proxy.scrollTo(topAnchorId, anchor: .top)
            }
        }
    }
}
