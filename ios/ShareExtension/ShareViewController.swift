import SwiftUI
import UIKit

private enum ShareCancelError: Error {
    case userCancelled
}

@objc(ShareViewController)
final class ShareViewController: UIViewController {
    private let controller = ShareExtensionController()
    private var loadTask: Task<Void, Never>?

    override func viewDidLoad() {
        super.viewDidLoad()

        let rootView = ShareExtensionRootView(
            controller: controller,
            onCancel: { [weak self] in
                self?.handleCancel()
            },
            onSubmit: { [weak self] autoSend in
                self?.handleSubmit(autoSend: autoSend)
            }
        )

        let hostingController = UIHostingController(rootView: rootView)
        addChild(hostingController)
        hostingController.view.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(hostingController.view)
        NSLayoutConstraint.activate([
            hostingController.view.topAnchor.constraint(equalTo: view.topAnchor),
            hostingController.view.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            hostingController.view.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            hostingController.view.bottomAnchor.constraint(equalTo: view.bottomAnchor),
        ])
        hostingController.didMove(toParent: self)

        let items = (extensionContext?.inputItems ?? []).compactMap { $0 as? NSExtensionItem }
        loadTask = Task { [weak self] in
            guard let self else { return }
            await self.controller.load(extensionItems: items)
        }
    }

    override func viewDidDisappear(_ animated: Bool) {
        super.viewDidDisappear(animated)
        loadTask?.cancel()
    }

    private func handleCancel() {
        loadTask?.cancel()
        extensionContext?.cancelRequest(withError: ShareCancelError.userCancelled)
    }

    private func handleSubmit(autoSend: Bool) {
        guard let handoffURL = controller.prepareHandoffURL(autoSend: autoSend) else { return }
        openContainingApp(url: handoffURL) { [weak self] _ in
            // Even if the host app denies immediate foreground switch, the item is safely
            // queued in the App Group store and will be consumed next time Mochy opens.
            self?.extensionContext?.completeRequest(returningItems: nil)
        }
    }

    private func openContainingApp(url: URL, completion: @escaping @MainActor (Bool) -> Void) {
        var current: UIResponder? = self
        while let responder = current {
            if let application = responder as? UIApplication {
                application.open(url, options: [:]) { success in
                    Task { @MainActor in
                        completion(success)
                    }
                }
                return
            }
            current = responder.next
        }

        if let extensionContext {
            extensionContext.open(url) { success in
                Task { @MainActor in
                    completion(success)
                }
            }
        } else {
            completion(false)
        }
    }
}
