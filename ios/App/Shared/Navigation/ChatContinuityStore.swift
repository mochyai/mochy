import CoreGraphics
import Foundation
import MochyCore
import Observation

/// Account + branch key isolating per-branch transcript scroll and edit continuity snapshots.
struct ContinuityBranchKey: Hashable, Sendable {
    let accountKey: String?
    let branchKey: String

    init(accountKey: String?, branchId: String?) {
        self.accountKey = accountKey
        let trimmed = branchId?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        self.branchKey = trimmed.isEmpty ? "__draft__" : trimmed
    }
}

/// Persisted transcript scroll anchor and off-bottom counters surviving shell transitions and
/// widening reflows without clamping to top.
struct ChatScrollContinuitySnapshot: Equatable, Sendable {
    var isNearBottom: Bool
    var userScrolledUp: Bool
    var unreadWhileScrolledUp: Int
    var completedWhileScrolledUp: Bool
    var anchorMessageId: String?
    var anchorOffsetFromTop: CGFloat
    var distanceFromBottom: CGFloat
    var contentOffsetY: CGFloat
    var scrollRatio: CGFloat
    var wasPinnedToBottom: Bool
    var hasValidOffset: Bool

    init(
        isNearBottom: Bool = true,
        userScrolledUp: Bool = false,
        unreadWhileScrolledUp: Int = 0,
        completedWhileScrolledUp: Bool = false,
        anchorMessageId: String? = nil,
        anchorOffsetFromTop: CGFloat = 0,
        distanceFromBottom: CGFloat = 0,
        contentOffsetY: CGFloat = 0,
        scrollRatio: CGFloat = 1.0,
        wasPinnedToBottom: Bool = true,
        hasValidOffset: Bool = false
    ) {
        self.isNearBottom = isNearBottom
        self.userScrolledUp = userScrolledUp
        self.unreadWhileScrolledUp = unreadWhileScrolledUp
        self.completedWhileScrolledUp = completedWhileScrolledUp
        self.anchorMessageId = anchorMessageId
        self.anchorOffsetFromTop = anchorOffsetFromTop
        self.distanceFromBottom = distanceFromBottom
        self.contentOffsetY = contentOffsetY
        self.scrollRatio = scrollRatio
        self.wasPinnedToBottom = wasPinnedToBottom
        self.hasValidOffset = hasValidOffset
    }
}

/// Persisted in-progress message edit session (including tree metadata and edit-mode attachments)
/// preserved across Compact<->Regular transitions and map-originated edits.
struct ChatEditContinuitySnapshot: Equatable {
    let editSessionId: UUID
    let message: ChatMessageItem
    var text: String
    let originBranchId: String?
    let fromMap: Bool
    let treeId: String?
    let parentNo: Int?
    let fromRoot: Bool
    var attachments: [MessageAttachment]

    init(
        editSessionId: UUID = UUID(),
        message: ChatMessageItem,
        text: String,
        originBranchId: String? = nil,
        fromMap: Bool = false,
        treeId: String? = nil,
        parentNo: Int? = nil,
        fromRoot: Bool = false,
        attachments: [MessageAttachment] = []
    ) {
        self.editSessionId = editSessionId
        self.message = message
        self.text = text
        self.originBranchId = originBranchId
        self.fromMap = fromMap
        self.treeId = treeId
        self.parentNo = parentNo
        self.fromRoot = fromRoot
        self.attachments = attachments
    }
}

/// Saved overview viewport camera restored when leaving map detail view after a shell switch.
struct ChatMapViewportSnapshot: Equatable, Sendable {
    var x: CGFloat
    var y: CGFloat
    var zoom: CGFloat
    var selectedNodeId: String?

    init(x: CGFloat, y: CGFloat, zoom: CGFloat, selectedNodeId: String? = nil) {
        self.x = x
        self.y = y
        self.zoom = zoom
        self.selectedNodeId = selectedNodeId
    }
}

/// Persisted Conversation Map viewport and selection state surviving Compact<->Regular shell transitions.
struct ChatMapContinuitySnapshot: Equatable, Sendable {
    var isOpen: Bool
    var selectedNodeId: String?
    var scale: CGFloat
    var offsetX: CGFloat
    var offsetY: CGFloat
    var detailWorkNodeId: String?
    var detailWorkTitle: String?
    var returnViewport: ChatMapViewportSnapshot?

    init(
        isOpen: Bool = false,
        selectedNodeId: String? = nil,
        scale: CGFloat = 1.0,
        offsetX: CGFloat = 0,
        offsetY: CGFloat = 118,
        detailWorkNodeId: String? = nil,
        detailWorkTitle: String? = nil,
        returnViewport: ChatMapViewportSnapshot? = nil
    ) {
        self.isOpen = isOpen
        self.selectedNodeId = selectedNodeId
        self.scale = scale
        self.offsetX = offsetX
        self.offsetY = offsetY
        self.detailWorkNodeId = detailWorkNodeId
        self.detailWorkTitle = detailWorkTitle
        self.returnViewport = returnViewport
    }
}

/// Persisted multi-select share preview state surviving Compact<->Regular shell transitions.
struct ChatShareContinuitySnapshot: Equatable, Sendable {
    var isSelectingForShare: Bool
    var selectedMessageIds: Set<String>
    var includeRetries: Bool
    var isDarkTheme: Bool
    var exportedJPEGData: Data?
    var isExportSheetOpen: Bool
    var statusMessage: String?
    var isError: Bool

    init(
        isSelectingForShare: Bool = false, selectedMessageIds: Set<String> = [],
        includeRetries: Bool = false, isDarkTheme: Bool = false,
        exportedJPEGData: Data? = nil, isExportSheetOpen: Bool = false,
        statusMessage: String? = nil, isError: Bool = false
    ) {
        self.isSelectingForShare = isSelectingForShare; self.selectedMessageIds = selectedMessageIds
        self.includeRetries = includeRetries; self.isDarkTheme = isDarkTheme
        self.exportedJPEGData = exportedJPEGData; self.isExportSheetOpen = isExportSheetOpen
        self.statusMessage = statusMessage; self.isError = isError
    }
}

enum SaveAgentDraftAction: String, Equatable, Sendable {
    case update
    case createNew
}

/// Container-owned draft for an active unfinished Save Agent modal dialog so layout transitions
/// preserve both the immutable target identity and the user's unsaved form fields.
struct SaveAgentDialogDraft: Equatable {
    let sessionId: UUID
    let originBranchId: String?
    let presetId: String?
    let presetVersion: Int?
    let presetSnapshot: AgentPreset?
    let managedSnapshot: ManagedAgent?
    var name: String
    var saveAction: SaveAgentDraftAction
    var mode: AgentWorkMode
    var modelId: String
    var thinking: String
    var tools: [String]
    var skills: [String]
    var envLocked: Bool
    var isSubmitting: Bool
    var errorMessage: String?

    init(
        sessionId: UUID = UUID(),
        originBranchId: String? = nil,
        presetId: String? = nil,
        presetVersion: Int? = nil,
        presetSnapshot: AgentPreset? = nil,
        managedSnapshot: ManagedAgent? = nil,
        name: String = "",
        saveAction: SaveAgentDraftAction = .createNew,
        mode: AgentWorkMode = .agent,
        modelId: String = "",
        thinking: String = "",
        tools: [String] = [],
        skills: [String] = [],
        envLocked: Bool = false,
        isSubmitting: Bool = false,
        errorMessage: String? = nil
    ) {
        self.sessionId = sessionId
        self.originBranchId = originBranchId
        self.presetId = presetId
        self.presetVersion = presetVersion
        self.presetSnapshot = presetSnapshot
        self.managedSnapshot = managedSnapshot
        self.name = name
        self.saveAction = saveAction
        self.mode = mode
        self.modelId = modelId
        self.thinking = thinking
        self.tools = tools
        self.skills = skills
        self.envLocked = envLocked
        self.isSubmitting = isSubmitting
        self.errorMessage = errorMessage
    }
}

/// Container-owned workspace continuity store held on `AppNavigationRouter` and cleared
/// immediately on account/server scope changes.
@Observable
@MainActor
final class WorkspaceContinuityStore {
    private(set) var scrollByKey: [ContinuityBranchKey: ChatScrollContinuitySnapshot] = [:]
    private(set) var editByKey: [ContinuityBranchKey: ChatEditContinuitySnapshot] = [:]
    private(set) var mapByKey: [ContinuityBranchKey: ChatMapContinuitySnapshot] = [:]
    private(set) var shareByKey: [ContinuityBranchKey: ChatShareContinuitySnapshot] = [:]
    var saveAgentDraft: SaveAgentDialogDraft?

    init() {}

    func scrollSnapshot(for key: ContinuityBranchKey) -> ChatScrollContinuitySnapshot? {
        scrollByKey[key]
    }

    func setScrollSnapshot(_ snapshot: ChatScrollContinuitySnapshot?, for key: ContinuityBranchKey) {
        if let snapshot {
            scrollByKey[key] = snapshot
        } else {
            scrollByKey.removeValue(forKey: key)
        }
    }

    func updateScrollSnapshot(
        for key: ContinuityBranchKey,
        _ mutate: (inout ChatScrollContinuitySnapshot) -> Void
    ) {
        var current = scrollByKey[key] ?? ChatScrollContinuitySnapshot()
        mutate(&current)
        scrollByKey[key] = current
    }

    func clearScrollSnapshot(for key: ContinuityBranchKey) {
        scrollByKey.removeValue(forKey: key)
    }

    func editSnapshot(for key: ContinuityBranchKey) -> ChatEditContinuitySnapshot? {
        editByKey[key]
    }

    func editSnapshots(forBranch branchId: String) -> [ChatEditContinuitySnapshot] {
        let trimmed = branchId.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return [] }
        return editByKey.compactMap { key, snap in
            key.branchKey == trimmed ? snap : nil
        }
    }

    func setEditSnapshot(_ snapshot: ChatEditContinuitySnapshot?, for key: ContinuityBranchKey) {
        if let snapshot {
            editByKey[key] = snapshot
        } else {
            editByKey.removeValue(forKey: key)
        }
    }

    func clearEditSnapshot(for key: ContinuityBranchKey) {
        editByKey.removeValue(forKey: key)
    }

    func mapSnapshot(for key: ContinuityBranchKey) -> ChatMapContinuitySnapshot? {
        mapByKey[key]
    }

    func setMapSnapshot(_ snapshot: ChatMapContinuitySnapshot?, for key: ContinuityBranchKey) {
        if let snapshot {
            mapByKey[key] = snapshot
        } else {
            mapByKey.removeValue(forKey: key)
        }
    }

    func clearMapSnapshot(for key: ContinuityBranchKey) {
        mapByKey.removeValue(forKey: key)
    }

    func shareSnapshot(for key: ContinuityBranchKey) -> ChatShareContinuitySnapshot? {
        shareByKey[key]
    }

    func setShareSnapshot(_ snapshot: ChatShareContinuitySnapshot?, for key: ContinuityBranchKey) {
        if var snapshot {
            if snapshot.isSelectingForShare, snapshot.statusMessage == nil, !snapshot.isError,
               let existing = shareByKey[key] {
                snapshot.statusMessage = existing.statusMessage
                snapshot.isError = existing.isError
            }
            shareByKey[key] = snapshot
        } else {
            shareByKey.removeValue(forKey: key)
        }
    }

    func updateShareExport(
        jpegData: Data?,
        isSheetOpen: Bool,
        statusMessage: String? = nil,
        isError: Bool = false,
        for key: ContinuityBranchKey
    ) {
        var current = shareByKey[key] ?? ChatShareContinuitySnapshot(isSelectingForShare: true)
        current.exportedJPEGData = jpegData
        current.isExportSheetOpen = isSheetOpen
        current.statusMessage = statusMessage
        current.isError = isError
        shareByKey[key] = current
    }

    func updateShareFeedback(statusMessage: String?, isError: Bool, for key: ContinuityBranchKey) {
        var current = shareByKey[key] ?? ChatShareContinuitySnapshot(isSelectingForShare: true)
        current.statusMessage = statusMessage
        current.isError = isError
        shareByKey[key] = current
    }

    func clearShareSnapshot(for key: ContinuityBranchKey) {
        shareByKey.removeValue(forKey: key)
    }

    func setSaveAgentDraft(_ draft: SaveAgentDialogDraft?) {
        saveAgentDraft = draft
    }

    func setSaveAgentSubmitting(_ submitting: Bool, for sessionId: UUID? = nil) {
        guard var current = saveAgentDraft else { return }
        if let sessionId, current.sessionId != sessionId { return }
        current.isSubmitting = submitting
        saveAgentDraft = current
    }

    func clearSaveAgentDraft(ifMatching sessionId: UUID? = nil) {
        if let sessionId, saveAgentDraft?.sessionId != sessionId {
            return
        }
        saveAgentDraft = nil
    }

    func clearBranch(_ branchId: String) {
        let trimmed = branchId.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        scrollByKey = scrollByKey.filter { $0.key.branchKey != trimmed }
        editByKey = editByKey.filter { $0.key.branchKey != trimmed }
        mapByKey = mapByKey.filter { $0.key.branchKey != trimmed }
        shareByKey = shareByKey.filter { $0.key.branchKey != trimmed }
        if saveAgentDraft?.originBranchId == trimmed {
            saveAgentDraft = nil
        }
    }

    func clearAll() {
        scrollByKey.removeAll()
        editByKey.removeAll()
        mapByKey.removeAll()
        shareByKey.removeAll()
        saveAgentDraft = nil
    }
}
