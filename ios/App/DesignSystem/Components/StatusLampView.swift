import SwiftUI

/// Emissive status lamp matching `web/src/assets/styles/utilities/lamp.css` and `motion.md` §4.
/// Default size is `6pt` (`.ms-lamp`), pass `size: 8` for `.ms-lamp-lg`.
/// `.idle` draws a `1.5pt` hollow ring (`ink3`) instead of a filled dot so off reads without color.
/// Static lamps have no halo; only `.running` breathes its soft glow at 1.8s (0.25 <-> 1.0),
/// holding a steady 0.6 glow when Reduce Motion is enabled.
public struct StatusLampView: View {
    public enum Kind: Equatable, Sendable {
        case ok
        case running
        case waiting
        case warn
        case error
        case idle
    }

    public let kind: Kind
    public var size: CGFloat

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var breathingHigh = false

    public init(kind: Kind, size: CGFloat = 6) {
        self.kind = kind
        self.size = size
    }

    public var body: some View {
        Group {
            if kind == .idle {
                Circle()
                    .strokeBorder(tokens.ink3, lineWidth: 1.5)
            } else {
                Circle()
                    .fill(coreColor)
            }
        }
        .frame(width: size, height: size)
        .background {
            if kind == .running {
                Circle()
                    .fill(tokens.lampRunGlow)
                    .frame(width: size * 2.2, height: size * 2.2)
                    .blur(radius: 3)
                    .opacity(reduceMotion ? 0.6 : (breathingHigh ? 1.0 : 0.25))
                    .allowsHitTesting(false)
            }
        }
        .onAppear {
            startBreathingIfNeeded()
        }
        .onChange(of: kind) { _, _ in
            startBreathingIfNeeded()
        }
        .onChange(of: reduceMotion) { _, _ in
            startBreathingIfNeeded()
        }
        .accessibilityHidden(true)
    }

    private var coreColor: Color {
        switch kind {
        case .ok: tokens.lampOk
        case .running: tokens.lampRun
        case .waiting: tokens.accent
        case .warn: tokens.lampWarn
        case .error: tokens.lampErr
        case .idle: tokens.ink3
        }
    }

    private func startBreathingIfNeeded() {
        guard kind == .running, !reduceMotion else {
            breathingHigh = false
            return
        }
        breathingHigh = false
        withAnimation(.easeInOut(duration: 0.9).repeatForever(autoreverses: true)) {
            breathingHigh = true
        }
    }
}

/// Compact 2x8pt vertical status tick for tool call headers matching `tool-call.css`.
/// Only `.running` breathes its `lampRunGlow` halo at 1.8s (0.25 <-> 1.0), holding steady 0.6
/// when Reduce Motion is enabled.
public struct ToolStatusTickView: View {
    public enum Status: Equatable, Sendable {
        case running
        case done
        case error
        case aborted
        case waiting
    }

    public let status: Status

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var breathingHigh = false

    public init(status: Status) {
        self.status = status
    }

    public var body: some View {
        ZStack {
            if status == .running {
                RoundedRectangle(cornerRadius: 2, style: .continuous)
                    .fill(tokens.lampRunGlow)
                    .frame(width: 2, height: 8)
                    .shadow(color: tokens.lampRunGlow, radius: 3, x: 0, y: 0)
                    .blur(radius: 1.5)
                    .opacity(reduceMotion ? 0.6 : (breathingHigh ? 1.0 : 0.25))
            }

            RoundedRectangle(cornerRadius: 2, style: .continuous)
                .fill(coreColor)
                .frame(width: 2, height: 8)
                .opacity(status == .aborted ? 0.6 : 1.0)
        }
        .frame(width: 10, height: 16)
        .animation(reduceMotion ? nil : MochyMotion.fade, value: status)
        .onAppear {
            startBreathingIfNeeded()
        }
        .onChange(of: status) { _, _ in
            startBreathingIfNeeded()
        }
        .onChange(of: reduceMotion) { _, _ in
            startBreathingIfNeeded()
        }
        .accessibilityHidden(true)
    }

    private var coreColor: Color {
        switch status {
        case .running: tokens.lampRun
        case .done: tokens.ok
        case .error: tokens.lampErr
        case .aborted: tokens.ink3
        case .waiting: tokens.accent
        }
    }

    private func startBreathingIfNeeded() {
        guard status == .running, !reduceMotion else {
            breathingHigh = false
            return
        }
        breathingHigh = false
        withAnimation(.easeInOut(duration: 0.9).repeatForever(autoreverses: true)) {
            breathingHigh = true
        }
    }
}

/// 12x12pt running spinner arc fallback used in sidebar rows when `conversationRunningHalo == false`.
/// Matches `ConversationSidebarItem.vue` & `lamp.css`: `--run-ink` in light, `--lamp-run` in dark.
public struct MochyRunningSpinnerArcView: View {
    public let size: CGFloat

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    public init(size: CGFloat = 12) {
        self.size = size
    }

    public var body: some View {
        let strokeColor = tokens.isDark ? tokens.lampRun : tokens.runInk
        Group {
            if reduceMotion {
                arc(color: strokeColor, angle: .zero)
            } else {
                TimelineView(.animation) { timeline in
                    let turns = timeline.date.timeIntervalSinceReferenceDate / 0.85
                    let degrees = turns.truncatingRemainder(dividingBy: 1.0) * 360.0
                    arc(color: strokeColor, angle: .degrees(degrees))
                }
            }
        }
        .frame(width: size, height: size)
        .accessibilityLabel("运行中")
    }

    private func arc(color: Color, angle: Angle) -> some View {
        Circle()
            .trim(from: 0.0, to: 0.72)
            .stroke(color, style: StrokeStyle(lineWidth: 1.5, lineCap: .round))
            .rotationEffect(angle)
    }
}
