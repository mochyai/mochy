import Foundation
import MochyCore
import Observation
import SwiftUI

/// Camera, layout, scope drill-in, and gesture inertia state machine for `ConversationMap`
/// (`MAP-01`, `MAP-05`, `MAP-08`). Live sync & 3s ended-hold tracking live in
/// `ConversationMapController+Sync.swift`.
@Observable
@MainActor
final class ConversationMapController {
    static let liveEndHoldSeconds: TimeInterval = 3.0
    static let glideDecayPerMs: Double = 0.998

    enum Scope: Equatable {
        case overview
        case detail(workNodeId: String, title: String)
    }

    struct CameraSnapshot: Equatable {
        let x: CGFloat
        let y: CGFloat
        let zoom: CGFloat
        let selectedNodeId: String?
    }

    // Data & sync state
    var isOpen: Bool = false
    var isLoading: Bool = false
    var mapError: String?
    var treeId: String?
    var rawMessages: [ChatMessageItem] = []
    var scope: Scope = .overview
    var selectedNodeId: String?
    var activeMessageId: String = ""

    // Camera state
    var cameraX: CGFloat = 0
    var cameraY: CGFloat = 118
    var zoom: CGFloat = 1.0
    var targetZoom: CGFloat = 1.0
    var isDragging: Bool = false
    var velocity: CGPoint = .zero
    var isGliding: Bool = false

    // Live runs & 3s ended-hold tracking (`MAP-05`)
    var liveRuns: [ConversationMapLiveRun] = []
    var liveParentBySession: [String: String] = [:]
    var branchNamesBySession: [String: String] = [:]
    var seenRunningKeys: Set<String> = []
    var endedHoldDeadlines: [String: Date] = [:]
    var overviewSnapshot: CameraSnapshot?

    var syncDebounceTask: Task<Void, Never>?
    var pollTask: Task<Void, Never>?
    var holdCleanupTask: Task<Void, Never>?
    var inflightFetch: Bool = false
    var pendingRefetch: Bool = false
    var backoffSeconds: Double = 1.0
    var openGeneration: UInt64 = 0

    // MARK: - Computed Layout & Paths

    var collapsedDetailNodes: [ConversationMapNode] {
        let base = ConversationMapLayoutEngine.buildNodes(
            from: rawMessages,
            liveRuns: liveRuns,
            liveParentBySession: liveParentBySession,
            branchNames: branchNamesBySession
        )
        return ConversationMapLayoutEngine.collapseTools(base)
    }

    var overviewNodes: [ConversationMapNode] {
        ConversationMapLayoutEngine.workGroups(
            from: collapsedDetailNodes,
            activeMessageId: activeMessageId
        )
    }

    var assistantWorkCount: Int {
        overviewNodes.filter { $0.work != nil }.count
    }

    var currentLayout: ConversationMapLayoutResult {
        switch scope {
        case .overview:
            let nodes = overviewNodes
            let activeOwner = ConversationMapLayoutEngine.owner(in: nodes, of: activeMessageId)
            return ConversationMapLayoutEngine.layout(nodes: nodes, activeId: activeOwner)
        case .detail(let workNodeId, _):
            let detailNodes: [ConversationMapNode]
            if let workNode = overviewNodes.first(where: { $0.id == workNodeId }) {
                detailNodes = ConversationMapLayoutEngine.workDetail(
                    for: workNode,
                    in: collapsedDetailNodes
                )
            } else {
                detailNodes = collapsedDetailNodes
            }
            let activeOwner = ConversationMapLayoutEngine.owner(in: detailNodes, of: activeMessageId)
            return ConversationMapLayoutEngine.layout(nodes: detailNodes, activeId: activeOwner)
        }
    }

    var previewPathIds: Set<String> {
        guard let selectedNodeId else { return [] }
        return Set(ConversationMapLayoutEngine.path(in: currentLayout.nodes, to: selectedNodeId))
    }

    var activePathIds: Set<String> {
        Set(currentLayout.activePath)
    }

    var leafNodeIds: Set<String> {
        let parentIds = Set(currentLayout.nodes.compactMap(\.parentId))
        return Set(currentLayout.nodes.map(\.id).filter { !parentIds.contains($0) })
    }

    // MARK: - Scope Navigation & Camera Controls (`MAP-07`, `MAP-08`)

    func enterWork(_ workNode: ConversationMapNode, viewportSize: CGSize) {
        guard let work = workNode.work else { return }
        overviewSnapshot = CameraSnapshot(
            x: cameraX,
            y: cameraY,
            zoom: zoom,
            selectedNodeId: selectedNodeId
        )
        let entryTitle: String = {
            if let entryId = work.entryId,
               let entry = collapsedDetailNodes.first(where: { $0.id == entryId }) {
                let text = entry.summary.trimmingCharacters(in: .whitespacesAndNewlines)
                if !text.isEmpty { return text }
            }
            return "工作详情"
        }()
        scope = .detail(workNodeId: workNode.id, title: entryTitle)
        selectedNodeId = work.finalId
        fit(viewportSize: viewportSize)
    }

    func leaveWork(viewportSize: CGSize) {
        scope = .overview
        if let snap = overviewSnapshot {
            cameraX = snap.x
            cameraY = snap.y
            zoom = snap.zoom
            targetZoom = snap.zoom
            selectedNodeId = snap.selectedNodeId
            overviewSnapshot = nil
        } else {
            fit(viewportSize: viewportSize)
        }
    }

    func fit(viewportSize: CGSize) {
        isGliding = false
        velocity = .zero
        let layout = currentLayout
        guard !layout.positions.isEmpty else {
            cameraX = 0
            cameraY = 118
            zoom = 1.0
            targetZoom = 1.0
            return
        }
        let maxAbsX = layout.positions.values.map { abs($0.x) }.max() ?? 0
        let maxY = layout.positions.values.map(\.y).max() ?? 0
        let cardW = layout.nodes.contains(where: { $0.work != nil })
            ? ConversationMapLayoutEngine.overviewWorkCardWidth
            : ConversationMapLayoutEngine.detailNodeCardWidth
        let totalW = max(cardW, 2.0 * maxAbsX + cardW)
        let totalH = max(160.0, maxY + 180.0)
        let zx = (Double(viewportSize.width) - 90.0) / totalW
        let zy = (Double(viewportSize.height) - 190.0) / totalH
        let nextZoom = CGFloat(min(1.0, max(Double(ConversationMapGeometry.minZoom), min(zx, zy))))
        cameraX = 0
        cameraY = 118
        zoom = nextZoom
        targetZoom = nextZoom
    }

    func zoomBy(_ factor: CGFloat, viewportSize: CGSize, reduceMotion: Bool) {
        isGliding = false
        velocity = .zero
        let next = min(ConversationMapGeometry.maxZoom, max(ConversationMapGeometry.minZoom, targetZoom * factor))
        targetZoom = next
        if reduceMotion {
            zoom = next
        } else {
            withAnimation(MochyMotion.layout) {
                zoom = next
            }
        }
    }

    func panToWorld(_ worldPoint: CGPoint, viewportSize: CGSize, animate: Bool, reduceMotion: Bool) {
        isGliding = false
        velocity = .zero
        let nextX = worldPoint.x
        let nextY = viewportSize.height * 0.5 - worldPoint.y * zoom
        if animate && !reduceMotion {
            withAnimation(MochyMotion.layout) {
                cameraX = nextX
                cameraY = nextY
            }
        } else {
            cameraX = nextX
            cameraY = nextY
        }
    }

    func stepGlide(dtMs: Double) {
        guard isGliding, dtMs > 0 else { return }
        let decay = pow(Self.glideDecayPerMs, dtMs)
        let dx = velocity.x * CGFloat(dtMs / 1000.0)
        let dy = velocity.y * CGFloat(dtMs / 1000.0)
        cameraX -= dx / max(ConversationMapGeometry.minZoom, zoom)
        cameraY += dy
        velocity = CGPoint(x: velocity.x * CGFloat(decay), y: velocity.y * CGFloat(decay))
        if hypot(velocity.x, velocity.y) < 12 {
            isGliding = false
            velocity = .zero
        }
    }
}
