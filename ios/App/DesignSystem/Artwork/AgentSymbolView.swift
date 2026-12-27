import SwiftUI

/// Visual animation state of Mochy's pill-bot `AgentSymbolView`.
public enum AgentVisualState: String, Sendable, Equatable, Hashable {
    case rest
    case working
    case waiting
    case done
    case failed
    case cancelled
}

/// Hand-drawn Mochy `pill-bot` agent symbol matching `web/src/components/chat/AgentSymbol.vue`
/// and `web/src/components/chat/agentSymbolMotion.ts`.
public struct AgentSymbolView: View {
    public let size: CGFloat
    public let state: AgentVisualState
    public let strokeScale: CGFloat
    public let absoluteStrokeWidth: CGFloat?
    public let paused: Bool

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var loopStart: TimeInterval = Date.timeIntervalSinceReferenceDate
    @State private var activeTransition: AgentSymbolTransition?

    public init(
        size: CGFloat = 18,
        state: AgentVisualState = .rest,
        strokeScale: CGFloat = 1.0,
        paused: Bool = false,
        absoluteStrokeWidth: CGFloat? = nil
    ) {
        self.size = size
        self.state = state
        self.strokeScale = strokeScale
        self.paused = paused
        self.absoluteStrokeWidth = absoluteStrokeWidth
    }

    private var hasLoop: Bool {
        switch state {
        case .working, .waiting, .done, .failed: true
        case .rest, .cancelled: false
        }
    }

    private var shouldAnimate: Bool {
        guard !reduceMotion && !paused else { return false }
        return hasLoop || activeTransition != nil
    }

    public var body: some View {
        Group {
            if shouldAnimate {
                TimelineView(.animation) { timeline in
                    symbolCanvas(frame: evaluateFrame(at: timeline.date.timeIntervalSinceReferenceDate))
                }
            } else {
                symbolCanvas(frame: .rest(for: state))
            }
        }
        .frame(width: size, height: size)
        .onAppear {
            loopStart = Date.timeIntervalSinceReferenceDate
        }
        .onChange(of: state) { oldState, newState in
            guard oldState != newState else { return }
            let now = Date.timeIntervalSinceReferenceDate
            if reduceMotion || paused {
                activeTransition = nil
                loopStart = now
                return
            }
            let current = evaluateFrame(at: now, forState: oldState)
            let transition = AgentSymbolTransition(
                from: current, fromState: oldState, toState: newState, startTime: now
            )
            activeTransition = transition.totalDurationMs > 0 ? transition : nil
            loopStart = now + transition.totalDurationMs / 1000.0
        }
        .onChange(of: reduceMotion) { _, reduced in
            if reduced { activeTransition = nil }
        }
        .accessibilityHidden(true)
    }

    private func evaluateFrame(at now: TimeInterval, forState overrideState: AgentVisualState? = nil) -> AgentSymbolFrame {
        let targetState = overrideState ?? state
        if let tr = activeTransition {
            let elapsedMs = max(0, (now - tr.startTime) * 1000.0)
            if elapsedMs < tr.totalDurationMs {
                return tr.evaluate(elapsedMs: elapsedMs)
            }
        }
        let loopElapsedMs = max(0, (now - loopStart) * 1000.0)
        return AgentSymbolMotionEngine.evaluateLoop(state: targetState, elapsedMs: loopElapsedMs)
    }

    private func symbolCanvas(frame: AgentSymbolFrame) -> some View {
        let dangerColor = tokens.danger
        let isTiny = size <= 12
        let outlineWidth = absoluteStrokeWidth ?? ((isTiny ? 1.8 : 1.4) * strokeScale)
        let faceWidth = absoluteStrokeWidth ?? ((isTiny ? 2.1 : 1.8) * strokeScale)
        let glyphWidth = absoluteStrokeWidth ?? ((isTiny ? 2.1 : 1.6) * strokeScale)
        let askWidth = absoluteStrokeWidth ?? ((isTiny ? 1.8 : 1.3) * strokeScale)
        let dotRadius: CGFloat = isTiny ? 1.05 : 0.9

        return Canvas { context, canvasSize in
            let scale = min(canvasSize.width, canvasSize.height) / 24.0
            let dx = (canvasSize.width - 24.0 * scale) * 0.5
            let dy = (canvasSize.height - 24.0 * scale) * 0.5
            context.translateBy(x: dx, y: dy)
            context.scaleBy(x: scale, y: scale)

            // 1. Head group (outline + eyes + waiting ?)
            context.drawLayer { headCtx in
                if frame.headOffset != .zero || frame.headAngleDeg != 0 {
                    headCtx.translateBy(x: 12 + frame.headOffset.width, y: 12 + frame.headOffset.height)
                    headCtx.rotate(by: .degrees(frame.headAngleDeg))
                    headCtx.translateBy(x: -12, y: -12)
                }

                let outline = frame.outlineTrim >= 0.999
                    ? Self.fullOutlinePath
                    : Self.fullOutlinePath.trimmedPath(from: 0, to: frame.outlineTrim)
                headCtx.stroke(
                    outline,
                    with: .foreground,
                    style: StrokeStyle(lineWidth: outlineWidth, lineCap: .round, lineJoin: .round)
                )

                drawEyes(in: &headCtx, frame: frame, faceWidth: faceWidth)

                if frame.question.opacity > 0.001 {
                    headCtx.drawLayer { askCtx in
                        askCtx.opacity = frame.question.opacity
                        askCtx.translateBy(x: 20.49, y: 6.56)
                        if frame.question.angleDeg != 0 {
                            askCtx.rotate(by: .degrees(frame.question.angleDeg))
                        }
                        if frame.question.scale != 1 {
                            askCtx.scaleBy(x: frame.question.scale, y: frame.question.scale)
                        }
                        askCtx.translateBy(x: -20.49, y: -6.56)
                        let qPath = frame.question.drawFraction >= 0.999
                            ? Self.questionPath
                            : Self.questionPath.trimmedPath(from: 0, to: frame.question.drawFraction)
                        askCtx.stroke(
                            qPath,
                            with: .foreground,
                            style: StrokeStyle(lineWidth: askWidth, lineCap: .round, lineJoin: .round)
                        )
                    }
                }
            }

            // 2. Bottom-right corner slot glyphs (pivot about nut center 20.6, 15.4)
            if frame.wrench.opacity > 0.001 {
                drawSlot(in: &context, transform: frame.wrench) { slotCtx in
                    slotCtx.fill(Self.wrenchPath, with: .foreground)
                }
            }
            if frame.dots.opacity > 0.001 {
                drawSlot(in: &context, transform: frame.dots) { slotCtx in
                    let xs: [CGFloat] = [16.4, 19.0, 21.6]
                    for (index, x) in xs.enumerated() {
                        let lift = index < frame.dotLifts.count ? frame.dotLifts[index] : 0
                        let dot = Path(ellipseIn: CGRect(
                            x: x - dotRadius, y: 18.6 + lift - dotRadius,
                            width: dotRadius * 2, height: dotRadius * 2
                        ))
                        slotCtx.fill(dot, with: .foreground)
                    }
                }
            }
            if frame.check.opacity > 0.001 {
                drawSlot(in: &context, transform: frame.check) { slotCtx in
                    let p = frame.check.drawFraction >= 0.999
                        ? Self.checkPath
                        : Self.checkPath.trimmedPath(from: 0, to: frame.check.drawFraction)
                    slotCtx.stroke(
                        p, with: .foreground,
                        style: StrokeStyle(lineWidth: glyphWidth, lineCap: .round, lineJoin: .round)
                    )
                }
            }
            if frame.cross.opacity > 0.001 {
                drawSlot(in: &context, transform: frame.cross) { slotCtx in
                    let p = frame.cross.drawFraction >= 0.999
                        ? Self.crossPath
                        : Self.crossPath.trimmedPath(from: 0, to: frame.cross.drawFraction)
                    slotCtx.stroke(
                        p, with: .color(dangerColor),
                        style: StrokeStyle(lineWidth: glyphWidth, lineCap: .round, lineJoin: .round)
                    )
                }
            }
        }
    }

    private func drawSlot(
        in context: inout GraphicsContext,
        transform: AgentGlyphTransform,
        draw: (inout GraphicsContext) -> Void
    ) {
        context.drawLayer { slotCtx in
            slotCtx.opacity = transform.opacity
            if transform.angleDeg != 0 || transform.scale != 1 {
                slotCtx.translateBy(x: 20.6, y: 15.4)
                if transform.angleDeg != 0 { slotCtx.rotate(by: .degrees(transform.angleDeg)) }
                if transform.scale != 1 { slotCtx.scaleBy(x: transform.scale, y: transform.scale) }
                slotCtx.translateBy(x: -20.6, y: -15.4)
            }
            draw(&slotCtx)
        }
    }

    private func drawEyes(
        in context: inout GraphicsContext,
        frame: AgentSymbolFrame,
        faceWidth: CGFloat
    ) {
        context.drawLayer { eyeCtx in
            if frame.eyeOffset != .zero {
                eyeCtx.translateBy(x: frame.eyeOffset.width, y: frame.eyeOffset.height)
            }
            let strokeStyle = StrokeStyle(lineWidth: faceWidth, lineCap: .round, lineJoin: .round)

            if frame.lids.opacity > 0.001 {
                eyeCtx.drawLayer { lCtx in
                    lCtx.opacity = frame.lids.opacity
                    let scaleY = frame.lids.scaleY
                    for x in [8.1, 13.7] as [CGFloat] {
                        let h = max(0.55, 5.5 * scaleY)
                        let y = 11.5 - h * 0.5
                        let corner = min(1.1, h * 0.5)
                        lCtx.fill(
                            Path(roundedRect: CGRect(x: x, y: y, width: 2.2, height: h), cornerRadius: corner),
                            with: .foreground
                        )
                    }
                }
            }

            drawStrokedEyes(in: &eyeCtx, track: frame.joy, path: Self.joyEyesPath, centerY: 11.75, style: strokeStyle)
            drawStrokedEyes(in: &eyeCtx, track: frame.sad, path: Self.sadEyesPath, centerY: 11.8, style: strokeStyle)
            drawStrokedEyes(in: &eyeCtx, track: frame.wince, path: Self.winceEyesPath, centerY: 11.5, style: strokeStyle)
        }
    }

    private func drawStrokedEyes(
        in context: inout GraphicsContext,
        track: AgentEyeTrack,
        path: Path,
        centerY: CGFloat,
        style: StrokeStyle
    ) {
        guard track.opacity > 0.001 else { return }
        context.drawLayer { ctx in
            ctx.opacity = track.opacity
            if abs(track.scaleY - 1.0) > 0.001 {
                ctx.translateBy(x: 12, y: centerY)
                ctx.scaleBy(x: 1, y: track.scaleY)
                ctx.translateBy(x: -12, y: -centerY)
            }
            ctx.stroke(path, with: .foreground, style: style)
        }
    }

    // MARK: - Exact 24x24 pill-bot paths

    private static let fullOutlinePath: Path = {
        var p = Path()
        p.move(to: CGPoint(x: 11.5, y: 21))
        p.addLine(to: CGPoint(x: 10.5, y: 21))
        p.addCurve(to: CGPoint(x: 2.5, y: 13), control1: CGPoint(x: 5.5, y: 21), control2: CGPoint(x: 2.5, y: 17.8))
        p.addLine(to: CGPoint(x: 2.5, y: 11))
        p.addCurve(to: CGPoint(x: 10.5, y: 3), control1: CGPoint(x: 2.5, y: 6.2), control2: CGPoint(x: 5.5, y: 3))
        p.addLine(to: CGPoint(x: 13.5, y: 3))
        p.addCurve(to: CGPoint(x: 21.5, y: 11), control1: CGPoint(x: 18.5, y: 3), control2: CGPoint(x: 21.5, y: 6.2))
        return p
    }()

    private static let joyEyesPath: Path = {
        var p = Path()
        p.move(to: CGPoint(x: 7.7, y: 12.7))
        p.addQuadCurve(to: CGPoint(x: 10.7, y: 12.7), control: CGPoint(x: 9.2, y: 8.9))
        p.move(to: CGPoint(x: 13.3, y: 12.7))
        p.addQuadCurve(to: CGPoint(x: 16.3, y: 12.7), control: CGPoint(x: 14.8, y: 8.9))
        return p
    }()

    private static let sadEyesPath: Path = {
        var p = Path()
        p.move(to: CGPoint(x: 7.8, y: 10.9))
        p.addLine(to: CGPoint(x: 9.2, y: 12.7))
        p.addLine(to: CGPoint(x: 10.6, y: 10.9))
        p.move(to: CGPoint(x: 13.4, y: 10.9))
        p.addLine(to: CGPoint(x: 14.8, y: 12.7))
        p.addLine(to: CGPoint(x: 16.2, y: 10.9))
        return p
    }()

    private static let winceEyesPath: Path = {
        var p = Path()
        p.move(to: CGPoint(x: 7.9, y: 9.6))
        p.addLine(to: CGPoint(x: 10.4, y: 11.5))
        p.addLine(to: CGPoint(x: 7.9, y: 13.4))
        p.move(to: CGPoint(x: 16.1, y: 9.6))
        p.addLine(to: CGPoint(x: 13.6, y: 11.5))
        p.addLine(to: CGPoint(x: 16.1, y: 13.4))
        return p
    }()

    private static let questionPath: Path = {
        var p = Path()
        p.move(to: CGPoint(x: 20.2, y: 2.01))
        p.addCurve(to: CGPoint(x: 22.19, y: 1.06), control1: CGPoint(x: 20.5, y: 1.1), control2: CGPoint(x: 21.35, y: 0.79))
        p.addCurve(to: CGPoint(x: 23.29, y: 2.85), control1: CGPoint(x: 23.03, y: 1.33), control2: CGPoint(x: 23.54, y: 2.09))
        p.addCurve(to: CGPoint(x: 21.1, y: 4.66), control1: CGPoint(x: 22.97, y: 3.84), control2: CGPoint(x: 21.47, y: 3.52))
        p.move(to: CGPoint(x: 20.49, y: 6.56))
        p.addLine(to: CGPoint(x: 20.49, y: 6.56))
        return p
    }()

    private static let wrenchPath: Path = {
        var p = Path()
        p.move(to: CGPoint(x: 15.84, y: 21.56))
        p.addLine(to: CGPoint(x: 18.57, y: 18.89))
        p.addCurve(to: CGPoint(x: 22.81, y: 16.39), control1: CGPoint(x: 20.83, y: 19.83), control2: CGPoint(x: 22.76, y: 18.18))
        p.addQuadCurve(to: CGPoint(x: 22.59, y: 16.06), control: CGPoint(x: 22.77, y: 16.2))
        p.addLine(to: CGPoint(x: 22.29, y: 15.72))
        p.addQuadCurve(to: CGPoint(x: 22.01, y: 15.7), control: CGPoint(x: 22.16, y: 15.57))
        p.addLine(to: CGPoint(x: 20.66, y: 16.92))
        p.addQuadCurve(to: CGPoint(x: 20.38, y: 16.91), control: CGPoint(x: 20.51, y: 17.05))
        p.addLine(to: CGPoint(x: 19.08, y: 15.46))
        p.addQuadCurve(to: CGPoint(x: 19.09, y: 15.18), control: CGPoint(x: 18.95, y: 15.31))
        p.addLine(to: CGPoint(x: 20.44, y: 13.96))
        p.addQuadCurve(to: CGPoint(x: 20.46, y: 13.69), control: CGPoint(x: 20.59, y: 13.83))
        p.addLine(to: CGPoint(x: 20.15, y: 13.35))
        p.addQuadCurve(to: CGPoint(x: 19.84, y: 13.2), control: CGPoint(x: 20.02, y: 13.2))
        p.addCurve(to: CGPoint(x: 17.53, y: 17.73), control1: CGPoint(x: 17.78, y: 13.04), control2: CGPoint(x: 16.36, y: 15.45))
        p.addLine(to: CGPoint(x: 14.53, y: 20.11))
        p.addCurve(to: CGPoint(x: 15.84, y: 21.56), control1: CGPoint(x: 13.563, y: 20.983), control2: CGPoint(x: 14.873, y: 22.433))
        p.closeSubpath()
        return p
    }()

    private static let checkPath: Path = {
        var p = Path()
        p.move(to: CGPoint(x: 15.3, y: 17.7))
        p.addLine(to: CGPoint(x: 17.4, y: 19.8))
        p.addLine(to: CGPoint(x: 21.3, y: 15.7))
        return p
    }()

    private static let crossPath: Path = {
        var p = Path()
        p.move(to: CGPoint(x: 17.55, y: 16.85))
        p.addLine(to: CGPoint(x: 21.25, y: 20.55))
        p.move(to: CGPoint(x: 21.25, y: 16.85))
        p.addLine(to: CGPoint(x: 17.55, y: 20.55))
        return p
    }()
}
