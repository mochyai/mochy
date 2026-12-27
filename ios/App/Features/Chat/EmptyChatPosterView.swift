import MochyCore
import SwiftUI

/// Authentic Mochy empty conversation poster matching `EmptyGreeting.vue` & `EmptyWatermark.vue` (`T-01`, `T-02`):
/// - Keyboard-invariant via `.ignoresSafeArea(.keyboard)` so headline & watermark stay frozen when keyboard opens.
/// - Responsive `32–44pt / 500` display headline with `-0.025em` tracking and `size + 8pt` line height at viewport upper third.
/// - Giant `-12°` tilted `MochyEmptyWatermarkView` (`230–340pt`, `0.65` stroke) tucked `40pt` under the composer's trailing edge.
struct EmptyChatPosterView: View {
    let mode: ResponderMode
    var composerHeight: CGFloat = 112
    var isLoadingHistory: Bool = false

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyAdaptiveMetrics) private var adaptiveMetrics
    @Environment(\.layoutDirection) private var layoutDirection
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var headline: String {
        switch mode {
        case .agent: "有什么想完成的？"
        case .chat: "和当前模型聊聊"
        }
    }

    private var subtitle: String {
        switch mode {
        case .agent: "直接开始，需要时再调整能力。"
        case .chat: "只对话，不调用工具。"
        }
    }

    var body: some View {
        Group {
            if isLoadingHistory {
                ProgressView()
                    .tint(tokens.ink3)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .accessibilityLabel("正在加载会话历史")
            } else {
                GeometryReader { proxy in
                    let fullWidth = proxy.size.width
                    let fullHeight = proxy.size.height
                    let localFrame = proxy.frame(in: .global)
                    let isShortHeight = fullHeight < 540
                    let horizontalFold = adaptiveMetrics.resolveHorizontalFoldBand(
                        paneLeftInWindow: Double(localFrame.minX),
                        paneRightInWindow: Double(localFrame.maxX),
                        paneTopInWindow: Double(localFrame.minY),
                        paneBottomInWindow: Double(localFrame.maxY)
                    )
                    let isTabletop = adaptiveMetrics.isTabletopLandscapePose || horizontalFold != nil
                    let headerClear: CGFloat = isShortHeight ? 56 : 82
                    let upperBandHeight = resolvedUpperBandHeight(
                        fullHeight: fullHeight,
                        headerClear: headerClear,
                        isShortHeight: isShortHeight,
                        horizontalFold: horizontalFold
                    )
                    let horizontalPad = horizontalPadding(for: fullWidth)
                    let horizontalClear = adaptiveMetrics.resolveVerticalHingeAvoidanceInsets(
                        paneStartInWindow: Double(localFrame.minX),
                        paneEndInWindow: Double(localFrame.maxX),
                        includeDivision: true,
                        includeZeroWidthDivision: true,
                        isRTL: layoutDirection == .rightToLeft,
                        basePad: Double(horizontalPad)
                    )
                    let titleSize = MochyFont.displayPosterSize(forWidth: fullWidth)
                    let titleTracking = -0.025 * titleSize
                    let markSize = watermarkSize(for: proxy.size, isShortHeight: isShortHeight, isTabletop: isTabletop)
                    let trailingOutset: CGFloat = adaptiveMetrics.isRegularShell
                        ? max(0, (fullWidth - 1488) / 2) - 36
                        : -28
                    // Tucked 40pt behind the raised composer top edge (`composerHeight - 40 - markSize / 10`).
                    let watermarkBottomOffset = isShortHeight
                        ? max(0, composerHeight - 48 - markSize / 8)
                        : max(0, composerHeight - 40 - markSize / 10)

                    ZStack(alignment: .bottomTrailing) {
                        MochyEmptyWatermarkView(mode: mode, size: markSize)
                            .offset(x: -trailingOutset, y: -watermarkBottomOffset)

                        VStack(alignment: .leading, spacing: 0) {
                            Spacer(minLength: headerClear)

                            VStack(alignment: .leading, spacing: isShortHeight ? 6 : 12) {
                                Text(headline)
                                    .font(MochyFont.displayPoster(forWidth: fullWidth))
                                    .tracking(titleTracking)
                                    .lineSpacing(max(0, MochyFont.displayPosterLineHeight(forWidth: fullWidth) - titleSize * 1.24))
                                    .foregroundStyle(tokens.ink)
                                    .lineLimit(2)
                                    .minimumScaleFactor(0.75)
                                    .fixedSize(horizontal: false, vertical: true)

                                Text(subtitle)
                                    .font(MochyFont.custom(size: isShortHeight ? 14 : 16, weight: .regular))
                                    .lineSpacing(isShortHeight ? 2 : 4)
                                    .foregroundStyle(tokens.ink2)
                                    .fixedSize(horizontal: false, vertical: true)
                            }
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .padding(.leading, CGFloat(horizontalClear.start))
                            .padding(.trailing, CGFloat(horizontalClear.end))
                            .frame(
                                minHeight: isTabletop ? 0 : upperBandHeight,
                                maxHeight: horizontalFold != nil ? upperBandHeight : nil,
                                alignment: isTabletop ? .top : .center
                            )

                            Spacer(minLength: 0)
                        }
                        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .clipped()
                }
                .ignoresSafeArea(.keyboard)
                .allowsHitTesting(false)
                .transition(reduceMotion ? .identity : .opacity)
            }
        }
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("chat.emptyState")
    }

    private func horizontalPadding(for width: CGFloat) -> CGFloat {
        if width <= 480 { return 24 }
        if !adaptiveMetrics.isRegularShell { return 32 }
        return max(32, (width - 1488) / 2 + 40)
    }

    private func resolvedUpperBandHeight(
        fullHeight: CGFloat,
        headerClear: CGFloat,
        isShortHeight: Bool,
        horizontalFold: AdaptiveRect?
    ) -> CGFloat {
        if let horizontalFold {
            return max(64, CGFloat(horizontalFold.y) - headerClear - 16)
        }
        if isShortHeight {
            return max(72, min(fullHeight * 0.34, fullHeight - headerClear - composerHeight - 16))
        }
        return max(120, fullHeight / 3.0)
    }

    private func watermarkSize(for containerSize: CGSize, isShortHeight: Bool, isTabletop: Bool) -> CGFloat {
        let base = MochyEmptyWatermarkView.dynamicSize(for: containerSize)
        if isShortHeight || isTabletop {
            return min(base, max(120, containerSize.height * 0.32))
        }
        return base
    }
}

/// Giant tilted line-art watermark matching `EmptyWatermark.vue`:
/// exact `0.65` viewBox stroke width, `-12°` tilt, hidden under Increased Contrast,
/// and `min(clamp(230, 50% w, 340), 40% h)` dynamic sizing.
private struct MochyEmptyWatermarkView: View {
    let mode: ResponderMode
    let size: CGFloat

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.colorSchemeContrast) private var contrast

    static func dynamicSize(for containerSize: CGSize) -> CGFloat {
        let widthClamped = min(340, max(230, containerSize.width * 0.5))
        return min(widthClamped, max(120, containerSize.height * 0.4))
    }

    var body: some View {
        if contrast != .increased {
            Group {
                switch mode {
                case .agent:
                    AgentSymbolView(size: size, state: .rest, absoluteStrokeWidth: 0.65)
                case .chat:
                    MochyConversationIcon(size: size, filled: false, absoluteStrokeWidth: 0.65)
                }
            }
            .foregroundStyle(tokens.watermark)
            .rotationEffect(.degrees(-12))
            .allowsHitTesting(false)
            .accessibilityHidden(true)
        }
    }
}
