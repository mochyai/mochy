import Foundation
import MochyCore
import Network
import Observation
import os
import UIKit

extension AppContainer {
    // MARK: - Capabilities & Foreground Lifecycle

    func refreshCapabilities(force: Bool = false) async {
        guard let origin = sessionStore.activeServer?.origin else {
            capabilitiesStore.applyOrigin(nil)
            return
        }
        if capabilitiesStore.currentOrigin != origin {
            capabilitiesStore.applyOrigin(origin)
        }
        await capabilitiesStore.load(force: force)
    }

    func refreshCapabilitiesOnForeground() async {
        await capabilitiesStore.refreshOnReconnectOrForeground()
    }

    func handleForeground() async {
        Task { @MainActor [weak self] in
            await self?.refreshCapabilitiesOnForeground()
        }
        guard case .ready = sessionStore.state else {
            trackedChatActivity = nil
            liveActivity.endAll()
            return
        }
        conversationListStore.handleForeground()
        chatSessionStore.handleForeground()
        reconcileLiveActivities()
        syncRecentConversationsSnapshot()
        await consumeInboundItems()
    }

    func startReachabilityMonitor() {
        let monitor = NWPathMonitor()
        monitor.pathUpdateHandler = { [weak self] path in
            let satisfied = path.status == .satisfied
            Task { @MainActor [weak self] in
                guard let self else { return }
                let recovered = satisfied && !self.networkWasSatisfied
                self.networkWasSatisfied = satisfied
                self.deviceController.isOffline = !satisfied
                if recovered {
                    Task { @MainActor [weak self] in
                        await self?.refreshCapabilitiesOnForeground()
                    }
                    self.conversationListStore.handleForeground()
                    self.chatSessionStore.handleForeground(networkRecovered: true)
                }
            }
        }
        monitor.start(queue: DispatchQueue(label: "ai.mochy.ios.reachability"))
        self.pathMonitor = monitor
    }

    // MARK: - Background Send & Upload Grace Period

    @MainActor
    private final class BackgroundTaskSlot {
        var identifier: UIBackgroundTaskIdentifier = .invalid

        func claim() -> UIBackgroundTaskIdentifier {
            let claimed = identifier
            identifier = .invalid
            return claimed
        }
    }

    @MainActor
    private final class BackgroundTaskRegistry {
        private var slotsByToken: [Int: BackgroundTaskSlot] = [:]

        func register(slot: BackgroundTaskSlot, identifier: UIBackgroundTaskIdentifier) {
            slot.identifier = identifier
            slotsByToken[identifier.rawValue] = slot
        }

        func end(slot: BackgroundTaskSlot) {
            let claimed = slot.claim()
            guard claimed != .invalid else { return }
            slotsByToken.removeValue(forKey: claimed.rawValue)
            UIApplication.shared.endBackgroundTask(claimed)
        }

        func end(token: Int) {
            guard let slot = slotsByToken.removeValue(forKey: token) else { return }
            let claimed = slot.claim()
            guard claimed != .invalid else { return }
            UIApplication.shared.endBackgroundTask(claimed)
        }
    }

    func configureChatBackgroundTasks() {
        let registry = BackgroundTaskRegistry()
        chatSessionStore.beginBackgroundTask = { name in
            let slot = BackgroundTaskSlot()
            let identifier = UIApplication.shared.beginBackgroundTask(withName: name) {
                MainActor.assumeIsolated {
                    registry.end(slot: slot)
                }
            }
            guard identifier != .invalid else {
                return UIBackgroundTaskIdentifier.invalid.rawValue
            }
            registry.register(slot: slot, identifier: identifier)
            return identifier.rawValue
        }
        chatSessionStore.endBackgroundTask = { token in
            registry.end(token: token)
        }
    }

    // MARK: - Push Notifications & APNs Registration

    func handleAPNsDeviceToken(_ hex: String) {
        lastAPNsToken = hex
        Task {
            await uploadAPNsTokenIfSupported(hex)
        }
    }

    func uploadAPNsTokenIfSupported(_ hex: String) async {
        guard capabilitiesStore.push, preferencesStore.systemNotifications else { return }
        do {
            try await sessionStore.registerPushDevice(
                deviceID: deviceId,
                deviceTokenHex: hex,
                environment: Self.apnsEnvironment
            )
        } catch {
            Self.logger.error("APNs device registration failed: \(error.localizedDescription, privacy: .public)")
        }
    }

    func unregisterAPNsTokenIfSupported() async {
        guard capabilitiesStore.push else { return }
        do {
            try await sessionStore.unregisterPushDevice(deviceID: deviceId)
        } catch {
            Self.logger.error("APNs device unregistration failed: \(error.localizedDescription, privacy: .public)")
        }
    }

    // MARK: - Live Activity Lifecycle Observation (Outside ChatView)

    func startLiveActivityObservation() {
        observeChatLiveActivityState()
        observeConversationFeedForLiveActivities()
    }

    private func observeChatLiveActivityState() {
        withObservationTracking {
            _ = (chatSessionStore.liveActivityState, chatSessionStore.activeBranchId, chatSessionStore.isStreaming, chatSessionStore.pendingQuestions.count) // register @Observable properties for tracking
        } onChange: { [weak self] in
            Task { @MainActor [weak self] in
                guard let self else { return }
                self.syncChatLiveActivityState()
                self.observeChatLiveActivityState()
            }
        }
    }

    private func observeConversationFeedForLiveActivities() {
        withObservationTracking {
            _ = conversationListStore.conversations // register @Observable property for tracking
        } onChange: { [weak self] in
            Task { @MainActor [weak self] in
                guard let self else { return }
                self.reconcileTrackedFeedActivities()
                self.syncRecentConversationsSnapshot()
                self.observeConversationFeedForLiveActivities()
            }
        }
    }

    func syncChatLiveActivityState() {
        guard case .ready = sessionStore.state else { return }
        let pushEnabled = capabilitiesStore.push

        if let state = chatSessionStore.liveActivityState {
            trackedChatActivity = TrackedChatActivity(
                branchId: state.branchId,
                title: state.title,
                startedAt: state.startedAt
            )
            liveActivity.startOrUpdate(state: state, pushEnabled: pushEnabled)
            return
        }

        guard let tracked = trackedChatActivity else { return }
        let stillRunningInFeed = conversationListStore.allBranches.first(where: {
            $0.branchId == tracked.branchId
        })?.isRunning ?? false

        if chatSessionStore.activeBranchId != tracked.branchId && stillRunningInFeed {
            // User switched to another branch while the previous run continues on the server;
            // keep the Live Activity alive and let the activity feed drive its completion.
            trackedChatActivity = nil
            return
        }

        trackedChatActivity = nil
        let hadError = chatSessionStore.latestTrouble?.kind == .error
            || chatSessionStore.messages.last?.errorText != nil
        let wasStopped = chatSessionStore.isStopping
            || chatSessionStore.messages.last?.isIncomplete == true
        let phase: MochyRunActivityState.Phase = wasStopped ? .cancelled : (hadError ? .failed : .succeeded)
        let statusText = wasStopped ? "已停止" : (hadError ? "运行失败" : "已完成")
        let finalState = MochyRunActivityState(
            branchId: tracked.branchId,
            title: tracked.title,
            phase: phase,
            statusText: statusText,
            startedAt: tracked.startedAt,
            updatedAt: Date()
        )
        liveActivity.end(branchId: tracked.branchId, finalState: finalState)
    }

    func handleChatRunEndedForLiveActivity(outcome: RunOutcomeStatus) {
        guard let branchId = trackedChatActivity?.branchId ?? chatSessionStore.activeBranchId else {
            return
        }
        let title = trackedChatActivity?.title
            ?? conversationListStore.allBranches.first(where: { $0.branchId == branchId })?.title
            ?? "对话"
        let startedAt = trackedChatActivity?.startedAt ?? chatSessionStore.runStartedAt ?? Date()
        trackedChatActivity = nil

        let phase: MochyRunActivityState.Phase
        let statusText: String
        switch outcome {
        case .failed:
            phase = .failed
            statusText = "运行失败"
        case .cancelled, .interrupted:
            phase = .cancelled
            statusText = "已停止"
        case .succeeded, .running:
            phase = .succeeded
            statusText = "已完成"
        }
        let finalState = MochyRunActivityState(
            branchId: branchId,
            title: title,
            phase: phase,
            statusText: statusText,
            startedAt: startedAt,
            updatedAt: Date()
        )
        liveActivity.end(branchId: branchId, finalState: finalState)
    }

    func reconcileLiveActivities() {
        guard case .ready = sessionStore.state else {
            trackedChatActivity = nil
            liveActivity.endAll()
            return
        }
        var statuses: [String: LiveActivityCoordinator.BranchStatus] = [:]
        for item in conversationListStore.allBranches {
            statuses[item.branchId] = LiveActivityCoordinator.BranchStatus(
                branchId: item.branchId,
                title: item.title,
                isRunning: item.isRunning,
                latestOutcome: item.latestRunOutcome
            )
        }
        let pushEnabled = capabilitiesStore.push
        let activeState = chatSessionStore.liveActivityState
        if let activeState {
            trackedChatActivity = TrackedChatActivity(
                branchId: activeState.branchId,
                title: activeState.title,
                startedAt: activeState.startedAt
            )
        }
        liveActivity.reconcileSystemActivities(
            branches: statuses,
            activeChatState: activeState,
            pushEnabled: pushEnabled
        )
    }

    private func reconcileTrackedFeedActivities() {
        guard case .ready = sessionStore.state else { return }
        guard !liveActivity.trackedBranchIDs.isEmpty else { return }
        reconcileLiveActivities()
    }
}
