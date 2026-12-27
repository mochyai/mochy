import Foundation
import MochyCore
import SwiftUI

@main
struct MochyApp: App {
    @UIApplicationDelegateAdaptor(MochyAppDelegate.self) private var appDelegate
    @State private var container = AppContainer()

    var body: some Scene {
        WindowGroup {
            RootSceneView(container: container)
                .preferredColorScheme(container.preferencesStore.theme.colorScheme)
                .mochyObserveAdaptivePosture()
                .onOpenURL { url in
                    container.router.handleDeepLink(url)
                }
                .task {
                    appDelegate.onAPNsToken = { token in
                        container.handleAPNsDeviceToken(token)
                    }
                    appDelegate.onOpenBranchFromNotification = { branchId in
                        container.router.openConversation(branchId)
                    }
                    appDelegate.activeViewedBranchId = {
                        container.router.activeTab == .chat ? container.router.activeBranchInPath : nil
                    }

                    // Non-blocking frame-1 startup: if cached credentials already put session in
                    // provisional `.ready`, activate stores/feeds immediately in parallel with
                    // background `/api/auth/userinfo` validation. Coalesced inside AppContainer.
                    if Self.shouldStartProvisionally(for: container.sessionStore.state) {
                        async let initialSync: Void = container.onAuthStateUpdated()
                        async let boot: Void = container.bootstrap()
                        await initialSync
                        await boot
                    } else {
                        await container.bootstrap()
                    }
                }
        }
    }

    private static func shouldStartProvisionally(for state: AuthState) -> Bool {
        #if DEBUG
        let env = ProcessInfo.processInfo.environment
        if env["MOCHY_UITEST_RESET"] == "1" || env["MOCHY_UITEST_SERVER"] != nil {
            return false
        }
        #endif
        if case .ready(_, _, let isProvisional) = state {
            return isProvisional
        }
        return false
    }
}

private struct RootSceneView: View {
    @Bindable var container: AppContainer

    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.scenePhase) private var scenePhase
    @State private var lastScopeKey: String?

    private var activeScopeKey: String? {
        guard case .ready(let server, let user, _) = container.sessionStore.state else {
            return nil
        }
        return "\(server.id.uuidString):\(user.sub)"
    }

    private var resolvedTokens: MochyTokens {
        MochyTokens.derive(
            preset: container.preferencesStore.accentPreset,
            isDark: colorScheme == .dark,
            lightStyle: container.preferencesStore.lightStyle,
            showShadow: container.preferencesStore.showShadow
        )
    }

    var body: some View {
        let tokens = resolvedTokens

        Group {
            switch container.sessionStore.state {
            case .ready:
                MainTabView(router: container.router)
            case .unconfigured, .signedOut:
                ServerConnectView(isPresentedAsSheet: false)
            }
        }
        .environment(\.mochyTokens, tokens)
        .mochyAppEnvironment(container)
        .tint(tokens.accent)
        .onAppear {
            lastScopeKey = activeScopeKey
        }
        .onChange(of: container.sessionStore.state) { _, _ in
            let nextScope = activeScopeKey
            guard lastScopeKey != nextScope else { return }
            if lastScopeKey != nil || nextScope == nil {
                container.router.resetForScopeChange()
            }
            lastScopeKey = nextScope
            Task {
                await container.onAuthStateUpdated()
            }
        }
        .onChange(of: scenePhase) { _, newPhase in
            guard newPhase == .active else { return }
            Task {
                await container.handleForeground()
            }
        }
        .onReceive(NotificationCenter.default.publisher(for: SharedInboundNotification.enqueuedName)) { notification in
            let preferredID = notification.userInfo?["id"] as? String
            Task {
                await container.consumeInboundItems(preferredID: preferredID)
            }
        }
    }
}

private extension View {
    /// Injects every concrete L2 store and L2.5 service into SwiftUI's environment so views never
    /// resolve dependencies through the composition root (`AppContainer`).
    func mochyAppEnvironment(_ container: AppContainer) -> some View {
        self
            .environment(container.sessionStore)
            .environment(container.capabilitiesStore)
            .environment(container.preferencesStore)
            .environment(container.conversationListStore)
            .environment(container.chatSessionStore)
            .environment(container.responderStore)
            .environment(container.cloudSpaceStore)
            .environment(container.filePreviewStore)
            .environment(container.environmentsStore)
            .environment(container.settingsAdminStore)
            .environment(container.router)
            .environment(container.deviceController)
            .environment(container.tactile)
            .environment(container.sound)
            .environment(container.composerMedia)
            .environment(container.imageSourceLoader)
            .environment(container.terminalRegistry)
    }
}
