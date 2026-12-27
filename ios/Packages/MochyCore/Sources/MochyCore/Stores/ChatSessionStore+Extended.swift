import Foundation

/// Extended session-level APIs on `ChatSessionStore`: context compaction, conversation
/// tree/map snapshots, branch files & attachments, branch environments (mount/unmount/focus/lock),
/// background tasks, timed monitors, raw file uploads, AskUser draft persistence, and channel switching.
public extension ChatSessionStore {
    /// Whether manual context compaction (`POST /api/branches/{id}/compact`) is currently eligible.
    var canCompactContext: Bool {
        guard !isStreaming, activeBranchId != nil else { return false }
        return messages.contains { msg in
            msg.role == .assistant && !msg.isHidden && !msg.isStreaming && !msg.isSuperseded
        }
    }

    // MARK: - Compaction & Channel Switch

    /// Triggers manual context compaction (`POST /api/branches/{id}/compact`) and attaches to the
    /// resulting AG-UI event stream.
    func compactContext(selection: RunOverrides? = nil) async {
        guard let branchId = activeBranchId else {
            errorMessage = "新对话暂无可压缩的上下文"
            return
        }
        guard !isStreaming else {
            errorMessage = "当前正在回复中，请稍后再压缩上下文"
            return
        }
        errorMessage = nil
        let capturedAccount = currentAccountKey
        let capturedGen = openGeneration
        let admitKey = UUID().uuidString.lowercased()
        activeAdmitKey = admitKey
        isStreaming = true
        isStopping = false
        runStartedAt = Date()

        do {
            let admitted = try await api.compactBranch(
                branchId: branchId,
                key: admitKey,
                agent: selection
            )
            guard isCurrentScope(account: capturedAccount, generation: capturedGen) else { return }
            if !admitted.tree.isEmpty {
                activeTreeId = admitted.tree
            }
            startStream(branchId: admitted.branch, fromRound: false, cursor: nil, runId: admitted.run)
        } catch {
            guard isCurrentScope(account: capturedAccount, generation: capturedGen) else { return }
            isStreaming = false
            activeAdmitKey = nil
            errorMessage = error.localizedDescription
        }
    }

    /// Requests a channel switch with optional `to` and `from` provider IDs.
    func switchChannelNow(to channelId: String? = nil, from previousProviderId: String? = nil) async {
        guard let branchId = activeBranchId else { return }
        do {
            try await treeClient.switchChannel(
                branchId: branchId,
                to: channelId,
                from: previousProviderId
            )
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    // MARK: - Raw File Upload & AskUser Drafts

    /// Uploads a raw non-image file via multipart `POST /api/files/upload` and returns its `s3_key`.
    func uploadRawAttachment(
        data: Data,
        filename: String,
        mimeType: String
    ) async throws -> String {
        try await uploader.uploadRawFile(data: data, filename: filename, mimeType: mimeType)
    }

    func loadAskUserDraft(questionId: String) -> AskUserDraftRecord? {
        askUserDraftStore.load(key: AskUserDraftStore.storageKey(questionId: questionId))
    }

    func saveAskUserDraft(_ record: AskUserDraftRecord, questionId: String) {
        askUserDraftStore.save(record, key: AskUserDraftStore.storageKey(questionId: questionId))
    }

    func clearAskUserDraft(questionId: String) {
        askUserDraftStore.clear(key: AskUserDraftStore.storageKey(questionId: questionId))
    }

    // MARK: - Tree Map, Leaf & Files

    func fetchTreeSnapshot(treeOrBranchId: String? = nil) async throws -> TreeMessagesSnapshot {
        guard let targetId = treeOrBranchId ?? activeTreeId ?? activeBranchId else {
            throw MochyAPIError.invalidRequest("当前没有打开的会话")
        }
        return try await treeClient.fetchTreeMessages(treeOrBranchId: targetId)
    }

    func fetchActivityTree(treeId: String? = nil) async throws -> ActivitySnapshotResponse {
        guard let resolvedTree = treeId ?? activeTreeId ?? activeBranchId else {
            throw MochyAPIError.invalidRequest("当前没有打开的会话")
        }
        return try await treeClient.fetchActivityTree(treeId: resolvedTree)
    }

    func fetchBranchLeaf(branchId: String? = nil) async throws -> String {
        guard let targetId = branchId ?? activeBranchId else {
            throw MochyAPIError.invalidRequest("当前没有打开的会话")
        }
        return try await treeClient.fetchBranchLeaf(branchId: targetId)
    }

    func fetchBranchFiles(branchId: String? = nil) async throws -> [BranchFileItem] {
        guard let targetId = branchId ?? activeBranchId else { return [] }
        return try await treeClient.fetchBranchFiles(branchId: targetId)
    }

    func resolveAttachments(
        refs: [String],
        branchId: String? = nil
    ) async throws -> [String: ResolvedAttachmentItem] {
        guard let targetId = branchId ?? activeBranchId else { return [:] }
        return try await treeClient.resolveBranchAttachments(branchId: targetId, refs: refs)
    }

    func fetchAttachmentContent(
        ref: String,
        branchId: String? = nil
    ) async throws -> (data: Data, mimeType: String) {
        guard let targetId = branchId ?? activeBranchId else {
            throw MochyAPIError.invalidRequest("当前没有打开的会话")
        }
        return try await treeClient.fetchAttachmentContent(branchId: targetId, ref: ref)
    }

    // MARK: - Branch Environment Operations

    func fetchBranchEnvironment(branchId: String? = nil) async throws -> BranchEnvironmentState {
        guard let targetId = branchId ?? activeBranchId else {
            throw MochyAPIError.invalidRequest("当前没有打开的会话")
        }
        return try await treeClient.fetchBranchEnvironment(branchId: targetId)
    }

    func mountMachine(_ machineId: String, branchId: String? = nil) async throws -> BranchEnvironmentState {
        guard let targetId = branchId ?? activeBranchId else {
            throw MochyAPIError.invalidRequest("当前没有打开的会话")
        }
        try await treeClient.mountBranchMachine(branchId: targetId, machineId: machineId)
        return try await treeClient.fetchBranchEnvironment(branchId: targetId)
    }

    func mountWorld(_ worldId: String, branchId: String? = nil) async throws -> BranchEnvironmentState {
        guard let targetId = branchId ?? activeBranchId else {
            throw MochyAPIError.invalidRequest("当前没有打开的会话")
        }
        try await treeClient.mountBranchWorld(branchId: targetId, worldId: worldId)
        return try await treeClient.fetchBranchEnvironment(branchId: targetId)
    }

    func unmountMachine(_ machineId: String, branchId: String? = nil) async throws -> BranchEnvironmentState {
        guard let targetId = branchId ?? activeBranchId else {
            throw MochyAPIError.invalidRequest("当前没有打开的会话")
        }
        try await treeClient.unmountBranchMachine(branchId: targetId, machineId: machineId)
        return try await treeClient.fetchBranchEnvironment(branchId: targetId)
    }

    func unmountWorld(_ worldId: String, branchId: String? = nil) async throws -> BranchEnvironmentState {
        guard let targetId = branchId ?? activeBranchId else {
            throw MochyAPIError.invalidRequest("当前没有打开的会话")
        }
        try await treeClient.unmountBranchWorld(branchId: targetId, worldId: worldId)
        return try await treeClient.fetchBranchEnvironment(branchId: targetId)
    }

    func focusBranchEnvironment(
        _ focus: BranchFocusRequest,
        branchId: String? = nil
    ) async throws -> BranchEnvironmentState {
        guard let targetId = branchId ?? activeBranchId else {
            throw MochyAPIError.invalidRequest("当前没有打开的会话")
        }
        try await treeClient.setBranchEnvironmentFocus(branchId: targetId, focus: focus)
        return try await treeClient.fetchBranchEnvironment(branchId: targetId)
    }

    func setBranchEnvironmentLock(
        _ locked: Bool,
        branchId: String? = nil
    ) async throws -> BranchEnvironmentState? {
        guard let targetId = branchId ?? activeBranchId else {
            throw MochyAPIError.invalidRequest("当前没有打开的会话")
        }
        return try await treeClient.setBranchEnvironmentLock(branchId: targetId, locked: locked)
    }

    // MARK: - Tree Tasks & Timed Monitors

    func fetchTreeTasks(
        treeId: String? = nil,
        includeAgents: Bool = true
    ) async throws -> TreeTasksSnapshot {
        guard let resolvedTree = treeId ?? activeTreeId ?? activeBranchId else {
            return TreeTasksSnapshot()
        }
        return try await treeClient.fetchTreeTasks(treeId: resolvedTree, includeAgents: includeAgents)
    }

    @discardableResult
    func cancelBackgroundTask(taskId: String, treeId: String? = nil) async throws -> BackgroundTaskItem {
        guard let resolvedTree = treeId ?? activeTreeId ?? activeBranchId else {
            throw MochyAPIError.invalidRequest("当前没有打开的会话")
        }
        return try await treeClient.cancelTreeTask(treeId: resolvedTree, taskId: taskId)
    }

    func cancelBranchRun(branchId: String, activeId: String? = nil) async throws {
        try await treeClient.cancelBranchRun(branchId: branchId, activeId: activeId)
    }

    func fetchTreeMonitors(treeId: String? = nil) async throws -> [MonitorItem] {
        guard let resolvedTree = treeId ?? activeTreeId ?? activeBranchId else {
            return []
        }
        return try await treeClient.fetchTreeMonitors(treeId: resolvedTree)
    }

    @discardableResult
    func cancelMonitor(monitorId: String, treeId: String? = nil) async throws -> MonitorItem {
        guard let resolvedTree = treeId ?? activeTreeId ?? activeBranchId else {
            throw MochyAPIError.invalidRequest("当前没有打开的会话")
        }
        return try await treeClient.cancelTreeMonitor(treeId: resolvedTree, monitorId: monitorId)
    }

    // MARK: - Pending Attachment Uploads & Retries

    @discardableResult
    func uploadAttachment(
        data: Data,
        filename: String,
        mimeType: String? = nil,
        utTypeIdentifier: String? = nil,
        ownerKey: String? = nil,
        preferredId: UUID? = nil
    ) async -> MessageAttachment? {
        let resolvedOwner = ownerKey ?? currentDraftKey
        guard pendingAttachmentsCount(forOwnerKey: resolvedOwner) < Self.maxAttachments else {
            errorMessage = "最多只能添加 \(Self.maxAttachments) 个附件"
            return nil
        }

        let normalized: NormalizedChatImage
        do {
            normalized = try ChatImageNormalizer.normalize(
                data: data,
                filename: filename,
                mimeType: mimeType,
                utTypeIdentifier: utTypeIdentifier
            )
        } catch {
            errorMessage = error.localizedDescription
            return nil
        }

        let uploadId = preferredId ?? UUID()
        var slot = draftSlotsByKey[resolvedOwner] ?? DraftSlot()
        slot.pendingUploads.append(
            PendingUploadItem(
                id: uploadId,
                filename: normalized.filename,
                mimeType: normalized.mimeType,
                data: normalized.data,
                status: .uploading(progress: 0.1),
                ownerKey: resolvedOwner
            )
        )
        draftSlotsByKey[resolvedOwner] = slot
        return await executeUpload(itemId: uploadId, normalized: normalized)
    }

    func removePendingUpload(id: UUID) {
        for key in Array(draftSlotsByKey.keys) {
            guard var slot = draftSlotsByKey[key] else { continue }
            let before = slot.pendingUploads.count
            slot.pendingUploads.removeAll(where: { $0.id == id })
            if slot.pendingUploads.count != before {
                draftSlotsByKey[key] = slot.isEmpty ? nil : slot
                return
            }
        }
    }

    @discardableResult
    func retryPendingUpload(id: UUID) async -> MessageAttachment? {
        guard let item = pendingUploads.first(where: { $0.id == id }) else { return nil }
        updateUploadStatus(id: id, status: .uploading(progress: 0.1))
        let normalized = NormalizedChatImage(
            data: item.data,
            mimeType: item.mimeType,
            filename: item.filename,
            wasTranscoded: false
        )
        return await executeUpload(itemId: id, normalized: normalized)
    }

    @discardableResult
    func uploadFileAttachment(
        data: Data,
        filename: String,
        mimeType: String,
        ownerKey: String? = nil,
        preferredId: UUID? = nil
    ) async -> MessageAttachment? {
        let resolvedOwner = ownerKey ?? currentDraftKey
        guard pendingAttachmentsCount(forOwnerKey: resolvedOwner) < Self.maxAttachments else {
            errorMessage = "最多只能添加 \(Self.maxAttachments) 个附件"
            return nil
        }

        let uploadId = preferredId ?? UUID()
        var slot = draftSlotsByKey[resolvedOwner] ?? DraftSlot()
        slot.pendingFileUploads.append(
            PendingFileUploadItem(
                id: uploadId,
                filename: filename,
                mimeType: mimeType,
                data: data,
                status: .uploading(progress: 0.2),
                ownerKey: resolvedOwner
            )
        )
        draftSlotsByKey[resolvedOwner] = slot
        return await executeFileUpload(
            itemId: uploadId,
            data: data,
            filename: filename,
            mimeType: mimeType
        )
    }

    func removePendingFileUpload(id: UUID) {
        for key in Array(draftSlotsByKey.keys) {
            guard var slot = draftSlotsByKey[key] else { continue }
            let before = slot.pendingFileUploads.count
            slot.pendingFileUploads.removeAll(where: { $0.id == id })
            if slot.pendingFileUploads.count != before {
                draftSlotsByKey[key] = slot.isEmpty ? nil : slot
                return
            }
        }
    }

    @discardableResult
    func retryPendingFileUpload(id: UUID) async -> MessageAttachment? {
        guard let item = pendingFileUploads.first(where: { $0.id == id }) else { return nil }
        updateFileUploadStatus(id: id, status: .uploading(progress: 0.2))
        return await executeFileUpload(
            itemId: id,
            data: item.data,
            filename: item.filename,
            mimeType: item.mimeType
        )
    }

    // MARK: - Fork Submission Lock & Branch State Cleanup

    func isSubmittingFork(forBranchId branchId: String? = nil) -> Bool {
        submittingForkBranchKeys.contains(Self.draftKey(for: branchId ?? activeBranchId))
    }

    @discardableResult
    func beginForkSubmission(forBranchId branchId: String? = nil) -> Bool {
        submittingForkBranchKeys.insert(Self.draftKey(for: branchId ?? activeBranchId)).inserted
    }

    func endForkSubmission(forBranchId branchId: String? = nil) {
        submittingForkBranchKeys.remove(Self.draftKey(for: branchId ?? activeBranchId))
    }

    /// Releases cached draft text, pending attachment upload bytes, and fork submission locks
    /// owned by a deleted or discarded branch.
    func clearBranchState(forBranchId branchId: String) {
        let key = Self.draftKey(for: branchId)
        draftSlotsByKey.removeValue(forKey: key)
        persistDrafts()
        submittingForkBranchKeys.remove(key)
    }

    func setErrorMessage(_ message: String?) {
        errorMessage = message
    }
}
