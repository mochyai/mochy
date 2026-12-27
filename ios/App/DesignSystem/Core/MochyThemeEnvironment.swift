import Foundation
import MochyCore
import SwiftUI

/// Pure theme token helper for shared surfaces such as the Live Activity widget extension.
public enum MochySharedTheme {
    public static func tokens(
        for preset: MochyAccentPresetID,
        isDark: Bool = true,
        lightStyle: MochyLightStyle = .clear
    ) -> MochyTokens {
        MochyTokens.derive(preset: preset, isDark: isDark, lightStyle: lightStyle)
    }
}

public enum MochyMotion {
    /// Matches web/docs/motion.md SPRINGS: pop (300ms, 0.78), layout (260ms, 1.0), fade (160ms, 1.0), stream (92ms, 1.0).
    public static let pop = Animation.spring(response: 0.30, dampingFraction: 0.78)
    public static let layout = Animation.spring(response: 0.26, dampingFraction: 1.0)
    public static let fade = Animation.spring(response: 0.16, dampingFraction: 1.0)
    public static let stream = Animation.spring(response: 0.092, dampingFraction: 1.0)

    /// Distance threshold (pt) beyond which critically-damped layout motion stretches its response.
    public static let layoutReach: CGFloat = 80

    /// Distance-scaled layout spring matching `layoutSpring(distance)` in `web/src/shared/motion/tokens.ts`.
    public static func layout(distance: CGFloat, viewportHeight: CGFloat? = nil) -> Animation {
        let clamped = min(abs(distance), viewportHeight ?? .infinity)
        let stretch = sqrt(max(1.0, Double(clamped / layoutReach)))
        return .spring(response: 0.26 * stretch, dampingFraction: 1.0)
    }
}

private struct MochyTokensKey: EnvironmentKey {
    static let defaultValue = MochyTokens.derive(preset: .violet, isDark: false)
}

public extension EnvironmentValues {
    var mochyTokens: MochyTokens {
        get { self[MochyTokensKey.self] }
        set { self[MochyTokensKey.self] = newValue }
    }
}

private struct MochyPromotedQuietInkModifier: ViewModifier {
    @Environment(\.mochyTokens) private var tokens

    func body(content: Content) -> some View {
        content.environment(\.mochyTokens, tokens.withPromotedQuietInk())
    }
}

public extension View {
    /// Promotes `tokens.ink3` to `tokens.ink2` within tinted surfaces (message bubbles, selected rows,
    /// pinned decks, usage tables) so metadata maintains >= 4.5:1 contrast.
    func mochyPromotedQuietInk() -> some View {
        modifier(MochyPromotedQuietInkModifier())
    }
}
