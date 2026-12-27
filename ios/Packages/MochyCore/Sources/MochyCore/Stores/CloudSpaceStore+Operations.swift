import Foundation

extension CloudSpaceStore {
    // MARK: - Directory Tree

    public func loadDirectoryTree(path: String = "") async {
        let norm = CloudSpacePathRules.normalize(path)
        let capturedScope = scopeGeneration
        let capturedAuth = client.currentAuthContext()
        let requestID = allocateRequestID()
        directoryRequestIDs[norm] = requestID
        if norm.isEmpty && rootFolders.isEmpty {
            isLoadingRootTree = true
        }
        defer {
            if norm.isEmpty,
               isActiveScope(capturedScope, auth: capturedAuth),
               directoryRequestIDs[norm] == requestID {
                isLoadingRootTree = false
            }
        }

        do {
            var collected: [CloudFile] = []
            var offset = 0
            let limit = 100
            for _ in 0..<50 {
                let pageResp = try await client.fetchFiles(
                    query: nil,
                    limit: limit,
                    offset: offset,
                    path: norm.isEmpty ? nil : norm
                )
                guard isActiveScope(capturedScope, auth: capturedAuth),
                      directoryRequestIDs[norm] == requestID else { return }
                collected.append(contentsOf: pageResp.files.filter(\.isDir))
                offset += pageResp.files.count
                if pageResp.files.count < limit || offset >= pageResp.total {
                    break
                }
            }
            guard isActiveScope(capturedScope, auth: capturedAuth),
                  directoryRequestIDs[norm] == requestID else { return }
            let sorted = CloudSpacePathRules.sortEntries(collected, isRoot: norm.isEmpty)
            if norm.isEmpty {
                rootFolders = sorted
            } else {
                childrenByPath[norm] = sorted
            }
        } catch {
            // Preserve previous cached tree on transient errors.
        }
    }

    public func toggleExpanded(path: String) async {
        let norm = CloudSpacePathRules.normalize(path)
        if expandedPaths.contains(norm) {
            expandedPaths.remove(norm)
        } else {
            expandedPaths.insert(norm)
            await loadDirectoryTree(path: norm)
        }
    }

    public func refreshTree() async {
        let capturedScope = scopeGeneration
        let capturedAuth = client.currentAuthContext()
        let paths = Array(expandedPaths)
        treeRevision &+= 1
        await loadDirectoryTree(path: "")
        for path in paths {
            guard isActiveScope(capturedScope, auth: capturedAuth) else { return }
            await loadDirectoryTree(path: path)
        }
    }

    // MARK: - Mutations

    @discardableResult
    public func createFolder(name: String, path rawPath: String? = nil) async throws -> CloudFile {
        let targetPath = CloudSpacePathRules.normalize(rawPath ?? currentPath)
        let capturedScope = scopeGeneration
        let capturedAuth = client.currentAuthContext()
        actionError = nil
        let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
        let fullPath = targetPath.isEmpty ? trimmed : "\(targetPath)/\(trimmed)"
        do {
            let created = try await client.createFolder(path: fullPath)
            guard isActiveScope(capturedScope, auth: capturedAuth) else { return created }
            await loadDirectory(path: targetPath)
            guard isActiveScope(capturedScope, auth: capturedAuth) else { return created }
            await refreshTree()
            return created
        } catch {
            if isActiveScope(capturedScope, auth: capturedAuth) {
                actionError = error.localizedDescription
            }
            throw error
        }
    }

    @discardableResult
    public func uploadFiles(
        _ items: [(data: Data, filename: String, mimeType: String)],
        path rawPath: String? = nil
    ) async throws -> [CloudFile] {
        guard !items.isEmpty else { return [] }
        guard let target = captureUploadTarget(path: rawPath) else {
            throw MochyAPIError.notAuthenticated
        }
        return try await uploadFiles(items, to: target)
    }

    @discardableResult
    public func uploadFiles(
        _ items: [(data: Data, filename: String, mimeType: String)],
        to target: CloudSpaceUploadTarget
    ) async throws -> [CloudFile] {
        guard !items.isEmpty else { return [] }
        guard isCurrentUploadTarget(target) else {
            throw CancellationError()
        }
        let pinnedAuth = target.authContext
        let targetPath = CloudSpacePathRules.normalize(target.path)
        let capturedScope = target.scopeGeneration
        uploadGeneration &+= 1
        let thisUploadID = uploadGeneration
        actionError = nil
        isUploading = true
        uploadDone = 0
        uploadTotal = items.count

        let task = Task<[CloudFile], Error> { @MainActor [weak self] in
            guard let self else { throw CancellationError() }
            var uploaded: [CloudFile] = []
            for item in items {
                try Task.checkCancellation()
                guard self.isActiveScope(capturedScope, auth: pinnedAuth) else {
                    throw CancellationError()
                }
                let file = try await self.client.uploadFile(
                    data: item.data,
                    filename: item.filename,
                    mimeType: item.mimeType,
                    path: targetPath.isEmpty ? nil : targetPath,
                    expectedAuth: pinnedAuth
                )
                guard self.isActiveScope(capturedScope, auth: pinnedAuth) else {
                    throw CancellationError()
                }
                uploaded.append(file)
                if self.uploadGeneration == thisUploadID {
                    self.uploadDone += 1
                }
            }
            return uploaded
        }
        activeUploadTasks[thisUploadID] = task

        defer {
            activeUploadTasks.removeValue(forKey: thisUploadID)
            if isActiveScope(capturedScope, auth: pinnedAuth),
               uploadGeneration == thisUploadID {
                isUploading = false
            }
        }

        do {
            let uploaded = try await withTaskCancellationHandler {
                try await task.value
            } onCancel: {
                task.cancel()
            }
            guard isActiveScope(capturedScope, auth: pinnedAuth) else {
                return uploaded
            }
            await loadDirectory(path: targetPath)
            guard isActiveScope(capturedScope, auth: pinnedAuth) else {
                return uploaded
            }
            await refreshTree()
            return uploaded
        } catch {
            if !(error is CancellationError), isActiveScope(capturedScope, auth: pinnedAuth) {
                actionError = error.localizedDescription
            }
            throw error
        }
    }

    @discardableResult
    public func move(_ entry: CloudFile, to destPath: String, path rawPath: String? = nil) async throws -> Bool {
        let targetPath = CloudSpacePathRules.normalize(rawPath ?? currentPath)
        let normalizedDest = CloudSpacePathRules.normalize(destPath)
        let destParts = CloudSpacePathRules.split(normalizedDest)
        let destParent = destParts.count > 1 ? destParts.dropLast().joined(separator: "/") : ""
        let oldEntryPath = CloudSpacePathRules.normalize(entry.path)
        let capturedScope = scopeGeneration
        let capturedAuth = client.currentAuthContext()
        actionError = nil
        do {
            if entry.isDir {
                try await client.moveFolder(id: entry.id, destPath: destPath)
            } else {
                try await client.moveEntry(id: entry.id, destPath: destPath)
            }
            guard isActiveScope(capturedScope, auth: capturedAuth) else { return false }
            if entry.isDir {
                invalidateSnapshots(atOrUnder: oldEntryPath)
                invalidateSnapshots(atOrUnder: normalizedDest)
                pruneTreeEntries(atOrUnder: oldEntryPath)
            }
            invalidateSnapshot(for: targetPath)
            if destParent != targetPath {
                invalidateSnapshot(for: destParent)
            }
            await loadDirectory(path: targetPath)
            guard isActiveScope(capturedScope, auth: capturedAuth) else { return false }
            if destParent != targetPath {
                await loadDirectory(path: destParent)
                guard isActiveScope(capturedScope, auth: capturedAuth) else { return false }
            }
            await refreshTree()
            return isActiveScope(capturedScope, auth: capturedAuth)
        } catch {
            if isActiveScope(capturedScope, auth: capturedAuth) {
                actionError = error.localizedDescription
            }
            throw error
        }
    }

    public func getDeleteImpact(for entry: CloudFile) async throws -> DeleteImpact {
        try await client.getDeleteImpact(id: entry.id, isDir: entry.isDir)
    }

    @discardableResult
    public func delete(
        _ entry: CloudFile,
        force: Bool = false,
        impactToken: String? = nil,
        path rawPath: String? = nil
    ) async throws -> Bool {
        let targetPath = CloudSpacePathRules.normalize(rawPath ?? currentPath)
        let entryPath = CloudSpacePathRules.normalize(entry.path)
        let capturedScope = scopeGeneration
        let capturedAuth = client.currentAuthContext()
        actionError = nil
        do {
            try await client.delete(
                id: entry.id,
                isDir: entry.isDir,
                force: force,
                impactToken: impactToken
            )
            guard isActiveScope(capturedScope, auth: capturedAuth) else { return false }
            if entry.isDir {
                invalidateSnapshots(atOrUnder: entryPath)
                pruneTreeEntries(atOrUnder: entryPath)
            }
            invalidateSnapshot(for: targetPath)
            await loadDirectory(path: targetPath)
            guard isActiveScope(capturedScope, auth: capturedAuth) else { return false }
            await refreshTree()
            return isActiveScope(capturedScope, auth: capturedAuth)
        } catch {
            if isActiveScope(capturedScope, auth: capturedAuth) {
                actionError = error.localizedDescription
            }
            throw error
        }
    }

    @discardableResult
    public func saveAttachment(_ request: SaveAttachmentRequest) async throws -> CloudFile {
        let capturedScope = scopeGeneration
        let capturedAuth = client.currentAuthContext()
        actionError = nil
        do {
            let saved = try await client.saveAttachment(request)
            guard isActiveScope(capturedScope, auth: capturedAuth) else { return saved }
            await refreshTree()
            return saved
        } catch {
            if isActiveScope(capturedScope, auth: capturedAuth) {
                actionError = error.localizedDescription
            }
            throw error
        }
    }

    public func getDownloadURL(fileId: String) async throws -> DownloadUrlResponse {
        try await client.getDownloadURL(id: fileId)
    }

    // MARK: - References

    public func loadReferences(fileId: String) async {
        let capturedScope = scopeGeneration
        let capturedAuth = client.currentAuthContext()
        let requestID = allocateRequestID()
        referencesRequestID = requestID
        activeReferenceFileId = fileId
        activeReferences = []
        referencesLoading = true
        defer {
            if isActiveScope(capturedScope, auth: capturedAuth),
               referencesRequestID == requestID {
                referencesLoading = false
            }
        }
        do {
            let refs = try await client.fetchReferences(id: fileId)
            guard isActiveScope(capturedScope, auth: capturedAuth),
                  referencesRequestID == requestID else { return }
            activeReferences = refs
        } catch {
            guard isActiveScope(capturedScope, auth: capturedAuth),
                  referencesRequestID == requestID else { return }
            activeReferences = []
        }
    }

    public func clearReferences() {
        referencesRequestID = allocateRequestID()
        activeReferenceFileId = nil
        activeReferences = []
        referencesLoading = false
    }
}
