import SwiftUI

/// Bottom-of-transcript route preview matching `DraftRouteHint.vue` (`T-27`):
/// - Trailing `bubbleUser` waiting-dots pill (`10pt × 12pt`, `12pt/4pt` tail, `pop` from bottom-trailing).
/// - `80ms`-delayed `12pt tokens.ink3` route hint label underneath (`translateY 6pt -> 0`).
/// - Supports `checking` height-holding state (keeps dots open while hiding stale text during model switch)
///   and `handingOff` morph exit (text sinks `+6pt` and fades out behind the expanding user bubble).
/// - Keeps original `init(hintText:)` 100% backwards-compatible.
struct DraftRouteHintView: View {
    let hintText: String
    var checking: Bool = false
    var handingOff: Bool = false

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var pillAppeared = false
    @State private var labelAppeared = false

    private var userPillShape: UnevenRoundedRectangle {
        UnevenRoundedRectangle(
            topLeadingRadius: 12,
            bottomLeadingRadius: 12,
            bottomTrailingRadius: 4,
            topTrailingRadius: 12,
            style: .continuous
        )
    }

    var body: some View {
        let showPill = (pillAppeared || reduceMotion) && !handingOff
        let showLabel = (labelAppeared || reduceMotion) && !checking && !handingOff && !hintText.isEmpty

        VStack(alignment: .trailing, spacing: 4) {
            StreamWaitingDotsView()
                .padding(.horizontal, 12)
                .padding(.vertical, 10)
                .background(tokens.bubbleUser, in: userPillShape)
                .mochyElevation(.bubble)
                .scaleEffect(showPill ? 1.0 : 0.4, anchor: .bottomTrailing)
                .opacity(showPill ? 1.0 : 0.0)

            Text(hintText.isEmpty ? " " : hintText)
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink3)
                .multilineTextAlignment(.trailing)
                .padding(.trailing, 4)
                .offset(y: handingOff ? 6 : (showLabel ? 0 : 6))
                .opacity(showLabel ? 1.0 : 0.0)
                .zIndex(-1)
        }
        .frame(maxWidth: .infinity, alignment: .trailing)
        .padding(.leading, 44)
        .animation(reduceMotion ? nil : MochyMotion.fade, value: handingOff)
        .animation(reduceMotion ? nil : MochyMotion.fade, value: checking)
        .onAppear {
            guard !reduceMotion else {
                pillAppeared = true
                labelAppeared = true
                return
            }
            withAnimation(MochyMotion.pop) {
                pillAppeared = true
            }
            Task { @MainActor in
                do {
                    try await Task.sleep(for: .milliseconds(80))
                } catch {
                    return
                }
                withAnimation(MochyMotion.layout) {
                    labelAppeared = true
                }
            }
        }
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("chat.draftRouteHint")
    }
}
