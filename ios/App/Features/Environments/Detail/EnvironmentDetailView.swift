import MochyCore
import SwiftUI

/// Environment detail view matching `web/src/components/environments/EnvironmentDetailView.vue`.
struct EnvironmentDetailView: View {
    let targetId: String
    let nowMs: Double
    let showBackButton: Bool
    var showMasterToggle: Bool = false
    @Binding var selectedTab: EnvironmentWorkTab
    let onBack: () -> Void
    var onToggleMaster: () -> Void = {}
    let onSelectTarget: (String) -> Void
    let onOpenConversation: (String) -> Void

    @Environment(EnvironmentsStore.self) var store
    @Environment(CapabilitiesStore.self) var capabilities
    @Environment(FilePreviewStore.self) private var filePreviewStore
    @Environment(TactileEngine.self) var tactile
    @Environment(AppNavigationRouter.self) private var router
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyRegularBottomSafeInset) private var regularBottomSafeInset

    @State var renameTarget: EnvironmentRenameTarget?
    @State var specTarget: ContainerDetail?
    @State var specMode: EnvironmentSpecMode = .spec
    @State var createWorkspaceOpen: Bool = false
    @State var deleteTarget: ContainerDetail?
    @State var revokeMachineTarget: MachineInfo?
    @State var modalSubmitting: Bool = false
    @State var machineActionError: String = ""

    var sandboxesEnabled: Bool { !capabilities.sandboxes.isEmpty }
    private var previewAvailable: Bool { capabilities.previewMode == .isolatedProxy }
    private var workspaces: [ContainerDetail] { store.persistentWorkspaces }
    private var ephemerals: [ContainerDetail] { store.ephemeralSandboxes }

    private enum ResolvedTarget {
        case virtualEmpty
        case computer(machine: MachineInfo, isHost: Bool)
        case workspace(ContainerDetail)
        case ephemeral(ContainerDetail)
    }

    private var resolvedTarget: ResolvedTarget? {
        if targetId == EnvironmentConstants.virtualEmptyId { return .virtualEmpty }
        if let host = store.hostMachine, host.id == targetId {
            return .computer(machine: host, isHost: true)
        }
        if let machine = store.pairedMachines.first(where: { $0.id == targetId }) {
            return .computer(machine: machine, isHost: false)
        }
        if let ws = workspaces.first(where: { EnvironmentDisplay.isEnvMatch($0, id: targetId) }) {
            return .workspace(ws)
        }
        if let tmp = ephemerals.first(where: { EnvironmentDisplay.isEnvMatch($0, id: targetId) }) {
            return .ephemeral(tmp)
        }
        if sandboxesEnabled && workspaces.isEmpty { return .virtualEmpty }
        return nil
    }

    private var activeEnv: ContainerDetail? {
        guard let resolvedTarget else { return nil }
        switch resolvedTarget {
        case .virtualEmpty: return nil
        case .computer(let machine, _):
            return store.containers.first(where: { $0.isUserMachine && $0.id == machine.id })
        case .workspace(let env), .ephemeral(let env):
            return env
        }
    }

    private var isComputer: Bool {
        if case .computer = resolvedTarget { return true }
        return false
    }

    private var isVirtualEmptyTarget: Bool {
        if case .virtualEmpty = resolvedTarget { return true }
        return false
    }

    private var showPreviewsTab: Bool {
        !isComputer || activeEnv?.machinePreview == true
    }

    private var activeEnvKey: String { activeEnv?.targetId ?? "" }
    private var activeEnvBusy: Bool { !activeEnvKey.isEmpty && store.busyOps[activeEnvKey] != nil }
    private var activeEnvError: String { activeEnvKey.isEmpty ? "" : (store.envErrors[activeEnvKey] ?? "") }

    private var activePreviewCount: Int {
        guard !activeEnvKey.isEmpty else { return 0 }
        return store.activePreviews(for: activeEnvKey)
            .filter { !EnvironmentDisplay.isPreviewExpired($0.expiresAt, nowMs: nowMs) }
            .count
    }

    private var availableTiers: [String] {
        EnvironmentDisplay.availableTiers(for: activeEnv, globalTiers: capabilities.sandboxTiers)
    }

    private var showSpecMenuItem: Bool {
        EnvironmentDisplay.hasMultipleSpecTiers(
            for: activeEnv,
            globalTiers: capabilities.sandboxTiers,
            globalProfiles: capabilities.sandboxProfiles
        )
    }

    private var workTabOptions: [PillToggleOption<EnvironmentWorkTab>] {
        var options: [PillToggleOption<EnvironmentWorkTab>] = [
            PillToggleOption(value: .files, label: "文件"),
            PillToggleOption(value: .terminal, label: "终端"),
        ]
        if showPreviewsTab {
            let label = activePreviewCount > 0 ? "预览入口 (\(activePreviewCount))" : "预览入口"
            options.append(PillToggleOption(value: .previews, label: label))
        }
        return options
    }

    private var effectiveWorkTabBinding: Binding<EnvironmentWorkTab> {
        Binding(
            get: { (selectedTab == .previews && !showPreviewsTab) ? .files : selectedTab },
            set: { next in
                tactile.branchSwitchTick()
                selectedTab = next
            }
        )
    }

    var body: some View {
        ZStack {
            if showBackButton {
                MochyWindowCanvas()
                    .ignoresSafeArea()
            }

            contentBody
                .safeAreaPadding(.bottom, regularBottomSafeInset)

            EnvironmentModalsView(
                renameTarget: $renameTarget,
                specTarget: $specTarget,
                specMode: specMode,
                createWorkspaceOpen: $createWorkspaceOpen,
                nextWorkspaceName: EnvironmentDisplay.nextWorkspacePlaceholder(workspaces: workspaces),
                deleteTarget: $deleteTarget,
                revokeMachineTarget: $revokeMachineTarget,
                availableTiers: availableTiers,
                availableProfiles: capabilities.sandboxProfiles,
                submitting: modalSubmitting || store.creating,
                onConfirmRename: handleConfirmRename,
                onConfirmSpec: handleConfirmSpec,
                onConfirmCreateWorkspace: handleConfirmCreateWorkspace,
                onConfirmDelete: handleConfirmDelete,
                onConfirmRevokeMachine: handleConfirmRevokeMachine
            )
        }
        .toolbar(.hidden, for: .navigationBar)
        .background(InteractivePopGestureEnabler())
        .onChange(of: targetId) { oldId, newId in
            machineActionError = ""
            if oldId != newId {
                closeEnvironmentPreviewIfNeeded()
            }
        }
        .onChange(of: activeEnvKey) { oldKey, newKey in
            if oldKey != newKey {
                closeEnvironmentPreviewIfNeeded()
            }
        }
        .onChange(of: activeEnv?.isRunning ?? false) { _, isRunning in
            if !isRunning {
                closeEnvironmentPreviewIfNeeded()
            }
        }
    }

    private func closeEnvironmentPreviewIfNeeded() {
        guard let closing = router.environmentPreviewFile else { return }
        router.closeEnvironmentPreview()
        if filePreviewStore.currentFile == closing {
            filePreviewStore.close()
        }
    }

    @ViewBuilder
    private var contentBody: some View {
        if resolvedTarget == nil || isVirtualEmptyTarget {
            EnvironmentDetailOnboardingView(
                sandboxesEnabled: sandboxesEnabled,
                creating: store.creating,
                errorMessage: store.globalError,
                showBackButton: showBackButton,
                showMasterToggle: showMasterToggle,
                onBack: onBack,
                onToggleMaster: onToggleMaster,
                onCreateFirstWorkspace: handleCreateFirstWorkspace
            )
        } else {
            VStack(spacing: 0) {
                if case .computer(let machine, let isHost) = resolvedTarget {
                    ComputerDetailSectionView(
                        machine: machine,
                        online: activeEnv?.isRunning ?? machine.online,
                        isHost: isHost,
                        isDefault: store.defaultMachineId == machine.id,
                        showBackButton: showBackButton,
                        showMasterToggle: showMasterToggle,
                        error: machineActionError.isEmpty ? nil : machineActionError,
                        onBack: onBack,
                        onToggleMaster: onToggleMaster,
                        onSetDefault: { handleSetDefaultMachine(machine.id) },
                        onRename: {
                            renameTarget = EnvironmentRenameTarget(
                                id: machine.id,
                                name: machine.name.isEmpty ? machine.hostname : machine.name,
                                kind: .machine
                            )
                        },
                        onRevoke: { revokeMachineTarget = machine }
                    )
                }

                if isComputer && activeEnv == nil {
                    Spacer()
                    Text(store.globalError ?? "正在获取设备状态…")
                        .font(MochyFont.body)
                        .foregroundStyle(tokens.ink2)
                        .padding(.horizontal, 24)
                    Spacer()
                } else if let env = activeEnv {
                    activeEnvironmentSection(env)
                }
            }
        }
    }

    @ViewBuilder
    private func activeEnvironmentSection(_ env: ContainerDetail) -> some View {
        if !isComputer {
            let status = EnvironmentDisplay.environmentStatus(env, nowMs: nowMs)
            let isEphemeral = env.isEphemeralSandbox
            let showDefault = !isEphemeral && workspaces.count > 1 && env.isDefault == true
            WorkspaceHeaderBarView(
                name: env.displayName,
                isEphemeral: isEphemeral,
                isRunning: env.isRunning,
                showDefaultChip: showDefault,
                showSpecItem: showSpecMenuItem,
                status: status,
                specs: EnvironmentDisplay.environmentSpecs(env),
                sourceBranchId: env.sourceBranchId ?? env.treeId ?? "",
                busy: activeEnvBusy,
                showBackButton: showBackButton,
                showMasterToggle: showMasterToggle,
                onBack: onBack,
                onToggleMaster: onToggleMaster,
                onToggleSleep: { handleToggleSleep(env) },
                onOpenConversation: onOpenConversation,
                onMenuAction: { action in handleWorkspaceMenu(action, env: env) }
            )
        }

        if !activeEnvError.isEmpty {
            Text(activeEnvError)
                .font(MochyFont.caption)
                .foregroundStyle(tokens.dangerInk)
                .padding(.horizontal, 12)
                .padding(.vertical, 8)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(
                    RoundedRectangle(cornerRadius: 8, style: .continuous)
                        .fill(tokens.dangerSoft)
                )
                .padding(.horizontal, 16)
                .padding(.bottom, 8)
        }

        HStack {
            PillToggleView(selection: effectiveWorkTabBinding, options: workTabOptions)
                .fixedSize(horizontal: true, vertical: false)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 16)
        .padding(.bottom, 10)

        if isComputer && !env.isRunning {
            Spacer()
            Text("电脑已离线，连接后可使用文件和终端。")
                .font(MochyFont.body)
                .foregroundStyle(tokens.ink2)
                .padding(.horizontal, 24)
            Spacer()
        } else {
            switch effectiveWorkTabBinding.wrappedValue {
            case .files:
                EnvironmentFilesTabView(
                    env: env,
                    busy: activeEnvBusy,
                    onWake: { handleToggleSleep(env) },
                    onOpenPreview: { file in router.openEnvironmentPreview(file) }
                )
            case .terminal:
                EnvironmentTerminalTabView(
                    env: env,
                    busy: activeEnvBusy,
                    onWake: { handleToggleSleep(env) },
                    onOpenConversation: onOpenConversation
                )
            case .previews:
                EnvironmentPreviewsTabView(
                    env: env,
                    previewAvailable: previewAvailable,
                    nowMs: nowMs
                )
            }
        }
    }
}
