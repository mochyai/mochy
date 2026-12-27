import MochyCore
import os
import SwiftUI

/// Projected transcript view-model snapshot computed from `ChatSessionStore` messages without mutating them.
struct TranscriptProjectionSnapshot {
    let items: [ProjectedTranscriptItem]
    let labels: [String: MessageLabelDecision]
    let chaptersByAnchor: [String: TodoChapterSummary]
    let foldedChapterMemberIds: Set<String>
    let orphanQuestions: [PendingQuestionItem]
    let expandedTodoChapterIds: [String: Bool]

    private static let defaultDecision = MessageLabelDecision(
        showTime: false,
        hideSenderHeader: false,
        isTightlyFollowedByTool: false,
        isFinalInAssistantTurn: false,
        headsSuperseded: false,
        supersededGroupId: nil
    )

    static func build(
        messages: [ChatMessageItem],
        pendingQuestions: [PendingQuestionItem],
        isStreaming: Bool,
        hideTimestamp: Bool,
        mergeToolCalls: Bool,
        expandedTodoChapterIds: [String: Bool]
    ) -> TranscriptProjectionSnapshot {
        let visible = messages.filter {
            !$0.isHidden || $0.isNotice || SystemNoticeClassifier.label(for: $0) != nil
        }
        let items = TranscriptDisplayProjector.project(visible, mergeToolCalls: mergeToolCalls)
        let displayMessages = items.map(\.displayMessage)
        let labels = TranscriptLabelPlanner.compute(for: displayMessages, hideTimestamp: hideTimestamp)
        let chaptersByAnchor = TodoChapterPlanner.project(
            messages: displayMessages,
            pendingQuestions: pendingQuestions,
            isStreaming: isStreaming
        )

        var folded: Set<String> = []
        for chapter in chaptersByAnchor.values {
            let expanded = Self.resolveChapterExpanded(chapter, overrides: expandedTodoChapterIds)
            if !expanded {
                folded.formUnion(chapter.memberMessageIds)
            }
        }

        let matchedQuestionIds = Set(
            displayMessages.flatMap { msg in
                let callIds = Set(msg.toolCalls.map(\.id))
                return pendingQuestions.filter { callIds.contains($0.toolCallId) }.map(\.id)
            }
        )
        let orphanQuestions = pendingQuestions.filter { !matchedQuestionIds.contains($0.id) }

        return TranscriptProjectionSnapshot(
            items: items,
            labels: labels,
            chaptersByAnchor: chaptersByAnchor,
            foldedChapterMemberIds: folded,
            orphanQuestions: orphanQuestions,
            expandedTodoChapterIds: expandedTodoChapterIds
        )
    }

    func decision(for id: String) -> MessageLabelDecision {
        labels[id] ?? Self.defaultDecision
    }

    func isChapterExpanded(_ chapter: TodoChapterSummary) -> Bool {
        Self.resolveChapterExpanded(chapter, overrides: expandedTodoChapterIds)
    }

    private static func resolveChapterExpanded(
        _ chapter: TodoChapterSummary,
        overrides: [String: Bool]
    ) -> Bool {
        if chapter.forceExpanded { return true }
        if let manual = overrides[chapter.id] { return manual }
        return chapter.status == .inProgress
    }
}

/// Helper loading candidate route hops for `RunTroubleView`'s inline `ChannelPickerPopoverView`.
enum TranscriptRouteLoader {
    fileprivate static let logger = Logger(subsystem: "ai.mochy.ios", category: "TranscriptSupportViews")

    @MainActor
    static func loadRouteHops(responder: ResponderStore, branchId: String?) async -> [RouteHop] {
        do {
            return try await responder.fetchDraftRouteHops(
                forBranch: branchId
            )
        } catch {
            if !(error is CancellationError) {
                logger.debug("Failed to load route hops: \(error.localizedDescription)")
            }
            return []
        }
    }
}

/// Renders one transcript row (optional `TodoChapterRowView` + `MessageRowView`).
struct TranscriptMessageRowAdapter: View {
    let item: ProjectedTranscriptItem
    let decision: MessageLabelDecision
    let chapter: TodoChapterSummary?
    let isChapterExpanded: Bool
    let isFoldedByChapter: Bool
    let isLastVisible: Bool
    let isLiveAnimated: Bool
    let showStallPill: Bool
    let retainedState: TranscriptRetainedState
    let backgroundTasksByCallId: [String: BackgroundTaskItem]

    let onSelectToolCall: (ToolCallItem) -> Void
    let onBeginEditMessage: (ChatMessageItem) -> Void
    let onOpenToolSource: ([ToolCallItem]) -> Void
    let onOpenSubsession: ((String) -> Void)?
    let onOpenChannelSettings: (() -> Void)?
    let onTriggerMessageMenu: (MessageMenuRequest) -> Void

    @Environment(ChatSessionStore.self) private var chat
    @Environment(ResponderStore.self) private var responder
    @Environment(PreferencesStore.self) private var prefs
    @Environment(TactileEngine.self) private var tactile

    private var message: ChatMessageItem { item.displayMessage }
    private var sourceMessage: ChatMessageItem { item.sourceMessage }

    var body: some View {
        if let chapter {
            TodoChapterRowView(
                chapter: chapter,
                isExpanded: isChapterExpanded,
                branchInfo: decision.isFinalInAssistantTurn ? message.siblings : nil,
                branchDisabled: chat.isStreaming,
                canRetry: decision.isFinalInAssistantTurn && !chat.isStreaming && isLastVisible,
                onToggle: {
                    tactile.branchSwitchTick()
                    retainedState.expandedTodoChapterIds[chapter.id] = !isChapterExpanded
                },
                onSwitchBranch: { targetId in
                    tactile.branchSwitchTick()
                    Task { await chat.switchBranch(to: targetId) }
                },
                onRetry: {
                    tactile.modeToggle()
                    Task {
                        await chat.regenerate(
                            fromNodeId: sourceMessage.nodeId ?? sourceMessage.id,
                            selection: responder.buildSelectionOverrides()
                        )
                    }
                }
            )
        }

        if !isFoldedByChapter {
            let callIds = Set(message.toolCalls.map(\.id))
            let rowQuestions = chat.pendingQuestions.filter { callIds.contains($0.toolCallId) }
            let supFolded = decision.supersededGroupId.map { !retainedState.expandedSupersededIds.contains($0) } ?? false
            let rowSpacing: CGFloat = decision.isTightlyFollowedByTool ? 4 : 8

            MessageRowView(
                message: message,
                showTimeSeparator: decision.showTime,
                hideSenderHeader: decision.hideSenderHeader,
                isActionableRun: isLastVisible && !chat.isStreaming,
                animateEntrance: isLiveAnimated,
                pendingQuestions: rowQuestions,
                models: responder.models,
                presets: responder.presets,
                isFinalInAssistantTurn: decision.isFinalInAssistantTurn,
                isStreamingSession: chat.isStreaming,
                reasoningShowHeader: prefs.reasoningShowHeader,
                autoCollapseSecondary: prefs.secondaryLongContentAutoCollapse,
                toolCallCompact: prefs.toolCallCompact,
                mergeToolCalls: prefs.mergeToolCalls,
                autoExpandStreamingTools: prefs.autoExpandStreamingTools,
                headsSuperseded: decision.headsSuperseded,
                isSupersededFolded: supFolded,
                allowInlineTextSelection: retainedState.inlineSelectableMessageId == message.id,
                showStallPill: showStallPill,
                retainedState: retainedState,
                backgroundTasksByCallId: backgroundTasksByCallId,
                onTapToolCall: onSelectToolCall,
                onCopyText: { text in
                    UIPasteboard.general.string = text
                    tactile.branchSwitchTick()
                },
                onEditAndBranch: { _ in
                    tactile.contextMenuLift()
                    onBeginEditMessage(sourceMessage)
                },
                onRetryFromMessage: { _ in
                    tactile.modeToggle()
                    Task {
                        await chat.regenerate(
                            fromNodeId: sourceMessage.nodeId ?? sourceMessage.id,
                            selection: responder.buildSelectionOverrides()
                        )
                    }
                },
                onSwitchSiblingBranch: { targetId in
                    tactile.branchSwitchTick()
                    Task { await chat.switchBranch(to: targetId) }
                },
                onAnswerQuestion: { questionId, payload in
                    tactile.sendLanding()
                    try await chat.answerQuestion(id: questionId, answers: payload)
                },
                onSetQuestionViewing: { questionId, viewing in
                    chat.setQuestionViewing(questionId: questionId, viewing: viewing)
                },
                onRetryTrouble: {
                    tactile.modeToggle()
                    Task { await chat.continueRun(selection: responder.buildSelectionOverrides()) }
                },
                onSwitchChannel: { channelId in
                    tactile.modeToggle()
                    Task { await chat.switchChannelNow(to: channelId, from: message.trouble?.providerId) }
                },
                onToggleSuperseded: {
                    guard let groupId = decision.supersededGroupId else { return }
                    tactile.branchSwitchTick()
                    if retainedState.expandedSupersededIds.contains(groupId) {
                        retainedState.expandedSupersededIds.remove(groupId)
                    } else {
                        retainedState.expandedSupersededIds.insert(groupId)
                    }
                },
                onOpenToolSource: onOpenToolSource,
                onOpenSubsession: { subId in
                    tactile.modeToggle()
                    if let onOpenSubsession { onOpenSubsession(subId) }
                    else { Task { await chat.openBranch(subId) } }
                },
                onCancelBackgroundTask: { taskId in
                    tactile.modeToggle()
                    Task {
                        do {
                            try await chat.cancelBackgroundTask(taskId: taskId)
                        } catch {
                            if !(error is CancellationError) {
                                TranscriptRouteLoader.logger.error(
                                    "Failed to cancel background task \(taskId): \(error.localizedDescription)"
                                )
                            }
                        }
                    }
                },
                onLoadRouteHops: {
                    await TranscriptRouteLoader.loadRouteHops(
                        responder: responder,
                        branchId: chat.activeBranchId
                    )
                },
                onPickChannel: { toId, fromId in
                    tactile.modeToggle()
                    Task { await chat.switchChannelNow(to: toId, from: fromId) }
                },
                onOpenChannelSettings: onOpenChannelSettings,
                onTriggerMessageMenu: onTriggerMessageMenu,
                onToggleFeedback: { tactile.branchSwitchTick() }
            )
            .padding(.bottom, rowSpacing)
            .id(message.id)
        }
    }
}
