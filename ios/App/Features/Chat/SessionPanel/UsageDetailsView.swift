import SwiftUI

/// Context window gauge, 4-column token stats, and manual context compaction button
/// faithfully matching `UsageDetails.vue` (`PNL-10`).
struct UsageDetailsView: View {
    let usage: SessionUsageSummary
    let showCompact: Bool
    let canCompact: Bool
    let isCompacting: Bool
    let onCompact: () -> Void

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var thresholdHint: String? {
        guard let threshold = usage.threshold,
              let window = usage.window,
              threshold < window else {
            return nil
        }
        return "模型窗口 \(SessionUsageCalculator.formatTokens(window)) · 达到 \(SessionUsageCalculator.formatTokens(threshold)) 时自动压缩"
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            if let context = usage.context {
                HStack(alignment: .firstTextBaseline, spacing: 12) {
                    Text("上下文")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.inkSoft)
                    Spacer(minLength: 8)
                    contextValueText(context: context)
                }
            }

            if let share = usage.share {
                GeometryReader { geo in
                    ZStack(alignment: .leading) {
                        Capsule()
                            .fill(tokens.fill2)
                        Capsule()
                            .fill(usage.warn ? tokens.warn : tokens.ink3)
                            .frame(width: max(0, geo.size.width * CGFloat(share)))
                            .animation(reduceMotion ? nil : MochyMotion.layout, value: share)
                    }
                }
                .frame(height: 4)
                .padding(.top, 8)
                .accessibilityHidden(true)
            }

            if usage.warn {
                Text("接近上限，超出时会压缩较早的对话。")
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.warnInk)
                    .padding(.top, 6)
            }

            if let thresholdHint {
                Text(thresholdHint)
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.ink2)
                    .padding(.top, 4)
            } else if !usage.warn && usage.context != nil && usage.share == nil {
                Text("这个模型没有登记上下文窗口，可在模型管理里填写。")
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.ink2)
                    .padding(.top, 6)
            }

            statsGrid
                .padding(.top, 12)

            if showCompact {
                VStack(spacing: 0) {
                    Rectangle()
                        .fill(tokens.line)
                        .frame(height: 1)
                        .padding(.bottom, 12)

                    compactButton
                }
                .padding(.top, 12)
            }
        }
    }

    private func contextValueText(context: Int64) -> some View {
        let contextPart = Text(SessionUsageCalculator.formatTokens(context))
            .font(MochyFont.captionMedium.monospacedDigit())
            .foregroundStyle(tokens.ink)
        let limitPart: Text = {
            guard let limit = usage.limit else { return Text("") }
            return Text(" / \(SessionUsageCalculator.formatTokens(limit))")
                .font(MochyFont.caption.monospacedDigit())
                .foregroundStyle(tokens.ink2)
        }()
        let sharePart: Text = {
            guard let share = usage.share else { return Text("") }
            return Text(" · \(SessionUsageCalculator.formatPercent(share))")
                .font(MochyFont.captionMedium.monospacedDigit())
                .foregroundStyle(tokens.ink)
        }()
        return Text("\(contextPart)\(limitPart)\(sharePart)")
    }

    private var statsGrid: some View {
        let columns = Array(repeating: GridItem(.flexible(), spacing: 12, alignment: .leading), count: 4)
        return LazyVGrid(columns: columns, alignment: .leading, spacing: 8) {
            statCell(
                label: "缓存命中",
                value: usage.cacheRate.map(SessionUsageCalculator.formatPercent) ?? "—"
            )
            statCell(label: "输入", value: SessionUsageCalculator.formatTokens(usage.input))
            statCell(label: "输出", value: SessionUsageCalculator.formatTokens(usage.output))
            statCell(label: "模型调用", value: "\(usage.rounds) 次")
        }
    }

    private func statCell(label: String, value: String) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(label)
                .font(MochyFont.meta)
                .foregroundStyle(tokens.ink2)
                .lineLimit(1)
            Text(value)
                .font(MochyFont.captionMedium.monospacedDigit())
                .foregroundStyle(tokens.ink)
                .lineLimit(1)
        }
    }

    private var compactButton: some View {
        let disabled = !canCompact || isCompacting
        return Button(action: onCompact) {
            HStack(spacing: 6) {
                if isCompacting {
                    MochyRunningSpinnerArcView(size: 14)
                } else {
                    MochyHugeicon(.layers, size: 14)
                }
                Text(isCompacting ? "正在压缩上下文…" : "压缩上下文")
                    .font(MochyFont.captionMedium)
            }
            .foregroundStyle(tokens.ink)
            .frame(maxWidth: .infinity, minHeight: 36)
            .padding(.horizontal, 12)
            .background(
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .fill(tokens.fill1)
            )
            .overlay(
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .strokeBorder(tokens.line, lineWidth: 1)
            )
            .opacity(disabled ? 0.45 : 1.0)
            .contentShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
        }
        .buttonStyle(.plain)
        .disabled(disabled)
        .accessibilityIdentifier("sessionPanel.compactContextButton")
    }
}
