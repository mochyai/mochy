import MochyCore
import SwiftUI

// MARK: - 400ms Hold + 4% Bubble Sink Modifier (`sink.ts`, `useMessageMenuTrigger.ts`)

/// Implements Web's exact touch hold physics:
/// - Waits 400ms without drag (>10pt cancels so scrolling never jitters the bubble).
/// - Sinks bubble by `minScale = max(0.96, 1 - 8 / max(w, h, 1))` using `MochyMotion.stream`
///   and drops shadow `.bubble -> .contact` while firing `onTrigger(globalPoint)`.
/// - Holds down while finger stays pressed, then rises smoothly with `MochyMotion.layout`.
struct MessageBubbleSinkModifier: ViewModifier {
    private enum TouchPhase: Equatable {
        case idle
        case pressing(origin: CGPoint)
        case cancelled
        case triggered
    }

    let enabled: Bool
    let onTrigger: (CGPoint) -> Void

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @GestureState private var isGestureActive = false
    @State private var touchPhase: TouchPhase = .idle
    @State private var isSunk = false
    @State private var bubbleFrame: CGRect = .zero
    @State private var sinkAnchor: UnitPoint = .center

    private var sinkScale: CGFloat {
        guard isSunk, !reduceMotion else { return 1.0 }
        let longest = max(bubbleFrame.width, bubbleFrame.height, 1.0)
        return max(0.96, 1.0 - 8.0 / longest)
    }

    func body(content: Content) -> some View {
        content
            .allowsHitTesting(touchPhase != .triggered)
            .onGeometryChange(for: CGRect.self) { proxy in
                proxy.frame(in: .global)
            } action: { newFrame in
                bubbleFrame = newFrame
            }
            .mochyElevation(isSunk ? .contact : .bubble)
            .scaleEffect(sinkScale, anchor: sinkAnchor)
            .animation(
                reduceMotion ? nil : (isSunk ? MochyMotion.stream : MochyMotion.layout),
                value: isSunk
            )
            // Keep the long-press permanently installed with `.all` when enabled (never `.none`)
            // so it preempts subview links and buttons cleanly at 400ms instead of firing on lift.
            .highPriorityGesture(
                LongPressGesture(minimumDuration: 0.4, maximumDistance: 10)
                    .onEnded { _ in
                        consumePressAndTrigger()
                    },
                including: enabled ? .all : .subviews
            )
            .simultaneousGesture(
                DragGesture(minimumDistance: 0, coordinateSpace: .global)
                    .updating($isGestureActive) { _, state, _ in
                        state = true
                    }
                    .onChanged { value in
                        guard enabled else { return }
                        switch touchPhase {
                        case .idle:
                            touchPhase = .pressing(origin: value.startLocation)
                            let localX = bubbleFrame.width > 0
                                ? min(1, max(0, (value.startLocation.x - bubbleFrame.minX) / bubbleFrame.width))
                                : 0.5
                            let localY = bubbleFrame.height > 0
                                ? min(1, max(0, (value.startLocation.y - bubbleFrame.minY) / bubbleFrame.height))
                                : 0.5
                            sinkAnchor = UnitPoint(x: localX, y: localY)
                        case .pressing(let origin):
                            if hypot(value.location.x - origin.x, value.location.y - origin.y) > 10 {
                                cancelHold(keepCancelledUntilLift: true)
                            }
                        case .cancelled, .triggered:
                            break
                        }
                    }
                    .onEnded { _ in
                        resetTouch()
                    },
                including: enabled ? .all : .subviews
            )
            .onChange(of: isGestureActive) { _, active in
                if !active {
                    resetTouch()
                }
            }
            .onChange(of: enabled) { _, isEnabled in
                if !isEnabled {
                    resetTouch()
                }
            }
            .onDisappear {
                resetTouch()
            }
    }

    private func consumePressAndTrigger() {
        guard enabled else { return }
        let triggerPoint: CGPoint
        switch touchPhase {
        case .pressing(let origin):
            triggerPoint = origin
        case .idle:
            triggerPoint = CGPoint(x: bubbleFrame.midX, y: bubbleFrame.midY)
        case .cancelled, .triggered:
            return
        }
        touchPhase = .triggered
        isSunk = true
        onTrigger(triggerPoint)
    }

    private func cancelHold(keepCancelledUntilLift: Bool) {
        touchPhase = keepCancelledUntilLift ? .cancelled : .idle
        if isSunk {
            isSunk = false
        }
    }

    private func resetTouch() {
        cancelHold(keepCancelledUntilLift: false)
    }
}

// MARK: - Horizontal Glass Popover Strip + Sibling 12×6pt Arrow (`MessageMenu.vue`)

struct MessageMenuOverlayView: View {
    let request: MessageMenuRequest
    let onSelect: (MessageMenuAction) -> Void
    let onDismiss: () -> Void

    @Environment(AppNavigationRouter.self) private var router: AppNavigationRouter?
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyAdaptiveMetrics) private var adaptiveMetrics
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var appeared = false
    @State private var measuredContentSize: CGSize = .zero
    @State private var escapeHandlerId = UUID()

    private let minCellWidth: CGFloat = 52
    private let minCellHeight: CGFloat = 48
    private let panelPadding: CGFloat = 4
    private let cellSpacing: CGFloat = 2
    private let fingerClearance: CGFloat = 24
    private let screenGutter: CGFloat = 16
    private let arrowWidth: CGFloat = 12
    private let arrowHeight: CGFloat = 6
    private let arrowInset: CGFloat = 20

    var body: some View {
        GeometryReader { proxy in
            let actions = request.actions
            let maxPanelWidth = max(0, proxy.size.width - screenGutter * 2)
            let estimatedWidth = CGFloat(actions.count) * minCellWidth
                + CGFloat(max(0, actions.count - 1)) * cellSpacing
                + panelPadding * 2
            let estimatedHeight = minCellHeight + panelPadding * 2
            let contentWidth = measuredContentSize.width > 0 ? measuredContentSize.width : estimatedWidth
            let panelWidth = min(maxPanelWidth, contentWidth)
            let panelHeight = measuredContentSize.height > 0 ? measuredContentSize.height : estimatedHeight

            let frame = proxy.frame(in: .global)
            let localX = request.globalPoint.x - frame.minX
            let localY = request.globalPoint.y - frame.minY

            let minLeft = screenGutter
            let maxLeft = max(minLeft, proxy.size.width - screenGutter - panelWidth)
            let rawLeft = min(maxLeft, max(minLeft, localX - panelWidth * 0.5))

            let topSafe = proxy.safeAreaInsets.top + screenGutter
            let bottomSafe = proxy.safeAreaInsets.bottom + screenGutter
            let maxTop = max(topSafe, proxy.size.height - bottomSafe - panelHeight)
            let aboveTop = localY - fingerClearance - arrowHeight - panelHeight
            let preferredAbove = aboveTop >= topSafe
            let rawTop = preferredAbove
                ? min(maxTop, max(topSafe, aboveTop))
                : min(maxTop, max(topSafe, localY + fingerClearance + arrowHeight))

            let localDivisions = adaptiveMetrics.divisionCGRects.map { $0.offsetBy(dx: -frame.minX, dy: -frame.minY) }
            let localOcclusions = adaptiveMetrics.occlusionCGRects.map { $0.offsetBy(dx: -frame.minX, dy: -frame.minY) }
            let clamped = MessageMenuPlacement.avoidReservedRegions(
                origin: CGPoint(x: rawLeft, y: rawTop),
                panelSize: CGSize(width: panelWidth, height: panelHeight),
                boundsX: minLeft...maxLeft,
                boundsY: topSafe...maxTop,
                anchor: CGPoint(x: localX, y: localY),
                divisionRegions: localDivisions,
                occlusionRegions: localOcclusions
            )
            let panelLeft = clamped.x
            let panelTop = clamped.y
            let placeAbove = (panelTop + panelHeight * 0.5) <= localY

            let arrowMinX = panelLeft + min(arrowInset, panelWidth * 0.5)
            let arrowMaxX = panelLeft + max(panelWidth - arrowInset, panelWidth * 0.5)
            let arrowCenterX = min(arrowMaxX, max(arrowMinX, localX))
            let arrowTopY = placeAbove ? (panelTop + panelHeight) : (panelTop - arrowHeight)

            let anchorX = panelWidth > 0 ? (arrowCenterX - panelLeft) / panelWidth : 0.5
            let popAnchor = UnitPoint(x: anchorX, y: placeAbove ? 1.0 : 0.0)

            ZStack(alignment: .topLeading) {
                Color.clear
                    .contentShape(Rectangle())
                    .onTapGesture(perform: onDismiss)

                // Independent sibling 12x6pt glass triangle arrow (never clipped by panel opacity).
                Color.clear
                    .frame(width: arrowWidth, height: arrowHeight)
                    .mochyGlassSurface(.popover, in: MenuArrowShape(pointingDown: placeAbove), interactive: false)
                    .position(x: arrowCenterX, y: arrowTopY + arrowHeight * 0.5)
                    .opacity(appeared || reduceMotion ? 1.0 : 0.0)
                    .allowsHitTesting(false)

                // Horizontal glass action strip (14pt radius, min 52x48pt cells for Dynamic Type).
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: cellSpacing) {
                        ForEach(actions) { action in
                            Button {
                                onSelect(action)
                            } label: {
                                VStack(spacing: 4) {
                                    MochyHugeicon(action.icon, size: 18)
                                    Text(action.label)
                                        .font(MochyFont.metaMedium)
                                        .lineLimit(1)
                                }
                                .foregroundStyle(tokens.ink)
                                .padding(.horizontal, 4)
                                .frame(minWidth: minCellWidth, minHeight: minCellHeight)
                                .contentShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                            }
                            .buttonStyle(MessageMenuCellButtonStyle(pressedFill: tokens.fill2))
                            .accessibilityIdentifier("messageMenu.\(action.rawValue)")
                        }
                    }
                    .padding(panelPadding)
                    .onGeometryChange(for: CGSize.self) { $0.size } action: { newSize in
                        measuredContentSize = newSize
                    }
                }
                .scrollBounceBehavior(.basedOnSize)
                .frame(width: panelWidth)
                .fixedSize(horizontal: false, vertical: true)
                .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))
                .mochyGlassSurface(.popover, in: RoundedRectangle(cornerRadius: 14, style: .continuous), interactive: false)
                .mochySpecularRim(cornerRadius: 14, style: .popover)
                .mochyElevation(.elev2)
                .scaleEffect(appeared || reduceMotion ? 1.0 : 0.6, anchor: popAnchor)
                .opacity(appeared || reduceMotion ? 1.0 : 0.0)
                .offset(x: panelLeft, y: panelTop)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .onAppear {
                if let router {
                    router.registerEscapeHandler(
                        id: escapeHandlerId,
                        priority: EscapeHandlerPriority.messageMenu,
                        tab: .chat
                    ) { [weak router] in
                        guard let router, router.effectiveActiveTab == .chat else { return false }
                        onDismiss()
                        return true
                    }
                }
                if reduceMotion {
                    appeared = true
                } else {
                    withAnimation(MochyMotion.pop) {
                        appeared = true
                    }
                }
            }
            .onDisappear {
                router?.unregisterEscapeHandler(id: escapeHandlerId)
            }
        }
        .ignoresSafeArea()
        .accessibilityIdentifier("chat.messageMenu")
    }
}
