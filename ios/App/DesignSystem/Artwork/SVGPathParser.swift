import Foundation
import os
import SwiftUI

/// Lightweight, thread-safe SVG `d` path parser supporting all SVG 1.1 path commands
/// (`M/m`, `L/l`, `H/h`, `V/v`, `C/c`, `S/s`, `Q/q`, `T/t`, `A/a`, `Z/z`) with memoization.
enum SVGPathParser {
    private static let cache = OSAllocatedUnfairLock<[String: Path]>(initialState: [:])

    static func path(for d: String) -> Path {
        if let hit = cache.withLock({ $0[d] }) {
            return hit
        }
        let parsed = parse(d)
        cache.withLock { $0[d] = parsed }
        return parsed
    }

    private static func parse(_ d: String) -> Path {
        var scanner = Scanner(d)
        var path = Path()
        var current = CGPoint.zero
        var subpathStart = CGPoint.zero
        var lastCubicControl: CGPoint?
        var lastQuadControl: CGPoint?
        var command: UInt8 = 0

        while scanner.skipSeparators() {
            if let nextCmd = scanner.peekCommand() {
                scanner.advance()
                command = nextCmd
            } else if command == 0 {
                break
            }

            let isRel = command >= UInt8(ascii: "a")
            let upper = isRel ? (command - 32) : command

            switch upper {
            case UInt8(ascii: "M"):
                guard let x = scanner.readNumber(), let y = scanner.readNumber() else { return path }
                current = isRel ? CGPoint(x: current.x + x, y: current.y + y) : CGPoint(x: x, y: y)
                subpathStart = current
                path.move(to: current)
                lastCubicControl = nil
                lastQuadControl = nil
                // Subsequent coordinate pairs after M/m are implicit L/l.
                command = isRel ? UInt8(ascii: "l") : UInt8(ascii: "L")

            case UInt8(ascii: "L"):
                guard let x = scanner.readNumber(), let y = scanner.readNumber() else { return path }
                current = isRel ? CGPoint(x: current.x + x, y: current.y + y) : CGPoint(x: x, y: y)
                path.addLine(to: current)
                lastCubicControl = nil
                lastQuadControl = nil

            case UInt8(ascii: "H"):
                guard let x = scanner.readNumber() else { return path }
                current = CGPoint(x: isRel ? current.x + x : x, y: current.y)
                path.addLine(to: current)
                lastCubicControl = nil
                lastQuadControl = nil

            case UInt8(ascii: "V"):
                guard let y = scanner.readNumber() else { return path }
                current = CGPoint(x: current.x, y: isRel ? current.y + y : y)
                path.addLine(to: current)
                lastCubicControl = nil
                lastQuadControl = nil

            case UInt8(ascii: "C"):
                guard let x1 = scanner.readNumber(), let y1 = scanner.readNumber(),
                      let x2 = scanner.readNumber(), let y2 = scanner.readNumber(),
                      let x = scanner.readNumber(), let y = scanner.readNumber() else { return path }
                let c1 = isRel ? CGPoint(x: current.x + x1, y: current.y + y1) : CGPoint(x: x1, y: y1)
                let c2 = isRel ? CGPoint(x: current.x + x2, y: current.y + y2) : CGPoint(x: x2, y: y2)
                let end = isRel ? CGPoint(x: current.x + x, y: current.y + y) : CGPoint(x: x, y: y)
                path.addCurve(to: end, control1: c1, control2: c2)
                lastCubicControl = c2
                lastQuadControl = nil
                current = end

            case UInt8(ascii: "S"):
                guard let x2 = scanner.readNumber(), let y2 = scanner.readNumber(),
                      let x = scanner.readNumber(), let y = scanner.readNumber() else { return path }
                let c1 = lastCubicControl.map {
                    CGPoint(x: 2 * current.x - $0.x, y: 2 * current.y - $0.y)
                } ?? current
                let c2 = isRel ? CGPoint(x: current.x + x2, y: current.y + y2) : CGPoint(x: x2, y: y2)
                let end = isRel ? CGPoint(x: current.x + x, y: current.y + y) : CGPoint(x: x, y: y)
                path.addCurve(to: end, control1: c1, control2: c2)
                lastCubicControl = c2
                lastQuadControl = nil
                current = end

            case UInt8(ascii: "Q"):
                guard let x1 = scanner.readNumber(), let y1 = scanner.readNumber(),
                      let x = scanner.readNumber(), let y = scanner.readNumber() else { return path }
                let c = isRel ? CGPoint(x: current.x + x1, y: current.y + y1) : CGPoint(x: x1, y: y1)
                let end = isRel ? CGPoint(x: current.x + x, y: current.y + y) : CGPoint(x: x, y: y)
                path.addQuadCurve(to: end, control: c)
                lastQuadControl = c
                lastCubicControl = nil
                current = end

            case UInt8(ascii: "T"):
                guard let x = scanner.readNumber(), let y = scanner.readNumber() else { return path }
                let c = lastQuadControl.map {
                    CGPoint(x: 2 * current.x - $0.x, y: 2 * current.y - $0.y)
                } ?? current
                let end = isRel ? CGPoint(x: current.x + x, y: current.y + y) : CGPoint(x: x, y: y)
                path.addQuadCurve(to: end, control: c)
                lastQuadControl = c
                lastCubicControl = nil
                current = end

            case UInt8(ascii: "A"):
                guard let rx = scanner.readNumber(), let ry = scanner.readNumber(),
                      let rot = scanner.readNumber(),
                      let largeArc = scanner.readFlag(), let sweep = scanner.readFlag(),
                      let x = scanner.readNumber(), let y = scanner.readNumber() else { return path }
                let end = isRel ? CGPoint(x: current.x + x, y: current.y + y) : CGPoint(x: x, y: y)
                addSVGArc(
                    to: &path, from: current, to: end,
                    rx: abs(rx), ry: abs(ry), xAxisRotationDeg: rot,
                    largeArc: largeArc, sweep: sweep
                )
                current = end
                lastCubicControl = nil
                lastQuadControl = nil

            case UInt8(ascii: "Z"):
                path.closeSubpath()
                current = subpathStart
                lastCubicControl = nil
                lastQuadControl = nil
                command = 0

            default:
                return path
            }
        }
        return path
    }

    // W3C SVG 1.1 Appendix F.6.5/F.6.6 endpoint-to-center elliptical arc -> cubic Bezier segments.
    private static func addSVGArc(
        to path: inout Path,
        from p1: CGPoint,
        to p2: CGPoint,
        rx rawRx: CGFloat,
        ry rawRy: CGFloat,
        xAxisRotationDeg: CGFloat,
        largeArc: Bool,
        sweep: Bool
    ) {
        if p1 == p2 { return }
        if rawRx < 1e-6 || rawRy < 1e-6 {
            path.addLine(to: p2)
            return
        }
        let phi = Double(xAxisRotationDeg) * .pi / 180.0
        let cosPhi = cos(phi), sinPhi = sin(phi)
        let dx2 = Double(p1.x - p2.x) * 0.5
        let dy2 = Double(p1.y - p2.y) * 0.5
        let x1p = cosPhi * dx2 + sinPhi * dy2
        let y1p = -sinPhi * dx2 + cosPhi * dy2

        var rx = Double(rawRx), ry = Double(rawRy)
        let lambda = (x1p * x1p) / (rx * rx) + (y1p * y1p) / (ry * ry)
        if lambda > 1.0 {
            let s = sqrt(lambda)
            rx *= s
            ry *= s
        }

        let rx2 = rx * rx, ry2 = ry * ry
        let x1p2 = x1p * x1p, y1p2 = y1p * y1p
        let num = max(0.0, rx2 * ry2 - rx2 * y1p2 - ry2 * x1p2)
        let den = rx2 * y1p2 + ry2 * x1p2
        let coef = (largeArc == sweep ? -1.0 : 1.0) * (den > 1e-12 ? sqrt(num / den) : 0.0)
        let cxp = coef * (rx * y1p / ry)
        let cyp = coef * -(ry * x1p / rx)

        let cx = cosPhi * cxp - sinPhi * cyp + Double(p1.x + p2.x) * 0.5
        let cy = sinPhi * cxp + cosPhi * cyp + Double(p1.y + p2.y) * 0.5

        func vecAngle(_ ux: Double, _ uy: Double, _ vx: Double, _ vy: Double) -> Double {
            let dot = ux * vx + uy * vy
            let mag = sqrt((ux * ux + uy * uy) * (vx * vx + vy * vy))
            let cosVal = min(1.0, max(-1.0, mag > 1e-12 ? dot / mag : 1.0))
            let sign = (ux * vy - uy * vx) < 0 ? -1.0 : 1.0
            return sign * acos(cosVal)
        }

        let ux = (x1p - cxp) / rx, uy = (y1p - cyp) / ry
        let vx = (-x1p - cxp) / rx, vy = (-y1p - cyp) / ry
        let theta1 = vecAngle(1, 0, ux, uy)
        var dTheta = vecAngle(ux, uy, vx, vy)
        if !sweep && dTheta > 0 { dTheta -= 2 * .pi }
        if sweep && dTheta < 0 { dTheta += 2 * .pi }

        let segments = max(1, Int(ceil(abs(dTheta) / (.pi * 0.5))))
        let delta = dTheta / Double(segments)
        let alpha = (4.0 / 3.0) * tan(delta * 0.25)

        func mapPt(_ ex: Double, _ ey: Double) -> CGPoint {
            CGPoint(x: cx + cosPhi * ex * rx - sinPhi * ey * ry, y: cy + sinPhi * ex * rx + cosPhi * ey * ry)
        }

        var t = theta1
        for _ in 0..<segments {
            let t2 = t + delta
            let cos1 = cos(t), sin1 = sin(t)
            let cos2 = cos(t2), sin2 = sin(t2)
            let c1 = mapPt(cos1 - alpha * sin1, sin1 + alpha * cos1)
            let c2 = mapPt(cos2 + alpha * sin2, sin2 - alpha * cos2)
            let end = mapPt(cos2, sin2)
            path.addCurve(to: end, control1: c1, control2: c2)
            t = t2
        }
    }

    private struct Scanner {
        private let bytes: [UInt8]
        private var idx: Int = 0

        init(_ s: String) { self.bytes = Array(s.utf8) }

        mutating func skipSeparators() -> Bool {
            while idx < bytes.count {
                let b = bytes[idx]
                if b == 32 || b == 9 || b == 10 || b == 13 || b == 44 { idx += 1 } else { break }
            }
            return idx < bytes.count
        }

        func peekCommand() -> UInt8? {
            guard idx < bytes.count else { return nil }
            let b = bytes[idx]
            let isUpper = b >= UInt8(ascii: "A") && b <= UInt8(ascii: "Z")
            let isLower = b >= UInt8(ascii: "a") && b <= UInt8(ascii: "z")
            return (isUpper || isLower) ? b : nil
        }

        mutating func advance() { idx += 1 }

        mutating func readFlag() -> Bool? {
            guard skipSeparators() else { return nil }
            let b = bytes[idx]
            guard b == UInt8(ascii: "0") || b == UInt8(ascii: "1") else { return nil }
            idx += 1
            return b == UInt8(ascii: "1")
        }

        mutating func readNumber() -> CGFloat? {
            guard skipSeparators() else { return nil }
            let start = idx
            if idx < bytes.count && (bytes[idx] == UInt8(ascii: "+") || bytes[idx] == UInt8(ascii: "-")) {
                idx += 1
            }
            var hasDigits = false
            while idx < bytes.count && bytes[idx] >= UInt8(ascii: "0") && bytes[idx] <= UInt8(ascii: "9") {
                hasDigits = true
                idx += 1
            }
            if idx < bytes.count && bytes[idx] == UInt8(ascii: ".") {
                idx += 1
                while idx < bytes.count && bytes[idx] >= UInt8(ascii: "0") && bytes[idx] <= UInt8(ascii: "9") {
                    hasDigits = true
                    idx += 1
                }
            }
            guard hasDigits else { idx = start; return nil }
            if idx < bytes.count && (bytes[idx] == UInt8(ascii: "e") || bytes[idx] == UInt8(ascii: "E")) {
                let expStart = idx
                idx += 1
                if idx < bytes.count && (bytes[idx] == UInt8(ascii: "+") || bytes[idx] == UInt8(ascii: "-")) {
                    idx += 1
                }
                var expDigits = false
                while idx < bytes.count && bytes[idx] >= UInt8(ascii: "0") && bytes[idx] <= UInt8(ascii: "9") {
                    expDigits = true
                    idx += 1
                }
                if !expDigits { idx = expStart }
            }
            let slice = bytes[start..<idx]
            guard let str = String(bytes: slice, encoding: .utf8), let val = Double(str) else { return nil }
            return CGFloat(val)
        }
    }
}
