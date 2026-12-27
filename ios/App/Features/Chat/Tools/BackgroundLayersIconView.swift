import MochyCore
import SwiftUI

/// Animated 3-layer cycling icon for backgrounded tools matching `BackgroundLayersIcon.vue`
/// and `backgroundLayersArtwork.ts` (14x14pt, 24x24 frame, 1.5pt rounded stroke, 1800ms loop).
struct BackgroundLayersIconView: View {
    let status: ToolStatusTickView.Status
    var size: CGFloat = 14

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var iconColor: Color {
        switch status {
        case .running: tokens.lampRun
        case .done: tokens.ok
        case .error: tokens.dangerInk
        case .aborted: tokens.ink3.opacity(0.6)
        case .waiting: tokens.accent
        }
    }

    var body: some View {
        Group {
            if status == .running && !reduceMotion {
                TimelineView(.animation) { context in
                    let cycle = context.date.timeIntervalSinceReferenceDate
                        .truncatingRemainder(dividingBy: 1.8) / 1.8
                    layersCanvas(progress: cycle)
                }
            } else {
                layersCanvas(progress: 0)
            }
        }
        .frame(width: size, height: size)
        .shadow(
            color: status == .running ? tokens.lampRunGlow : .clear,
            radius: status == .running ? 1.5 : 0
        )
        .accessibilityHidden(true)
    }

    private func layersCanvas(progress: Double) -> some View {
        let isCycling = status == .running && !reduceMotion
        let eased = easeInOutCubic(progress)
        // Each layer moves down one pitch (4.75 units in 24px space); bottom fades out as new top drops in.
        let pitch: CGFloat = 4.5
        let shift: CGFloat = isCycling ? CGFloat(eased) * pitch : 0

        return Canvas { context, canvasSize in
            let s = min(canvasSize.width, canvasSize.height) / 24.0
            let dx = (canvasSize.width - 24.0 * s) * 0.5
            let dy = (canvasSize.height - 24.0 * s) * 0.5
            context.translateBy(x: dx, y: dy)
            context.scaleBy(x: s, y: s)

            let strokeStyle = StrokeStyle(lineWidth: 1.5, lineCap: .round, lineJoin: .round)

            if isCycling {
                // Incoming top diamond fading in from above
                let incomingAlpha = min(1.0, eased * 1.4)
                drawSheet(in: &context, yOffset: -pitch + shift, opacity: incomingAlpha, closed: true, style: strokeStyle)
                // Existing top -> middle
                drawSheet(in: &context, yOffset: shift, opacity: 1.0, closed: true, style: strokeStyle)
                // Existing middle -> bottom
                drawSheet(in: &context, yOffset: pitch + shift, opacity: 1.0, closed: false, style: strokeStyle)
                // Existing bottom sliding out
                let outgoingAlpha = max(0.0, 1.0 - eased * 1.5)
                drawSheet(in: &context, yOffset: pitch * 2.0 + shift, opacity: outgoingAlpha, closed: false, style: strokeStyle)
            } else {
                drawSheet(in: &context, yOffset: 0, opacity: 1.0, closed: true, style: strokeStyle)
                drawSheet(in: &context, yOffset: pitch, opacity: 1.0, closed: false, style: strokeStyle)
                drawSheet(in: &context, yOffset: pitch * 2.0, opacity: 1.0, closed: false, style: strokeStyle)
            }
        }
    }

    private func drawSheet(
        in context: inout GraphicsContext,
        yOffset: CGFloat,
        opacity: Double,
        closed: Bool,
        style: StrokeStyle
    ) {
        guard opacity > 0.01 else { return }
        context.drawLayer { layer in
            layer.opacity = opacity
            layer.translateBy(x: 0, y: yOffset)
            let path = closed ? Self.topDiamondPath : Self.openChevronSheetPath
            layer.stroke(path, with: .color(iconColor), style: style)
        }
    }

    private func easeInOutCubic(_ t: Double) -> Double {
        let clamped = min(1.0, max(0.0, t))
        if clamped < 0.5 {
            return 4 * clamped * clamped * clamped
        }
        return 1 - pow(-2 * clamped + 2, 3) / 2
    }

    // Top closed isometric diamond centered around y = 7.25
    private static let topDiamondPath: Path = {
        var p = Path()
        p.move(to: CGPoint(x: 12, y: 2.8))
        p.addLine(to: CGPoint(x: 20.5, y: 7.25))
        p.addLine(to: CGPoint(x: 12, y: 11.7))
        p.addLine(to: CGPoint(x: 3.5, y: 7.25))
        p.closeSubpath()
        return p
    }()

    // Lower open isometric chevron matching Hugeicons Layers01Icon lower tiers
    private static let openChevronSheetPath: Path = {
        var p = Path()
        p.move(to: CGPoint(x: 3.5, y: 7.25))
        p.addLine(to: CGPoint(x: 12, y: 11.7))
        p.addLine(to: CGPoint(x: 20.5, y: 7.25))
        return p
    }()
}

/// Header stop control for an active background task (`BackgroundToolStatus.vue`).
struct BackgroundToolStatusView: View {
    let task: BackgroundTaskItem
    let onCancel: () -> Void

    @Environment(\.mochyTokens) private var tokens
    @State private var isCancelling = false

    private var isRunning: Bool {
        task.status == .running
    }

    private var cancelRequested: Bool {
        isCancelling || task.cancelRequestedAt != nil
    }

    var body: some View {
        if isRunning {
            Button {
                guard !cancelRequested else { return }
                isCancelling = true
                onCancel()
            } label: {
                HStack(spacing: 3) {
                    if !cancelRequested {
                        MochyHugeicon(.square, size: 10)
                    }
                    Text(cancelRequested ? "停止中" : "停止")
                        .font(MochyFont.meta)
                }
                .foregroundStyle(cancelRequested ? tokens.ink3 : tokens.ink2)
                .padding(.horizontal, 6)
                .frame(height: 20)
                .background(tokens.fill1, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
            }
            .buttonStyle(.plain)
            .disabled(cancelRequested)
            .opacity(cancelRequested ? 0.65 : 1.0)
            .accessibilityLabel(cancelRequested ? "正在停止后台任务" : "停止后台任务")
        }
    }
}
