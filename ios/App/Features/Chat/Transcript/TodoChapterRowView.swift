import MochyCore
import SwiftUI

/// Plan HUD row matching `TodoChapterRow.vue` (`T-05`):
/// - `in_progress` breathing `--lamp-run` spinner, `completed` emerald bloom + sweep + `MochyAnimatedCheckIcon`,
///   `blocked` `待你确认`, `failed` `失败`, `aborted` `已中止`, `cancelled`, `Timer` elapsed,
///   `22°` tilted `Footprints` step count, tap to expand/collapse steps, and turn-end pager & retry.
struct TodoChapterRowView: View {
    let chapter: TodoChapterSummary
    let isExpanded: Bool
    var justCompleted: Bool = false
    var branchInfo: BranchSiblingInfo? = nil
    var branchDisabled: Bool = false
    var canRetry: Bool = false
    var onToggle: () -> Void
    var onSwitchBranch: ((String) -> Void)? = nil
    var onRetry: (() -> Void)? = nil

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var spinAngle: Double = 0
    @State private var glowHigh = false
    @State private var sweepProgress: CGFloat = -1

    private var isLocked: Bool { chapter.forceExpanded }

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            triggerButton

            if isExpanded && !chapter.steps.isEmpty {
                VStack(alignment: .leading, spacing: 4) {
                    ForEach(chapter.steps) { step in
                        HStack(alignment: .top, spacing: 6) {
                            stepIcon(step.status)
                                .padding(.top, 2)
                            Text(step.content)
                                .font(MochyFont.caption)
                                .foregroundStyle(step.status == "completed" ? tokens.ink3 : tokens.ink2)
                                .strikethrough(step.status == "cancelled", color: tokens.ink3)
                                .fixedSize(horizontal: false, vertical: true)
                        }
                    }
                }
                .padding(.leading, 22)
                .padding(.vertical, 4)
                .transition(reduceMotion ? .identity : .opacity)
            }

            if (branchInfo?.total ?? 0) > 1 || canRetry {
                turnEndControls
            }
        }
        .padding(.bottom, 4)
        .onAppear { startAnimationsIfNeeded() }
        .onChange(of: chapter.status) { _, _ in startAnimationsIfNeeded() }
        .accessibilityIdentifier("todo.chapter.\(chapter.id)")
    }

    private var triggerButton: some View {
        Button {
            guard !isLocked else { return }
            if reduceMotion { onToggle() }
            else { withAnimation(MochyMotion.layout) { onToggle() } }
        } label: {
            HStack(spacing: 6) {
                statusLeadingIcon

                Text(chapter.title)
                    .font(titleFont)
                    .foregroundStyle(titleColor)
                    .lineLimit(1)
                    .truncationMode(.tail)

                if let badge = abnormalBadge {
                    Text(badge.label)
                        .font(MochyFont.captionMedium)
                        .foregroundStyle(badge.color)
                        .fixedSize()
                }

                elapsedView

                if chapter.stepCount > 0 {
                    HStack(spacing: 2) {
                        MochyHugeicon(.footprints, size: 13, strokeWidth: 0.9)
                            .rotationEffect(.degrees(22))
                            .scaleEffect(0.9)
                        Text("\(chapter.stepCount)")
                            .font(MochyFont.caption)
                            .monospacedDigit()
                    }
                    .foregroundStyle(tokens.ink3)
                    .fixedSize()
                    .transition(reduceMotion ? .identity : .scale(scale: 0.85, anchor: .leading).combined(with: .opacity))
                }

                MochyHugeicon(.chevronRight, size: 14)
                    .foregroundStyle(tokens.ink3)
                    .rotationEffect(.degrees(isExpanded ? 90 : 0))
            }
            .padding(.horizontal, 6)
            .padding(.vertical, 2)
            .background {
                if justCompleted && chapter.status == .completed && !reduceMotion {
                    completionBloomOverlay
                }
            }
            .contentShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
        }
        .buttonStyle(.plain)
        .disabled(isLocked)
    }

    @ViewBuilder
    private var statusLeadingIcon: some View {
        switch chapter.status {
        case .inProgress:
            ZStack {
                Circle()
                    .fill(tokens.lampRunGlow)
                    .frame(width: 14, height: 14)
                    .blur(radius: 4)
                    .opacity(reduceMotion ? 0.6 : (glowHigh ? 1.0 : 0.28))

                MochyHugeicon(.loader2, size: 14)
                    .foregroundStyle(tokens.lampRun)
                    .rotationEffect(.degrees(reduceMotion ? 0 : spinAngle))
            }
            .frame(width: 14, height: 14)
        case .completed:
            MochyAnimatedCheckIcon(size: 14, animate: justCompleted)
                .foregroundStyle(tokens.okInk)
        case .blocked:
            MochyHugeicon(.messageQuestion, size: 14)
                .foregroundStyle(tokens.accentInk)
        case .failed:
            MochyHugeicon(.alertCircle, size: 14)
                .foregroundStyle(tokens.dangerInk)
        case .aborted:
            MochyHugeicon(.square, size: 14)
                .foregroundStyle(tokens.ink3.opacity(0.6))
        case .cancelled:
            MochyHugeicon(.xCircle, size: 14)
                .foregroundStyle(tokens.ink3)
        }
    }

    @ViewBuilder
    private var elapsedView: some View {
        if let start = chapter.startedAt {
            if let end = chapter.finishedAt {
                let text = Self.formatElapsed(max(0, end.timeIntervalSince(start)))
                if !text.isEmpty { elapsedBadge(text) }
            } else {
                TimelineView(.periodic(from: Date(), by: 1.0)) { ctx in
                    elapsedBadge(Self.formatElapsed(max(0, ctx.date.timeIntervalSince(start))))
                }
            }
        }
    }

    private func elapsedBadge(_ text: String) -> some View {
        HStack(spacing: 2) {
            MochyHugeicon(.timer, size: 14)
            Text(text)
                .font(MochyFont.caption)
                .monospacedDigit()
        }
        .foregroundStyle(tokens.ink3)
        .fixedSize()
    }

    private var completionBloomOverlay: some View {
        GeometryReader { geo in
            ZStack {
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .fill(tokens.okSoft)
                    .blur(radius: 4)
                    .opacity(sweepProgress < 1.0 ? 0.85 : 0.0)

                LinearGradient(
                    colors: [tokens.okSoft.opacity(0.001), tokens.ok.opacity(0.28), tokens.okSoft.opacity(0.001)],
                    startPoint: .leading,
                    endPoint: .trailing
                )
                .frame(width: geo.size.width * 0.45)
                .offset(x: sweepProgress * geo.size.width)
            }
            .clipped()
        }
        .allowsHitTesting(false)
    }

    private var turnEndControls: some View {
        HStack(spacing: 8) {
            if let branchInfo, branchInfo.total > 1, let onSwitchBranch {
                AssistantBranchPagerView(
                    siblings: branchInfo,
                    disabled: branchDisabled,
                    onSwitchBranch: onSwitchBranch
                )
            }
            if canRetry, let onRetry {
                Button(action: onRetry) {
                    HStack(spacing: 4) {
                        MochyHugeicon(.rotateCcw, size: 13)
                        Text("重试")
                            .font(MochyFont.caption)
                    }
                    .foregroundStyle(tokens.ink2)
                    .padding(.horizontal, 8)
                    .frame(height: 24)
                    .background(tokens.fill1, in: Capsule())
                }
                .buttonStyle(.plain)
            }
        }
        .padding(.leading, 4)
        .padding(.top, 2)
    }

    @ViewBuilder
    private func stepIcon(_ status: String) -> some View {
        switch status {
        case "completed":
            MochyHugeicon(.check, size: 12).foregroundStyle(tokens.okInk)
        case "in_progress":
            Circle().strokeBorder(tokens.lampRun, lineWidth: 1.5).frame(width: 10, height: 10)
        case "cancelled":
            MochyHugeicon(.xCircle, size: 12).foregroundStyle(tokens.ink3)
        default:
            Circle().strokeBorder(tokens.ink3.opacity(0.55), lineWidth: 1.2).frame(width: 10, height: 10)
        }
    }

    private var titleFont: Font {
        switch chapter.status {
        case .inProgress, .blocked, .failed: MochyFont.captionMedium
        default: MochyFont.caption
        }
    }

    private var titleColor: Color {
        switch chapter.status {
        case .inProgress, .blocked, .failed: tokens.inkSoft
        case .cancelled: tokens.ink3
        default: tokens.ink2
        }
    }

    private var abnormalBadge: (label: String, color: Color)? {
        switch chapter.status {
        case .blocked: ("待你确认", tokens.accentInk)
        case .failed: ("失败", tokens.dangerInk)
        case .aborted: ("已中止", tokens.ink3)
        default: nil
        }
    }

    private func startAnimationsIfNeeded() {
        guard !reduceMotion else { return }
        if chapter.status == .inProgress {
            withAnimation(.linear(duration: 1.0).repeatForever(autoreverses: false)) { spinAngle = 360 }
            withAnimation(.easeInOut(duration: 0.9).repeatForever(autoreverses: true)) { glowHigh = true }
        } else {
            spinAngle = 0
            glowHigh = false
        }
        if justCompleted && chapter.status == .completed {
            sweepProgress = -0.5
            withAnimation(.easeOut(duration: 0.42)) { sweepProgress = 1.2 }
        }
    }

    static func formatElapsed(_ seconds: TimeInterval) -> String {
        let total = max(0, Int(seconds.rounded(.down)))
        if total < 60 { return "\(total)s" }
        return "\(total / 60)m \(total % 60)s"
    }
}
