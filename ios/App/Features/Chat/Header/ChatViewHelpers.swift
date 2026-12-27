import MochyCore
import SwiftUI

/// Split geometry for half-open tabletop landscape posture with a horizontal division crease.
struct TabletopSplitLayout: Equatable, Sendable {
    let upperHeight: CGFloat
    let creaseGap: CGFloat
    let lowerHeight: CGFloat
}

/// Pure resolution & system integration helpers for `ChatView` keeping `ChatView.swift` concise.
@MainActor
enum ChatViewHelpers {
    static func resolveHeaderAvatars(
        summary: ConversationSummary?,
        messages: [ChatMessageItem],
        responder: ResponderStore
    ) -> [AvatarEntry] {
        if let responders = summary?.responders, !responders.isEmpty {
            let resolved = AvatarEntry.from(responders: responders, models: responder.models)
            if !resolved.isEmpty { return resolved }
        }
        if let lastAssistant = messages.last(where: { $0.role == .assistant && !$0.isHidden }) {
            let entries = AvatarEntry.single(
                mode: lastAssistant.senderMode,
                modelId: lastAssistant.senderModel,
                displayName: lastAssistant.senderName
            )
            if !entries.isEmpty { return entries }
        }
        return AvatarEntry.single(
            mode: responder.mode.rawValue,
            modelId: responder.selectedModel?.key ?? responder.selectedModel?.id,
            displayName: responder.displayTitle
        )
    }

    static func compactValidationError(
        chat: ChatSessionStore,
        responder: ResponderStore
    ) -> String? {
        if chat.activeBranchId == nil {
            return "新对话暂无可压缩的上下文"
        }
        if chat.isStreaming {
            return "当前正在回复中，请稍后再压缩上下文"
        }
        if responder.selectedModel?.isPureImage == true {
            return "当前图片生成模型不支持上下文压缩"
        }
        if !chat.canCompactContext {
            return "当前没有可压缩的历史对话"
        }
        return nil
    }

    static func finishObservedRun(
        chat: ChatSessionStore,
        tactile: TactileEngine,
        sound: AmbientSoundEngine,
        isNearBottom: Bool
    ) -> Bool {
        let hadError = chat.latestTrouble?.kind == .error || chat.messages.last?.errorText != nil
        let wasStopped = chat.isStopping || chat.messages.last?.isIncomplete == true
        let completedOffscreen = !isNearBottom && !hadError && !wasStopped
        if !wasStopped {
            tactile.runEnded(succeeded: !hadError)
            if !hadError { sound.playCompletionChime() }
        }
        return completedOffscreen
    }

    static func messageBelongsToCurrentBranch(
        _ message: ChatMessageItem,
        editingOriginBranchId: String?,
        activeBranchId: String?,
        activeTreeId: String?,
        messages: [ChatMessageItem],
        allowTreeMapMatch: Bool = false,
        editingTreeId: String? = nil,
        mapTreeId: String? = nil,
        mapMessages: [ChatMessageItem] = []
    ) -> Bool {
        guard editingOriginBranchId == activeBranchId else { return false }
        if messages.contains(where: { $0.id == message.id }) {
            return true
        }
        if allowTreeMapMatch,
           let activeTreeId,
           !activeTreeId.isEmpty {
            if mapTreeId == activeTreeId,
               mapMessages.contains(where: { $0.id == message.id }) {
                return true
            }
            if editingTreeId == activeTreeId {
                return true
            }
        }
        return false
    }

    static func resolveEditForkParentNodeId(
        for message: ChatMessageItem,
        in messages: [ChatMessageItem],
        mapMessages: [ChatMessageItem] = [],
        explicitParentNo: Int? = nil,
        fromRoot: Bool = false
    ) -> String? {
        guard !fromRoot else { return nil }
        if let parentNo = message.parentNo ?? explicitParentNo.map(Int64.init) {
            guard parentNo > 0 else { return nil }
            if let parent = messages.first(where: { $0.rowNo == parentNo })
                ?? mapMessages.first(where: { $0.rowNo == parentNo }) {
                return parent.nodeId ?? parent.id
            }
            return nil
        }
        guard let idx = messages.lastIndex(where: {
            $0.id == message.id || (message.nodeId != nil && $0.nodeId == message.nodeId)
        }), idx > 0 else {
            return nil
        }
        let parent = messages[idx - 1]
        return parent.nodeId ?? parent.id
    }

    /// Walks up the conversation tree from an assistant map node to locate the explicit
    /// user-turn `rowNo` (`at_no`) for regeneration so sibling-branch retries never omit `atNo`.
    static func resolveRetryUserTurnNo(
        for node: ConversationMapNode,
        rawMessages: [ChatMessageItem],
        fallbackMessages: [ChatMessageItem]
    ) -> Int64? {
        var byRowNo: [Int64: ChatMessageItem] = [:]
        var byId: [String: ChatMessageItem] = [:]
        for msg in fallbackMessages {
            byId[msg.id] = msg
            if let no = msg.rowNo, no > 0 { byRowNo[no] = msg }
        }
        for msg in rawMessages {
            byId[msg.id] = msg
            if let no = msg.rowNo, no > 0 { byRowNo[no] = msg }
        }

        var cursor: ChatMessageItem?
        if node.isLivePlaceholder {
            let parent = node.parentSourceId.flatMap { byId[$0] } ?? node.parentId.flatMap { byId[$0] }
            if let parent, parent.role == .user, let no = parent.rowNo, no > 0 {
                return no
            }
            cursor = parent
        } else {
            cursor = byId[node.message.id] ?? node.message
        }

        var visitedRowNos = Set<Int64>()
        var visitedIds = Set<String>()
        var steps = 0
        let maxSteps = max(32, rawMessages.count + fallbackMessages.count + 4)

        while let current = cursor, steps < maxSteps {
            steps += 1
            if let pNo = current.parentNo, pNo > 0, visitedRowNos.insert(pNo).inserted,
               let parent = byRowNo[pNo] {
                if parent.role == .user {
                    let resolved = parent.rowNo ?? pNo
                    return resolved > 0 ? resolved : nil
                }
                cursor = parent
                continue
            }
            if current.id == node.message.id,
               let parentId = node.parentSourceId ?? node.parentId,
               visitedIds.insert(parentId).inserted,
               let parent = byId[parentId] {
                if parent.role == .user {
                    return parent.rowNo.flatMap { $0 > 0 ? $0 : nil }
                }
                cursor = parent
                continue
            }
            break
        }
        return nil
    }

    /// Lightweight tree-level activity fingerprint so `ChatView` detects sibling-branch runs
    /// and completions in the same tree while the Conversation Map is open.
    static func activeTreeActivitySignature(
        treeId: String?,
        listStore: ConversationListStore
    ) -> String {
        guard let treeId, !treeId.isEmpty else { return "" }
        let entries = listStore.allBranches
            .filter { $0.treeId == treeId }
            .sorted { $0.branchId < $1.branchId }
            .map { summary -> String in
                let latestRun = summary.branch.latestRun?.runId ?? ""
                let latestStatus = summary.latestRunOutcome?.rawValue ?? ""
                let activeRun = summary.activeRunId ?? ""
                let updated = Int64(summary.updatedAt.timeIntervalSinceReferenceDate * 1000)
                return "\(summary.branchId):\(summary.pathEnd):\(summary.isRunning ? 1 : 0):\(activeRun):\(latestRun):\(latestStatus):\(updated)"
            }
        return "\(treeId)|\(listStore.feedStatus.rawValue)|\(entries.joined(separator: ";"))"
    }

    /// Minimum net usable heights matching the cross-platform tabletop chat split spec.
    static let tabletopMinUpperHeight: CGFloat = 140
    static let tabletopMinLowerHeight: CGFloat = 148

    /// Returns whether the bottom dock should render its auxiliary region (including hoisted
    /// composer edit/error banners and attachment tray in Tabletop split so the pinned composer
    /// card stays strictly below the `148pt` lower-half net budget).
    static func hasTabletopAuxiliaryContent(
        hasEntryView: Bool,
        hasInboxItems: Bool,
        isTabletopSplit: Bool,
        hasComposerAux: Bool
    ) -> Bool {
        hasEntryView || hasInboxItems || (isTabletopSplit && hasComposerAux)
    }

    /// Resolves upper/lower tabletop regions around an active horizontal fold/occlusion inside
    /// the chat pane via `AdaptiveLayoutMetrics.resolveHorizontalFoldBand`. Falls back cleanly
    /// to normal single-column layout (`nil`) whenever either half is below minimum height.
    static func resolveTabletopLayout(
        metrics: AdaptiveLayoutMetrics,
        paneSize: CGSize,
        paneGlobalFrame: CGRect,
        bottomSafeInset: CGFloat
    ) -> TabletopSplitLayout? {
        guard metrics.isTabletopLandscapePose,
              paneSize.width > 0,
              paneSize.height > 0,
              !paneGlobalFrame.isEmpty else {
            return nil
        }
        guard let fold = metrics.resolveHorizontalFoldBand(
            paneLeftInWindow: Double(paneGlobalFrame.minX),
            paneRightInWindow: Double(paneGlobalFrame.minX + paneSize.width),
            paneTopInWindow: Double(paneGlobalFrame.minY),
            paneBottomInWindow: Double(paneGlobalFrame.minY + paneSize.height)
        ) else { return nil }

        let pad: CGFloat = fold.height < 4 ? 6 : 0
        let upperHeight = max(0, CGFloat(fold.y) - pad)
        let lowerStart = min(paneSize.height, CGFloat(fold.maxY) + pad)
        let creaseGap = max(0, lowerStart - upperHeight)
        let lowerHeight = max(0, paneSize.height - lowerStart)

        let minComposerLowerHeight = tabletopMinLowerHeight + max(0, bottomSafeInset)
        guard upperHeight >= tabletopMinUpperHeight,
              lowerHeight >= minComposerLowerHeight else {
            return nil
        }
        return TabletopSplitLayout(
            upperHeight: upperHeight,
            creaseGap: creaseGap,
            lowerHeight: lowerHeight
        )
    }
}

/// Shared composer auxiliary content (edit-fork banner, upload error notice, and attachment tray)
/// encapsulating media-target resolution and attachment mutations, reused inline in
/// `ComposerBarView` (`!isTabletopSplit`) and hoisted in `ChatBottomDockHost` (`isTabletopSplit`).
struct ComposerAuxContentView: View {
    let editingMessage: ChatMessageItem?
    let editBranchKey: String?
    let activeBranchId: String?
    let spacing: CGFloat
    let onCancelEdit: (() -> Void)?

    @Environment(ComposerMediaCoordinator.self) private var mediaCoordinator
    @Environment(TactileEngine.self) private var tactile

    private var isEditing: Bool { editingMessage != nil }
    private var resolvedTarget: (hasValidTarget: Bool, branchId: String?) {
        Self.resolveTarget(
            editingMessage: editingMessage,
            editBranchKey: editBranchKey,
            activeBranchId: activeBranchId
        )
    }
    private var errorMessage: String? {
        guard resolvedTarget.hasValidTarget else { return nil }
        return mediaCoordinator.uploadErrorMessage(forBranchId: resolvedTarget.branchId)
    }
    private var entries: [ComposerOrderedAttachment] {
        guard resolvedTarget.hasValidTarget else { return [] }
        return mediaCoordinator.orderedAttachments(forBranchId: resolvedTarget.branchId)
    }

    static func resolveTarget(
        editingMessage: ChatMessageItem?,
        editBranchKey: String?,
        activeBranchId: String?
    ) -> (hasValidTarget: Bool, branchId: String?) {
        let isEditing = editingMessage != nil
        return (!isEditing || editBranchKey != nil, isEditing ? editBranchKey : activeBranchId)
    }

    @MainActor
    static func hasContent(
        editingMessage: ChatMessageItem?,
        editBranchKey: String?,
        activeBranchId: String?,
        mediaCoordinator: ComposerMediaCoordinator
    ) -> Bool {
        if editingMessage != nil { return true }
        let target = resolveTarget(
            editingMessage: editingMessage,
            editBranchKey: editBranchKey,
            activeBranchId: activeBranchId
        )
        guard target.hasValidTarget else { return false }
        if mediaCoordinator.uploadErrorMessage(forBranchId: target.branchId) != nil { return true }
        return !mediaCoordinator.orderedAttachments(forBranchId: target.branchId).isEmpty
    }

    var body: some View {
        if editingMessage != nil || errorMessage != nil || !entries.isEmpty {
            VStack(alignment: .leading, spacing: spacing) {
                if let editingMessage {
                    ComposerEditForkBannerView(message: editingMessage) {
                        tactile.branchSwitchTick()
                        onCancelEdit?()
                    }
                    .transition(.opacity)
                }
                if let errorMessage {
                    ComposerErrorNoticeView(message: errorMessage) {
                        guard resolvedTarget.hasValidTarget else { return }
                        mediaCoordinator.clearUploadErrorMessage(forBranchId: resolvedTarget.branchId)
                    }
                    .transition(.opacity)
                }
                if !entries.isEmpty {
                    ComposerImageTrayView(
                        entries: entries,
                        isEditing: isEditing,
                        onRemove: { id in
                            guard resolvedTarget.hasValidTarget else { return }
                            mediaCoordinator.removeAttachment(id: id, branchId: resolvedTarget.branchId)
                        },
                        onRetry: { id in
                            guard resolvedTarget.hasValidTarget else { return }
                            let branch = resolvedTarget.branchId
                            Task { await mediaCoordinator.retryAttachment(id: id, branchId: branch) }
                        },
                        onMove: { id, delta in
                            guard resolvedTarget.hasValidTarget else { return }
                            mediaCoordinator.moveAttachment(id: id, delta: delta, branchId: resolvedTarget.branchId)
                        },
                        onTapTick: { tactile.branchSwitchTick() }
                    )
                }
            }
        }
    }
}
