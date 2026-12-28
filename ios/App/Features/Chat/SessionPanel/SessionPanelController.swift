import Foundation
import MochyCore
import Observation
import os

/// Coordinates SessionPanel state, branch environment mount/focus/lock mutations,
/// background tasks & subagents, timed monitors (30s tick while open), branch files,
/// and local tools/skills capability draft state.
@Observable
@MainActor
final class SessionPanelController {
    nonisolated static let logger = Logger(subsystem: "ai.mochy.ios", category: "SessionPanelController")

    var branchEnv: BranchEnvironmentState?
    var draftEnvLocked: Bool = false
    var hasUserToggledDraftLock: Bool = false
    var draftMountedMachineIds: [String] = []
    var draftMountedWorldIds: [String] = []
    var draftUnmountedMachineIds: [String] = []
    var draftFocus: BranchFocusRequest = .none
    var draftEnvCustomized: Bool = false
    var envLoaded: Bool = false
    var mountBusy: Bool = false
    var lockBusy: Bool = false
    var mountError: String?

    var draftTools: [String] = []
    var draftSkills: [String] = []
    var hasUserEditedTools: Bool = false
    var hasUserEditedSkills: Bool = false

    var tasksSnapshot: TreeTasksSnapshot = TreeTasksSnapshot()
    var stoppingResourceKeys: Set<String> = []
    var failedStopResourceKeys: Set<String> = []

    var rawMonitors: [MonitorItem] = []
    var cancellingMonitorIds: Set<String> = []
    var failedMonitorIds: Set<String> = []
    var monitorClockNow: Date = Date()

    var branchFiles: [BranchFileItem] = []
    var filesLoading: Bool = false
    var filesError: String?

    var isCompacting: Bool = false

    private var activePanelTask: Task<Void, Never>?
    private var monitorClockTask: Task<Void, Never>?
    private var cronRefreshTask: Task<Void, Never>?
    var lastLoadedBranchId: String?
    var envStateGeneration: UInt64 = 0

    // MARK: - Sync & Lifecycle

    func seedDraftCapabilities(from responder: ResponderStore, admin: SettingsAdminStore) {
        if !hasUserEditedTools {
            if let preset = responder.selectedPreset {
                draftTools = preset.spec.toolGroups
            } else if let def = responder.defaultConfig {
                draftTools = def.toolGroups
            } else if !admin.toolGroups.isEmpty {
                draftTools = admin.toolGroups
            }
        }
        if !hasUserEditedSkills {
            if let preset = responder.selectedPreset {
                draftSkills = preset.spec.skills
            } else if let def = responder.defaultConfig {
                draftSkills = def.skills
            }
        }
        if !hasUserToggledDraftLock {
            draftEnvLocked = presetLockActive(responder: responder, admin: admin)
        }
    }

    func loadHeaderMount(
        chat: ChatSessionStore,
        environments: EnvironmentsStore,
        branchId: String?
    ) async {
        if lastLoadedBranchId != branchId {
            envStateGeneration &+= 1
            branchEnv = nil
            branchFiles = []
            tasksSnapshot = TreeTasksSnapshot()
            rawMonitors = []
            mountError = nil
            if branchId == nil {
                resetDraftEnvironment()
            }
            lastLoadedBranchId = branchId
        }
        let gen = envStateGeneration
        async let machinesTask: Void = environments.loadAll()
        async let envTask: BranchEnvironmentState? = {
            guard let branchId else { return nil }
            do {
                return try await chat.fetchBranchEnvironment(branchId: branchId)
            } catch {
                if !(error is CancellationError) {
                    Self.logger.debug("Failed to fetch branch environment for \(branchId): \(error.localizedDescription)")
                }
                return nil
            }
        }()
        let (_, env) = await (machinesTask, envTask)
        if let env, gen == envStateGeneration, lastLoadedBranchId == branchId {
            branchEnv = env
        }
        envLoaded = true
    }

    func onPanelOpened(
        chat: ChatSessionStore,
        environments: EnvironmentsStore,
        capabilities: CapabilitiesStore,
        responder: ResponderStore,
        admin: SettingsAdminStore,
        branchId: String?,
        treeId: String?
    ) {
        activePanelTask?.cancel()
        activePanelTask = Task { [weak self] in
            guard let self else { return }
            async let capsLoad: Void = capabilities.load(force: false)
            async let agentsLoad: Void = admin.loadAgentsBundle()
            async let mountLoad: Void = self.loadHeaderMount(
                chat: chat,
                environments: environments,
                branchId: branchId
            )
            async let filesLoad: Void = self.refreshFiles(chat: chat, branchId: branchId)
            async let tasksLoad: Void = self.refreshTasks(chat: chat, treeId: treeId ?? branchId)
            async let monitorsLoad: Void = self.refreshMonitors(chat: chat, treeId: treeId ?? branchId)
            await capsLoad
            await agentsLoad
            await mountLoad
            await filesLoad
            await tasksLoad
            await monitorsLoad
            self.seedDraftCapabilities(from: responder, admin: admin)
            self.startMonitorClock(chat: chat, treeId: treeId ?? branchId)
        }
    }

    func onPanelClosed() {
        activePanelTask?.cancel()
        activePanelTask = nil
        monitorClockTask?.cancel()
        monitorClockTask = nil
        cronRefreshTask?.cancel()
        cronRefreshTask = nil
    }

    func refreshFiles(chat: ChatSessionStore, branchId: String?) async {
        guard let branchId else {
            branchFiles = []
            filesLoading = false
            filesError = nil
            return
        }
        filesLoading = true
        filesError = nil
        defer { filesLoading = false }
        do {
            branchFiles = try await chat.fetchBranchFiles(branchId: branchId)
        } catch {
            if error is CancellationError { return }
            filesError = error.localizedDescription.isEmpty ? "文件列表加载失败" : error.localizedDescription
        }
    }

    func refreshTasks(chat: ChatSessionStore, treeId: String?) async {
        guard let treeId, !treeId.isEmpty else {
            tasksSnapshot = TreeTasksSnapshot()
            return
        }
        do {
            tasksSnapshot = try await chat.fetchTreeTasks(
                treeId: treeId,
                includeAgents: true
            )
            failedStopResourceKeys.removeAll()
        } catch {
            if error is CancellationError { return }
        }
    }

    func refreshMonitors(chat: ChatSessionStore, treeId: String?) async {
        guard let treeId, !treeId.isEmpty else {
            rawMonitors = []
            return
        }
        do {
            rawMonitors = try await chat.fetchTreeMonitors(treeId: treeId)
            failedMonitorIds.removeAll()
            monitorClockNow = Date()
            scheduleCronRefresh(chat: chat, treeId: treeId)
        } catch {
            if error is CancellationError { return }
        }
    }

    func toggleTool(_ id: String, availableIds: [String]) {
        hasUserEditedTools = true
        if draftTools.contains(id) {
            draftTools.removeAll { $0 == id }
        } else {
            let nextSet = Set(draftTools + [id])
            let ordered = availableIds.filter { nextSet.contains($0) }
            draftTools = ordered.isEmpty ? Array(nextSet) : ordered
        }
    }

    func toggleSkill(_ name: String) {
        hasUserEditedSkills = true
        if draftSkills.contains(name) {
            draftSkills.removeAll { $0 == name }
        } else {
            draftSkills.append(name)
        }
    }

    // MARK: - Monitor Timers

    private func startMonitorClock(chat: ChatSessionStore, treeId: String?) {
        monitorClockTask?.cancel()
        monitorClockTask = Task { [weak self] in
            while !Task.isCancelled {
                do {
                    try await Task.sleep(for: .milliseconds(MonitorSchedule.clockIntervalMs))
                } catch {
                    break
                }
                guard !Task.isCancelled, let self else { break }
                self.monitorClockNow = Date()
            }
        }
        scheduleCronRefresh(chat: chat, treeId: treeId)
    }

    private func scheduleCronRefresh(chat: ChatSessionStore, treeId: String?) {
        cronRefreshTask?.cancel()
        guard let treeId,
              let delayMs = MonitorSchedule.cronRefreshDelayMs(monitors: rawMonitors, now: Date()) else {
            return
        }
        cronRefreshTask = Task { [weak self] in
            do {
                try await Task.sleep(for: .milliseconds(delayMs))
            } catch {
                return
            }
            guard !Task.isCancelled, let self else { return }
            await self.refreshMonitors(chat: chat, treeId: treeId)
        }
    }
}
