import MochyCore
import SwiftUI

/// Renders one IM-authentic conversation message (`MessageBubble.vue`, `message-bubble-surface.css`, `T-06`–`T-14`, `T-30`):
/// - Respects `hideTimestamp`, `reasoningShowHeader`, `secondaryLongContentAutoCollapse`, `toolCallCompact`,
///   `mergeToolCalls`, `autoExpandStreamingTools`, and `showShadow`.
/// - Zero-border `12pt/4pt`-tail bubbles with `.mochyPromotedQuietInk()` (`--ink-3 -> --ink-2`).
/// - Custom `400ms` hold `4%` bubble sink (`MessageBubbleSinkModifier`) triggering horizontal glass `MessageMenu`
///   instead of system `.contextMenu`.
/// - `AssistantBranchPagerView` ONLY on the final row of an assistant turn (no redundant per-message usage footnote).
/// - Keeps original `init` signature 100% backwards-compatible.
struct MessageRowView: View {
    let message: ChatMessageItem
    let showTimeSeparator: Bool
    let hideSenderHeader: Bool
    let isActionableRun: Bool
    let animateEntrance: Bool
    let pendingQuestions: [PendingQuestionItem]
    let models: [ModelEntry]
    let presets: [AgentPreset]

    // Extended optional parameters (all defaulted for backwards compatibility)
    var isFinalInAssistantTurn: Bool = true
    var isStreamingSession: Bool = false
    var reasoningShowHeader: Bool = false
    var autoCollapseSecondary: Bool = true
    var toolCallCompact: Bool = true
    var mergeToolCalls: Bool = false
    var autoExpandStreamingTools: Bool = true
    var headsSuperseded: Bool = false
    var isSupersededFolded: Bool = false
    var allowInlineTextSelection: Bool = false
    var showStallPill: Bool = false
    var retainedState: TranscriptRetainedState? = nil
    var backgroundTasksByCallId: [String: BackgroundTaskItem] = [:]

    let onTapToolCall: (ToolCallItem) -> Void
    let onCopyText: (String) -> Void
    let onEditAndBranch: (ChatMessageItem) -> Void
    let onRetryFromMessage: (ChatMessageItem) -> Void
    let onSwitchSiblingBranch: (String) -> Void
    let onAnswerQuestion: (String, QuestionAnswerPayload) async throws -> Void
    let onSetQuestionViewing: (String, Bool) -> Void
    let onRetryTrouble: () -> Void
    let onSwitchChannel: (String) -> Void

    var onToggleSuperseded: (() -> Void)? = nil
    var onOpenToolSource: (([ToolCallItem]) -> Void)? = nil
    var onOpenSubsession: ((String) -> Void)? = nil
    var onCancelBackgroundTask: ((String) -> Void)? = nil
    var onLoadRouteHops: (() async -> [RouteHop])? = nil
    var onPickChannel: ((String, String?) -> Void)? = nil
    var onOpenChannelSettings: (() -> Void)? = nil
    var onTriggerMessageMenu: ((MessageMenuRequest) -> Void)? = nil
    var onToggleFeedback: (() -> Void)? = nil

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var appeared = false

    private var userBubbleShape: UnevenRoundedRectangle {
        UnevenRoundedRectangle(
            topLeadingRadius: 12,
            bottomLeadingRadius: 12,
            bottomTrailingRadius: 4,
            topTrailingRadius: 12,
            style: .continuous
        )
    }

    private var assistantBubbleShape: UnevenRoundedRectangle {
        UnevenRoundedRectangle(
            topLeadingRadius: 4,
            bottomLeadingRadius: 12,
            bottomTrailingRadius: 12,
            topTrailingRadius: 12,
            style: .continuous
        )
    }

    var body: some View {
        let noticeLabel = (message.isNotice || message.role == .system || message.isHidden)
            ? SystemNoticeClassifier.label(for: message)
            : nil

        VStack(alignment: .leading, spacing: 2) {
            if showTimeSeparator {
                MessageTimeSeparatorView(date: message.createdAt, animateEntrance: animateEntrance)
            }

            if headsSuperseded, let onToggleSuperseded {
                SupersededFoldView(
                    isExpanded: !isSupersededFolded,
                    onToggle: onToggleSuperseded
                )
                .hoverEffect(.highlight)
            }

            if message.isSuperseded && isSupersededFolded {
                EmptyView()
            } else if let noticeLabel {
                let expanded = retainedState?.expandedNoticeIds.contains(message.id) ?? false
                SystemNoticePillView(
                    label: noticeLabel,
                    rawText: message.content,
                    isExpanded: expanded
                ) {
                    onToggleFeedback?()
                    if let retainedState {
                        if retainedState.expandedNoticeIds.contains(message.id) {
                            retainedState.expandedNoticeIds.remove(message.id)
                        } else {
                            retainedState.expandedNoticeIds.insert(message.id)
                        }
                    }
                }
                .hoverEffect(.highlight)
            } else if message.isHidden {
                let expanded = retainedState?.expandedNoticeIds.contains(message.id) ?? !autoCollapseSecondary
                HiddenContextFoldView(text: message.content, isExpanded: expanded) {
                    onToggleFeedback?()
                    if let retainedState {
                        if retainedState.expandedNoticeIds.contains(message.id) {
                            retainedState.expandedNoticeIds.remove(message.id)
                        } else {
                            retainedState.expandedNoticeIds.insert(message.id)
                        }
                    }
                }
                .hoverEffect(.highlight)
            } else {
                switch message.role {
                case .user:
                    userTurnView
                case .assistant:
                    assistantTurnView
                case .system, .tool:
                    EmptyView()
                }
            }
        }
        .onAppear {
            guard animateEntrance, !reduceMotion else {
                appeared = true
                return
            }
            withAnimation(MochyMotion.pop) {
                appeared = true
            }
        }
    }

    // MARK: - User Turn (Trailing)

    private var userTurnView: some View {
        let entered = appeared || !animateEntrance || reduceMotion
        return VStack(alignment: .trailing, spacing: 4) {
            if !message.attachments.isEmpty {
                MessageAttachmentsView(attachments: message.attachments, alignment: .trailing)
            }

            if !message.content.isEmpty {
                MarkdownTextView(
                    text: message.content,
                    isStreaming: false,
                    allowTextSelection: allowInlineTextSelection,
                    onCopyCode: onCopyText
                )
                .padding(.horizontal, 16)
                .padding(.vertical, 8)
                .mochyPromotedQuietInk()
                .background(tokens.bubbleUser, in: userBubbleShape)
                .modifier(
                    MessageBubbleSinkModifier(enabled: !allowInlineTextSelection && onTriggerMessageMenu != nil) { point in
                        triggerMessageMenu(at: point, isUser: true)
                    }
                )
                .modifier(
                    MessageSecondaryClickModifier(enabled: !allowInlineTextSelection && onTriggerMessageMenu != nil) { point in
                        triggerMessageMenu(at: point, isUser: true)
                    }
                )
                .scaleEffect(entered ? 1.0 : 0.4, anchor: .bottomTrailing)
                .opacity(entered ? 1.0 : 0.0)
            }

            if let siblings = message.siblings, siblings.total > 1, !siblings.options.isEmpty {
                AssistantBranchPagerView(
                    siblings: siblings,
                    isUserSide: true,
                    disabled: isStreamingSession,
                    onSwitchBranch: onSwitchSiblingBranch
                )
                .hoverEffect(.highlight)
            }
        }
        .frame(maxWidth: .infinity, alignment: .trailing)
        .padding(.leading, 44)
        .accessibilityIdentifier("message.user.\(message.id)")
    }

    // MARK: - Assistant Turn (Leading, Merged Surface)

    private var hasTextContent: Bool {
        !message.content.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    private var isWaitingInsideBubble: Bool {
        message.isStreaming
            && !hasTextContent
            && message.toolCalls.isEmpty
            && message.reasoning.isEmpty
            && !message.isReasoningStreaming
            && pendingQuestions.isEmpty
    }

    private var shouldShowAssistantBubble: Bool {
        !message.toolCalls.isEmpty || hasTextContent || !pendingQuestions.isEmpty || isWaitingInsideBubble
    }

    /// Pure single/grouped compact tool bubble trims vertical padding to `1pt` (`.tool-bubble`).
    private var isPureCompactToolBubble: Bool {
        !hasTextContent
            && !message.toolCalls.isEmpty
            && pendingQuestions.isEmpty
            && !isWaitingInsideBubble
    }

    private var assistantTurnView: some View {
        let entered = appeared || !animateEntrance || reduceMotion
        let matchedToolIds = Set(message.toolCalls.map(\.id))
        let unattachedQuestions = pendingQuestions.filter { !matchedToolIds.contains($0.toolCallId) }

        return VStack(alignment: .leading, spacing: 4) {
            if !hideSenderHeader {
                MessageSenderHeaderView(
                    message: message,
                    models: models,
                    presets: presets,
                    animateEntrance: animateEntrance
                )
            }

            if !message.reasoning.isEmpty || message.isReasoningStreaming {
                ThinkingCardView(
                    text: message.reasoning,
                    durationMs: message.reasoningDurationMs.map { Int($0) },
                    isStreaming: message.isReasoningStreaming,
                    showHeader: reasoningShowHeader,
                    autoCollapse: autoCollapseSecondary,
                    messageId: message.id,
                    retainedState: retainedState,
                    onToggleFeedback: onToggleFeedback
                )
            }

            if shouldShowAssistantBubble {
                VStack(alignment: .leading, spacing: 8) {
                    if isWaitingInsideBubble {
                        StreamWaitingDotsView()
                            .padding(.vertical, 2)
                    } else {
                        if !message.toolCalls.isEmpty {
                            ToolCallGroupListView(
                                toolCalls: message.toolCalls,
                                pendingQuestions: pendingQuestions,
                                isCompact: toolCallCompact,
                                mergeToolCalls: mergeToolCalls || message.toolCalls.count > 1,
                                autoExpandStreaming: autoExpandStreamingTools,
                                autoCollapseInner: autoCollapseSecondary,
                                backgroundTasksByCallId: backgroundTasksByCallId,
                                retainedState: retainedState,
                                onTapToolCall: onTapToolCall,
                                onOpenToolSource: { calls in
                                    onOpenToolSource?(calls)
                                },
                                onOpenSubsession: onOpenSubsession,
                                onCancelBackgroundTask: onCancelBackgroundTask,
                                onToggleFeedback: { onToggleFeedback?() },
                                onAnswerQuestion: onAnswerQuestion,
                                onSetQuestionViewing: onSetQuestionViewing
                            )
                        }

                        if hasTextContent {
                            MarkdownTextView(
                                text: message.content,
                                isStreaming: message.isStreaming && !message.isReasoningStreaming,
                                allowTextSelection: allowInlineTextSelection,
                                onCopyCode: onCopyText
                            )
                        }

                        ForEach(unattachedQuestions) { question in
                            AskUserCardView(
                                question: question,
                                onSubmit: { payload in
                                    try await onAnswerQuestion(question.id, payload)
                                },
                                onViewingChanged: onSetQuestionViewing
                            )
                        }
                    }
                }
                .padding(.horizontal, isWaitingInsideBubble ? 12 : 16)
                .padding(.vertical, isPureCompactToolBubble ? 1 : (isWaitingInsideBubble ? 10 : 8))
                .mochyPromotedQuietInk()
                .background(tokens.bubbleAssistant, in: assistantBubbleShape)
                .modifier(
                    MessageBubbleSinkModifier(enabled: !allowInlineTextSelection && onTriggerMessageMenu != nil) { point in
                        triggerMessageMenu(at: point, isUser: false)
                    }
                )
                .modifier(
                    MessageSecondaryClickModifier(enabled: !allowInlineTextSelection && onTriggerMessageMenu != nil) { point in
                        triggerMessageMenu(at: point, isUser: false)
                    }
                )
                .scaleEffect(entered ? 1.0 : 0.4, anchor: .topLeading)
                .opacity(entered ? 1.0 : 0.0)
            }

            if !message.attachments.isEmpty {
                MessageAttachmentsView(attachments: message.attachments, alignment: .leading)
            }

            if let trouble = resolvedTrouble {
                RunTroubleView(
                    trouble: trouble,
                    isActionable: isActionableRun,
                    animateStagger: animateEntrance,
                    onLoadChannels: onLoadRouteHops,
                    onPickChannel: onPickChannel,
                    onOpenChannelSettings: onOpenChannelSettings,
                    onRetry: onRetryTrouble,
                    onSwitchChannel: onSwitchChannel
                )
            }

            // Assistant branch pager renders ONLY on the final row of an assistant turn (`T-14`).
            if isFinalInAssistantTurn,
               let siblings = message.siblings,
               siblings.total > 1,
               !siblings.options.isEmpty {
                AssistantBranchPagerView(
                    siblings: siblings,
                    isUserSide: false,
                    disabled: isStreamingSession,
                    onSwitchBranch: onSwitchSiblingBranch
                )
                .hoverEffect(.highlight)
            }

            StallPillView(visible: showStallPill)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.trailing, 20)
        .accessibilityIdentifier("message.assistant.\(message.id)")
    }

    private func triggerMessageMenu(at point: CGPoint, isUser: Bool) {
        onTriggerMessageMenu?(
            MessageMenuRequest(
                message: message,
                globalPoint: point,
                toolCalls: isUser ? [] : message.toolCalls,
                canRetry: !isUser && !isStreamingSession && !message.isSuperseded,
                canEdit: isUser && !message.isHidden && !isStreamingSession
            )
        )
    }

    private var resolvedTrouble: RunTroubleState? {
        if let trouble = message.trouble { return trouble }
        if let err = message.errorText, !err.isEmpty {
            return RunTroubleState(kind: .error, title: "请求失败，本轮已停止", detail: err)
        }
        return nil
    }
}
