import MochyCore
import SwiftUI

/// Fullscreen 2D interactive branch tree overlay (`MAP-02` through `MAP-08`):
/// - Transparent overlay (`zIndex: 35`) preserving `MochyWindowCanvas` beams
/// - Hosts `ConversationMapCanvas`, interactive node cards, top breadcrumb,
///   bottom-left `[- / Scan / +]` Liquid Glass controls, and `ConversationMinimapView`.
struct ConversationMapView: View {
    @Bindable var controller: ConversationMapController

    let onSwitchBranch: (String) -> Void
    let onOpenEntryView: (ConversationMapNode) -> Void
    let onForkFromUserNode: (ConversationMapNode) -> Void
    let onRetryAssistantNode: (ConversationMapNode, Int64?) -> Void

    @Environment(ChatSessionStore.self) private var chatSessionStore
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyAdaptiveMetrics) private var adaptiveMetrics
    @Environment(\.mochyRegularBottomSafeInset) private var regularBottomSafeInset
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.layoutDirection) private var layoutDirection

    @State private var dragStartCamera: CGPoint?
    @State private var pinchStartZoom: CGFloat?
    @State private var lastGlideTick: Date?

    private var layout: ConversationMapLayoutResult { controller.currentLayout }

    private var liveStreamingTextBySession: [String: String] {
        guard let bid = chatSessionStore.activeBranchId,
              chatSessionStore.isStreaming,
              let last = chatSessionStore.messages.last(where: { $0.role == .assistant }) else {
            return [:]
        }
        return [bid: last.content]
    }

    var body: some View {
        GeometryReader { geo in
            let viewport = geo.size
            let globalFrame = geo.frame(in: .global)
            let effectiveSafeAreaBottom = max(geo.safeAreaInsets.bottom, adaptiveMetrics.isRegularShell ? regularBottomSafeInset : 0)
            ZStack {
                MochyWindowCanvas()
                    .ignoresSafeArea()

                ConversationMapCanvas(
                    layout: layout,
                    previewPathIds: controller.previewPathIds,
                    activePathIds: controller.activePathIds,
                    selectedNodeId: controller.selectedNodeId,
                    cameraX: controller.cameraX,
                    cameraY: controller.cameraY,
                    zoom: controller.zoom
                )

                nodeCardsLayer(viewport: viewport)
                chromeOverlay(viewport: viewport, globalFrame: globalFrame, safeAreaBottom: effectiveSafeAreaBottom)
            }
            .contentShape(Rectangle())
            .gesture(panGesture)
            .simultaneousGesture(pinchGesture)
            .onTapGesture {
                if controller.isGliding {
                    controller.isGliding = false
                    controller.velocity = .zero
                }
            }
            .background {
                if controller.isGliding && !reduceMotion {
                    TimelineView(.animation) { timeline in
                        Color.clear
                            .onChange(of: timeline.date) { _, now in
                                let dt = lastGlideTick.map { now.timeIntervalSince($0) * 1000.0 } ?? 16.0
                                lastGlideTick = now
                                controller.stepGlide(dtMs: min(50, max(1, dt)))
                            }
                    }
                }
            }
        }
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("chat.conversationMap")
    }

    // MARK: - Interactive Node Cards Layer

    private func nodeCardsLayer(viewport: CGSize) -> some View {
        let currentLayout = layout
        let leaves = controller.leafNodeIds
        let activeIds = controller.activePathIds
        let liveTexts = liveStreamingTextBySession

        return ZStack(alignment: .topLeading) {
            ForEach(currentLayout.nodes) { node in
                if let pos = currentLayout.positions[node.id] {
                    let cardSize = ConversationMapGeometry.cardSize(for: node, zoom: controller.zoom)
                    let topCenter = ConversationMapGeometry.worldToScreen(
                        CGPoint(x: CGFloat(pos.x), y: CGFloat(pos.y)),
                        cameraX: controller.cameraX,
                        cameraY: controller.cameraY,
                        zoom: controller.zoom,
                        viewport: viewport
                    )
                    let screenW = cardSize.width * controller.zoom
                    let isSelected = controller.selectedNodeId == node.id

                    ConversationMapNodeCardView(
                        node: node,
                        cardSize: cardSize,
                        zoom: controller.zoom,
                        isSelected: isSelected,
                        isActiveBranchLeaf: activeIds.contains(node.id),
                        showLeafBranchName: leaves.contains(node.id),
                        liveText: node.live.flatMap { liveTexts[$0.sessionId] },
                        retryDisabled: chatSessionStore.isStreaming || node.live?.status == .running,
                        onTap: {
                            handleTapNode(node, isLeaf: leaves.contains(node.id), viewport: viewport)
                        },
                        onQuickAction: {
                            handleQuickAction(node)
                        }
                    )
                    .offset(x: topCenter.x - screenW * 0.5, y: topCenter.y)
                }
            }
        }
        .frame(width: viewport.width, height: viewport.height, alignment: .topLeading)
    }

    // MARK: - Top Breadcrumb, Bottom-Left Controls, Bottom-Right Minimap (`MAP-07`)

    private func chromeOverlay(viewport: CGSize, globalFrame: CGRect, safeAreaBottom: CGFloat) -> some View {
        let useWideChrome = viewport.width >= 600
        let placement = ConversationMapChromePlacement.resolve(
            viewport: viewport,
            globalFrame: globalFrame,
            adaptiveMetrics: adaptiveMetrics,
            safeAreaBottom: safeAreaBottom,
            isRTL: layoutDirection == .rightToLeft
        )

        return VStack(spacing: 0) {
            breadcrumbBar(viewport: viewport, maxTitleWidth: placement.breadcrumbMaxWidth)
                .padding(.top, placement.topPad)
                .padding(.leading, placement.leadingPad)
                .padding(.trailing, placement.trailingPad)

            Spacer(minLength: 8)

            HStack(alignment: .bottom, spacing: 12) {
                zoomControlsStrip(viewport: viewport)

                Spacer(minLength: 8)

                if placement.showHelpText {
                    Text(helpText)
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink3)
                        .padding(.bottom, 6)
                }

                if placement.showMinimap {
                    ConversationMinimapView(
                        layout: layout,
                        cameraX: controller.cameraX,
                        cameraY: controller.cameraY,
                        zoom: controller.zoom,
                        viewportSize: viewport,
                        previewPathIds: controller.previewPathIds,
                        activePathIds: controller.activePathIds,
                        isWideViewport: useWideChrome && viewport.height >= 640
                    ) { worldPt, animate in
                        controller.panToWorld(
                            worldPt,
                            viewportSize: viewport,
                            animate: animate,
                            reduceMotion: reduceMotion
                        )
                    }
                }
            }
            .padding(.leading, placement.leadingPad)
            .padding(.trailing, placement.trailingPad)
            .padding(.bottom, placement.bottomPad)
        }
    }

    private func breadcrumbBar(viewport: CGSize, maxTitleWidth: CGFloat) -> some View {
        HStack(spacing: 8) {
            switch controller.scope {
            case .overview:
                HStack(spacing: 6) {
                    MochyHugeicon(.layers, size: 14)
                    Text("会话总览")
                        .font(MochyFont.captionMedium)
                    if controller.assistantWorkCount > 0 {
                        Text("\(controller.assistantWorkCount) 轮工作")
                            .font(MochyFont.caption.monospacedDigit())
                            .foregroundStyle(tokens.ink3)
                    }
                }
                .foregroundStyle(tokens.ink2)

            case .detail(_, let title):
                Button {
                    tactile.branchSwitchTick()
                    controller.leaveWork(viewportSize: viewport)
                } label: {
                    HStack(spacing: 5) {
                        MochyHugeicon(.arrowLeft, size: 14)
                        Text("会话总览")
                            .font(MochyFont.captionMedium)
                    }
                    .foregroundStyle(tokens.ink2)
                    .padding(.horizontal, 8)
                    .padding(.vertical, 6)
                    .mochyGlassSurface(.island, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                }
                .buttonStyle(.plain)
                .accessibilityLabel("返回会话总览")

                MochyHugeicon(.chevronRight, size: 12)
                    .foregroundStyle(tokens.ink3)

                Text(title)
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(tokens.ink)
                    .lineLimit(1)
                    .frame(maxWidth: maxTitleWidth, alignment: .leading)
            }
            Spacer(minLength: 8)
        }
    }

    private func zoomControlsStrip(viewport: CGSize) -> some View {
        HStack(spacing: 0) {
            zoomControlButton(icon: .minus, label: "缩小地图") {
                tactile.branchSwitchTick()
                controller.zoomBy(0.85, viewportSize: viewport, reduceMotion: reduceMotion)
            }
            zoomControlButton(icon: .scan, label: "居中当前分支") {
                tactile.branchSwitchTick()
                if reduceMotion {
                    controller.fit(viewportSize: viewport)
                } else {
                    withAnimation(MochyMotion.layout) {
                        controller.fit(viewportSize: viewport)
                    }
                }
            }
            zoomControlButton(icon: .plus, label: "放大地图") {
                tactile.branchSwitchTick()
                controller.zoomBy(1.18, viewportSize: viewport, reduceMotion: reduceMotion)
            }
        }
        .padding(3)
        .mochyGlassSurface(.popover, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
        .mochySpecularRim(cornerRadius: 10, style: .popover)
        .mochyElevation(.elev1)
    }

    private func zoomControlButton(
        icon: MochyIconName,
        label: String,
        action: @escaping () -> Void
    ) -> some View {
        Button(action: action) {
            MochyHugeicon(icon, size: 16)
                .foregroundStyle(tokens.ink2)
                .frame(width: 44, height: 44)
                .contentShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
        }
        .buttonStyle(.plain)
        .accessibilityLabel(label)
    }

    private var helpText: String {
        switch controller.scope {
        case .overview: "单击选中 · 再次点击工作卡片查看过程"
        case .detail: "单击选中 · 再次点击阅读原消息 · Esc 返回总览"
        }
    }

    // MARK: - Gestures & Node Actions (`MAP-06`, `MAP-08`)

    private var panGesture: some Gesture {
        DragGesture(minimumDistance: 4)
            .onChanged { value in
                controller.isGliding = false
                controller.isDragging = true
                if dragStartCamera == nil {
                    dragStartCamera = CGPoint(x: controller.cameraX, y: controller.cameraY)
                }
                guard let start = dragStartCamera else { return }
                let z = max(ConversationMapGeometry.minZoom, controller.zoom)
                controller.cameraX = start.x - value.translation.width / z
                controller.cameraY = start.y + value.translation.height / z
            }
            .onEnded { value in
                dragStartCamera = nil
                controller.isDragging = false
                guard !reduceMotion else { return }
                let vx = value.velocity.width
                let vy = value.velocity.height
                if hypot(vx, vy) > 40 {
                    controller.velocity = CGPoint(x: vx, y: vy)
                    lastGlideTick = Date()
                    controller.isGliding = true
                }
            }
    }

    private var pinchGesture: some Gesture {
        MagnifyGesture()
            .onChanged { value in
                controller.isGliding = false
                if pinchStartZoom == nil {
                    pinchStartZoom = controller.zoom
                }
                guard let base = pinchStartZoom else { return }
                let next = min(
                    ConversationMapGeometry.maxZoom,
                    max(ConversationMapGeometry.minZoom, base * value.magnification)
                )
                controller.zoom = next
                controller.targetZoom = next
            }
            .onEnded { _ in
                pinchStartZoom = nil
            }
    }

    private func handleTapNode(_ node: ConversationMapNode, isLeaf: Bool, viewport: CGSize) {
        if controller.isGliding {
            controller.isGliding = false
            controller.velocity = .zero
            return
        }
        if controller.selectedNodeId != node.id {
            tactile.branchSwitchTick()
            controller.selectedNodeId = node.id
            return
        }
        if node.work != nil {
            tactile.branchSwitchTick()
            controller.enterWork(node, viewportSize: viewport)
        } else if isLeaf, let bid = node.message.branchId, !bid.isEmpty {
            tactile.modeToggle()
            controller.close()
            onSwitchBranch(bid)
        } else {
            tactile.modeToggle()
            controller.close()
            onOpenEntryView(node)
        }
    }

    private func handleQuickAction(_ node: ConversationMapNode) {
        tactile.modeToggle()
        if let work = node.work {
            controller.close()
            if let finalNode = controller.collapsedDetailNodes.first(where: { $0.id == work.finalId }),
               let bid = finalNode.message.branchId, !bid.isEmpty {
                onSwitchBranch(bid)
            } else if let bid = node.message.branchId, !bid.isEmpty {
                onSwitchBranch(bid)
            }
        } else if node.message.role == .user {
            controller.close()
            onForkFromUserNode(node)
        } else {
            let userTurnNo = ChatViewHelpers.resolveRetryUserTurnNo(
                for: node,
                rawMessages: controller.rawMessages,
                fallbackMessages: chatSessionStore.messages
            )
            controller.close()
            onRetryAssistantNode(node, userTurnNo)
        }
    }
}
