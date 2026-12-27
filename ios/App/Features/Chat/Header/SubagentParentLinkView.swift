import MochyCore
import SwiftUI

/// Floating 44pt Liquid Glass island allowing a subagent conversation to jump back to its parent.
/// Collapses to a 44×44pt circle on phones (< 600pt) and expands to a labeled capsule on iPad (>= 600pt),
/// matching `SubagentParentLink.vue`.
struct SubagentParentLinkView: View {
    let label: String
    let isWideViewport: Bool
    let onTap: () -> Void

    @Environment(\.mochyTokens) private var tokens

    private var displayLabel: String {
        let trimmed = label.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? "父会话" : trimmed
    }

    var body: some View {
        Button(action: onTap) {
            if isWideViewport {
                HStack(spacing: 8) {
                    MochyHugeicon(.arrowLeft, size: 16)
                    Text(displayLabel)
                        .font(MochyFont.captionMedium)
                        .lineLimit(1)
                        .truncationMode(.tail)
                }
                .foregroundStyle(tokens.ink2)
                .padding(.horizontal, 14)
                .frame(minWidth: 44, maxWidth: 256, minHeight: 44, maxHeight: 44)
                .contentShape(Capsule())
            } else {
                MochyHugeicon(.arrowLeft, size: 16)
                    .foregroundStyle(tokens.ink2)
                    .frame(width: 44, height: 44)
                    .contentShape(Circle())
            }
        }
        .buttonStyle(.plain)
        .modifier(IslandShapeModifier(isCircle: !isWideViewport, isActive: false))
        .accessibilityLabel("返回父会话：\(displayLabel)")
        .accessibilityIdentifier("chat.subagentParentLink")
    }
}

/// Shared Liquid Glass surface helper for header islands (circle vs capsule, idle vs active).
struct IslandShapeModifier: ViewModifier {
    let isCircle: Bool
    let isActive: Bool

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    func body(content: Content) -> some View {
        let role: MochyGlassSurfaceRole = isActive ? .islandActive : .island
        if isCircle {
            content
                .background {
                    if isActive && !reduceTransparency {
                        Circle().fill(tokens.islandActive)
                    }
                }
                .mochyGlassSurface(role, in: Circle(), interactive: true)
                .mochyCapsuleSpecularRim(style: .island)
        } else {
            content
                .background {
                    if isActive && !reduceTransparency {
                        Capsule().fill(tokens.islandActive)
                    }
                }
                .mochyGlassSurface(role, in: Capsule(), interactive: true)
                .mochyCapsuleSpecularRim(style: .island)
        }
    }
}
