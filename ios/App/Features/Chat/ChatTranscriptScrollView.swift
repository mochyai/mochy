import MochyCore
import os
import SwiftUI

/// Scrollable conversation transcript with true `StickToBottom` UIScrollView bridge, 24pt bottom dissolve fade,
/// Plan HUD (`TodoChapterRowView`), `CompactionDividerView`, `SupersededFoldView`, `SystemNoticePillView`,
/// 800ms `StallPillView`, touch long-press `MessageMenuOverlayView`, and full-screen opaque `ToolSourcePaneView`.
/// Preserves original `init` signature 100% backwards-compatible while adding optional callback hooks.
struct ChatTranscriptScrollView: View {
    let bottomAnchorId: String
    let activeDraftRouteHint: String?
    let liveAnimatedMessageIds: Set<String>

    @Binding var isNearBottom: Bool
    @Binding var userScrolledUp: Bool
    @Binding var unreadWhileScrolledUp: Int
    @Binding var completedWhileScrolledUp: Bool

    let onSelectToolCall: (ToolCallItem) -> Void
    let onBeginEditMessage: (ChatMessageItem) -> Void

    // Optional transcript integration hooks
    var onOpenToolSource: (([ToolCallItem]) -> Void)? = nil
    var onOpenSubsession: ((String) -> Void)? = nil
    var onEnterMultiSelect: ((ChatMessageItem) -> Void)? = nil
    var onOpenChannelSettings: (() -> Void)? = nil
    var extraTopClearance: CGFloat = 0
    var scrollToBottomToken: Int = 0
    var compactionState: CompactionDividerView.StateKind? = nil
    var compactionSummary: String? = nil
    var continuityKey: ContinuityBranchKey = ContinuityBranchKey(accountKey: nil, branchId: nil)
    var onUserScroll: (() -> Void)? = nil

    @Environment(ChatSessionStore.self) private var chat
    @Environment(ResponderStore.self) private var responder
    @Environment(PreferencesStore.self) private var prefs
    @Environment(TactileEngine.self) private var tactile
    @Environment(AppNavigationRouter.self) private var router: AppNavigationRouter?
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyAdaptiveMetrics) private var adaptiveMetrics
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var retainedState = TranscriptRetainedState()
    @State private var scrollController = StickToBottomController()
    @State private var menuRequest: MessageMenuRequest?
    @State private var menuSourceMessage: ChatMessageItem?
    @State private var backgroundTasksByCallId: [String: BackgroundTaskItem] = [:]
    @State private var isStreamStalled = false
    @State private var stallTimerTask: Task<Void, Never>?

    private var assistantBubbleShape: UnevenRoundedRectangle {
        UnevenRoundedRectangle(
            topLeadingRadius: 4,
            bottomLeadingRadius: 12,
            bottomTrailingRadius: 12,
            topTrailingRadius: 12,
            style: .continuous
        )
    }

    private var isWaitingForFirstToken: Bool {
        guard let last = chat.messages.last else { return true }
        return last.role == .user
    }

    private var visibleOutputSignature: String {
        let last = chat.messages.last
        return "\(chat.messages.count)-\(last?.content.count ?? 0)-\(last?.reasoning.count ?? 0)-\(last?.toolCalls.count ?? 0)-\(last?.toolCalls.last?.argumentsJSON.count ?? 0)-\(last?.toolCalls.last?.resultText?.count ?? 0)"
    }

    var body: some View {
        let snapshot = TranscriptProjectionSnapshot.build(
            messages: chat.messages,
            pendingQuestions: chat.pendingQuestions,
            isStreaming: chat.isStreaming,
            hideTimestamp: prefs.hideTimestamp,
            mergeToolCalls: prefs.mergeToolCalls,
            expandedTodoChapterIds: retainedState.expandedTodoChapterIds
        )
        let topPad: CGFloat = 60 + extraTopClearance

        ZStack {
            ScrollViewReader { scrollProxy in
                ScrollView {
                    LazyVStack(alignment: .leading, spacing: 0) {
                        compactionHeaderView

                        ForEach(snapshot.items) { item in
                            let message = item.displayMessage
                            let decision = snapshot.decision(for: item.id)
                            let chapter = snapshot.chaptersByAnchor[item.id]
                            let isLastVisible = item.id == snapshot.items.last?.id
                            let isSelectableRow = retainedState.inlineSelectableMessageId == item.id

                            TranscriptMessageRowAdapter(
                                item: item,
                                decision: decision,
                                chapter: chapter,
                                isChapterExpanded: chapter.map(snapshot.isChapterExpanded) ?? false,
                                isFoldedByChapter: snapshot.foldedChapterMemberIds.contains(item.id),
                                isLastVisible: isLastVisible,
                                isLiveAnimated: liveAnimatedMessageIds.contains(item.id)
                                    || liveAnimatedMessageIds.contains(item.sourceMessage.id),
                                showStallPill: isLastVisible && isStreamStalled && message.role == .assistant && !isWaitingForFirstToken,
                                retainedState: retainedState,
                                backgroundTasksByCallId: backgroundTasksByCallId,
                                onSelectToolCall: onSelectToolCall,
                                onBeginEditMessage: onBeginEditMessage,
                                onOpenToolSource: { openToolSource($0) },
                                onOpenSubsession: onOpenSubsession,
                                onOpenChannelSettings: onOpenChannelSettings,
                                onTriggerMessageMenu: { req in
                                    tactile.contextMenuLift()
                                    menuRequest = req
                                    menuSourceMessage = item.sourceMessage
                                }
                            )
                            .onGeometryChange(for: CGRect.self) { $0.frame(in: .named("chatTranscriptScroll")) } action: {
                                scrollController.updateRowFrame($0, forMessageId: item.id)
                            }
                            .onDisappear { scrollController.removeRowFrame(forMessageId: item.id) }
                            .simultaneousGesture(
                                TapGesture().onEnded { retainedState.inlineSelectableMessageId = nil },
                                including: (retainedState.inlineSelectableMessageId != nil && !isSelectableRow) ? .all : .subviews
                            )
                        }

                        orphanQuestionsSection(snapshot.orphanQuestions)
                        trailingIndicatorsSection

                        Color.clear
                            .frame(height: 8)
                            .id(bottomAnchorId)
                    }
                    .padding(.top, topPad)
                    .padding(.bottom, 26)
                    .frame(maxWidth: adaptiveMetrics.chatReadingMaxWidth)
                    .padding(.horizontal, 16)
                    .frame(maxWidth: .infinity)
                    .background {
                        Color.clear
                            .contentShape(Rectangle())
                            .onTapGesture {
                                if retainedState.inlineSelectableMessageId != nil {
                                    retainedState.inlineSelectableMessageId = nil
                                }
                            }
                    }
                    .background(
                        StickToBottomScrollBridge(
                            controller: scrollController,
                            nearBottomThreshold: CGFloat(adaptiveMetrics.nearBottomScrollThreshold),
                            continuityStore: router?.chatContinuity,
                            continuityKey: continuityKey,
                            isNearBottom: $isNearBottom,
                            userScrolledUp: $userScrolledUp,
                            onReattachBottom: {
                                unreadWhileScrolledUp = 0
                                completedWhileScrolledUp = false
                            },
                            onUserScroll: {
                                if retainedState.inlineSelectableMessageId != nil {
                                    retainedState.inlineSelectableMessageId = nil
                                }
                                onUserScroll?()
                            }
                        )
                    )
                }
                .coordinateSpace(name: "chatTranscriptScroll")
                .scrollDismissesKeyboard(.interactively)
                .mask(verticalScrollFadeMask)
                .onAppear {
                    scrollController.onScrollToAnchor = { anchorId in
                        scrollProxy.scrollTo(anchorId, anchor: .top)
                    }
                    if let snap = router?.chatContinuity.scrollSnapshot(for: continuityKey) {
                        scrollController.beginRestore(snap)
                    }
                }
                .onDisappear {
                    scrollController.onScrollToAnchor = nil
                }
            }

            if let request = menuRequest {
                MessageMenuOverlayView(
                    request: request,
                    onSelect: { handleMenuAction($0, request: request, sourceMessage: menuSourceMessage ?? request.message) },
                    onDismiss: {
                        menuRequest = nil
                        menuSourceMessage = nil
                    }
                )
                .zIndex(90)
            }
        }
        .onChange(of: chat.activeBranchId) { _, _ in
            retainedState.reset()
            scrollController.resetRowFrames()
            menuRequest = nil
            menuSourceMessage = nil
            backgroundTasksByCallId = [:]
            refreshBackgroundTasks()
        }
        .onChange(of: visibleOutputSignature) { _, _ in scheduleStallCheck() }
        .onChange(of: chat.isStreaming) { _, streaming in
            scheduleStallCheck()
            if !streaming { refreshBackgroundTasks() }
        }
        .onChange(of: scrollToBottomToken) { _, _ in
            scrollController.haltDecelerationAndScrollToBottom(animated: !reduceMotion)
        }
        .onDisappear { stallTimerTask?.cancel() }
    }

    // MARK: - Sections

    @ViewBuilder
    private var compactionHeaderView: some View {
        if let compactionState {
            CompactionDividerView(
                state: compactionState,
                summary: compactionSummary,
                isExpanded: retainedState.expandedCompactionIds.contains("active"),
                animateEntrance: true
            ) {
                tactile.branchSwitchTick()
                userScrolledUp = true
                if retainedState.expandedCompactionIds.contains("active") {
                    retainedState.expandedCompactionIds.remove("active")
                } else {
                    retainedState.expandedCompactionIds.insert("active")
                }
            }
        }
    }

    @ViewBuilder
    private func orphanQuestionsSection(_ orphanQuestions: [PendingQuestionItem]) -> some View {
        ForEach(orphanQuestions) { question in
            AskUserCardView(
                question: question,
                onSubmit: { payload in
                    tactile.sendLanding()
                    try await chat.answerQuestion(id: question.id, answers: payload)
                },
                onViewingChanged: { questionId, viewing in
                    chat.setQuestionViewing(questionId: questionId, viewing: viewing)
                }
            )
            .padding(.horizontal, 16)
            .padding(.vertical, 8)
            .mochyPromotedQuietInk()
            .background(tokens.bubbleAssistant, in: assistantBubbleShape)
            .mochyElevation(.bubble)
            .padding(.trailing, 20)
            .padding(.bottom, 8)
        }
    }

    @ViewBuilder
    private var trailingIndicatorsSection: some View {
        if chat.isStreaming && isWaitingForFirstToken {
            StreamWaitingDotsView()
                .padding(.horizontal, 12)
                .padding(.vertical, 10)
                .background(tokens.bubbleAssistant, in: assistantBubbleShape)
                .mochyElevation(.bubble)
                .padding(.bottom, 8)
        }

        if let routeHint = activeDraftRouteHint {
            DraftRouteHintView(hintText: routeHint)
                .padding(.top, 2)
                .padding(.bottom, 8)
        }
    }

    // MARK: - Helpers

    private static let logger = Logger(subsystem: "ai.mochy.ios", category: "ChatTranscriptScrollView")

    private func scheduleStallCheck() {
        stallTimerTask?.cancel()
        isStreamStalled = false
        guard chat.isStreaming,
              !isWaitingForFirstToken,
              !chat.pendingQuestions.contains(where: \.isPending),
              compactionState != .compacting else {
            return
        }
        stallTimerTask = Task { @MainActor in
            do {
                try await Task.sleep(for: .milliseconds(800))
            } catch {
                return
            }
            guard !Task.isCancelled, chat.isStreaming else { return }
            if reduceMotion { isStreamStalled = true }
            else { withAnimation(MochyMotion.pop) { isStreamStalled = true } }
        }
    }

    private func handleMenuAction(
        _ action: MessageMenuAction,
        request: MessageMenuRequest,
        sourceMessage: ChatMessageItem
    ) {
        menuRequest = nil
        menuSourceMessage = nil
        tactile.branchSwitchTick()
        switch action {
        case .copy:
            UIPasteboard.general.string = request.message.content
        case .selectText:
            retainedState.inlineSelectableMessageId = request.message.id
        case .toolSource:
            openToolSource(request.toolCalls)
        case .retry:
            tactile.modeToggle()
            Task {
                await chat.regenerate(
                    fromNodeId: sourceMessage.nodeId ?? sourceMessage.id,
                    selection: responder.buildSelectionOverrides()
                )
            }
        case .edit:
            onBeginEditMessage(sourceMessage)
        case .multiSelect:
            onEnterMultiSelect?(sourceMessage)
        }
    }

    private func openToolSource(_ calls: [ToolCallItem]) {
        guard !calls.isEmpty else { return }
        if let onOpenToolSource {
            onOpenToolSource(calls)
        } else if let first = calls.first {
            onSelectToolCall(first)
        }
    }

    private func refreshBackgroundTasks() {
        guard chat.activeBranchId != nil else { return }
        Task { @MainActor in
            do {
                let snapshot = try await chat.fetchTreeTasks()
                var map: [String: BackgroundTaskItem] = [:]
                for task in snapshot.tasks where !task.callId.isEmpty { map[task.callId] = task }
                backgroundTasksByCallId = map
            } catch {
                if !(error is CancellationError) {
                    Self.logger.debug("Failed to refresh background tasks: \(error.localizedDescription)")
                }
            }
        }
    }

    private var verticalScrollFadeMask: some View {
        VStack(spacing: 0) {
            LinearGradient(colors: [.clear, .black], startPoint: .top, endPoint: .bottom)
                .frame(height: 16)
            Color.black
            LinearGradient(colors: [.black, .clear], startPoint: .top, endPoint: .bottom)
                .frame(height: 24)
        }
    }
}
