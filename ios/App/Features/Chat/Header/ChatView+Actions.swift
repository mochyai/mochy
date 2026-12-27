import MochyCore
import SwiftUI

extension ChatView {
    // MARK: - Lifecycle & Navigation Actions

    var activeTreeActivitySignature: String {
        guard coordinator.mapController.isOpen else { return "" }
        return ChatViewHelpers.activeTreeActivitySignature(
            treeId: coordinator.mapController.treeId ?? chat.activeTreeId,
            listStore: listStore
        )
    }

    func handleBranchLoad() async {
        let isFirstLoad = !coordinator.hasInitializedBranch
        let previousBranch = coordinator.lastHandledBranchId
        let isDraftAdoption = !isFirstLoad
            && previousBranch == nil
            && initialBranchId != nil
            && chat.activeBranchId == initialBranchId
        let isGenuineBranchSwitch = !isFirstLoad
            && previousBranch != initialBranchId
            && !isDraftAdoption

        coordinator.hasInitializedBranch = true
        coordinator.lastHandledBranchId = initialBranchId

        if isGenuineBranchSwitch {
            hasSettledInitialLoad = false
            clearMapAndShareContinuity(forBranchId: previousBranch)
            coordinator.resetForBranchSwitch(
                continuity: router?.chatContinuity,
                mediaCoordinator: mediaCoordinator
            )
            router?.closeChatInspector()
            resetScrollTracking(clearSnapshotFor: continuityKey(forBranchId: initialBranchId))
        } else if isFirstLoad {
            hasSettledInitialLoad = false
            if initialBranchId != chat.loadedBranchId {
                clearMapAndShareContinuity(forBranchId: initialBranchId)
                coordinator.resetForBranchSwitch(
                    continuity: router?.chatContinuity,
                    mediaCoordinator: mediaCoordinator
                )
                resetScrollTracking(clearSnapshotFor: continuityKey(forBranchId: initialBranchId))
            } else {
                restoreContinuityIfSameLoadedBranch()
            }
        }

        if let branchId = initialBranchId {
            listStore.lastOpenedBranchId = branchId
            if chat.loadedBranchId != branchId {
                await chat.openBranch(branchId)
                responder.resumeFromHistory(messages: chat.messages)
            }
        } else if chat.activeBranchId != nil {
            chat.openNewDraft()
        }

        await coordinator.sessionPanel.loadHeaderMount(
            chat: chat,
            environments: environmentsStore,
            branchId: chat.activeBranchId
        )
        coordinator.sessionPanel.seedDraftCapabilities(from: responder, admin: settingsAdminStore)
        hasSettledInitialLoad = true
    }

    // MARK: - Ordered Escape Registration

    func registerEscapeHandlers() {
        guard let router else { return }
        let coord = coordinator
        let media = mediaCoordinator

        func register(_ id: UUID, priority: Int, _ body: @escaping (AppNavigationRouter, ChatViewCoordinator) -> Bool) {
            router.registerEscapeHandler(id: id, priority: priority, tab: .chat) { [weak router, weak coord] in
                guard let router, let coord, router.effectiveActiveTab == .chat else { return false }
                return body(router, coord)
            }
        }

        register(coord.escapeIdMapDetail, priority: EscapeHandlerPriority.mapDetail) { _, c in
            guard c.mapController.isOpen, case .detail = c.mapController.scope else { return false }
            c.mapController.leaveWork(viewportSize: c.effectiveChatPaneSize)
            return true
        }
        register(coord.escapeIdMapOverview, priority: EscapeHandlerPriority.mapOverview) { _, c in
            guard c.mapController.isOpen else { return false }
            c.mapController.close()
            return true
        }
        register(coord.escapeIdSessionDrawer, priority: EscapeHandlerPriority.sessionDrawer) { _, c in
            guard c.sessionPanelOpen else { return false }
            c.closeSessionPanel()
            return true
        }
        register(coord.escapeIdSharePreview, priority: EscapeHandlerPriority.dockedInspector) { _, c in
            guard c.showSharePreview else { return false }
            c.exitSharePreview()
            return true
        }
        register(coord.escapeIdEditMode, priority: EscapeHandlerPriority.editMode) { [weak media] r, c in
            guard c.editingMessage != nil else { return false }
            let editBranch = c.editingOriginBranchId ?? r.chatSessionStore.activeBranchId
            c.cancelEditing(mediaCoordinator: media)
            r.chatContinuity.clearEditSnapshot(
                for: ContinuityBranchKey(accountKey: media?.currentAccountKey, branchId: editBranch)
            )
            return true
        }
    }

    func unregisterEscapeHandlers() {
        guard let router else { return }
        for id in [
            coordinator.escapeIdMapDetail,
            coordinator.escapeIdMapOverview,
            coordinator.escapeIdSessionDrawer,
            coordinator.escapeIdSharePreview,
            coordinator.escapeIdEditMode,
        ] {
            router.unregisterEscapeHandler(id: id)
        }
    }

    func handleMessageCountChange(old oldCount: Int, new newCount: Int) {
        guard hasSettledInitialLoad else { return }
        if newCount > oldCount {
            for msg in chat.messages.suffix(newCount - oldCount) {
                liveAnimatedMessageIds.insert(msg.id)
            }
            if !isNearBottom { unreadWhileScrolledUp += (newCount - oldCount) }
        }
        if coordinator.sessionPanelOpen {
            Task {
                await coordinator.sessionPanel.refreshFiles(chat: chat, branchId: chat.activeBranchId)
            }
        }
        if coordinator.mapController.isOpen {
            coordinator.mapController.notifyActivityChanged(chat: chat, listStore: listStore)
        }
    }

    func openToolSourceCalls(_ calls: [ToolCallItem]) {
        guard !calls.isEmpty else { return }
        if case .filePreview = router?.chatInspector {
            filePreviewStore.close()
        }
        router?.openChatToolSource(calls)
    }

    func handleOpenFile(_ preview: PreviewFile) {
        coordinator.closeSessionPanel()
        router?.openChatFilePreview(preview)
        Task { await filePreviewStore.open(preview) }
    }

    func handleOpenPreviewDestination(_ target: PreviewDestinationTarget) {
        router?.closeChatInspector()
        filePreviewStore.close()
        router?.openPreviewDestination(target)
    }

    func handleQuoteFromPreview(_ quoted: String) {
        router?.closeChatInspector()
        filePreviewStore.close()
        if let router {
            router.quoteToComposer(quoted, targetBranchId: chat.activeBranchId)
        } else {
            chat.appendDraftText(quoted, forBranchId: chat.activeBranchId)
        }
    }

    func handleManageSettings() {
        coordinator.closeSessionPanel()
        openSettingsSection(responder.mode == .chat ? "models" : "agents")
    }

    func openSettingsSection(_ section: String) {
        if let onOpenSettingsSection {
            onOpenSettingsSection(section)
        } else {
            router?.openSettings(section: SettingsSection.from(sectionName: section))
        }
    }

    func navigateToBranch(_ branchId: String) {
        if let currentBranch = chat.activeBranchId, currentBranch != branchId {
            cancelEditAndClearContinuity(forBranchId: currentBranch)
            coordinator.dismissSaveAgentDialog(continuity: router?.chatContinuity)
            coordinator.exitSharePreview()
        }
        coordinator.entryViewNode = nil
        if let onNavigateBranch {
            onNavigateBranch(branchId)
        } else {
            router?.openBranch(branchId)
            Task {
                await chat.switchBranch(to: branchId)
                responder.resumeFromHistory(messages: chat.messages)
                await coordinator.sessionPanel.loadHeaderMount(
                    chat: chat,
                    environments: environmentsStore,
                    branchId: chat.activeBranchId
                )
            }
        }
    }

    func handleRunStateTransition(wasRunning: Bool, isRunning: Bool) {
        if !wasRunning && isRunning {
            wasWatchingRun = true
            completedWhileScrolledUp = false
        } else if wasRunning && !isRunning && wasWatchingRun {
            wasWatchingRun = false
            if ChatViewHelpers.finishObservedRun(
                chat: chat,
                tactile: tactile,
                sound: sound,
                isNearBottom: isNearBottom
            ) {
                completedWhileScrolledUp = true
            }
        }
    }

    func handleSubmitEditFork(
        message: ChatMessageItem,
        trimmed: String,
        attachments: [MessageAttachment]
    ) async -> Bool {
        guard let originEditSessionId = coordinator.editSessionId else { return false }
        let originAccountKey = mediaCoordinator.currentAccountKey
        let originBranchId = coordinator.editingOriginBranchId ?? chat.activeBranchId
        let editBranchKey = ComposerMediaCoordinator.editBranchKey(for: originEditSessionId)
        let editingFromMap = coordinator.editingFromMap
        let editingTreeId = coordinator.editingTreeId
        let editingParentNo = coordinator.editingParentNo
        let editingFromRoot = coordinator.editingFromRoot

        guard ChatViewHelpers.messageBelongsToCurrentBranch(
            message,
            editingOriginBranchId: coordinator.editingOriginBranchId,
            activeBranchId: chat.activeBranchId,
            activeTreeId: chat.activeTreeId,
            messages: chat.messages,
            allowTreeMapMatch: editingFromMap,
            editingTreeId: editingTreeId,
            mapTreeId: coordinator.mapController.treeId,
            mapMessages: coordinator.mapController.rawMessages
        ) else {
            coordinator.showTransientNotice(kind: .error, message: "当前会话已切换，未能提交编辑；可复制内容或取消编辑")
            return false
        }

        // Hold the branch-level fork lock across async lookup while editBranchKey remains locked in the caller.
        guard chat.beginForkSubmission(forBranchId: originBranchId) else { return false }
        var holdsBranchLock = true
        defer { if holdsBranchLock { chat.endForkSubmission(forBranchId: originBranchId) } }

        let resolvedParentNo = editingParentNo ?? message.parentNo.map(Int.init)
        let isFromRoot = editingFromRoot || resolvedParentNo == 0
        var parentNodeId: String? = isFromRoot
            ? nil
            : ChatViewHelpers.resolveEditForkParentNodeId(
                for: message,
                in: chat.messages,
                mapMessages: coordinator.mapController.rawMessages,
                explicitParentNo: editingParentNo,
                fromRoot: false
            )
        if !isFromRoot,
           parentNodeId == nil,
           editingFromMap,
           let targetTreeId = editingTreeId ?? chat.activeTreeId {
            do {
                let snapshot = try await chat.fetchTreeSnapshot(treeOrBranchId: targetTreeId)
                guard isEditSubmissionStillCurrent(
                    originAccountKey: originAccountKey,
                    originBranchId: originBranchId,
                    originEditSessionId: originEditSessionId,
                    messageId: message.id
                ) else { return false }
                coordinator.mapController.treeId = snapshot.treeId
                coordinator.mapController.rawMessages = snapshot.messages
                if snapshot.messages.contains(where: { $0.id == message.id }) {
                    parentNodeId = ChatViewHelpers.resolveEditForkParentNodeId(
                        for: message,
                        in: chat.messages,
                        mapMessages: snapshot.messages,
                        explicitParentNo: editingParentNo,
                        fromRoot: false
                    )
                }
            } catch {
                if !(error is CancellationError),
                   isEditSubmissionStillCurrent(
                       originAccountKey: originAccountKey,
                       originBranchId: originBranchId,
                       originEditSessionId: originEditSessionId,
                       messageId: message.id
                   ) {
                    coordinator.showTransientNotice(kind: .error, message: "无法定位上一条消息，请稍后重试")
                }
                return false
            }
        }

        guard isEditSubmissionStillCurrent(
            originAccountKey: originAccountKey,
            originBranchId: originBranchId,
            originEditSessionId: originEditSessionId,
            messageId: message.id
        ) else { return false }

        if !isFromRoot && parentNodeId == nil {
            coordinator.showTransientNotice(kind: .error, message: "无法定位上一条消息，请刷新后重试")
            return false
        }

        // Hand off the branch-level fork lock synchronously on @MainActor to `forkAndSend`
        // while `editBranchKey` stays continuously locked for the entire edit submission.
        holdsBranchLock = false
        chat.endForkSubmission(forBranchId: originBranchId)
        let admitted = await chat.forkAndSend(
            parentNodeId: isFromRoot ? nil : parentNodeId,
            fromRoot: isFromRoot,
            text: trimmed,
            attachments: attachments,
            selection: responder.buildSelectionOverrides()
        )
        if admitted {
            mediaCoordinator.clearEditOwner(forEditBranchKey: editBranchKey)
            cancelEditAndClearContinuity(forBranchId: originBranchId)
            coordinator.entryViewNode = nil
        }
        return admitted
    }

    func handleActiveBranchIdChange(old oldBranch: String?, new newBranch: String?) {
        if let oldBranch, oldBranch != newBranch {
            clearMapAndShareContinuity(forBranchId: oldBranch)
            coordinator.dismissSaveAgentDialog(continuity: router?.chatContinuity)
            cancelEditAndClearContinuity(forBranchId: oldBranch)
            coordinator.exitSharePreview()
        }
    }

    func handleBackNavigation() {
        unregisterEscapeHandlers()
        cancelEditAndClearContinuity()
        clearMapAndShareContinuity()
        coordinator.dismissSaveAgentDialog(continuity: router?.chatContinuity)
        router?.chatContinuity.clearScrollSnapshot(for: activeContinuityKey)
        coordinator.cleanup()
        if case .filePreview = router?.chatInspector {
            filePreviewStore.close()
        }
        router?.closeChatInspector()
        dismiss()
    }

    func handleRetryAssistantNode(_ node: ConversationMapNode, userTurnNo: Int64?) {
        let resolvedNo = userTurnNo ?? ChatViewHelpers.resolveRetryUserTurnNo(
            for: node,
            rawMessages: coordinator.mapController.rawMessages,
            fallbackMessages: chat.messages
        )
        guard let resolvedNo, resolvedNo > 0 else {
            coordinator.showTransientNotice(kind: .error, message: "无法定位该回复对应的用户消息，请刷新后重试")
            return
        }
        Task {
            await chat.regenerate(
                fromNodeId: node.message.nodeId ?? node.id,
                atNo: resolvedNo,
                selection: responder.buildSelectionOverrides()
            )
        }
    }
}
