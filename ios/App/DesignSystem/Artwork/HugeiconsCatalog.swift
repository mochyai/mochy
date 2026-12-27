import SwiftUI

/// Exhaustive icon catalog matching every export of `web/src/shared/icons/index.ts`
/// and `web/src/shared/icons/navigationArtwork.ts`.
public enum MochyIconName: String, CaseIterable, Sendable, Hashable {
    case activity, alertCircle, arrowDownToLine, arrowLeft, arrowRight, arrowUp, arrowUpRight
    case barChart3, bookmark, bookOpenText, boxes, camera, check, checkSquare
    case chevronDown, chevronLeft, chevronRight, chevronUp
    case cloud, cloudDownload, cloudUpload, code2, coffee, copy, database, download
    case eye, eyeOff, file, filePlus2, fileQuestion, fileText
    case folder, folderOpen, folderPlus, folderSearch, folderTree, folderUp
    case footprints, gitBranch, gitCommitHorizontal, gitFork, globe, globe2, gripVertical
    case home, image, imagePlus, info, keyboard, laptop, layers, layoutList
    case lightbulb, lightbulbAuto, lightbulbOff, link, listChecks, listEnd, loader2, lock, logOut
    case mapPinned, menu, messageQuestion, messageSquare, minus, monitor, moon, moreVertical
    case palette, panelBottom, panelLeft, panelRight, pencil, pencilLine, pin, pinOff, play, plus
    case quote, refreshCw, rotateCcw, rotateCw, scan, search, send, server, settings, settings2
    case share2, shieldCheck, shieldQuestion, shieldX, slidersHorizontal, spline
    case square, squareTerminal, squareUnread, sun, terminal, terminalSquare
    case textSelect, textWrap, timer, trash2, unlink, upload, user, wifiOff, workflow, x, xCircle, zap
}

/// Internal vector primitive used by `HugeiconsPathsA` / `HugeiconsPathsB`.
struct HugeiconPrimitive: Sendable {
    enum Geometry: Sendable {
        case path(String)
        case circle(cx: CGFloat, cy: CGFloat, r: CGFloat)
        case ellipse(cx: CGFloat, cy: CGFloat, rx: CGFloat, ry: CGFloat)
    }

    let geometry: Geometry
    let fill: Bool
    let eoFill: Bool
    let stroke: Bool
    let tx: CGFloat
    let ty: CGFloat
    let scale: CGFloat

    static func path(
        _ d: String,
        fill: Bool = false,
        eoFill: Bool = false,
        stroke: Bool = true,
        tx: CGFloat = 0,
        ty: CGFloat = 0,
        scale: CGFloat = 1
    ) -> HugeiconPrimitive {
        HugeiconPrimitive(geometry: .path(d), fill: fill, eoFill: eoFill, stroke: stroke, tx: tx, ty: ty, scale: scale)
    }

    static func circle(
        cx: CGFloat,
        cy: CGFloat,
        r: CGFloat,
        fill: Bool = false,
        eoFill: Bool = false,
        stroke: Bool = true,
        tx: CGFloat = 0,
        ty: CGFloat = 0,
        scale: CGFloat = 1
    ) -> HugeiconPrimitive {
        HugeiconPrimitive(geometry: .circle(cx: cx, cy: cy, r: r), fill: fill, eoFill: eoFill, stroke: stroke, tx: tx, ty: ty, scale: scale)
    }

    static func ellipse(
        cx: CGFloat,
        cy: CGFloat,
        rx: CGFloat,
        ry: CGFloat,
        fill: Bool = false,
        eoFill: Bool = false,
        stroke: Bool = true,
        tx: CGFloat = 0,
        ty: CGFloat = 0,
        scale: CGFloat = 1
    ) -> HugeiconPrimitive {
        HugeiconPrimitive(geometry: .ellipse(cx: cx, cy: cy, rx: rx, ry: ry), fill: fill, eoFill: eoFill, stroke: stroke, tx: tx, ty: ty, scale: scale)
    }

    func buildPath() -> Path {
        switch geometry {
        case .path(let d):
            return SVGPathParser.path(for: d)
        case .circle(let cx, let cy, let r):
            return Path(ellipseIn: CGRect(x: cx - r, y: cy - r, width: r * 2, height: r * 2))
        case .ellipse(let cx, let cy, let rx, let ry):
            return Path(ellipseIn: CGRect(x: cx - rx, y: cy - ry, width: rx * 2, height: ry * 2))
        }
    }
}

/// Renders any Hugeicons Free Stroke Rounded icon (24x24, 1.5pt rounded stroke) plus Mochy's
/// custom MingCute (`messageSquare`) and Phosphor (`send`) exceptions, with `filled` support
/// for the 4 bottom navigation tabs (`messageSquare`, `cloud`, `server`, `settings`).
public struct MochyHugeicon: View {
    public let name: MochyIconName
    public let size: CGFloat
    public let filled: Bool
    public let strokeWidth: CGFloat

    public init(
        _ name: MochyIconName,
        size: CGFloat = 18,
        filled: Bool = false,
        strokeWidth: CGFloat = 1.5
    ) {
        self.name = name
        self.size = size
        self.filled = filled
        self.strokeWidth = strokeWidth
    }

    public var body: some View {
        switch name {
        case .messageSquare:
            MochyConversationIcon(size: size, filled: filled)
        case .send:
            MochySendIcon(size: size)
        case .checkSquare:
            MochyCheckSquareIcon(size: size, strokeWidth: strokeWidth)
        default:
            hugeiconCanvas
        }
    }

    static func resolvedPrimitives(for name: MochyIconName, filled: Bool) -> [HugeiconPrimitive] {
        if filled, let filledPrims = HugeiconsPathsA.filledPrimitives(for: name) {
            return filledPrims
        }
        return HugeiconsPathsA.primitives(for: name)
            ?? HugeiconsPathsB.primitives(for: name)
            ?? []
    }

    private var resolvedPrimitives: [HugeiconPrimitive] {
        Self.resolvedPrimitives(for: name, filled: filled)
    }

    private var hugeiconCanvas: some View {
        let primitives = resolvedPrimitives
        let style = StrokeStyle(lineWidth: strokeWidth, lineCap: .round, lineJoin: .round)

        return Canvas { context, canvasSize in
            let s = min(canvasSize.width, canvasSize.height) / 24.0
            let dx = (canvasSize.width - 24.0 * s) * 0.5
            let dy = (canvasSize.height - 24.0 * s) * 0.5
            context.translateBy(x: dx, y: dy)
            context.scaleBy(x: s, y: s)

            for prim in primitives {
                let path = prim.buildPath()
                let hasTransform = prim.tx != 0 || prim.ty != 0 || prim.scale != 1
                if hasTransform {
                    context.drawLayer { ctx in
                        // Matches `translate(12, 12 + ty) scale(scale) translate(-12, -12)`
                        // or `translate(tx, ty)` when scale == 1.
                        if prim.scale != 1 {
                            ctx.translateBy(x: 12 + prim.tx, y: 12 + prim.ty)
                            ctx.scaleBy(x: prim.scale, y: prim.scale)
                            ctx.translateBy(x: -12, y: -12)
                        } else {
                            ctx.translateBy(x: prim.tx, y: prim.ty)
                        }
                        paint(prim, path: path, style: style, in: &ctx)
                    }
                } else {
                    paint(prim, path: path, style: style, in: &context)
                }
            }
        }
        .frame(width: size, height: size)
        .accessibilityHidden(true)
    }

    private func paint(
        _ prim: HugeiconPrimitive,
        path: Path,
        style: StrokeStyle,
        in context: inout GraphicsContext
    ) {
        if prim.fill {
            context.fill(path, with: .foreground, style: FillStyle(eoFill: prim.eoFill))
        }
        if prim.stroke {
            context.stroke(path, with: .foreground, style: style)
        }
    }
}

/// Hugeicons open-corner checkbox frame matching `web/src/shared/icons/CheckSquareIcon.vue`.
public struct MochyCheckSquareIcon: View {
    public let size: CGFloat
    public let strokeWidth: CGFloat

    public init(size: CGFloat = 18, strokeWidth: CGFloat = 1.5) {
        self.size = size
        self.strokeWidth = strokeWidth
    }

    static let boxPath = SVGPathParser.path(
        for: "M15 2.5H12C7.52166 2.5 5.28249 2.5 3.89124 3.89124C2.5 5.28249 2.5 7.52166 2.5 12C2.5 16.4783 2.5 18.7175 3.89124 20.1088C5.28249 21.5 7.52166 21.5 12 21.5C16.4783 21.5 18.7175 21.5 20.1088 20.1088C21.5 18.7175 21.5 16.4783 21.5 12V10"
    )

    public var body: some View {
        Canvas { context, canvasSize in
            let s = min(canvasSize.width, canvasSize.height) / 24.0
            let dx = (canvasSize.width - 24.0 * s) * 0.5
            let dy = (canvasSize.height - 24.0 * s) * 0.5
            context.translateBy(x: dx, y: dy)
            context.scaleBy(x: s, y: s)
            context.stroke(
                Self.boxPath,
                with: .foreground,
                style: StrokeStyle(lineWidth: strokeWidth, lineCap: .round, lineJoin: .round)
            )
        }
        .frame(width: size, height: size)
        .accessibilityHidden(true)
    }
}

/// Animated Hugeicons `Tick02Icon` stroke-draw checkmark matching `AnimatedCheckIcon.vue`.
public struct MochyAnimatedCheckIcon: View {
    public let size: CGFloat
    public let animate: Bool
    public let strokeWidth: CGFloat

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var progress: CGFloat = 1.0
    @State private var scale: CGFloat = 1.0

    public init(size: CGFloat = 16, animate: Bool = true, strokeWidth: CGFloat = 1.5) {
        self.size = size
        self.animate = animate
        self.strokeWidth = strokeWidth
    }

    public var body: some View {
        CheckMarkShape()
            .trim(from: 0, to: progress)
            .stroke(style: StrokeStyle(lineWidth: strokeWidth * (size / 24.0), lineCap: .round, lineJoin: .round))
            .frame(width: size, height: size)
            .scaleEffect(scale)
            .onAppear {
                guard animate && !reduceMotion else {
                    progress = 1.0
                    scale = 1.0
                    return
                }
                progress = 0.0
                scale = 0.84
                withAnimation(.easeOut(duration: 0.32)) { progress = 1.0 }
                withAnimation(MochyMotion.pop) { scale = 1.0 }
            }
            .accessibilityHidden(true)
    }

    private struct CheckMarkShape: Shape {
        func path(in rect: CGRect) -> Path {
            let s = min(rect.width, rect.height) / 24.0
            let dx = rect.minX + (rect.width - 24.0 * s) * 0.5
            let dy = rect.minY + (rect.height - 24.0 * s) * 0.5
            var p = Path()
            p.move(to: CGPoint(x: dx + 5.0 * s, y: dy + 14.0 * s))
            p.addLine(to: CGPoint(x: dx + 8.5 * s, y: dy + 17.5 * s))
            p.addLine(to: CGPoint(x: dx + 19.0 * s, y: dy + 6.5 * s))
            return p
        }
    }
}
