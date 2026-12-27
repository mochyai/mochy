import MochyCore
import SwiftUI

extension FileSpaceRootView {
    // MARK: - Navigation, Escape & Preview Coordination

    func registerPreviewEscapeHandler() {
        let navRouter = router
        let filePreview = previewStore
        let cloudStore = store
        let priority = isDockedPreviewVisible
            ? EscapeHandlerPriority.dockedInspector
            : EscapeHandlerPriority.fullScreenInspector
        navRouter.registerEscapeHandler(
            id: previewEscapeId,
            priority: priority,
            tab: .cloudSpace
        ) { [weak navRouter, weak filePreview, weak cloudStore] in
            guard let navRouter,
                  navRouter.effectiveActiveTab == .cloudSpace,
                  let closing = navRouter.fileSpacePreviewFile else { return false }
            navRouter.closeFileSpacePreview()
            if filePreview?.currentFile == closing {
                filePreview?.close()
                cloudStore?.clearReferences()
            }
            return true
        }
    }

    func registerSearchEscapeHandler() {
        let navRouter = router
        let cloudStore = store
        let compactMode = isCompact
        navRouter.registerEscapeHandler(
            id: searchEscapeId,
            priority: EscapeHandlerPriority.searchSelection,
            tab: .cloudSpace
        ) { [weak navRouter, weak cloudStore] in
            guard let navRouter,
                  let cloudStore,
                  navRouter.effectiveActiveTab == .cloudSpace,
                  !navRouter.isGlobalSearchSuppressed,
                  navRouter.fileSpacePreviewFile == nil else { return false }
            if compactMode && navRouter.cloudSpacePath.isEmpty {
                return false
            }
            let norm = CloudSpacePathRules.normalize(cloudStore.currentPath)
            let hasStoreQuery = !cloudStore.snapshot(for: norm).searchQuery.isEmpty
            guard hasStoreQuery || isSearchVisibleInDetail else { return false }
            isSearchVisibleInDetail = false
            searchClearToken &+= 1
            if hasStoreQuery {
                cloudStore.setSearchQuery("", for: norm)
                Task { await cloudStore.loadDirectory(path: norm) }
            }
            return true
        }
    }

    func syncNavigationForSizeClass(isNowCompact: Bool) {
        if isNowCompact {
            router.cloudSpacePath = AppNavigationRouter.cloudSpaceRouteStack(for: activeDirectoryPath)
        } else if case .directory(let path) = router.cloudSpacePath.last {
            store.activatePath(CloudSpacePathRules.normalize(path))
        }
    }

    func openDirectory(_ rawPath: String) {
        let norm = CloudSpacePathRules.normalize(rawPath)
        store.activatePath(norm)
        expandAncestors(for: norm)
        if isCompact {
            router.cloudSpacePath = AppNavigationRouter.cloudSpaceRouteStack(for: norm)
        }
    }

    /// Derives the compact stack from the normalized path so drilling down appends
    /// and tapping `~` or an ancestor breadcrumb pops back cleanly instead of pushing `""`.
    func navigateFolderStack(to rawPath: String) {
        let norm = CloudSpacePathRules.normalize(rawPath)
        store.activatePath(norm)
        expandAncestors(for: norm)
        router.cloudSpacePath = AppNavigationRouter.cloudSpaceRouteStack(for: norm)
    }

    func expandAncestors(for path: String) {
        let segments = CloudSpacePathRules.split(path)
        guard segments.count > 1 else { return }
        Task {
            for idx in 1..<segments.count {
                let ancestor = segments[0..<idx].joined(separator: "/")
                if !store.expandedPaths.contains(ancestor) {
                    await store.toggleExpanded(path: ancestor)
                } else if store.childrenByPath[ancestor] == nil {
                    await store.loadDirectoryTree(path: ancestor)
                }
            }
        }
    }

    func openFilePreview(_ entry: CloudFile) {
        let preview = CloudSpaceFormatters.makePreviewFile(for: entry)
        router.openFileSpacePreview(preview)
    }

    func syncPreviewStoreIfNeeded() async {
        guard router.effectiveActiveTab == .cloudSpace, let file = router.fileSpacePreviewFile else { return }
        if store.activeReferenceFileId != file.id {
            async let loadTask: Void = previewStore.ensureLoaded(file)
            async let refsTask: Void = store.loadReferences(fileId: file.id)
            await loadTask
            await refsTask
        } else {
            await previewStore.ensureLoaded(file)
        }
    }

    func closePreview() {
        let closing = router.fileSpacePreviewFile
        router.closeFileSpacePreview()
        if let closing, previewStore.currentFile == closing {
            previewStore.close()
            store.clearReferences()
        }
    }

    func handleEntryDeleted(_ deleted: CloudFile) {
        guard let active = router.fileSpacePreviewFile else { return }
        let deletedPath = CloudSpacePathRules.normalize(deleted.path)
        let activePath = CloudSpacePathRules.normalize(active.path)
        let exactMatch = active.id == CloudSpaceFormatters.entryKey(deleted)
            || active.id == deleted.id
            || (!deletedPath.isEmpty && activePath == deletedPath)
        let ancestorMatch = deleted.isDir && (
            deletedPath.isEmpty
                || activePath == deletedPath
                || activePath.hasPrefix(deletedPath + "/")
        )
        if exactMatch || ancestorMatch {
            closePreview()
        }
    }

    func handleEntryMoved(_ entry: CloudFile, destPath: String) {
        guard let active = router.fileSpacePreviewFile else { return }
        let oldPath = CloudSpacePathRules.normalize(entry.path)
        let newPath = CloudSpacePathRules.normalize(destPath)
        let activePath = CloudSpacePathRules.normalize(active.path)

        if !entry.isDir {
            let matches = active.id == CloudSpaceFormatters.entryKey(entry)
                || active.id == entry.id
                || (!oldPath.isEmpty && activePath == oldPath)
            guard matches else { return }
            let destParent = CloudSpaceFormatters.parentDirectory(of: newPath)
            if let refreshed = store.snapshot(for: destParent).files.first(where: {
                CloudSpacePathRules.normalize($0.path) == newPath
            }) {
                router.openFileSpacePreview(CloudSpaceFormatters.makePreviewFile(for: refreshed))
                return
            }
            let newName = CloudSpacePathRules.split(newPath).last ?? active.name
            let kind = FilePreviewRules.inferPreviewKind(name: newName, contentType: active.contentType)
            router.openFileSpacePreview(
                PreviewFile(
                    source: .cloudSpace,
                    id: active.id,
                    name: newName,
                    path: newPath,
                    size: active.size,
                    contentType: active.contentType,
                    previewKind: kind,
                    previewable: kind != .unsupported
                )
            )
        } else if !oldPath.isEmpty && activePath.hasPrefix(oldPath + "/") {
            let suffix = String(activePath.dropFirst(oldPath.count))
            let updatedPath = newPath.isEmpty ? String(suffix.dropFirst()) : newPath + suffix
            var updated = active
            updated.path = updatedPath
            router.openFileSpacePreview(updated)
        }
    }
}
