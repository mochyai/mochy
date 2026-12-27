import MochyCore
import SwiftUI

/// Live writing preview & agent cursor inside running placeholder map nodes
/// matching `ConversationMapLiveWriting.vue` & `ConversationMapPointer.vue` (`MAP-05`).
struct ConversationMapLiveWritingView: View {
    let run: ConversationMapLiveRun
    let liveText: String?

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var cleanedText: String {
        let raw = (liveText ?? "")
            .replacingOccurrences(of: "\\s+", with: " ", options: .regularExpression)
            .trimmingCharacters(in: .whitespacesAndNewlines)
        guard raw.count > 160 else { return raw }
        return String(raw.suffix(160))
    }

    var body: some View {
        if run.status != .running {
            endedHoldHeader
        } else if !cleanedText.isEmpty {
            streamingTextView
        } else {
            skeletonTraceView
        }
    }

    private var endedHoldHeader: some View {
        HStack(spacing: 6) {
            switch run.status {
            case .succeeded:
                MochyHugeicon(.check, size: 12)
                    .foregroundStyle(tokens.okInk)
            case .failed:
                MochyHugeicon(.alertCircle, size: 12)
                    .foregroundStyle(tokens.dangerInk)
            case .cancelled, .interrupted, .running:
                Circle()
                    .fill(tokens.warn)
                    .frame(width: 5, height: 5)
            }
            Text(run.status.label)
                .font(MochyFont.captionMedium)
                .foregroundStyle(tokens.ink2)
            Spacer(minLength: 0)
        }
    }

    private var streamingTextView: some View {
        ZStack(alignment: .bottomTrailing) {
            VStack(alignment: .leading, spacing: 0) {
                Spacer(minLength: 0)
                Text(cleanedText)
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink)
                    .lineSpacing(3)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
            .mask(
                LinearGradient(
                    stops: [
                        .init(color: .clear, location: 0.0),
                        .init(color: .black, location: 0.40),
                        .init(color: .black, location: 1.0),
                    ],
                    startPoint: .top,
                    endPoint: .bottom
                )
            )

            ConversationMapPointerView(rocking: !reduceMotion)
                .offset(x: 4, y: 4)
        }
    }

    private var skeletonTraceView: some View {
        Group {
            if reduceMotion {
                skeletonFrame(phase: 0.72)
            } else {
                TimelineView(.animation) { timeline in
                    let cycle = timeline.date.timeIntervalSinceReferenceDate
                        .truncatingRemainder(dividingBy: 3.6) / 3.6
                    skeletonFrame(phase: cycle)
                }
            }
        }
    }

    private func skeletonFrame(phase: Double) -> some View {
        let widths: [CGFloat] = [1.0, 0.82, 0.56]
        return GeometryReader { geo in
            ZStack(alignment: .topLeading) {
                VStack(alignment: .leading, spacing: 8) {
                    ForEach(0..<3, id: \.self) { idx in
                        let start = Double(idx) * 0.25
                        let barAlpha = barOpacity(phase: phase, start: start)
                        let boxState = boxProgress(phase: phase, start: start)
                        let barW = geo.size.width * widths[idx]
                        ZStack(alignment: .leading) {
                            RoundedRectangle(cornerRadius: 3, style: .continuous)
                                .fill(tokens.ink3.opacity(0.24 * barAlpha))
                                .frame(width: barW, height: 6)

                            if boxState.opacity > 0.01 {
                                RoundedRectangle(cornerRadius: 5, style: .continuous)
                                    .strokeBorder(tokens.accent, lineWidth: 1.5)
                                    .frame(width: max(6, barW * boxState.widthFraction + 6), height: 12)
                                    .offset(x: -3)
                                    .opacity(boxState.opacity)
                            }
                        }
                        .frame(height: 6, alignment: .leading)
                    }
                }
                .padding(.top, 2)

                let tip = pointerPosition(phase: phase, totalWidth: geo.size.width, widths: widths)
                ConversationMapPointerView(rocking: !reduceMotion && phase < 0.60)
                    .offset(x: tip.x, y: tip.y)
            }
        }
    }

    private func barOpacity(phase: Double, start: Double) -> Double {
        if reduceMotion { return 1.0 }
        let fadeInStart = start + 0.10
        let fadeInEnd = start + 0.194
        if phase < fadeInStart { return 0 }
        if phase < fadeInEnd { return (phase - fadeInStart) / (fadeInEnd - fadeInStart) }
        if phase < 0.83 { return 1.0 }
        if phase < 0.92 { return max(0, 1.0 - (phase - 0.83) / 0.09) }
        return 0
    }

    private func boxProgress(phase: Double, start: Double) -> (widthFraction: CGFloat, opacity: Double) {
        if reduceMotion { return (0, 0) }
        if phase < start + 0.005 || phase > start + 0.20 { return (0, 0) }
        if phase < start + 0.061 {
            let t = (phase - (start + 0.005)) / 0.056
            return (CGFloat(min(1, max(0, t))), 1.0)
        }
        if phase < start + 0.10 { return (1.0, 1.0) }
        let fade = 1.0 - (phase - (start + 0.10)) / 0.094
        return (1.0, max(0, fade))
    }

    private func pointerPosition(phase: Double, totalWidth: CGFloat, widths: [CGFloat]) -> CGPoint {
        if reduceMotion {
            return CGPoint(x: totalWidth * widths[2] + 3, y: 28 + 9)
        }
        let lineIdx: Int
        let localStart: Double
        if phase < 0.25 {
            lineIdx = 0; localStart = 0.0
        } else if phase < 0.50 {
            lineIdx = 1; localStart = 0.25
        } else {
            lineIdx = 2; localStart = 0.50
        }
        let rowY = CGFloat(lineIdx) * 14.0
        let targetW = totalWidth * widths[lineIdx] + 3
        let dt = phase - localStart
        if dt < 0.061 {
            let t = CGFloat(min(1, max(0, dt / 0.061)))
            return CGPoint(x: -3 + (targetW + 3) * t, y: rowY + 9 * t)
        }
        return CGPoint(x: targetW, y: rowY + 9)
    }
}

/// Agent writing pointer: 16×16 accent rounded cursor arrow + 30×15 pill tag with 2 white dots.
struct ConversationMapPointerView: View {
    let rocking: Bool

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        ZStack(alignment: .topLeading) {
            Group {
                if rocking && !reduceMotion {
                    TimelineView(.animation) { timeline in
                        let t = timeline.date.timeIntervalSinceReferenceDate
                            .truncatingRemainder(dividingBy: 0.9) / 0.9
                        let deg = sin(t * .pi * 4.0) * 6.0
                        cursorArrow
                            .rotationEffect(.degrees(deg), anchor: .topLeading)
                    }
                } else {
                    cursorArrow
                }
            }

            HStack(spacing: 4.5) {
                Circle().fill(Color.white).frame(width: 3.5, height: 3.5)
                Circle().fill(Color.white).frame(width: 3.5, height: 3.5)
            }
            .frame(width: 30, height: 15)
            .background(tokens.accent, in: Capsule())
            .offset(x: 12, y: 11)
        }
        .frame(width: 0, height: 0, alignment: .topLeading)
        .allowsHitTesting(false)
        .accessibilityHidden(true)
    }

    private var cursorArrow: some View {
        Path { p in
            p.move(to: CGPoint(x: 1, y: 1))
            p.addLine(to: CGPoint(x: 14, y: 6.5))
            p.addLine(to: CGPoint(x: 8.5, y: 8.5))
            p.addLine(to: CGPoint(x: 6.5, y: 14))
            p.closeSubpath()
        }
        .fill(tokens.accent)
        .overlay {
            Path { p in
                p.move(to: CGPoint(x: 1, y: 1))
                p.addLine(to: CGPoint(x: 14, y: 6.5))
                p.addLine(to: CGPoint(x: 8.5, y: 8.5))
                p.addLine(to: CGPoint(x: 6.5, y: 14))
                p.closeSubpath()
            }
            .stroke(tokens.accent, style: StrokeStyle(lineWidth: 1.5, lineJoin: .round))
        }
        .frame(width: 16, height: 16)
    }
}
