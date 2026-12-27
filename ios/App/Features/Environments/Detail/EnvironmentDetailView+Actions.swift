import MochyCore
import SwiftUI

extension EnvironmentDetailView {
    func handleCreateFirstWorkspace() {
        tactile.modeToggle()
        Task {
            do {
                let created = try await store.createWorkspace(confirmAdditionalPersistent: false)
                tactile.runEnded(succeeded: true)
                onSelectTarget(created.targetId)
            } catch {
                tactile.runEnded(succeeded: false)
            }
        }
    }

    func handleToggleSleep(_ env: ContainerDetail) {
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
                tactile.runEnded(succeeded: false)
            }
        }
    }

    func handleSetDefaultMachine(_ machineId: String) {
        machineActionError = ""
        tactile.modeToggle()
        Task {
            do {
                try await store.setDefaultMachine(machineId: machineId)
                tactile.runEnded(succeeded: true)
            } catch {
                machineActionError = error.localizedDescription
                tactile.runEnded(succeeded: false)
            }
        }
    }

    func handleWorkspaceMenu(_ action: WorkspaceMenuAction, env: ContainerDetail) {
        tactile.modeToggle()
        switch action {
        case .rename:
            renameTarget = EnvironmentRenameTarget(id: env.targetId, name: env.displayName, kind: .workspace)
        case .spec:
            specMode = .spec
            specTarget = env
        case .startup:
            specMode = .startup
            specTarget = env
        case .create:
            createWorkspaceOpen = true
        case .delete:
            deleteTarget = env
        }
    }

    func handleConfirmRename(_ target: EnvironmentRenameTarget, name: String) {
        modalSubmitting = true
        machineActionError = ""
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
                if target.kind == .machine { machineActionError = error.localizedDescription }
                tactile.runEnded(succeeded: false)
            }
        }
    }

    func handleConfirmSpec(_ env: ContainerDetail, request: UpgradeEnvironmentSpecRequest) {
        modalSubmitting = true
        Task {
            defer { modalSubmitting = false }
            do {
                try await store.upgradeSpec(id: env.targetId, request: request)
                specTarget = nil
                tactile.runEnded(succeeded: true)
            } catch {
                tactile.runEnded(succeeded: false)
            }
        }
    }

    func handleConfirmCreateWorkspace(_ request: CreateEnvironmentRequest) {
        modalSubmitting = true
        Task {
            defer { modalSubmitting = false }
            do {
                let created = try await store.createWorkspace(
                    name: request.name,
                    profile: request.profile,
                    capabilityTier: request.capabilityTier,
                    confirmAdditionalPersistent: true
                )
                createWorkspaceOpen = false
                tactile.runEnded(succeeded: true)
                onSelectTarget(created.targetId)
            } catch {
                tactile.runEnded(succeeded: false)
            }
        }
    }

    func handleConfirmDelete(_ env: ContainerDetail) {
        modalSubmitting = true
        Task {
            defer { modalSubmitting = false }
            do {
                try await store.deleteEnvironment(id: env.targetId)
                deleteTarget = nil
                tactile.runEnded(succeeded: true)
                selectNextAvailableAfterRemoval()
            } catch {
                tactile.runEnded(succeeded: false)
            }
        }
    }

    func handleConfirmRevokeMachine(_ machine: MachineInfo) {
        modalSubmitting = true
        machineActionError = ""
        Task {
            defer { modalSubmitting = false }
            do {
                try await store.revokeMachine(id: machine.id)
                revokeMachineTarget = nil
                tactile.runEnded(succeeded: true)
                selectNextAvailableAfterRemoval()
            } catch {
                machineActionError = error.localizedDescription
                tactile.runEnded(succeeded: false)
            }
        }
    }

    func selectNextAvailableAfterRemoval() {
        let next = EnvironmentDisplay.resolveDefaultEnvSelection(
            host: store.hostMachine,
            machines: store.pairedMachines,
            workspaces: store.persistentWorkspaces,
            ephemerals: store.ephemeralSandboxes,
            sandboxesEnabled: sandboxesEnabled
        )
        if let next {
            onSelectTarget(next)
        } else if showBackButton {
            onBack()
        }
    }
}
