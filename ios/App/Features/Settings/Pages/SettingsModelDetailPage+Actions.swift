import MochyCore
import SwiftUI

extension SettingsModelDetailPage {
    func loadInitialData() async {
        restoreDraftIfAvailable()
        let revisionBeforeLoad = formRevision
        if store.models.isEmpty { await store.loadModelsBundle() }
        if store.channels.isEmpty { await store.loadChannelsBundle() }
        if !draft.didHydrate, formRevision == revisionBeforeLoad {
            hydrate(force: false)
        }
        if let id = existingModel?.id {
            do {
                routeHops = try await store.fetchModelRoutePreview(modelId: id)
            } catch {
                if !(error is CancellationError) {
                    Self.logger.warning(
                        "Failed to fetch model route preview for \(id, privacy: .public): \(error.localizedDescription)"
                    )
                }
                routeHops = []
            }
        }
    }

    func restoreDraftIfAvailable() {
        guard !draft.didHydrate else { return }
        if let saved = router.settingsDrafts.modelEditDraft(for: route),
           isCreating || saved.didHydrate {
            applyProgrammaticDraft(saved)
        } else if isCreating {
            var initial = draft
            initial.didHydrate = true
            applyProgrammaticDraft(initial)
        }
    }

    func applyProgrammaticDraft(_ next: SettingsModelEditDraft) {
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

    func resetAfterExternalDiscard() {
        if isCreating {
            applyProgrammaticDraft(SettingsModelEditDraft(didHydrate: true))
            saveError = nil
            actionError = nil
        } else {
            hydrate(force: true)
        }
    }

    func hydrate(force: Bool) {
        guard let m = existingModel, force || !draft.didHydrate else { return }
        let next = SettingsModelEditDraft(
            keyInput: m.id,
            nameInput: m.name,
            descInput: m.description,
            contextWindowText: m.contextWindow.map(String.init) ?? "",
            maxOutputText: m.maxOutput.map(String.init) ?? "",
            compactionMode: m.compactionMode ?? .sweet,
            compactionThreshold: m.compactionThreshold ?? m.sweetCompactionThreshold ?? Self.defaultCompactionThreshold,
            instructions: m.instructions ?? "",
            thinkingLevels: m.thinkingLevels ?? m.officialThinkingLevels ?? [],
            isCustomThinking: m.thinkingLevels != nil,
            priorityEnabled: m.providerPriorityEnabled,
            priorityOrder: m.providerPriority ?? [],
            showAdvanced: draft.showAdvanced,
            didHydrate: true,
            baseVersion: m.version
        )
        applyProgrammaticDraft(next)
        saveError = nil
        actionError = nil
    }

    func applyPreset(_ preset: ModelPreset) {
        draft.keyInput = preset.id
        draft.nameInput = preset.name
        draft.descInput = preset.description
        draft.contextWindowText = preset.contextWindow.map(String.init) ?? ""
        if let sweet = preset.sweetSpot { draft.compactionThreshold = sweet }
        if let levels = preset.officialThinkingLevels {
            draft.thinkingLevels = levels
            draft.isCustomThinking = false
        }
        if preset.officialInstructionsTemplateDefault, let tpl = preset.officialInstructionsTemplate {
            draft.instructions = tpl
        }
    }

    func seedPriorityFromChannels() {
        guard let m = existingModel else { return }
        draft.priorityOrder = store.channels.compactMap { ch in
            guard let b = ch.bindings.first(where: { $0.modelId == m.id }) else { return nil }
            return ProviderPriorityEntry(providerId: ch.channelId, apiModelId: b.overrideApiId ?? m.id)
        }
    }

    func saveModel() async {
        saveError = nil
        actionError = nil
        isSaving = true
        let savedRevision = formRevision
        let submittedRevision = router.settingsDrafts.setDraft(
            .model(draft),
            for: route,
            isDirty: hasUnsavedChanges
        )
        let submitToken = router.settingsDrafts.beginSubmitting(for: route)
        defer {
            isSaving = false
            router.settingsDrafts.endSubmitting(submitToken, for: route)
        }
        let cw = Int(draft.contextWindowText.trimmingCharacters(in: .whitespaces))
        let maxOut = Int(draft.maxOutputText.trimmingCharacters(in: .whitespaces))
        let threshold: Int? = draft.compactionMode == .custom ? draft.compactionThreshold : nil
        do {
            if isCreating {
                let created = try await store.createModel(
                    CreateCatalogModelRequest(
                        id: draft.keyInput.trimmingCharacters(in: .whitespacesAndNewlines),
                        name: draft.nameInput.trimmingCharacters(in: .whitespacesAndNewlines),
                        description: draft.descInput.trimmingCharacters(in: .whitespacesAndNewlines),
                        contextWindow: cw, maxOutput: maxOut,
                        compactionMode: draft.compactionMode, compactionThreshold: threshold,
                        instructions: draft.instructions.isEmpty ? nil : draft.instructions,
                        thinkingLevels: draft.isCustomThinking ? draft.thinkingLevels : nil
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
            } else if let m = existingModel {
                let thinkingPatch: ThinkingLevelsPatch? = draft.isCustomThinking
                    ? .custom(draft.thinkingLevels)
                    : (m.thinkingLevels != nil ? .resetToOfficial : nil)
                let updated = try await store.updateModel(
                    id: m.catalogId,
                    UpdateCatalogModelRequest(
                        version: draft.baseVersion ?? m.version,
                        name: draft.nameInput.trimmingCharacters(in: .whitespacesAndNewlines),
                        description: draft.descInput.trimmingCharacters(in: .whitespacesAndNewlines),
                        providerPriorityEnabled: draft.priorityEnabled,
                        providerPriority: draft.priorityEnabled ? draft.priorityOrder : nil,
                        contextWindow: cw, maxOutput: maxOut,
                        compactionMode: draft.compactionMode, compactionThreshold: threshold,
                        instructions: draft.instructions, thinkingLevels: thinkingPatch
                    )
                )
                router.settingsDrafts.advanceModelVersion(modelId: m.catalogId, to: updated.version)
                if m.id != m.catalogId {
                    router.settingsDrafts.advanceModelVersion(modelId: m.id, to: updated.version)
                }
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
            saveError = error.localizedDescription
            tactile.runEnded(succeeded: false)
        }
    }

    func performDelete(_ m: CatalogModel) async {
        actionError = nil
        isDeleting = true
        let scopeToken = store.captureScopeToken()
        defer { isDeleting = false }
        do {
            try await store.deleteModel(id: m.catalogId, version: draft.baseVersion ?? m.version)
            await store.loadChannelsBundle()
            guard store.isCurrentScopeToken(scopeToken) else { showDeleteConfirm = false; return }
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
            actionError = error.localizedDescription
            tactile.runEnded(succeeded: false)
        }
    }
}
