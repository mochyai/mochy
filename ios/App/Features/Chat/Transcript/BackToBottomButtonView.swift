import SwiftUI

/// Floating back-to-bottom pin matching `BackToBottomButton.vue` (`T-29`, `IOS-NATIVE-R1-03`):
/// - `34×34pt` Liquid Glass circle at rest (`MochyHugeicon(.chevronDown)`).
/// - Morphs into a `45°`-rotated downward teardrop pin (`waiting` accent > `completed` emerald animated check
///   > `count` blue mechanical flip counter `99+` > `idle`), lifting `7pt` when active.
/// - Respects `accessibilityReduceTransparency` via `.mochyGlassSurface` and `accessibilityReduceMotion`.
struct BackToBottomButtonView: View {
    enum PinState: Equatable {
        case idle
        case count(Int)
        case completed
        case waiting
    }

    let unreadCount: Int
    let completed: Bool
    let waiting: Bool
    let action: () -> Void

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var pinState: PinState {
        if waiting { return .waiting }
        if completed { return .completed }
        if unreadCount > 0 { return .count(unreadCount) }
        return .idle
    }

    private var isPin: Bool { pinState != .idle }

    private var accessibilityLabelText: String {
        switch pinState {
        case .waiting: "等待你回应，回到底部"
        case .completed: "已完成，回到底部"
        case .count(let n): "\(n) 个新气泡，回到底部"
        case .idle: "回到底部"
        }
    }

    private var foregroundColor: Color {
        switch pinState {
        case .idle: tokens.ink2
        case .waiting: tokens.accent
        case .completed: tokens.okInk
        case .count: tokens.runInk
        }
    }

    private var semanticWash: Color {
        switch pinState {
        case .idle: .clear
        case .waiting: tokens.accentFill1
        case .completed: tokens.okSoft
        case .count: tokens.runSoft
        }
    }

    private var pinShape: BackToBottomPinShape {
        BackToBottomPinShape(isPin: isPin)
    }

    var body: some View {
        Button(action: action) {
            ZStack {
                pinShape
                    .fill(semanticWash)
                    .frame(width: 34, height: isPin ? 40 : 34)
                    .mochyGlassSurface(.island, in: pinShape, interactive: true)
                    .overlay {
                        pinShape
                            .strokeBorder(tokens.edge, lineWidth: 0.5)
                            .allowsHitTesting(false)
                    }
                    .mochyElevation(.elev1)

                symbolView
                    .foregroundStyle(foregroundColor)
                    .offset(y: isPin ? -3 : 0)
            }
            .padding(.bottom, isPin ? 6 : 0)
            .frame(width: 44, height: 48)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .animation(reduceMotion ? nil : MochyMotion.layout, value: isPin)
        .animation(reduceMotion ? nil : MochyMotion.fade, value: pinState)
        .accessibilityLabel(accessibilityLabelText)
        .accessibilityIdentifier("chat.scrollToBottomButton")
    }

    @ViewBuilder
    private var symbolView: some View {
        switch pinState {
        case .waiting:
            MochyHugeicon(.messageQuestion, size: 16)
                .transition(symbolTransition)
        case .completed:
            MochyAnimatedCheckIcon(size: 16, animate: true, strokeWidth: 2.5)
                .transition(symbolTransition)
        case .count(let n):
            ToolCallFlipCountView(
                value: n,
                cap: 99,
                font: MochyFont.captionMedium,
                color: foregroundColor
            )
            .transition(symbolTransition)
        case .idle:
            MochyHugeicon(.chevronDown, size: 16)
                .transition(symbolTransition)
        }
    }

    private var symbolTransition: AnyTransition {
        reduceMotion
            ? .identity
            : .scale(scale: 0.8).combined(with: .opacity)
    }
}

/// Custom insettable pin silhouette that draws a pure `Circle` at rest and bakes the 45°-rotated
/// downward teardrop directly into `path(in:)` when active so Liquid Glass and elevation shadows
/// conform to the exact silhouette without any rotated square backing artifact.
struct BackToBottomPinShape: InsettableShape {
    let isPin: Bool
    var insetAmount: CGFloat = 0

    func inset(by amount: CGFloat) -> BackToBottomPinShape {
        var copy = self
        copy.insetAmount += amount
        return copy
    }

    func path(in rect: CGRect) -> Path {
        guard isPin else {
            return Circle().inset(by: insetAmount).path(in: rect)
        }
        let tipRatio: CGFloat = 4.0 / 17.0
        let heightFactor: CGFloat = 1.0 + (1.0 - tipRatio) * sqrt(2.0) + tipRatio
        let radius = min(rect.width * 0.5, rect.height / heightFactor)
        guard radius > 0 else { return Path() }

        let tipRadius = min(4.0, radius * tipRatio)
        let cx = rect.midX
        let cy = rect.minY + radius
        let square = CGRect(x: cx - radius, y: cy - radius, width: radius * 2, height: radius * 2)
        let basePath = UnevenRoundedRectangle(
            topLeadingRadius: radius,
            bottomLeadingRadius: radius,
            bottomTrailingRadius: tipRadius,
            topTrailingRadius: radius,
            style: .continuous
        )
        .inset(by: insetAmount)
        .path(in: square)

        let transform = CGAffineTransform(translationX: -cx, y: -cy)
            .concatenating(CGAffineTransform(rotationAngle: .pi / 4))
            .concatenating(CGAffineTransform(translationX: cx, y: cy))
        return basePath.applying(transform)
    }
}
