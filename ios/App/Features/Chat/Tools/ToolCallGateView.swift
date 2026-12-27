import MochyCore
import SwiftUI

/// Server-written approval gate view matching `ToolCallGateView.vue` (`T-21`):
/// - Pending state: `1pt tokens.line` top rule, `ShieldQuestion` (`tokens.accent`), `prompt.header || "需要你的确认"`,
///   `系统确认` badge (`tokens.accentFill1` / `tokens.accent`), `14pt/500` server question + `12pt` detail,
///   away countdown (`无人查看，到时将默认「X」`), and dynamic option buttons where the default cautious choice
///   leads leftmost in secondary style (`surface` + `1pt line`) and the lone alternative uses primary accent fill.
/// - Settled state: collapses in place to a single compact outcome line (`ShieldCheck` green or `ShieldX` red + outcome).
struct ToolCallGateView: View {
    let question: PendingQuestionItem
    let isSubmitting: Bool
    let chosenLabel: String?
    let submitError: String?
    let onDecide: (String, Bool) -> Void

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private struct GateButtonOption: Identifiable {
        var id: String { label }
        let label: String
        let isDefault: Bool
        let isPrimary: Bool
        let approves: Bool
    }

    private var isPending: Bool {
        question.isPending && chosenLabel == nil
    }

    private var primaryPrompt: QuestionPrompt? {
        question.prompts.first
    }

    private var headerText: String {
        let raw = primaryPrompt?.header?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        return raw.isEmpty ? "需要你的确认" : raw
    }

    private var questionTitle: String {
        if let text = primaryPrompt?.text, !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            return text
        }
        if let subject = question.subject {
            return subject.label ?? subject.target
        }
        return "需要确认此系统操作"
    }

    private var detailText: String? {
        guard let opts = primaryPrompt?.options, !opts.isEmpty else {
            return question.subject?.scope.map { "作用范围：\($0)" }
        }
        let descs = opts.compactMap(\.description).filter { !$0.isEmpty }
        return descs.isEmpty ? nil : descs.joined(separator: "；")
    }

    private var defaultLabel: String {
        if let opts = primaryPrompt?.options, !opts.isEmpty {
            if let deny = opts.first(where: { isDenyLabel($0.label) }) {
                return deny.label
            }
            return opts.first?.label ?? "拒绝"
        }
        return "拒绝"
    }

    private var orderedButtons: [GateButtonOption] {
        if let opts = primaryPrompt?.options, !opts.isEmpty {
            let def = defaultLabel
            let defaults = opts.filter { $0.label == def }
            let others = opts.filter { $0.label != def }
            let loneAlt = others.count == 1
            return (defaults + others).map { opt in
                let isDef = opt.label == def
                return GateButtonOption(
                    label: opt.label,
                    isDefault: isDef,
                    isPrimary: !isDef && loneAlt,
                    approves: !isDef
                )
            }
        }
        return [
            GateButtonOption(label: "拒绝", isDefault: true, isPrimary: false, approves: false),
            GateButtonOption(label: "允许", isDefault: false, isPrimary: true, approves: true),
        ]
    }

    private var shieldIcon: (icon: MochyIconName, color: Color) {
        if isPending {
            return (.shieldQuestion, tokens.accent)
        }
        let allowed = (question.status == "answered" || chosenLabel != nil)
            && chosenLabel != nil
            && chosenLabel != defaultLabel
        return allowed ? (.shieldCheck, tokens.ok) : (.shieldX, tokens.danger)
    }

    private var outcomeText: String {
        if isSubmitting { return "正在提交…" }
        switch question.status {
        case "answered":
            return chosenLabel.map { "已\($0)" } ?? "已回答"
        case "timed_out":
            return "超时驳回"
        case "cancelled":
            return "已取消"
        case "superseded":
            return "你发送了新消息，此问题已关闭"
        default:
            return chosenLabel.map { "已\($0)" } ?? ""
        }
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
        VStack(alignment: .leading, spacing: 0) {
            if isPending {
                Rectangle()
                    .fill(tokens.line)
                    .frame(height: 1)
                    .padding(.top, 8)
                    .padding(.bottom, 12)
            }

            HStack(spacing: 8) {
                MochyHugeicon(shieldIcon.icon, size: 14)
                    .foregroundStyle(shieldIcon.color)

                if isPending {
                    Text(headerText)
                        .font(MochyFont.captionMedium)
                        .foregroundStyle(tokens.ink2)

                    Text("系统确认")
                        .font(MochyFont.meta)
                        .foregroundStyle(tokens.accent)
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(tokens.accentFill1, in: RoundedRectangle(cornerRadius: 4, style: .continuous))
                } else if !outcomeText.isEmpty {
                    Text(outcomeText)
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink2)
                }

                Spacer(minLength: 0)
            }

            if isPending {
                VStack(alignment: .leading, spacing: 0) {
                    Text(questionTitle)
                        .font(MochyFont.bodyMedium)
                        .foregroundStyle(tokens.ink)
                        .fixedSize(horizontal: false, vertical: true)
                        .padding(.top, 12)

                    if let detailText, !detailText.isEmpty {
                        Text(detailText)
                            .font(MochyFont.caption)
                            .lineSpacing(3)
                            .foregroundStyle(tokens.ink3)
                            .fixedSize(horizontal: false, vertical: true)
                            .padding(.top, 4)
                    }

                    HStack(alignment: .center, spacing: 12) {
                        if !question.engaged, let deadline = deadlineDate {
                            AskUserCountdownBar(
                                deadline: deadline,
                                totalDurationSeconds: totalCountdownSeconds,
                                labelPrefix: "无人查看，到时将默认「\(defaultLabel)」",
                                expiredLabel: "无人作答，正在默认「\(defaultLabel)」…"
                            )
                        } else if isSubmitting {
                            Text("正在提交…")
                                .font(MochyFont.meta)
                                .foregroundStyle(tokens.ink2)
                        } else {
                            Spacer(minLength: 0)
                        }

                        HStack(spacing: 8) {
                            ForEach(orderedButtons) { opt in
                                Button {
                                    onDecide(opt.label, opt.approves)
                                } label: {
                                    Text(opt.label)
                                        .font(MochyFont.captionMedium)
                                        .foregroundStyle(opt.isPrimary ? tokens.onAccent : tokens.ink)
                                        .padding(.horizontal, 16)
                                        .frame(minWidth: 72, minHeight: 32)
                                        .background(
                                            opt.isPrimary ? tokens.accent : tokens.surface,
                                            in: RoundedRectangle(cornerRadius: 8, style: .continuous)
                                        )
                                        .overlay {
                                            if !opt.isPrimary {
                                                RoundedRectangle(cornerRadius: 8, style: .continuous)
                                                    .strokeBorder(tokens.line, lineWidth: 1)
                                            }
                                        }
                                }
                                .buttonStyle(.plain)
                                .disabled(isSubmitting)
                                .opacity(isSubmitting && chosenLabel != opt.label ? 0.45 : 1.0)
                                .accessibilityIdentifier(opt.isDefault ? "askUser.denyButton" : "askUser.submitButton")
                            }
                        }
                    }
                    .padding(.top, 16)
                    .padding(.bottom, 7)

                    if let submitError, !submitError.isEmpty {
                        Text(submitError)
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.dangerInk)
                            .padding(.top, 6)
                            .accessibilityIdentifier("askUser.errorBanner")
                    }
                }
                .transition(reduceMotion ? .identity : .opacity)
            }
        }
        .padding(.top, 4)
        .animation(reduceMotion ? nil : MochyMotion.layout, value: isPending)
        .accessibilityIdentifier("askUser.gate.\(question.id)")
    }

    private func isDenyLabel(_ label: String) -> Bool {
        let lower = label.lowercased()
        return lower.contains("拒绝") || lower.contains("驳回") || lower.contains("取消")
            || lower.contains("deny") || lower.contains("reject")
    }
}
