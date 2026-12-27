import Foundation
import MochyCore
import os
import SwiftUI

private let mapSyncLogger = Logger(subsystem: "ai.mochy.ios", category: "ConversationMapSync")

/// Live tree fetching, 80ms single-flight debounced sync, 5s running/offline polling,
/// exponential backoff, and strict 3s ended-hold tracking (`MAP-01`, `MAP-05`).
@MainActor
extension ConversationMapController {
    func toggle(chat: ChatSessionStore, listStore: ConversationListStore, viewportSize: CGSize) async {
        if isOpen {
            close()
            return
        }
        await open(chat: chat, listStore: listStore, viewportSize: viewportSize)
    }

    func open(
        chat: ChatSessionStore,
        listStore: ConversationListStore,
        viewportSize: CGSize,
        restoredSnapshot: ChatMapContinuitySnapshot? = nil
    ) async {
        guard !isLoading else { return }
        guard let targetId = chat.activeTreeId ?? chat.activeBranchId else { return }

        let expectedBranchId = chat.activeBranchId
        openGeneration &+= 1
        let gen = openGeneration
        isLoading = true
        mapError = nil
        defer {
            if openGeneration == gen {
                isLoading = false
            }
        }

        do {
            let snapshot = try await chat.fetchTreeSnapshot(
                treeOrBranchId: targetId
            )
            guard openGeneration == gen, chat.activeBranchId == expectedBranchId else { return }
            treeId = snapshot.treeId
            rawMessages = snapshot.messages
            activeMessageId = chat.messages.last(where: { !$0.isHidden })?.id
                ?? snapshot.messages.last?.id
                ?? ""
            scope = .overview
            overviewSnapshot = nil
            refreshBranchMetadata(from: listStore, snapshot: nil)
            isOpen = true
            if let restored = restoredSnapshot, restored.isOpen {
                if let workId = restored.detailWorkNodeId,
                   let title = restored.detailWorkTitle,
                   overviewNodes.contains(where: { $0.id == workId }) {
                    scope = .detail(workNodeId: workId, title: title)
                    if let rv = restored.returnViewport {
                        let clampedReturnZoom = min(
                            ConversationMapGeometry.maxZoom,
                            max(ConversationMapGeometry.minZoom, rv.zoom)
                        )
                        overviewSnapshot = CameraSnapshot(
                            x: rv.x,
                            y: rv.y,
                            zoom: clampedReturnZoom,
                            selectedNodeId: rv.selectedNodeId
                        )
                    }
                }
                let clampedZoom = min(
                    ConversationMapGeometry.maxZoom,
                    max(ConversationMapGeometry.minZoom, restored.scale)
                )
                zoom = clampedZoom
                targetZoom = clampedZoom
                cameraX = restored.offsetX
                cameraY = restored.offsetY
                if let savedSelected = restored.selectedNodeId,
                   currentLayout.nodes.contains(where: { $0.id == savedSelected }) {
                    selectedNodeId = savedSelected
                } else {
                    selectedNodeId = ConversationMapLayoutEngine.owner(in: currentLayout.nodes, of: activeMessageId)
                }
            } else {
                selectedNodeId = ConversationMapLayoutEngine.owner(in: overviewNodes, of: activeMessageId)
                fit(viewportSize: viewportSize)
            }
            backoffSeconds = 1.0
            startPollingIfNeeded(chat: chat, listStore: listStore, generation: gen)
        } catch {
            if error is CancellationError { return }
            guard openGeneration == gen, chat.activeBranchId == expectedBranchId else { return }
            mapError = "地图加载失败，点击重试"
        }
    }

    func close() {
        openGeneration &+= 1
        isLoading = false
        inflightFetch = false
        pendingRefetch = false
        isOpen = false
        scope = .overview
        overviewSnapshot = nil
        isGliding = false
        velocity = .zero
        syncDebounceTask?.cancel()
        syncDebounceTask = nil
        pollTask?.cancel()
        pollTask = nil
        holdCleanupTask?.cancel()
        holdCleanupTask = nil
    }

    func resetForBranchSwitch() {
        close()
        treeId = nil
        rawMessages = []
        liveRuns = []
        seenRunningKeys.removeAll()
        endedHoldDeadlines.removeAll()
        mapError = nil
    }

    func notifyActivityChanged(chat: ChatSessionStore, listStore: ConversationListStore) {
        guard isOpen, let treeId else { return }
        let gen = openGeneration
        refreshBranchMetadata(from: listStore, snapshot: nil)
        syncDebounceTask?.cancel()
        syncDebounceTask = Task { [weak self] in
            do {
                try await Task.sleep(for: .milliseconds(80))
            } catch {
                return
            }
            guard !Task.isCancelled, let self, self.isOpen, self.openGeneration == gen else { return }
            await self.refreshTreeSingleFlight(
                chat: chat,
                listStore: listStore,
                treeId: treeId,
                generation: gen
            )
        }
    }

    private func refreshTreeSingleFlight(
        chat: ChatSessionStore,
        listStore: ConversationListStore,
        treeId: String,
        generation: UInt64
    ) async {
        guard isOpen, openGeneration == generation, self.treeId == treeId else { return }
        if inflightFetch {
            pendingRefetch = true
            return
        }
        inflightFetch = true
        defer {
            if openGeneration == generation {
                inflightFetch = false
            }
        }

        while !Task.isCancelled, isOpen, openGeneration == generation, self.treeId == treeId {
            pendingRefetch = false
            do {
                let snapshot = try await chat.fetchTreeSnapshot(
                    treeOrBranchId: treeId
                )
                guard isOpen, openGeneration == generation, self.treeId == treeId else { return }
                rawMessages = snapshot.messages
                backoffSeconds = 1.0
                mapError = nil
                if let last = chat.messages.last(where: { !$0.isHidden }) {
                    activeMessageId = last.id
                }
                refreshBranchMetadata(from: listStore, snapshot: nil)
                if !pendingRefetch {
                    return
                }
            } catch {
                if error is CancellationError { return }
                guard isOpen, openGeneration == generation, self.treeId == treeId else { return }
                let delay = backoffSeconds
                backoffSeconds = min(30.0, backoffSeconds * 2.0)
                mapSyncLogger.debug("Map tree refresh failed, retrying in \(delay)s: \(error.localizedDescription)")
                do {
                    try await Task.sleep(for: .seconds(delay))
                } catch {
                    return
                }
            }
        }
    }

    private func startPollingIfNeeded(
        chat: ChatSessionStore,
        listStore: ConversationListStore,
        generation: UInt64
    ) {
        pollTask?.cancel()
        guard isOpen, openGeneration == generation, let treeId else { return }
        pollTask = Task { [weak self] in
            while !Task.isCancelled {
                do {
                    try await Task.sleep(for: .seconds(5))
                } catch {
                    break
                }
                guard !Task.isCancelled,
                      let self,
                      self.isOpen,
                      self.openGeneration == generation,
                      self.treeId == treeId else { break }
                let hasRunning = !self.liveRuns.isEmpty || chat.isStreaming
                let feedOffline = listStore.feedStatus != .live
                guard hasRunning || feedOffline else { continue }
                do {
                    let snap = try await chat.fetchActivityTree(treeId: treeId)
                    guard self.isOpen, self.openGeneration == generation, self.treeId == treeId else { break }
                    self.refreshBranchMetadata(from: listStore, snapshot: snap)
                } catch {
                    if error is CancellationError { break }
                    mapSyncLogger.debug("Map activity tree poll failed: \(error.localizedDescription)")
                }
                await self.refreshTreeSingleFlight(
                    chat: chat,
                    listStore: listStore,
                    treeId: treeId,
                    generation: generation
                )
            }
        }
    }

    func refreshBranchMetadata(
        from listStore: ConversationListStore,
        snapshot: ActivitySnapshotResponse?
    ) {
        let now = Date()
        var branches: [BranchBrief] = []
        if let treeId, let entry = snapshot?.trees[treeId] {
            branches = entry.branches
        } else if let treeId {
            branches = listStore.allBranches
                .filter { $0.treeId == treeId }
                .map(\.branch)
        }

        var names: [String: String] = [:]
        var parents: [String: String] = [:]
        var nextLive: [ConversationMapLiveRun] = []

        var idByRowNo: [Int64: String] = [:]
        var lastIdByBranch: [String: String] = [:]
        for msg in rawMessages {
            if let no = msg.rowNo { idByRowNo[no] = msg.id }
            if let bid = msg.branchId { lastIdByBranch[bid] = msg.id }
        }

        for b in branches {
            if !b.title.isEmpty { names[b.branchId] = b.title }
            if let parentMsgId = idByRowNo[b.pathEnd] ?? lastIdByBranch[b.branchId] {
                parents[b.branchId] = parentMsgId
            }

            if b.running, let runId = b.activeRun?.runId, !runId.isEmpty {
                let key = "\(b.branchId):\(runId)"
                seenRunningKeys.insert(key)
                endedHoldDeadlines.removeValue(forKey: key)
                nextLive.append(
                    ConversationMapLiveRun(sessionId: b.branchId, runId: runId, status: .running)
                )
            } else if let latest = b.latestRun, !latest.runId.isEmpty {
                let key = "\(b.branchId):\(latest.runId)"
                // Strict MAP-05 rule: ONLY show 3s ended hold if this map saw the run while running.
                if seenRunningKeys.contains(key) {
                    let deadline = endedHoldDeadlines[key] ?? now.addingTimeInterval(Self.liveEndHoldSeconds)
                    endedHoldDeadlines[key] = deadline
                    if deadline > now {
                        let mappedStatus: ConversationMapLiveStatus = switch latest.status {
                        case .running: .running
                        case .succeeded: .succeeded
                        case .failed: .failed
                        case .cancelled: .cancelled
                        case .interrupted: .interrupted
                        }
                        nextLive.append(
                            ConversationMapLiveRun(sessionId: b.branchId, runId: latest.runId, status: mappedStatus)
                        )
                    } else {
                        seenRunningKeys.remove(key)
                        endedHoldDeadlines.removeValue(forKey: key)
                    }
                }
            }
        }

        branchNamesBySession = names
        liveParentBySession = parents
        liveRuns = nextLive
        scheduleHoldCleanupIfNeeded()
    }

    private func scheduleHoldCleanupIfNeeded() {
        holdCleanupTask?.cancel()
        guard let earliest = endedHoldDeadlines.values.min() else {
            holdCleanupTask = nil
            return
        }
        let wait = max(0.05, earliest.timeIntervalSinceNow + 0.05)
        holdCleanupTask = Task { [weak self] in
            do {
                try await Task.sleep(for: .seconds(wait))
            } catch {
                return
            }
            guard !Task.isCancelled, let self else { return }
            self.holdCleanupTask = nil
            let now = Date()
            for (k, deadline) in self.endedHoldDeadlines where deadline <= now {
                self.seenRunningKeys.remove(k)
                self.endedHoldDeadlines.removeValue(forKey: k)
            }
            self.liveRuns.removeAll { run in
                run.status != .running && self.endedHoldDeadlines["\(run.sessionId):\(run.runId)"] == nil
            }
            if !self.endedHoldDeadlines.isEmpty {
                self.scheduleHoldCleanupIfNeeded()
            }
        }
    }
}
