import MochyCore
import SwiftUI

extension EnvironmentsRootView {
    func syncPairModalRegistration() {
        router.setModalInputActive(showingPairModal, id: pairModalEscapeId, tab: .environments)
        guard showingPairModal else {
            router.unregisterEscapeHandler(id: pairModalEscapeId)
            return
        }
        router.registerEscapeHandler(
            id: pairModalEscapeId,
            priority: EscapeHandlerPriority.modalDialog,
            tab: .environments
        ) {
            showingPairModal = false
            pairInitialToken = ""
            return true
        }
    }

    func registerPreviewEscapeHandler() {
        let navRouter = router
        let filePreview = previewStore
        let priority = isDockedPreviewVisible
            ? EscapeHandlerPriority.dockedInspector
            : EscapeHandlerPriority.fullScreenInspector
        navRouter.registerEscapeHandler(
            id: previewEscapeId,
            priority: priority,
            tab: .environments
        ) { [weak navRouter, weak filePreview] in
            guard let navRouter,
                  navRouter.effectiveActiveTab == .environments,
                  let closing = navRouter.environmentPreviewFile else { return false }
            navRouter.closeEnvironmentPreview()
            if filePreview?.currentFile == closing {
                filePreview?.close()
            }
            return true
        }
    }

    func syncEnvironmentPreviewIfNeeded() async {
        guard router.effectiveActiveTab == .environments,
              let file = router.environmentPreviewFile else { return }
        await previewStore.ensureLoaded(file)
    }

    func closeEnvironmentPreview() {
        let closing = router.environmentPreviewFile
        router.closeEnvironmentPreview()
        if let closing, previewStore.currentFile == closing {
            previewStore.close()
        }
    }

    func openPairModal() {
        pairInitialToken = ""
        showingPairModal = true
    }

    func selectEnvironment(_ id: String) {
        if router.selectedEnvironmentId != id {
            disconnectTerminalIfSwitched(to: id)
        }
        router.selectedEnvironmentId = id
        if isCompact {
            navPath = [.detail(id)]
        }
    }

    func disconnectTerminalIfSwitched(to nextTargetId: String) {
        if nextTargetId.isEmpty {
            return
        }
        if nextTargetId == EnvironmentConstants.virtualEmptyId {
            terminalRegistry.disconnectAll()
            return
        }
        let matchedContainerId = store.containers
            .first(where: { EnvironmentDisplay.isEnvMatch($0, id: nextTargetId) })?
            .id ?? nextTargetId
        terminalRegistry.disconnectUnlessMatching(
            containerId: matchedContainerId,
            scopeKey: TerminalSessionRegistry.scopeKey(for: sessionStore.state)
        )
    }

    func handleMasterContextAction(_ action: EnvironmentMasterContextAction) {
        switch action {
        case .open(let id):
            tactile.branchSwitchTick()
            selectEnvironment(id)
        case .refresh:
            masterActionError = nil
            tactile.modeToggle()
            Task { await store.loadAll() }
        case .setDefaultMachine(let machine):
            masterActionError = nil
            tactile.modeToggle()
            Task {
                do {
                    try await store.setDefaultMachine(machineId: machine.id)
                    tactile.runEnded(succeeded: true)
                } catch {
                    masterActionError = error.localizedDescription
                    tactile.runEnded(succeeded: false)
                }
            }
        case .renameMachine(let machine):
            masterActionError = nil
            tactile.modeToggle()
            renameTarget = EnvironmentRenameTarget(
                id: machine.id,
                name: machine.name.isEmpty ? machine.hostname : machine.name,
                kind: .machine
            )
        case .revokeMachine(let machine):
            masterActionError = nil
            tactile.modeToggle()
            revokeMachineTarget = machine
        case .toggleSleep(let env):
            masterActionError = nil
            tactile.modeToggle()
            Task {
                do {
                    if env.isRunning {
                        try await store.sleep(id: env.targetId)
                    } else {
                        try await store.wake(id: env.targetId)
                    }
                    tactile.runEnded(succeeded: true)
                } catch {
                    masterActionError = error.localizedDescription
                    tactile.runEnded(succeeded: false)
                }
            }
        case .renameWorkspace(let env):
            masterActionError = nil
            tactile.modeToggle()
            renameTarget = EnvironmentRenameTarget(
                id: env.targetId,
                name: env.displayName,
                kind: .workspace
            )
        case .deleteEnvironment(let env):
            masterActionError = nil
            tactile.modeToggle()
            deleteTarget = env
        case .openConversation(let branchId):
            tactile.branchSwitchTick()
            onOpenConversation(branchId)
        }
    }

    func handleConfirmRename(_ target: EnvironmentRenameTarget, name: String) {
        masterActionError = nil
        modalSubmitting = true
        Task {
            defer { modalSubmitting = false }
            do {
                switch target.kind {
                case .machine:
                    try await store.renameMachine(id: target.id, name: name)
                case .workspace:
                    try await store.renameEnvironment(id: target.id, name: name)
                }
                renameTarget = nil
                tactile.runEnded(succeeded: true)
            } catch {
                renameTarget = nil
                masterActionError = error.localizedDescription
                tactile.runEnded(succeeded: false)
            }
        }
    }

    func handleConfirmDelete(_ env: ContainerDetail) {
        masterActionError = nil
        modalSubmitting = true
        Task {
            defer { modalSubmitting = false }
            do {
                try await store.deleteEnvironment(id: env.targetId)
                terminalRegistry.disconnectIfMatching(containerId: env.id)
                terminalRegistry.clearCommandDraft(for: env.id)
                deleteTarget = nil
                tactile.runEnded(succeeded: true)
                reselectAfterRemovalIfNeeded(removedId: env.targetId)
            } catch {
                deleteTarget = nil
                masterActionError = error.localizedDescription
                tactile.runEnded(succeeded: false)
            }
        }
    }

    func handleConfirmRevokeMachine(_ machine: MachineInfo) {
        masterActionError = nil
        modalSubmitting = true
        Task {
            defer { modalSubmitting = false }
            do {
                try await store.revokeMachine(id: machine.id)
                terminalRegistry.disconnectIfMatching(containerId: machine.id)
                terminalRegistry.clearCommandDraft(for: machine.id)
                revokeMachineTarget = nil
                tactile.runEnded(succeeded: true)
                reselectAfterRemovalIfNeeded(removedId: machine.id)
            } catch {
                revokeMachineTarget = nil
                masterActionError = error.localizedDescription
                tactile.runEnded(succeeded: false)
            }
        }
    }

    private func reselectAfterRemovalIfNeeded(removedId: String) {
        guard router.selectedEnvironmentId == removedId else { return }
        let next = EnvironmentDisplay.resolveDefaultEnvSelection(
            host: store.hostMachine,
            machines: store.pairedMachines,
            workspaces: store.persistentWorkspaces,
            ephemerals: store.ephemeralSandboxes,
            sandboxesEnabled: !capabilities.sandboxes.isEmpty
        )
        if let next {
            router.selectedEnvironmentId = next
            if isCompact && !navPath.isEmpty { navPath = [.detail(next)] }
        } else {
            router.selectedEnvironmentId = ""
            if isCompact { navPath = [] }
        }
    }
}
