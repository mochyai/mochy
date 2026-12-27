import SwiftUI

/// Animated context-compaction icon matching `web/src/components/chat/CompactSymbol.vue`
/// and `web/src/components/chat/compactSymbolMotion.ts`.
/// Draws Hugeicons-style 24x24 brackets around three text lines and an upward arrow.
/// When `working == true` (and Reduce Motion is off), runs the 2600ms Fritsch-Carlson
/// monotone-cubic press-and-scroll loop; when stopped, eases back smoothly to rest.
public struct CompactSymbolView: View {
    public let size: CGFloat
    public let working: Bool

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var loopStart: TimeInterval?
    @State private var settleStart: TimeInterval?
    @State private var settleFrom: CompactSymbolFrame?

    public init(size: CGFloat = 18, working: Bool = false) {
        self.size = size
        self.working = working
    }

    private var needsTimeline: Bool {
        guard !reduceMotion else { return false }
        return working || settleStart != nil
    }

    public var body: some View {
        Group {
            if needsTimeline {
                TimelineView(.animation) { timeline in
                    let now = timeline.date.timeIntervalSinceReferenceDate
                    symbolCanvas(frame: evaluateFrame(at: now))
                }
            } else {
                symbolCanvas(frame: .rest)
            }
        }
        .frame(width: size, height: size)
        .onAppear {
            if working && !reduceMotion {
                loopStart = Date.timeIntervalSinceReferenceDate
            }
        }
        .onChange(of: working) { oldValue, newValue in
            let now = Date.timeIntervalSinceReferenceDate
            if newValue && !reduceMotion {
                settleStart = nil
                settleFrom = nil
                loopStart = now
            } else if oldValue && !newValue {
                if reduceMotion {
                    loopStart = nil
                    settleStart = nil
                    settleFrom = nil
                } else {
                    settleFrom = evaluateFrame(at: now)
                    settleStart = now
                    loopStart = nil
                }
            }
        }
        .onChange(of: reduceMotion) { _, reduced in
            if reduced {
                loopStart = nil
                settleStart = nil
                settleFrom = nil
            } else if working {
                loopStart = Date.timeIntervalSinceReferenceDate
            }
        }
        .accessibilityHidden(true)
    }

    private func evaluateFrame(at now: TimeInterval) -> CompactSymbolFrame {
        if working, let start = loopStart {
            let elapsedMs = max(0, (now - start) * 1000.0)
            return CompactSymbolMotion.sample(tMs: elapsedMs)
        }
        if let sStart = settleStart, let from = settleFrom {
            let u = min(1.0, max(0.0, (now - sStart) / 0.236))
            if u >= 1.0 {
                DispatchQueue.main.async {
                    if self.settleStart == sStart {
                        self.settleStart = nil
                        self.settleFrom = nil
                    }
                }
                return .rest
            }
            let eased = CompactSymbolMotion.fadeEase(u)
            return CompactSymbolFrame.lerp(from, .rest, t: eased)
        }
        return .rest
    }

    private func symbolCanvas(frame: CompactSymbolFrame) -> some View {
        let strokeWidth: CGFloat = size <= 14 ? 1.8 : 1.5
        let style = StrokeStyle(lineWidth: strokeWidth, lineCap: .round, lineJoin: .round)

        return Canvas { context, canvasSize in
            let scale = min(canvasSize.width, canvasSize.height) / 24.0
            let dx = (canvasSize.width - 24.0 * scale) * 0.5
            let dy = (canvasSize.height - 24.0 * scale) * 0.5
            context.translateBy(x: dx, y: dy)
            context.scaleBy(x: scale, y: scale)

            context.stroke(Self.bracketsPath, with: .foreground, style: style)

            drawTrack(in: &context, path: Self.topPath, dy: frame.topY, opacity: frame.topOpacity, style: style)
            drawTrack(in: &context, path: Self.middlePath, dy: frame.middleY, opacity: frame.middleOpacity, style: style)

            let visibleFraction = max(0.001, 1.0 - frame.bottomDashOffset)
            let bottomTrimmed = Self.bottomPath.trimmedPath(from: 0, to: visibleFraction)
            drawTrack(in: &context, path: bottomTrimmed, dy: frame.bottomY, opacity: frame.bottomOpacity, style: style)

            drawTrack(in: &context, path: Self.arrowPath, dy: frame.arrowY, opacity: 1.0, style: style)
        }
    }

    private func drawTrack(
        in context: inout GraphicsContext,
        path: Path,
        dy: CGFloat,
        opacity: Double,
        style: StrokeStyle
    ) {
        guard opacity > 0.001 else { return }
        context.drawLayer { layer in
            layer.opacity = opacity
            if dy != 0 { layer.translateBy(x: 0, y: dy) }
            layer.stroke(path, with: .foreground, style: style)
        }
    }

    // MARK: - Exact 24x24 geometry from CompactSymbol.vue

    private static let bracketsPath: Path = SVGPathParser.path(
        for: "M16 21c.93 0 1.395 0 1.776-.102a3 3 0 0 0 2.122-2.122C20 18.396 20 17.93 20 17V7c0-.93 0-1.395-.102-1.776a3 3 0 0 0-2.122-2.122C17.396 3 16.93 3 16 3M8 21c-.93 0-1.395 0-1.776-.102a3 3 0 0 1-2.122-2.122C4 18.396 4 17.93 4 17V7c0-.93 0-1.395.102-1.776a3 3 0 0 1 2.122-2.122C6.605 3 7.07 3 8 3"
    )

    private static let topPath: Path = SVGPathParser.path(for: "M7 7H17")
    private static let middlePath: Path = SVGPathParser.path(for: "M7 10H17")
    private static let bottomPath: Path = SVGPathParser.path(for: "M7 13H17")
    private static let arrowPath: Path = SVGPathParser.path(for: "M14 18.5s-1.473-2-2-2s-2 2-2 2")
}

// MARK: - Fritsch-Carlson Monotone Cubic Motion (compactSymbolMotion.ts)

private struct CompactSymbolFrame {
    var topY: CGFloat
    var topOpacity: Double
    var middleY: CGFloat
    var middleOpacity: Double
    var bottomY: CGFloat
    var bottomOpacity: Double
    var bottomDashOffset: CGFloat
    var arrowY: CGFloat

    static let rest = CompactSymbolFrame(
        topY: 0, topOpacity: 1,
        middleY: 0, middleOpacity: 1,
        bottomY: 0, bottomOpacity: 1, bottomDashOffset: 0.3,
        arrowY: 0
    )

    static func lerp(_ a: CompactSymbolFrame, _ b: CompactSymbolFrame, t: Double) -> CompactSymbolFrame {
        let f = CGFloat(t)
        return CompactSymbolFrame(
            topY: a.topY + (b.topY - a.topY) * f,
            topOpacity: a.topOpacity + (b.topOpacity - a.topOpacity) * t,
            middleY: a.middleY + (b.middleY - a.middleY) * f,
            middleOpacity: a.middleOpacity + (b.middleOpacity - a.middleOpacity) * t,
            bottomY: a.bottomY + (b.bottomY - a.bottomY) * f,
            bottomOpacity: a.bottomOpacity + (b.bottomOpacity - a.bottomOpacity) * t,
            bottomDashOffset: a.bottomDashOffset + (b.bottomDashOffset - a.bottomDashOffset) * f,
            arrowY: a.arrowY + (b.arrowY - a.arrowY) * f
        )
    }
}

private enum CompactSymbolMotion {
    static let cycleMs: Double = 2600.0
    private static let pitch: Double = 3.0
    private static let shortOffset: Double = 0.3
    private static let swapMs: Double = 1440.0
    private static let settledMs: Double = 1940.0

    private static let arrowPress = MonotoneCubic([
        (280, 0), (740, 2.45), (900, 3.0), (1300, 6.9)
    ])
    private static let bottomPress = MonotoneCubic([
        (340, 0), (780, 1.55), (940, 1.95), (1320, 6.0)
    ])
    private static let middlePress = MonotoneCubic([
        (400, 0), (800, 0.72), (960, 0.92), (1340, 3.0)
    ])

    static func sample(tMs rawMs: Double) -> CompactSymbolFrame {
        var t = rawMs.truncatingRemainder(dividingBy: cycleMs)
        if t < 0 { t += cycleMs }

        if t < swapMs {
            let m = middlePress.evaluate(t)
            let b = bottomPress.evaluate(t)
            let a = arrowPress.evaluate(t)
            return CompactSymbolFrame(
                topY: 0,
                topOpacity: 1.0,
                middleY: CGFloat(-m),
                middleOpacity: visibleAt(gap: pitch - m),
                bottomY: CGFloat(-b),
                bottomOpacity: visibleAt(gap: pitch - (b - m)),
                bottomDashOffset: CGFloat(shortOffset),
                arrowY: CGFloat(-a)
            )
        }

        if t < settledMs {
            let u = (t - swapMs) / (settledMs - swapMs)
            let e = releaseEase(u)
            let arrowStart = -arrowPress.evaluate(swapMs)
            let topStart = -2.0 * pitch
            return CompactSymbolFrame(
                topY: CGFloat(topStart * (1.0 - e)),
                topOpacity: e,
                middleY: CGFloat(topStart * (1.0 - e)),
                middleOpacity: e,
                bottomY: CGFloat(topStart * (1.0 - e)),
                bottomOpacity: 1.0,
                bottomDashOffset: CGFloat(shortOffset * e),
                arrowY: CGFloat(arrowStart * (1.0 - e))
            )
        }

        return .rest
    }

    private static func visibleAt(gap: Double) -> Double {
        min(1.0, max(0.0, (gap - 1.2) / 0.9))
    }

    /// `cubic-bezier(0.2, 0.8, 0.3, 1.2)` (RELEASE from compactSymbolMotion.ts).
    static func releaseEase(_ t: Double) -> Double {
        evalCubicBezier(x1: 0.2, y1: 0.8, x2: 0.3, y2: 1.2, x: t)
    }

    /// `cubic-bezier(0.29, 0.489, 0.032, 0.999)` (FITTED.fade).
    static func fadeEase(_ t: Double) -> Double {
        evalCubicBezier(x1: 0.29, y1: 0.489, x2: 0.032, y2: 0.999, x: t)
    }

    private static func evalCubicBezier(x1: Double, y1: Double, x2: Double, y2: Double, x: Double) -> Double {
        if x <= 0 { return 0 }
        if x >= 1 { return 1 }
        var lo = 0.0, hi = 1.0
        for _ in 0..<18 {
            let mid = (lo + hi) * 0.5
            let inv = 1.0 - mid
            let bx = 3 * inv * inv * mid * x1 + 3 * inv * mid * mid * x2 + mid * mid * mid
            if bx < x { lo = mid } else { hi = mid }
        }
        let u = (lo + hi) * 0.5
        let inv = 1.0 - u
        return 3 * inv * inv * u * y1 + 3 * inv * u * u * y2 + u * u * u
    }

    private struct MonotoneCubic: Sendable {
        struct Knot: Sendable { let t: Double; let d: Double }
        let knots: [Knot]
        let tangents: [Double]

        init(_ raw: [(Double, Double)]) {
            let knots = raw.map { Knot(t: $0.0, d: $0.1) }
            self.knots = knots
            let n = knots.count
            func slope(_ i: Int) -> Double {
                (knots[i + 1].d - knots[i].d) / (knots[i + 1].t - knots[i].t)
            }
            var m = [Double](repeating: 0, count: n)
            for i in 1..<(n - 1) {
                let a = slope(i - 1)
                let b = slope(i)
                if a * b <= 0 {
                    m[i] = 0
                } else {
                    let h0 = knots[i].t - knots[i - 1].t
                    let h1 = knots[i + 1].t - knots[i].t
                    let w1 = 2 * h1 + h0
                    let w2 = h1 + 2 * h0
                    m[i] = (w1 + w2) / (w1 / a + w2 / b)
                }
            }
            self.tangents = m
        }

        func evaluate(_ t: Double) -> Double {
            guard let first = knots.first, let last = knots.last else { return 0 }
            if t <= first.t { return first.d }
            if t >= last.t { return last.d }
            var i = 0
            while i < knots.count - 2 && t >= knots[i + 1].t { i += 1 }
            let k0 = knots[i]
            let k1 = knots[i + 1]
            let h = k1.t - k0.t
            let x = (t - k0.t) / h
            let x2 = x * x
            let x3 = x2 * x
            return (2 * x3 - 3 * x2 + 1) * k0.d
                + (x3 - 2 * x2 + x) * h * tangents[i]
                + (-2 * x3 + 3 * x2) * k1.d
                + (x3 - x2) * h * tangents[i + 1]
        }
    }
}
