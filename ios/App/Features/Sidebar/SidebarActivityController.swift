import Foundation
import MochyCore
import Observation

/// Ephemeral unsent draft row shown in the sidebar once the draft has non-whitespace text.
struct SidebarDraftEntry: Identifiable, Equatable, Sendable {
    let key: String
    var text: String
    var listedAt: Date

    var id: String { key }
}

/// Thin sidebar UI coordinator holding only ephemeral UI state (pending row action lock,
/// unsent draft row, and transient error toast). All activity SSE streaming, pagination,
/// search, and optimistic branch mutations live in `ConversationListStore`.
@Observable
@MainActor
final class SidebarActivityController {
    var actionPendingId: String?
    var ephemeralDraft: SidebarDraftEntry?
    var toastMessage: String?

    private var toastClearTask: Task<Void, Never>?

    func syncEphemeralDraft(from chatSessionStore: ChatSessionStore) {
        if chatSessionStore.activeBranchId != nil {
            if ephemeralDraft != nil { ephemeralDraft = nil }
            return
        }

        let raw = chatSessionStore.draftText
        if raw.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            if ephemeralDraft != nil { ephemeralDraft = nil }
            return
        }

        if var existing = ephemeralDraft {
            if existing.text != raw {
                existing.text = raw
                ephemeralDraft = existing
            }
        } else {
            ephemeralDraft = SidebarDraftEntry(
                key: ChatSessionStore.draftKeyNew,
                text: raw,
                listedAt: Date()
            )
        }
    }

    @discardableResult
    func togglePin(branchId: String, listStore: ConversationListStore) async -> Bool {
        guard actionPendingId == nil else { return false }
        actionPendingId = branchId
        defer { actionPendingId = nil }

        let ok = await listStore.togglePin(branchId: branchId)
        if !ok { showToast("操作失败，请重试") }
        return ok
    }

    func toggleRead(branchId: String, markAsRead: Bool, listStore: ConversationListStore) async {
        guard actionPendingId == nil else { return }
        actionPendingId = branchId
        defer { actionPendingId = nil }

        let ok = markAsRead
            ? await listStore.markRead(branchId: branchId)
            : await listStore.markUnread(branchId: branchId)
        if !ok { showToast("操作失败，请重试") }
    }

    func rename(branchId: String, title: String, listStore: ConversationListStore) async {
        let trimmed = title.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, actionPendingId == nil else { return }
        actionPendingId = branchId
        defer { actionPendingId = nil }

        let ok = await listStore.rename(branchId: branchId, title: trimmed)
        if !ok { showToast("操作失败，请重试") }
    }

    @discardableResult
    func deleteBranch(
        branchId: String,
        listStore: ConversationListStore,
        router: AppNavigationRouter
    ) async -> Bool {
        guard actionPendingId == nil else { return false }
        actionPendingId = branchId
        defer { actionPendingId = nil }

        let ok = await listStore.deleteBranch(branchId: branchId)
        if !ok {
            showToast("操作失败，请重试")
            return false
        }
        router.reconcileDeletedBranch(branchId)
        return true
    }

    func showToast(_ message: String) {
        toastMessage = message
        toastClearTask?.cancel()
        toastClearTask = Task { @MainActor [weak self] in
            do {
                try await Task.sleep(for: .seconds(2.8))
            } catch {
                return
            }
            guard !Task.isCancelled else { return }
            self?.toastMessage = nil
        }
    }
}
