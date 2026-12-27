import MochyCore
import SwiftUI

extension SaveAgentDialogView {
    func registerEscapeHandler() {
        guard let router else { return }
        let sessionId = draft.sessionId
        router.registerEscapeHandler(
            id: escapeHandlerId,
            priority: EscapeHandlerPriority.modalDialog,
            tab: .chat
        ) { [weak router] in
            guard let router, router.effectiveActiveTab == .chat else { return false }
            let submitting = router.chatContinuity.saveAgentDraft?.sessionId == sessionId
                && router.chatContinuity.saveAgentDraft?.isSubmitting == true
            if !submitting { onDismiss(sessionId) }
            return true
        }
    }

    func activeDraft(for sessionId: UUID) -> SaveAgentDialogDraft? {
        if let router {
            guard let current = router.chatContinuity.saveAgentDraft,
                  current.sessionId == sessionId else { return nil }
            return current
        }
        return draft.sessionId == sessionId ? draft : nil
    }

    func setSubmitting(_ submitting: Bool, for sessionId: UUID) {
        if let router {
            router.chatContinuity.setSaveAgentSubmitting(submitting, for: sessionId)
        } else if draft.sessionId == sessionId {
            var updated = draft
            updated.isSubmitting = submitting
            onUpdateDraft(updated)
        }
    }

    func updateDraftError(_ message: String?, for sessionId: UUID) {
        guard var updated = activeDraft(for: sessionId) else { return }
        updated.errorMessage = message
        onUpdateDraft(updated)
    }

    var currentAccountKey: String? {
        guard case .ready(let server, let user, _) = sessionStore.state else { return nil }
        return "\(server.id.uuidString):\(user.sub)"
    }

    func isSessionStillActive(_ sessionId: UUID) -> Bool {
        if let router {
            return router.chatContinuity.saveAgentDraft?.sessionId == sessionId
        }
        return draft.sessionId == sessionId
    }

    func submitSave() async {
        let sessionId = draft.sessionId
        let capturedAccountKey = currentAccountKey
        guard !isSaving, let capturedDraft = activeDraft(for: sessionId) else { return }
        let trimmed = capturedDraft.name.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        guard !contextIdentityChanged else {
            updateDraftError("当前会话或选中的 Agent 已变更，请关闭后重新打开保存。", for: sessionId)
            tactile.runEnded(succeeded: false)
            return
        }
        updateDraftError(nil, for: sessionId)
        setSubmitting(true, for: sessionId)
        defer { setSubmitting(false, for: sessionId) }

        do {
            let saved: ManagedAgent
            if isUpdate, let presetId = capturedDraft.presetId, let version = capturedDraft.presetVersion {
                let req = PatchAgentOverridesRequest(
                    version: version,
                    name: trimmed,
                    model: capturedDraft.modelId.isEmpty ? nil : capturedDraft.modelId,
                    thinking: capturedDraft.thinking,
                    tools: capturedDraft.tools,
                    skills: capturedDraft.skills
                )
                saved = try await settingsAdminStore.patchAgentOverrides(id: presetId, req)
            } else {
                let prompt = managedTarget?.systemPrompt
                    ?? capturedDraft.presetSnapshot?.spec.instructions
                    ?? responder.defaultConfig?.instructions
                    ?? ""
                let req = CreateAgentRequest(
                    name: trimmed,
                    description: managedTarget?.description,
                    mode: capturedDraft.mode,
                    systemPrompt: prompt,
                    model: capturedDraft.modelId.isEmpty ? nil : capturedDraft.modelId,
                    thinking: capturedDraft.thinking,
                    tools: capturedDraft.tools,
                    skills: capturedDraft.skills,
                    envPolicy: capturedDraft.envLocked ? .isolated : .default
                )
                saved = try await settingsAdminStore.createAgent(req)
            }
            // Account & session isolation: check BOTH before triggering responder catalog refresh.
            guard isSessionStillActive(sessionId), currentAccountKey == capturedAccountKey else { return }
            await responder.load()
            guard isSessionStillActive(sessionId), currentAccountKey == capturedAccountKey else { return }
            if chat.activeBranchId == capturedDraft.originBranchId {
                responder.selectPreset(id: saved.id)
            }
            tactile.runEnded(succeeded: true)
            onSaved(sessionId, saved)
        } catch {
            guard isSessionStillActive(sessionId), currentAccountKey == capturedAccountKey else { return }
            if let conflictMsg = agentConflictMessage(for: error) {
                updateDraftError(conflictMsg, for: sessionId)
            } else if let apiErr = error as? MochyAPIError,
                      apiErr.errorCode == "preset_not_found" || apiErr.localizedDescription.contains("404") {
                updateDraftError("该 Agent 已被删除，无法更新。", for: sessionId)
            } else {
                updateDraftError(error.localizedDescription, for: sessionId)
            }
            tactile.runEnded(succeeded: false)
        }
    }
}
