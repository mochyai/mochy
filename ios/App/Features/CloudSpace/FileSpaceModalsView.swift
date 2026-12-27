import MochyCore
import SwiftUI

enum FileSpaceMoveMode: Equatable, Sendable {
    case rename
    case move
}

/// Container-backed Cloud Space modal layer over `MochyWorkspacePlate(cornerRadius: 20)` (CS-04).
/// Bound to `CloudSpaceStore.pendingModalDraft` so unfinished New Folder / Rename / Move /
/// Delete dialogs and their submit locks survive Compact<->Regular shell transitions.
struct FileSpaceModalsView: View {
    let onEntryMoved: (CloudFile, String) -> Void
    let onFileDeleted: (CloudFile) -> Void

    @Environment(AppNavigationRouter.self) private var router
    @Environment(CloudSpaceStore.self) private var store
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var modalRegistrationId = UUID()
    @State private var impactLoadingSessionId: UUID?

    private struct ModalStateKey: Equatable {
        let sessionId: UUID?
        let isSubmitting: Bool
    }

    private var activeDraft: FileSpacePendingModalDraft? {
        store.pendingModalDraft
    }

    private var isSubmitting: Bool {
        activeDraft?.isSubmitting == true
    }

    private var hasActiveModal: Bool { activeDraft != nil }

    private var modalStateKey: ModalStateKey {
        ModalStateKey(sessionId: activeDraft?.sessionId, isSubmitting: isSubmitting)
    }

    private var deleteImpactTaskId: String {
        guard let draft = activeDraft,
              case .delete(_, let impact, let drifted) = draft.kind,
              impact == nil, !drifted, draft.errorMessage == nil else {
            return ""
        }
        return draft.sessionId.uuidString
    }

    var body: some View {
        ZStack {
            if let draft = activeDraft {
                Color.black.opacity(tokens.isDark ? 0.52 : 0.30)
                    .ignoresSafeArea()
                    .onTapGesture {
                        guard !draft.isSubmitting else { return }
                        store.clearPendingModalDraft(ifMatching: draft.sessionId)
                    }

                modalCard(for: draft)
                    .padding(.horizontal, 20)
                    .frame(maxWidth: 400)
                    .transition(reduceMotion ? .opacity : .opacity.combined(with: .scale(scale: 0.96)))
            }
        }
        .animation(reduceMotion ? nil : MochyMotion.pop, value: hasActiveModal)
        .onAppear { syncModalRegistration() }
        .onChange(of: modalStateKey) { _, _ in syncModalRegistration() }
        .task(id: deleteImpactTaskId) {
            await loadDeleteImpactIfNeeded()
        }
        .onDisappear {
            router.unregisterEscapeHandler(id: modalRegistrationId)
            router.setModalInputActive(false, id: modalRegistrationId)
        }
    }

    @ViewBuilder
    private func modalCard(for draft: FileSpacePendingModalDraft) -> some View {
        switch draft.kind {
        case .newFolder(let parentPath, _):
            NewFolderModalCard(
                folderName: newFolderNameBinding(sessionId: draft.sessionId, parentPath: parentPath),
                isBusy: draft.isSubmitting,
                errorMessage: draft.errorMessage,
                onClose: {
                    guard !draft.isSubmitting else { return }
                    store.clearPendingModalDraft(ifMatching: draft.sessionId)
                },
                onConfirm: { name in
                    Task { await createFolder(sessionId: draft.sessionId, parentPath: parentPath, name: name) }
                }
            )
        case .rename(let target, _):
            MoveRenameModalCard(
                target: target,
                mode: .rename,
                inputValue: moveInputBinding(sessionId: draft.sessionId, target: target, mode: .rename),
                isBusy: draft.isSubmitting,
                errorMessage: draft.errorMessage,
                onClose: {
                    guard !draft.isSubmitting else { return }
                    store.clearPendingModalDraft(ifMatching: draft.sessionId)
                },
                onConfirm: { dest in
                    Task { await confirmMove(sessionId: draft.sessionId, entry: target, destPath: dest) }
                }
            )
        case .move(let target, _):
            MoveRenameModalCard(
                target: target,
                mode: .move,
                inputValue: moveInputBinding(sessionId: draft.sessionId, target: target, mode: .move),
                isBusy: draft.isSubmitting,
                errorMessage: draft.errorMessage,
                onClose: {
                    guard !draft.isSubmitting else { return }
                    store.clearPendingModalDraft(ifMatching: draft.sessionId)
                },
                onConfirm: { dest in
                    Task { await confirmMove(sessionId: draft.sessionId, entry: target, destPath: dest) }
                }
            )
        case .delete(let target, let impact, let impactDrifted):
            DeleteImpactModalCard(
                target: target,
                isDeleting: draft.isSubmitting,
                impact: impact,
                impactLoading: impactLoadingSessionId == draft.sessionId,
                impactError: draft.errorMessage,
                impactDrifted: impactDrifted,
                onClose: {
                    guard !draft.isSubmitting else { return }
                    store.clearPendingModalDraft(ifMatching: draft.sessionId)
                },
                onConfirm: {
                    Task { await confirmDelete(sessionId: draft.sessionId, entry: target, impact: impact) }
                }
            )
        }
    }

    // MARK: - Continuity Bindings & Escape Registration

    private func newFolderNameBinding(sessionId: UUID, parentPath: String) -> Binding<String> {
        Binding(
            get: {
                guard let current = store.pendingModalDraft,
                      current.sessionId == sessionId,
                      case .newFolder(_, let name) = current.kind else { return "" }
                return name
            },
            set: { next in
                guard var current = store.pendingModalDraft,
                      current.sessionId == sessionId,
                      !current.isSubmitting else { return }
                let clamped = next.count > 128 ? String(next.prefix(128)) : next
                current.kind = .newFolder(parentPath: parentPath, name: clamped)
                store.setPendingModalDraft(current)
            }
        )
    }

    private func moveInputBinding(sessionId: UUID, target: CloudFile, mode: FileSpaceMoveMode) -> Binding<String> {
        Binding(
            get: {
                guard let current = store.pendingModalDraft,
                      current.sessionId == sessionId else { return "" }
                switch current.kind {
                case .rename(_, let val), .move(_, let val): return val
                default: return ""
                }
            },
            set: { next in
                guard var current = store.pendingModalDraft,
                      current.sessionId == sessionId,
                      !current.isSubmitting else { return }
                let clamped = next.count > 256 ? String(next.prefix(256)) : next
                current.kind = mode == .rename
                    ? .rename(target: target, inputValue: clamped)
                    : .move(target: target, inputValue: clamped)
                store.setPendingModalDraft(current)
            }
        )
    }

    private func syncModalRegistration() {
        router.setModalInputActive(hasActiveModal, id: modalRegistrationId, tab: .cloudSpace)
        guard let sessionId = activeDraft?.sessionId else {
            router.unregisterEscapeHandler(id: modalRegistrationId)
            return
        }
        let cloudStore = store
        router.registerEscapeHandler(
            id: modalRegistrationId,
            priority: EscapeHandlerPriority.modalDialog,
            tab: .cloudSpace
        ) { [weak cloudStore] in
            guard let cloudStore else { return true }
            if cloudStore.pendingModalDraft?.isSubmitting != true {
                cloudStore.clearPendingModalDraft(ifMatching: sessionId)
            }
            return true
        }
    }

    // MARK: - Mutations

    private func beginSubmission(for sessionId: UUID) -> Int? {
        guard var current = store.pendingModalDraft,
              current.sessionId == sessionId,
              !current.isSubmitting else { return nil }
        let submittedRevision: Int
        if current.errorMessage != nil {
            current.errorMessage = nil
            submittedRevision = store.setPendingModalDraft(current)
        } else {
            submittedRevision = current.revision
        }
        store.setModalSubmitting(true, for: sessionId)
        return submittedRevision
    }

    private func updateDraftError(_ message: String?, for sessionId: UUID) {
        guard var current = store.pendingModalDraft,
              current.sessionId == sessionId else { return }
        current.errorMessage = message
        current.isSubmitting = false
        store.setPendingModalDraft(current)
    }

    private func createFolder(sessionId: UUID, parentPath: String, name: String) async {
        guard let submittedRevision = beginSubmission(for: sessionId) else { return }
        defer { store.setModalSubmitting(false, for: sessionId) }
        do {
            try await store.createFolder(name: name, path: parentPath)
            store.clearPendingModalDraft(ifMatching: sessionId, expectedRevision: submittedRevision)
            tactile.runEnded(succeeded: true)
        } catch {
            updateDraftError(error.localizedDescription, for: sessionId)
            tactile.runEnded(succeeded: false)
        }
    }

    private func confirmMove(sessionId: UUID, entry: CloudFile, destPath: String) async {
        guard let submittedRevision = beginSubmission(for: sessionId) else { return }
        defer { store.setModalSubmitting(false, for: sessionId) }
        let sourceDir = CloudSpaceFormatters.parentDirectory(of: CloudSpacePathRules.normalize(entry.path))
        do {
            var keyed = entry
            keyed.id = CloudSpaceFormatters.entryKey(entry)
            let applied = try await store.move(keyed, to: destPath, path: sourceDir)
            guard applied, store.pendingModalDraft?.sessionId == sessionId else { return }
            onEntryMoved(entry, destPath)
            store.clearPendingModalDraft(ifMatching: sessionId, expectedRevision: submittedRevision)
            tactile.runEnded(succeeded: true)
        } catch {
            updateDraftError(error.localizedDescription, for: sessionId)
            tactile.runEnded(succeeded: false)
        }
    }

    private func loadDeleteImpactIfNeeded() async {
        guard let draft = activeDraft,
              case .delete(let entry, let existingImpact, let drifted) = draft.kind,
              existingImpact == nil, !drifted, draft.errorMessage == nil else { return }
        let sessionId = draft.sessionId
        impactLoadingSessionId = sessionId
        defer {
            if impactLoadingSessionId == sessionId { impactLoadingSessionId = nil }
        }
        do {
            var keyed = entry
            keyed.id = CloudSpaceFormatters.entryKey(entry)
            let impact = try await store.getDeleteImpact(for: keyed)
            guard var current = store.pendingModalDraft,
                  current.sessionId == sessionId else { return }
            current.kind = .delete(target: entry, impact: impact, impactDrifted: false)
            store.setPendingModalDraft(current)
        } catch {
            if error is CancellationError { return }
            updateDraftError(error.localizedDescription, for: sessionId)
        }
    }

    private func confirmDelete(sessionId: UUID, entry: CloudFile, impact: DeleteImpact?) async {
        guard let submittedRevision = beginSubmission(for: sessionId) else { return }
        tactile.swipeThresholdSnap()
        defer { store.setModalSubmitting(false, for: sessionId) }
        let sourceDir = CloudSpaceFormatters.parentDirectory(of: CloudSpacePathRules.normalize(entry.path))
        do {
            var keyed = entry
            keyed.id = CloudSpaceFormatters.entryKey(entry)
            let applied = try await store.delete(
                keyed,
                force: (impact?.totalRefs ?? 0) > 0,
                impactToken: impact?.impactToken,
                path: sourceDir
            )
            guard applied, store.pendingModalDraft?.sessionId == sessionId else { return }
            onFileDeleted(entry)
            store.clearPendingModalDraft(ifMatching: sessionId, expectedRevision: submittedRevision)
            tactile.runEnded(succeeded: true)
        } catch let conflict as CloudDeleteConflictError {
            store.actionError = nil
            if var current = store.pendingModalDraft, current.sessionId == sessionId {
                current.kind = .delete(
                    target: entry,
                    impact: conflict.impact,
                    impactDrifted: conflict.drifted || conflict.impact.totalRefs > 0
                )
                current.errorMessage = nil
                current.isSubmitting = false
                store.setPendingModalDraft(current)
            }
            tactile.runEnded(succeeded: false)
        } catch {
            updateDraftError(error.localizedDescription, for: sessionId)
            tactile.runEnded(succeeded: false)
        }
    }
}
