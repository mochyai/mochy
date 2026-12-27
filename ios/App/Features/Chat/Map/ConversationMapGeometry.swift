import MochyCore
import SwiftUI

/// Pure 2D geometry helpers matching `conversationStackShape.ts` & `ConversationMap.vue`.
enum ConversationMapGeometry {
    static let minZoom: CGFloat = 0.6
    static let maxZoom: CGFloat = 1.7
    static let stackStep: CGFloat = CGFloat(ConversationMapLayoutEngine.stackOffsetStep)
    static let selectedLift: CGFloat = 4.0

    enum TailCorner {
        case bottomRight // user bubble
        case bottomLeft  // assistant / work card
    }

    /// World-space card size matching `ConversationMap.vue` `nodeWidth` / `nodeHeight`.
    static func cardSize(for node: ConversationMapNode, zoom: CGFloat) -> CGSize {
        let safeZoom = max(minZoom, zoom)
        if node.work != nil {
            let h = max(136.0 / safeZoom, 152.0) * safeZoom
            return CGSize(width: CGFloat(ConversationMapLayoutEngine.overviewWorkCardWidth), height: h / safeZoom)
        }
        let h = max(56.0 / safeZoom, 64.0) * safeZoom
        return CGSize(width: CGFloat(ConversationMapLayoutEngine.detailNodeCardWidth), height: h / safeZoom)
    }

    static func cornerRadius(for node: ConversationMapNode) -> CGFloat {
        node.work != nil ? 16 : 14
    }

    static func tailCorner(for node: ConversationMapNode) -> TailCorner {
        node.message.role == .user ? .bottomRight : .bottomLeft
    }

    /// Rounded bubble rectangle with a 6pt tail corner matching `ConversationMap.vue`.
    static func bubblePath(in rect: CGRect, radius: CGFloat, tail: TailCorner) -> Path {
        let r = min(radius, rect.width / 2, rect.height / 2)
        let small = min(6.0, r)
        let bl = tail == .bottomLeft ? small : r
        let br = tail == .bottomRight ? small : r
        let tl = r
        let tr = r

        var p = Path()
        p.move(to: CGPoint(x: rect.minX + tl, y: rect.minY))
        p.addLine(to: CGPoint(x: rect.maxX - tr, y: rect.minY))
        p.addArc(
            center: CGPoint(x: rect.maxX - tr, y: rect.minY + tr),
            radius: tr,
            startAngle: .degrees(-90),
            endAngle: .degrees(0),
            clockwise: false
        )
        p.addLine(to: CGPoint(x: rect.maxX, y: rect.maxY - br))
        p.addArc(
            center: CGPoint(x: rect.maxX - br, y: rect.maxY - br),
            radius: br,
            startAngle: .degrees(0),
            endAngle: .degrees(90),
            clockwise: false
        )
        p.addLine(to: CGPoint(x: rect.minX + bl, y: rect.maxY))
        p.addArc(
            center: CGPoint(x: rect.minX + bl, y: rect.maxY - bl),
            radius: bl,
            startAngle: .degrees(90),
            endAngle: .degrees(180),
            clockwise: false
        )
        p.addLine(to: CGPoint(x: rect.minX, y: rect.minY + tl))
        p.addArc(
            center: CGPoint(x: rect.minX + tl, y: rect.minY + tl),
            radius: tl,
            startAngle: .degrees(180),
            endAngle: .degrees(270),
            clockwise: false
        )
        p.closeSubpath()
        return p
    }

    /// Same-winding union silhouette + exposed seam arcs matching `conversationStackShape.ts`.
    static func stackPaths(
        in rect: CGRect,
        layers: Int,
        radius: CGFloat = 14,
        step: CGFloat = stackStep
    ) -> (outline: Path, seams: Path, offset: CGFloat) {
        let count = min(ConversationMapLayoutEngine.maxStackLayers, max(0, layers))
        let offset = CGFloat(count) * step
        let front = bubblePath(in: rect, radius: radius, tail: .bottomLeft)
        guard count > 0 else { return (front, Path(), 0) }

        var outline = Path()
        for i in 0...count {
            let shifted = rect.offsetBy(dx: -CGFloat(i) * step, dy: CGFloat(i) * step)
            outline.addPath(bubblePath(in: shifted, radius: radius, tail: .bottomLeft))
        }

        var seams = front
        let r = min(radius, rect.width / 2, rect.height / 2)
        let small = min(6.0, r)
        for i in 1...count {
            let ox = rect.minX - CGFloat(i) * step
            let oy = rect.minY + CGFloat(i) * step
            let cardRect = CGRect(x: ox, y: oy, width: rect.width, height: rect.height)
            // Exposed left + bottom + bottom-left corner arc of each rear card
            var rear = Path()
            rear.move(to: CGPoint(x: cardRect.minX, y: cardRect.minY + r))
            rear.addLine(to: CGPoint(x: cardRect.minX, y: cardRect.maxY - small))
            rear.addArc(
                center: CGPoint(x: cardRect.minX + small, y: cardRect.maxY - small),
                radius: small,
                startAngle: .degrees(180),
                endAngle: .degrees(90),
                clockwise: true
            )
            rear.addLine(to: CGPoint(x: cardRect.maxX - r, y: cardRect.maxY))
            seams.addPath(rear)
        }
        return (outline, seams, offset)
    }

    /// Cubic Bezier edge `M(x1,y1) C(x1, midY) (x2, midY) (x2,y2)`.
    static func bezierEdge(from start: CGPoint, to end: CGPoint) -> Path {
        let midY = (start.y + end.y) * 0.5
        var p = Path()
        p.move(to: start)
        p.addCurve(
            to: end,
            control1: CGPoint(x: start.x, y: midY),
            control2: CGPoint(x: end.x, y: midY)
        )
        return p
    }

    /// Converts world coordinates (center X, top Y) to screen coordinates.
    static func worldToScreen(
        _ point: CGPoint,
        cameraX: CGFloat,
        cameraY: CGFloat,
        zoom: CGFloat,
        viewport: CGSize
    ) -> CGPoint {
        CGPoint(
            x: viewport.width * 0.5 + (point.x - cameraX) * zoom,
            y: cameraY + point.y * zoom
        )
    }

    /// Converts screen coordinates back into world coordinates.
    static func screenToWorld(
        _ point: CGPoint,
        cameraX: CGFloat,
        cameraY: CGFloat,
        zoom: CGFloat,
        viewport: CGSize
    ) -> CGPoint {
        let z = max(minZoom, zoom)
        return CGPoint(
            x: (point.x - viewport.width * 0.5) / z + cameraX,
            y: (point.y - cameraY) / z
        )
    }
}

/// Reserved-region chrome placement for `ConversationMapView`, combining both `.division`
/// and `.occlusion` rects and placing overlays in the wider unobstructed side with RTL-aware insets.
struct ConversationMapChromePlacement: Equatable, Sendable {
    let leadingPad: CGFloat
    let trailingPad: CGFloat
    let topPad: CGFloat
    let bottomPad: CGFloat
    let breadcrumbMaxWidth: CGFloat
    let showMinimap: Bool
    let showHelpText: Bool

    static func resolve(
        viewport: CGSize,
        globalFrame: CGRect,
        adaptiveMetrics: AdaptiveLayoutMetrics,
        safeAreaBottom: CGFloat,
        isRTL: Bool
    ) -> ConversationMapChromePlacement {
        var localRegions: [CGRect] = []
        for raw in adaptiveMetrics.divisionCGRects + adaptiveMetrics.occlusionCGRects {
            let local = raw.offsetBy(dx: -globalFrame.minX, dy: -globalFrame.minY)
            let hasExtent = local.width > 0 || local.height > 0
            if hasExtent && local.maxX > 0 && local.minX < viewport.width && local.maxY > 0 && local.minY < viewport.height {
                localRegions.append(local)
            }
        }

        let useWideChrome = viewport.width >= 600
        let isShortHeight = viewport.height < 520
        let edgePad: CGFloat = useWideChrome ? 16 : 12
        let minimapWidth: CGFloat = useWideChrome && viewport.height >= 640 ? 180 : 144

        let paneStart = Double(globalFrame.minX)
        let paneEnd = Double(globalFrame.maxX)
        let clear = adaptiveMetrics.resolveVerticalHingeAvoidanceInsets(
            paneStartInWindow: paneStart,
            paneEndInWindow: paneEnd,
            includeDivision: true,
            includeZeroWidthDivision: true,
            isRTL: isRTL,
            basePad: Double(edgePad)
        )
        let leadingPad = CGFloat(clear.start)
        let trailingPad = CGFloat(clear.end)
        let physicalLeftInset = isRTL ? trailingPad : leadingPad
        let physicalRightInset = isRTL ? leadingPad : trailingPad
        let hasVerticalObstacle = clear.start > Double(edgePad) || clear.end > Double(edgePad)
        let unobstructedMinX = max(0, physicalLeftInset - edgePad)
        let unobstructedMaxX = max(unobstructedMinX, viewport.width - max(0, physicalRightInset - edgePad))
        let unobstructedSpan = max(1, unobstructedMaxX - unobstructedMinX)
        let unobstructedWidth = max(0, viewport.width - leadingPad - trailingPad)

        let baseTopPad: CGFloat = isShortHeight ? 54 : 62
        let topBand = CGRect(x: unobstructedMinX, y: baseTopPad, width: unobstructedSpan, height: 44)
        let topLimit = viewport.height * 0.4
        var topObstacleBottom: CGFloat?
        for region in localRegions where region.intersects(topBand) && region.maxY < topLimit {
            topObstacleBottom = topObstacleBottom.map { max($0, region.maxY) } ?? region.maxY
        }
        let topPad = topObstacleBottom.map { max(baseTopPad, $0 + 8) } ?? baseTopPad

        let baseBottomPad = max(12, safeAreaBottom + 8)
        let bottomBandY = max(0, viewport.height - baseBottomPad - 72)
        let bottomBand = CGRect(x: unobstructedMinX, y: bottomBandY, width: unobstructedSpan, height: viewport.height - bottomBandY)
        let bottomMinYThreshold = viewport.height * 0.35
        let bottomNearEdge = viewport.height - baseBottomPad - 40
        var bottomObstacleTop: CGFloat?
        for region in localRegions {
            let overlapsBottom = region.intersects(bottomBand) && region.minY > bottomMinYThreshold
            let blocksBottomChrome = region.width >= region.height || region.maxY >= bottomNearEdge
            if overlapsBottom && blocksBottomChrome {
                bottomObstacleTop = bottomObstacleTop.map { min($0, region.minY) } ?? region.minY
            }
        }
        let bottomPad: CGFloat = if let obstacleTop = bottomObstacleTop {
            min(viewport.height * 0.45, max(baseBottomPad, viewport.height - obstacleTop + 12))
        } else {
            baseBottomPad
        }

        let showMinimap = !isShortHeight && unobstructedWidth >= (minimapWidth + 160)
        let showHelpText = useWideChrome && !hasVerticalObstacle && !isShortHeight
        let breadcrumbMaxWidth = min(440, max(120, unobstructedWidth - 120))

        return ConversationMapChromePlacement(
            leadingPad: leadingPad,
            trailingPad: trailingPad,
            topPad: topPad,
            bottomPad: bottomPad,
            breadcrumbMaxWidth: breadcrumbMaxWidth,
            showMinimap: showMinimap,
            showHelpText: showHelpText
        )
    }
}
