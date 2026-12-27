import SwiftUI

private struct PaneHeaderHeightPreferenceKey: PreferenceKey {
    static let defaultValue: CGFloat? = nil

    static func reduce(value: inout CGFloat?, nextValue: () -> CGFloat?) {
        if let next = nextValue(), next > 0 {
            value = next
        }
    }
}

/// Adds native interactive left-edge swipe-right and header drag-down dismissal to full-screen
/// panes (`FilePreviewPaneView`, `ToolSourcePaneView`) regardless of whether they are presented
/// via `.fullScreenCover` or a `ZStack` overlay.
struct PaneInteractiveDismissModifier: ViewModifier {
    private static let coordinateSpaceName = "mochy.paneInteractiveDismiss"
    private static let edgeActivationWidth: CGFloat = 20
    private static let minimumAxisRatio: CGFloat = 1.5
    private static let minimumAxisLead: CGFloat = 10
    private static let dismissDistanceThreshold: CGFloat = 96
    private static let dismissPredictedThreshold: CGFloat = 180

    let allowHeaderDrag: Bool
    let headerHeight: CGFloat?
    let onDismiss: () -> Void

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @ScaledMetric(relativeTo: .body) private var scaledHeaderHeight: CGFloat = 48
    @GestureState private var isGestureActive = false
    @State private var dragAxis: Axis?
    @State private var didRejectAxis = false
    @State private var didTriggerDismiss = false
    @State private var dragOffset: CGSize = .zero
    @State private var measuredHeaderHeight: CGFloat?
    @State private var containerHeight: CGFloat = 0
    @State private var pendingResetTask: Task<Void, Never>?

    private enum Axis: Equatable {
        case edgeRight
        case headerDown
    }

    private var effectiveHeaderHeight: CGFloat {
        if let headerHeight, headerHeight > 0 {
            return headerHeight
        }
        if let measuredHeaderHeight, measuredHeaderHeight > 0 {
            return measuredHeaderHeight
        }
        if containerHeight > 0 {
            return min(scaledHeaderHeight, containerHeight * 0.25)
        }
        return scaledHeaderHeight
    }

    private var dismissProgress: CGFloat {
        switch dragAxis {
        case .edgeRight:
            return min(1, max(0, dragOffset.width / Self.dismissPredictedThreshold))
        case .headerDown:
            return min(1, max(0, dragOffset.height / Self.dismissPredictedThreshold))
        case nil:
            return 0
        }
    }

    func body(content: Content) -> some View {
        ZStack {
            content
                .allowsHitTesting(dragAxis == nil)
                .scrollDisabled(dragAxis != nil)
                .onGeometryChange(for: CGFloat.self) { proxy in
                    proxy.size.height
                } action: { newHeight in
                    containerHeight = newHeight
                }
                .onPreferenceChange(PaneHeaderHeightPreferenceKey.self) { newHeight in
                    measuredHeaderHeight = newHeight
                }
                .offset(x: max(0, dragOffset.width), y: max(0, dragOffset.height))
                .opacity(1.0 - Double(dismissProgress) * 0.22)
                .animation(
                    (dragAxis == nil && !reduceMotion) ? MochyMotion.layout : nil,
                    value: dragOffset
                )
        }
        .contentShape(Rectangle())
        .coordinateSpace(name: Self.coordinateSpaceName)
        .simultaneousGesture(edgeAndHeaderDismissGesture)
        .onChange(of: isGestureActive) { _, active in
            if !active {
                if !didTriggerDismiss {
                    resetDragState()
                }
            } else if didTriggerDismiss {
                pendingResetTask?.cancel()
                pendingResetTask = nil
                resetDragState()
            }
        }
        .onDisappear {
            pendingResetTask?.cancel()
            pendingResetTask = nil
            resetDragState()
        }
    }

    private func resolveAxis(start: CGPoint, dx: CGFloat, dy: CGFloat) -> Axis? {
        if start.x <= Self.edgeActivationWidth,
           dx > Self.minimumAxisLead,
           dx > abs(dy) * Self.minimumAxisRatio {
            return .edgeRight
        }
        if allowHeaderDrag,
           start.y <= effectiveHeaderHeight,
           dy > Self.minimumAxisLead,
           dy > abs(dx) * Self.minimumAxisRatio {
            return .headerDown
        }
        return nil
    }

    private func shouldDismiss(axis: Axis, value: DragGesture.Value) -> Bool {
        let dx = value.translation.width
        let dy = value.translation.height
        let predictedDx = value.predictedEndTranslation.width
        let predictedDy = value.predictedEndTranslation.height
        switch axis {
        case .edgeRight:
            return dx > Self.dismissDistanceThreshold
                || (predictedDx > Self.dismissPredictedThreshold && predictedDx >= dx)
        case .headerDown:
            return dy > Self.dismissDistanceThreshold
                || (predictedDy > Self.dismissPredictedThreshold && predictedDy >= dy)
        }
    }

    private func resetDragState() {
        dragAxis = nil
        didRejectAxis = false
        didTriggerDismiss = false
        dragOffset = .zero
    }

    private var edgeAndHeaderDismissGesture: some Gesture {
        DragGesture(minimumDistance: 10, coordinateSpace: .named(Self.coordinateSpaceName))
            .updating($isGestureActive) { _, state, _ in
                state = true
            }
            .onChanged { value in
                if dragAxis == nil {
                    guard !didRejectAxis else { return }
                    let dx = value.translation.width
                    let dy = value.translation.height
                    guard max(abs(dx), abs(dy)) >= Self.minimumAxisLead else { return }
                    guard let axis = resolveAxis(start: value.startLocation, dx: dx, dy: dy) else {
                        didRejectAxis = true
                        return
                    }
                    dragAxis = axis
                }
                var transaction = Transaction()
                transaction.animation = nil
                withTransaction(transaction) {
                    switch dragAxis {
                    case .edgeRight:
                        dragOffset = CGSize(width: max(0, value.translation.width), height: 0)
                    case .headerDown:
                        dragOffset = CGSize(width: 0, height: max(0, value.translation.height))
                    case nil:
                        break
                    }
                }
            }
            .onEnded { value in
                guard let axis = dragAxis else {
                    resetDragState()
                    return
                }
                if shouldDismiss(axis: axis, value: value) {
                    didTriggerDismiss = true
                    onDismiss()
                    pendingResetTask?.cancel()
                    pendingResetTask = Task { @MainActor in
                        do { try await Task.sleep(for: .milliseconds(350)) } catch { return }
                        guard !Task.isCancelled, !isGestureActive, didTriggerDismiss else { return }
                        resetDragState()
                    }
                } else {
                    resetDragState()
                }
            }
    }
}

extension View {
    /// Reports the rendered height of a pane header so header drag-down dismissal
    /// tracks the actual header bounds instead of a fixed height.
    func paneDismissHeader() -> some View {
        background(
            GeometryReader { proxy in
                Color.clear.preference(
                    key: PaneHeaderHeightPreferenceKey.self,
                    value: proxy.size.height
                )
            }
        )
    }

    /// Enables interactive left-edge swipe or optional header drag-down dismissal.
    func paneInteractiveDismiss(
        allowHeaderDrag: Bool = true,
        headerHeight: CGFloat? = nil,
        onDismiss: @escaping () -> Void
    ) -> some View {
        modifier(
            PaneInteractiveDismissModifier(
                allowHeaderDrag: allowHeaderDrag,
                headerHeight: headerHeight,
                onDismiss: onDismiss
            )
        )
    }
}
