import MochyCore
import SwiftUI

/// Crisp 12×12 circular context-window ring + formatted token count + optional cache rate,
/// transparent/frameless at rest (`T-32`, `ContextFootnote.vue`).
struct ContextFootnoteView: View {
    let usage: RoundUsage
    let contextWindow: Int
    var compactionThreshold: Int? = nil
    var onTap: (() -> Void)? = nil

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    private var metrics: ContextUsageMetrics {
        ContextUsageMetrics.resolve(
            usage: usage,
            contextWindow: contextWindow,
            compactionThreshold: compactionThreshold
        )
    }

    private var share: Double? { metrics.share }
    private var cacheRate: Double? { metrics.cacheRate }
    private var isWarn: Bool { metrics.isWarn }
    private var formattedTokens: String { DockStatusFormatter.formatTokens(usage.contextTokens) }

    private var sharePercentText: String? {
        guard let share else { return nil }
        return "\(Int((share * 100).rounded()))%"
    }

    private var accessibilityText: String {
        var parts: [String] = []
        if let pct = sharePercentText, let cap = metrics.effectiveCap, cap > 0 {
            parts.append("上下文已用 \(formattedTokens) / \(DockStatusFormatter.formatTokens(cap))（\(pct)）")
        } else {
            parts.append("上下文已用 \(formattedTokens)")
        }
        if let threshold = metrics.threshold, let window = metrics.window, threshold < window {
            parts.append("模型窗口 \(DockStatusFormatter.formatTokens(window))")
        }
        if let cacheRate {
            parts.append("缓存命中 \(Int((cacheRate * 100).rounded()))%")
        }
        return parts.joined(separator: "，")
    }

    var body: some View {
        Group {
            if let onTap {
                Button(action: onTap) {
                    footnoteContent
                }
                .buttonStyle(.plain)
            } else {
                footnoteContent
                    .allowsHitTesting(false)
            }
        }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(accessibilityText)
        .accessibilityIdentifier("composer.contextFootnote")
    }

    private var footnoteContent: some View {
        HStack(spacing: 12) {
            HStack(spacing: 4) {
                ringView
                Text(formattedTokens)
                    .font(MochyFont.meta.monospacedDigit())
                    .foregroundStyle(isWarn ? tokens.warnInk : tokens.ink3)
                    .lineLimit(1)
            }

            if let cacheRate {
                HStack(spacing: 4) {
                    MochyHugeicon(.database, size: 12, strokeWidth: 1.75)
                        .foregroundStyle(tokens.ink3)
                    Text("\(Int((cacheRate * 100).rounded()))%")
                        .font(MochyFont.meta.monospacedDigit())
                        .foregroundStyle(tokens.ink3)
                        .lineLimit(1)
                }
            }
        }
        .padding(.horizontal, 6)
        .padding(.vertical, 3)
        .background {
            if reduceTransparency {
                Capsule()
                    .fill(tokens.plateSolid)
            }
        }
    }

    private var ringView: some View {
        ZStack {
            if let share {
                Circle()
                    .stroke(tokens.lineStrong, lineWidth: 1.75)

                Circle()
                    .trim(from: 0, to: CGFloat(share))
                    .stroke(
                        isWarn ? tokens.warn : tokens.ink3,
                        style: StrokeStyle(lineWidth: 1.75, lineCap: .round)
                    )
                    .rotationEffect(.degrees(-90))
                    .animation(reduceMotion ? nil : MochyMotion.layout, value: share)
            } else {
                Circle()
                    .stroke(tokens.ink3, style: StrokeStyle(lineWidth: 1.75, dash: [2, 2]))
            }
        }
        .frame(width: 9.5, height: 9.5)
        .frame(width: 12, height: 12)
        .accessibilityHidden(true)
    }
}

// MARK: - Formatters & Rotating Verbs

enum DockStatusFormatter {
    static let waitingPhrases: [String] = [
        "梳理思路",
        "整理上下文",
        "推敲细节",
        "组织回答",
        "检查逻辑",
        "综合分析",
        "整理要点",
        "逐步推演",
        "理解问题",
        "分析关键条件",
        "考虑不同方案",
        "补充细节",
        "细化处理步骤",
        "梳理关联信息",
        "斟酌表达",
        "归纳重点",
        "完善回答",
        "整理结论",
        "思考下一步",
        "陷入长考",
        "手撕代码",
        "雷霆大思考",
    ]

    static func formatTokens(_ count: Int64) -> String {
        let n = max(0, count)
        if n < 1000 { return "\(n)" }
        if n < 1_000_000 {
            let k = Double(n) / 1000.0
            if k < 100 { return "\(stripTrailingZero(String(format: "%.1f", k)))k" }
            return "\(Int(k.rounded()))k"
        }
        let m = Double(n) / 1_000_000.0
        return "\(stripTrailingZero(String(format: "%.1f", m)))M"
    }

    static func formatElapsed(_ interval: TimeInterval) -> String {
        let totalSeconds = max(0, Int(interval))
        let minutes = totalSeconds / 60
        let seconds = totalSeconds % 60
        if minutes < 60 {
            return "\(minutes):\(String(format: "%02d", seconds))"
        }
        let hours = minutes / 60
        let remMinutes = minutes % 60
        return "\(hours):\(String(format: "%02d", remMinutes)):\(String(format: "%02d", seconds))"
    }

    private static func stripTrailingZero(_ formatted: String) -> String {
        formatted.hasSuffix(".0") ? String(formatted.dropLast(2)) : formatted
    }
}
