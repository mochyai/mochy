import Foundation
import MochyCore

/// Background tasks, subagent rows, and timed monitor projections & cancel actions (`PNL-07`, `PNL-09`).
@MainActor
extension SessionPanelController {
    func resourceLists(listStore: ConversationListStore) -> (running: [SessionResourceItem], ended: [SessionResourceItem]) {
        var running: [SessionResourceItem] = []
        var ended: [SessionResourceItem] = []
        var seenTasks = Set<String>()
        var seenSessions = Set<String>()

        for task in tasksSnapshot.tasks {
            guard seenTasks.insert(task.id).inserted else { continue }
            let key = "task:\(task.id)"
            let isRun = task.status == .running
            let isStopping = stoppingResourceKeys.contains(key)
            let isFailed = failedStopResourceKeys.contains(key)
            let detail = isFailed
                ? "停止失败，请重试"
                : (task.failureReason?.isEmpty == false ? task.failureReason! : task.status.displayLabel)
            let item = SessionResourceItem(
                key: key,
                kind: .task,
                title: task.tool.isEmpty ? "后台任务" : task.tool,
                detail: detail,
                taskId: task.id,
                sessionId: task.sessionId,
                activeId: nil,
                stopping: isStopping,
                stopFailed: isFailed,
                isRunning: isRun,
                sortTimestamp: (task.startedAt ?? task.createdAt ?? .distantPast).timeIntervalSince1970
            )
            if isRun { running.append(item) } else { ended.append(item) }
        }

        for agent in tasksSnapshot.agents {
            guard !agent.sessionId.isEmpty, seenSessions.insert(agent.sessionId).inserted else { continue }
            let key = "agent:\(agent.sessionId)"
            let conv = listStore.conversations.first(where: { $0.branchId == agent.sessionId })
            let isRun = conv?.isRunning ?? (agent.activeId != nil)
            let isStopping = stoppingResourceKeys.contains(key)
            let isFailed = failedStopResourceKeys.contains(key)
            let detail = isFailed ? "停止失败，请重试" : (isRun ? "子 Agent 运行中" : "已结束")
            let item = SessionResourceItem(
                key: key,
                kind: .agent,
                title: conv?.title ?? "子 Agent",
                detail: detail,
                taskId: nil,
                sessionId: agent.sessionId,
                activeId: agent.activeId,
                stopping: isStopping,
                stopFailed: isFailed,
                isRunning: isRun,
                sortTimestamp: (agent.startedAt ?? .distantPast).timeIntervalSince1970
            )
            if isRun { running.append(item) } else { ended.append(item) }
        }

        running.sort { $0.sortTimestamp > $1.sortTimestamp }
        ended.sort { $0.sortTimestamp > $1.sortTimestamp }
        return (running, ended)
    }

    func monitorLists() -> (active: [SessionMonitorRow], ended: [SessionMonitorRow]) {
        var active: [SessionMonitorRow] = []
        var ended: [SessionMonitorRow] = []

        for m in rawMonitors {
            let title = m.description.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                ? m.id
                : m.description
            let stopping = cancellingMonitorIds.contains(m.id)
            let cancelFailed = failedMonitorIds.contains(m.id)
            let isActive = m.status == .active
            let schedule: String
            if isActive {
                schedule = MonitorSchedule.scheduleText(for: m, now: monitorClockNow)
            } else {
                let reason = m.status.endLabel ?? "已结束"
                let cadence = MonitorSchedule.cadence(for: m)
                schedule = cadence.isEmpty ? reason : "\(reason) · \(cadence)"
            }
            let detail: String
            if stopping {
                detail = "正在取消…"
            } else if cancelFailed {
                detail = "取消失败，请重试"
            } else if m.stream {
                detail = "已触发 \(m.fires) 次"
            } else {
                let cmdLabel = m.hasCommand ? "带检查命令" : "无检查命令"
                detail = "\(cmdLabel) · 已触发 \(m.fires) 次"
            }
            let row = SessionMonitorRow(
                id: m.id,
                title: title,
                schedule: schedule,
                detail: detail,
                error: m.lastError?.isEmpty == false ? m.lastError : nil,
                stopping: stopping,
                cancelFailed: cancelFailed,
                isActive: isActive
            )
            if isActive { active.append(row) } else { ended.append(row) }
        }
        return (active, ended)
    }

    func stopResource(_ item: SessionResourceItem, chat: ChatSessionStore, treeId: String?) async {
        guard !stoppingResourceKeys.contains(item.key) else { return }
        stoppingResourceKeys.insert(item.key)
        failedStopResourceKeys.remove(item.key)
        defer { stoppingResourceKeys.remove(item.key) }
        do {
            if let taskId = item.taskId, let treeId, !treeId.isEmpty {
                try await chat.cancelBackgroundTask(taskId: taskId, treeId: treeId)
            } else if let sessionId = item.sessionId {
                try await chat.cancelBranchRun(branchId: sessionId, activeId: item.activeId)
            }
            await refreshTasks(chat: chat, treeId: treeId)
        } catch {
            failedStopResourceKeys.insert(item.key)
        }
    }

    func cancelMonitor(_ row: SessionMonitorRow, chat: ChatSessionStore, treeId: String?) async {
        guard let treeId, !treeId.isEmpty, !cancellingMonitorIds.contains(row.id) else { return }
        cancellingMonitorIds.insert(row.id)
        failedMonitorIds.remove(row.id)
        defer { cancellingMonitorIds.remove(row.id) }
        do {
            try await chat.cancelMonitor(monitorId: row.id, treeId: treeId)
            await refreshMonitors(chat: chat, treeId: treeId)
        } catch {
            failedMonitorIds.insert(row.id)
        }
    }
}
