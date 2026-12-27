import Foundation
import MochyCore
import Network
import Observation
import os
import SwiftUI

/// Top-level dependency container and session lifecycle coordinator for the iOS app.
@Observable
@MainActor
final class AppContainer {
    nonisolated static let logger = Logger(subsystem: "ai.mochy.ios", category: "AppContainer")

    let sessionStore: AppSessionStore
    let capabilitiesStore: CapabilitiesStore
    let preferencesStore: PreferencesStore
    let conversationListStore: ConversationListStore
    let chatSessionStore: ChatSessionStore
    let responderStore: ResponderStore
    let cloudSpaceStore: CloudSpaceStore
    let filePreviewStore: FilePreviewStore
    let environmentsStore: EnvironmentsStore
    let settingsAdminStore: SettingsAdminStore
    let inboundShareStore = InboundShareStore()
    let router: AppNavigationRouter
    let deviceController: AppDeviceController
    let composerMedia: ComposerMediaCoordinator
    let imageSourceLoader: ImageSourceLoader
    let terminalRegistry = TerminalSessionRegistry()

    let tactile: TactileEngine
    let sound: AmbientSoundEngine
    let liveActivity = LiveActivityCoordinator()

    var deviceId: String

    struct TrackedChatActivity {
        let branchId: String
        var title: String
        var startedAt: Date
    }

    private struct ScopeID: Equatable {
        let serverId: UUID
        let userSub: String
    }

    private var activeScope: ScopeID?
    private var syncedScope: ScopeID?
    var hasSyncedActiveScope: Bool { syncedScope != nil && syncedScope == activeScope }
    private var inflightAuthSync: (scope: ScopeID, task: Task<Void, Never>)?
    var didRestoreColdStartBranch = false
    var lastAPNsToken: String?
    var pathMonitor: NWPathMonitor?
    var networkWasSatisfied = true
    var trackedChatActivity: TrackedChatActivity?
    var isConsumingInboundItems = false
    var hasPendingInboundPass = false
    var queuedInboundPreferredIDs: [String] = []

    init() {
        let defaults: UserDefaults
        let credentials: any CredentialStore
        #if DEBUG
        let env = ProcessInfo.processInfo.environment
        let isUITest = env["MOCHY_UITEST_RESET"] == "1"
            || (env["MOCHY_UITEST_SERVER"] != nil && env["MOCHY_UITEST_TOKEN"] != nil)
        if isUITest, let ephemeral = UserDefaults(suiteName: "mochy.uitest.\(UUID().uuidString)") {
            defaults = ephemeral
        } else {
            defaults = .standard
        }
        credentials = isUITest ? InMemoryCredentialStore() : KeychainCredentialStore()
        #else
        defaults = .standard
        credentials = KeychainCredentialStore()
        #endif

        let storedDeviceId: String
        if let existing = defaults.string(forKey: "mochy.device.id"), !existing.isEmpty {
            storedDeviceId = existing
        } else {
            let fresh = "ios-" + UUID().uuidString.lowercased()
            defaults.set(fresh, forKey: "mochy.device.id")
            storedDeviceId = fresh
        }
        self.deviceId = storedDeviceId

        self.sessionStore = AppSessionStore(credentialStore: credentials, userDefaults: defaults)
        self.capabilitiesStore = CapabilitiesStore(session: sessionStore, userDefaults: defaults)
        self.preferencesStore = PreferencesStore(
            session: sessionStore,
            userDefaults: defaults,
            sharedUserDefaults: UserDefaults(suiteName: ThemeDefaultsStore.appGroupSuiteName)
        )
        self.conversationListStore = ConversationListStore(session: sessionStore, userDefaults: defaults)
        self.chatSessionStore = ChatSessionStore(session: sessionStore, userDefaults: defaults)
        self.responderStore = ResponderStore(session: sessionStore, userDefaults: defaults)
        self.cloudSpaceStore = CloudSpaceStore(session: sessionStore)
        self.filePreviewStore = FilePreviewStore(session: sessionStore)
        self.environmentsStore = EnvironmentsStore(session: sessionStore)
        self.settingsAdminStore = SettingsAdminStore(session: sessionStore)
        self.router = AppNavigationRouter(
            sessionStore: sessionStore,
            capabilitiesStore: capabilitiesStore,
            conversationListStore: conversationListStore,
            chatSessionStore: chatSessionStore,
            responderStore: responderStore,
            cloudSpaceStore: cloudSpaceStore
        )
        self.deviceController = AppDeviceController()
        self.composerMedia = ComposerMediaCoordinator(
            sessionStore: sessionStore,
            chatSessionStore: chatSessionStore
        )
        self.router.mediaCoordinator = self.composerMedia
        self.imageSourceLoader = ImageSourceLoader(
            sessionStore: sessionStore,
            chatSessionStore: chatSessionStore
        )

        let prefs = self.preferencesStore
        self.tactile = TactileEngine(isEnabled: { [weak prefs] in prefs?.hapticsEnabled ?? true })
        self.sound = AmbientSoundEngine(isEnabled: { [weak prefs] in prefs?.ambientSoundEnabled ?? true })

        self.deviceController.onRegisterPushDevice = { [weak self] in
            guard let self, let token = self.lastAPNsToken else { return }
            await self.uploadAPNsTokenIfSupported(token)
        }
        self.deviceController.onUnregisterPushDevice = { [weak self] in await self?.unregisterAPNsTokenIfSupported() }
        self.deviceController.onSignOut = { [weak self] in await self?.signOut() }
        self.deviceController.onAuthStateUpdated = { [weak self] in await self?.onAuthStateUpdated() }
        self.deviceController.onRefreshCapabilities = { [weak self] force in await self?.refreshCapabilities(force: force) }

        let capsStore = self.capabilitiesStore
        self.sessionStore.onCapabilitiesProbed = { [weak capsStore] caps, origin in capsStore?.seed(caps, for: origin) }
        self.sessionStore.onUnauthorized = { [weak self] _ in
            Task { @MainActor [weak self] in await self?.onAuthStateUpdated() }
        }

        self.conversationListStore.onPreferenceEvent = { [weak self] event in
            guard let self else { return }
            switch event {
            case .prefChanged(let topic):
                if !(await self.preferencesStore.reloadPreferenceTopic(topic)) {
                    Self.logger.debug("Preference topic reload skipped or failed: \(String(describing: topic), privacy: .public)")
                }
                if topic == .all {
                    await self.responderStore.load()
                }
            case .presetsChanged, .branchSelectionChanged:
                await self.responderStore.load()
            case .snapshot, .trees:
                break
            }
        }

        self.startLiveActivityObservation()
        self.startReachabilityMonitor()
        self.configureInboundHandoff()

        // Wire decoupled store callbacks instead of passing ConversationListStore into ChatSessionStore.
        let listStore = self.conversationListStore
        let navRouter = self.router
        let media = self.composerMedia
        self.chatSessionStore.onDraftAdopted = { [weak media] branchId in
            media?.transferDraftOwnership(toBranchId: branchId)
        }
        self.chatSessionStore.onNewDraftDetachedForInFlight = { [weak media] ephemeralKey in
            media?.transferDraftOwnership(toBranchId: ephemeralKey)
        }
        self.chatSessionStore.onDraftSlotReleased = { [weak media] slotKey in
            media?.releaseOwner(forBranchKey: slotKey)
        }
        self.chatSessionStore.onDetachedDraftRestored = { [weak media] slotKey, errorMsg in
            media?.restoreDetachedDraftOwnership(fromBranchKey: slotKey, errorMessage: errorMsg)
        }
        self.chatSessionStore.canFitRestoredAttachments = { [weak media] attachments, branchId in
            media?.canFitRestoredAttachments(attachments, forBranchId: branchId ?? ComposerMediaCoordinator.draftBranchKey) ?? false
        }
        self.chatSessionStore.availableNewDraftAttachmentSlots = { [weak media] in
            media?.remainingSlots(forBranchId: ComposerMediaCoordinator.draftBranchKey) ?? ChatSessionStore.maxAttachments
        }
        self.chatSessionStore.onBranchOpened = { [weak listStore, weak navRouter] branchId in
            if navRouter?.adoptOpenedBranchIfNeeded(branchId) == true {
                listStore?.lastOpenedBranchId = branchId
            }
        }
        self.chatSessionStore.onRunEnded = { [weak self] runId, outcome in
            guard let self else { return }
            self.conversationListStore.markRunEnded(runId: runId)
            self.handleChatRunEndedForLiveActivity(outcome: outcome)
        }
        self.chatSessionStore.lookupBranchTitle = { [weak listStore] branchId in
            listStore?.allBranches.first(where: { $0.branchId == branchId })?.title
        }
        self.chatSessionStore.lookupBranchTreeId = { [weak listStore] branchId in
            listStore?.treeId(forBranchId: branchId)
                ?? listStore?.allBranches.first(where: { $0.branchId == branchId })?.treeId
        }
        self.chatSessionStore.isBranchRunningInFeed = { [weak listStore] branchId in
            listStore?.allBranches.first(where: { $0.branchId == branchId })?.isRunning ?? false
        }
        self.configureChatBackgroundTasks()

        let session = self.sessionStore
        let devId = storedDeviceId
        let apnsEnv = Self.apnsEnvironment
        self.liveActivity.configureTokenUploader { branchId, tokenHex in
            do {
                try await session.registerLiveActivityToken(
                    branchID: branchId,
                    deviceID: devId,
                    activityTokenHex: tokenHex,
                    environment: apnsEnv
                )
            } catch {
                Self.logger.error("Live Activity push token registration failed: \(error.localizedDescription, privacy: .public)")
            }
        }
    }

    static var apnsEnvironment: APNsEnvironment {
        #if DEBUG
        return .sandbox
        #else
        return .production
        #endif
    }

    func bootstrap() async {
        Task { @MainActor [weak self] in
            await self?.deviceController.refreshNotificationStatus()
        }

        #if DEBUG
        let env = ProcessInfo.processInfo.environment
        if env["MOCHY_UITEST_RESET"] == "1" {
        } else if let serverRaw = env["MOCHY_UITEST_SERVER"],
                  let token = env["MOCHY_UITEST_TOKEN"],
                  !serverRaw.isEmpty,
                  !token.isEmpty {
            do {
                let origin = try sessionStore.normalizeOrigin(serverRaw)
                try await sessionStore.signInWithToken(origin: origin, token: token, serverName: "Test Server")
            } catch {
                Self.logger.error("UITest auto sign-in failed: \(error.localizedDescription, privacy: .public)")
            }
        } else {
            await sessionStore.refreshIdentityInBackground()
        }
        #else
        await sessionStore.refreshIdentityInBackground()
        #endif

        await onAuthStateUpdated()
    }

    /// Coalesced per-scope startup/auth synchronization: guarantees a single execution per
    /// `(server.id, user.sub)` scope even when provisional cold start and background userinfo
    /// validation overlap.
    func onAuthStateUpdated() async {
        guard case .ready(let server, let user, _) = sessionStore.state else {
            inflightAuthSync?.task.cancel()
            inflightAuthSync = nil
            syncedScope = nil
            if activeScope != nil {
                activeScope = nil
                resetStoresForScopeChange(accountKey: nil)
            } else {
                chatSessionStore.clearForLogout()
                conversationListStore.stopFeed()
                trackedChatActivity = nil
                liveActivity.endAll()
                inboundShareStore.clearRecentSnapshot()
            }
            router.resetForScopeChange()
            didRestoreColdStartBranch = false
            return
        }

        let nextScope = ScopeID(serverId: server.id, userSub: user.sub)
        let resolvedSub = user.sub.isEmpty ? (server.lastUser?.sub ?? "anon") : user.sub
        let nextAccountKey = "\(server.id.uuidString):\(resolvedSub)"
        if let inflight = inflightAuthSync, inflight.scope == nextScope {
            await inflight.task.value
            if syncedScope == nextScope { await consumeInboundItems() }
            return
        }
        if syncedScope == nextScope {
            syncRecentConversationsSnapshot()
            await consumeInboundItems()
            if let token = lastAPNsToken { await uploadAPNsTokenIfSupported(token) }
            return
        }

        inflightAuthSync?.task.cancel()
        let task = Task { @MainActor [weak self] in
            guard let self else { return }
            let hadPriorScope = self.activeScope != nil
            let scopeChanged = self.activeScope != nextScope
            if scopeChanged {
                let coldStartDeepLink = hadPriorScope ? nil : self.router.pendingDeepLinkBranchId
                self.resetStoresForScopeChange(accountKey: nextAccountKey)
                self.router.resetForScopeChange()
                if let coldStartDeepLink { self.router.pendingDeepLinkBranchId = coldStartDeepLink }
                self.didRestoreColdStartBranch = false
            }
            self.activeScope = nextScope
            if self.capabilitiesStore.currentOrigin != server.origin {
                self.capabilitiesStore.applyOrigin(server.origin)
            }

            async let capsLoad: Void = self.refreshCapabilities(force: scopeChanged)
            async let prefsLoad: Bool = self.preferencesStore.loadServerPreferences()
            async let listLoad: Void = self.conversationListStore.load()
            async let responderLoad: Void = self.responderStore.load()
            await capsLoad
            let loadedPrefs = await prefsLoad
            if !loadedPrefs {
                Self.logger.debug("Initial server preferences load did not complete cleanly")
            }
            await listLoad
            await responderLoad

            guard !Task.isCancelled, self.activeScope == nextScope else { return }
            self.syncedScope = nextScope
            self.conversationListStore.startFeed()
            self.reconcileLiveActivities()
            self.syncRecentConversationsSnapshot()

            if let pendingBranch = self.router.pendingDeepLinkBranchId {
                self.router.pendingDeepLinkBranchId = nil
                self.didRestoreColdStartBranch = true
                self.router.openConversation(pendingBranch)
            } else if !self.didRestoreColdStartBranch {
                self.didRestoreColdStartBranch = true
                if let lastId = self.conversationListStore.lastOpenedBranchId, !lastId.isEmpty {
                    var tx = Transaction()
                    tx.disablesAnimations = true
                    withTransaction(tx) {
                        self.router.restoreColdStartBranchIfUnnavigated(lastId)
                    }
                }
            }

            await self.consumeInboundItems()

            if let token = self.lastAPNsToken {
                await self.uploadAPNsTokenIfSupported(token)
            }
        }
        inflightAuthSync = (nextScope, task)
        await task.value
        if inflightAuthSync?.scope == nextScope {
            inflightAuthSync = nil
        }
    }

    private func resetStoresForScopeChange(accountKey: String?) {
        trackedChatActivity = nil
        liveActivity.endAll()
        capabilitiesStore.applyOrigin(sessionStore.activeServer?.origin)
        preferencesStore.resetServerPreferences()
        conversationListStore.resetForScopeChange()
        if let accountKey {
            chatSessionStore.activateAccountScope(accountKey)
        } else {
            chatSessionStore.clearForLogout()
        }
        responderStore.resetForScopeChange()
        cloudSpaceStore.resetForScopeChange()
        filePreviewStore.resetForScopeChange()
        environmentsStore.resetForScopeChange()
        terminalRegistry.resetForScopeChange()
        settingsAdminStore.resetForScopeChange()
        composerMedia.resetForScopeChange()
        imageSourceLoader.resetForScopeChange()
        inboundShareStore.clearRecentSnapshot()
    }

    func signOut() async {
        await unregisterAPNsTokenIfSupported()
        inflightAuthSync?.task.cancel()
        inflightAuthSync = nil
        activeScope = nil
        syncedScope = nil
        await sessionStore.signOut()
        resetStoresForScopeChange(accountKey: nil)
        router.resetForScopeChange()
        didRestoreColdStartBranch = false
    }
}
