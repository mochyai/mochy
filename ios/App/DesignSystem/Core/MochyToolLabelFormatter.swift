import Foundation
import MochyCore
import SwiftUI

/// Friendly localized display labels for raw Agent tool names, shared between
/// the main app and `MochyLiveActivity` so Lock Screen / Dynamic Island pills
/// match in-chat tool cards (`toolCallFriendly.ts`).
public enum MochyToolLabelFormatter {
    public static func displayName(for rawToolName: String) -> String {
        MochyToolNameCatalog.displayName(for: rawToolName)
    }
}

/// Visual tokens and copy for each `MochyRunActivityState.Phase` shared between Live Activity and UI previews.
public struct MochyRunPhaseStyle: Sendable {
    public let visualState: AgentVisualState
    public let isActiveRun: Bool
    public let tint: Color
    public let chipInk: Color
    public let glow: Color?
    public let compactBadge: String
    public let statusChip: String
    public let fallbackSubtitle: String

    public static func forPhase(_ phase: MochyRunActivityState.Phase, tokens: MochyTokens) -> MochyRunPhaseStyle {
        switch phase {
        case .thinking:
            MochyRunPhaseStyle(
                visualState: .working, isActiveRun: true, tint: tokens.thinking, chipInk: tokens.thinkingInk,
                glow: tokens.thinking.opacity(0.55), compactBadge: "", statusChip: "思考中", fallbackSubtitle: "正在思考…"
            )
        case .runningTool:
            MochyRunPhaseStyle(
                visualState: .working, isActiveRun: true, tint: tokens.lampRun, chipInk: tokens.lampRun,
                glow: tokens.lampRunGlow, compactBadge: "", statusChip: "工具", fallbackSubtitle: "正在执行工具…"
            )
        case .responding:
            MochyRunPhaseStyle(
                visualState: .working, isActiveRun: true, tint: tokens.lampRun, chipInk: tokens.lampRun,
                glow: tokens.lampRunGlow, compactBadge: "", statusChip: "回复中", fallbackSubtitle: "正在回复…"
            )
        case .waitingQuestion:
            MochyRunPhaseStyle(
                visualState: .waiting, isActiveRun: false, tint: tokens.accent, chipInk: tokens.accentInk,
                glow: nil, compactBadge: "待确认", statusChip: "待你确认", fallbackSubtitle: "等待你的确认"
            )
        case .succeeded:
            MochyRunPhaseStyle(
                visualState: .done, isActiveRun: false, tint: tokens.lampOk, chipInk: tokens.lampOk,
                glow: nil, compactBadge: "完成", statusChip: "已完成", fallbackSubtitle: "轻点查看回复"
            )
        case .failed:
            MochyRunPhaseStyle(
                visualState: .failed, isActiveRun: false, tint: tokens.lampErr, chipInk: tokens.lampErr,
                glow: nil, compactBadge: "失败", statusChip: "失败", fallbackSubtitle: "运行中断，轻点查看"
            )
        case .cancelled:
            MochyRunPhaseStyle(
                visualState: .cancelled, isActiveRun: false, tint: tokens.ink3, chipInk: tokens.ink2,
                glow: nil, compactBadge: "已停", statusChip: "已停止", fallbackSubtitle: "已手动停止"
            )
        }
    }
}

public extension MochyRunActivityState {
    func displayTitle(fallback: String) -> String {
        let candidate = title.isEmpty ? fallback : title
        return candidate.isEmpty ? "对话" : candidate
    }

    var trimmedToolName: String? {
        let name = activeToolName?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        return name.isEmpty ? nil : name
    }

    func resolvedSubtitle(using style: MochyRunPhaseStyle) -> String {
        let trimmed = statusText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return style.fallbackSubtitle }
        switch phase {
        case .succeeded where trimmed == "已完成": return style.fallbackSubtitle
        case .failed where trimmed == "运行失败": return style.fallbackSubtitle
        case .cancelled where trimmed == "已停止": return style.fallbackSubtitle
        default: return trimmed
        }
    }

    func accessibilitySummary(fallbackTitle: String, style: MochyRunPhaseStyle) -> String {
        let heading = displayTitle(fallback: fallbackTitle)
        let detail: String = if phase == .runningTool, let tool = trimmedToolName {
            "正在\(MochyToolLabelFormatter.displayName(for: tool))"
        } else {
            resolvedSubtitle(using: style)
        }
        return "\(heading)，\(style.statusChip)，\(detail)"
    }

    var formattedElapsedDuration: String? {
        let elapsed = Int(updatedAt.timeIntervalSince(startedAt))
        guard elapsed >= 1 else { return nil }
        let h = elapsed / 3600, m = (elapsed % 3600) / 60, s = elapsed % 60
        return h > 0 ? String(format: "%d:%02d:%02d", h, m, s) : String(format: "%d:%02d", m, s)
    }

    /// Bounded 8h timer window (ActivityKit active ceiling) so WidgetKit reserves a
    /// compact intrinsic width instead of sizing for `Date.distantFuture`.
    var liveTimerInterval: ClosedRange<Date> {
        startedAt...startedAt.addingTimeInterval(8 * 60 * 60)
    }
}
