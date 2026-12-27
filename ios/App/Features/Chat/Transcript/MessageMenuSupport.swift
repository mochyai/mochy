import MochyCore
import SwiftUI
import UIKit

// MARK: - Pointer Right-Click Menu Trigger (Preserves Touch Long-Press Sink)

/// Captures pointer secondary-click (mouse/trackpad right-click or Control-click) on a message
/// bubble without intercepting touch, scroll, links, or the 400ms touch long-press gesture.
struct MessageSecondaryClickModifier: ViewModifier {
    let enabled: Bool
    let onTrigger: (CGPoint) -> Void

    func body(content: Content) -> some View {
        content.overlay {
            if enabled {
                SecondaryClickCaptureRepresentable(onTrigger: onTrigger)
            }
        }
    }
}

private struct SecondaryClickCaptureRepresentable: UIViewRepresentable {
    let onTrigger: (CGPoint) -> Void

    func makeUIView(context: Context) -> SecondaryClickCaptureView {
        let view = SecondaryClickCaptureView()
        view.onTrigger = onTrigger
        return view
    }

    func updateUIView(_ uiView: SecondaryClickCaptureView, context: Context) {
        uiView.onTrigger = onTrigger
    }
}

private final class SecondaryClickCaptureView: UIView, UIGestureRecognizerDelegate {
    var onTrigger: ((CGPoint) -> Void)?

    private lazy var secondaryTap: UITapGestureRecognizer = {
        let tap = UITapGestureRecognizer(target: self, action: #selector(handleSecondaryClick(_:)))
        tap.buttonMaskRequired = .secondary
        tap.cancelsTouchesInView = true
        return tap
    }()

    private lazy var controlPrimaryTap: UITapGestureRecognizer = {
        let tap = UITapGestureRecognizer(target: self, action: #selector(handleSecondaryClick(_:)))
        tap.buttonMaskRequired = .primary
        tap.delegate = self
        tap.cancelsTouchesInView = true
        return tap
    }()

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        addGestureRecognizer(secondaryTap)
        addGestureRecognizer(controlPrimaryTap)
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func hitTest(_ point: CGPoint, with event: UIEvent?) -> UIView? {
        guard let event,
              bounds.contains(point),
              event.buttonMask.contains(.secondary)
                  || (event.buttonMask.contains(.primary) && event.modifierFlags.contains(.control)) else {
            return nil
        }
        return self
    }

    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldReceive event: UIEvent) -> Bool {
        guard gestureRecognizer === controlPrimaryTap else { return true }
        return event.modifierFlags.contains(.control)
    }

    @objc private func handleSecondaryClick(_ recognizer: UITapGestureRecognizer) {
        let local = recognizer.location(in: self)
        let global = window.map { convert(local, to: $0) } ?? convert(local, to: nil)
        onTrigger?(global)
    }
}

// MARK: - Touch Long-Press & Pointer Right-Click MessageMenu Models

enum MessageMenuAction: String, Identifiable, Equatable, Sendable {
    case copy
    case selectText
    case toolSource
    case retry
    case edit
    case multiSelect

    var id: String { rawValue }

    var label: String {
        switch self {
        case .copy: "复制"
        case .selectText: "选择文本"
        case .toolSource: "工具原文"
        case .retry: "重试"
        case .edit: "编辑"
        case .multiSelect: "多选"
        }
    }

    var icon: MochyIconName {
        switch self {
        case .copy: .copy
        case .selectText: .textSelect
        case .toolSource: .code2
        case .retry: .rotateCcw
        case .edit: .pencil
        case .multiSelect: .checkSquare
        }
    }
}

struct MessageMenuRequest: Equatable {
    let message: ChatMessageItem
    let globalPoint: CGPoint
    let toolCalls: [ToolCallItem]
    let canRetry: Bool
    let canEdit: Bool

    var actions: [MessageMenuAction] {
        var list: [MessageMenuAction] = []
        let hasText = !message.content.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        if hasText {
            list.append(.copy)
            list.append(.selectText)
        }
        if !toolCalls.isEmpty {
            list.append(.toolSource)
        }
        if canRetry {
            list.append(.retry)
        }
        if canEdit {
            list.append(.edit)
        }
        list.append(.multiSelect)
        return list
    }
}

// MARK: - Reserved Region Placement (Preserves Zero-Thickness `.division` Creases)

enum MessageMenuPlacement {
    /// Shifts the menu popover away from `.division` creases (including zero-thickness lines where
    /// width == 0 or height == 0) and non-empty `.occlusion` cutouts.
    static func avoidReservedRegions(
        origin: CGPoint,
        panelSize: CGSize,
        boundsX: ClosedRange<CGFloat>,
        boundsY: ClosedRange<CGFloat>,
        anchor: CGPoint,
        divisionRegions: [CGRect],
        occlusionRegions: [CGRect]
    ) -> CGPoint {
        var result = origin
        let activeDivisions = divisionRegions.filter { region in
            region.width >= 0 && region.height >= 0 && (region.width > 0 || region.height > 0)
        }
        let activeOcclusions = occlusionRegions.filter { region in
            region.width > 0 && region.height > 0
        }

        for region in activeDivisions + activeOcclusions {
            let expanded = CGRect(
                x: region.minX - 8,
                y: region.minY - 8,
                width: region.width + 16,
                height: region.height + 16
            )
            guard CGRect(origin: result, size: panelSize).intersects(expanded) else { continue }
            if region.width >= region.height {
                result.y = shiftAway(
                    current: result.y,
                    span: panelSize.height,
                    lowEdge: expanded.minY,
                    highEdge: expanded.maxY,
                    bounds: boundsY,
                    anchor: anchor.y
                )
            } else {
                result.x = shiftAway(
                    current: result.x,
                    span: panelSize.width,
                    lowEdge: expanded.minX,
                    highEdge: expanded.maxX,
                    bounds: boundsX,
                    anchor: anchor.x
                )
            }
        }
        return CGPoint(
            x: min(boundsX.upperBound, max(boundsX.lowerBound, result.x)),
            y: min(boundsY.upperBound, max(boundsY.lowerBound, result.y))
        )
    }

    private static func shiftAway(
        current: CGFloat,
        span: CGFloat,
        lowEdge: CGFloat,
        highEdge: CGFloat,
        bounds: ClosedRange<CGFloat>,
        anchor: CGFloat
    ) -> CGFloat {
        let before = lowEdge - span
        let canBefore = before >= bounds.lowerBound
        let canAfter = highEdge <= bounds.upperBound
        if canBefore && (!canAfter || abs(before + span * 0.5 - anchor) <= abs(highEdge + span * 0.5 - anchor)) {
            return before
        }
        return canAfter ? highEdge : current
    }
}

struct MessageMenuCellButtonStyle: ButtonStyle {
    let pressedFill: Color

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .background(
                configuration.isPressed ? pressedFill : .clear,
                in: RoundedRectangle(cornerRadius: 10, style: .continuous)
            )
    }
}

struct MenuArrowShape: InsettableShape {
    let pointingDown: Bool
    var insetAmount: CGFloat = 0

    func inset(by amount: CGFloat) -> some InsettableShape {
        var copy = self
        copy.insetAmount += amount
        return copy
    }

    func path(in rect: CGRect) -> Path {
        let r = rect.insetBy(dx: insetAmount, dy: insetAmount)
        var path = Path()
        if pointingDown {
            path.move(to: CGPoint(x: r.minX, y: r.minY))
            path.addLine(to: CGPoint(x: r.maxX, y: r.minY))
            path.addLine(to: CGPoint(x: r.midX, y: r.maxY))
        } else {
            path.move(to: CGPoint(x: r.midX, y: r.minY))
            path.addLine(to: CGPoint(x: r.maxX, y: r.maxY))
            path.addLine(to: CGPoint(x: r.minX, y: r.maxY))
        }
        path.closeSubpath()
        return path
    }
}
