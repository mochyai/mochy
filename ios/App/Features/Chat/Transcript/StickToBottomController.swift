import MochyCore
import UIKit

/// Captured transcript scroll measurements including topmost visible message anchor and
/// viewport-relative offset so widening/reflow never jumps to the top.
struct CapturedScrollMetrics: Sendable {
    let distanceFromBottom: CGFloat
    let contentOffsetY: CGFloat
    let scrollRatio: CGFloat
    let anchorMessageId: String?
    let anchorOffsetFromTop: CGFloat
}

/// Imperative controller paired with `StickToBottomScrollBridge` for bottom-distance
/// measurements, visible-anchor scroll restoration, and explicit scroll-to-bottom animations.
@MainActor
final class StickToBottomController {
    weak var scrollView: UIScrollView?
    var onScrollToAnchor: ((String) -> Void)?
    var reattachSlack: CGFloat = 48
    var nearBottomThreshold: CGFloat = 400
    private(set) var isAnimatingToBottom = false
    private(set) var pendingRestoreSnapshot: ChatScrollContinuitySnapshot?
    private var animatingToBottomToken = 0
    private var restoreSettleTask: Task<Void, Never>?
    private var visibleRowFramesByMessageId: [String: CGRect] = [:]
    private var hasTriggeredAnchorJump = false
    private var hasAppliedAnchorOffset = false

    func updateRowFrame(_ frame: CGRect, forMessageId id: String) {
        guard frame.width > 0, frame.height > 0 else { return }
        visibleRowFramesByMessageId[id] = frame
        if let snapshot = pendingRestoreSnapshot,
           snapshot.userScrolledUp,
           snapshot.anchorMessageId == id,
           let sv = scrollView {
            applyPendingRestoreIfPossible(to: sv)
        }
    }

    func removeRowFrame(forMessageId id: String) {
        visibleRowFramesByMessageId.removeValue(forKey: id)
    }

    func resetRowFrames() {
        visibleRowFramesByMessageId.removeAll()
    }

    func distanceFromBottom() -> CGFloat {
        guard let sv = scrollView else { return 0 }
        let visibleBottom = sv.contentOffset.y + sv.bounds.height - sv.adjustedContentInset.bottom
        return max(0, sv.contentSize.height - visibleBottom)
    }

    func maxOffsetY(for sv: UIScrollView) -> CGFloat {
        max(
            -sv.adjustedContentInset.top,
            sv.contentSize.height - sv.bounds.height + sv.adjustedContentInset.bottom
        )
    }

    func beginRestore(_ snapshot: ChatScrollContinuitySnapshot) {
        restoreSettleTask?.cancel()
        pendingRestoreSnapshot = snapshot
        hasTriggeredAnchorJump = false
        hasAppliedAnchorOffset = false
        if let sv = scrollView {
            applyPendingRestoreIfPossible(to: sv)
        }
        restoreSettleTask = Task { [weak self] in
            do {
                try await Task.sleep(for: .milliseconds(350))
            } catch {
                return
            }
            guard !Task.isCancelled, let self else { return }
            if let snap = self.pendingRestoreSnapshot,
               snap.userScrolledUp,
               !self.hasAppliedAnchorOffset,
               let sv = self.scrollView {
                self.applyFallbackRestore(snap, to: sv)
            }
            self.pendingRestoreSnapshot = nil
            self.restoreSettleTask = nil
        }
    }

    func cancelRestore() {
        restoreSettleTask?.cancel()
        restoreSettleTask = nil
        pendingRestoreSnapshot = nil
        hasTriggeredAnchorJump = false
        hasAppliedAnchorOffset = false
    }

    func applyPendingRestoreIfPossible(to sv: UIScrollView) {
        guard let snapshot = pendingRestoreSnapshot,
              !sv.isDragging,
              !sv.isDecelerating,
              !isAnimatingToBottom,
              sv.bounds.height > 0,
              sv.contentSize.height > 0 else {
            return
        }
        let minY = -sv.adjustedContentInset.top
        let maxY = maxOffsetY(for: sv)
        if !snapshot.userScrolledUp || snapshot.wasPinnedToBottom {
            if abs(maxY - sv.contentOffset.y) > 0.5 {
                sv.setContentOffset(CGPoint(x: sv.contentOffset.x, y: maxY), animated: false)
            }
            hasAppliedAnchorOffset = true
            return
        }

        if let anchorId = snapshot.anchorMessageId {
            if let frame = visibleRowFramesByMessageId[anchorId] {
                let deltaY = frame.minY - snapshot.anchorOffsetFromTop
                let targetY = min(maxY, max(minY, sv.contentOffset.y + deltaY))
                if abs(targetY - sv.contentOffset.y) > 0.5 {
                    sv.setContentOffset(CGPoint(x: sv.contentOffset.x, y: targetY), animated: false)
                }
                hasAppliedAnchorOffset = true
                return
            }
            if !hasTriggeredAnchorJump, let onScrollToAnchor {
                hasTriggeredAnchorJump = true
                onScrollToAnchor(anchorId)
                return
            }
        }

        applyFallbackRestore(snapshot, to: sv)
    }

    private func applyFallbackRestore(_ snapshot: ChatScrollContinuitySnapshot, to sv: UIScrollView) {
        guard !sv.isDragging,
              !sv.isDecelerating,
              !isAnimatingToBottom,
              snapshot.hasValidOffset else {
            return
        }
        let minY = -sv.adjustedContentInset.top
        let maxY = maxOffsetY(for: sv)
        guard maxY > minY + 1 else { return }
        let distTarget = maxY - snapshot.distanceFromBottom
        let clampedRatio = min(1, max(0, snapshot.scrollRatio))
        let ratioTarget = minY + (maxY - minY) * clampedRatio
        // Widening shrinks total content height; when distanceFromBottom would slam into minY
        // while the user was further down the transcript, fall back to proportional scrollRatio.
        let targetY: CGFloat
        if distTarget <= minY + 1 && clampedRatio > 0.02 {
            targetY = min(maxY, max(minY, ratioTarget))
        } else {
            targetY = min(maxY, max(minY, distTarget))
        }
        if abs(targetY - sv.contentOffset.y) > 0.5 {
            sv.setContentOffset(CGPoint(x: sv.contentOffset.x, y: targetY), animated: false)
        }
    }

    func captureScrollMetrics(from sv: UIScrollView) -> CapturedScrollMetrics? {
        guard sv.bounds.height > 0, sv.contentSize.height > 0 else { return nil }
        let visibleBottom = sv.contentOffset.y + sv.bounds.height - sv.adjustedContentInset.bottom
        let distance = max(0, sv.contentSize.height - visibleBottom)
        let minY = -sv.adjustedContentInset.top
        let maxY = maxOffsetY(for: sv)
        let span = maxY - minY
        let ratio = span > 1 ? min(1, max(0, (sv.contentOffset.y - minY) / span)) : 1
        let anchor = resolveVisibleTopAnchor(viewportHeight: sv.bounds.height)
        return CapturedScrollMetrics(
            distanceFromBottom: distance,
            contentOffsetY: sv.contentOffset.y,
            scrollRatio: ratio,
            anchorMessageId: anchor?.id,
            anchorOffsetFromTop: anchor?.offsetFromTop ?? 0
        )
    }

    private func resolveVisibleTopAnchor(viewportHeight: CGFloat) -> (id: String, offsetFromTop: CGFloat)? {
        guard viewportHeight > 0 else { return nil }
        let candidates = visibleRowFramesByMessageId.filter { _, frame in
            frame.maxY > 8 && frame.minY < viewportHeight
        }
        let pool = candidates.isEmpty
            ? visibleRowFramesByMessageId.filter { _, frame in frame.maxY > 0 && frame.minY < viewportHeight }
            : candidates
        guard let best = pool.min(by: { lhs, rhs in
            if abs(lhs.value.minY - rhs.value.minY) > 0.5 {
                return lhs.value.minY < rhs.value.minY
            }
            return lhs.key < rhs.key
        }) else {
            return nil
        }
        return (best.key, best.value.minY)
    }

    func haltDecelerationAndScrollToBottom(animated: Bool) {
        cancelRestore()
        guard let sv = scrollView else { return }
        if sv.isDecelerating {
            sv.setContentOffset(sv.contentOffset, animated: false)
        }
        let targetY = maxOffsetY(for: sv)
        if animated && isAnimatingToBottom && abs(targetY - sv.contentOffset.y) <= 0.5 {
            return
        }
        if animated && abs(targetY - sv.contentOffset.y) > 0.5 {
            animatingToBottomToken &+= 1
            let token = animatingToBottomToken
            isAnimatingToBottom = true
            UIView.animate(
                withDuration: 0.3,
                delay: 0,
                options: [.curveEaseOut, .beginFromCurrentState, .allowUserInteraction],
                animations: {
                    sv.contentOffset = CGPoint(x: sv.contentOffset.x, y: targetY)
                },
                completion: { [weak self] _ in
                    MainActor.assumeIsolated {
                        self?.finishAnimatingToBottom(token: token)
                    }
                }
            )
        } else {
            cancelAnimatingToBottom()
            sv.setContentOffset(CGPoint(x: sv.contentOffset.x, y: targetY), animated: false)
        }
    }

    private func finishAnimatingToBottom(token: Int) {
        guard animatingToBottomToken == token else { return }
        isAnimatingToBottom = false
        // Re-align if streaming output or keyboard changed bottom mid-animation,
        // unless the user started dragging or decelerating.
        guard let sv = scrollView, !sv.isDragging, !sv.isDecelerating else { return }
        let currentMaxY = maxOffsetY(for: sv)
        if currentMaxY - sv.contentOffset.y > 0.5 {
            sv.setContentOffset(CGPoint(x: sv.contentOffset.x, y: currentMaxY), animated: false)
        }
    }

    func cancelAnimatingToBottom() {
        if isAnimatingToBottom,
           let sv = scrollView,
           let currentOrigin = sv.layer.presentation()?.bounds.origin {
            sv.layer.removeAnimation(forKey: "bounds")
            sv.setContentOffset(currentOrigin, animated: false)
        }
        animatingToBottomToken &+= 1
        isAnimatingToBottom = false
    }
}

/// Hidden anchor view locating the enclosing SwiftUI `UIScrollView` for `StickToBottomScrollBridge`.
final class ScrollBridgeIntrospectAnchorView: UIView {
    var onAttach: ((UIScrollView) -> Void)?

    override func didMoveToWindow() {
        super.didMoveToWindow()
        if let sv = findEnclosingScrollView() {
            onAttach?(sv)
        }
    }

    func findEnclosingScrollView() -> UIScrollView? {
        var current: UIView? = superview
        while let view = current {
            if let sv = view as? UIScrollView {
                return sv
            }
            current = view.superview
        }
        return nil
    }
}
