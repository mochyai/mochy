import MochyCore
import SwiftUI

/// Circular 28×28 thinking effort button beside the responder pill (`T-39`, `ThinkingControl.vue`).
/// Anchors a compact `.workspace-popover` glass card (`256pt` wide) above the bulb button.
struct ThinkingControlButton: View {
    @Environment(ResponderStore.self) private var responder
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyAdaptiveMetrics) private var adaptiveMetrics
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency
    @State private var showingPopover = false

    private var isAuto: Bool {
        responder.thinkingLevel == ThinkingRules.auto && !responder.thinkingLadder.isEmpty
    }

    private var isOff: Bool {
        !isAuto && responder.thinkingLevel == ThinkingRules.off
    }

    private var isAtStrongest: Bool {
        let ladder = responder.thinkingLadder
        guard ladder.count > 1, !isAuto, !isOff else { return false }
        return responder.thinkingLevel == ladder.last
    }

    private var bulbMode: MochyThinkingBulbIcon.Mode {
        if isAuto { return .auto }
        if isOff { return .off }
        return .normal
    }

    private var iconColor: Color {
        if isOff { return tokens.ink2 }
        if isAtStrongest { return tokens.thinkingUltraInk }
        return tokens.thinkingInk
    }

    private var backgroundColor: Color {
        if isOff { return tokens.fill1 }
        if isAtStrongest { return tokens.thinkingUltraMid.opacity(0.14) }
        return tokens.thinking.opacity(0.12)
    }

    var body: some View {
        Button {
            tactile.modeToggle()
            showingPopover.toggle()
        } label: {
            MochyThinkingBulbIcon(mode: bulbMode, size: 16)
                .foregroundStyle(iconColor)
                .frame(width: 28, height: 28)
                .background(backgroundColor, in: Circle())
                .animation(reduceMotion ? nil : MochyMotion.fade, value: responder.thinkingLevel)
                .contentShape(Circle().inset(by: -6))
        }
        .buttonStyle(.plain)
        .accessibilityLabel("思考强度：\(responder.thinkingLevel)")
        .accessibilityIdentifier("composer.thinkingButton")
        .popover(isPresented: $showingPopover, attachmentAnchor: .rect(.bounds), arrowEdge: .bottom) {
            ThinkingControlCardView(isInline: false)
                .frame(width: adaptiveMetrics.isRegularShell ? 340 : 256)
                .background(reduceTransparency ? tokens.raisedSolid : tokens.popoverGlass)
                .presentationCompactAdaptation(.popover)
        }
    }
}
