import MochyCore
import SwiftUI

/// Compact inline tool call row living directly inside the assistant bubble (`tool-call.css`, `ToolCallHeader.vue`, `T-18`, `T-19`):
/// - Transparent background (`--surface-tool: transparent`), zero separate card border.
/// - Left `ToolStatusTickView` (or `BackgroundLayersIconView` when backgrounded).
/// - All 26+ friendly icons/names via `MochyHugeicon` / `AgentSymbolView`, scope badges, `已转存`/`转存失败`,
///   `打开子会话` button for `Agent` calls, in-place expandable `.tool-details`, and unified `ToolCallFailureBarView`.
/// - Keeps original `init(toolCall:isWaitingOnUser:onTap:)` 100% backwards-compatible.
struct ToolCallCardView: View {
    let toolCall: ToolCallItem
    var isWaitingOnUser: Bool = false
    var isCompact: Bool = true
    var autoExpandStreaming: Bool = true
    var autoCollapseInner: Bool = true
    var isLastStreamingTool: Bool = false
    var backgroundTask: BackgroundTaskItem? = nil
    var retainedState: TranscriptRetainedState? = nil
    var onOpenSubsession: ((String) -> Void)? = nil
    var onCancelBackgroundTask: ((String) -> Void)? = nil
    var onToggleFeedback: (() -> Void)? = nil
    let onTap: () -> Void

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var localExpanded = false
    @State private var localInnerExpanded = false

    private var isBackgrounded: Bool {
        backgroundTask != nil || FriendlyToolFormatter.extractBackgroundTaskId(from: toolCall) != nil
    }

    private var presentation: FriendlyToolPresentation {
        FriendlyToolFormatter.present(toolCall)
    }

    private var failure: String? {
        FriendlyToolFormatter.extractFailure(from: toolCall, backgroundTask: backgroundTask)
    }

    private var outputNotice: ToolOutputNoticeInfo? {
        FriendlyToolFormatter.extractOutputNotice(from: toolCall)
    }

    private var isAskUserTool: Bool {
        presentation.kind == .askUser
    }

    private var canExpandInline: Bool {
        !isAskUserTool && !presentation.kind.isHeaderOnly
    }

    private var isExpanded: Bool {
        if isAskUserTool { return true }
        if !isCompact { return true }
        if let retainedState {
            if retainedState.userToggledToolIds.contains(toolCall.id) {
                return retainedState.expandedToolIds.contains(toolCall.id)
            }
            if autoExpandStreaming && isLastStreamingTool && toolCall.status == .running {
                return true
            }
            return retainedState.expandedToolIds.contains(toolCall.id)
        }
        if autoExpandStreaming && isLastStreamingTool && toolCall.status == .running && !localExpanded {
            return true
        }
        return localExpanded
    }

    private var isInnerExpanded: Bool {
        if !autoCollapseInner { return true }
        return retainedState?.expandedInnerFoldIds.contains("\(toolCall.id):detail") ?? localInnerExpanded
    }

    private var tickStatus: ToolStatusTickView.Status {
        if isWaitingOnUser { return .waiting }
        if let bg = backgroundTask {
            switch bg.status {
            case .running: return .running
            case .completed: return failure != nil ? .error : .done
            case .failed: return .error
            case .cancelled, .timedOut, .interrupted: return .aborted
            }
        }
        switch toolCall.status {
        case .running: return .running
        case .completed: return failure != nil ? .error : .done
        case .failed: return .error
        case .aborted, .notExecuted: return .aborted
        }
    }

    var body: some View {
        let pres = presentation
        let subsessionId = pres.kind == .agent ? FriendlyToolFormatter.extractSubagentSessionId(from: toolCall) : nil

        VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: 6) {
                Button {
                    handleHeaderTap()
                } label: {
                    HStack(spacing: 6) {
                        statusIndicator

                        leadingToolIcon(pres)

                        Text(pres.displayName)
                            .font(MochyFont.captionMedium)
                            .foregroundStyle(tokens.ink)
                            .lineLimit(1)
                            .layoutPriority(1)

                        if let summary = pres.summary, !summary.isEmpty {
                            Text(summary)
                                .font(MochyFont.caption)
                                .foregroundStyle(tokens.ink2)
                                .lineLimit(1)
                                .truncationMode(.middle)
                        }

                        if let scope = pres.scopeBadge {
                            Text(scope)
                                .font(MochyFont.labelSm)
                                .foregroundStyle(tokens.ink3)
                                .padding(.horizontal, 5)
                                .padding(.vertical, 1)
                                .background(tokens.fill1, in: RoundedRectangle(cornerRadius: 4, style: .continuous))
                                .fixedSize()
                        }

                        if let step = pres.stepBadge {
                            Text(step)
                                .font(MochyFont.metaMono)
                                .foregroundStyle(tokens.ink2)
                                .padding(.horizontal, 5)
                                .padding(.vertical, 1)
                                .background(tokens.fill1, in: Capsule())
                                .fixedSize()
                        }

                        Spacer(minLength: 4)

                        if !isExpanded, let notice = outputNotice {
                            ToolOutputBadgeView(notice: notice)
                        }

                        trailingMeta(pres: pres)
                    }
                    .frame(minHeight: 24)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)

                if let bg = backgroundTask, let onCancelBackgroundTask {
                    BackgroundToolStatusView(task: bg) {
                        onCancelBackgroundTask(bg.id)
                    }
                }

                if let subsessionId, let onOpenSubsession {
                    Button {
                        onOpenSubsession(subsessionId)
                    } label: {
                        MochyHugeicon(.arrowUpRight, size: 13)
                            .foregroundStyle(tokens.ink2)
                            .frame(width: 24, height: 24)
                            .background(tokens.fill1, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel("打开子会话")
                }

                if canExpandInline {
                    Button {
                        handleHeaderTap()
                    } label: {
                        MochyHugeicon(.chevronRight, size: 12)
                            .foregroundStyle(tokens.ink3)
                            .rotationEffect(.degrees(isExpanded ? 90 : 0))
                            .frame(width: 24, height: 24)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(isExpanded ? "收起工具详情" : "展开工具详情")
                }
            }
            .accessibilityIdentifier("toolCard.\(toolCall.id)")

            if let statusLine = pres.subagentStatusText {
                Text(statusLine)
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.ink3)
                    .padding(.leading, 18)
            }

            if let failure, !failure.isEmpty {
                ToolCallFailureBarView(message: failure, expanded: isExpanded)
            }

            if isExpanded && canExpandInline && (failure == nil || !toolCall.argumentsJSON.isEmpty) {
                ToolCallDetailsView(
                    call: toolCall,
                    presentation: pres,
                    innerExpanded: isInnerExpanded,
                    onToggleInner: toggleInner,
                    onOpenSubsession: onOpenSubsession
                )
                .padding(.leading, 12)
                .transition(reduceMotion ? .identity : .opacity)

                if let notice = outputNotice {
                    ToolOutputNoticeView(notice: notice)
                        .padding(.leading, 12)
                }
            }
        }
    }

    @ViewBuilder
    private var statusIndicator: some View {
        if isBackgrounded {
            BackgroundLayersIconView(status: tickStatus, size: 14)
                .transition(reduceMotion ? .identity : .scale(scale: 0.8).combined(with: .opacity))
        } else {
            ToolStatusTickView(status: tickStatus)
                .frame(width: 6, height: 16)
                .transition(reduceMotion ? .identity : .scale(scale: 0.8).combined(with: .opacity))
        }
    }

    @ViewBuilder
    private func leadingToolIcon(_ pres: FriendlyToolPresentation) -> some View {
        if pres.useAgentSymbol {
            AgentSymbolView(size: 12, state: .rest)
                .foregroundStyle(tokens.accent)
        } else {
            MochyHugeicon(pres.icon, size: 12)
                .foregroundStyle(tokens.accent)
                .frame(width: 14, alignment: .center)
        }
    }

    @ViewBuilder
    private func trailingMeta(pres: FriendlyToolPresentation) -> some View {
        if let added = toolCall.diffAdded, let removed = toolCall.diffRemoved, (added > 0 || removed > 0) {
            HStack(spacing: 4) {
                if added > 0 {
                    ToolCallFlipCountView(value: added, prefix: "+", color: tokens.okInk)
                }
                if removed > 0 {
                    ToolCallFlipCountView(value: removed, prefix: "-", color: tokens.dangerInk)
                }
            }
        } else if !pres.filterPills.isEmpty {
            HStack(spacing: 4) {
                ForEach(pres.filterPills, id: \.self) { pill in
                    Text(pill)
                        .font(MochyFont.metaMono)
                        .foregroundStyle(tokens.ink3)
                        .padding(.horizontal, 5)
                        .padding(.vertical, 1)
                        .background(tokens.fill1, in: Capsule())
                }
            }
        } else if isWaitingOnUser {
            Text("等待回应")
                .font(MochyFont.metaMono)
                .foregroundStyle(tokens.accentInk)
        } else if toolCall.status == .aborted {
            Text("已中止")
                .font(MochyFont.metaMono)
                .foregroundStyle(tokens.ink3)
        } else if toolCall.status == .notExecuted {
            Text(toolCall.isArgumentsIncomplete ? "未执行 · 参数未完成" : "未执行")
                .font(MochyFont.metaMono)
                .foregroundStyle(tokens.ink3)
        }
    }

    private func handleHeaderTap() {
        guard canExpandInline else {
            onTap()
            return
        }
        onToggleFeedback?()
        let toggle = {
            if let retainedState {
                retainedState.toggleTool(toolCall.id)
            } else {
                localExpanded.toggle()
            }
        }
        if reduceMotion { toggle() } else { withAnimation(MochyMotion.layout) { toggle() } }
    }

    private func toggleInner() {
        onToggleFeedback?()
        let toggle = {
            if let retainedState {
                retainedState.toggleInnerFold("\(toolCall.id):detail")
            } else {
                localInnerExpanded.toggle()
            }
        }
        if reduceMotion { toggle() } else { withAnimation(MochyMotion.layout) { toggle() } }
    }
}

/// Renders an assistant bubble's tool calls with automatic consecutive file grouping (`ToolCallFileGroupView`),
/// inline `AskUserCardView` / `ToolCallGateView`, and `PreferencesStore` flags wired.
struct ToolCallGroupListView: View {
    let toolCalls: [ToolCallItem]
    let pendingQuestions: [PendingQuestionItem]
    let isCompact: Bool
    let mergeToolCalls: Bool
    let autoExpandStreaming: Bool
    let autoCollapseInner: Bool
    let backgroundTasksByCallId: [String: BackgroundTaskItem]
    let retainedState: TranscriptRetainedState?
    let onTapToolCall: (ToolCallItem) -> Void
    let onOpenToolSource: ([ToolCallItem]) -> Void
    let onOpenSubsession: ((String) -> Void)?
    let onCancelBackgroundTask: ((String) -> Void)?
    let onToggleFeedback: () -> Void
    let onAnswerQuestion: (String, QuestionAnswerPayload) async throws -> Void
    let onSetQuestionViewing: (String, Bool) -> Void

    var body: some View {
        let grouped = mergeToolCalls
            ? ToolCallGrouper.group(toolCalls)
            : toolCalls.map { ToolCallGroupEntry.single($0) }
        let lastId = toolCalls.last?.id

        VStack(alignment: .leading, spacing: 4) {
            ForEach(grouped) { entry in
                switch entry {
                case .fileGroup(let id, let kind, let calls):
                    ToolCallFileGroupView(
                        groupId: id,
                        kind: kind,
                        calls: calls,
                        retainedState: retainedState,
                        autoCollapseInner: autoCollapseInner,
                        onToggleFeedback: onToggleFeedback,
                        onOpenSource: onOpenToolSource
                    )
                case .single(let tool):
                    let toolQuestions = pendingQuestions.filter { $0.toolCallId == tool.id }
                    ToolCallCardView(
                        toolCall: tool,
                        isWaitingOnUser: toolQuestions.contains(where: \.isPending),
                        isCompact: isCompact,
                        autoExpandStreaming: autoExpandStreaming,
                        autoCollapseInner: autoCollapseInner,
                        isLastStreamingTool: tool.id == lastId,
                        backgroundTask: backgroundTasksByCallId[tool.id],
                        retainedState: retainedState,
                        onOpenSubsession: onOpenSubsession,
                        onCancelBackgroundTask: onCancelBackgroundTask,
                        onToggleFeedback: onToggleFeedback,
                        onTap: { onTapToolCall(tool) }
                    )

                    ForEach(toolQuestions) { question in
                        AskUserCardView(
                            question: question,
                            toolCall: tool,
                            onSubmit: { payload in
                                try await onAnswerQuestion(question.id, payload)
                            },
                            onViewingChanged: onSetQuestionViewing
                        )
                    }
                }
            }
        }
    }
}
