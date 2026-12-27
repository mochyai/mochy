import MochyCore
import SwiftUI

// MARK: - Time, Speaker, Tight-Tool & Superseded Planner (conversationLabels.ts)

struct MessageLabelDecision: Equatable, Sendable {
    let showTime: Bool
    let hideSenderHeader: Bool
    let isTightlyFollowedByTool: Bool
    let isFinalInAssistantTurn: Bool
    let headsSuperseded: Bool
    let supersededGroupId: String?
}

enum TranscriptLabelPlanner {
    static let timeGapSeconds: TimeInterval = 5 * 60

    static func compute(
        for messages: [ChatMessageItem],
        hideTimestamp: Bool = false
    ) -> [String: MessageLabelDecision] {
        var result: [String: MessageLabelDecision] = [:]
        var previousDate: Date?
        var previousSpeaker: ChatMessageItem?
        var currentSupersededGroup: String?
        let calendar = Calendar.current

        for index in messages.indices {
            let message = messages[index]
            let isNotice = message.isNotice || message.role == .system || (message.isHidden && SystemNoticeClassifier.label(for: message) != nil)

            let showTime = !hideTimestamp && shouldShowTimeSeparator(
                previous: previousDate,
                current: message.createdAt,
                calendar: calendar
            )

            // Superseded run grouping: consecutive superseded assistant messages share one fold group,
            // and never sign for the non-superseded reply that follows them.
            let headsSuperseded: Bool
            let supersededGroupId: String?
            if message.isSuperseded {
                if currentSupersededGroup == nil {
                    currentSupersededGroup = "sup-\(message.id)"
                    headsSuperseded = true
                } else {
                    headsSuperseded = false
                }
                supersededGroupId = currentSupersededGroup
            } else {
                currentSupersededGroup = nil
                headsSuperseded = false
                supersededGroupId = nil
            }

            let hideSenderHeader: Bool
            if message.role == .assistant,
               !isNotice,
               let speaker = previousSpeaker,
               sameSpeaker(speaker, message) {
                hideSenderHeader = true
            } else {
                hideSenderHeader = false
            }

            let nextMessage: ChatMessageItem? = (index + 1 < messages.count) ? messages[index + 1] : nil
            let isFinalInAssistantTurn = computeIsFinalInAssistantTurn(current: message, next: nextMessage)
            let isTightlyFollowedByTool = computeTightToolSpacing(
                current: message,
                next: nextMessage,
                hideTimestamp: hideTimestamp,
                calendar: calendar
            )

            result[message.id] = MessageLabelDecision(
                showTime: showTime,
                hideSenderHeader: hideSenderHeader,
                isTightlyFollowedByTool: isTightlyFollowedByTool,
                isFinalInAssistantTurn: isFinalInAssistantTurn,
                headsSuperseded: headsSuperseded,
                supersededGroupId: supersededGroupId
            )

            if message.createdAt.timeIntervalSince1970 > 0 {
                previousDate = message.createdAt
            }

            if message.role == .assistant && !isNotice {
                // Superseded outputs do not speak for the fresh attempt that follows.
                previousSpeaker = message.isSuperseded ? nil : message
            } else if !isNotice && !message.isHidden {
                previousSpeaker = nil
            }
        }
        return result
    }

    private static func computeIsFinalInAssistantTurn(
        current: ChatMessageItem,
        next: ChatMessageItem?
    ) -> Bool {
        guard current.role == .assistant, !current.isNotice, !current.isSuperseded else {
            return false
        }
        guard let next else { return true }
        if next.role == .user { return true }
        if next.role == .assistant && !next.isNotice && !next.isSuperseded {
            return false
        }
        return true
    }

    private static func computeTightToolSpacing(
        current: ChatMessageItem,
        next: ChatMessageItem?,
        hideTimestamp: Bool,
        calendar: Calendar
    ) -> Bool {
        guard current.role == .assistant, !current.isNotice, !current.isSuperseded,
              current.attachments.isEmpty, current.trouble == nil, current.errorText == nil,
              let next,
              next.role == .assistant, !next.isNotice, !next.isSuperseded,
              !next.toolCalls.isEmpty,
              next.reasoning.isEmpty, !next.isReasoningStreaming,
              sameSpeaker(current, next) else {
            return false
        }
        if !hideTimestamp && shouldShowTimeSeparator(previous: current.createdAt, current: next.createdAt, calendar: calendar) {
            return false
        }
        return true
    }

    private static func shouldShowTimeSeparator(
        previous: Date?,
        current: Date,
        calendar: Calendar
    ) -> Bool {
        guard current.timeIntervalSince1970 > 0 else { return false }
        guard let previous else { return true }
        if !calendar.isDate(previous, inSameDayAs: current) {
            return true
        }
        return current.timeIntervalSince(previous) > timeGapSeconds
    }

    private static func sameSpeaker(_ a: ChatMessageItem, _ b: ChatMessageItem) -> Bool {
        a.senderAgentId == b.senderAgentId
            && a.senderName == b.senderName
            && a.senderModel == b.senderModel
            && a.senderMode == b.senderMode
            && a.isSuperseded == b.isSuperseded
    }
}

// MARK: - Centered Time Separator (MessageTimeSeparator.vue, `T-03`)

struct MessageTimeSeparatorView: View {
    let date: Date
    var animateEntrance: Bool = false

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var revealed = false

    var body: some View {
        let shown = revealed || !animateEntrance || reduceMotion
        HStack {
            Spacer(minLength: 0)
            Text(Self.formatLabel(date))
                .font(MochyFont.metaMono)
                .monospacedDigit()
                .foregroundStyle(tokens.ink3)
            Spacer(minLength: 0)
        }
        .padding(.vertical, shown ? 8 : 0)
        .frame(maxHeight: shown ? nil : 0)
        .clipped()
        .opacity(shown ? 1.0 : 0.0)
        .onAppear {
            guard animateEntrance, !reduceMotion else {
                revealed = true
                return
            }
            withAnimation(MochyMotion.layout) {
                revealed = true
            }
        }
        .accessibilityElement(children: .combine)
    }

    static func formatLabel(_ date: Date, now: Date = Date()) -> String {
        let calendar = Calendar.current
        let timeStr = timeFormatter.string(from: date)
        if calendar.isDate(date, inSameDayAs: now) {
            return timeStr
        }
        if calendar.component(.year, from: date) == calendar.component(.year, from: now) {
            return "\(sameYearDayFormatter.string(from: date)) \(timeStr)"
        }
        return "\(otherYearDayFormatter.string(from: date)) \(timeStr)"
    }

    private static let timeFormatter: DateFormatter = {
        let f = DateFormatter()
        f.dateFormat = "HH:mm"
        return f
    }()

    private static let sameYearDayFormatter: DateFormatter = {
        let f = DateFormatter()
        f.locale = Locale(identifier: "zh_CN")
        f.dateFormat = "M月d日"
        return f
    }()

    private static let otherYearDayFormatter: DateFormatter = {
        let f = DateFormatter()
        f.locale = Locale(identifier: "zh_CN")
        f.dateFormat = "yyyy年M月d日"
        return f
    }()
}

// MARK: - Speaker-Grouped Sender Header (MessageSenderHeader.vue, `T-08`)

struct MessageSenderHeaderView: View {
    let message: ChatMessageItem
    let models: [ModelEntry]
    let presets: [AgentPreset]
    var animateEntrance: Bool = false

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var revealed = false

    private var resolvedModel: (id: String, name: String)? {
        guard let raw = message.senderModel?.trimmingCharacters(in: .whitespacesAndNewlines),
              !raw.isEmpty else {
            return nil
        }
        if let entry = models.first(where: { $0.id == raw || $0.key == raw || $0.name == raw }) {
            return (entry.key.isEmpty ? entry.id : entry.key, entry.name)
        }
        return (raw, raw)
    }

    private var resolvedAgentName: String? {
        guard message.senderMode == ResponderMode.agent.rawValue else { return nil }
        if let agentId = message.senderAgentId,
           let preset = presets.first(where: { $0.id == agentId }),
           !preset.name.isEmpty {
            return preset.name
        }
        if let name = message.senderName?.trimmingCharacters(in: .whitespacesAndNewlines),
           !name.isEmpty {
            return name
        }
        return "Agent"
    }

    private var primaryName: String? {
        if let agentName = resolvedAgentName {
            return agentName
        }
        if let name = message.senderName?.trimmingCharacters(in: .whitespacesAndNewlines),
           !name.isEmpty {
            return name
        }
        return resolvedModel?.name
    }

    private var secondaryModelName: String? {
        guard message.senderMode == ResponderMode.agent.rawValue,
              let primary = primaryName,
              let modelName = resolvedModel?.name,
              modelName != primary else {
            return nil
        }
        return modelName
    }

    private var avatarEntries: [AvatarEntry] {
        AvatarEntry.single(
            mode: message.senderMode,
            modelId: resolvedModel?.id,
            displayName: primaryName
        )
    }

    var body: some View {
        let shown = revealed || !animateEntrance || reduceMotion
        if let primaryName {
            HStack(alignment: .center, spacing: 8) {
                // Message header avatar is always calm/static `.rest` (Web `MessageSenderHeader.vue`).
                ModelAvatarView(
                    entries: avatarEntries,
                    size: .message,
                    agentState: .rest
                )

                HStack(alignment: .firstTextBaseline, spacing: 8) {
                    Text(primaryName)
                        .font(MochyFont.bodyMedium)
                        .foregroundStyle(tokens.inkSoft)
                        .lineLimit(1)

                    if let secondaryModelName {
                        Text(secondaryModelName)
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.ink3)
                            .lineLimit(1)
                    }
                }
            }
            .padding(.leading, 4)
            .padding(.bottom, 4)
            .offset(x: shown ? 0 : -12)
            .opacity(shown ? 1.0 : 0.0)
            .onAppear {
                guard animateEntrance, !reduceMotion else {
                    revealed = true
                    return
                }
                withAnimation(MochyMotion.layout) {
                    revealed = true
                }
            }
        }
    }
}

// MARK: - Stream Waiting Dots (StreamWaitingDots.vue)

struct StreamWaitingDotsView: View {
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        Group {
            if reduceMotion {
                HStack(spacing: 5) {
                    dot(opacity: 0.45)
                    dot(opacity: 0.85)
                    dot(opacity: 0.45)
                }
            } else {
                TimelineView(.animation) { context in
                    let t = context.date.timeIntervalSinceReferenceDate
                    HStack(spacing: 5) {
                        dot(opacity: pulseOpacity(at: t, delay: 0.0))
                        dot(opacity: pulseOpacity(at: t, delay: 0.2))
                        dot(opacity: pulseOpacity(at: t, delay: 0.4))
                    }
                }
            }
        }
        .frame(height: 6)
        .accessibilityLabel("正在生成")
    }

    private func dot(opacity: Double) -> some View {
        Circle()
            .fill(tokens.accent)
            .frame(width: 6, height: 6)
            .opacity(opacity)
    }

    private func pulseOpacity(at time: TimeInterval, delay: TimeInterval) -> Double {
        let period = 1.4
        let phase = ((time - delay).truncatingRemainder(dividingBy: period) + period)
            .truncatingRemainder(dividingBy: period) / period
        let wave = 0.5 - 0.5 * cos(phase * 2.0 * .pi)
        return 0.25 + 0.75 * wave
    }
}
