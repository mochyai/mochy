import MochyCore
import SwiftUI

/// Mode-switch glass burst overlay (`0.7 -> 1.0 -> 1.2 -> 3.8` over 400ms) and width-capping
/// layout helper for `ComposerResponderPillView` (`T-35`).
struct ResponderModeBurstOverlayView: View {
    let target: ResponderMode
    let phase: CGFloat

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    var body: some View {
        let p = phase
        let scale: CGFloat
        let sharpOpacity: Double
        let softOpacity: Double
        let glassOpacity: Double

        if reduceMotion {
            scale = 1.0
            sharpOpacity = Double(1.0 - p)
            softOpacity = 0
            glassOpacity = Double((1.0 - p) * 0.55)
        } else if p < 0.22 {
            let u = p / 0.22
            scale = 0.7 + 0.3 * u
            sharpOpacity = Double(0.4 + 0.6 * u)
            softOpacity = 0
            glassOpacity = 0.62
        } else if p < 0.48 {
            let u = (p - 0.22) / 0.26
            scale = 1.0 + 0.2 * u
            sharpOpacity = Double(1.0 - 0.3 * u)
            softOpacity = Double(0.35 * u)
            glassOpacity = Double(0.62 - 0.14 * u)
        } else {
            let u = (p - 0.48) / 0.52
            scale = 1.2 + 2.6 * u
            sharpOpacity = Double(max(0, 0.7 * (1.0 - u * 1.4)))
            softOpacity = Double(max(0, 0.55 * (1.0 - u)))
            glassOpacity = Double(max(0, 0.48 * (1.0 - u)))
        }

        return Capsule()
            .fill(reduceTransparency ? tokens.raisedSolid : tokens.raisedSolid.opacity(glassOpacity * 0.85))
            .overlay {
                ZStack {
                    modeIcon(size: 16)
                        .foregroundStyle(tokens.ink2)
                        .scaleEffect(scale)
                        .opacity(sharpOpacity)

                    if softOpacity > 0.01 {
                        modeIcon(size: 16)
                            .foregroundStyle(tokens.ink2)
                            .blur(radius: 3)
                            .scaleEffect(scale * 1.06)
                            .opacity(softOpacity)
                    }
                }
            }
            .allowsHitTesting(false)
    }

    @ViewBuilder
    private func modeIcon(size: CGFloat) -> some View {
        if target == .agent {
            AgentSymbolView(size: size, state: .rest)
        } else {
            MochyConversationIcon(size: size - 1)
        }
    }
}

/// Caps a child's horizontal proposal at `maxWidth` while hugging smaller intrinsic widths.
struct MaxWidthHugLayout: Layout {
    let maxWidth: CGFloat

    func sizeThatFits(
        proposal: ProposedViewSize,
        subviews: Subviews,
        cache: inout ()
    ) -> CGSize {
        guard let subview = subviews.first else { return .zero }
        let cappedWidth = proposal.width.map { min($0, maxWidth) } ?? maxWidth
        return subview.sizeThatFits(ProposedViewSize(width: cappedWidth, height: proposal.height))
    }

    func placeSubviews(
        in bounds: CGRect,
        proposal: ProposedViewSize,
        subviews: Subviews,
        cache: inout ()
    ) {
        guard let subview = subviews.first else { return }
        subview.place(
            at: bounds.origin,
            proposal: ProposedViewSize(width: bounds.width, height: bounds.height)
        )
    }
}
