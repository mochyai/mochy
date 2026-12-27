import MochyCore
import SwiftUI

/// Concentric `12×12` radio dot or `3pt`-radius checkbox mark matching `ToolCallAskUserView.vue`.
struct AskUserSelectionMark: View {
    let multiSelect: Bool
    let isSelected: Bool

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        if multiSelect {
            ZStack {
                RoundedRectangle(cornerRadius: 3, style: .continuous)
                    .strokeBorder(isSelected ? tokens.accent : tokens.ink3.opacity(0.5), lineWidth: 1.5)
                    .background(
                        RoundedRectangle(cornerRadius: 3, style: .continuous)
                            .fill(isSelected ? tokens.accent : .clear)
                    )
                if isSelected {
                    RoundedRectangle(cornerRadius: 1.5, style: .continuous)
                        .strokeBorder(tokens.surface, lineWidth: 2)
                }
            }
            .frame(width: 12, height: 12)
        } else {
            ZStack {
                Circle()
                    .strokeBorder(isSelected ? tokens.accent : tokens.ink3.opacity(0.5), lineWidth: 1.5)
                    .background(Circle().fill(isSelected ? tokens.accent : .clear))
                if isSelected {
                    Circle()
                        .strokeBorder(tokens.surface, lineWidth: 2)
                }
            }
            .frame(width: 12, height: 12)
        }
    }
}

/// Option row (`8pt` radius, `tokens.fill1`, `tokens.accentFill1` + `1pt` inset ring when selected).
struct AskUserOptionRow: View {
    let label: String
    let description: String?
    let multiSelect: Bool
    let isSelected: Bool
    let isPending: Bool
    let isSubmitting: Bool
    let action: () -> Void

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        Button(action: action) {
            HStack(alignment: .top, spacing: 8) {
                AskUserSelectionMark(multiSelect: multiSelect, isSelected: isSelected)
                    .padding(.top, 2)

                VStack(alignment: .leading, spacing: 2) {
                    Text(label)
                        .font(MochyFont.captionMedium)
                        .foregroundStyle(tokens.ink)
                        .multilineTextAlignment(.leading)

                    if let description, !description.isEmpty {
                        Text(description)
                            .font(MochyFont.meta)
                            .foregroundStyle(tokens.ink3)
                            .multilineTextAlignment(.leading)
                    }
                }
                Spacer(minLength: 0)
            }
            .padding(8)
            .background(
                isSelected ? tokens.accentFill1 : tokens.fill1,
                in: RoundedRectangle(cornerRadius: 8, style: .continuous)
            )
            .overlay {
                if isSelected {
                    RoundedRectangle(cornerRadius: 8, style: .continuous)
                        .strokeBorder(tokens.accent.opacity(0.45), lineWidth: 1)
                }
            }
            .opacity(!isPending && !isSelected ? 0.6 : 1.0)
        }
        .buttonStyle(.plain)
        .disabled(!isPending || isSubmitting)
        .animation(reduceMotion ? nil : MochyMotion.fade, value: isSelected)
    }
}

/// Inline `"其他，输入你的回答"` option row matching `ToolCallAskUserView.vue`.
struct AskUserOtherOptionRow: View {
    let multiSelect: Bool
    let isSelected: Bool
    let isPending: Bool
    let isSubmitting: Bool
    let index: Int
    @Binding var text: String
    let onToggleMark: () -> Void

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        HStack(alignment: .center, spacing: 8) {
            Button(action: onToggleMark) {
                AskUserSelectionMark(multiSelect: multiSelect, isSelected: isSelected)
                    .frame(width: 20, height: 24)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(!isPending || isSubmitting)

            if isPending {
                TextField("其他，输入你的回答", text: $text)
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink)
                    .padding(.horizontal, 8)
                    .padding(.vertical, 6)
                    .background(tokens.field, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                    .overlay(
                        RoundedRectangle(cornerRadius: 8, style: .continuous)
                            .strokeBorder(tokens.line, lineWidth: 0.5)
                    )
                    .disabled(isSubmitting)
                    .submitLabel(.done)
                    .accessibilityIdentifier("askUser.otherField.\(index)")
            } else {
                VStack(alignment: .leading, spacing: 2) {
                    Text("其他")
                        .font(MochyFont.captionMedium)
                        .foregroundStyle(tokens.ink)
                    if !text.isEmpty {
                        Text(text)
                            .font(MochyFont.meta)
                            .foregroundStyle(tokens.ink3)
                    }
                }
                Spacer(minLength: 0)
            }
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 4)
        .background(
            isSelected ? tokens.accentFill1 : tokens.fill1,
            in: RoundedRectangle(cornerRadius: 8, style: .continuous)
        )
        .overlay {
            if isSelected {
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .strokeBorder(tokens.accent.opacity(0.45), lineWidth: 1)
            }
        }
        .animation(reduceMotion ? nil : MochyMotion.fade, value: isSelected)
    }
}

/// Away countdown progress bar (never auto-submits at zero; deadline is enforced server-side).
struct AskUserCountdownBar: View {
    let deadline: Date
    let totalDurationSeconds: Double
    var labelPrefix: String = "无人查看，到时将不作答继续"
    var expiredLabel: String = "无人作答，正在跳过…"

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        TimelineView(.periodic(from: Date(), by: 1.0)) { context in
            let remaining = max(0.0, deadline.timeIntervalSince(context.date))
            let seconds = Int(ceil(remaining))
            let progress = min(1.0, max(0.0, remaining / max(1.0, totalDurationSeconds)))
            let isWarning = seconds <= 15

            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 6) {
                    Text(seconds > 0 ? labelPrefix : expiredLabel)
                        .font(MochyFont.meta)
                        .foregroundStyle(isWarning ? tokens.warnInk : tokens.ink2)
                    Spacer(minLength: 4)
                    if seconds > 0 {
                        Text("\(seconds)s")
                            .font(MochyFont.metaMono)
                            .monospacedDigit()
                            .foregroundStyle(isWarning ? tokens.warnInk : tokens.ink3)
                    }
                }

                GeometryReader { geo in
                    ZStack(alignment: .leading) {
                        Capsule().fill(tokens.fill2)
                        Capsule()
                            .fill(isWarning ? tokens.warn : tokens.accent)
                            .frame(width: geo.size.width * progress)
                    }
                }
                .frame(height: 3)
            }
        }
    }
}
