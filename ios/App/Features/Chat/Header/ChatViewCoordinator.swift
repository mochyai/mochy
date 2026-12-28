import MochyCore
import Observation
import SwiftUI

/// Coordinates `ChatView`'s top-level overlays (`SessionPanel`, `ConversationMap`, `SaveAgentDialog`,
/// `ChatSharePreview`, `EntryView`, lifted message-edit state, isolated edit attachments, and 3-tier
/// `ChatHeaderNotice` state) so `ChatView` stays focused on the transcript and composer dock.
@Observable
@MainActor
final class ChatViewCoordinator {
    var sessionPanelOpen = false
    var localSaveAgentDraft: SaveAgentDialogDraft?
    var showSharePreview = false
    var shareSelectedIds: Set<String> = []
    var shareIncludeRetries = false
    var shareTheme: ChatShareTheme = .light
    var entryViewNode: ConversationMapNode?
    var transientNotice: ChatHeaderNoticeItem?
    var scrollDismissToken: Int = 0
    var viewportSize = CGSize(width: 390, height: 844)
    var chatPaneGlobalFrame: CGRect = .zero
    var hasInitializedBranch = false
    var lastHandledBranchId: String?

    // Lifted message-edit state (attachments live in `ComposerMediaCoordinator` under `editBranchKey`).
    var editingMessage: ChatMessageItem?
    var editText: String = ""
    var editingOriginBranchId: String?
    var editingFromMap: Bool = false
    var editingTreeId: String?
    var editingParentNo: Int?
    var editingFromRoot: Bool = false
    var editSessionId: UUID?

    var editBranchKey: String? {
        editSessionId.map { ComposerMediaCoordinator.editBranchKey(for: $0) }
    }

    let escapeIdMapDetail = UUID()
    let escapeIdMapOverview = UUID()
    let escapeIdSessionDrawer = UUID()
    let escapeIdSharePreview = UUID()
    let escapeIdEditMode = UUID()
    var isTearingDown = false

    let sessionPanel = SessionPanelController()
    let mapController = ConversationMapController()

    private var transientDismissTask: Task<Void, Never>?

    var effectiveChatPaneSize: CGSize {
        if chatPaneGlobalFrame.width > 0 && chatPaneGlobalFrame.height > 0 {
            return chatPaneGlobalFrame.size
        }
        return viewportSize
    }

    var isWideViewport: Bool { effectiveChatPaneSize.width >= 600 }

    func activeSaveAgentDraft(continuity: WorkspaceContinuityStore?) -> SaveAgentDialogDraft? {
        continuity?.saveAgentDraft ?? localSaveAgentDraft
    }

    func hasBlockingFullScreenOverlay(
        sessionPanelLayout: MochySessionPanelLayout,
        hasOpenInspector: Bool,
        showingSaveAgentDialog: Bool
    ) -> Bool {
        hasOpenInspector
            || mapController.isOpen
            || showSharePreview
            || showingSaveAgentDialog
            || (sessionPanelOpen && sessionPanelLayout == .drawer)
    }

    func openSaveAgentDialog(
        branchId: String?,
        preset: AgentPreset?,
        managedAgents: [ManagedAgent],
        responder: ResponderStore,
        continuity: WorkspaceContinuityStore?
    ) {
        let managed = preset.flatMap { p in managedAgents.first(where: { $0.id == p.id }) }
        let draft = SaveAgentDialogDraft(
            sessionId: UUID(),
            originBranchId: branchId,
            presetId: preset?.id,
            presetVersion: managed?.version ?? preset.map { Int($0.version) },
            presetSnapshot: preset,
            managedSnapshot: managed,
            name: preset?.name ?? "",
            saveAction: preset != nil ? .update : .createNew,
            mode: responder.mode == .agent ? .agent : .chat,
            modelId: responder.selectedModel?.key ?? responder.selectedModel?.id ?? "",
            thinking: responder.thinkingLevel,
            tools: sessionPanel.draftTools,
            skills: sessionPanel.draftSkills,
            envLocked: sessionPanel.draftEnvLocked,
            errorMessage: nil
        )
        if let continuity {
            continuity.setSaveAgentDraft(draft)
            localSaveAgentDraft = nil
        } else {
            localSaveAgentDraft = draft
        }
    }

    func updateSaveAgentDraft(
        _ draft: SaveAgentDialogDraft,
        continuity: WorkspaceContinuityStore?
    ) {
        if let continuity {
            guard continuity.saveAgentDraft?.sessionId == draft.sessionId else { return }
            continuity.setSaveAgentDraft(draft)
        } else if localSaveAgentDraft?.sessionId == draft.sessionId {
            localSaveAgentDraft = draft
        }
    }

    func dismissSaveAgentDialog(
        ifMatching sessionId: UUID? = nil,
        continuity: WorkspaceContinuityStore?
    ) {
        continuity?.clearSaveAgentDraft(ifMatching: sessionId)
        if let sessionId {
            if localSaveAgentDraft?.sessionId == sessionId {
                localSaveAgentDraft = nil
            }
        } else {
            localSaveAgentDraft = nil
        }
    }

    func beginEditing(
        _ message: ChatMessageItem,
        branchId: String?,
        fromMap: Bool = false,
        treeId: String? = nil,
        messages: [ChatMessageItem] = [],
        mediaCoordinator: ComposerMediaCoordinator
    ) {
        if let previousKey = editBranchKey {
            mediaCoordinator.clearEditOwner(forEditBranchKey: previousKey)
        }
        editingMessage = message
        editText = message.content
        editingOriginBranchId = branchId
        editingFromMap = fromMap
        editingTreeId = treeId
        if let parentNo = message.parentNo {
            editingParentNo = Int(parentNo)
            editingFromRoot = parentNo <= 0
        } else if let idx = messages.lastIndex(where: {
            $0.id == message.id || (message.nodeId != nil && $0.nodeId == message.nodeId)
        }) {
            if idx == 0 {
                editingParentNo = nil
                editingFromRoot = true
            } else {
                editingParentNo = messages[idx - 1].rowNo.map(Int.init)
                editingFromRoot = false
            }
        } else {
            editingParentNo = nil
            editingFromRoot = false
        }
        let sessionId = UUID()
        editSessionId = sessionId
        let key = ComposerMediaCoordinator.editBranchKey(for: sessionId)
        mediaCoordinator.seedEditAttachments(
            message.attachments.filter { !$0.deleted },
            forEditBranchKey: key,
            replaceExisting: false
        )
    }

    func restoreEditing(
        _ snapshot: ChatEditContinuitySnapshot,
        mediaCoordinator: ComposerMediaCoordinator
    ) {
        if let previousKey = editBranchKey, editSessionId != snapshot.editSessionId {
            mediaCoordinator.clearEditOwner(forEditBranchKey: previousKey)
        }
        editingMessage = snapshot.message
        editText = snapshot.text
        editingOriginBranchId = snapshot.originBranchId
        editingFromMap = snapshot.fromMap
        editingTreeId = snapshot.treeId
        editingParentNo = snapshot.parentNo
        editingFromRoot = snapshot.fromRoot
        editSessionId = snapshot.editSessionId
        let key = ComposerMediaCoordinator.editBranchKey(for: snapshot.editSessionId)
        mediaCoordinator.seedEditAttachments(
            snapshot.attachments.filter { !$0.deleted },
            forEditBranchKey: key,
            replaceExisting: false
        )
    }

    func cancelEditing(mediaCoordinator: ComposerMediaCoordinator?) {
        if let key = editBranchKey {
            mediaCoordinator?.clearEditOwner(forEditBranchKey: key)
        }
        editingMessage = nil
        editText = ""
        editingOriginBranchId = nil
        editingFromMap = false
        editingTreeId = nil
        editingParentNo = nil
        editingFromRoot = false
        editSessionId = nil
    }

    func activeNotice(
        chat: ChatSessionStore,
        responder: ResponderStore,
        admin: SettingsAdminStore,
        capabilities: CapabilitiesStore,
        isOffline: Bool
    ) -> ChatHeaderNoticeItem? {
        ChatHeaderNoticeResolver.resolve(
            transient: transientNotice,
            isOffline: isOffline,
            stopHeldUp: chat.isStopping && isOffline,
            showSharePreview: showSharePreview,
            mapError: mapController.mapError,
            lockUnavailable: sessionPanel.lockUnavailableNotice(
                responder: responder,
                admin: admin,
                capabilities: capabilities,
                branchId: chat.activeBranchId
            ),
            cacheRebuildNotice: nil
        )
    }

    func toggleSessionPanel(
        chat: ChatSessionStore,
        environments: EnvironmentsStore,
        capabilities: CapabilitiesStore,
        responder: ResponderStore,
        admin: SettingsAdminStore,
        tactile: TactileEngine
    ) {
        tactile.modeToggle()
        if sessionPanelOpen {
            closeSessionPanel()
        } else {
            sessionPanelOpen = true
            sessionPanel.onPanelOpened(
                chat: chat,
                environments: environments,
                capabilities: capabilities,
                responder: responder,
                admin: admin,
                branchId: chat.activeBranchId,
                treeId: chat.activeTreeId
            )
        }
    }

    func closeSessionPanel() {
        guard sessionPanelOpen else { return }
        sessionPanelOpen = false
        sessionPanel.onPanelClosed()
    }

    func enterSharePreview(isDark: Bool, visibleMessages: [ChatMessageItem]) {
        closeSessionPanel()
        shareTheme = isDark ? .dark : .light
        shareSelectedIds = Set(visibleMessages.map(\.id))
        showSharePreview = true
    }

    func exitSharePreview() {
        showSharePreview = false
        shareSelectedIds.removeAll()
    }

    func toggleShareSelection(_ id: String, tactile: TactileEngine) {
        tactile.branchSwitchTick()
        if shareSelectedIds.contains(id) {
            shareSelectedIds.remove(id)
        } else {
            shareSelectedIds.insert(id)
        }
    }

    func selectAllShare(_ visibleMessages: [ChatMessageItem], tactile: TactileEngine) {
        tactile.branchSwitchTick()
        shareSelectedIds = Set(visibleMessages.map(\.id))
    }

    func deselectAllShare(tactile: TactileEngine) {
        tactile.branchSwitchTick()
        shareSelectedIds.removeAll()
    }

    func handleCompactContext(
        chat: ChatSessionStore,
        responder: ResponderStore,
        tactile: TactileEngine
    ) {
        if let err = ChatViewHelpers.compactValidationError(chat: chat, responder: responder) {
            showTransientNotice(kind: .error, message: err)
            return
        }
        tactile.modeToggle()
        closeSessionPanel()
        sessionPanel.isCompacting = true
        Task {
            defer { sessionPanel.isCompacting = false }
            await chat.compactContext(selection: responder.buildSelectionOverrides())
        }
    }

    func showTransientNotice(kind: ChatNoticeKind, message: String, durationMs: Int = 2000) {
        transientDismissTask?.cancel()
        transientNotice = ChatHeaderNoticeItem(kind: kind, message: message)
        transientDismissTask = Task { [weak self] in
            do {
                try await Task.sleep(for: .milliseconds(durationMs))
            } catch {
                return
            }
            guard !Task.isCancelled else { return }
            self?.transientNotice = nil
        }
    }

    func resetForBranchSwitch(
        continuity: WorkspaceContinuityStore?,
        mediaCoordinator: ComposerMediaCoordinator?
    ) {
        entryViewNode = nil
        dismissSaveAgentDialog(continuity: continuity)
        cancelEditing(mediaCoordinator: mediaCoordinator)
        exitSharePreview()
        mapController.resetForBranchSwitch()
        sessionPanel.resetDraftEnvironment()
        closeSessionPanel()
    }

    /// Cleans up ephemeral view-local overlay tasks on view disappear WITHOUT clearing
    /// container-owned continuity drafts (such as `router.chatContinuity.saveAgentDraft`).
    func cleanup() {
        isTearingDown = true
        entryViewNode = nil
        localSaveAgentDraft = nil
        mapController.close()
        closeSessionPanel()
        transientDismissTask?.cancel()
    }
}
