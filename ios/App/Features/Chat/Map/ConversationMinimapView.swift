import MochyCore
import SwiftUI

/// Interactive scaled overview minimap matching `ConversationMinimap.vue` (`MAP-07`):
/// - Phone (< 600pt): 144×96pt; iPad (>= 600pt): 180×120pt
/// - 8×8pt dot grid masked around miniature node silhouettes, edges, nodes, and live viewport rect
/// - Tap or drag to pan the main camera smoothly.
struct ConversationMinimapView: View {
    let layout: ConversationMapLayoutResult
    let cameraX: CGFloat
    let cameraY: CGFloat
    let zoom: CGFloat
    let viewportSize: CGSize
    let previewPathIds: Set<String>
    let activePathIds: Set<String>
    let isWideViewport: Bool
    let onPanToWorld: (CGPoint, Bool) -> Void

    @Environment(\.mochyTokens) private var tokens

    private var mapSize: CGSize {
        isWideViewport ? CGSize(width: 180, height: 120) : CGSize(width: 144, height: 96)
    }

    private var worldBounds: CGRect {
        guard !layout.positions.isEmpty else {
            return CGRect(x: -240, y: -40, width: 480, height: 320)
        }
        var minX = CGFloat.greatestFiniteMagnitude
        var maxX = -CGFloat.greatestFiniteMagnitude
        var minY = CGFloat.greatestFiniteMagnitude
        var maxY = -CGFloat.greatestFiniteMagnitude
        for node in layout.nodes {
            guard let pos = layout.positions[node.id] else { continue }
            let sz = ConversationMapGeometry.cardSize(for: node, zoom: 1.0)
            minX = min(minX, CGFloat(pos.x) - sz.width * 0.5)
            maxX = max(maxX, CGFloat(pos.x) + sz.width * 0.5)
            minY = min(minY, CGFloat(pos.y))
            maxY = max(maxY, CGFloat(pos.y) + sz.height)
        }
        let pad: CGFloat = 120
        return CGRect(
            x: minX - pad,
            y: minY - pad,
            width: max(300, (maxX - minX) + pad * 2),
            height: max(220, (maxY - minY) + pad * 2)
        )
    }

    private func projection(in size: CGSize) -> (scale: CGFloat, offsetX: CGFloat, offsetY: CGFloat, bounds: CGRect) {
        let bounds = worldBounds
        let s = min(size.width / bounds.width, size.height / bounds.height)
        let ox = (size.width - bounds.width * s) * 0.5 - bounds.minX * s
        let oy = (size.height - bounds.height * s) * 0.5 - bounds.minY * s
        return (s, ox, oy, bounds)
    }

    var body: some View {
        Canvas { context, size in
            let proj = projection(in: size)
            let nodeLookup = Dictionary(uniqueKeysWithValues: layout.nodes.map { ($0.id, $0) })

            // 1. 8x8pt dot grid punched out under node silhouettes
            context.drawLayer { layer in
                var dots = Path()
                var x: CGFloat = 4
                while x < size.width {
                    var y: CGFloat = 4
                    while y < size.height {
                        dots.addEllipse(in: CGRect(x: x - 0.55, y: y - 0.55, width: 1.1, height: 1.1))
                        y += 8
                    }
                    x += 8
                }
                layer.fill(dots, with: .color(tokens.ink3.opacity(0.22)))

                layer.blendMode = .destinationOut
                for node in layout.nodes {
                    guard let pos = layout.positions[node.id] else { continue }
                    let r = miniRect(for: node, pos: pos, proj: proj)
                    layer.fill(Path(roundedRect: r, cornerRadius: 2), with: .color(.black))
                }
            }

            // 2. Edges
            for node in layout.nodes {
                guard let pid = node.parentId,
                      let pNode = nodeLookup[pid],
                      let pPos = layout.positions[pid],
                      let cPos = layout.positions[node.id] else { continue }
                let pRect = miniRect(for: pNode, pos: pPos, proj: proj)
                let cRect = miniRect(for: node, pos: cPos, proj: proj)
                let path = ConversationMapGeometry.bezierEdge(
                    from: CGPoint(x: pRect.midX, y: pRect.maxY),
                    to: CGPoint(x: cRect.midX, y: cRect.minY)
                )
                let isActive = activePathIds.contains(node.id) && activePathIds.contains(pid)
                let isPreview = previewPathIds.contains(node.id) && previewPathIds.contains(pid)
                if isActive {
                    context.stroke(path, with: .color(tokens.accent.opacity(0.85)), lineWidth: 1.2)
                } else if isPreview {
                    context.stroke(
                        path,
                        with: .color(tokens.accent.opacity(0.55)),
                        style: StrokeStyle(lineWidth: 0.9, dash: [2, 2])
                    )
                } else {
                    context.stroke(path, with: .color(tokens.ink3.opacity(0.24)), lineWidth: 0.8)
                }
            }

            // 3. Nodes
            for node in layout.nodes {
                guard let pos = layout.positions[node.id] else { continue }
                let r = miniRect(for: node, pos: pos, proj: proj)
                let fill: Color = node.message.role == .user
                    ? tokens.accent.opacity(0.28)
                    : tokens.ink3.opacity(0.18)
                context.fill(Path(roundedRect: r, cornerRadius: 2), with: .color(fill))
            }

            // 4. Current viewport box
            let topLeftWorld = ConversationMapGeometry.screenToWorld(
                .zero,
                cameraX: cameraX,
                cameraY: cameraY,
                zoom: zoom,
                viewport: viewportSize
            )
            let botRightWorld = ConversationMapGeometry.screenToWorld(
                CGPoint(x: viewportSize.width, y: viewportSize.height),
                cameraX: cameraX,
                cameraY: cameraY,
                zoom: zoom,
                viewport: viewportSize
            )
            let vpRect = CGRect(
                x: topLeftWorld.x * proj.scale + proj.offsetX,
                y: topLeftWorld.y * proj.scale + proj.offsetY,
                width: max(8, (botRightWorld.x - topLeftWorld.x) * proj.scale),
                height: max(8, (botRightWorld.y - topLeftWorld.y) * proj.scale)
            )
            let vpShape = Path(roundedRect: vpRect, cornerRadius: 3)
            context.fill(vpShape, with: .color(tokens.accent.opacity(0.06)))
            context.stroke(vpShape, with: .color(tokens.accent.opacity(0.42)), lineWidth: 1)
        }
        .frame(width: mapSize.width, height: mapSize.height)
        .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
        .mochyGlassSurface(.popover, in: RoundedRectangle(cornerRadius: 12, style: .continuous), interactive: false)
        .overlay(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .strokeBorder(tokens.line, lineWidth: 1)
        )
        .mochyElevation(.elev0)
        .gesture(
            DragGesture(minimumDistance: 0)
                .onChanged { value in
                    let proj = projection(in: mapSize)
                    let worldPt = CGPoint(
                        x: (value.location.x - proj.offsetX) / proj.scale,
                        y: (value.location.y - proj.offsetY) / proj.scale
                    )
                    let isTap = hypot(value.translation.width, value.translation.height) < 3
                    onPanToWorld(worldPt, isTap)
                }
        )
        .accessibilityLabel("会话地图缩略图")
    }

    private func miniRect(
        for node: ConversationMapNode,
        pos: ConversationMapPoint,
        proj: (scale: CGFloat, offsetX: CGFloat, offsetY: CGFloat, bounds: CGRect)
    ) -> CGRect {
        let sz = ConversationMapGeometry.cardSize(for: node, zoom: 1.0)
        return CGRect(
            x: (CGFloat(pos.x) - sz.width * 0.5) * proj.scale + proj.offsetX,
            y: CGFloat(pos.y) * proj.scale + proj.offsetY,
            width: max(3, sz.width * proj.scale),
            height: max(2, sz.height * proj.scale)
        )
    }
}
