import MochyCore
import SwiftUI

/// Floating 32pt status row directly above the integrated composer (`T-32`):
/// - Left: `ContextFootnoteView` (12pt progress ring + % + optional cache rate, tapping into `SessionPanel` usage).
/// - Right: `RunActivityView` (19pt animated `AgentSymbolView` or `CompactSymbolView`,
///   dynamic actor name + rotating breathing verbs, and tabular elapsed timer that folds away on notices).
struct DockStatusRowView: View {
    let chat: ChatSessionStore
    let responder: ResponderStore
    let isCompacting: Bool
    let hasRunningBackgroundTasks: Bool
    let retryHint: String?
    let onTapContextUsage: (() -> Void)?

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var terminalNotice: TerminalNotice?
    @State private var wasStoppingDuringRun = false
    @State private var activeVerbIndex: Int = 0
    @State private var verbOrder: [Int] = Array(0..<DockStatusFormatter.waitingPhrases.count)

    init(
        chat: ChatSessionStore,
        responder: ResponderStore,
        isCompacting: Bool = false,
        hasRunningBackgroundTasks: Bool = false,
        retryHint: String? = nil,
        onTapContextUsage: (() -> Void)? = nil
    ) {
        self.chat = chat
        self.responder = responder
        self.isCompacting = isCompacting
        self.hasRunningBackgroundTasks = hasRunningBackgroundTasks
        self.retryHint = retryHint
        self.onTapContextUsage = onTapContextUsage
    }

    private struct TerminalNotice: Equatable {
        let symbol: AgentVisualState
        let phrase: String
    }

    private var hasPendingQuestion: Bool { chat.pendingQuestions.contains(where: \.isPending) }
    private var hasContextUsage: Bool { (chat.latestUsage?.contextTokens ?? 0) > 0 }

    private var activeNotice: TerminalNotice? {
        if hasRunningBackgroundTasks && !chat.isStreaming {
            return TerminalNotice(symbol: .working, phrase: "后台任务仍在运行")
        }
        return terminalNotice
    }

    private var showsRunActivity: Bool {
        chat.isStreaming || hasPendingQuestion || activeNotice != nil
    }

    private var actorName: String {
        if responder.mode == .agent {
            return responder.selectedPreset?.name ?? "Agent"
        }
        return responder.selectedModel?.name ?? "AI"
    }

    private var liveVerb: String {
        if chat.isStopping { return "停止" }
        if let retryHint, !retryHint.isEmpty { return "重连" }
        if isCompacting { return "压缩上下文" }
        if responder.selectedModel?.isPureImage == true { return "画图" }
        let phrases = DockStatusFormatter.waitingPhrases
        return phrases[verbOrder[activeVerbIndex % verbOrder.count]]
    }

    var body: some View {
        Group {
            if hasContextUsage || showsRunActivity {
                HStack(alignment: .center, spacing: 8) {
                    if let usage = chat.latestUsage, usage.contextTokens > 0 {
                        ContextFootnoteView(
                            usage: usage,
                            contextWindow: responder.selectedModel?.contextWindow ?? 0,
                            compactionThreshold: responder.selectedModel?.effectiveCompactionThreshold,
                            onTap: onTapContextUsage
                        )
                        .transition(.opacity)
                    }

                    Spacer(minLength: 4)

                    if showsRunActivity {
                        RunActivityView(
                            scope: chat.activeBranchId ?? "draft",
                            symbolState: currentSymbolState,
                            isCompacting: isCompacting && chat.isStreaming,
                            actorName: actorName,
                            verb: liveVerb,
                            noticePhrase: currentNoticePhrase,
                            waitingCopy: hasPendingQuestion ? "正在等待你的回复" : nil,
                            isBreathing: chat.isStreaming && !hasPendingQuestion && !chat.isStopping && activeNotice == nil,
                            liveStartDate: liveStartDate
                        )
                        .transition(.opacity)
                    }
                }
                .padding(.horizontal, 6)
                .frame(height: 32)
            }
        }
        .animation(reduceMotion ? nil : MochyMotion.fade, value: hasContextUsage)
        .animation(reduceMotion ? nil : MochyMotion.fade, value: showsRunActivity)
        .onChange(of: chat.isStopping) { _, stopping in
            if stopping && chat.isStreaming { wasStoppingDuringRun = true }
        }
        .onChange(of: chat.isStreaming) { wasStreaming, isStreaming in
            if isStreaming {
                terminalNotice = nil
                wasStoppingDuringRun = chat.isStopping
                shuffleVerbs()
            } else if wasStreaming {
                captureTerminalNotice()
            }
        }
        .onChange(of: chat.activeBranchId) { _, _ in
            terminalNotice = nil
            wasStoppingDuringRun = false
            shuffleVerbs()
        }
        .task(id: chat.isStreaming ? (chat.runStartedAt?.timeIntervalSince1970 ?? 1) : 0) {
            guard chat.isStreaming else { return }
            while !Task.isCancelled && chat.isStreaming {
                do {
                    try await Task.sleep(for: .seconds(10))
                } catch {
                    break
                }
                guard !Task.isCancelled, chat.isStreaming else { break }
                activeVerbIndex = (activeVerbIndex + 1) % max(1, verbOrder.count)
                if activeVerbIndex == 0 { shuffleVerbs() }
            }
        }
    }

    private var liveStartDate: Date? {
        guard (chat.isStreaming || hasPendingQuestion) && activeNotice == nil else { return nil }
        return chat.runStartedAt ?? Date()
    }

    private var currentSymbolState: AgentVisualState {
        if hasPendingQuestion { return .waiting }
        if chat.isStreaming { return .working }
        return activeNotice?.symbol ?? .rest
    }

    private var currentNoticePhrase: String? {
        if let activeNotice { return activeNotice.phrase }
        if chat.isStreaming, let retryHint, !retryHint.isEmpty { return retryHint }
        return nil
    }

    private func shuffleVerbs() {
        var indices = Array(0..<DockStatusFormatter.waitingPhrases.count)
        let lastCurrent = verbOrder.isEmpty ? -1 : verbOrder[activeVerbIndex % verbOrder.count]
        indices.shuffle()
        if indices.first == lastCurrent && indices.count > 1 {
            indices.swapAt(0, indices.count - 1)
        }
        verbOrder = indices
        activeVerbIndex = 0
    }

    private func captureTerminalNotice() {
        let hadError = chat.latestTrouble?.kind == .error || chat.messages.last?.errorText != nil
        let wasStopped = wasStoppingDuringRun || chat.latestTrouble?.kind == .stopped
        let wasInterrupted = chat.messages.last?.isIncomplete == true && !wasStopped && !hadError
        wasStoppingDuringRun = false

        if hadError {
            terminalNotice = TerminalNotice(symbol: .failed, phrase: "本轮运行失败")
        } else if wasStopped {
            terminalNotice = TerminalNotice(symbol: .rest, phrase: "本轮已停止")
        } else if wasInterrupted {
            terminalNotice = TerminalNotice(symbol: .failed, phrase: "本轮运行已中断")
        } else {
            terminalNotice = nil
        }
    }
}

// MARK: - RunActivityView

/// Right-aligned live agent activity indicator (`RunActivity.vue`).
struct RunActivityView: View {
    let scope: String
    let symbolState: AgentVisualState
    let isCompacting: Bool
    let actorName: String
    let verb: String
    let noticePhrase: String?
    let waitingCopy: String?
    let isBreathing: Bool
    let liveStartDate: Date?

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency
    @State private var breathePhase = false

    private var showsTimer: Bool {
        noticePhrase == nil && liveStartDate != nil
    }

    var body: some View {
        HStack(spacing: 4) {
            ZStack {
                if isCompacting {
                    CompactSymbolView(size: 19, working: true)
                        .transition(.opacity.combined(with: .scale(scale: 0.7)))
                } else {
                    AgentSymbolView(size: 19, state: symbolState)
                        .id("agent:\(scope)")
                        .transition(.opacity.combined(with: .scale(scale: 0.7)))
                }
            }
            .foregroundStyle(tokens.ink2)
            .frame(width: 20, height: 20)
            .animation(reduceMotion ? nil : MochyMotion.pop, value: isCompacting)

            phraseView

            if showsTimer, let startDate = liveStartDate {
                TimelineView(.periodic(from: startDate, by: 1.0)) { context in
                    Text(DockStatusFormatter.formatElapsed(context.date.timeIntervalSince(startDate)))
                        .font(MochyFont.captionMedium)
                        .monospacedDigit()
                        .foregroundStyle(tokens.ink3)
                        .padding(.leading, 2)
                        .fixedSize()
                }
                .transition(.opacity)
            }
        }
        .padding(.horizontal, 6)
        .padding(.vertical, 3)
        .background {
            Capsule()
                .fill(reduceTransparency ? tokens.plateSolid : tokens.plate.opacity(0.62))
        }
        .allowsHitTesting(false)
        .animation(reduceMotion ? nil : MochyMotion.layout, value: showsTimer)
        .onAppear { updateBreathing() }
        .onChange(of: isBreathing) { _, _ in updateBreathing() }
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("composer.runActivity")
    }

    @ViewBuilder
    private var phraseView: some View {
        if let noticePhrase {
            Text(noticePhrase)
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink2)
                .lineLimit(1)
                .truncationMode(.tail)
        } else if let waitingCopy {
            Text(waitingCopy)
                .font(MochyFont.captionMedium)
                .foregroundStyle(tokens.ink2)
                .lineLimit(1)
        } else {
            Text("\(actorName) 正在\(verb)...")
                .font(MochyFont.captionMedium)
                .foregroundStyle(breathePhase ? tokens.ink2 : tokens.ink3)
                .lineLimit(1)
                .truncationMode(.tail)
                .scaleEffect(breathingScale, anchor: .leading)
                .contentTransition(.opacity)
                .animation(reduceMotion ? nil : MochyMotion.fade, value: verb)
        }
    }

    private var breathingScale: CGFloat {
        guard isBreathing && !reduceMotion else { return 1.0 }
        return breathePhase ? 1.012 : 0.99
    }

    private func updateBreathing() {
        guard isBreathing && !reduceMotion else {
            breathePhase = true
            return
        }
        breathePhase = false
        withAnimation(.easeInOut(duration: 1.7).repeatForever(autoreverses: true)) {
            breathePhase = true
        }
    }
}
