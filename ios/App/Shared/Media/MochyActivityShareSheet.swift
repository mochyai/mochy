import os
import SwiftUI
import UIKit

/// Popover-safe `UIActivityViewController` bridge for iPhone, iPad, and foldable regular layouts.
///
/// Wraps a thin UIKit presenter host inside a SwiftUI view so completion, cancellation, error,
/// and external iPad popover dismissal all invoke `onComplete` once and dismiss the outer `.sheet`.
/// Callers own cleanup of any temporary export files inside `onComplete`.
struct MochyActivityShareSheet: View {
    let items: [Any]
    var onComplete: ((Bool) -> Void)? = nil

    @Environment(\.dismiss) private var dismiss

    var body: some View {
        ActivityShareSheetRepresentable(items: items) { completed in
            onComplete?(completed)
            dismiss()
        }
        .ignoresSafeArea()
    }

    static func configurePopover(
        for controller: UIActivityViewController,
        sourceView: UIView,
        sourceRect: CGRect? = nil,
        permittedArrowDirections: UIPopoverArrowDirection = []
    ) {
        guard let popover = controller.popoverPresentationController else { return }
        popover.sourceView = sourceView
        popover.sourceRect = sourceRect ?? CGRect(
            x: sourceView.bounds.midX,
            y: sourceView.bounds.midY,
            width: 1,
            height: 1
        )
        popover.permittedArrowDirections = permittedArrowDirections
    }
}

private struct ActivityShareSheetRepresentable: UIViewControllerRepresentable {
    let items: [Any]
    let onFinish: (Bool) -> Void

    func makeUIViewController(context: Context) -> ActivitySharePresenterController {
        ActivitySharePresenterController(items: items, onFinish: onFinish)
    }

    func updateUIViewController(_ uiViewController: ActivitySharePresenterController, context: Context) {
        uiViewController.onFinish = onFinish
    }
}

@MainActor
private final class ActivitySharePresenterController: UIViewController, UIPopoverPresentationControllerDelegate {
    private static let logger = Logger(subsystem: "ai.mochy.ios", category: "ActivitySharePresenter")

    private let items: [Any]
    var onFinish: (Bool) -> Void
    private var didPresent = false
    private var didFinish = false
    private weak var presentedActivity: UIActivityViewController?

    init(items: [Any], onFinish: @escaping (Bool) -> Void) {
        self.items = items
        self.onFinish = onFinish
        super.init(nibName: nil, bundle: nil)
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .clear
    }

    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        presentActivityIfNeeded()
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        guard let activity = presentedActivity else { return }
        MochyActivityShareSheet.configurePopover(for: activity, sourceView: view)
    }

    func presentationControllerDidDismiss(_ presentationController: UIPresentationController) {
        finish(completed: false)
    }

    private func presentActivityIfNeeded() {
        guard !didPresent, presentedViewController == nil, view.window != nil else { return }
        didPresent = true

        let activity = UIActivityViewController(activityItems: items, applicationActivities: nil)
        MochyActivityShareSheet.configurePopover(for: activity, sourceView: view)
        activity.popoverPresentationController?.delegate = self
        activity.presentationController?.delegate = self
        activity.completionWithItemsHandler = { [weak self] _, completed, _, activityError in
            if let activityError {
                Self.logger.debug("Activity share finished with error: \(activityError.localizedDescription, privacy: .public)")
            }
            let succeeded = completed && activityError == nil
            Task { @MainActor [weak self] in
                self?.finish(completed: succeeded)
            }
        }
        presentedActivity = activity
        present(activity, animated: true)
    }

    private func finish(completed: Bool) {
        guard !didFinish else { return }
        didFinish = true
        presentedActivity = nil
        onFinish(completed)
    }
}
