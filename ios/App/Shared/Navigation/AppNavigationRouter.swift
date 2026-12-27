import Foundation
import MochyCore
import Observation
import SwiftUI

/// App-wide navigation router owning top-level tab selection, chat navigation stack,
/// capability fallbacks, per-destination inspector state, route-keyed Settings drafts,
/// ordered Escape dispatch, cross-shell continuity, and deep-link routing.
@Observable
@MainActor
final class AppNavigationRouter {
    @ObservationIgnored let sessionStore: AppSessionStore
    @ObservationIgnored let capabilitiesStore: CapabilitiesStore
    @ObservationIgnored let conversationListStore: ConversationListStore
    @ObservationIgnored let chatSessionStore: ChatSessionStore
    @ObservationIgnored let responderStore: ResponderStore
    @ObservationIgnored let cloudSpaceStore: CloudSpaceStore
    @ObservationIgnored weak var mediaCoordinator: ComposerMediaCoordinator?

    let settingsDrafts = SettingsEditorDraftStore()
    let chatContinuity: WorkspaceContinuityStore

    enum PendingSettingsDiscard {
        case slot(SettingsDraftKey, () -> Void)
        case all(() -> Void)
    }

    var activeTab: AppDockTab = .chat
    var chatPath: [ChatRoute] = [] {
        didSet {
            if !suppressChatPathSelectionTracking,
               !chatPath.isEmpty,
               chatPath != lastSilentChatPath {
                explicitChatSelectionToken &+= 1
            }
        }
    }
    var cloudSpacePath: [CloudSpaceRoute] = []
    var collapsedMasterTabs: Set<AppDockTab> = []
    var selectedSettingsSection: SettingsSection = .account {
        didSet {
            if !suppressSettingsSelectionTracking {
                hasExplicitSettingsSelection = true
            }
        }
    }
    var hasExplicitSettingsSelection: Bool = false
    var settingsPath: [SettingsRoute] = []
    var selectedEnvironmentId: String = "" {
        didSet {
            if oldValue != selectedEnvironmentId {
                environmentPreviewFile = nil
            }
        }
    }
    var environmentWorkTabByEnvId: [String: String] = [:]
    var isExplicitNewDraft: Bool = false

    /// Single-source-of-truth inspector state per destination.
    var chatInspector: ChatInspectorItem?
    var fileSpacePreviewFile: PreviewFile?
    var environmentPreviewFile: PreviewFile?

    var pendingSearchFocus: Bool = false
    var showingAddServerSheet: Bool = false
    var lastCloudDirectory: String = ""
    var pendingSettingsSection: SettingsSection?
    var chatScrollToTopToken: Int = 0
    var explicitChatSelectionToken: Int = 0
    var scopeResetToken: Int = 0
    var pendingDeepLinkBranchId: String?
    var pendingSettingsDiscard: PendingSettingsDiscard?
    var pendingUnscopedInboundItem: SharedInboundItem? {
        didSet {
            if let item = pendingUnscopedInboundItem,
               deferredUnscopedInboundItemIds.contains(item.id) {
                pendingUnscopedInboundItem = nil
            }
        }
    }

    enum ModalInputScope {
        case global
        case tab(AppDockTab)
    }

    @ObservationIgnored var onConsumeInboundShare: ((_ id: String?) -> Void)?
    @ObservationIgnored var onConfirmUnscopedInboundItem: ((SharedInboundItem) -> Void)?
    @ObservationIgnored var onDiscardUnscopedInboundItem: ((SharedInboundItem) -> Void)?
    @ObservationIgnored private(set) var deferredUnscopedInboundItemIds: Set<String> = []
    @ObservationIgnored private(set) var lastSilentChatPath: [ChatRoute]?
    @ObservationIgnored var hasAcceptedExplicitNavigation = false
    @ObservationIgnored var lastSyncedIsRegularShell: Bool?
    @ObservationIgnored var prefersOverlayMaster = false
    @ObservationIgnored private var suppressSettingsSelectionTracking = false
    @ObservationIgnored private var suppressChatPathSelectionTracking = false
    @ObservationIgnored var escapeHandlers: [EscapeHandlerEntry] = []
    @ObservationIgnored var escapeRegistrationSeq: UInt64 = 0
    @ObservationIgnored var modalInputOwners: [UUID: ModalInputScope] = [:]

    var effectiveActiveTab: AppDockTab {
        switch activeTab {
        case .cloudSpace where !capabilitiesStore.showCloudSpace:
            return .chat
        case .environments where !capabilitiesStore.showEnvironments:
            return .chat
        default:
            return activeTab
        }
    }

    func deferUnscopedInboundItem(_ item: SharedInboundItem) {
        deferredUnscopedInboundItemIds.insert(item.id)
        if pendingUnscopedInboundItem?.id == item.id {
            pendingUnscopedInboundItem = nil
        }
        onConsumeInboundShare?(nil)
    }

    var activeBranchInPath: String? {
        if case .branch(let id) = chatPath.last { return id }
        return nil
    }

    init(
        sessionStore: AppSessionStore,
        capabilitiesStore: CapabilitiesStore,
        conversationListStore: ConversationListStore,
        chatSessionStore: ChatSessionStore,
        responderStore: ResponderStore,
        cloudSpaceStore: CloudSpaceStore
    ) {
        self.sessionStore = sessionStore
        self.capabilitiesStore = capabilitiesStore
        self.conversationListStore = conversationListStore
        self.chatSessionStore = chatSessionStore
        self.responderStore = responderStore
        self.cloudSpaceStore = cloudSpaceStore
        self.chatContinuity = WorkspaceContinuityStore()
    }

    /// Navigates to a branch if the session is ready, or queues it for post-auth restoration.
    func openBranch(_ branchId: String) {
        guard case .ready = sessionStore.state else {
            pendingDeepLinkBranchId = branchId
            return
        }
        pendingDeepLinkBranchId = nil
        hasAcceptedExplicitNavigation = true
        isExplicitNewDraft = false
        lastSilentChatPath = nil
        if activeBranchInPath != branchId {
            clearActiveInspectors()
        }
        if chatPath.last != .branch(branchId) {
            suppressChatPathSelectionTracking = true
            chatPath = [.branch(branchId)]
            suppressChatPathSelectionTracking = false
        }
        explicitChatSelectionToken &+= 1
        conversationListStore.lastOpenedBranchId = branchId
    }

    /// Synchronizes the top of `chatPath` when `ChatSessionStore` confirms a branch ID
    /// (first send from `.newDraft`, fork, regenerate, or direct store open). Never pushes
    /// onto an empty `chatPath` after the user returned to the Compact conversation list.
    @discardableResult
    func adoptOpenedBranchIfNeeded(_ branchId: String) -> Bool {
        let trimmed = branchId.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, let currentTop = chatPath.last else { return false }
        let target: ChatRoute = .branch(trimmed)
        if currentTop == target {
            isExplicitNewDraft = false
            return true
        }
        if case .branch(let previousId) = currentTop, previousId != trimmed {
            clearActiveInspectors()
        }
        isExplicitNewDraft = false
        var updated = chatPath
        updated[updated.count - 1] = target
        setSilentChatPath(updated)
        return true
    }

    /// Restores the last opened branch on cold start only if no explicit navigation occurred yet.
    func restoreColdStartBranchIfUnnavigated(_ branchId: String) {
        let trimmed = branchId.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty,
              !hasAcceptedExplicitNavigation,
              activeTab == .chat,
              chatPath.isEmpty else { return }
        setSilentChatPath([.branch(trimmed)])
    }

    /// Opens an existing conversation branch on the `消息` tab, guarding unsaved Settings drafts.
    func openConversation(_ branchId: String) {
        let trimmed = branchId.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        performLeavingSettingsIfNeeded { [weak self] in
            guard let self else { return }
            self.activeTab = .chat
            self.openBranch(trimmed)
        }
    }

    /// Opens a fresh unsent draft on the `消息` tab and clears `lastOpenedBranchId`.
    func openNewDraft() {
        pendingDeepLinkBranchId = nil
        hasAcceptedExplicitNavigation = true
        activeTab = .chat
        isExplicitNewDraft = true
        lastSilentChatPath = nil
        clearActiveInspectors()
        conversationListStore.lastOpenedBranchId = nil
        chatSessionStore.openNewDraft()
        responderStore.markNewSession()
        suppressChatPathSelectionTracking = true
        chatPath = [.newDraft]
        suppressChatPathSelectionTracking = false
        explicitChatSelectionToken &+= 1
    }

    // MARK: - Per-Destination Inspector State

    func openChatFilePreview(_ file: PreviewFile) {
        chatInspector = .filePreview(file)
    }

    func openChatToolSource(_ calls: [ToolCallItem]) {
        guard !calls.isEmpty else { return }
        chatInspector = .toolSource(calls)
    }

    func closeChatInspector() {
        chatInspector = nil
    }

    func openFileSpacePreview(_ file: PreviewFile) {
        fileSpacePreviewFile = file
    }

    func closeFileSpacePreview() {
        fileSpacePreviewFile = nil
    }

    func openEnvironmentPreview(_ file: PreviewFile) {
        environmentPreviewFile = file
    }

    func closeEnvironmentPreview() {
        environmentPreviewFile = nil
    }

    /// Reconciles router state after deleting `branchId`, preserving a valid Regular detail
    /// destination (`.newDraft`) and clearing stale inspectors, drafts, active store state, and continuity caches.
    func reconcileDeletedBranch(_ branchId: String) {
        let trimmed = branchId.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        // Release any isolated `__edit__:<uuid>` attachments before clearing continuity snapshots.
        for editSnapshot in chatContinuity.editSnapshots(forBranch: trimmed) {
            let editKey = ComposerMediaCoordinator.editBranchKey(for: editSnapshot.editSessionId)
            mediaCoordinator?.clearEditOwner(forEditBranchKey: editKey)
            chatSessionStore.clearBranchState(forBranchId: editKey)
        }
        chatContinuity.clearBranch(trimmed)
        chatSessionStore.clearBranchState(forBranchId: trimmed)
        if conversationListStore.lastOpenedBranchId == trimmed {
            conversationListStore.lastOpenedBranchId = nil
        }
        let wasActiveInStore = chatSessionStore.activeBranchId == trimmed
            || chatSessionStore.loadedBranchId == trimmed
            || chatSessionStore.reconciledBranchId == trimmed
        if wasActiveInStore {
            clearActiveInspectors()
            chatSessionStore.openNewDraft()
            responderStore.markNewSession()
        }
        guard activeBranchInPath == trimmed || chatPath.contains(.branch(trimmed)) else { return }
        clearActiveInspectors()
        isExplicitNewDraft = false
        setSilentChatPath(lastSyncedIsRegularShell == true ? [.newDraft] : [])
    }

    /// Clears chat inspector presentation state when switching branches or popping back to list.
    func clearActiveInspectors() {
        closeChatInspector()
    }

    /// Quotes text/file context into the chat composer and switches to `消息`.
    func quoteToComposer(_ text: String, targetBranchId: String? = nil) {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }

        performLeavingSettingsIfNeeded { [weak self] in
            guard let self else { return }
            self.pendingDeepLinkBranchId = nil
            self.hasAcceptedExplicitNavigation = true
            self.activeTab = .chat

            let normalizedTarget = targetBranchId?.trimmingCharacters(in: .whitespacesAndNewlines)
            if let normalizedTarget, !normalizedTarget.isEmpty {
                self.openBranch(normalizedTarget)
            } else if self.chatPath.isEmpty {
                self.openNewDraft()
            }

            let destinationBranch = (normalizedTarget?.isEmpty == false) ? normalizedTarget : self.activeBranchInPath
            self.chatSessionStore.appendDraftText(trimmed, forBranchId: destinationBranch)
        }
    }

    func requestSearchFocus() { pendingSearchFocus = true }

    func consumePendingSearchFocus() -> Bool {
        guard pendingSearchFocus else { return false }
        pendingSearchFocus = false
        return true
    }

    /// Runs `action` immediately unless leaving `.settings` is intercepted by an unsaved draft.
    func performLeavingSettingsIfNeeded(_ action: @escaping () -> Void) {
        guard activeTab == .settings else {
            action()
            return
        }
        if settingsDrafts.hasAnyDirtyDraft {
            pendingSettingsDiscard = .all(action)
            return
        }
        action()
    }

    func selectSettingsSection(_ section: SettingsSection) {
        selectedSettingsSection = section
    }

    func selectDestinationTab(_ tab: AppDockTab) {
        pendingDeepLinkBranchId = nil
        hasAcceptedExplicitNavigation = true
        activeTab = tab
    }

    /// Clears navigation memory, inspectors, continuity state, and Settings editor drafts on account switch.
    func resetForScopeChange() {
        activeTab = .chat
        setSilentChatPath([])
        cloudSpacePath = []
        collapsedMasterTabs.removeAll()
        suppressSettingsSelectionTracking = true
        selectedSettingsSection = .account
        suppressSettingsSelectionTracking = false
        hasExplicitSettingsSelection = false
        settingsPath = []
        selectedEnvironmentId = ""
        environmentWorkTabByEnvId = [:]
        isExplicitNewDraft = false
        closeChatInspector()
        closeFileSpacePreview()
        closeEnvironmentPreview()
        chatContinuity.clearAll()
        cloudSpaceStore.clearPendingModalDraft()
        settingsDrafts.clearAll()
        pendingSettingsDiscard = nil
        deferredUnscopedInboundItemIds.removeAll()
        pendingUnscopedInboundItem = nil
        modalInputOwners.removeAll()
        pendingSearchFocus = false
        lastCloudDirectory = ""
        pendingSettingsSection = nil
        pendingDeepLinkBranchId = nil
        hasAcceptedExplicitNavigation = false
        lastSilentChatPath = nil
        lastSyncedIsRegularShell = nil
        scopeResetToken &+= 1
    }

    func setSilentChatPath(_ path: [ChatRoute]) {
        lastSilentChatPath = path
        suppressChatPathSelectionTracking = true
        chatPath = path
        suppressChatPathSelectionTracking = false
    }
}
