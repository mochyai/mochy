import Foundation
import SwiftUI

// MARK: - Streaming Trailing Marker Holder (holdTrailingMarker.ts)

/// Holds incomplete trailing Markdown markers (fence ticks, setext dashes/equals, unclosed links/images)
/// while streaming so rendered blocks do not flicker or reshape prematurely.
enum MarkdownTrailingMarkerHolder {
    private static func compileRegex(
        _ pattern: String,
        options: NSRegularExpression.Options = []
    ) -> NSRegularExpression? {
        do {
            return try NSRegularExpression(pattern: pattern, options: options)
        } catch {
            assertionFailure("Invalid markdown trailing marker regex: \(error)")
            return nil
        }
    }

    private static let trailingMarkerRegex = compileRegex(#"(\n[ \t>]*)(?:`+|~+|-+|=+)[ \t]*$"#)
    private static let openLinkRegex = compileRegex(#"(!?)\[([^\[\]\n]*)\]\([^)\s]*$"#)
    private static let openRefImageRegex = compileRegex(#"!\[([^\[\]\n]*)\]\[[^\]\n]*$"#)
    private static let pendingImageAltRegex = compileRegex(#"!\[([^\[\]\n]*)\]$"#)
    private static let fenceRegex = compileRegex(#"^[ \t>]*(?:```|~~~)"#, options: [.anchorsMatchLines])

    static func hold(_ text: String, live: Bool) -> String {
        guard live, !text.isEmpty else { return text }
        var held = text
        if let regex = trailingMarkerRegex {
            let range = NSRange(held.startIndex..., in: held)
            held = regex.stringByReplacingMatches(in: held, range: range, withTemplate: "$1")
        }
        return stripOpenLinkIfOutsideCode(held)
    }

    private static func stripOpenLinkIfOutsideCode(_ text: String) -> String {
        let nsRange = NSRange(text.startIndex..., in: text)

        let match: NSTextCheckingResult?
        let isImage: Bool
        let linkText: String

        if let m = openLinkRegex?.firstMatch(in: text, range: nsRange) {
            match = m
            let bangRange = Range(m.range(at: 1), in: text)
            isImage = bangRange.map { !text[$0].isEmpty } ?? false
            let txtRange = Range(m.range(at: 2), in: text)
            linkText = txtRange.map { String(text[$0]) } ?? ""
        } else if let m = openRefImageRegex?.firstMatch(in: text, range: nsRange) {
            match = m
            isImage = true
            linkText = ""
        } else if let m = pendingImageAltRegex?.firstMatch(in: text, range: nsRange) {
            match = m
            isImage = true
            linkText = ""
        } else {
            return text
        }

        guard let m = match, let fullRange = Range(m.range, in: text) else { return text }
        let before = String(text[..<fullRange.lowerBound])

        if let fenceRegex {
            let beforeRange = NSRange(before.startIndex..., in: before)
            let fenceCount = fenceRegex.numberOfMatches(in: before, range: beforeRange)
            if fenceCount % 2 == 1 { return text }
        }

        let lastLine: Substring
        if let lastNL = before.lastIndex(of: "\n") {
            lastLine = before[before.index(after: lastNL)...]
        } else {
            lastLine = before[...]
        }
        let backtickCount = lastLine.reduce(0) { $0 + ($1 == "`" ? 1 : 0) }
        if backtickCount % 2 == 1 { return text }

        return before + (isImage ? "" : linkText)
    }
}

// MARK: - Stream Cursor (`.stream-cursor`, 2x15pt + 748ms 4-stage exit)

/// Live streaming caret matching `useStreamCursor.ts` and `animations.css`:
/// - Steady while typing, soft `1.06s` blink while idle, `3pt` glowing bar when stalled.
/// - Natural finish runs the exact `748ms` 4-stage exit:
///   220ms bottom-anchored collapse to 2x2 dot -> 198ms grow 1.35x -> 198ms settle 1.0x -> 132ms shrink to 0.
/// - Tool handoff fades smoothly via `MochyMotion.fade`.
struct StreamCursorView: View {
    enum Phase: Equatable {
        case typing
        case idle
        case stalled
        case exiting
        case handingOff
    }

    var phase: Phase = .idle
    var muted: Bool = false

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var exitStartDate: Date?
    @State private var handoffHidden = false

    private static let totalExitDuration: TimeInterval = 0.748

    private var baseColor: Color {
        if phase == .stalled {
            return tokens.isDark ? Color(hue: 245.0 / 360.0, saturation: 0.95, brightness: 0.92) : tokens.accent
        }
        return muted ? tokens.ink3 : tokens.ink
    }

    var body: some View {
        Group {
            switch phase {
            case .typing:
                caretBar(width: 2, height: 15, opacity: 1.0)
            case .idle:
                if reduceMotion {
                    caretBar(width: 2, height: 15, opacity: 1.0)
                } else {
                    TimelineView(.animation) { ctx in
                        let p = ctx.date.timeIntervalSinceReferenceDate
                            .truncatingRemainder(dividingBy: 1.06) / 1.06
                        let op: Double = p < 0.45 ? 1.0 : (p < 0.60 ? (1.0 - (p - 0.45) / 0.15) : (p < 0.85 ? 0.0 : (p - 0.85) / 0.15))
                        caretBar(width: 2, height: 15, opacity: max(0.08, op))
                    }
                }
            case .stalled:
                if reduceMotion {
                    stalledBar(scaleY: 1.0, opacity: 1.0)
                } else {
                    TimelineView(.animation) { ctx in
                        let phase = ctx.date.timeIntervalSinceReferenceDate
                            .truncatingRemainder(dividingBy: 1.4) / 1.4
                        let wave = 0.5 - 0.5 * cos(phase * 2.0 * .pi)
                        stalledBar(scaleY: 0.85 + 0.15 * wave, opacity: 0.35 + 0.65 * wave)
                    }
                }
            case .exiting:
                if reduceMotion {
                    EmptyView()
                } else {
                    TimelineView(.animation) { ctx in
                        let elapsed = max(0, ctx.date.timeIntervalSince(exitStartDate ?? ctx.date))
                        exitingCaret(elapsed: elapsed)
                    }
                }
            case .handingOff:
                caretBar(width: 2, height: 15, opacity: handoffHidden ? 0 : 1)
                    .onAppear {
                        if reduceMotion {
                            handoffHidden = true
                        } else {
                            withAnimation(MochyMotion.fade) {
                                handoffHidden = true
                            }
                        }
                    }
            }
        }
        .onAppear {
            if phase == .exiting { exitStartDate = Date() }
        }
        .onChange(of: phase) { _, newPhase in
            if newPhase == .exiting {
                exitStartDate = Date()
            } else if newPhase != .handingOff {
                handoffHidden = false
            }
        }
        .accessibilityHidden(true)
    }

    private func caretBar(width: CGFloat, height: CGFloat, opacity: Double) -> some View {
        RoundedRectangle(cornerRadius: width * 0.5, style: .continuous)
            .fill(baseColor)
            .frame(width: width, height: height)
            .opacity(opacity)
    }

    private func stalledBar(scaleY: CGFloat, opacity: Double) -> some View {
        RoundedRectangle(cornerRadius: 1.5, style: .continuous)
            .fill(baseColor)
            .frame(width: 3, height: 15)
            .scaleEffect(x: 1.0, y: scaleY, anchor: .center)
            .opacity(opacity)
            .shadow(color: tokens.isDark ? Color.white.opacity(0.65) : tokens.accent.opacity(0.45), radius: tokens.isDark ? 2 : 3)
            .shadow(color: tokens.isDark ? tokens.accent.opacity(0.85) : .clear, radius: tokens.isDark ? 4.5 : 0)
    }

    @ViewBuilder
    private func exitingCaret(elapsed: TimeInterval) -> some View {
        let u = min(1.0, elapsed / Self.totalExitDuration)
        // Stage 1: 0 -> 0.2941 (220ms): collapse height 15 -> 2 anchored at bottom
        // Stage 2: 0.2941 -> 0.5588 (198ms): dot scales 1.0 -> 1.35
        // Stage 3: 0.5588 -> 0.8235 (198ms): dot scales 1.35 -> 1.0
        // Stage 4: 0.8235 -> 1.0 (132ms): scale 1.0 -> 0, opacity 1.0 -> 0
        if u >= 1.0 {
            Color.clear.frame(width: 2, height: 15)
        } else if u < 0.2941 {
            let t = u / 0.2941
            let h = 15.0 - 13.0 * t
            VStack(spacing: 0) {
                Spacer(minLength: 0)
                RoundedRectangle(cornerRadius: 1, style: .continuous)
                    .fill(baseColor)
                    .frame(width: 2, height: h)
            }
            .frame(width: 2, height: 15)
        } else {
            let (scale, op): (CGFloat, Double) = {
                if u < 0.5588 {
                    let t = (u - 0.2941) / (0.5588 - 0.2941)
                    return (1.0 + 0.35 * t, 1.0)
                } else if u < 0.8235 {
                    let t = (u - 0.5588) / (0.8235 - 0.5588)
                    return (1.35 - 0.35 * t, 1.0)
                } else {
                    let t = (u - 0.8235) / (1.0 - 0.8235)
                    return (max(0.01, 1.0 - t), max(0.0, 1.0 - t))
                }
            }()
            VStack(spacing: 0) {
                Spacer(minLength: 0)
                Circle()
                    .fill(baseColor)
                    .frame(width: 2, height: 2)
                    .scaleEffect(scale)
                    .opacity(op)
            }
            .frame(width: 2, height: 15)
        }
    }
}
