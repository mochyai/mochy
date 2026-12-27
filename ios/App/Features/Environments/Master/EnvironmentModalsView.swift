import MochyCore
import SwiftUI

/// Hosts all 5 environment management modals matching `web/src/components/environments/EnvironmentModals.vue`.
struct EnvironmentModalsView: View {
    @Binding var renameTarget: EnvironmentRenameTarget?
    @Binding var specTarget: ContainerDetail?
    let specMode: EnvironmentSpecMode
    @Binding var createWorkspaceOpen: Bool
    let nextWorkspaceName: String
    @Binding var deleteTarget: ContainerDetail?
    @Binding var revokeMachineTarget: MachineInfo?
    let availableTiers: [String]
    let availableProfiles: [String]
    let submitting: Bool

    let onConfirmRename: (EnvironmentRenameTarget, String) -> Void
    let onConfirmSpec: (ContainerDetail, UpgradeEnvironmentSpecRequest) -> Void
    let onConfirmCreateWorkspace: (CreateEnvironmentRequest) -> Void
    let onConfirmDelete: (ContainerDetail) -> Void
    let onConfirmRevokeMachine: (MachineInfo) -> Void

    @Environment(AppNavigationRouter.self) private var router
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var modalRegistrationId = UUID()

    private struct ModalStateKey: Equatable {
        let hasModal: Bool
        let submitting: Bool
    }

    private var hasActiveModal: Bool {
        renameTarget != nil || specTarget != nil || createWorkspaceOpen
            || deleteTarget != nil || revokeMachineTarget != nil
    }

    private var modalStateKey: ModalStateKey {
        ModalStateKey(hasModal: hasActiveModal, submitting: submitting)
    }

    var body: some View {
        ZStack {
            if hasActiveModal {
                Color.black.opacity(0.32)
                    .ignoresSafeArea()
                    .onTapGesture {
                        guard !submitting else { return }
                        dismissAll()
                    }
                    .transition(.opacity)

                Group {
                    if let target = renameTarget {
                        RenameEnvironmentModalCard(
                            target: target,
                            submitting: submitting,
                            onCancel: { renameTarget = nil },
                            onConfirm: { name in onConfirmRename(target, name) }
                        )
                    } else if let env = specTarget {
                        SpecStartupModalCard(
                            env: env,
                            mode: specMode,
                            availableTiers: availableTiers,
                            availableProfiles: availableProfiles,
                            submitting: submitting,
                            onCancel: { specTarget = nil },
                            onConfirm: { req in onConfirmSpec(env, req) }
                        )
                    } else if createWorkspaceOpen {
                        CreateWorkspaceModalCard(
                            placeholderName: nextWorkspaceName,
                            availableTiers: availableTiers,
                            availableProfiles: availableProfiles,
                            submitting: submitting,
                            onCancel: { createWorkspaceOpen = false },
                            onConfirm: { req in onConfirmCreateWorkspace(req) }
                        )
                    } else if let env = deleteTarget {
                        DeleteEnvironmentModalCard(
                            env: env,
                            submitting: submitting,
                            onCancel: { deleteTarget = nil },
                            onConfirm: { onConfirmDelete(env) }
                        )
                    } else if let machine = revokeMachineTarget {
                        RevokeMachineModalCard(
                            machine: machine,
                            submitting: submitting,
                            onCancel: { revokeMachineTarget = nil },
                            onConfirm: { onConfirmRevokeMachine(machine) }
                        )
                    }
                }
                .padding(.horizontal, 20)
                .transition(reduceMotion ? .opacity : .scale(scale: 0.96).combined(with: .opacity))
            }
        }
        .animation(reduceMotion ? nil : MochyMotion.pop, value: hasActiveModal)
        .onAppear { syncModalRegistration() }
        .onChange(of: modalStateKey) { _, _ in syncModalRegistration() }
        .onDisappear {
            router.unregisterEscapeHandler(id: modalRegistrationId)
            router.setModalInputActive(false, id: modalRegistrationId)
        }
    }

    private func syncModalRegistration() {
        router.setModalInputActive(hasActiveModal, id: modalRegistrationId, tab: .environments)
        guard hasActiveModal else {
            router.unregisterEscapeHandler(id: modalRegistrationId)
            return
        }
        let isSubmitting = submitting
        router.registerEscapeHandler(
            id: modalRegistrationId,
            priority: EscapeHandlerPriority.modalDialog,
            tab: .environments
        ) {
            if !isSubmitting {
                dismissAll()
            }
            return true
        }
    }

    private func dismissAll() {
        renameTarget = nil
        specTarget = nil
        createWorkspaceOpen = false
        deleteTarget = nil
        revokeMachineTarget = nil
    }
}
