import SwiftUI
import UIKit

/// True `StickToBottom` UIScrollView bridge (`useStickToBottom.ts`):
/// - Attaches to the enclosing `UIScrollView` without hijacking its delegate.
/// - Only real upward pan drag detaches (`userScrolledUp = true`); re-attaches within `reattachSlack`.
/// - Follows streaming `contentSize` growth and docked keyboard height deltas directly.
struct StickToBottomScrollBridge: UIViewRepresentable {
    let controller: StickToBottomController
    let nearBottomThreshold: CGFloat
    let continuityStore: WorkspaceContinuityStore?
    let continuityKey: ContinuityBranchKey
    @Binding var isNearBottom: Bool
    @Binding var userScrolledUp: Bool
    let onReattachBottom: () -> Void
    var onUserScroll: (() -> Void)? = nil

    func makeCoordinator() -> Coordinator {
        controller.nearBottomThreshold = nearBottomThreshold
        return Coordinator(
            controller: controller,
            continuityStore: continuityStore,
            continuityKey: continuityKey,
            isNearBottom: $isNearBottom,
            userScrolledUp: $userScrolledUp,
            onReattachBottom: onReattachBottom,
            onUserScroll: onUserScroll
        )
    }

    func makeUIView(context: Context) -> ScrollBridgeIntrospectAnchorView {
        controller.nearBottomThreshold = nearBottomThreshold
        let view = ScrollBridgeIntrospectAnchorView()
        view.isHidden = true
        view.isUserInteractionEnabled = false
        view.onAttach = { [weak coordinator = context.coordinator] scrollView in
            coordinator?.attach(to: scrollView)
        }
        return view
    }

    func updateUIView(_ uiView: ScrollBridgeIntrospectAnchorView, context: Context) {
        let thresholdChanged = abs(controller.nearBottomThreshold - nearBottomThreshold) > 0.5
        controller.nearBottomThreshold = nearBottomThreshold
        context.coordinator.continuityStore = continuityStore
        context.coordinator.continuityKey = continuityKey
        context.coordinator.syncBindings(
            isNearBottom: $isNearBottom,
            userScrolledUp: $userScrolledUp,
            onReattachBottom: onReattachBottom,
            onUserScroll: onUserScroll
        )
        if let sv = uiView.findEnclosingScrollView() {
            context.coordinator.attach(to: sv)
            if thresholdChanged {
                context.coordinator.scheduleReevaluateCurrentPosition()
            }
        }
    }

    static func dismantleUIView(_ uiView: ScrollBridgeIntrospectAnchorView, coordinator: Coordinator) {
        coordinator.persistSnapshotIfValid()
        coordinator.detachObservers()
    }

    @MainActor
    final class Coordinator: NSObject {
        let controller: StickToBottomController
        weak var continuityStore: WorkspaceContinuityStore?
        var continuityKey: ContinuityBranchKey
        var isNearBottom: Binding<Bool>
        var userScrolledUp: Binding<Bool>
        var onReattachBottom: () -> Void
        var onUserScroll: (() -> Void)?

        private weak var observedScrollView: UIScrollView?
        private var kvoObservations: [NSKeyValueObservation] = []
        private var notificationObservers: [any NSObjectProtocol] = []
        private var lastPanOffsetY: CGFloat?
        private var didNotifyUserScrollForPan = false
        private var lastContentHeight: CGFloat = 0
        private var lastViewportHeight: CGFloat = 0
        private var lastViewportWidth: CGFloat = 0
        private let keyboardTracker = StickToBottomKeyboardTracker()
        private var currentIsNearBottom: Bool
        private var currentUserScrolledUp: Bool
        private var pendingNearBottomValue: Bool?
        private var pendingUserScrolledUpValue: Bool?
        private var pendingReattachCallback = false
        private var pendingUserScrollCallback = false
        private var bindingFlushTask: Task<Void, Never>?

        init(
            controller: StickToBottomController, continuityStore: WorkspaceContinuityStore?,
            continuityKey: ContinuityBranchKey, isNearBottom: Binding<Bool>, userScrolledUp: Binding<Bool>,
            onReattachBottom: @escaping () -> Void, onUserScroll: (() -> Void)?
        ) {
            self.controller = controller; self.continuityStore = continuityStore; self.continuityKey = continuityKey
            self.isNearBottom = isNearBottom; self.userScrolledUp = userScrolledUp
            self.onReattachBottom = onReattachBottom; self.onUserScroll = onUserScroll
            self.currentIsNearBottom = isNearBottom.wrappedValue; self.currentUserScrolledUp = userScrolledUp.wrappedValue
        }

        func syncBindings(
            isNearBottom: Binding<Bool>, userScrolledUp: Binding<Bool>,
            onReattachBottom: @escaping () -> Void, onUserScroll: (() -> Void)?
        ) {
            self.isNearBottom = isNearBottom; self.userScrolledUp = userScrolledUp
            self.onReattachBottom = onReattachBottom; self.onUserScroll = onUserScroll
            if pendingNearBottomValue == nil { currentIsNearBottom = isNearBottom.wrappedValue }
            if pendingUserScrolledUpValue == nil { currentUserScrolledUp = userScrolledUp.wrappedValue }
        }

        func attach(to scrollView: UIScrollView) {
            guard observedScrollView !== scrollView else { return }
            detachObservers()
            observedScrollView = scrollView
            controller.scrollView = scrollView
            lastContentHeight = scrollView.contentSize.height
            lastViewportHeight = scrollView.bounds.height - scrollView.adjustedContentInset.bottom
            lastViewportWidth = scrollView.bounds.width
            keyboardTracker.reset()
            didNotifyUserScrollForPan = false

            scrollView.panGestureRecognizer.addTarget(self, action: #selector(handlePan(_:)))
            controller.applyPendingRestoreIfPossible(to: scrollView)
            kvoObservations = [
                scrollView.observe(\.contentOffset, options: [.new]) { [weak self] _, _ in
                    Self.runOnMain { guard let self, let sv = self.observedScrollView else { return }; self.evaluatePosition(sv) }
                },
                scrollView.observe(\.contentSize, options: [.new]) { [weak self] _, _ in
                    Self.runOnMain { guard let self, let sv = self.observedScrollView else { return }; self.handleContentSizeChange(sv) }
                },
                scrollView.observe(\.bounds, options: [.new]) { [weak self] _, _ in
                    Self.runOnMain { guard let self, let sv = self.observedScrollView else { return }; self.handleBoundsChange(sv) }
                },
                scrollView.observe(\.adjustedContentInset, options: [.new]) { [weak self] _, _ in
                    Self.runOnMain { guard let self, let sv = self.observedScrollView else { return }; self.handleBoundsChange(sv) }
                },
            ]

            let center = NotificationCenter.default
            notificationObservers = [
                center.addObserver(
                    forName: UIResponder.keyboardWillChangeFrameNotification,
                    object: nil,
                    queue: .main
                ) { [weak self] notification in
                    let userInfo = notification.userInfo
                    guard let endRect = (userInfo?[UIResponder.keyboardFrameEndUserInfoKey] as? NSValue)?.cgRectValue else {
                        return
                    }
                    let duration = (userInfo?[UIResponder.keyboardAnimationDurationUserInfoKey] as? NSNumber)?.doubleValue ?? 0.25
                    let rawCurve = (userInfo?[UIResponder.keyboardAnimationCurveUserInfoKey] as? NSNumber)?.uintValue ?? 7
                    MainActor.assumeIsolated {
                        self?.handleKeyboardFrame(endRect: endRect, duration: duration, rawCurve: rawCurve)
                    }
                },
                center.addObserver(
                    forName: UIApplication.didEnterBackgroundNotification,
                    object: nil,
                    queue: .main
                ) { [weak self] _ in
                    MainActor.assumeIsolated { self?.keyboardTracker.markNeedsRebaseline() }
                },
            ]
        }

        func detachObservers() {
            bindingFlushTask?.cancel()
            bindingFlushTask = nil
            controller.cancelAnimatingToBottom()
            controller.cancelRestore()
            for obs in kvoObservations { obs.invalidate() }
            kvoObservations.removeAll()
            let center = NotificationCenter.default
            for observer in notificationObservers {
                center.removeObserver(observer)
            }
            notificationObservers.removeAll()
            observedScrollView?.panGestureRecognizer.removeTarget(self, action: #selector(handlePan(_:)))
            observedScrollView = nil
            keyboardTracker.reset()
            didNotifyUserScrollForPan = false
        }

        nonisolated private static func runOnMain(_ body: @MainActor @Sendable @escaping () -> Void) {
            if Thread.isMainThread {
                MainActor.assumeIsolated(body)
            } else {
                Task { @MainActor in body() }
            }
        }

        private func handleContentSizeChange(_ sv: UIScrollView) {
            let newHeight = sv.contentSize.height
            let delta = newHeight - lastContentHeight
            lastContentHeight = newHeight
            if controller.pendingRestoreSnapshot != nil {
                controller.applyPendingRestoreIfPossible(to: sv)
                evaluatePosition(sv)
                return
            }
            guard delta > 0.5,
                  !currentUserScrolledUp,
                  !sv.isDragging,
                  !sv.isDecelerating,
                  !controller.isAnimatingToBottom else {
                evaluatePosition(sv)
                return
            }
            // Advance strictly by pixel overflow so long replies never jump back to the top.
            let maxY = controller.maxOffsetY(for: sv)
            let nextY = min(maxY, max(sv.contentOffset.y, sv.contentOffset.y + delta))
            if abs(nextY - sv.contentOffset.y) > 0.5 {
                sv.setContentOffset(CGPoint(x: sv.contentOffset.x, y: nextY), animated: false)
            }
            evaluatePosition(sv)
        }

        private func handleBoundsChange(_ sv: UIScrollView) {
            let newViewportHeight = sv.bounds.height - sv.adjustedContentInset.bottom
            let newViewportWidth = sv.bounds.width
            let widthChanged = lastViewportWidth > 0 && abs(newViewportWidth - lastViewportWidth) > 1
            lastViewportWidth = newViewportWidth

            let shrink = lastViewportHeight - newViewportHeight
            let preShrinkDistance = max(0, sv.contentSize.height - (sv.contentOffset.y + lastViewportHeight))
            lastViewportHeight = newViewportHeight

            if widthChanged,
               currentUserScrolledUp,
               controller.pendingRestoreSnapshot == nil,
               !sv.isDragging,
               !sv.isDecelerating,
               !controller.isAnimatingToBottom,
               let snap = continuityStore?.scrollSnapshot(for: continuityKey),
               snap.userScrolledUp {
                controller.beginRestore(snap)
                return
            }

            let unabsorbedShrink = keyboardTracker.unabsorbedViewportShrink(for: shrink)
            let shouldFollow = !currentUserScrolledUp || preShrinkDistance <= controller.reattachSlack
            guard unabsorbedShrink > 0.5,
                  shouldFollow,
                  !sv.isDragging,
                  !sv.isDecelerating,
                  !controller.isAnimatingToBottom else {
                evaluatePosition(sv)
                return
            }
            let maxY = controller.maxOffsetY(for: sv)
            let nextY = min(maxY, max(sv.contentOffset.y, sv.contentOffset.y + unabsorbedShrink))
            if abs(nextY - sv.contentOffset.y) > 0.5 {
                sv.setContentOffset(CGPoint(x: sv.contentOffset.x, y: nextY), animated: false)
            }
            evaluatePosition(sv)
        }

        private func handleKeyboardFrame(endRect: CGRect, duration: Double, rawCurve: UInt) {
            guard let sv = observedScrollView else { return }
            keyboardTracker.handleKeyboardFrame(
                in: sv,
                endRect: endRect,
                duration: duration,
                rawCurve: rawCurve,
                controller: controller,
                userScrolledUp: currentUserScrolledUp
            )
        }

        @objc private func handlePan(_ pan: UIPanGestureRecognizer) {
            guard let sv = observedScrollView else { return }
            switch pan.state {
            case .began:
                controller.cancelAnimatingToBottom()
                controller.cancelRestore()
                lastPanOffsetY = sv.contentOffset.y
                didNotifyUserScrollForPan = false
            case .changed:
                let currentY = sv.contentOffset.y
                let translationY = pan.translation(in: sv).y
                let shouldDetach = translationY > 6
                    || (lastPanOffsetY.map { currentY < $0 - 4 } == true
                        && controller.distanceFromBottom() > controller.reattachSlack)
                // Finger dragging downward (positive translationY) scrolls content UP toward older history -> detach!
                if shouldDetach {
                    if !currentUserScrolledUp {
                        currentUserScrolledUp = true
                        pendingUserScrolledUpValue = true
                        scheduleBindingFlush()
                    }
                    notifyUserScrollOnce()
                } else if abs(translationY) > 6 {
                    notifyUserScrollOnce()
                }
                lastPanOffsetY = currentY
                evaluatePosition(sv)
            case .ended, .cancelled, .failed:
                lastPanOffsetY = nil
                didNotifyUserScrollForPan = false
                evaluatePosition(sv)
            default:
                break
            }
        }

        private func notifyUserScrollOnce() {
            guard !didNotifyUserScrollForPan else { return }
            didNotifyUserScrollForPan = true
            pendingUserScrollCallback = true
            scheduleBindingFlush()
        }

        func scheduleReevaluateCurrentPosition() {
            Task { @MainActor [weak self] in
                guard let self, let sv = self.observedScrollView else { return }
                self.evaluatePosition(sv)
            }
        }

        func persistSnapshotIfValid() {
            guard let sv = observedScrollView,
                  controller.pendingRestoreSnapshot == nil,
                  let metrics = controller.captureScrollMetrics(from: sv) else { return }
            continuityStore?.updateScrollSnapshot(for: continuityKey) { snap in
                snap.isNearBottom = currentIsNearBottom
                snap.userScrolledUp = currentUserScrolledUp
                snap.wasPinnedToBottom = !currentUserScrolledUp
                snap.anchorMessageId = metrics.anchorMessageId
                snap.anchorOffsetFromTop = metrics.anchorOffsetFromTop
                snap.distanceFromBottom = metrics.distanceFromBottom
                snap.contentOffsetY = metrics.contentOffsetY
                snap.scrollRatio = metrics.scrollRatio
                snap.hasValidOffset = true
            }
        }

        private func evaluatePosition(_ sv: UIScrollView) {
            let visibleBottom = sv.contentOffset.y + sv.bounds.height - sv.adjustedContentInset.bottom
            let distance = max(0, sv.contentSize.height - visibleBottom)
            let near = distance <= controller.nearBottomThreshold

            if currentIsNearBottom != near {
                currentIsNearBottom = near
                pendingNearBottomValue = near
                scheduleBindingFlush()
            }

            // Re-attach ONLY if user actively scrolled/decelerated down into `reattachSlack` (48pt).
            if currentUserScrolledUp,
               (sv.isDragging || sv.isDecelerating),
               distance <= controller.reattachSlack {
                currentUserScrolledUp = false
                pendingUserScrolledUpValue = false
                pendingReattachCallback = true
                scheduleBindingFlush()
            }

            persistSnapshotIfValid()
        }

        private func scheduleBindingFlush() {
            guard bindingFlushTask == nil else { return }
            bindingFlushTask = Task { @MainActor [weak self] in
                guard let self else { return }
                self.bindingFlushTask = nil
                if let nextNear = self.pendingNearBottomValue {
                    self.pendingNearBottomValue = nil
                    if self.isNearBottom.wrappedValue != nextNear {
                        self.isNearBottom.wrappedValue = nextNear
                    }
                }
                if let nextScrolled = self.pendingUserScrolledUpValue {
                    self.pendingUserScrolledUpValue = nil
                    if self.userScrolledUp.wrappedValue != nextScrolled {
                        self.userScrolledUp.wrappedValue = nextScrolled
                    }
                }
                if self.pendingReattachCallback {
                    self.pendingReattachCallback = false
                    self.onReattachBottom()
                }
                if self.pendingUserScrollCallback {
                    self.pendingUserScrollCallback = false
                    self.onUserScroll?()
                }
            }
        }
    }
}
