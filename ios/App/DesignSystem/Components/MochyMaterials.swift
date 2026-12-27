import SwiftUI

/// 135-degree directional specular rim profiles matching workspace-material.css and palette.ts.
public enum MochyRimStyle: Sendable {
    case plate
    case raised
    case popover
    case island
    case thumb
    case notice

    fileprivate func gradient(tokens: MochyTokens) -> LinearGradient {
        let stops: [Gradient.Stop]
        switch self {
        case .plate, .raised, .popover, .island:
            stops = [
                .init(color: .white.opacity(tokens.specStart), location: 0.0),
                .init(color: .white.opacity(tokens.specMid), location: 0.45),
                .init(color: tokens.rimFar, location: 1.0)
            ]
        case .thumb:
            if tokens.isDark {
                stops = [
                    .init(color: .white.opacity(tokens.specStart), location: 0.0),
                    .init(color: .white.opacity(0.045), location: 0.42),
                    .init(color: .white.opacity(0.0), location: 0.76)
                ]
            } else {
                stops = [
                    .init(color: .white.opacity(tokens.specStart), location: 0.0),
                    .init(color: .white.opacity(0.24), location: 0.36),
                    .init(color: .black.opacity(0.03), location: 0.70),
                    .init(color: .black.opacity(0.07), location: 1.0)
                ]
            }
        case .notice:
            if tokens.isDark {
                stops = [
                    .init(color: .white.opacity(0.24), location: 0.0),
                    .init(color: .white.opacity(0.08), location: 0.22),
                    .init(color: .white.opacity(0.0), location: 0.48)
                ]
            } else {
                stops = [
                    .init(color: .white.opacity(0.68), location: 0.0),
                    .init(color: .white.opacity(0.26), location: 0.22),
                    .init(color: .white.opacity(0.0), location: 0.48)
                ]
            }
        }
        return LinearGradient(stops: stops, startPoint: .topLeading, endPoint: .bottomTrailing)
    }
}

private struct MochySpecularRimModifier: ViewModifier {
    let cornerRadius: CGFloat?
    let style: MochyRimStyle
    @Environment(\.mochyTokens) private var tokens

    func body(content: Content) -> some View {
        let gradient = style.gradient(tokens: tokens)
        content.overlay {
            Group {
                if let cornerRadius {
                    RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
                        .strokeBorder(gradient, lineWidth: 1)
                } else {
                    Capsule()
                        .strokeBorder(gradient, lineWidth: 1)
                }
            }
            .allowsHitTesting(false)
        }
    }
}

/// Hueless multi-layer elevation shadows matching palette.ts --elev-* tokens.
public enum MochyElevation: Sendable {
    case elev0
    case card
    case elev1
    case elev2
    case bubble
    case notice
    case elevPeek
    case contact
    case thumb

    /// Cast shadows suppressed by `showShadow == false` (`html.no-shadow`).
    /// Contact shadows, thumb grounding, sunk grooves, and run glows always stay.
    fileprivate var isCastShadow: Bool {
        switch self {
        case .elev0, .card, .elev1, .elev2, .bubble, .notice, .elevPeek: true
        case .contact, .thumb: false
        }
    }
}

private struct MochyElevationModifier: ViewModifier {
    let elevation: MochyElevation
    @Environment(\.mochyTokens) private var tokens

    private var suppressShadow: Bool {
        elevation.isCastShadow && !tokens.showShadow
    }

    private func sh(_ alpha: Double) -> Color {
        tokens.isDark
            ? Color.black.opacity(alpha)
            : OKLCHColor(l: 0.20, c: 0, h: 0, alpha: alpha).swiftUIColor
    }

    private func shBubble(_ alpha: Double) -> Color {
        tokens.isDark
            ? Color.black.opacity(alpha)
            : OKLCHColor(l: 0.30, c: 0, h: 0, alpha: alpha).swiftUIColor
    }

    @ViewBuilder
    func body(content: Content) -> some View {
        if suppressShadow {
            content
        } else {
            switch elevation {
            case .elev0:
                content
                    .shadow(color: sh(tokens.isDark ? 0.22 : 0.07), radius: 1, x: 0, y: 1)
                    .shadow(color: sh(tokens.isDark ? 0.14 : 0.04), radius: 3, x: 0, y: 2)
            case .card:
                content
                    .shadow(color: sh(tokens.isDark ? 0.18 : 0.05), radius: tokens.isDark ? 1.5 : 1, x: 0, y: 1)
                    .shadow(color: sh(tokens.isDark ? 0.18 : 0.05), radius: tokens.isDark ? 7 : 6, x: 0, y: tokens.isDark ? 5 : 4)
            case .elev1:
                content
                    .shadow(color: sh(tokens.isDark ? 0.22 : 0.055), radius: tokens.isDark ? 3 : 2.5, x: 0, y: 2)
                    .shadow(color: sh(tokens.isDark ? 0.28 : 0.065), radius: tokens.isDark ? 18 : 16, x: 0, y: tokens.isDark ? 14 : 12)
                    .shadow(color: sh(tokens.isDark ? 0.22 : 0.045), radius: 28, x: 0, y: 24)
            case .elev2:
                content
                    .shadow(color: sh(tokens.isDark ? 0.25 : 0.065), radius: tokens.isDark ? 4 : 3, x: 0, y: 2)
                    .shadow(color: sh(tokens.isDark ? 0.36 : 0.085), radius: tokens.isDark ? 22 : 18, x: 0, y: tokens.isDark ? 18 : 14)
                    .shadow(color: sh(tokens.isDark ? 0.28 : 0.055), radius: 32, x: 0, y: 28)
            case .bubble:
                content
                    .shadow(color: shBubble(tokens.isDark ? 0.125 : 0.06), radius: 1, x: 0, y: 1)
                    .shadow(color: shBubble(tokens.isDark ? 0.20 : 0.09), radius: tokens.isDark ? 8 : 7, x: 0, y: 4)
            case .notice:
                content
                    .shadow(color: sh(tokens.isDark ? 0.28 : 0.07), radius: tokens.isDark ? 2 : 1, x: 0, y: tokens.isDark ? 2 : 1)
                    .shadow(color: sh(tokens.isDark ? 0.42 : 0.18), radius: tokens.isDark ? 10 : 8, x: 0, y: tokens.isDark ? 8 : 6)
            case .elevPeek:
                // Leftward cast matching `--elev-peek: -12px 0 36px -12px`
                content
                    .shadow(color: sh(tokens.isDark ? 0.50 : 0.10), radius: 18, x: -12, y: 0)
            case .contact:
                content
                    .shadow(color: sh(tokens.isDark ? 0.22 : 0.035), radius: 1, x: 0, y: 1)
            case .thumb:
                content
                    .shadow(color: Color.black.opacity(tokens.isDark ? 0.30 : 0.08), radius: 1, x: 0, y: 1)
            }
        }
    }
}

private struct MochySunkTrackModifier: ViewModifier {
    let cornerRadius: CGFloat
    @Environment(\.mochyTokens) private var tokens

    private var isCapsule: Bool { cornerRadius >= 999 }

    func body(content: Content) -> some View {
        let shadowStyle = tokens.track
            .shadow(.inner(color: .black.opacity(tokens.isDark ? 0.62 : 0.16), radius: 1.5, x: 0.5, y: 1.0))
            .shadow(.inner(color: .white.opacity(tokens.isDark ? 0.10 : 0.88), radius: 0.5, x: -0.5, y: -0.5))
        let bevelColor = tokens.isDark ? tokens.lineStrong : tokens.line

        content
            .background {
                if isCapsule {
                    Capsule().fill(shadowStyle)
                } else {
                    RoundedRectangle(cornerRadius: cornerRadius, style: .continuous).fill(shadowStyle)
                }
            }
            .overlay {
                Group {
                    if isCapsule {
                        Capsule().strokeBorder(bevelColor, lineWidth: 0.5)
                    } else {
                        RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
                            .strokeBorder(bevelColor, lineWidth: 0.5)
                    }
                }
                .allowsHitTesting(false)
            }
    }
}

private struct MochyGlassThumbModifier: ViewModifier {
    let cornerRadius: CGFloat
    let isPressed: Bool
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    private var isCapsule: Bool { cornerRadius >= 999 }

    @ViewBuilder
    func body(content: Content) -> some View {
        let fillColor: Color = reduceTransparency
            ? tokens.raisedSolid
            : (isPressed ? tokens.thumbHover : tokens.thumb)

        if isCapsule {
            content
                .background { Capsule().fill(fillColor) }
                .mochySurfaceContour(in: Capsule(), style: .thumb)
                .mochyElevation(.thumb)
        } else {
            let shape = RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
            content
                .background { shape.fill(fillColor) }
                .mochySurfaceContour(in: shape, style: .thumb)
                .mochyElevation(.thumb)
        }
    }
}

/// Liquid Glass surface role with automatic `accessibilityReduceTransparency` solid fallback.
public enum MochyGlassSurfaceRole: Sendable {
    case island
    case islandActive
    case popover
    case plate

    fileprivate func solidFallback(tokens: MochyTokens) -> Color {
        switch self {
        case .island, .popover: tokens.raisedSolid
        case .islandActive: tokens.islandActiveSolid
        case .plate: tokens.plateSolid
        }
    }
}

private struct MochyGlassSurfaceModifier<S: InsettableShape>: ViewModifier {
    let role: MochyGlassSurfaceRole
    let shape: S
    let interactive: Bool
    let rimStyle: MochyRimStyle?
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    func body(content: Content) -> some View {
        Group {
            if reduceTransparency {
                content.background(role.solidFallback(tokens: tokens), in: shape)
            } else {
                content.glassEffect(interactive ? .regular.interactive() : .regular, in: shape)
            }
        }
        .mochySurfaceContour(in: shape, style: rimStyle)
    }
}

/// Floating `.workspace-material` glass plate matching `design-system.md` §5.
public struct MochyWorkspacePlate<Content: View>: View {
    public var cornerRadius: CGFloat = 20
    private let content: Content

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    public init(cornerRadius: CGFloat = 20, @ViewBuilder content: () -> Content) {
        self.cornerRadius = cornerRadius
        self.content = content()
    }

    public var body: some View {
        let shape = RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
        content
            .background {
                shape.fill(reduceTransparency ? tokens.plateSolid : tokens.plate)
            }
            .clipShape(shape)
            .mochySurfaceContour(in: shape, style: .plate)
            .mochyElevation(.elev1)
    }
}

/// Draws a `0.5pt tokens.lineStrong` contour in dark Reduce Transparency mode,
/// or a directional specular rim for the supplied style otherwise.
private struct MochySurfaceContourModifier<S: InsettableShape>: ViewModifier {
    let shape: S
    let style: MochyRimStyle?
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    @ViewBuilder
    func body(content: Content) -> some View {
        if reduceTransparency && tokens.isDark {
            content.overlay {
                shape
                    .strokeBorder(tokens.lineStrong, lineWidth: 0.5)
                    .allowsHitTesting(false)
            }
        } else if let style {
            content.overlay {
                shape
                    .strokeBorder(style.gradient(tokens: tokens), lineWidth: 1)
                    .allowsHitTesting(false)
            }
        } else {
            content
        }
    }
}

public extension View {
    func mochySpecularRim(cornerRadius: CGFloat, style: MochyRimStyle = .plate) -> some View {
        modifier(MochySpecularRimModifier(cornerRadius: cornerRadius, style: style))
    }

    func mochyCapsuleSpecularRim(style: MochyRimStyle = .island) -> some View {
        modifier(MochySpecularRimModifier(cornerRadius: nil, style: style))
    }

    func mochySurfaceContour<S: InsettableShape>(
        in shape: S,
        style: MochyRimStyle? = nil
    ) -> some View {
        modifier(MochySurfaceContourModifier(shape: shape, style: style))
    }

    func mochyElevation(_ elevation: MochyElevation) -> some View {
        modifier(MochyElevationModifier(elevation: elevation))
    }

    func mochySunkTrack(cornerRadius: CGFloat = 999) -> some View {
        modifier(MochySunkTrackModifier(cornerRadius: cornerRadius))
    }

    func mochyGlassThumb(cornerRadius: CGFloat = 999, isPressed: Bool = false) -> some View {
        modifier(MochyGlassThumbModifier(cornerRadius: cornerRadius, isPressed: isPressed))
    }

    /// Applies iOS 26 Liquid Glass with an automatic solid fallback under Reduce Transparency.
    func mochyGlassSurface<S: InsettableShape>(
        _ role: MochyGlassSurfaceRole = .island,
        in shape: S,
        interactive: Bool = true,
        rimStyle: MochyRimStyle? = nil
    ) -> some View {
        modifier(MochyGlassSurfaceModifier(role: role, shape: shape, interactive: interactive, rimStyle: rimStyle))
    }
}
