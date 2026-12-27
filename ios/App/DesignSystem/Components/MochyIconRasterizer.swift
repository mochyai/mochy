import SwiftUI
import UIKit

/// Rasterizes Mochy vector icons (`HugeiconsCatalog` & custom glyphs) directly via
/// `UIGraphicsImageRenderer` into cached template `UIImage`s for native UIKit / TabBar tinting.
/// Always produces a non-optional `UIImage` without relying on SwiftUI `ImageRenderer` or SF Symbols.
@MainActor
public enum MochyIconRasterizer {
    private struct CacheKey: Hashable {
        let name: MochyIconName
        let filled: Bool
        let sizeTenths: Int
        let canvasTenths: Int
        let strokeTenths: Int
        let scaleBucket: Int
    }

    private static var cache: [CacheKey: UIImage] = [:]

    public static func templateImage(
        for name: MochyIconName,
        size: CGFloat = 22,
        canvasSize: CGFloat = 24,
        filled: Bool = false,
        strokeWidth: CGFloat = 1.5,
        scale: CGFloat = 2.0
    ) -> UIImage {
        let resolvedScale = max(scale, 2.0)
        let key = CacheKey(
            name: name,
            filled: filled,
            sizeTenths: Int((size * 10).rounded()),
            canvasTenths: Int((canvasSize * 10).rounded()),
            strokeTenths: Int((strokeWidth * 10).rounded()),
            scaleBucket: Int(resolvedScale.rounded())
        )
        if let cached = cache[key] {
            return cached
        }

        let format = UIGraphicsImageRendererFormat()
        format.scale = resolvedScale
        format.opaque = false

        let renderer = UIGraphicsImageRenderer(
            size: CGSize(width: canvasSize, height: canvasSize),
            format: format
        )
        let rendered = renderer.image { ctx in
            let cg = ctx.cgContext
            let scaleFactor = size / 24.0
            let dx = (canvasSize - 24.0 * scaleFactor) * 0.5
            let dy = (canvasSize - 24.0 * scaleFactor) * 0.5
            cg.translateBy(x: dx, y: dy)
            cg.scaleBy(x: scaleFactor, y: scaleFactor)
            cg.setFillColor(UIColor.black.cgColor)
            cg.setStrokeColor(UIColor.black.cgColor)
            cg.setLineCap(.round)
            cg.setLineJoin(.round)
            cg.setLineWidth(strokeWidth)

            drawIcon(name, filled: filled, in: cg)
        }
        .withRenderingMode(.alwaysTemplate)

        cache[key] = rendered
        return rendered
    }

    private static func drawIcon(_ name: MochyIconName, filled: Bool, in cg: CGContext) {
        switch name {
        case .messageSquare:
            // Matches ConversationIcon.vue's -0.5pt vertical shift inside the 24x24 viewBox.
            cg.translateBy(x: 0, y: -0.5)
            if filled {
                let path = MochyConversationIcon.filledPath.cgPath
                cg.addPath(path)
                cg.fillPath(using: .evenOdd)
                cg.addPath(path)
                cg.strokePath()
            } else {
                cg.addPath(MochyConversationIcon.outlinePath.cgPath)
                cg.strokePath()
            }

        case .send:
            cg.addPath(MochySendIcon.planePath.cgPath)
            cg.fillPath()

        case .checkSquare:
            cg.addPath(MochyCheckSquareIcon.boxPath.cgPath)
            cg.strokePath()

        default:
            for prim in MochyHugeicon.resolvedPrimitives(for: name, filled: filled) {
                let cgPath = prim.buildPath().cgPath
                cg.saveGState()
                if prim.tx != 0 || prim.ty != 0 || prim.scale != 1 {
                    if prim.scale != 1 {
                        cg.translateBy(x: 12 + prim.tx, y: 12 + prim.ty)
                        cg.scaleBy(x: prim.scale, y: prim.scale)
                        cg.translateBy(x: -12, y: -12)
                    } else {
                        cg.translateBy(x: prim.tx, y: prim.ty)
                    }
                }
                if prim.fill {
                    cg.addPath(cgPath)
                    cg.fillPath(using: prim.eoFill ? .evenOdd : .winding)
                }
                if prim.stroke {
                    cg.addPath(cgPath)
                    cg.strokePath()
                }
                cg.restoreGState()
            }
        }
    }
}
