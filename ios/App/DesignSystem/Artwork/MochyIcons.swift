import SwiftUI

private func pt(_ x: CGFloat, _ y: CGFloat) -> CGPoint {
    CGPoint(x: x, y: y)
}

/// Shared 24x24 normalized vector frame for Mochy custom glyphs.
private struct VectorIconCanvas: View {
    let size: CGFloat
    let draw: (inout GraphicsContext) -> Void

    var body: some View {
        Canvas { context, canvasSize in
            let scale = min(canvasSize.width, canvasSize.height) / 24.0
            let dx = (canvasSize.width - 24.0 * scale) * 0.5
            let dy = (canvasSize.height - 24.0 * scale) * 0.5
            context.translateBy(x: dx, y: dy)
            context.scaleBy(x: scale, y: scale)
            draw(&context)
        }
        .frame(width: size, height: size)
        .accessibilityHidden(true)
    }
}

/// Phosphor `paper-plane-tilt` (Regular weight) on a 24x24 coordinate frame.
/// Matches `web/src/shared/icons/SendIcon.vue`.
public struct MochySendIcon: View {
    public let size: CGFloat

    public init(size: CGFloat = 16) {
        self.size = size
    }

    public var body: some View {
        VectorIconCanvas(size: size) { context in
            context.fill(Self.planePath, with: .foreground)
        }
    }

    /// Exact rounded Phosphor `paper-plane-tilt` regular outline scaled from its 256×256 viewBox.
    static let planePath: Path = {
        let d = "M227.32,28.68a16,16,0,0,0-15.66-4.08h-.15L19.57,82.84a16,16,0,0,0-2.49,29.8L102,154l41.3,84.87A15.86,15.86,0,0,0,157.74,248q.69,0,1.38-.06a15.88,15.88,0,0,0,14-11.51l58.2-191.94v-.15a16,16,0,0,0-4-15.66ZM157.69,231.84l-.05.14v-.07l-40.06-82.3,48-48a8,8,0,0,0-11.31-11.31l-48,48L32.28,98.37h-.07l.14-.05L216,40Z"
        let raw = SVGPathParser.path(for: d)
        let scale = 24.0 / 256.0
        return raw.applying(CGAffineTransform(scaleX: scale, y: scale))
    }()
}

/// MingCute `chat-1-line` conversation bubble on a 24x24 frame.
/// Matches `web/src/shared/icons/ConversationIcon.vue`.
public struct MochyConversationIcon: View {
    public let size: CGFloat
    public let filled: Bool
    public let strokeScale: CGFloat
    public let absoluteStrokeWidth: CGFloat?

    public init(
        size: CGFloat = 20,
        filled: Bool = false,
        strokeScale: CGFloat = 1.0,
        absoluteStrokeWidth: CGFloat? = nil
    ) {
        self.size = size
        self.filled = filled
        self.strokeScale = strokeScale
        self.absoluteStrokeWidth = absoluteStrokeWidth
    }

    public var body: some View {
        VectorIconCanvas(size: size) { context in
            // ConversationIcon.vue shifts both states up by 0.5 in the 24px viewBox
            context.translateBy(x: 0, y: -0.5)
            let lineWidth = absoluteStrokeWidth ?? (1.5 * strokeScale)
            let style = StrokeStyle(lineWidth: lineWidth, lineCap: .round, lineJoin: .round)
            if filled {
                let path = Self.filledPath
                context.fill(path, with: .foreground, style: FillStyle(eoFill: true))
                context.stroke(path, with: .foreground, style: style)
            } else {
                context.stroke(Self.outlinePath, with: .foreground, style: style)
            }
        }
    }

    private static var bubbleOuterPath: Path {
        var path = Path()
        path.move(to: pt(3.25, 21.75))
        path.addLine(to: pt(12.0, 21.75))
        path.addArc(center: pt(12.0, 12.0), radius: 9.75, startAngle: .degrees(90), endAngle: .degrees(180), clockwise: true)
        path.addLine(to: pt(2.25, 20.75))
        path.addArc(center: pt(3.25, 20.75), radius: 1.0, startAngle: .degrees(180), endAngle: .degrees(90), clockwise: true)
        path.closeSubpath()
        return path
    }

    static let outlinePath: Path = {
        var path = bubbleOuterPath
        path.move(to: pt(8.75, 11.0))
        path.addLine(to: pt(15.25, 11.0))
        path.move(to: pt(8.75, 15.0))
        path.addLine(to: pt(12.0, 15.0))
        return path
    }()

    static let filledPath: Path = {
        var path = bubbleOuterPath
        path.addRoundedRect(in: CGRect(x: 7.25, y: 9.5, width: 9.5, height: 3.0), cornerSize: CGSize(width: 1.5, height: 1.5))
        path.addRoundedRect(in: CGRect(x: 7.25, y: 13.5, width: 6.25, height: 3.0), cornerSize: CGSize(width: 1.5, height: 1.5))
        return path
    }()
}

/// Crisp upright pin glyph matching the upright sidebar pin in `ConversationSidebarItem.vue`.
/// Supports the 360ms `pin-insert` needle-tip pivot animation when `animateInsert == true`.
public struct MochyPinIcon: View {
    public let size: CGFloat
    public let animateInsert: Bool

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var phase: Int = 2

    public init(size: CGFloat = 12, animateInsert: Bool = false) {
        self.size = size
        self.animateInsert = animateInsert
    }

    public var body: some View {
        let angle: Angle = phase == 0 ? .degrees(-26) : .zero
        let offsetY: CGFloat = phase == 0 ? -3.0 : (phase == 1 ? 1.2 : 0)
        let scaleY: CGFloat = phase == 1 ? 0.90 : 1.0
        let opacity: Double = phase == 0 ? 0.0 : 1.0

        VectorIconCanvas(size: size) { context in
            let style = StrokeStyle(lineWidth: 1.8, lineCap: .round, lineJoin: .round)
            context.stroke(Self.pinPath, with: .foreground, style: style)
        }
        .scaleEffect(x: 1.0, y: scaleY, anchor: UnitPoint(x: 0.5, y: 0.94))
        .rotationEffect(angle, anchor: UnitPoint(x: 0.5, y: 0.94))
        .offset(y: offsetY)
        .opacity(opacity)
        .onAppear {
            guard animateInsert && !reduceMotion else {
                phase = 2
                return
            }
            phase = 0
            withAnimation(.easeOut(duration: 0.22)) {
                phase = 1
            }
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.22) {
                withAnimation(.spring(response: 0.14, dampingFraction: 0.72)) {
                    phase = 2
                }
            }
        }
    }

    private static let pinPath: Path = {
        var path = Path()
        path.move(to: pt(8.2, 3.5))
        path.addLine(to: pt(15.8, 3.5))
        path.move(to: pt(9.6, 3.5))
        path.addLine(to: pt(8.6, 10.6))
        path.addCurve(to: pt(6.2, 14.5), control1: pt(7.0, 11.4), control2: pt(6.2, 12.8))
        path.addLine(to: pt(17.8, 14.5))
        path.addCurve(to: pt(15.4, 10.6), control1: pt(17.8, 12.8), control2: pt(17.0, 11.4))
        path.addLine(to: pt(14.4, 3.5))
        path.move(to: pt(12.0, 14.5))
        path.addLine(to: pt(12.0, 21.5))
        return path
    }()
}


/// Thinking effort bulb matching `Lightbulb`, `LightbulbAuto`, and `LightbulbOff` in `web/src/shared/icons/index.ts`.
public struct MochyThinkingBulbIcon: View {
    public enum Mode: String, Sendable, Equatable, Hashable {
        case normal
        case auto
        case off
    }

    public let mode: Mode
    public let size: CGFloat

    public init(mode: Mode = .normal, size: CGFloat = 16) {
        self.mode = mode
        self.size = size
    }

    public var body: some View {
        VectorIconCanvas(size: size) { context in
            let style = StrokeStyle(lineWidth: 1.5, lineCap: .round, lineJoin: .round)
            context.stroke(Self.bulbOutlinePath, with: .foreground, style: style)
            context.stroke(Self.bulbBasePath, with: .foreground, style: style)

            switch mode {
            case .normal:
                context.stroke(Self.boltPath, with: .foreground, style: style)
            case .auto:
                context.stroke(Self.boltPath, with: .foreground, style: style)
                context.stroke(Self.autoLetterPath, with: .foreground, style: style)
            case .off:
                context.stroke(Self.slashPath, with: .foreground, style: style)
            }
        }
    }

    private static let bulbOutlinePath: Path = {
        var path = Path()
        path.move(to: pt(9.0, 16.5))
        path.addCurve(to: pt(6.0, 9.8), control1: pt(8.6, 14.2), control2: pt(6.0, 12.8))
        path.addArc(center: pt(12.0, 9.5), radius: 6.0, startAngle: .degrees(177), endAngle: .degrees(3), clockwise: false)
        path.addCurve(to: pt(15.0, 16.5), control1: pt(18.0, 12.8), control2: pt(15.4, 14.2))
        path.addLine(to: pt(9.0, 16.5))
        return path
    }()

    private static let bulbBasePath: Path = {
        var path = Path()
        path.move(to: pt(9.6, 19.2))
        path.addLine(to: pt(14.4, 19.2))
        path.move(to: pt(10.6, 21.5))
        path.addLine(to: pt(13.4, 21.5))
        return path
    }()

    private static let boltPath: Path = {
        var path = Path()
        path.move(to: pt(12.5, 6.6))
        path.addLine(to: pt(10.4, 10.0))
        path.addLine(to: pt(13.6, 10.0))
        path.addLine(to: pt(11.5, 13.4))
        return path
    }()

    // Exact drawn A in lower-right negative space from web/src/shared/icons/index.ts
    private static let autoLetterPath: Path = {
        var path = Path()
        path.move(to: pt(17.75, 22.0))
        path.addLine(to: pt(20.0, 16.5))
        path.addLine(to: pt(22.25, 22.0))
        path.move(to: pt(18.5682, 20.0))
        path.addLine(to: pt(21.4318, 20.0))
        return path
    }()

    private static let slashPath: Path = {
        var path = Path()
        path.move(to: pt(3.5, 3.5))
        path.addLine(to: pt(20.5, 20.5))
        return path
    }()
}

/// Device operating system chip matching `web/src/features/machines/components/DeviceOsTag.vue`.
public struct DeviceOsTagView: View {
    public let os: String
    public let arch: String

    @Environment(\.mochyTokens) private var tokens
    @ScaledMetric(relativeTo: .caption2) private var iconSize: CGFloat = 13

    public init(os: String, arch: String) {
        self.os = os
        self.arch = arch
    }

    private enum OsMark {
        case apple, windows, linux
    }

    private var mark: OsMark? {
        switch os.lowercased() {
        case "darwin", "macos": .apple
        case "windows": .windows
        case "linux": .linux
        default: nil
        }
    }

    private var label: String {
        let osName: String = switch os.lowercased() {
        case "darwin": "macOS"
        case "linux": "Linux"
        case "windows": "Windows"
        default: os
        }
        return [osName, arch]
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { !$0.isEmpty }
            .joined(separator: " · ")
    }

    public var body: some View {
        if !label.isEmpty {
            HStack(spacing: 4) {
                if let mark {
                    VectorIconCanvas(size: iconSize) { context in
                        switch mark {
                        case .apple:
                            context.fill(Self.applePath, with: .foreground)
                        case .windows:
                            context.fill(Self.windowsPath, with: .foreground)
                        case .linux:
                            context.fill(Self.linuxBodyPath, with: .foreground, style: FillStyle(eoFill: true))
                            context.fill(Self.linuxFeetPath, with: .foreground)
                        }
                    }
                }
                Text(label)
                    .font(.system(.caption2, weight: .regular))
                    .lineLimit(1)
            }
            .foregroundStyle(tokens.ink2)
            .padding(.horizontal, 6)
            .padding(.vertical, 2)
            .background(tokens.fill1, in: RoundedRectangle(cornerRadius: 4, style: .continuous))
            .fixedSize()
        }
    }

    // Exact 24x24 filled Apple silhouette from DeviceOsTag.vue (Simple Icons CC0)
    private static let applePath: Path = {
        var path = Path()
        path.move(to: pt(12.152, 6.896))
        path.addCurve(to: pt(8.192, 5.856), control1: pt(11.204, 6.896), control2: pt(9.737, 5.818))
        path.addCurve(to: pt(3.231, 8.870), control1: pt(6.152, 5.883), control2: pt(4.282, 7.039))
        path.addCurve(to: pt(4.750, 20.960), control1: pt(1.114, 12.545), control2: pt(2.685, 17.973))
        path.addCurve(to: pt(8.542, 23.999), control1: pt(5.763, 22.414), control2: pt(6.958, 24.050))
        path.addCurve(to: pt(12.477, 23.012), control1: pt(10.062, 23.934), control2: pt(10.632, 23.012))
        path.addCurve(to: pt(16.437, 23.960), control1: pt(14.308, 23.012), control2: pt(14.827, 23.999))
        path.addCurve(to: pt(20.113, 21.012), control1: pt(18.074, 23.934), control2: pt(19.113, 22.480))
        path.addCurve(to: pt(21.775, 17.597), control1: pt(21.269, 19.324), control2: pt(21.749, 17.687))
        path.addCurve(to: pt(18.555, 12.740), control1: pt(21.736, 17.584), control2: pt(18.593, 16.376))
        path.addCurve(to: pt(21.152, 8.181), control1: pt(18.529, 9.700), control2: pt(21.035, 8.246))
        path.addCurve(to: pt(16.762, 5.805), control1: pt(19.723, 6.091), control2: pt(17.529, 5.857))
        path.addCurve(to: pt(12.152, 6.895), control1: pt(14.762, 5.649), control2: pt(13.087, 6.895))
        path.closeSubpath()

        path.move(to: pt(15.530, 3.830))
        path.addCurve(to: pt(16.775, 0.000), control1: pt(16.373, 2.818), control2: pt(16.930, 1.403))
        path.addCurve(to: pt(13.243, 1.818), control1: pt(15.568, 0.052), control2: pt(14.113, 0.805))
        path.addCurve(to: pt(11.970, 5.532), control1: pt(12.463, 2.714), control2: pt(11.789, 4.156))
        path.addCurve(to: pt(15.529, 3.831), control1: pt(13.308, 5.636), control2: pt(14.685, 4.844))
        path.closeSubpath()
        return path
    }()

    // Exact 4-pane Windows silhouette from DeviceOsTag.vue
    private static let windowsPath: Path = {
        var path = Path()
        path.addRect(CGRect(x: 3, y: 3, width: 8, height: 8))
        path.addRect(CGRect(x: 13, y: 3, width: 8, height: 8))
        path.addRect(CGRect(x: 3, y: 13, width: 8, height: 8))
        path.addRect(CGRect(x: 13, y: 13, width: 8, height: 8))
        return path
    }()

    // Exact Linux penguin silhouette from DeviceOsTag.vue
    private static let linuxBodyPath: Path = {
        var path = Path()
        path.move(to: pt(12.0, 2.5))
        path.addCurve(to: pt(7.4, 7.9), control1: pt(9.1, 2.5), control2: pt(7.4, 4.8))
        path.addLine(to: pt(7.4, 10.2))
        path.addCurve(to: pt(6.1, 13.2), control1: pt(7.4, 11.3), control2: pt(6.8, 12.2))
        path.addCurve(to: pt(4.6, 17.6), control1: pt(5.2, 14.6), control2: pt(4.6, 16.0))
        path.addCurve(to: pt(12.0, 21.5), control1: pt(4.6, 20.0), control2: pt(7.6, 21.5))
        path.addCurve(to: pt(19.4, 17.6), control1: pt(16.4, 21.5), control2: pt(19.4, 20.0))
        path.addCurve(to: pt(17.9, 13.2), control1: pt(19.4, 16.0), control2: pt(18.8, 14.6))
        path.addCurve(to: pt(16.6, 10.2), control1: pt(17.2, 12.2), control2: pt(16.6, 11.3))
        path.addLine(to: pt(16.6, 7.9))
        path.addCurve(to: pt(12.0, 2.5), control1: pt(16.6, 4.8), control2: pt(14.9, 2.5))
        path.closeSubpath()

        path.addEllipse(in: CGRect(x: 8.4, y: 11.6, width: 7.2, height: 8.6))
        path.addEllipse(in: CGRect(x: 9.45, y: 6.3, width: 1.9, height: 1.9))
        path.addEllipse(in: CGRect(x: 12.65, y: 6.3, width: 1.9, height: 1.9))
        path.move(to: pt(10.7, 9.1))
        path.addLine(to: pt(13.3, 9.1))
        path.addLine(to: pt(12.0, 10.7))
        path.closeSubpath()
        return path
    }()

    private static let linuxFeetPath: Path = {
        var path = Path()
        path.addEllipse(in: CGRect(x: 5.9, y: 19.65, width: 5.0, height: 2.5))
        path.addEllipse(in: CGRect(x: 13.1, y: 19.65, width: 5.0, height: 2.5))
        return path
    }()
}
