import SwiftUI
import UIKit
import os

/// Re-enables UIKit's interactive swipe-back gesture on views that hide the navigation bar
/// via a single per-`UINavigationController` registry, preserving the true original
/// delegate/enabled state once and coordinating left-edge pans with inner horizontal scroll views.
public struct InteractivePopGestureEnabler: UIViewControllerRepresentable {
    public let isEnabled: Bool

    public init(isEnabled: Bool = true) {
        self.isEnabled = isEnabled
    }

    public func makeUIViewController(context: Context) -> EnablerController {
        let controller = EnablerController()
        controller.isPopEnabled = isEnabled
        return controller
    }

    public func updateUIViewController(_ uiViewController: EnablerController, context: Context) {
        uiViewController.isPopEnabled = isEnabled
        uiViewController.applyPopGestureState()
    }

    public static func dismantleUIViewController(_ uiViewController: EnablerController, coordinator: ()) {
        uiViewController.detachFromCurrentNavigationController()
    }

    public final class EnablerController: UIViewController {
        fileprivate var isPopEnabled: Bool = true
        private nonisolated let registrationID: UInt64 = PopGestureRegistry.nextID()
        private weak var attachedNavigationController: UINavigationController?

        deinit {
            let id = registrationID
            if Thread.isMainThread {
                MainActor.assumeIsolated {
                    PopGestureRegistry.unregisterAll(id: id)
                }
            } else {
                Task { @MainActor in
                    PopGestureRegistry.unregisterAll(id: id)
                }
            }
        }

        override public func didMove(toParent parent: UIViewController?) {
            super.didMove(toParent: parent)
            applyPopGestureState()
        }

        override public func viewWillAppear(_ animated: Bool) {
            super.viewWillAppear(animated)
            applyPopGestureState()
        }

        override public func willMove(toParent parent: UIViewController?) {
            super.willMove(toParent: parent)
            if parent == nil {
                detachFromCurrentNavigationController()
            }
        }

        private func owningNavigationChild(in nav: UINavigationController) -> UIViewController? {
            var cursor: UIViewController? = self
            while let current = cursor {
                if current.parent === nav {
                    return current
                }
                cursor = current.parent
            }
            return nil
        }

        fileprivate func applyPopGestureState() {
            guard let nav = navigationController,
                  let hostingVC = owningNavigationChild(in: nav) else {
                return
            }
            if let attachedNavigationController, attachedNavigationController !== nav {
                PopGestureRegistry.unregister(id: registrationID, from: attachedNavigationController)
            }
            attachedNavigationController = nav
            PopGestureRegistry.register(
                id: registrationID,
                hostingVC: hostingVC,
                isEnabled: isPopEnabled,
                on: nav
            )
        }

        fileprivate func detachFromCurrentNavigationController() {
            guard let nav = attachedNavigationController else { return }
            PopGestureRegistry.unregister(id: registrationID, from: nav)
            attachedNavigationController = nil
        }
    }
}

@MainActor
private enum PopGestureRegistry {
    private nonisolated static let idCounter = OSAllocatedUnfairLock<UInt64>(initialState: 0)
    private static let entries = NSMapTable<UINavigationController, PopGestureRegistryEntry>.weakToStrongObjects()

    nonisolated static func nextID() -> UInt64 {
        idCounter.withLock { value in
            value &+= 1
            return value
        }
    }

    static func register(
        id: UInt64,
        hostingVC: UIViewController,
        isEnabled: Bool,
        on nav: UINavigationController
    ) {
        guard let recognizer = nav.interactivePopGestureRecognizer else { return }
        let entry: PopGestureRegistryEntry
        if let existing = entries.object(forKey: nav) {
            entry = existing
        } else {
            entry = PopGestureRegistryEntry(navigationController: nav, recognizer: recognizer)
            entries.setObject(entry, forKey: nav)
        }
        entry.register(id: id, hostingVC: hostingVC, isEnabled: isEnabled)
    }

    static func unregister(id: UInt64, from nav: UINavigationController) {
        guard let entry = entries.object(forKey: nav) else { return }
        entry.unregister(id: id)
        if entry.isEmpty {
            entries.removeObject(forKey: nav)
        }
    }

    static func unregisterAll(id: UInt64) {
        guard let navs = entries.keyEnumerator().allObjects as? [UINavigationController] else {
            return
        }
        for nav in navs {
            unregister(id: id, from: nav)
        }
    }
}

@MainActor
private final class PopGestureRegistryEntry: NSObject, UIGestureRecognizerDelegate {
    private static let edgeActivationWidth: CGFloat = 28

    private struct HostingState {
        weak var hostingVC: UIViewController?
        var isEnabled: Bool
    }

    private weak var navigationController: UINavigationController?
    private weak var originalDelegate: (any UIGestureRecognizerDelegate)?
    private let originalIsEnabled: Bool
    private var states: [UInt64: HostingState] = [:]

    var isEmpty: Bool { states.isEmpty }

    init(navigationController: UINavigationController, recognizer: UIGestureRecognizer) {
        self.navigationController = navigationController
        self.originalDelegate = recognizer.delegate
        self.originalIsEnabled = recognizer.isEnabled
        super.init()
    }

    func register(id: UInt64, hostingVC: UIViewController, isEnabled: Bool) {
        states[id] = HostingState(hostingVC: hostingVC, isEnabled: isEnabled)
        syncRecognizer()
    }

    func unregister(id: UInt64) {
        states.removeValue(forKey: id)
        syncRecognizer()
    }

    private func pruneDeadEntries() {
        states = states.filter { $0.value.hostingVC != nil }
    }

    private func effectiveState(for controller: UIViewController) -> Bool? {
        let matching = states.values.filter { $0.hostingVC === controller }
        guard !matching.isEmpty else { return nil }
        return matching.allSatisfy(\.isEnabled)
    }

    private func syncRecognizer() {
        pruneDeadEntries()
        guard let nav = navigationController,
              let recognizer = nav.interactivePopGestureRecognizer else {
            return
        }
        if states.isEmpty {
            recognizer.delegate = originalDelegate
            recognizer.isEnabled = originalIsEnabled
            return
        }
        recognizer.delegate = self
        recognizer.isEnabled = true
    }

    func gestureRecognizerShouldBegin(_ gestureRecognizer: UIGestureRecognizer) -> Bool {
        guard let nav = navigationController,
              nav.viewControllers.count > 1,
              nav.transitionCoordinator == nil,
              let top = nav.topViewController else {
            return false
        }
        guard let enabled = effectiveState(for: top) else {
            return originalDelegate?.gestureRecognizerShouldBegin?(gestureRecognizer) ?? true
        }
        return enabled
    }

    func gestureRecognizer(
        _ gestureRecognizer: UIGestureRecognizer,
        shouldBeRequiredToFailBy otherGestureRecognizer: UIGestureRecognizer
    ) -> Bool {
        guard let nav = navigationController,
              gestureRecognizer === nav.interactivePopGestureRecognizer,
              nav.viewControllers.count > 1,
              let top = nav.topViewController,
              effectiveState(for: top) != false,
              let pan = otherGestureRecognizer as? UIPanGestureRecognizer,
              let scrollView = pan.view as? UIScrollView else {
            return false
        }
        let scrollsHorizontally = scrollView.alwaysBounceHorizontal
            || scrollView.contentSize.width > scrollView.bounds.width + 1
        guard scrollsHorizontally else {
            return false
        }
        guard gestureRecognizer.location(in: nav.view).x <= Self.edgeActivationWidth else {
            return false
        }
        let atLeadingEdge = scrollView.contentOffset.x <= -scrollView.adjustedContentInset.left + 1
        let isDraggingRightward = pan.velocity(in: scrollView).x > 0
            || pan.translation(in: scrollView).x > 0
        return atLeadingEdge && isDraggingRightward
    }

    func gestureRecognizer(
        _ gestureRecognizer: UIGestureRecognizer,
        shouldRecognizeSimultaneouslyWith otherGestureRecognizer: UIGestureRecognizer
    ) -> Bool {
        false
    }
}
