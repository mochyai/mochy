import ActivityKit
import MochyCore
import SwiftUI
import WidgetKit

struct MochyRunLiveActivity: Widget {
    private static func activeTokens() -> MochyTokens {
        let theme = PreferencesStore.loadSharedThemeSnapshot()
        return MochySharedTheme.tokens(for: theme.preset, isDark: true, lightStyle: theme.lightStyle)
    }

    var body: some WidgetConfiguration {
        ActivityConfiguration(for: MochyRunActivityAttributes.self) { context in
            let tokens = Self.activeTokens()
            LockScreenBannerView(
                attributes: context.attributes,
                state: context.state,
                tokens: tokens
            )
            .environment(\.mochyTokens, tokens)
            .widgetURL(Self.deepLinkURL(for: context.attributes.branchId))
            .activityBackgroundTint(tokens.canvas)
            .activitySystemActionForegroundColor(tokens.ink)
        } dynamicIsland: { context in
            let tokens = Self.activeTokens()
            let style = MochyRunPhaseStyle.forPhase(context.state.phase, tokens: tokens)
            let summaryA11y = context.state.accessibilitySummary(
                fallbackTitle: context.attributes.title,
                style: style
            )

            return DynamicIsland {
                DynamicIslandExpandedRegion(.leading) {
                    AgentBadgeView(symbolSize: 22, containerSize: 36, style: style, tokens: tokens)
                        .padding(.leading, 4)
                        .accessibilityHidden(true)
                }

                DynamicIslandExpandedRegion(.trailing) {
                    HStack(spacing: 6) {
                        if style.isActiveRun {
                            LiveTimerText(interval: context.state.liveTimerInterval, showsHours: true, color: tokens.ink2)
                        }
                        PhaseStatusChip(style: style)
                    }
                    .padding(.trailing, 4)
                    .accessibilityElement(children: .combine)
                }

                DynamicIslandExpandedRegion(.bottom) {
                    expandedBottom(
                        attributes: context.attributes,
                        state: context.state,
                        style: style,
                        tokens: tokens
                    )
                    .padding(.horizontal, 6)
                    .padding(.bottom, 4)
                    .accessibilityElement(children: .combine)
                    .accessibilityLabel(summaryA11y)
                }
            } compactLeading: {
                AgentSymbolView(size: 16, state: style.visualState, paused: true)
                    .foregroundStyle(style.tint)
                    .environment(\.mochyTokens, tokens)
                    .padding(.leading, 2)
                    .accessibilityLabel("Mochy，\(style.statusChip)")
            } compactTrailing: {
                compactTrailing(state: context.state, style: style, tokens: tokens)
            } minimal: {
                AgentSymbolView(size: 15, state: style.visualState, paused: true)
                    .foregroundStyle(style.tint)
                    .environment(\.mochyTokens, tokens)
                    .accessibilityLabel("Mochy，\(style.statusChip)")
            }
            .widgetURL(Self.deepLinkURL(for: context.attributes.branchId))
            .keylineTint(style.tint)
        }
    }

    @ViewBuilder
    private func compactTrailing(
        state: MochyRunActivityState,
        style: MochyRunPhaseStyle,
        tokens: MochyTokens
    ) -> some View {
        if style.isActiveRun {
            LiveTimerText(interval: state.liveTimerInterval, showsHours: false, color: tokens.inkSoft)
                .minimumScaleFactor(0.85)
                .frame(maxWidth: 48, alignment: .trailing)
        } else {
            Text(style.compactBadge)
                .font(MochyFont.labelSm)
                .foregroundStyle(style.chipInk)
                .lineLimit(1)
                .minimumScaleFactor(0.75)
                .padding(.horizontal, 6)
                .padding(.vertical, 2)
                .background(style.tint.opacity(0.20), in: Capsule())
                .accessibilityLabel(style.statusChip)
        }
    }

    @ViewBuilder
    private func expandedBottom(
        attributes: MochyRunActivityAttributes,
        state: MochyRunActivityState,
        style: MochyRunPhaseStyle,
        tokens: MochyTokens
    ) -> some View {
        VStack(alignment: .leading, spacing: 5) {
            Text(state.displayTitle(fallback: attributes.title))
                .font(MochyFont.bodyMedium)
                .foregroundStyle(tokens.ink)
                .lineLimit(1)

            if state.phase == .runningTool, let tool = state.trimmedToolName {
                let friendly = MochyToolLabelFormatter.displayName(for: tool)
                HStack(spacing: 6) {
                    ToolPillView(toolName: friendly, tokens: tokens)
                    let trimmed = state.statusText.trimmingCharacters(in: .whitespacesAndNewlines)
                    if !trimmed.isEmpty, trimmed != "正在使用 \(tool)", trimmed != friendly {
                        Text(trimmed)
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.ink2)
                            .lineLimit(1)
                    }
                }
            } else {
                Text(state.resolvedSubtitle(using: style))
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink2)
                    .lineLimit(2)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private static func deepLinkURL(for branchId: String) -> URL? {
        var components = URLComponents()
        components.scheme = "mochy"
        components.host = "branch"
        components.path = "/\(branchId)"
        return components.url
    }
}

// MARK: - Lock Screen & StandBy Banner

private struct LockScreenBannerView: View {
    let attributes: MochyRunActivityAttributes
    let state: MochyRunActivityState
    let tokens: MochyTokens

    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    var body: some View {
        let style = MochyRunPhaseStyle.forPhase(state.phase, tokens: tokens)

        HStack(alignment: .center, spacing: 12) {
            AgentBadgeView(symbolSize: 28, containerSize: 44, style: style, tokens: tokens)

            VStack(alignment: .leading, spacing: 5) {
                HStack(alignment: .center, spacing: 8) {
                    Text(state.displayTitle(fallback: attributes.title))
                        .font(MochyFont.bodyMedium)
                        .foregroundStyle(tokens.ink)
                        .lineLimit(1)

                    Spacer(minLength: 4)

                    if style.isActiveRun {
                        LiveTimerText(interval: state.liveTimerInterval, showsHours: true, color: tokens.ink2)
                    } else {
                        PhaseStatusChip(style: style)
                    }
                }

                statusRow(style: style)
            }
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 14)
        .background {
            if reduceTransparency {
                tokens.plateSolid
            } else {
                ZStack {
                    LinearGradient(
                        colors: [tokens.plateSolid, tokens.canvas],
                        startPoint: .topLeading,
                        endPoint: .bottomTrailing
                    )
                    // 135° subtle top-left specular sheen matching Mochy dark charcoal lighting.
                    LinearGradient(
                        stops: [
                            .init(color: .white.opacity(tokens.specStart * 0.55), location: 0.0),
                            .init(color: .white.opacity(tokens.specMid * 0.45), location: 0.28),
                            .init(color: .clear, location: 0.62)
                        ],
                        startPoint: .topLeading,
                        endPoint: .bottomTrailing
                    )
                }
            }
        }
        .accessibilityElement(children: .combine)
        .accessibilityLabel(state.accessibilitySummary(fallbackTitle: attributes.title, style: style))
    }

    @ViewBuilder
    private func statusRow(style: MochyRunPhaseStyle) -> some View {
        if state.phase == .runningTool, let tool = state.trimmedToolName {
            HStack(spacing: 6) {
                statusDot(color: style.tint, glow: style.glow, size: 6)
                Text("执行工具")
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink2)
                    .lineLimit(1)
                ToolPillView(toolName: MochyToolLabelFormatter.displayName(for: tool), tokens: tokens)
            }
        } else {
            HStack(alignment: .center, spacing: 6) {
                statusDot(color: style.tint, glow: style.glow, size: 6)
                Text(state.resolvedSubtitle(using: style))
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink2)
                    .lineLimit(2)
                if !style.isActiveRun, let elapsed = state.formattedElapsedDuration {
                    Spacer(minLength: 4)
                    Text(elapsed)
                        .font(MochyFont.metaMono)
                        .tracking(0.22)
                        .foregroundStyle(tokens.ink3)
                        .lineLimit(1)
                }
            }
        }
    }
}

// MARK: - Shared Micro-Components

private struct AgentBadgeView: View {
    let symbolSize: CGFloat
    let containerSize: CGFloat
    let style: MochyRunPhaseStyle
    let tokens: MochyTokens

    var body: some View {
        let rim = LinearGradient(
            colors: [style.tint.opacity(0.44), style.tint.opacity(0.11)],
            startPoint: .topLeading,
            endPoint: .bottomTrailing
        )
        ZStack {
            Circle().fill(style.tint.opacity(0.15))
            Circle().strokeBorder(rim, lineWidth: 0.75)
            AgentSymbolView(size: symbolSize, state: style.visualState, paused: true)
                .foregroundStyle(style.tint)
                .environment(\.mochyTokens, tokens)
        }
        .frame(width: containerSize, height: containerSize)
    }
}

private struct LiveTimerText: View {
    let interval: ClosedRange<Date>
    let showsHours: Bool
    let color: Color

    var body: some View {
        Text(timerInterval: interval, countsDown: false, showsHours: showsHours)
            .font(MochyFont.metaMono)
            .tracking(0.22)
            .foregroundStyle(color)
            .multilineTextAlignment(.trailing)
            .lineLimit(1)
    }
}

private struct PhaseStatusChip: View {
    let style: MochyRunPhaseStyle
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    var body: some View {
        HStack(spacing: 4) {
            statusDot(color: style.tint, glow: style.glow, size: 5)
            Text(style.statusChip)
                .font(MochyFont.labelSm)
                .foregroundStyle(style.chipInk)
                .lineLimit(1)
        }
        .padding(.horizontal, 7)
        .padding(.vertical, 3)
        .background(style.tint.opacity(reduceTransparency ? 0.26 : 0.16), in: Capsule())
        .overlay {
            Capsule().strokeBorder(style.tint.opacity(reduceTransparency ? 0.55 : 0.28), lineWidth: 0.5)
        }
    }
}

private struct ToolPillView: View {
    let toolName: String
    let tokens: MochyTokens
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    var body: some View {
        HStack(spacing: 4) {
            MochyHugeicon(.settings2, size: 10, strokeWidth: 1.6)
                .foregroundStyle(tokens.lampRun)
            Text(toolName)
                .font(MochyFont.metaMono)
                .foregroundStyle(tokens.inkSoft)
                .lineLimit(1)
        }
        .padding(.horizontal, 7)
        .padding(.vertical, 2.5)
        .background(reduceTransparency ? tokens.raisedSolid : tokens.fill2, in: Capsule())
        .overlay {
            Capsule().strokeBorder(tokens.lineStrong, lineWidth: reduceTransparency ? 0.75 : 0.5)
        }
    }
}

private func statusDot(color: Color, glow: Color?, size: CGFloat) -> some View {
    Circle()
        .fill(color)
        .frame(width: size, height: size)
        .shadow(color: glow ?? .clear, radius: glow == nil ? 0 : 3)
}
