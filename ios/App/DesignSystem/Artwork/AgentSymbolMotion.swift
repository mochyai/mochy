import SwiftUI

/// Motion pose model, 3-stage state transition choreography, and loop evaluator
/// ported from `web/src/components/chat/agentSymbolMotion.ts`.
enum AgentSlotGlyph: Equatable, Sendable {
    case wrench, dots, check, cross
}

enum AgentEyeSet: Equatable, Sendable {
    case lids, joy, sad, wince
}

struct AgentPose: Equatable, Sendable {
    let glyph: AgentSlotGlyph
    let eyes: AgentEyeSet
    let asks: Bool

    static let askOpening: CGFloat = 0.798

    static func forState(_ state: AgentVisualState) -> AgentPose {
        switch state {
        case .rest: AgentPose(glyph: .wrench, eyes: .lids, asks: false)
        case .working: AgentPose(glyph: .wrench, eyes: .lids, asks: false)
        case .waiting: AgentPose(glyph: .dots, eyes: .lids, asks: true)
        case .done: AgentPose(glyph: .check, eyes: .joy, asks: false)
        case .failed: AgentPose(glyph: .cross, eyes: .sad, asks: false)
        case .cancelled: AgentPose(glyph: .wrench, eyes: .sad, asks: false)
        }
    }
}

struct AgentGlyphTransform: Equatable {
    var opacity: Double = 0
    var scale: CGFloat = 1
    var angleDeg: Double = 0
    var drawFraction: CGFloat = 1
}

struct AgentEyeTrack: Equatable {
    var scaleY: CGFloat = 1
    var opacity: Double = 0
}

struct AgentSymbolFrame: Equatable {
    var headOffset: CGSize = .zero
    var headAngleDeg: Double = 0
    var eyeOffset: CGSize = .zero
    var outlineTrim: CGFloat = 1.0

    var lids = AgentEyeTrack()
    var joy = AgentEyeTrack()
    var sad = AgentEyeTrack()
    var wince = AgentEyeTrack()

    var wrench = AgentGlyphTransform()
    var dots = AgentGlyphTransform()
    var check = AgentGlyphTransform()
    var cross = AgentGlyphTransform()
    var question = AgentGlyphTransform()

    var dotLifts: [CGFloat] = [0, 0, 0]

    static func rest(for state: AgentVisualState) -> AgentSymbolFrame {
        let pose = AgentPose.forState(state)
        var f = AgentSymbolFrame()
        f.outlineTrim = pose.asks ? AgentPose.askOpening : 1.0
        f.setEye(pose.eyes, AgentEyeTrack(scaleY: 1, opacity: 1))
        f.setGlyph(pose.glyph, AgentGlyphTransform(opacity: 1, scale: 1, angleDeg: 0, drawFraction: 1))
        if pose.asks {
            f.question = AgentGlyphTransform(opacity: 1, scale: 1, angleDeg: 0, drawFraction: 1)
        }
        return f
    }

    mutating func setEye(_ eye: AgentEyeSet, _ track: AgentEyeTrack) {
        switch eye {
        case .lids: lids = track
        case .joy: joy = track
        case .sad: sad = track
        case .wince: wince = track
        }
    }

    mutating func setGlyph(_ glyph: AgentSlotGlyph, _ transform: AgentGlyphTransform) {
        switch glyph {
        case .wrench: wrench = transform
        case .dots: dots = transform
        case .check: check = transform
        case .cross: cross = transform
        }
    }
}

struct AgentSymbolTransition {
    let fromFrame: AgentSymbolFrame
    let fromState: AgentVisualState
    let toState: AgentVisualState
    let startTime: TimeInterval
    let totalDurationMs: Double
    let settleMs: Double
    let beat: BeatKind?

    enum BeatKind { case done, failed }

    init(from: AgentSymbolFrame, fromState: AgentVisualState, toState: AgentVisualState, startTime: TimeInterval) {
        self.fromFrame = from
        self.fromState = fromState
        self.toState = toState
        self.startTime = startTime
        let watched = fromState == .working || fromState == .waiting
        if watched && toState == .done { self.beat = .done }
        else if watched && toState == .failed { self.beat = .failed }
        else { self.beat = nil }

        let needsSettle = abs(from.headOffset.width) > 0.01 || abs(from.headOffset.height) > 0.01
            || abs(from.headAngleDeg) > 0.05 || abs(from.eyeOffset.width) > 0.01
            || abs(from.eyeOffset.height) > 0.01 || abs(from.wrench.angleDeg) > 0.05
            || abs(from.question.angleDeg) > 0.05
        self.settleMs = needsSettle ? 260.0 : 0.0

        let fromPose = AgentPose.forState(fromState)
        let toPose = AgentPose.forState(toState)
        var endMs = settleMs
        if fromPose.glyph != toPose.glyph {
            endMs = max(endMs, settleMs + 360.0)
        }
        if toPose.asks && !fromPose.asks {
            endMs = max(endMs, settleMs + 580.0)
        } else if fromPose.asks && !toPose.asks {
            endMs = max(endMs, settleMs + 360.0)
        }
        if fromPose.eyes != toPose.eyes || beat != nil {
            let eyeDur: Double = switch beat {
            case .done: 520.0
            case .failed: 1080.0
            case nil: 160.0
            }
            endMs = max(endMs, settleMs + eyeDur)
        }
        self.totalDurationMs = endMs
    }

    func evaluate(elapsedMs t: Double) -> AgentSymbolFrame {
        let fromPose = AgentPose.forState(fromState)
        let toPose = AgentPose.forState(toState)
        var frame = AgentSymbolFrame.rest(for: toState)

        // Stage 1: settle active motion smoothly back to rest (260ms)
        if settleMs > 0 && t < settleMs {
            let u = AgentCurves.motionSettle.eval(t / settleMs)
            frame = fromFrame
            frame.headOffset = CGSize(width: fromFrame.headOffset.width * (1 - u), height: fromFrame.headOffset.height * (1 - u))
            frame.headAngleDeg = fromFrame.headAngleDeg * (1 - u)
            frame.eyeOffset = CGSize(width: fromFrame.eyeOffset.width * (1 - u), height: fromFrame.eyeOffset.height * (1 - u))
            frame.wrench.angleDeg = fromFrame.wrench.angleDeg * (1 - u)
            frame.question.angleDeg = fromFrame.question.angleDeg * (1 - u)
            frame.dotLifts = fromFrame.dotLifts.map { $0 * CGFloat(1 - u) }
            return frame
        }

        let dt = max(0, t - settleMs)

        // Stage 2 & 3: slot glyph swap (out 0..140ms, in 140..360ms)
        if fromPose.glyph != toPose.glyph {
            frame.setGlyph(fromPose.glyph, AgentGlyphTransform(opacity: 0))
            frame.setGlyph(toPose.glyph, AgentGlyphTransform(opacity: 0))
            if dt < 140.0 {
                let u = AgentCurves.close.eval(dt / 140.0)
                frame.setGlyph(fromPose.glyph, AgentGlyphTransform(
                    opacity: 1.0 - u, scale: CGFloat(1.0 - 0.6 * u), angleDeg: -30.0 * u, drawFraction: 1
                ))
            } else {
                let raw = min(1.0, (dt - 140.0) / 220.0)
                let isDrawn = toPose.glyph == .check || toPose.glyph == .cross
                frame.setGlyph(toPose.glyph, AgentGlyphTransform(
                    opacity: min(1.0, raw * 1.4),
                    scale: CGFloat(0.4 + 0.6 * AgentCurves.swapIn.eval(raw)),
                    angleDeg: 0,
                    drawFraction: isDrawn ? CGFloat(AgentCurves.swapDraw.eval(raw)) : 1.0
                ))
            }
        }

        // Outline opening (0.798) and ? departure/arrival
        let fromTrim = fromPose.asks ? AgentPose.askOpening : 1.0
        let toTrim = toPose.asks ? AgentPose.askOpening : 1.0
        if fromTrim != toTrim {
            let raw = min(1.0, max(0.0, (dt - 140.0) / 220.0))
            frame.outlineTrim = fromTrim + (toTrim - fromTrim) * CGFloat(AgentCurves.motionSettle.eval(raw))
        }
        if fromPose.asks && !toPose.asks {
            if dt < 140.0 {
                let u = AgentCurves.close.eval(dt / 140.0)
                frame.question = AgentGlyphTransform(opacity: 1.0 - u, scale: CGFloat(1.0 - 0.6 * u), angleDeg: -30.0 * u)
            } else {
                frame.question = AgentGlyphTransform(opacity: 0)
            }
        } else if !fromPose.asks && toPose.asks {
            if dt < 360.0 {
                frame.question = AgentGlyphTransform(opacity: 0)
            } else {
                let raw = min(1.0, (dt - 360.0) / 220.0)
                frame.question = AgentGlyphTransform(
                    opacity: min(1.0, raw * 1.4),
                    scale: CGFloat(0.4 + 0.6 * AgentCurves.swapIn.eval(raw)),
                    angleDeg: 0,
                    drawFraction: CGFloat(AgentCurves.swapDraw.eval(raw))
                )
            }
        }

        // Eye blink swap + watched done/failed beat
        if fromPose.eyes != toPose.eyes || beat != nil {
            frame.lids = AgentEyeTrack()
            frame.joy = AgentEyeTrack()
            frame.sad = AgentEyeTrack()
            frame.wince = AgentEyeTrack()

            let shut = 70.0, open = 90.0
            let reopen = (beat == .failed) ? (shut + open + 760.0) : 0.0

            if dt <= shut {
                let u = AgentCurves.close.eval(dt / shut)
                frame.setEye(fromPose.eyes, AgentEyeTrack(scaleY: CGFloat(1.0 - 0.9 * u), opacity: 1))
            } else if beat == .failed && dt <= reopen + shut {
                let winceScale: Double = if dt <= shut + open {
                    0.1 + 0.9 * AgentCurves.open.eval((dt - shut) / open)
                } else if dt <= reopen {
                    1.0
                } else {
                    1.0 - 0.9 * AgentCurves.close.eval((dt - reopen) / shut)
                }
                frame.setEye(.wince, AgentEyeTrack(scaleY: CGFloat(winceScale), opacity: 1))
            } else {
                let raw = min(1.0, max(0.0, (dt - (reopen + shut)) / open))
                frame.setEye(toPose.eyes, AgentEyeTrack(scaleY: CGFloat(0.1 + 0.9 * AgentCurves.open.eval(raw)), opacity: 1))
            }

            if beat == .done {
                let h = AgentSymbolMotionEngine.sampleHead(AgentSymbolKeyframes.doneBeatHead, at: dt)
                frame.headOffset = CGSize(width: h.x, height: h.y)
                frame.headAngleDeg = h.r
            } else if beat == .failed {
                let h = AgentSymbolMotionEngine.sampleHead(AgentSymbolKeyframes.failedBeatHead, at: dt)
                frame.headOffset = CGSize(width: h.x, height: h.y)
                frame.headAngleDeg = h.r
            }
        }
        return frame
    }
}

enum AgentSymbolMotionEngine {
    static func evaluateLoop(state: AgentVisualState, elapsedMs rawMs: Double) -> AgentSymbolFrame {
        switch state {
        case .rest, .cancelled:
            return .rest(for: state)
        case .working:
            let t = wrap(rawMs, cycle: AgentSymbolKeyframes.workingCycleMs)
            var f = AgentSymbolFrame.rest(for: .working)
            f.wrench.angleDeg = sampleScalar(AgentSymbolKeyframes.workingWrench, at: t)
            let h = sampleHead(AgentSymbolKeyframes.workingHead, at: t)
            f.headOffset = CGSize(width: h.x, height: h.y)
            f.headAngleDeg = h.r
            let e = sampleVec(AgentSymbolKeyframes.workingEyes, at: t)
            f.eyeOffset = CGSize(width: e.0, height: e.1)
            f.lids.scaleY = CGFloat(sampleScalar(AgentSymbolKeyframes.workingLids, at: t))
            return f
        case .waiting:
            let t = wrap(rawMs, cycle: AgentSymbolKeyframes.waitingCycleMs)
            var f = AgentSymbolFrame.rest(for: .waiting)
            let h = sampleHead(AgentSymbolKeyframes.waitingHead, at: t)
            f.headOffset = CGSize(width: h.x, height: h.y)
            f.headAngleDeg = h.r
            let e = sampleVec(AgentSymbolKeyframes.waitingEyes, at: t)
            f.eyeOffset = CGSize(width: e.0, height: e.1)
            f.question.angleDeg = sampleScalar(AgentSymbolKeyframes.waitingQuestion, at: t)
            f.lids.scaleY = CGFloat(sampleScalar(AgentSymbolKeyframes.waitingLids, at: t))
            f.dotLifts = [
                CGFloat(sampleScalar(AgentSymbolKeyframes.waitingDot0, at: t)),
                CGFloat(sampleScalar(AgentSymbolKeyframes.waitingDot1, at: t)),
                CGFloat(sampleScalar(AgentSymbolKeyframes.waitingDot2, at: t)),
            ]
            return f
        case .done:
            let t = wrap(rawMs, cycle: AgentSymbolKeyframes.doneCycleMs)
            var f = AgentSymbolFrame.rest(for: .done)
            let h = sampleHead(AgentSymbolKeyframes.doneHead, at: t)
            f.headOffset = CGSize(width: h.x, height: h.y)
            f.headAngleDeg = h.r
            f.joy.scaleY = CGFloat(sampleScalar(AgentSymbolKeyframes.doneJoy, at: t))
            return f
        case .failed:
            let t = wrap(rawMs, cycle: AgentSymbolKeyframes.failedCycleMs)
            var f = AgentSymbolFrame.rest(for: .failed)
            let h = sampleHead(AgentSymbolKeyframes.failedHead, at: t)
            f.headOffset = CGSize(width: h.x, height: h.y)
            f.headAngleDeg = h.r
            let e = sampleVec(AgentSymbolKeyframes.failedEyes, at: t)
            f.eyeOffset = CGSize(width: e.0, height: e.1)
            f.sad.scaleY = CGFloat(sampleScalar(AgentSymbolKeyframes.failedSad, at: t))
            return f
        }
    }

    private static func wrap(_ ms: Double, cycle: Double) -> Double {
        let r = ms.truncatingRemainder(dividingBy: cycle)
        return r < 0 ? r + cycle : r
    }

    private static func sampleScalar(_ keys: [AgentSymbolKeyframes.Key<Double>], at t: Double) -> Double {
        guard let first = keys.first, let last = keys.last else { return 0 }
        if t <= first.ms { return first.val }
        if t >= last.ms { return last.val }
        var i = 0
        while i < keys.count - 2 && t >= keys[i + 1].ms { i += 1 }
        let a = keys[i], b = keys[i + 1]
        let u = a.curve.eval((t - a.ms) / max(1e-6, b.ms - a.ms))
        return a.val + (b.val - a.val) * u
    }

    private static func sampleVec(_ keys: [AgentSymbolKeyframes.Key<AgentSymbolKeyframes.VecVal>], at t: Double) -> (Double, Double) {
        guard let first = keys.first, let last = keys.last else { return (0, 0) }
        if t <= first.ms { return (first.val.x, first.val.y) }
        if t >= last.ms { return (last.val.x, last.val.y) }
        var i = 0
        while i < keys.count - 2 && t >= keys[i + 1].ms { i += 1 }
        let a = keys[i], b = keys[i + 1]
        let u = a.curve.eval((t - a.ms) / max(1e-6, b.ms - a.ms))
        return (a.val.x + (b.val.x - a.val.x) * u, a.val.y + (b.val.y - a.val.y) * u)
    }

    static func sampleHead(_ keys: [AgentSymbolKeyframes.Key<AgentSymbolKeyframes.HeadVal>], at t: Double) -> AgentSymbolKeyframes.HeadVal {
        guard let first = keys.first, let last = keys.last else { return .init(x: 0, y: 0, r: 0) }
        if t <= first.ms { return first.val }
        if t >= last.ms { return last.val }
        var i = 0
        while i < keys.count - 2 && t >= keys[i + 1].ms { i += 1 }
        let a = keys[i], b = keys[i + 1]
        let u = a.curve.eval((t - a.ms) / max(1e-6, b.ms - a.ms))
        return .init(x: a.val.x + (b.val.x - a.val.x) * u, y: a.val.y + (b.val.y - a.val.y) * u, r: a.val.r + (b.val.r - a.val.r) * u)
    }
}
