import UIKit

/// Tracks docked keyboard overlap and viewport-shrink absorption for `StickToBottomScrollBridge`
/// across iPhone, iPad resizable windows, floating keyboards, and background re-entry.
@MainActor
final class StickToBottomKeyboardTracker {
    private var lastKeyboardOverlap: CGFloat = 0
    private var pendingKeyboardShrink: CGFloat = 0
    private var needsKeyboardRebaseline = false

    func reset() {
        lastKeyboardOverlap = 0
        pendingKeyboardShrink = 0
        needsKeyboardRebaseline = false
    }

    func markNeedsRebaseline() {
        needsKeyboardRebaseline = true
    }

    /// Absorbs viewport shrinks already compensated by `handleKeyboardFrame` so bounds KVO
    /// never double-adjusts or fights the keyboard animation curve.
    func unabsorbedViewportShrink(for shrink: CGFloat) -> CGFloat {
        if shrink > 0 {
            let absorbed = min(shrink, pendingKeyboardShrink)
            pendingKeyboardShrink -= absorbed
            return shrink - absorbed
        }
        pendingKeyboardShrink = max(0, pendingKeyboardShrink + shrink)
        return 0
    }

    func handleKeyboardFrame(
        in sv: UIScrollView,
        endRect: CGRect,
        duration: Double,
        rawCurve: UInt,
        controller: StickToBottomController,
        userScrolledUp: Bool
    ) {
        guard let window = sv.window,
              let scene = window.windowScene,
              scene.activationState == .foregroundActive,
              !controller.isAnimatingToBottom,
              !sv.isDragging else {
            return
        }

        let windowBounds = window.bounds
        let endInWindow = window.convert(endRect, from: scene.screen.coordinateSpace)
        let isOnScreen = !endInWindow.isEmpty
            && endInWindow.minY < windowBounds.maxY - 1
            && endInWindow.maxY > windowBounds.minY
        let isDockedToBottom = endInWindow.maxY >= windowBounds.maxY - 2
            && endInWindow.width >= windowBounds.width - 2
            && endInWindow.height >= 100

        let newOverlap: CGFloat
        if isOnScreen && isDockedToBottom {
            let hostRectInWindow = sv.superview.map { $0.convert($0.bounds, to: window) }
                ?? sv.convert(sv.bounds, to: window)
            let intersection = hostRectInWindow.intersection(endInWindow)
            newOverlap = intersection.isNull ? 0 : max(0, intersection.height)
        } else {
            newOverlap = 0
        }

        if needsKeyboardRebaseline {
            needsKeyboardRebaseline = false
            lastKeyboardOverlap = newOverlap
            pendingKeyboardShrink = 0
            return
        }

        let heightDelta = newOverlap - lastKeyboardOverlap
        lastKeyboardOverlap = newOverlap
        if heightDelta > 0.5 {
            pendingKeyboardShrink += heightDelta
        } else if heightDelta < -0.5 {
            pendingKeyboardShrink = max(0, pendingKeyboardShrink + heightDelta)
        } else {
            if newOverlap == 0 {
                pendingKeyboardShrink = 0
            }
            return
        }

        let distance = controller.distanceFromBottom()
        guard !userScrolledUp || distance <= controller.reattachSlack else {
            return
        }
        let minY = -sv.adjustedContentInset.top
        let maxY: CGFloat
        if heightDelta > 0 {
            let projectedViewport = max(0, (sv.bounds.height - sv.adjustedContentInset.bottom) - heightDelta)
            maxY = max(minY, sv.contentSize.height - projectedViewport)
        } else {
            maxY = controller.maxOffsetY(for: sv)
        }
        let targetY = min(maxY, max(minY, sv.contentOffset.y + heightDelta))
        guard abs(targetY - sv.contentOffset.y) > 0.5 else { return }
        let options = UIView.AnimationOptions(rawValue: rawCurve << 16).union(.beginFromCurrentState)
        UIView.animate(withDuration: max(0, duration), delay: 0, options: options) {
            sv.contentOffset = CGPoint(x: sv.contentOffset.x, y: targetY)
        }
    }
}
