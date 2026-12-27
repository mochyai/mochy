import MochyCore
import SwiftUI

/// Renders the dot-masked 20pt world grid and cubic Bezier branch edges (`MAP-02`).
struct ConversationMapCanvas: View {
    let layout: ConversationMapLayoutResult
    let previewPathIds: Set<String>
    let activePathIds: Set<String>
    let selectedNodeId: String?
    let cameraX: CGFloat
    let cameraY: CGFloat
    let zoom: CGFloat

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        Canvas { context, size in
            let nodeLookup = Dictionary(uniqueKeysWithValues: layout.nodes.map { ($0.id, $0) })

            // 1. 20pt world-synced dot grid punched out under every visible card & stack outline
            context.drawLayer { layer in
                let step = max(8, 20.0 * zoom)
                let originX = (size.width * 0.5 - cameraX * zoom).truncatingRemainder(dividingBy: step)
                let originY = cameraY.truncatingRemainder(dividingBy: step)
                let startX = originX < 0 ? originX + step : originX
                let startY = originY < 0 ? originY + step : originY

                var dots = Path()
                var x = startX
                while x <= size.width {
                    var y = startY
                    while y <= size.height {
                        dots.addEllipse(in: CGRect(x: x - 0.8, y: y - 0.8, width: 1.6, height: 1.6))
                        y += step
                    }
                    x += step
                }
                layer.fill(dots, with: .color(tokens.ink3.opacity(0.20)))

                layer.blendMode = .destinationOut
                for node in layout.nodes {
                    guard let pos = layout.positions[node.id] else { continue }
                    let rect = screenCardRect(node: node, pos: pos, viewport: size)
                    if node.stackLayerCount > 0 {
                        let geom = ConversationMapGeometry.stackPaths(
                            in: rect,
                            layers: node.stackLayerCount,
                            radius: ConversationMapGeometry.cornerRadius(for: node)
                        )
                        layer.fill(geom.outline, with: .color(.black))
                    } else {
                        let p = ConversationMapGeometry.bubblePath(
                            in: rect,
                            radius: ConversationMapGeometry.cornerRadius(for: node),
                            tail: ConversationMapGeometry.tailCorner(for: node)
                        )
                        layer.fill(p, with: .color(.black))
                    }
                }
            }

            // 2. Cubic Bezier edges (base -> dashed preview -> solid accent active)
            for node in layout.nodes {
                guard let pid = node.parentId,
                      let pNode = nodeLookup[pid],
                      let pPos = layout.positions[pid],
                      let cPos = layout.positions[node.id] else { continue }

                let pRect = screenCardRect(node: pNode, pos: pPos, viewport: size)
                let cRect = screenCardRect(node: node, pos: cPos, viewport: size)
                let parentLayerOffset = CGFloat(
                    node.parentSourceId.map {
                        ConversationMapLayoutEngine.stackOffset(in: pNode, for: $0)
                    } ?? 0
                ) * ConversationMapGeometry.stackStep
                let startPt = CGPoint(x: pRect.midX - parentLayerOffset, y: pRect.maxY + parentLayerOffset)
                let endPt = CGPoint(x: cRect.midX, y: cRect.minY)
                let edge = ConversationMapGeometry.bezierEdge(from: startPt, to: endPt)

                let isActive = activePathIds.contains(node.id) && activePathIds.contains(pid)
                let isPreview = previewPathIds.contains(node.id) && previewPathIds.contains(pid)

                if isActive {
                    context.stroke(edge, with: .color(tokens.accent.opacity(0.80)), lineWidth: 2.5)
                } else if isPreview {
                    context.stroke(
                        edge,
                        with: .color(tokens.accent.opacity(0.50)),
                        style: StrokeStyle(lineWidth: 1.5, dash: [4, 4])
                    )
                } else {
                    context.stroke(edge, with: .color(tokens.ink3.opacity(0.22)), lineWidth: 1.5)
                }
            }
        }
        .allowsHitTesting(false)
    }

    private func screenCardRect(
        node: ConversationMapNode,
        pos: ConversationMapPoint,
        viewport: CGSize
    ) -> CGRect {
        let sz = ConversationMapGeometry.cardSize(for: node, zoom: zoom)
        let topCenter = ConversationMapGeometry.worldToScreen(
            CGPoint(x: CGFloat(pos.x), y: CGFloat(pos.y)),
            cameraX: cameraX,
            cameraY: cameraY,
            zoom: zoom,
            viewport: viewport
        )
        let w = sz.width * zoom
        let h = sz.height * zoom
        let lift: CGFloat = (node.id == selectedNodeId) ? ConversationMapGeometry.selectedLift : 0
        return CGRect(x: topCenter.x - w * 0.5, y: topCenter.y - lift, width: w, height: h)
    }
}
