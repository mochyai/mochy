import MochyCore
import SwiftUI

/// Entry view for the Environments (`环境`) destination.
struct EnvironmentsRootView: View {
    @Environment(EnvironmentsStore.self) var store
    @Environment(AppSessionStore.self) var sessionStore
    @Environment(CapabilitiesStore.self) var capabilities
    @Environment(AppDeviceController.self) var deviceController
    @Environment(FilePreviewStore.self) var previewStore
    @Environment(TerminalSessionRegistry.self) var terminalRegistry
    @Environment(TactileEngine.self) var tactile
    @Environment(AppNavigationRouter.self) var router
    @Environment(\.mochyTokens) var tokens
    @Environment(\.mochyAdaptiveMetrics) var adaptiveMetrics
    @Environment(\.accessibilityReduceMotion) var reduceMotion

    let onOpenConversation: (String) -> Void

    @State var navPath: [EnvironmentRoute] = []
    @State var nowMs: Double = Date().timeIntervalSince1970 * 1000
    @State var showingPairModal = false
    @State var pairInitialToken = ""
    @State var pairModalEscapeId = UUID()
    @State var previewEscapeId = UUID()
    @State var isMounted = false
    @State var masterActionError: String?
    @State var renameTarget: EnvironmentRenameTarget?
    @State var deleteTarget: ContainerDetail?
    @State var revokeMachineTarget: MachineInfo?
    @State var modalSubmitting = false

    init(onOpenConversation: @escaping (String) -> Void = { _ in }) {
        self.onOpenConversation = onOpenConversation
    }

    var isCompact: Bool { !adaptiveMetrics.isRegularShell }
    var activePreviewFile: PreviewFile? { router.environmentPreviewFile }
    var isPreviewPresented: Bool { activePreviewFile != nil }
    var canDockPreview: Bool {
        guard !isCompact else { return false }
        return adaptiveMetrics.supportsDockedInspector(
            masterDocked: !adaptiveMetrics.prefersOverlayMasterWhenExpanded && !router.isMasterCollapsed(for: .environments)
        )
    }
    var isDockedPreviewVisible: Bool {
        !isCompact && isPreviewPresented && canDockPreview
    }
    var previewSyncKey: String {
        guard router.effectiveActiveTab == .environments, let file = activePreviewFile else { return "" }
        return "\(file.id):\(file.path):\(file.name):\(file.size)"
    }
    var sheetPreviewBinding: Binding<Bool> {
        Binding(
            get: { router.effectiveActiveTab == .environments && isPreviewPresented && !isDockedPreviewVisible },
            set: { next in
                if !next && isMounted && router.effectiveActiveTab == .environments && !isDockedPreviewVisible {
                    closeEnvironmentPreview()
                }
            }
        )
    }

    var resolvedSplitTargetId: String {
        if !router.selectedEnvironmentId.isEmpty { return router.selectedEnvironmentId }
        return EnvironmentDisplay.resolveDefaultEnvSelection(
            host: store.hostMachine,
            machines: store.pairedMachines,
            workspaces: store.persistentWorkspaces,
            ephemerals: store.ephemeralSandboxes,
            sandboxesEnabled: !capabilities.sandboxes.isEmpty
        ) ?? EnvironmentConstants.virtualEmptyId
    }

    var body: some View {
        ZStack {
            MochyWindowCanvas()
                .ignoresSafeArea()

            if isCompact {
                compactNavigationView
            } else {
                regularSplitView
            }

            EnvironmentModalsView(
                renameTarget: $renameTarget,
                specTarget: .constant(nil),
                specMode: .spec,
                createWorkspaceOpen: .constant(false),
                nextWorkspaceName: EnvironmentDisplay.nextWorkspacePlaceholder(
                    workspaces: store.persistentWorkspaces
                ),
                deleteTarget: $deleteTarget,
                revokeMachineTarget: $revokeMachineTarget,
                availableTiers: capabilities.sandboxTiers,
                availableProfiles: capabilities.sandboxProfiles,
                submitting: modalSubmitting,
                onConfirmRename: handleConfirmRename,
                onConfirmSpec: { _, _ in },
                onConfirmCreateWorkspace: { _ in },
                onConfirmDelete: handleConfirmDelete,
                onConfirmRevokeMachine: handleConfirmRevokeMachine
            )
        }
        .sheet(isPresented: $showingPairModal) {
            PairDeviceModalView(
                initialToken: pairInitialToken,
                onClose: {
                    showingPairModal = false
                    pairInitialToken = ""
                },
                onPaired: { machine in
                    selectEnvironment(machine.id)
                }
            )
            .presentationDetents([.medium, .large])
            .presentationDragIndicator(.visible)
            .presentationSizing(.form)
        }
        .sheet(isPresented: sheetPreviewBinding) {
            environmentFilePreviewPane(isDocked: false)
        }
        .task {
            await initialLoadAndPoll()
        }
        .task(id: previewSyncKey) {
            await syncEnvironmentPreviewIfNeeded()
        }
        .onAppear {
            isMounted = true
            restoreCompactDetailIfNeeded()
            syncDefaultRegularSelectionIfNeeded()
            syncPairModalRegistration()
            registerPreviewEscapeHandler()
        }
        .onDisappear {
            isMounted = false
            router.unregisterEscapeHandler(id: pairModalEscapeId)
            router.setModalInputActive(false, id: pairModalEscapeId)
            router.unregisterEscapeHandler(id: previewEscapeId)
        }
        .onChange(of: showingPairModal) { _, _ in
            syncPairModalRegistration()
        }
        .onChange(of: isDockedPreviewVisible) { _, _ in
            registerPreviewEscapeHandler()
        }
        .onChange(of: isPreviewPresented) { _, _ in
            registerPreviewEscapeHandler()
        }
        .onChange(of: resolvedSplitTargetId) { _, _ in
            syncDefaultRegularSelectionIfNeeded()
        }
        .onChange(of: router.selectedEnvironmentId) { oldId, newId in
            guard oldId != newId else { return }
            disconnectTerminalIfSwitched(to: newId)
        }
        .onChange(of: navPath) { oldPath, newPath in
            if isCompact, !oldPath.isEmpty, newPath.isEmpty {
                router.selectedEnvironmentId = ""
            }
        }
        .onChange(of: adaptiveMetrics.isRegularShell) { _, isRegular in
            syncNavigationForSizeClass(isNowCompact: !isRegular)
        }
    }

    private var compactNavigationView: some View {
        NavigationStack(path: $navPath) {
            ZStack {
                MochyWindowCanvas()
                    .ignoresSafeArea()

                EnvironmentsMasterListView(
                    activeId: router.selectedEnvironmentId,
                    nowMs: nowMs,
                    isCompact: true,
                    actionError: masterActionError,
                    onSelect: { selectEnvironment($0) },
                    onOpenPairModal: openPairModal,
                    onContextAction: handleMasterContextAction
                )
            }
            .toolbar(.hidden, for: .navigationBar)
            .navigationDestination(for: EnvironmentRoute.self) { route in
                switch route {
                case .detail(let id):
                    EnvironmentDetailView(
                        targetId: id,
                        nowMs: nowMs,
                        showBackButton: true,
                        selectedTab: tabBinding(for: id),
                        onBack: {
                            if !navPath.isEmpty { navPath.removeLast() }
                        },
                        onSelectTarget: { selectEnvironment($0) },
                        onOpenConversation: onOpenConversation
                    )
                    .toolbar(.hidden, for: .tabBar)
                }
            }
        }
    }

    private var regularSplitView: some View {
        RegularMasterDetailContainer(
            isMasterCollapsed: router.isMasterCollapsed(for: .environments),
            overlayDismissLabel: "收起环境列表",
            isInspectorOpen: isPreviewPresented,
            onCollapseMaster: {
                router.collapseRegularMaster(for: .environments, reduceMotion: reduceMotion)
            }
        ) { isOverlay in
            EnvironmentsMasterListView(
                activeId: resolvedSplitTargetId,
                nowMs: nowMs,
                isCompact: false,
                actionError: masterActionError,
                onSelect: { id in
                    selectEnvironment(id)
                    if isOverlay {
                        router.collapseRegularMaster(for: .environments, reduceMotion: reduceMotion)
                    }
                },
                onOpenPairModal: openPairModal,
                onContextAction: { action in
                    handleMasterContextAction(action)
                    if isOverlay, case .open = action {
                        router.collapseRegularMaster(for: .environments, reduceMotion: reduceMotion)
                    }
                }
            )
        } detail: { showMasterToggle in
            EnvironmentDetailView(
                targetId: resolvedSplitTargetId,
                nowMs: nowMs,
                showBackButton: false,
                showMasterToggle: showMasterToggle,
                selectedTab: tabBinding(for: resolvedSplitTargetId),
                onBack: {},
                onToggleMaster: {
                    router.toggleRegularMaster(for: .environments, reduceMotion: reduceMotion)
                },
                onSelectTarget: { selectEnvironment($0) },
                onOpenConversation: onOpenConversation
            )
        } trailingInspector: {
            environmentFilePreviewPane(isDocked: true)
        }
    }

    private func environmentFilePreviewPane(isDocked: Bool) -> some View {
        FilePreviewPaneView(
            isDocked: isDocked,
            allowHeaderDrag: false,
            onClose: { closeEnvironmentPreview() },
            onOpenInDestination: { target in
                closeEnvironmentPreview()
                router.openPreviewDestination(target)
            },
            onQuoteFile: { quoted in
                closeEnvironmentPreview()
                router.quoteToComposer(quoted)
            },
            onOpenConversation: { branchId in
                closeEnvironmentPreview()
                onOpenConversation(branchId)
            }
        )
    }

    // MARK: - Navigation & Polling

    private func syncNavigationForSizeClass(isNowCompact: Bool) {
        if isNowCompact {
            let displayedId = resolvedSplitTargetId
            if !displayedId.isEmpty,
               displayedId != EnvironmentConstants.virtualEmptyId {
                router.selectedEnvironmentId = displayedId
                navPath = [.detail(displayedId)]
            } else {
                navPath = []
            }
        } else if router.selectedEnvironmentId.isEmpty, case .detail(let id) = navPath.last {
            router.selectedEnvironmentId = id
        }
    }

    private func restoreCompactDetailIfNeeded() {
        guard isCompact,
              navPath.isEmpty,
              !router.selectedEnvironmentId.isEmpty,
              router.selectedEnvironmentId != EnvironmentConstants.virtualEmptyId else { return }
        navPath = [.detail(router.selectedEnvironmentId)]
    }

    private func syncDefaultRegularSelectionIfNeeded() {
        guard !isCompact,
              router.selectedEnvironmentId.isEmpty,
              resolvedSplitTargetId != EnvironmentConstants.virtualEmptyId else { return }
        router.selectedEnvironmentId = resolvedSplitTargetId
    }

    private func tabBinding(for id: String) -> Binding<EnvironmentWorkTab> {
        Binding(
            get: {
                if let raw = router.environmentWorkTabByEnvId[id],
                   let tab = EnvironmentWorkTab(rawValue: raw) {
                    return tab
                }
                return .files
            },
            set: { next in
                router.environmentWorkTabByEnvId[id] = next.rawValue
            }
        )
    }

    private func initialLoadAndPoll() async {
        if !capabilities.loaded {
            await deviceController.refreshCapabilities(force: false)
        }
        await store.loadAll()

        async let containerPoller: Void = runContainerPollLoop()
        async let clockPoller: Void = runClockTickLoop()
        await containerPoller
        await clockPoller
    }

    private func runContainerPollLoop() async {
        while !Task.isCancelled {
            do {
                try await Task.sleep(nanoseconds: EnvironmentConstants.refreshIntervalNanoseconds)
            } catch {
                break
            }
            await store.loadEnvironments()
        }
    }

    private func runClockTickLoop() async {
        while !Task.isCancelled {
            do {
                try await Task.sleep(nanoseconds: EnvironmentConstants.clockIntervalNanoseconds)
            } catch {
                break
            }
            nowMs = Date().timeIntervalSince1970 * 1000
        }
    }
}
