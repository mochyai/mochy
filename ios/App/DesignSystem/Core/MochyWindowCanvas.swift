import SwiftUI

/// Uniform distant-light window canvas shared across every pane (`mobile-design-system.md`).
/// Legacy three-beam radial gradients were retired in favor of a flat `tokens.canvas` backdrop.
public struct MochyWindowCanvas: View {
    @Environment(\.mochyTokens) private var tokens

    public init() {}

    public var body: some View {
        tokens.canvas
            .allowsHitTesting(false)
            .accessibilityHidden(true)
    }
}
