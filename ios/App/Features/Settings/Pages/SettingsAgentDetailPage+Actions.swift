import MochyCore
import SwiftUI

extension SettingsAgentDetailPage {
    func loadInitialData() async {
        restoreDraftIfAvailable()
        let revisionBeforeLoad = formRevision
        async let a: Void = store.loadAgentsBundle(includeMemorySections: capabilitiesStore.memory)
        async let m: Void = store.loadModelsBundle()
        await a
        await m
        guard !draft.didHydrate, formRevision == revisionBeforeLoad else { return }
        hydrate(force: false)
    }

    func restoreDraftIfAvailable() {
        guard !draft.didHydrate,
              let saved = router.settingsDrafts.agentEditDraft(for: route),
              saved.didHydrate else { return }
        applyProgrammaticDraft(saved)
    }

    func applyProgrammaticDraft(_ next: SettingsAgentEditDraft) {
        lastProgrammaticDraft = next
        draft = next
    }

    func syncBaseVersionIfAdvanced(_ version: Int?) {
        guard draft.didHydrate, let version else { return }
        guard draft.baseVersion.map({ version > $0 }) ?? true else { return }
        var next = draft
        next.baseVersion = version
        applyProgrammaticDraft(next)
    }

    func hydrate(force: Bool) {
        guard force || !draft.didHydrate else { return }
        let next: SettingsAgentEditDraft
        if let a = existing {
            next = SettingsAgentEditDraft(
                mode: a.mode,
                name: a.name,
                descriptionText: a.description,
                modelID: a.model,
                imageModelID: a.imageModel ?? "",
                thinking: a.thinking ?? "",
                systemPrompt: a.systemPrompt,
                selectedTools: Set(a.tools),
                selectedSkills: Set(a.skills),
                selectedMemorySections: Set(a.memorySections),
                lockEnv: a.envPolicy == .isolated,
                didHydrate: true,
                baseVersion: a.version
            )
        } else {
            let base = defaultNewAgentBaseline
            next = SettingsAgentEditDraft(
                mode: .agent,
                name: "",
                descriptionText: "",
                modelID: base.modelID,
                imageModelID: base.imageModelID,
                thinking: base.thinking,
                systemPrompt: base.systemPrompt,
                selectedTools: base.tools,
                selectedSkills: base.skills,
                selectedMemorySections: [],
                lockEnv: false,
                didHydrate: true,
                baseVersion: nil
            )
        }
        applyProgrammaticDraft(next)
        saveError = nil
        actionError = nil
    }

    func saveAgent() async {
        saveError = nil
        actionError = nil
        isSaving = true
        let savedRevision = formRevision
        let submittedRevision = router.settingsDrafts.setDraft(
            .agent(draft),
            for: route,
            isDirty: hasUnsavedChanges
        )
        let submitToken = router.settingsDrafts.beginSubmitting(for: route)
        defer {
            isSaving = false
            router.settingsDrafts.endSubmitting(submitToken, for: route)
        }
        let trimmedName = draft.name.trimmingCharacters(in: .whitespacesAndNewlines)
        let trimmedDesc = draft.descriptionText.trimmingCharacters(in: .whitespacesAndNewlines)
        let envPol: AgentEnvPolicy = draft.lockEnv ? .isolated : .default
        do {
            if isCreating {
                let created = try await store.createAgent(
                    CreateAgentRequest(
                        name: trimmedName,
                        description: trimmedDesc.isEmpty ? nil : trimmedDesc,
                        mode: draft.mode,
                        systemPrompt: draft.systemPrompt,
                        model: draft.modelID,
                        imageModel: draft.imageModelID.isEmpty ? nil : draft.imageModelID,
                        thinking: draft.thinking.isEmpty ? nil : draft.thinking,
                        tools: Array(draft.selectedTools).sorted(),
                        skills: Array(draft.selectedSkills).sorted(),
                        memorySections: Array(draft.selectedMemorySections).sorted(),
                        envPolicy: envPol
                    )
                )
                let completed = router.completeSettingsCreate(
                    from: route,
                    expectedRevision: submittedRevision,
                    submitToken: submitToken
                )
                guard isMounted else { return }
                tactile.runEnded(succeeded: true)
                if completed {
                    onSavedNew(created)
                }
            } else if let a = existing {
                let updated = try await store.updateAgent(
                    id: a.id,
                    UpdateAgentRequest(
                        version: draft.baseVersion ?? a.version,
                        name: trimmedName,
                        description: trimmedDesc.isEmpty ? nil : trimmedDesc,
                        mode: draft.mode,
                        systemPrompt: draft.systemPrompt,
                        model: draft.modelID,
                        imageModel: draft.imageModelID.isEmpty ? nil : draft.imageModelID,
                        thinking: draft.thinking.isEmpty ? nil : draft.thinking,
                        tools: Array(draft.selectedTools).sorted(),
                        skills: Array(draft.selectedSkills).sorted(),
                        memorySections: Array(draft.selectedMemorySections).sorted(),
                        envPolicy: envPol
                    )
                )
                router.settingsDrafts.advanceAgentVersion(agentId: a.id, to: updated.version)
                let cleared = router.settingsDrafts.clearDraftIfUnchanged(
                    for: route,
                    expectedRevision: submittedRevision
                )
                guard isMounted else { return }
                if cleared && formRevision == savedRevision {
                    hydrate(force: true)
                } else {
                    syncBaseVersionIfAdvanced(updated.version)
                }
                tactile.runEnded(succeeded: true)
            }
        } catch is CancellationError {
            return
        } catch {
            guard isMounted else { return }
            saveError = agentConflictMessage(for: error) ?? error.localizedDescription
            tactile.runEnded(succeeded: false)
        }
    }

    func performDelete(_ a: ManagedAgent) async {
        actionError = nil
        isDeleting = true
        defer { isDeleting = false }
        do {
            try await store.deleteAgent(id: a.id, version: draft.baseVersion ?? a.version)
            router.settingsDrafts.clearDraft(for: route)
            showDeleteConfirm = false
            guard isMounted else { return }
            tactile.swipeThresholdSnap()
            onDeleted()
        } catch is CancellationError {
            showDeleteConfirm = false
            return
        } catch {
            showDeleteConfirm = false
            guard isMounted else { return }
            actionError = agentConflictMessage(for: error) ?? error.localizedDescription
            tactile.runEnded(succeeded: false)
        }
    }
}
