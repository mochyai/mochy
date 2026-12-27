import ActivityKit
import Foundation
import MochyCore
import Observation

/// Manages ActivityKit Live Activities across active branches, adopts or cleans up cold-restart
/// orphan system activities, keeps `staleDate` refreshed on every update, and uploads ActivityKit
/// push tokens to the Mochy backend whenever push capability is enabled.
/// Stores Sendable activity IDs rather than non-Sendable `Activity` handles so all async
/// ActivityKit calls satisfy Swift 6 strict concurrency cleanly.
@Observable
@MainActor
public final class LiveActivityCoordinator {
    /// Active runs mark themselves stale after 30 minutes without an update so a disconnected
    /// Lock Screen banner never lingers indefinitely in an active state.
    public static let activeStaleInterval: TimeInterval = 30 * 60
    private static let minStaleRefreshInterval: TimeInterval = 5 * 60

    public struct BranchStatus: Sendable {
        public let branchId: String
        public let title: String
        public let isRunning: Bool
        public let latestOutcome: RunOutcomeStatus?

        public init(
            branchId: String,
            title: String,
            isRunning: Bool,
            latestOutcome: RunOutcomeStatus?
        ) {
            self.branchId = branchId
            self.title = title
            self.isRunning = isRunning
            self.latestOutcome = latestOutcome
        }
    }

    struct StateSignature: Equatable {
        let title: String
        let phase: MochyRunActivityState.Phase
        let statusText: String
        let activeToolName: String?
        let hasPendingQuestion: Bool

        init(state: MochyRunActivityState) {
            self.title = state.title
            self.phase = state.phase
            self.statusText = state.statusText
            self.activeToolName = state.activeToolName
            self.hasPendingQuestion = state.hasPendingQuestion
        }
    }

    struct SentRecord {
        let signature: StateSignature
        let sentAt: Date
    }

    struct SystemActivitySnapshot: Sendable {
        let id: String
        let branchId: String
        let title: String
        let state: MochyRunActivityState
        let isStale: Bool
    }

    private var activityIDsByBranch: [String: String] = [:]
    private var tokenTasks: [String: Task<Void, Never>] = [:]
    private var lastSentByBranch: [String: SentRecord] = [:]
    private var tokenUploadHandler: (@Sendable (String, String) async -> Void)?

    public init() {}

    public var trackedBranchIDs: Set<String> {
        Set(activityIDsByBranch.keys)
    }

    public func configureTokenUploader(_ handler: @escaping @Sendable (String, String) async -> Void) {
        self.tokenUploadHandler = handler
    }

    public static func staleDate(for state: MochyRunActivityState, now: Date = Date()) -> Date {
        switch state.phase {
        case .thinking, .runningTool, .responding, .waitingQuestion:
            return now.addingTimeInterval(activeStaleInterval)
        case .succeeded, .failed, .cancelled:
            return now
        }
    }

    public func startOrUpdate(
        state: MochyRunActivityState,
        pushEnabled: Bool,
        forceUpdate: Bool = false
    ) {
        guard ActivityAuthorizationInfo().areActivitiesEnabled else { return }

        let branchId = state.branchId
        let now = Date()
        let nextStaleDate = Self.staleDate(for: state, now: now)
        let signature = StateSignature(state: state)

        if let existingId = activityIDsByBranch[branchId] ?? Self.findAliveActivityID(forBranch: branchId) {
            activityIDsByBranch[branchId] = existingId
            if pushEnabled && tokenTasks[branchId] == nil {
                observePushTokens(for: branchId, activityId: existingId)
            }
            if !forceUpdate,
               let last = lastSentByBranch[branchId],
               last.signature == signature,
               now.timeIntervalSince(last.sentAt) < Self.minStaleRefreshInterval {
                return
            }
            lastSentByBranch[branchId] = SentRecord(signature: signature, sentAt: now)
            Task {
                await Self.updateActivity(id: existingId, state: state, staleDate: nextStaleDate)
            }
            return
        }

        let attributes = MochyRunActivityAttributes(
            branchId: branchId,
            title: state.title.isEmpty ? "新对话" : state.title
        )
        let content = ActivityContent(state: state, staleDate: nextStaleDate)

        do {
            let activity = try Activity.request(
                attributes: attributes,
                content: content,
                pushType: pushEnabled ? .token : nil
            )
            let activityId = activity.id
            activityIDsByBranch[branchId] = activityId
            lastSentByBranch[branchId] = SentRecord(signature: signature, sentAt: now)
            if pushEnabled {
                observePushTokens(for: branchId, activityId: activityId)
            }
        } catch {
            // Simulator or disabled Live Activity permission: fail gracefully without blocking chat.
        }
    }

    public func end(
        branchId: String,
        finalState: MochyRunActivityState,
        keepVisibleSeconds: TimeInterval = 12
    ) {
        tokenTasks.removeValue(forKey: branchId)?.cancel()
        lastSentByBranch.removeValue(forKey: branchId)
        guard let activityId = activityIDsByBranch.removeValue(forKey: branchId)
            ?? Self.findAliveActivityID(forBranch: branchId) else {
            return
        }
        let staleDate = Date().addingTimeInterval(max(keepVisibleSeconds, 1))
        Task {
            await Self.endActivity(
                id: activityId,
                finalState: finalState,
                staleDate: staleDate,
                keepVisibleSeconds: keepVisibleSeconds
            )
        }
    }

    /// Scans system `Activity<MochyRunActivityAttributes>.activities` on launch or foreground:
    /// - Re-adopts still-running activities (restoring ID map, push-token observation, and fresh `staleDate`).
    /// - Deduplicates multiple activities for the same branch.
    /// - Ends orphaned or already-finished activities cleanly.
    public func reconcileSystemActivities(
        branches: [String: BranchStatus],
        activeChatState: MochyRunActivityState?,
        pushEnabled: Bool
    ) {
        let aliveSnapshots = Self.aliveSystemActivities()
        let aliveIDs = Set(aliveSnapshots.map(\.id))

        for (branchId, trackedID) in activityIDsByBranch where !aliveIDs.contains(trackedID) {
            activityIDsByBranch.removeValue(forKey: branchId)
            lastSentByBranch.removeValue(forKey: branchId)
            tokenTasks.removeValue(forKey: branchId)?.cancel()
        }

        let grouped = Dictionary(grouping: aliveSnapshots, by: \.branchId)
        let now = Date()

        for (branchId, snapshots) in grouped {
            let trackedID = activityIDsByBranch[branchId]
            let primary = snapshots.first(where: { $0.id == trackedID }) ?? snapshots.last!

            let duplicateIDs = snapshots.filter { $0.id != primary.id }.map(\.id)
            if !duplicateIDs.isEmpty {
                Task {
                    await Self.endActivities(ids: duplicateIDs)
                }
            }

            if let chatState = activeChatState, chatState.branchId == branchId {
                adoptAndRefresh(
                    activityId: primary.id,
                    state: chatState,
                    pushEnabled: pushEnabled,
                    now: now
                )
                continue
            }

            if let status = branches[branchId], status.isRunning {
                let refreshed = Self.refreshedRunningState(from: primary, status: status, now: now)
                adoptAndRefresh(
                    activityId: primary.id,
                    state: refreshed,
                    pushEnabled: pushEnabled,
                    now: now
                )
                continue
            }

            let wasTrackedInSession = activityIDsByBranch.removeValue(forKey: branchId) != nil
            tokenTasks.removeValue(forKey: branchId)?.cancel()
            lastSentByBranch.removeValue(forKey: branchId)

            let finalState = Self.terminalState(
                from: primary,
                status: branches[branchId],
                now: now
            )
            let keepVisible: TimeInterval = wasTrackedInSession ? 12 : 0
            let staleDate = now.addingTimeInterval(max(keepVisible, 1))
            Task {
                await Self.endActivity(
                    id: primary.id,
                    finalState: finalState,
                    staleDate: staleDate,
                    keepVisibleSeconds: keepVisible
                )
            }
        }
    }

    public func endAll() {
        for (_, task) in tokenTasks {
            task.cancel()
        }
        tokenTasks.removeAll()
        activityIDsByBranch.removeAll()
        lastSentByBranch.removeAll()
        Task {
            await Self.endAllSystemActivities()
        }
    }

    private func adoptAndRefresh(
        activityId: String,
        state: MochyRunActivityState,
        pushEnabled: Bool,
        now: Date
    ) {
        let branchId = state.branchId
        activityIDsByBranch[branchId] = activityId
        if pushEnabled && tokenTasks[branchId] == nil {
            observePushTokens(for: branchId, activityId: activityId)
        }
        lastSentByBranch[branchId] = SentRecord(signature: StateSignature(state: state), sentAt: now)
        let staleDate = Self.staleDate(for: state, now: now)
        Task {
            await Self.updateActivity(id: activityId, state: state, staleDate: staleDate)
        }
    }

    private func observePushTokens(for branchId: String, activityId: String) {
        tokenTasks[branchId]?.cancel()
        let uploader = tokenUploadHandler
        tokenTasks[branchId] = Task {
            await Self.streamPushTokens(activityId: activityId, branchId: branchId, uploader: uploader)
        }
    }
}
