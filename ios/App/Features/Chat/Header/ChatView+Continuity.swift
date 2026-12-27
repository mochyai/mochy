import MochyCore
import SwiftUI

/// Container-owned scroll and message-edit continuity helpers for `ChatView` wired to
/// `router.chatContinuity` (`WorkspaceContinuityStore`).
extension ChatView {
    var activeContinuityKey: ContinuityBranchKey {
        ContinuityBranchKey(
            accountKey: mediaCoordinator.currentAccountKey,
            branchId: chat.activeBranchId ?? initialBranchId
        )
    }

    func continuityKey(forBranchId branchId: String?) -> ContinuityBranchKey {
        ContinuityBranchKey(
            accountKey: mediaCoordinator.currentAccountKey,
            branchId: branchId
        )
    }

    func restoreContinuityIfSameLoadedBranch() {
        guard let continuity = router?.chatContinuity else { return }
        let targetBranch = initialBranchId
        guard targetBranch == chat.loadedBranchId else { return }
        let key = continuityKey(forBranchId: targetBranch)
        if let snap = continuity.scrollSnapshot(for: key) {
            isNearBottom = snap.isNearBottom
            userScrolledUp = snap.userScrolledUp
            unreadWhileScrolledUp = snap.unreadWhileScrolledUp
            completedWhileScrolledUp = snap.completedWhileScrolledUp
        }
        if coordinator.editingMessage == nil,
           let savedEdit = continuity.editSnapshot(for: key) {
            let branchMatches = savedEdit.originBranchId == chat.activeBranchId
            let treeMatches = !savedEdit.fromMap
                || savedEdit.treeId == nil
                || chat.activeTreeId == nil
                || savedEdit.treeId == chat.activeTreeId
            // Never discard savedEdit if restore validation fails; keep it preserved in continuity.
            if branchMatches && treeMatches {
                coordinator.restoreEditing(savedEdit, mediaCoordinator: mediaCoordinator)
            }
        }
        if !coordinator.showSharePreview,
           let savedShare = continuity.shareSnapshot(for: key),
           savedShare.isSelectingForShare {
            coordinator.shareSelectedIds = savedShare.selectedMessageIds
            coordinator.shareIncludeRetries = savedShare.includeRetries
            coordinator.shareTheme = savedShare.isDarkTheme ? .dark : .light
            coordinator.showSharePreview = true
        }
        if !coordinator.mapController.isOpen,
           !coordinator.mapController.isLoading,
           let savedMap = continuity.mapSnapshot(for: key),
           savedMap.isOpen {
            Task {
                await coordinator.mapController.open(
                    chat: chat,
                    listStore: listStore,
                    viewportSize: coordinator.effectiveChatPaneSize,
                    restoredSnapshot: savedMap
                )
            }
        }
    }

    func syncMapStateToContinuity() {
        guard !coordinator.isTearingDown, let continuity = router?.chatContinuity else { return }
        let map = coordinator.mapController
        guard map.isOpen else {
            continuity.clearMapSnapshot(for: activeContinuityKey)
            return
        }
        let detailWorkNodeId: String?
        let detailWorkTitle: String?
        if case .detail(let workId, let title) = map.scope {
            detailWorkNodeId = workId
            detailWorkTitle = title
        } else {
            detailWorkNodeId = nil
            detailWorkTitle = nil
        }
        let returnViewport = map.overviewSnapshot.map {
            ChatMapViewportSnapshot(x: $0.x, y: $0.y, zoom: $0.zoom, selectedNodeId: $0.selectedNodeId)
        }
        continuity.setMapSnapshot(
            ChatMapContinuitySnapshot(
                isOpen: true,
                selectedNodeId: map.selectedNodeId,
                scale: map.zoom,
                offsetX: map.cameraX,
                offsetY: map.cameraY,
                detailWorkNodeId: detailWorkNodeId,
                detailWorkTitle: detailWorkTitle,
                returnViewport: returnViewport
            ),
            for: activeContinuityKey
        )
    }

    func syncShareStateToContinuity() {
        guard !coordinator.isTearingDown, let continuity = router?.chatContinuity else { return }
        guard coordinator.showSharePreview else {
            continuity.clearShareSnapshot(for: activeContinuityKey)
            return
        }
        let existing = continuity.shareSnapshot(for: activeContinuityKey)
        continuity.setShareSnapshot(
            ChatShareContinuitySnapshot(
                isSelectingForShare: true,
                selectedMessageIds: coordinator.shareSelectedIds,
                includeRetries: coordinator.shareIncludeRetries,
                isDarkTheme: coordinator.shareTheme == .dark,
                exportedJPEGData: existing?.exportedJPEGData,
                isExportSheetOpen: existing?.isExportSheetOpen ?? false
            ),
            for: activeContinuityKey
        )
    }

    func clearMapAndShareContinuity(forBranchId branchId: String? = nil) {
        let key = continuityKey(forBranchId: branchId ?? chat.activeBranchId ?? initialBranchId)
        router?.chatContinuity.clearMapSnapshot(for: key)
        router?.chatContinuity.clearShareSnapshot(for: key)
    }

    func syncScrollCountersToContinuity() {
        router?.chatContinuity.updateScrollSnapshot(for: activeContinuityKey) { snap in
            snap.isNearBottom = isNearBottom
            snap.userScrolledUp = userScrolledUp
            snap.wasPinnedToBottom = !userScrolledUp
            snap.unreadWhileScrolledUp = unreadWhileScrolledUp
            snap.completedWhileScrolledUp = completedWhileScrolledUp
        }
    }

    func syncEditStateToContinuity() {
        guard let continuity = router?.chatContinuity else { return }
        if let msg = coordinator.editingMessage,
           let editSessionId = coordinator.editSessionId {
            let editBranchKey = ComposerMediaCoordinator.editBranchKey(for: editSessionId)
            let key = continuityKey(
                forBranchId: coordinator.editingOriginBranchId ?? chat.activeBranchId ?? initialBranchId
            )
            continuity.setEditSnapshot(
                ChatEditContinuitySnapshot(
                    editSessionId: editSessionId,
                    message: msg,
                    text: coordinator.editText,
                    originBranchId: coordinator.editingOriginBranchId,
                    fromMap: coordinator.editingFromMap,
                    treeId: coordinator.editingTreeId,
                    parentNo: coordinator.editingParentNo,
                    fromRoot: coordinator.editingFromRoot,
                    attachments: mediaCoordinator.readyAttachments(forBranchId: editBranchKey)
                ),
                for: key
            )
        }
    }

    func scrollToBottom() {
        userScrolledUp = false
        isNearBottom = true
        unreadWhileScrolledUp = 0
        completedWhileScrolledUp = false
        router?.chatContinuity.updateScrollSnapshot(for: activeContinuityKey) { snap in
            snap.isNearBottom = true
            snap.userScrolledUp = false
            snap.wasPinnedToBottom = true
            snap.unreadWhileScrolledUp = 0
            snap.completedWhileScrolledUp = false
            snap.distanceFromBottom = 0
            snap.scrollRatio = 1
        }
        tactile.branchSwitchTick()
        scrollToBottomToken &+= 1
    }

    func resetScrollTracking(clearSnapshotFor key: ContinuityBranchKey? = nil) {
        isNearBottom = true
        userScrolledUp = false
        unreadWhileScrolledUp = 0
        completedWhileScrolledUp = false
        liveAnimatedMessageIds.removeAll()
        if let key {
            router?.chatContinuity.clearScrollSnapshot(for: key)
        }
    }

    func beginEditFromMap(_ node: ConversationMapNode) {
        coordinator.mapController.close()
        coordinator.beginEditing(
            node.message,
            branchId: chat.activeBranchId,
            fromMap: true,
            treeId: coordinator.mapController.treeId ?? chat.activeTreeId,
            messages: coordinator.mapController.rawMessages,
            mediaCoordinator: mediaCoordinator
        )
        syncEditStateToContinuity()
    }

    func beginEditFromTranscript(_ message: ChatMessageItem) {
        coordinator.beginEditing(
            message,
            branchId: chat.activeBranchId,
            fromMap: false,
            treeId: chat.activeTreeId,
            messages: chat.messages,
            mediaCoordinator: mediaCoordinator
        )
        syncEditStateToContinuity()
    }

    func isEditSubmissionStillCurrent(
        originAccountKey: String?,
        originBranchId: String?,
        originEditSessionId: UUID,
        messageId: String
    ) -> Bool {
        guard mediaCoordinator.currentAccountKey == originAccountKey,
              chat.activeBranchId == originBranchId else { return false }
        if let continuity = router?.chatContinuity {
            let key = ContinuityBranchKey(accountKey: originAccountKey, branchId: originBranchId)
            guard let snap = continuity.editSnapshot(for: key) else { return false }
            return snap.editSessionId == originEditSessionId && snap.message.id == messageId
        }
        return coordinator.editSessionId == originEditSessionId
            && coordinator.editingMessage?.id == messageId
    }

    func cancelEditAndClearContinuity(forBranchId branchId: String? = nil) {
        let targetBranch = branchId ?? coordinator.editingOriginBranchId ?? chat.activeBranchId ?? initialBranchId
        let key = continuityKey(forBranchId: targetBranch)
        if let savedEdit = router?.chatContinuity.editSnapshot(for: key),
           savedEdit.editSessionId != coordinator.editSessionId {
            mediaCoordinator.clearEditOwner(
                forEditBranchKey: ComposerMediaCoordinator.editBranchKey(for: savedEdit.editSessionId)
            )
        }
        coordinator.cancelEditing(mediaCoordinator: mediaCoordinator)
        router?.chatContinuity.clearEditSnapshot(for: key)
    }

    var chatContinuityObserverModifier: ChatContinuityObserverModifier {
        ChatContinuityObserverModifier(
            unreadWhileScrolledUp: unreadWhileScrolledUp,
            completedWhileScrolledUp: completedWhileScrolledUp,
            editText: coordinator.editText,
            editingMessageId: coordinator.editingMessage?.id,
            activeEditAttachments: coordinator.editBranchKey.map { mediaCoordinator.readyAttachments(forBranchId: $0) } ?? [],
            mapIsOpen: coordinator.mapController.isOpen,
            mapSelectedNodeId: coordinator.mapController.selectedNodeId,
            showSharePreview: coordinator.showSharePreview,
            shareSelectedIds: coordinator.shareSelectedIds,
            onSyncScroll: { syncScrollCountersToContinuity() },
            onSyncEdit: { syncEditStateToContinuity() },
            onSyncMap: { syncMapStateToContinuity() },
            onSyncShare: { syncShareStateToContinuity() }
        )
    }
}

struct ChatContinuityObserverModifier: ViewModifier {
    let unreadWhileScrolledUp: Int
    let completedWhileScrolledUp: Bool
    let editText: String
    let editingMessageId: String?
    let activeEditAttachments: [MessageAttachment]
    let mapIsOpen: Bool
    let mapSelectedNodeId: String?
    let showSharePreview: Bool
    let shareSelectedIds: Set<String>
    let onSyncScroll: () -> Void
    let onSyncEdit: () -> Void
    let onSyncMap: () -> Void
    let onSyncShare: () -> Void

    func body(content: Content) -> some View {
        content
            .onChange(of: unreadWhileScrolledUp) { _, _ in onSyncScroll() }
            .onChange(of: completedWhileScrolledUp) { _, _ in onSyncScroll() }
            .onChange(of: editText) { _, _ in onSyncEdit() }
            .onChange(of: editingMessageId) { _, _ in onSyncEdit() }
            .onChange(of: activeEditAttachments) { _, _ in onSyncEdit() }
            .onChange(of: mapIsOpen) { _, _ in onSyncMap() }
            .onChange(of: mapSelectedNodeId) { _, _ in onSyncMap() }
            .onChange(of: showSharePreview) { _, _ in onSyncShare() }
            .onChange(of: shareSelectedIds) { _, _ in onSyncShare() }
    }
}
