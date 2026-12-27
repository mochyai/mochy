import MochyCore
import SwiftUI

/// Forced-open AskUserQuestion / mount-approval view matching `ToolCallAskUserView.vue`, `ToolCallGateView.vue`,
/// and `runs.md` §6 (`T-20`, `T-21`).
/// - Delegates `approval` gates to `ToolCallGateView`.
/// - Supports single-select option `preview` monospace box, settled answer highlighting from tool results,
///   offline draft recovery, and 10s presence heartbeat with 60s idle auto-away.
/// - Preserves original `init(question:onSubmit:onViewingChanged:)` signature and all `askUser.*` IDs.
struct AskUserCardView: View {
    let question: PendingQuestionItem
    var toolCall: ToolCallItem? = nil
    let onSubmit: (QuestionAnswerPayload) async throws -> Void
    let onViewingChanged: (String, Bool) -> Void

    @Environment(ChatSessionStore.self) private var chatSessionStore: ChatSessionStore?
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.scenePhase) private var scenePhase

    @State private var selectedByIndex: [Int: Set<String>] = [:]
    @State private var otherChosenByIndex: [Int: Bool] = [:]
    @State private var customTextByIndex: [Int: String] = [:]
    @State private var chosenGateLabel: String?
    @State private var isSubmitting = false
    @State private var hasSubmitted = false
    @State private var submitError: String?
    @State private var lastInteractionAt = Date()
    @State private var presenceTask: Task<Void, Never>?

    private var isPending: Bool {
        question.isPending && !hasSubmitted
    }

    private var deadlineDate: Date? {
        guard let remainingMs = question.expiresInMs, remainingMs > 0 else { return nil }
        return question.askedAt.addingTimeInterval(Double(remainingMs) / 1000.0)
    }

    private var totalCountdownSeconds: Double {
        let ms = question.timeoutMs > 0 ? question.timeoutMs : (question.expiresInMs ?? 1000)
        return max(1.0, Double(ms) / 1000.0)
    }

    var body: some View {
        Group {
            if question.kind == "approval" {
                ToolCallGateView(
                    question: question,
                    isSubmitting: isSubmitting,
                    chosenLabel: chosenGateLabel,
                    submitError: submitError
                ) { label, approves in
                    touchInteraction()
                    chosenGateLabel = label
                    performSubmit(
                        QuestionAnswerPayload(
                            verdict: ApprovalVerdictAnswer(approve: approves, scope: question.subject?.scope)
                        )
                    )
                }
            } else {
                questionContainer
            }
        }
        .accessibilityIdentifier("askUser.card.\(question.id)")
        .onAppear {
            restoreDraftOrSettledAnswers()
            startPresenceHeartbeatIfNeeded()
        }
        .onDisappear {
            presenceTask?.cancel()
            onViewingChanged(question.id, false)
        }
        .onChange(of: isPending) { _, stillPending in
            if !stillPending {
                clearSavedDraft()
                presenceTask?.cancel()
                onViewingChanged(question.id, false)
                applySettledAnswersFromToolResult()
            } else {
                startPresenceHeartbeatIfNeeded()
            }
        }
        .onChange(of: scenePhase) { _, phase in
            if phase == .active {
                touchInteraction()
                startPresenceHeartbeatIfNeeded()
            } else {
                presenceTask?.cancel()
                onViewingChanged(question.id, false)
            }
        }
    }

    // MARK: - Question Container

    private var questionContainer: some View {
        VStack(alignment: .leading, spacing: 12) {
            if isPending, !question.engaged, let deadline = deadlineDate {
                AskUserCountdownBar(deadline: deadline, totalDurationSeconds: totalCountdownSeconds)
            } else if !isPending {
                Text(settledStatusText)
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.ink2)
            }

            ForEach(Array(question.prompts.enumerated()), id: \.offset) { index, prompt in
                promptBlock(prompt, index: index)
            }

            if isPending {
                HStack {
                    Spacer(minLength: 0)
                    Button {
                        touchInteraction()
                        submitQuestionAnswers()
                    } label: {
                        Group {
                            if isSubmitting {
                                ProgressView()
                                    .controlSize(.mini)
                                    .tint(tokens.onAccent)
                            } else {
                                Text("提交")
                                    .font(MochyFont.captionMedium)
                            }
                        }
                        .foregroundStyle(tokens.onAccent)
                        .padding(.horizontal, 14)
                        .padding(.vertical, 6)
                        .background(tokens.accent, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                        .opacity(canSubmitQuestions && !isSubmitting ? 1.0 : 0.45)
                    }
                    .buttonStyle(.plain)
                    .disabled(!canSubmitQuestions || isSubmitting)
                    .accessibilityIdentifier("askUser.submitButton")
                }
            }

            if let submitError, !submitError.isEmpty {
                HStack(spacing: 6) {
                    MochyHugeicon(.alertCircle, size: 12)
                    Text(submitError)
                        .font(MochyFont.caption)
                }
                .foregroundStyle(tokens.dangerInk)
                .padding(.horizontal, 10)
                .padding(.vertical, 6)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(tokens.dangerSoft, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                .accessibilityIdentifier("askUser.errorBanner")
            }
        }
        .padding(.top, 8)
        .padding(.bottom, 4)
        .opacity(isClosed ? 0.7 : 1.0)
    }

    private func promptBlock(_ prompt: QuestionPrompt, index: Int) -> some View {
        let chosen = selectedByIndex[index] ?? []
        let otherActive = otherChosenByIndex[index] == true
        let customBinding = Binding<String>(
            get: { customTextByIndex[index] ?? "" },
            set: { newValue in
                touchInteraction()
                let clipped = String(newValue.prefix(2000))
                customTextByIndex[index] = clipped
                if !clipped.isEmpty {
                    activateOther(index: index, multiSelect: prompt.multiSelect)
                }
                persistDraft()
            }
        )
        let activePreview: String? = {
            guard !prompt.multiSelect, chosen.count == 1, let firstLabel = chosen.first else { return nil }
            let preview = prompt.options.first(where: { $0.label == firstLabel })?.preview
            return (preview?.isEmpty == false) ? preview : nil
        }()

        return VStack(alignment: .leading, spacing: 8) {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                if let header = prompt.header, !header.isEmpty {
                    MochyBadgeView(header, tone: .accent)
                }

                Text(prompt.text)
                    .font(MochyFont.bodyMedium)
                    .foregroundStyle(tokens.ink)
                    .fixedSize(horizontal: false, vertical: true)

                if prompt.multiSelect {
                    Text("可多选")
                        .font(MochyFont.meta)
                        .foregroundStyle(tokens.ink3)
                        .fixedSize()
                }
            }

            VStack(alignment: .leading, spacing: 4) {
                ForEach(prompt.options) { option in
                    let isSelected = chosen.contains(option.label)
                    AskUserOptionRow(
                        label: option.label,
                        description: option.description,
                        multiSelect: prompt.multiSelect,
                        isSelected: isSelected,
                        isPending: isPending,
                        isSubmitting: isSubmitting
                    ) {
                        guard isPending, !isSubmitting else { return }
                        touchInteraction()
                        toggleOption(option.label, multiSelect: prompt.multiSelect, index: index)
                        persistDraft()
                    }
                    .accessibilityIdentifier("askUser.option.\(option.label)")
                }

                if isPending || otherActive {
                    AskUserOtherOptionRow(
                        multiSelect: prompt.multiSelect,
                        isSelected: otherActive,
                        isPending: isPending,
                        isSubmitting: isSubmitting,
                        index: index,
                        text: customBinding
                    ) {
                        guard isPending, !isSubmitting else { return }
                        touchInteraction()
                        toggleOther(index: index, multiSelect: prompt.multiSelect)
                        persistDraft()
                    }
                }
            }

            if let activePreview {
                ScrollView {
                    Text(activePreview)
                        .font(MochyFont.codeSmall)
                        .lineSpacing(4)
                        .foregroundStyle(tokens.ink2)
                        .textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                .frame(maxHeight: 240)
                .padding(8)
                .background(tokens.fill1, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            }
        }
    }

    // MARK: - Selection, Draft Recovery & Presence Heartbeat (10s / 60s Idle)

    private func touchInteraction() {
        lastInteractionAt = Date()
    }

    private func startPresenceHeartbeatIfNeeded() {
        presenceTask?.cancel()
        guard isPending, scenePhase == .active else { return }
        onViewingChanged(question.id, true)
        presenceTask = Task { @MainActor in
            while !Task.isCancelled && isPending && scenePhase == .active {
                do {
                    try await Task.sleep(for: .seconds(10))
                } catch {
                    break
                }
                guard !Task.isCancelled && isPending else { break }
                let idleSeconds = Date().timeIntervalSince(lastInteractionAt)
                onViewingChanged(question.id, idleSeconds < 60.0)
            }
        }
    }

    private func persistDraft() {
        guard isPending else { return }
        let record = AskUserDraftRecord(
            selected: selectedByIndex.mapValues { Array($0) },
            otherChosen: otherChosenByIndex,
            customText: customTextByIndex
        )
        chatSessionStore?.saveAskUserDraft(record, questionId: question.id)
    }

    private func clearSavedDraft() {
        chatSessionStore?.clearAskUserDraft(questionId: question.id)
    }

    private func restoreDraftOrSettledAnswers() {
        if !isPending {
            applySettledAnswersFromToolResult()
            return
        }
        guard let saved = chatSessionStore?.loadAskUserDraft(questionId: question.id) else {
            return
        }
        selectedByIndex = saved.selected.mapValues { Set($0) }
        otherChosenByIndex = saved.otherChosen
        customTextByIndex = saved.customText
    }

    private func applySettledAnswersFromToolResult() {
        guard question.status == "answered",
              let obj = FriendlyToolFormatter.parseStrictJSONObject(toolCall?.resultText) else {
            return
        }
        if let selections = obj["answers"] as? [[String: Any]] ?? obj["selections"] as? [[String: Any]] {
            for (idx, item) in selections.enumerated() {
                let labels = (item["labels"] as? [String]) ?? (item["selected"] as? [String]) ?? []
                if !labels.isEmpty { selectedByIndex[idx] = Set(labels) }
                if let other = item["other"] as? String, !other.isEmpty {
                    otherChosenByIndex[idx] = true
                    customTextByIndex[idx] = other
                }
            }
        }
    }

    private func toggleOption(_ label: String, multiSelect: Bool, index: Int) {
        var current = selectedByIndex[index] ?? []
        if multiSelect {
            if current.contains(label) { current.remove(label) } else { current.insert(label) }
        } else {
            current = [label]
            otherChosenByIndex[index] = false
        }
        selectedByIndex[index] = current
    }

    private func activateOther(index: Int, multiSelect: Bool) {
        otherChosenByIndex[index] = true
        if !multiSelect { selectedByIndex[index] = [] }
    }

    private func toggleOther(index: Int, multiSelect: Bool) {
        let next = !(otherChosenByIndex[index] ?? false)
        otherChosenByIndex[index] = next
        if next && !multiSelect { selectedByIndex[index] = [] }
    }

    private var canSubmitQuestions: Bool {
        guard !question.prompts.isEmpty else { return false }
        return question.prompts.indices.allSatisfy { idx in
            let chosen = selectedByIndex[idx] ?? []
            let otherOn = otherChosenByIndex[idx] == true
            let custom = (customTextByIndex[idx] ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            return !chosen.isEmpty || (otherOn && !custom.isEmpty) || !custom.isEmpty
        }
    }

    private func submitQuestionAnswers() {
        let selections: [QuestionSelectionAnswer] = question.prompts.indices.map { idx in
            let chosen = Array(selectedByIndex[idx] ?? [])
            let custom = (customTextByIndex[idx] ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            let includeOther = (otherChosenByIndex[idx] == true || chosen.isEmpty) && !custom.isEmpty
            return QuestionSelectionAnswer(labels: chosen, other: includeOther ? custom : nil)
        }
        performSubmit(QuestionAnswerPayload(selections: selections))
    }

    private func performSubmit(_ payload: QuestionAnswerPayload) {
        guard !isSubmitting else { return }
        isSubmitting = true
        submitError = nil
        Task {
            do {
                try await onSubmit(payload)
                clearSavedDraft()
                hasSubmitted = true
            } catch {
                chosenGateLabel = nil
                submitError = error.localizedDescription.isEmpty ? "提交失败，请重试" : error.localizedDescription
            }
            isSubmitting = false
        }
    }

    private var isClosed: Bool {
        question.status == "cancelled" || question.status == "superseded"
    }

    private var settledStatusText: String {
        switch question.status {
        case "answered": "已回答"
        case "timed_out": "无人作答，模型已自行判断继续"
        case "cancelled": "已取消"
        case "superseded": "你发送了新消息，此问题已关闭"
        default: "正在提交…"
        }
    }
}
