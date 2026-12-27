import Foundation
import MochyCore
import os

extension AppContainer {
    private enum InboundItemOutcome { case completed, deferred, pausedForSettings, abortedAccountSwitch }

    // MARK: - Inbound Share & App Intents Handoff

    func configureInboundHandoff() {
        router.onConsumeInboundShare = { [weak self] id in Task { @MainActor [weak self] in await self?.consumeInboundItems(preferredID: id) } }
        router.onConfirmUnscopedInboundItem = { [weak self] item in Task { @MainActor [weak self] in await self?.confirmUnscopedInboundItem(item) } }
        router.onDiscardUnscopedInboundItem = { [weak self] item in self?.discardUnscopedInboundItem(item) }
    }

    func confirmUnscopedInboundItem(_ item: SharedInboundItem) async {
        if router.pendingUnscopedInboundItem?.id == item.id { router.pendingUnscopedInboundItem = nil }
        guard case .ready(_, _, let isProvisional) = sessionStore.state,
              !isProvisional, hasSyncedActiveScope, let activeAccountKey = composerMedia.currentAccountKey else { return }
        do {
            _ = try inboundShareStore.confirmUnscopedItem(id: item.id, forAccountKey: activeAccountKey) // Bound item consumed on next drain pass
        } catch {
            Self.logger.error("Failed to bind unscoped inbound item \(item.id, privacy: .public): \(error.localizedDescription, privacy: .public)")
            chatSessionStore.setErrorMessage("导入分享内容失败：\(error.localizedDescription)")
            return
        }
        await consumeInboundItems(preferredID: item.id)
    }

    func discardUnscopedInboundItem(_ item: SharedInboundItem) {
        if router.pendingUnscopedInboundItem?.id == item.id { router.pendingUnscopedInboundItem = nil }
        guard inboundShareStore.completeItem(item) else {
            Self.logger.error("Failed to remove discarded unscoped inbound item \(item.id, privacy: .public)")
            return
        }
        Task { @MainActor [weak self] in await self?.consumeInboundItems() }
    }

    /// Exports the top recent non-subagent conversations to the App Group container so
    /// Share Extension and App Intents can present up-to-date conversation targets.
    func syncRecentConversationsSnapshot() {
        guard case .ready(let server, let user, _) = sessionStore.state else {
            inboundShareStore.clearRecentSnapshot(); return
        }
        let accountKey = "\(server.id.uuidString):\(user.sub)"
        let summaries = conversationListStore.conversations
            .prefix(InboundShareStore.maxRecentConversations)
            .map { SharedConversationSummary(branchId: $0.branchId, title: $0.title, updatedAt: $0.updatedAt) }
        if let existing = inboundShareStore.recentSnapshot, existing.serverName == server.name,
           existing.serverOrigin == server.origin.absoluteString, existing.accountKey == accountKey,
           existing.conversations == summaries { return }
        inboundShareStore.updateRecentSnapshot(
            serverName: server.name, serverOrigin: server.origin.absoluteString, accountKey: accountKey, conversations: summaries
        )
    }

    /// Drains queued Share Extension and App Intent items scoped to the active account one-by-one
    /// in FIFO order. Deferred items are skipped for the remainder of the current pass (`skipIds`)
    /// so later independent items are never head-of-line blocked. Unbound items requiring explicit
    /// account confirmation are surfaced via `router.pendingUnscopedInboundItem` without uploading.
    func consumeInboundItems(preferredID: String? = nil) async {
        guard case .ready(_, _, let isProvisional) = sessionStore.state,
              !isProvisional, hasSyncedActiveScope,
              let activeAccountKey = composerMedia.currentAccountKey else { return }

        if promptSettingsLeaveIfNeeded(forAccountKey: activeAccountKey, preferredID: preferredID) { return }
        if isConsumingInboundItems {
            if let preferredID, !preferredID.isEmpty { queuedInboundPreferredIDs.append(preferredID) }
            hasPendingInboundPass = true
            return
        }

        isConsumingInboundItems = true
        var abortedByAccountSwitch = false
        defer {
            isConsumingInboundItems = false
            if abortedByAccountSwitch && (hasPendingInboundPass || !queuedInboundPreferredIDs.isEmpty) {
                Task { @MainActor [weak self] in await self?.consumeInboundItems() }
            }
        }

        var nextPreferredID = preferredID ?? (queuedInboundPreferredIDs.isEmpty ? nil : queuedInboundPreferredIDs.removeFirst())
        var skippedIds = Set<String>()
        drainLoop: while true {
            hasPendingInboundPass = false
            guard case .ready(_, _, let provisionalNow) = sessionStore.state,
                  !provisionalNow, hasSyncedActiveScope,
                  let batchAccountKey = composerMedia.currentAccountKey else { break }
            if promptSettingsLeaveIfNeeded(forAccountKey: batchAccountKey, preferredID: nextPreferredID) { break }

            let outcome = inboundShareStore.prepareNextPendingItem(
                forAccountKey: batchAccountKey, preferredID: nextPreferredID, skipIds: skippedIds
            )
            switch outcome {
            case .ready(let item):
                nextPreferredID = nil
                switch await processInboundItem(item, activeAccountKey: batchAccountKey) {
                case .completed: continue
                case .deferred: skippedIds.insert(item.id); continue
                case .pausedForSettings: return
                case .abortedAccountSwitch: abortedByAccountSwitch = true; return
                }
            case .failedItem(let failedID, let error):
                Self.logger.error("Skipping inbound item \(failedID, privacy: .public) after prepare write error: \(error.localizedDescription, privacy: .public)")
                skippedIds.insert(failedID)
                if nextPreferredID == failedID { nextPreferredID = nil }
                continue
            case .empty:
                if router.pendingUnscopedInboundItem == nil,
                   let unscoped = inboundShareStore.nextUnscopedConfirmationItem(
                       preferredID: nextPreferredID, skipIds: skippedIds.union(router.deferredUnscopedInboundItemIds)
                   ) {
                    router.pendingUnscopedInboundItem = unscoped
                }
                nextPreferredID = nil
                if !queuedInboundPreferredIDs.isEmpty { nextPreferredID = queuedInboundPreferredIDs.removeFirst(); continue }
                if !hasPendingInboundPass { break drainLoop }
                continue
            }
        }
    }

    private func promptSettingsLeaveIfNeeded(forAccountKey accountKey: String, preferredID: String?) -> Bool {
        guard router.activeTab == .settings && router.settingsDrafts.hasAnyDirtyDraft else { return false }
        guard inboundShareStore.hasPendingItems(forAccountKey: accountKey, skipIds: router.deferredUnscopedInboundItemIds) else { return true }
        router.performLeavingSettingsIfNeeded { [weak self] in Task { @MainActor [weak self] in await self?.consumeInboundItems(preferredID: preferredID) } }
        return true
    }

    private func processInboundItem(_ item: SharedInboundItem, activeAccountKey: String) async -> InboundItemOutcome {
        guard !item.isUnbound, item.boundAccountKey == activeAccountKey,
              composerMedia.currentAccountKey == activeAccountKey else { return .abortedAccountSwitch }
        if router.activeTab == .settings && router.settingsDrafts.hasAnyDirtyDraft {
            _ = promptSettingsLeaveIfNeeded(forAccountKey: activeAccountKey, preferredID: item.id) // prompt stays pending until user decides
            return .pausedForSettings
        }

        let rawTarget = item.targetBranchId?.trimmingCharacters(in: .whitespacesAndNewlines)
        let targetBranch = (rawTarget?.isEmpty == false) ? rawTarget : nil

        if let branchId = targetBranch {
            if chatSessionStore.loadedBranchId != branchId || chatSessionStore.activeBranchId != branchId {
                await chatSessionStore.openBranch(branchId)
                guard composerMedia.currentAccountKey == activeAccountKey else { return .abortedAccountSwitch }
                responderStore.resumeFromHistory(messages: chatSessionStore.messages)
            }
            router.openConversation(branchId)
            guard composerMedia.currentAccountKey == activeAccountKey else { return .abortedAccountSwitch }
        } else {
            router.openNewDraft()
        }

        let trimmedText = item.text.trimmingCharacters(in: .whitespacesAndNewlines)
        let outcome: InboundItemOutcome = item.autoSend
            ? await autoSendInboundItem(item, trimmedText: trimmedText, pinnedAccountKey: activeAccountKey, targetBranch: targetBranch)
            : await stageInboundItemInComposer(item, trimmedText: trimmedText, pinnedAccountKey: activeAccountKey, targetBranch: targetBranch)

        if outcome == .completed, !inboundShareStore.completeItem(item) {
            Self.logger.error("Failed to remove completed inbound item \(item.id, privacy: .public); deferring to avoid retry loop")
            return .deferred
        }
        return outcome
    }

    private func autoSendInboundItem(
        _ item: SharedInboundItem, trimmedText: String, pinnedAccountKey: String, targetBranch: String?
    ) async -> InboundItemOutcome {
        var workingItem = item
        let overrides = workingItem.resolvedSelection ?? responderStore.buildSelectionOverrides()
        if requiresAgentModeForInboundAutoSend(selection: overrides, hasFileAttachments: workingItem.attachments.contains(where: { $0.kind == .file })) {
            workingItem = downgradeAutoSend(workingItem, pinnedAccountKey: pinnedAccountKey)
            let staged = await stageInboundItemInComposer(
                workingItem, trimmedText: trimmedText, pinnedAccountKey: pinnedAccountKey, targetBranch: targetBranch
            )
            if composerMedia.currentAccountKey == pinnedAccountKey {
                reportInboundError("当前为纯对话模式，暂不支持自动发送文件附件，已转为草稿，切换为 Agent 模式后即可发送", targetBranch: targetBranch)
            }
            return staged
        }

        var uploadedAttachments: [MessageAttachment] = []
        var failedFilenames: [String] = []
        var firstErrorMessage: String?

        if let cachedUploads = workingItem.uploadedAttachments, cachedUploads.count == workingItem.attachments.count {
            uploadedAttachments = cachedUploads
        } else {
            for attachment in workingItem.attachments {
                guard composerMedia.currentAccountKey == pinnedAccountKey else { return .abortedAccountSwitch }
                do {
                    uploadedAttachments.append(try await uploadAutoSendAttachment(attachment))
                } catch {
                    Self.logger.error("Failed to upload inbound attachment \(attachment.filename, privacy: .public): \(error.localizedDescription, privacy: .public)")
                    failedFilenames.append(attachment.filename)
                    if firstErrorMessage == nil { firstErrorMessage = error.localizedDescription }
                }
            }
        }

        guard composerMedia.currentAccountKey == pinnedAccountKey else { return .abortedAccountSwitch }
        if !failedFilenames.isEmpty {
            downgradeAutoSend(workingItem, pinnedAccountKey: pinnedAccountKey)
            let detail = firstErrorMessage.map { "：\($0)" } ?? ""
            reportInboundError("分享附件处理失败，已取消自动发送（\(failedFilenames.joined(separator: "、"))）\(detail)", targetBranch: targetBranch)
            return .deferred
        }
        guard !trimmedText.isEmpty || !uploadedAttachments.isEmpty else { return .completed }
        guard chatSessionStore.activeBranchId == targetBranch else {
            downgradeAutoSend(workingItem, pinnedAccountKey: pinnedAccountKey)
            reportInboundError("目标会话已切换，已取消自动发送，请重试分享内容", targetBranch: targetBranch)
            return .deferred
        }

        if workingItem.admitKey == nil || workingItem.admitKey?.isEmpty == true {
            workingItem.admitKey = UUID().uuidString.lowercased()
        }
        workingItem.uploadedAttachments = uploadedAttachments
        workingItem.resolvedSelection = overrides
        // Require durable persistence of admitKey, uploadedAttachments, and resolvedSelection
        // BEFORE sending so retries never lose idempotency state or trigger 409 conflicts.
        do {
            try inboundShareStore.updatePreparedItem(workingItem)
        } catch {
            Self.logger.error("Failed to persist prepared inbound item \(workingItem.id, privacy: .public): \(error.localizedDescription, privacy: .public)")
            downgradeAutoSend(item, pinnedAccountKey: pinnedAccountKey)
            reportInboundError("无法保存待发送分享状态，已取消自动发送：\(error.localizedDescription)", targetBranch: targetBranch)
            return .deferred
        }

        tactile.sendLanding()
        sound.playSendPop()
        let result = await chatSessionStore.sendMessageDetailed(
            text: trimmedText, attachments: uploadedAttachments, selection: overrides,
            clearComposerDraft: false, restoreDraftOnFailure: false, admitKey: workingItem.admitKey
        )
        if result.admitted {
            if result.appliedToCurrentView && composerMedia.currentAccountKey == pinnedAccountKey {
                responderStore.clearDraftRouteHint()
                if targetBranch == nil, let createdBranch = result.branchId ?? chatSessionStore.activeBranchId {
                    router.openConversation(createdBranch)
                }
            }
            return .completed
        }
        let downgraded = downgradeAutoSend(workingItem, pinnedAccountKey: pinnedAccountKey)
        guard composerMedia.currentAccountKey == pinnedAccountKey else { return .abortedAccountSwitch }
        if chatSessionStore.lastSendWasDefinitiveRejection {
            let sendError = chatSessionStore.errorMessage
            let staged = await stageInboundItemInComposer(
                downgraded, trimmedText: trimmedText, pinnedAccountKey: pinnedAccountKey, targetBranch: targetBranch
            )
            if composerMedia.currentAccountKey == pinnedAccountKey, let sendError, !sendError.isEmpty {
                let targetBranchKey = ComposerMediaCoordinator.normalizedBranchKey(targetBranch)
                if composerMedia.uploadErrorMessage(forBranchId: targetBranchKey) == nil {
                    reportInboundError(sendError, targetBranch: targetBranch)
                }
            }
            return staged
        }
        return .deferred
    }

    @discardableResult
    private func downgradeAutoSend(_ item: SharedInboundItem, pinnedAccountKey: String) -> SharedInboundItem {
        var downgraded = item
        downgraded.autoSend = false
        downgraded.boundAccountKey = pinnedAccountKey
        do {
            try inboundShareStore.updatePreparedItem(downgraded)
        } catch {
            Self.logger.error("Failed to downgrade autoSend for inbound item \(item.id, privacy: .public): \(error.localizedDescription, privacy: .public)")
        }
        return downgraded
    }

    private func uploadAutoSendAttachment(_ attachment: SharedStagedAttachment) async throws -> MessageAttachment {
        let data = try inboundShareStore.loadAttachmentData(attachment)
        switch attachment.kind {
        case .image:
            return try await chatSessionStore.uploadDirectImageAttachment(data: data, filename: attachment.filename, mimeType: attachment.mimeType)
        case .file:
            let key = try await chatSessionStore.uploadRawAttachment(data: data, filename: attachment.filename, mimeType: attachment.mimeType)
            return MessageAttachment(id: attachment.id, kind: "file", key: key, mimeType: attachment.mimeType, filename: attachment.filename, size: Int64(data.count))
        }
    }

    private func stageInboundItemInComposer(
        _ item: SharedInboundItem, trimmedText: String, pinnedAccountKey: String, targetBranch: String?
    ) async -> InboundItemOutcome {
        let targetBranchKey = ComposerMediaCoordinator.normalizedBranchKey(targetBranch)
        let owner = ComposerUploadOwner(accountKey: pinnedAccountKey, branchKey: targetBranchKey)
        let ownerKey = ComposerMediaCoordinator.storeOwnerKey(for: owner)
        var acceptedAttachments: [SharedStagedAttachment] = []
        var acceptedSlots: [(id: UUID, kind: SharedStagedAttachment.Kind)] = []
        var overflowAttachments: [SharedStagedAttachment] = []
        var failedFilenames: [String] = []
        var firstErrorMessage: String?

        for attachment in item.attachments {
            guard composerMedia.currentAccountKey == pinnedAccountKey else { return .abortedAccountSwitch }
            guard composerMedia.remainingSlots(forBranchId: targetBranchKey) > 0 else {
                overflowAttachments.append(attachment); continue
            }
            let data: Data
            do {
                data = try inboundShareStore.loadAttachmentData(attachment)
            } catch {
                Self.logger.error("Failed to read staged inbound attachment \(attachment.filename, privacy: .public): \(error.localizedDescription, privacy: .public)")
                failedFilenames.append(attachment.filename)
                if firstErrorMessage == nil { firstErrorMessage = error.localizedDescription }
                continue
            }

            let slotId = UUID()
            composerMedia.assignOwner(owner, for: slotId)
            composerMedia.appendToTrayOrder(slotId, forBranchId: targetBranchKey)
            let uploaded: MessageAttachment? = switch attachment.kind {
            case .image:
                await chatSessionStore.uploadAttachment(
                    data: data, filename: attachment.filename, mimeType: attachment.mimeType, ownerKey: ownerKey, preferredId: slotId
                )
            case .file:
                await chatSessionStore.uploadFileAttachment(
                    data: data, filename: attachment.filename, mimeType: attachment.mimeType, ownerKey: ownerKey, preferredId: slotId
                )
            }

            let retained = uploaded != nil
                || chatSessionStore.pendingUploads.contains(where: { $0.id == slotId })
                || chatSessionStore.pendingFileUploads.contains(where: { $0.id == slotId })
            if retained {
                acceptedAttachments.append(attachment)
                acceptedSlots.append((id: slotId, kind: attachment.kind))
            } else {
                composerMedia.removeFromTrayOrder(slotId, forBranchId: targetBranchKey)
                composerMedia.clearOwner(for: slotId)
                if composerMedia.remainingSlots(forBranchId: targetBranchKey) == 0 {
                    overflowAttachments.append(attachment); continue
                }
            }
            if uploaded == nil {
                failedFilenames.append(attachment.filename)
                if firstErrorMessage == nil { firstErrorMessage = chatSessionStore.errorMessage }
            }
        }

        guard composerMedia.currentAccountKey == pinnedAccountKey else { return .abortedAccountSwitch }
        let acceptedAttachmentIds = Set(acceptedAttachments.map(\.id))
        let unadopted = item.attachments.filter { !acceptedAttachmentIds.contains($0.id) }
        if !unadopted.isEmpty {
            let rewritten = item.rewrittenForOverflow(remainingAttachments: unadopted, boundAccountKey: pinnedAccountKey)
            do {
                try inboundShareStore.updatePreparedItem(rewritten)
                inboundShareStore.cleanupAttachments(acceptedAttachments)
            } catch {
                rollbackStagedInboundSlots(acceptedSlots, forBranchKey: targetBranchKey)
                Self.logger.error("Failed to rewrite unadopted inbound item \(item.id, privacy: .public): \(error.localizedDescription, privacy: .public)")
                reportInboundError("无法保存剩余分享附件状态：\(error.localizedDescription)", targetBranch: targetBranch)
                return .deferred
            }
            if !trimmedText.isEmpty { chatSessionStore.appendDraftText(trimmedText, forBranchId: targetBranch) }
            if !overflowAttachments.isEmpty && failedFilenames.isEmpty {
                reportInboundError("单条消息最多支持 \(ChatSessionStore.maxAttachments) 个附件，其余 \(overflowAttachments.count) 个附件已保留在队列中", targetBranch: targetBranch)
            } else if !failedFilenames.isEmpty {
                let detail = firstErrorMessage.map { "：\($0)" } ?? ""
                reportInboundError("部分分享附件未能载入，已保留在队列中（\(failedFilenames.joined(separator: "、"))）\(detail)", targetBranch: targetBranch)
            }
            if !trimmedText.isEmpty || !acceptedAttachments.isEmpty { composerMedia.focusTrigger &+= 1 }
            return .deferred
        }
        if !trimmedText.isEmpty { chatSessionStore.appendDraftText(trimmedText, forBranchId: targetBranch) }
        if !failedFilenames.isEmpty {
            let detail = firstErrorMessage.map { "：\($0)" } ?? ""
            reportInboundError("部分分享附件未能载入（\(failedFilenames.joined(separator: "、"))）\(detail)", targetBranch: targetBranch)
        }
        if !trimmedText.isEmpty || !acceptedAttachments.isEmpty || targetBranch == nil { composerMedia.focusTrigger &+= 1 }
        return .completed
    }

    private func rollbackStagedInboundSlots(_ slots: [(id: UUID, kind: SharedStagedAttachment.Kind)], forBranchKey targetBranchKey: String) {
        for slot in slots {
            composerMedia.removeFromTrayOrder(slot.id, forBranchId: targetBranchKey)
            composerMedia.clearOwner(for: slot.id)
            switch slot.kind {
            case .image: chatSessionStore.removePendingUpload(id: slot.id)
            case .file: chatSessionStore.removePendingFileUpload(id: slot.id)
            }
        }
    }

    private func reportInboundError(_ message: String, targetBranch: String?) {
        chatSessionStore.setErrorMessage(message)
        composerMedia.setUploadErrorMessage(message, forBranchId: ComposerMediaCoordinator.normalizedBranchKey(targetBranch))
    }
}
