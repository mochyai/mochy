import Foundation

/// Keyframe tables and cubic-bezier timing functions for `AgentSymbolMotionEngine`,
/// ported verbatim from `web/src/components/chat/agentSymbolMotion.ts`.
enum AgentSymbolKeyframes {
    struct HeadVal: Sendable { let x: Double; let y: Double; let r: Double }
    struct VecVal: Sendable { let x: Double; let y: Double }
    struct Key<V: Sendable>: Sendable { let ms: Double; let val: V; let curve: AgentCurves }

    static let workingCycleMs: Double = 11200.0
    static let waitingCycleMs: Double = 4800.0
    static let doneCycleMs: Double = 7600.0
    static let failedCycleMs: Double = 7200.0

    private static let restHead = HeadVal(x: 0, y: 0, r: 0)
    private static let cockedHead = HeadVal(x: 0.1, y: -0.15, r: 3)

    private static func fastPair(_ t0: Double) -> [Key<Double>] {
        [
            Key(ms: t0, val: 0, curve: .snap), Key(ms: t0 + 150, val: 22, curve: .linear),
            Key(ms: t0 + 190, val: 22, curve: .swing), Key(ms: t0 + 370, val: -7, curve: .swing),
            Key(ms: t0 + 540, val: 22, curve: .linear), Key(ms: t0 + 580, val: 22, curve: .swing),
            Key(ms: t0 + 760, val: -7, curve: .settle), Key(ms: t0 + 960, val: 0, curve: .linear),
        ]
    }

    private static func slowStroke(_ t0: Double) -> [Key<Double>] {
        [
            Key(ms: t0, val: 0, curve: .whip), Key(ms: t0 + 170, val: -21.5, curve: .ease),
            Key(ms: t0 + 280, val: -20, curve: .linear), Key(ms: t0 + 300, val: -20, curve: .strain),
            Key(ms: t0 + 440, val: -18.6, curve: .breakaway), Key(ms: t0 + 640, val: -10.2, curve: .linear),
            Key(ms: t0 + 720, val: -9.5, curve: .slip), Key(ms: t0 + 920, val: -2.6, curve: .seat),
            Key(ms: t0 + 1060, val: 0, curve: .linear),
        ]
    }

    static let workingWrench: [Key<Double>] =
        fastPair(0) + slowStroke(2300) + slowStroke(3420) + fastPair(5400) + slowStroke(8100) + slowStroke(9220)
        + [Key(ms: workingCycleMs, val: 0, curve: .linear)]

    private static let workingGazeData: (eyes: [Key<VecVal>], head: [Key<HeadVal>]) = {
        enum Gaze { case c, ul, ur }
        let gazes: [(Double, Gaze)] = [(1260, .ul), (1860, .c), (6460, .ur), (7060, .ul), (7680, .c)]
        func dir(_ g: Gaze) -> (Double, Double) {
            switch g { case .c: (0, 0); case .ul: (-1.3, -1.15); case .ur: (1.3, -1.15) }
        }
        func tilt(_ g: Gaze) -> Double { switch g { case .c: 0; case .ul: -2; case .ur: 2 } }
        var eyes: [Key<VecVal>] = [Key(ms: 0, val: VecVal(x: 0, y: 0), curve: .linear)]
        var head: [Key<HeadVal>] = [Key(ms: 0, val: restHead, curve: .linear)]
        var h = restHead
        var rel = VecVal(x: 0, y: 0)
        var prev = Gaze.c
        for (t, to) in gazes {
            let (gx, gy) = dir(to)
            let sac: Double = to == .c ? 150 : 130
            let turn: Double = to == .c ? 240 : (prev == .c ? 300 : 340)
            let next = HeadVal(x: gx * 0.4, y: gy * 0.4, r: tilt(to))
            let landed = VecVal(x: gx - h.x, y: gy - h.y)
            let held = VecVal(x: gx - next.x, y: gy - next.y)
            eyes.append(Key(ms: t, val: rel, curve: .saccade))
            eyes.append(Key(ms: t + sac, val: landed, curve: .head))
            eyes.append(Key(ms: t + sac + turn, val: held, curve: .linear))
            head.append(Key(ms: t + sac, val: h, curve: .head))
            head.append(Key(ms: t + sac + turn, val: next, curve: .linear))
            h = next; rel = held; prev = to
        }
        eyes.append(Key(ms: workingCycleMs, val: rel, curve: .linear))
        head.append(Key(ms: workingCycleMs, val: h, curve: .linear))
        return (eyes, head)
    }()

    static let workingEyes = workingGazeData.eyes
    static let workingHead = workingGazeData.head

    private static func blinkAt(_ b: Double) -> [Key<Double>] {
        [
            Key(ms: b, val: 1, curve: .close), Key(ms: b + 70, val: 0.1, curve: .linear),
            Key(ms: b + 100, val: 0.1, curve: .open), Key(ms: b + 190, val: 1, curve: .linear),
        ]
    }

    static let workingLids: [Key<Double>] = {
        func squint(_ from: Double) -> [Key<Double>] {
            [
                Key(ms: from + 300, val: 1, curve: .ease), Key(ms: from + 460, val: 0.8, curve: .linear),
                Key(ms: from + 2180, val: 0.8, curve: .ease), Key(ms: from + 2340, val: 1, curve: .linear),
            ]
        }
        var blocks: [(Double, [Key<Double>])] = [1030, 4700, 7040, 10500, 10760].map { ($0, blinkAt($0)) }
        blocks += [2300.0, 8100.0].map { ($0 + 300, squint($0)) }
        blocks.sort { $0.0 < $1.0 }
        return [Key(ms: 0, val: 1, curve: .linear)] + blocks.flatMap(\.1) + [Key(ms: workingCycleMs, val: 1, curve: .linear)]
    }()

    static let waitingEyes: [Key<VecVal>] = [
        Key(ms: 0, val: VecVal(x: 0, y: 0), curve: .linear), Key(ms: 1200, val: VecVal(x: 0, y: 0), curve: .saccade),
        Key(ms: 1330, val: VecVal(x: 0.55, y: -0.6), curve: .linear), Key(ms: 2300, val: VecVal(x: 0.55, y: -0.6), curve: .saccade),
        Key(ms: 2450, val: VecVal(x: 0, y: 0), curve: .linear), Key(ms: waitingCycleMs, val: VecVal(x: 0, y: 0), curve: .linear),
    ]
    static let waitingHead: [Key<HeadVal>] = [
        Key(ms: 0, val: restHead, curve: .linear), Key(ms: 1330, val: restHead, curve: .head),
        Key(ms: 1630, val: cockedHead, curve: .linear), Key(ms: 2500, val: cockedHead, curve: .head),
        Key(ms: 2840, val: restHead, curve: .linear), Key(ms: waitingCycleMs, val: restHead, curve: .linear),
    ]
    static let waitingQuestion: [Key<Double>] = [
        Key(ms: 0, val: 0, curve: .linear), Key(ms: 1450, val: 0, curve: .snap),
        Key(ms: 1570, val: 10, curve: .swing), Key(ms: 1750, val: -3, curve: .swing),
        Key(ms: 1910, val: 2, curve: .settle), Key(ms: 2070, val: 0, curve: .linear),
        Key(ms: 2580, val: 0, curve: .snap), Key(ms: 2690, val: 6, curve: .swing),
        Key(ms: 2850, val: -2, curve: .swing), Key(ms: 2990, val: 1, curve: .settle),
        Key(ms: 3130, val: 0, curve: .linear), Key(ms: waitingCycleMs, val: 0, curve: .linear),
    ]
    static let waitingLids: [Key<Double>] =
        [Key(ms: 0, val: 1, curve: .linear)] + blinkAt(3100) + blinkAt(4300) + [Key(ms: waitingCycleMs, val: 1, curve: .linear)]

    private static func dotHop(_ t0: Double) -> [Key<Double>] {
        [
            Key(ms: 0, val: 0, curve: .linear), Key(ms: t0, val: 0, curve: .whip),
            Key(ms: t0 + 110, val: -0.7, curve: .settle), Key(ms: t0 + 260, val: 0, curve: .linear),
            Key(ms: waitingCycleMs, val: 0, curve: .linear),
        ]
    }
    static let waitingDot0 = dotHop(500)
    static let waitingDot1 = dotHop(590)
    static let waitingDot2 = dotHop(680)

    static let doneHead: [Key<HeadVal>] = [
        Key(ms: 0, val: restHead, curve: .linear), Key(ms: 2000, val: restHead, curve: .swing),
        Key(ms: 2300, val: HeadVal(x: 0, y: -0.25, r: -2.5), curve: .swing),
        Key(ms: 2650, val: HeadVal(x: 0, y: -0.1, r: 2), curve: .settle),
        Key(ms: 3000, val: restHead, curve: .linear), Key(ms: 5000, val: restHead, curve: .ease),
        Key(ms: 5080, val: HeadVal(x: 0, y: 0.12, r: 0), curve: .whip),
        Key(ms: 5220, val: HeadVal(x: 0, y: -0.38, r: 0), curve: .swing),
        Key(ms: 5340, val: HeadVal(x: 0, y: 0.08, r: 0), curve: .whip),
        Key(ms: 5460, val: HeadVal(x: 0, y: -0.28, r: 0), curve: .swing),
        Key(ms: 5580, val: HeadVal(x: 0, y: 0.06, r: 0), curve: .settle),
        Key(ms: 5720, val: restHead, curve: .linear), Key(ms: doneCycleMs, val: restHead, curve: .linear),
    ]
    static let doneJoy: [Key<Double>] = {
        func land(_ t: Double) -> [Key<Double>] {
            [Key(ms: t - 40, val: 1, curve: .close), Key(ms: t, val: 0.85, curve: .open), Key(ms: t + 90, val: 1, curve: .linear)]
        }
        return [
            Key(ms: 0, val: 1, curve: .linear), Key(ms: 2000, val: 1, curve: .ease),
            Key(ms: 2250, val: 0.82, curve: .ease), Key(ms: 2800, val: 0.82, curve: .ease),
            Key(ms: 3050, val: 1, curve: .linear),
        ] + land(5080) + land(5340) + land(5580) + [Key(ms: doneCycleMs, val: 1, curve: .linear)]
    }()

    static let failedHead: [Key<HeadVal>] = [
        Key(ms: 0, val: restHead, curve: .linear), Key(ms: 2400, val: restHead, curve: .ease),
        Key(ms: 3100, val: HeadVal(x: 0, y: 0.35, r: 1.5), curve: .linear),
        Key(ms: 4000, val: HeadVal(x: 0, y: 0.35, r: 1.5), curve: .ease),
        Key(ms: 4700, val: restHead, curve: .linear), Key(ms: failedCycleMs, val: restHead, curve: .linear),
    ]
    static let failedEyes: [Key<VecVal>] = [
        Key(ms: 0, val: VecVal(x: 0, y: 0), curve: .linear), Key(ms: 2500, val: VecVal(x: 0, y: 0), curve: .ease),
        Key(ms: 3100, val: VecVal(x: -0.4, y: 0.25), curve: .linear), Key(ms: 4000, val: VecVal(x: -0.4, y: 0.25), curve: .ease),
        Key(ms: 4600, val: VecVal(x: 0, y: 0), curve: .linear), Key(ms: failedCycleMs, val: VecVal(x: 0, y: 0), curve: .linear),
    ]
    static let failedSad: [Key<Double>] = [
        Key(ms: 0, val: 1, curve: .linear), Key(ms: 5400, val: 1, curve: .close),
        Key(ms: 5520, val: 0.1, curve: .linear), Key(ms: 5600, val: 0.1, curve: .open),
        Key(ms: 5800, val: 1, curve: .linear), Key(ms: failedCycleMs, val: 1, curve: .linear),
    ]

    static let doneBeatHead: [Key<HeadVal>] = [
        Key(ms: 0, val: restHead, curve: .linear), Key(ms: 60, val: restHead, curve: .whip),
        Key(ms: 200, val: HeadVal(x: 0, y: -0.7, r: 0), curve: .swing),
        Key(ms: 380, val: HeadVal(x: 0, y: 0.12, r: 0), curve: .settle),
        Key(ms: 520, val: restHead, curve: .linear),
    ]
    static let failedBeatHead: [Key<HeadVal>] = [
        Key(ms: 0, val: restHead, curve: .linear), Key(ms: 60, val: restHead, curve: .snap),
        Key(ms: 140, val: HeadVal(x: 0, y: 0, r: -4), curve: .swing),
        Key(ms: 240, val: HeadVal(x: 0, y: 0, r: 3.5), curve: .swing),
        Key(ms: 340, val: HeadVal(x: 0, y: 0, r: -2), curve: .swing),
        Key(ms: 440, val: HeadVal(x: 0, y: 0, r: 0.8), curve: .settle),
        Key(ms: 560, val: restHead, curve: .linear),
    ]
}

enum AgentCurves: Sendable {
    case linear, snap, swing, settle, whip, ease, strain, breakaway, slip, seat, saccade, head, close, open
    case motionSettle, swapIn, swapDraw

    func eval(_ x: Double) -> Double {
        if x <= 0 { return 0 }
        if x >= 1 { return 1 }
        switch self {
        case .linear: return x
        case .snap: return bezier(0.2, 0.9, 0.3, 1.0, x)
        case .swing: return bezier(0.45, 0.0, 0.3, 1.0, x)
        case .settle: return bezier(0.3, 0.0, 0.25, 1.0, x)
        case .whip: return bezier(0.2, 0.85, 0.35, 1.0, x)
        case .ease: return bezier(0.4, 0.0, 0.4, 1.0, x)
        case .strain: return bezier(0.55, 0.0, 0.85, 0.45, x)
        case .breakaway: return bezier(0.25, 0.55, 0.4, 1.0, x)
        case .slip: return bezier(0.35, 0.45, 0.5, 0.9, x)
        case .seat: return bezier(0.3, 0.11, 0.3, 1.0, x)
        case .saccade: return bezier(0.3, 0.0, 0.15, 1.0, x)
        case .head: return bezier(0.4, 0.0, 0.2, 1.0, x)
        case .close: return bezier(0.4, 0.0, 1.0, 1.0, x)
        case .open: return bezier(0.0, 0.0, 0.2, 1.0, x)
        case .motionSettle, .swapDraw: return bezier(0.2, 0.8, 0.2, 1.0, x)
        case .swapIn: return bezier(0.3, 1.35, 0.5, 1.0, x)
        }
    }

    private func bezier(_ x1: Double, _ y1: Double, _ x2: Double, _ y2: Double, _ x: Double) -> Double {
        var lo = 0.0, hi = 1.0
        for _ in 0..<16 {
            let m = (lo + hi) * 0.5
            let inv = 1.0 - m
            let bx = 3 * inv * inv * m * x1 + 3 * inv * m * m * x2 + m * m * m
            if bx < x { lo = m } else { hi = m }
        }
        let u = (lo + hi) * 0.5
        let inv = 1.0 - u
        return 3 * inv * inv * u * y1 + 3 * inv * u * u * y2 + u * u * u
    }
}
