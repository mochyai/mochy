import ActivityKit
import Foundation
import MochyCore

extension LiveActivityCoordinator {
    static func refreshedRunningState(
        from snapshot: SystemActivitySnapshot,
        status: BranchStatus,
        now: Date
    ) -> MochyRunActivityState {
        let resolvedTitle = status.title.isEmpty ? snapshot.title : status.title
        let current = snapshot.state
        let isActivePhase: Bool
        switch current.phase {
        case .thinking, .runningTool, .responding, .waitingQuestion:
            isActivePhase = true
        case .succeeded, .failed, .cancelled:
            isActivePhase = false
        }
        return MochyRunActivityState(
            branchId: snapshot.branchId,
            title: resolvedTitle,
            phase: isActivePhase ? current.phase : .thinking,
            statusText: isActivePhase ? current.statusText : "正在思考…",
            activeToolName: isActivePhase ? current.activeToolName : nil,
            startedAt: current.startedAt,
            updatedAt: now,
            hasPendingQuestion: isActivePhase ? current.hasPendingQuestion : false
        )
    }

    static func terminalState(
        from snapshot: SystemActivitySnapshot,
        status: BranchStatus?,
        now: Date
    ) -> MochyRunActivityState {
        let resolvedTitle = (status?.title.isEmpty == false ? status?.title : nil) ?? snapshot.title
        let phase: MochyRunActivityState.Phase
        let statusText: String
        switch status?.latestOutcome {
        case .failed:
            phase = .failed
            statusText = "运行失败"
        case .cancelled, .interrupted:
            phase = .cancelled
            statusText = "已停止"
        case .succeeded:
            phase = .succeeded
            statusText = "已完成"
        case .running, .none:
            switch snapshot.state.phase {
            case .failed:
                phase = .failed
                statusText = "运行失败"
            case .cancelled:
                phase = .cancelled
                statusText = "已停止"
            default:
                phase = .succeeded
                statusText = "已完成"
            }
        }
        return MochyRunActivityState(
            branchId: snapshot.branchId,
            title: resolvedTitle,
            phase: phase,
            statusText: statusText,
            startedAt: snapshot.state.startedAt,
            updatedAt: now
        )
    }

    nonisolated static func isAlive(_ activityState: ActivityState) -> Bool {
        switch activityState {
        case .ended, .dismissed:
            return false
        default:
            return true
        }
    }

    nonisolated static func findAliveActivityID(forBranch branchId: String) -> String? {
        Activity<MochyRunActivityAttributes>.activities.last(where: {
            $0.attributes.branchId == branchId && isAlive($0.activityState)
        })?.id
    }

    nonisolated static func aliveSystemActivities() -> [SystemActivitySnapshot] {
        Activity<MochyRunActivityAttributes>.activities.compactMap { activity in
            guard isAlive(activity.activityState) else { return nil }
            return SystemActivitySnapshot(
                id: activity.id,
                branchId: activity.attributes.branchId,
                title: activity.attributes.title,
                state: activity.content.state,
                isStale: activity.activityState == .stale
            )
        }
    }

    nonisolated static func updateActivity(
        id: String,
        state: MochyRunActivityState,
        staleDate: Date
    ) async {
        guard let activity = Activity<MochyRunActivityAttributes>.activities.first(where: { $0.id == id }) else {
            return
        }
        let content = ActivityContent(state: state, staleDate: staleDate)
        await activity.update(content)
    }

    nonisolated static func endActivity(
        id: String,
        finalState: MochyRunActivityState,
        staleDate: Date,
        keepVisibleSeconds: TimeInterval
    ) async {
        guard let activity = Activity<MochyRunActivityAttributes>.activities.first(where: { $0.id == id }) else {
            return
        }
        let content = ActivityContent(state: finalState, staleDate: staleDate)
        let policy: ActivityUIDismissalPolicy = keepVisibleSeconds > 0
            ? .after(Date().addingTimeInterval(keepVisibleSeconds))
            : .immediate
        await activity.end(content, dismissalPolicy: policy)
    }

    nonisolated static func endActivities(ids: [String]) async {
        let idSet = Set(ids)
        for activity in Activity<MochyRunActivityAttributes>.activities where idSet.contains(activity.id) {
            await activity.end(nil, dismissalPolicy: .immediate)
        }
    }

    nonisolated static func endAllSystemActivities() async {
        for activity in Activity<MochyRunActivityAttributes>.activities where isAlive(activity.activityState) {
            await activity.end(nil, dismissalPolicy: .immediate)
        }
    }

    nonisolated static func streamPushTokens(
        activityId: String,
        branchId: String,
        uploader: (@Sendable (String, String) async -> Void)?
    ) async {
        guard let activity = Activity<MochyRunActivityAttributes>.activities.first(where: { $0.id == activityId }) else {
            return
        }
        var lastUploadedHex: String?
        if let currentToken = activity.pushToken, !currentToken.isEmpty {
            let hex = currentToken.map { String(format: "%02x", $0) }.joined()
            lastUploadedHex = hex
            if let uploader {
                await uploader(branchId, hex)
            }
        }
        for await tokenData in activity.pushTokenUpdates {
            if Task.isCancelled { break }
            let hex = tokenData.map { String(format: "%02x", $0) }.joined()
            if hex == lastUploadedHex { continue }
            lastUploadedHex = hex
            if let uploader {
                await uploader(branchId, hex)
            }
        }
    }
}
