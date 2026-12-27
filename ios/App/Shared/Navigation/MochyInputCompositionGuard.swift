import UIKit

/// Checks whether the active UIKit first responder currently holds uncommitted IME marked text
/// (such as CJK composition) so global hardware keyboard shortcuts do not interrupt composition.
@MainActor
enum MochyInputCompositionGuard {
    static var isFirstResponderComposing: Bool {
        for scene in UIApplication.shared.connectedScenes {
            guard let windowScene = scene as? UIWindowScene,
                  windowScene.activationState == .foregroundActive else {
                continue
            }
            let orderedWindows = windowScene.windows.sorted { lhs, rhs in
                lhs.isKeyWindow && !rhs.isKeyWindow
            }
            for window in orderedWindows {
                if let textInput = findFirstResponder(in: window) as? (any UITextInput) {
                    return textInput.markedTextRange != nil
                }
            }
        }
        return false
    }

    private static func findFirstResponder(in view: UIView) -> UIResponder? {
        if view.isFirstResponder { return view }
        for subview in view.subviews {
            if let found = findFirstResponder(in: subview) {
                return found
            }
        }
        return nil
    }
}
