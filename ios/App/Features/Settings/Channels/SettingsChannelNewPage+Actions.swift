import MochyCore
import SwiftUI

extension SettingsChannelNewPage {
    func probeSignature(for target: SettingsChannelNewDraft) -> String {
        target.computedProbeSignature
    }

    func restoreDraftIfAvailable() {
        if !draft.didSeedPreset,
           let saved = router.settingsDrafts.channelNewDraft(for: route),
           saved.didSeedPreset {
            applyProgrammaticDraft(saved)
        } else {
            syncStoredDraftProbeAndChannelIfNeeded()
        }
    }

    func syncStoredDraftProbeAndChannelIfNeeded() {
        guard let stored = router.settingsDrafts.channelNewDraft(for: route),
              stored.wizardSessionId == draft.wizardSessionId else { return }
        var next = draft
        var changed = false
        if let created = stored.createdChannel, next.createdChannel != created {
            next.createdChannel = created
            changed = true
        }
        if stored.probeGeneration == next.probeGeneration {
            let probeChanged = next.probeResult != stored.probeResult
                || next.probeError != stored.probeError
                || next.probeSignature != stored.probeSignature
                || next.selectedUpstreamIDs != stored.selectedUpstreamIDs
                || next.hasCompletedProbe != stored.hasCompletedProbe
            if probeChanged {
                next.probeResult = stored.probeResult
                next.probeError = stored.probeError
                next.probeSignature = stored.probeSignature
                next.selectedUpstreamIDs = stored.selectedUpstreamIDs
                next.hasCompletedProbe = stored.hasCompletedProbe
                changed = true
                if stored.probeResult != nil || stored.probeError != nil {
                    isProbing = false
                }
            }
        }
        if changed {
            applyProgrammaticDraft(next)
        }
    }

    func syncCreatedChannelIfNeeded(_ created: AdminChannel?) {
        guard let created, draft.createdChannel != created else { return }
        var next = draft
        next.createdChannel = created
        applyProgrammaticDraft(next)
    }

    func applyProgrammaticDraft(_ next: SettingsChannelNewDraft) {
        lastProgrammaticDraft = next
        draft = next
    }

    func resetToCleanBaseline() {
        var next = SettingsChannelNewDraft()
        next.didSeedPreset = true
        if let preset {
            next.name = preset.name
            next.baseUrl = preset.baseUrl
            next.selectedFormats = Set(preset.formats)
        } else {
            next.selectedFormats = [availableFormats.first ?? "openai-chat"]
        }
        applyProgrammaticDraft(next)
        isProbing = false
        saveError = nil
    }

    func seedFromPresetIfNeeded() {
        guard !draft.didSeedPreset else { return }
        var next = draft
        next.didSeedPreset = true
        if let preset {
            next.name = preset.name
            next.baseUrl = preset.baseUrl
            next.selectedFormats = Set(preset.formats)
        } else {
            next.selectedFormats = [availableFormats.first ?? "openai-chat"]
        }
        applyProgrammaticDraft(next)
    }

    func runProbe() async {
        guard !router.settingsDrafts.isSubmitting(for: route) else { return }
        var next = draft
        next.probeError = nil
        next.probeGeneration &+= 1
        applyProgrammaticDraft(next)
        if next.didSeedPreset {
            router.settingsDrafts.setDraft(.channelNew(next), for: route, isDirty: hasUnsavedChanges)
        }
        let capturedSessionId = next.wizardSessionId
        let capturedProbeGen = next.probeGeneration
        let expectedSignature = probeSignature(for: next)
        isProbing = true
        defer {
            if draft.wizardSessionId == capturedSessionId && draft.probeGeneration == capturedProbeGen {
                isProbing = false
            }
        }
        do {
            let rawResult = try await store.probeChannel(.draft(
                baseUrl: next.baseUrl.trimmingCharacters(in: .whitespacesAndNewlines),
                formats: Array(next.selectedFormats), endpoints: preset?.endpoints ?? [:],
                apiKey: next.apiKey.trimmingCharacters(in: .whitespacesAndNewlines),
                executionMode: next.executionMode,
                machineId: next.executionMode == .machine ? next.machineId : nil
            ))
            guard !router.settingsDrafts.isSubmitting(for: route),
                  draft.wizardSessionId == capturedSessionId,
                  draft.probeGeneration == capturedProbeGen,
                  probeSignature(for: draft) == expectedSignature else { return }
            var deduped = rawResult
            var seen = Set<String>()
            deduped.models = rawResult.models.filter { seen.insert($0.id).inserted }
            let applied = router.settingsDrafts.recordProbeOutcome(
                result: deduped,
                error: nil,
                signature: expectedSignature,
                for: route,
                wizardSessionId: capturedSessionId,
                probeGeneration: capturedProbeGen,
                importedModels: store.models
            )
            guard applied, isMounted else { return }
            if let synced = router.settingsDrafts.channelNewDraft(for: route),
               synced.wizardSessionId == capturedSessionId {
                applyProgrammaticDraft(synced)
            }
            tactile.runEnded(succeeded: deduped.auth != "invalid" && deduped.error == nil)
        } catch is CancellationError {
            return
        } catch {
            guard !router.settingsDrafts.isSubmitting(for: route),
                  draft.wizardSessionId == capturedSessionId,
                  draft.probeGeneration == capturedProbeGen,
                  probeSignature(for: draft) == expectedSignature else { return }
            let applied = router.settingsDrafts.recordProbeOutcome(
                result: nil,
                error: error.localizedDescription,
                signature: nil,
                for: route,
                wizardSessionId: capturedSessionId,
                probeGeneration: capturedProbeGen,
                importedModels: store.models
            )
            guard applied, isMounted else { return }
            if let synced = router.settingsDrafts.channelNewDraft(for: route),
               synced.wizardSessionId == capturedSessionId {
                applyProgrammaticDraft(synced)
            }
            tactile.runEnded(succeeded: false)
        }
    }

    func createAndBind() async {
        let capturedSessionId = draft.wizardSessionId
        let scopeToken = store.captureScopeToken()
        saveError = nil
        isSaving = true
        var expectedRevision = router.settingsDrafts.setDraft(
            .channelNew(draft),
            for: route,
            isDirty: hasUnsavedChanges
        )
        let submitToken = router.settingsDrafts.beginSubmitting(for: route)
        defer {
            if draft.wizardSessionId == capturedSessionId {
                isSaving = false
            }
            router.settingsDrafts.endSubmitting(submitToken, for: route)
        }
        let isSessionCurrent = {
            router.settingsDrafts.channelNewDraft(for: route)?.wizardSessionId == capturedSessionId
        }
        let trimmedName = draft.name.trimmingCharacters(in: .whitespacesAndNewlines)
        let slug = preset?.id ?? trimmedName.lowercased().filter { $0.isLetter || $0.isNumber || $0 == "-" }
        let clientKey = (slug.isEmpty ? "channel" : slug) + "-" + String(UUID().uuidString.prefix(6)).lowercased()
        let capturedDraft = draft
        do {
            var activeChannel: AdminChannel
            let storedSameSession = router.settingsDrafts.channelNewDraft(for: route)
                .flatMap { $0.wizardSessionId == capturedSessionId ? $0.createdChannel : nil }
            if let reused = capturedDraft.createdChannel ?? storedSameSession {
                activeChannel = store.channels.first(where: {
                    $0.channelId == reused.channelId || $0.id == reused.id
                }) ?? reused
            } else {
                let created = try await store.createChannel(CreateChannelRequest(
                    id: clientKey, name: trimmedName, enabled: true,
                    executionMode: capturedDraft.executionMode,
                    machineId: capturedDraft.executionMode == .machine ? capturedDraft.machineId : nil,
                    inlineImages: capturedDraft.inlineImages,
                    baseUrl: capturedDraft.baseUrl.trimmingCharacters(in: .whitespacesAndNewlines),
                    apiKey: capturedDraft.apiKey.trimmingCharacters(in: .whitespacesAndNewlines),
                    supportedFormats: Array(capturedDraft.selectedFormats), endpoints: preset?.endpoints, balanceAdapter: preset?.balance
                ))
                activeChannel = created
                guard isSessionCurrent() else { return }
                expectedRevision = router.settingsDrafts.recordCreatedChannel(
                    created,
                    for: route,
                    expectedRevision: expectedRevision,
                    wizardSessionId: capturedSessionId
                )
                if isMounted && draft.wizardSessionId == capturedSessionId {
                    syncCreatedChannelIfNeeded(created)
                }
            }

            let probedModels = capturedDraft.probeResult?.models ?? []
            let probedMap = Dictionary(
                probedModels.map { ($0.id, $0) },
                uniquingKeysWith: { first, _ in first }
            )
            let alreadyBound = Set(activeChannel.bindings.map { $0.overrideApiId ?? $0.modelId })
            let remainingUpstreams = capturedDraft.selectedUpstreamIDs.sorted().filter { !alreadyBound.contains($0) }
            if !remainingUpstreams.isEmpty {
                do {
                    try await store.ensureModelsLoadedForBinding()
                } catch is CancellationError {
                    return
                } catch {
                    guard store.isCurrentScopeToken(scopeToken), isSessionCurrent() else { return }
                    if isMounted && draft.wizardSessionId == capturedSessionId {
                        saveError = "渠道已创建，加载模型目录失败，请重试绑定：\(error.localizedDescription)"
                        tactile.runEnded(succeeded: false)
                    }
                    return
                }
                guard store.isCurrentScopeToken(scopeToken), isSessionCurrent() else { return }
            }
            var currentChannelVersion = activeChannel.version
            var modelVersions = Dictionary(
                store.models.map { ($0.catalogId, $0.version) },
                uniquingKeysWith: { first, _ in first }
            )
            var failedBindings: [String] = []
            for upstream in remainingUpstreams {
                guard isSessionCurrent() else { return }
                let matchedModel = SettingsAdminStore.resolveCatalogModelForBinding(
                    suggestedMatch: probedMap[upstream]?.match,
                    upstreamId: upstream,
                    in: store.models
                )
                let matchedCatalogId = matchedModel?.catalogId ?? ""
                let target = BindingTarget(
                    channelId: activeChannel.channelId,
                    channelVersion: currentChannelVersion,
                    catalogId: matchedCatalogId.isEmpty ? nil : matchedCatalogId,
                    modelVersion: matchedCatalogId.isEmpty ? nil : (modelVersions[matchedCatalogId] ?? matchedModel?.version)
                )
                do {
                    let nextVersion = try await store.addChannelBinding(
                        providerId: activeChannel.channelId,
                        modelId: matchedCatalogId,
                        overrideApiId: upstream,
                        supportedFormats: nil,
                        target: target
                    )
                    if matchedCatalogId.isEmpty {
                        if let nextVersion {
                            currentChannelVersion = nextVersion
                        } else if let refreshed = store.channels.first(where: { $0.channelId == activeChannel.channelId }) {
                            currentChannelVersion = refreshed.version
                        }
                    } else {
                        if let nextVersion {
                            modelVersions[matchedCatalogId] = nextVersion
                        } else if let refreshedModel = store.models.first(where: { $0.catalogId == matchedCatalogId }) {
                            modelVersions[matchedCatalogId] = refreshedModel.version
                        }
                        if let refreshed = store.channels.first(where: { $0.channelId == activeChannel.channelId }) {
                            currentChannelVersion = max(currentChannelVersion, refreshed.version)
                        }
                    }
                } catch is CancellationError {
                    return
                } catch {
                    failedBindings.append("\(upstream)（\(error.localizedDescription)）")
                }
            }
            await store.loadChannelsBundle()
            guard store.isCurrentScopeToken(scopeToken), isSessionCurrent() else { return }
            if let refreshed = store.channels.first(where: { $0.channelId == activeChannel.channelId }) {
                activeChannel = refreshed
            } else {
                activeChannel.version = currentChannelVersion
            }
            guard failedBindings.isEmpty else {
                router.settingsDrafts.recordCreatedChannel(
                    activeChannel,
                    for: route,
                    expectedRevision: expectedRevision,
                    wizardSessionId: capturedSessionId
                )
                if isMounted && draft.wizardSessionId == capturedSessionId {
                    syncCreatedChannelIfNeeded(activeChannel)
                    saveError = "渠道已创建，部分模型绑定失败：\(failedBindings.joined(separator: "、"))"
                    tactile.runEnded(succeeded: false)
                }
                return
            }
            let completed = router.completeSettingsCreate(
                from: route,
                expectedRevision: expectedRevision,
                submitToken: submitToken
            )
            guard isMounted && draft.wizardSessionId == capturedSessionId else { return }
            tactile.runEnded(succeeded: true)
            if completed {
                onCreated(activeChannel)
            }
        } catch is CancellationError {
            return
        } catch {
            guard isMounted && draft.wizardSessionId == capturedSessionId else { return }
            saveError = error.localizedDescription
            tactile.runEnded(succeeded: false)
        }
    }
}
