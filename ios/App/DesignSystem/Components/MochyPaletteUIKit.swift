import SwiftUI
import UIKit

public extension MochyTokens {
    /// UIKit bridge for the window canvas token, keeping `UIColor(...)` inside `DesignSystem/`.
    var uiCanvas: UIColor { UIColor(canvas) }
}
