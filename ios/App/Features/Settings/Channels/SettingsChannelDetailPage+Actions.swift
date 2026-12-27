import MochyCore
import SwiftUI

extension SettingsChannelDetailPage {
    func restoreDraftIfAvailable() {
        guard !isOfficial, !draft.didHydrate,
              let saved = router.settingsDrafts.channelEditDraft(for: route),
              saved.didHydrate else { return }
        applyProgrammaticDraft(saved)
    }

    func applyProgrammaticDraft(_ next: SettingsChannelEditDraft) {
        lastProgrammaticDraft = next
        draft = next
    }

    func syncBaseVersionIfAdvanced(_ version: Int?) {
        guard !isOfficial, draft.didHydrate, let version else { return }
        guard draft.baseVersion.map({ version > $0 }) ?? true else { return }
        var next = draft
        next.baseVersion = version
        applyProgrammaticDraft(next)
    }

    func syncCleanChannelVersionIfNeeded(_ version: Int?) {
        guard !isOfficial, draft.didHydrate, !isDirty, let version else { return }
        guard draft.baseVersion.map({ version > $0 }) ?? true else { return }
        var next = draft
        next.baseVersion = version
        applyProgrammaticDraft(next)
        if router.settingsDrafts.channelEditDraft(for: route) != nil,
           !router.settingsDrafts.isDirty(for: route) {
            router.settingsDrafts.setDraft(.channelDetail(next), for: route, isDirty: false)
        }
    }

    func advanceChannelVersions(for ch: AdminChannel, to version: Int) {
        router.settingsDrafts.advanceChannelVersion(channelId: ch.channelId, to: version)
        if ch.id != ch.channelId {
            router.settingsDrafts.advanceChannelVersion(channelId: ch.id, to: version)
        }
        if channelId != ch.channelId && channelId != ch.id {
            router.settingsDrafts.advanceChannelVersion(channelId: channelId, to: version)
        }
    }

    func resolveBinding(for key: SettingsChannelBindingKey, in ch: AdminChannel) -> ProviderModelBinding? {
        ch.bindings.first { binding in
            binding.modelId == key.modelId
                && (binding.overrideApiId ?? binding.modelId) == key.upstreamId
        }
    }

    func handleBackNavigation(dismiss: DismissAction) {
        let dirtyBindings = dirtyBindingKeysForChannel
        guard isDirty || !dirtyBindings.isEmpty else {
            dismiss()
            return
        }
        let currentRoute = route
        let clearAndPop: () -> Void = { [weak router] in
            guard let router else { return }
            for key in dirtyBindings {
                router.settingsDrafts.clearChannelBindingDraft(for: key)
            }
            if router.settingsPath.last == currentRoute {
                router.settingsPath.removeLast()
            }
        }
        if isDirty {
            router.requestDiscardSettingsRoute(currentRoute, onDiscarded: clearAndPop)
        } else if let firstBinding = dirtyBindings.first {
            router.requestDiscardSettingsBinding(firstBinding, onDiscarded: clearAndPop)
        }
    }

    func hydrateFromChannel(force: Bool) {
        guard !isOfficial, let ch = channel, force || !draft.didHydrate else { return }
        let rp = ch.routingPolicy
        let next = SettingsChannelEditDraft(
            name: ch.name,
            baseUrl: ch.baseUrl,
            apiKeyDraft: "",
            clearKeyPending: false,
            selectedFormats: Set(ch.supportedFormats),
            endpoints: ch.endpoints,
            executionMode: ch.executionMode,
            machineId: ch.machineId,
            routingStickyText: rp?.stickyTtlSec.map(String.init) ?? "",
            routingSlowText: rp?.slowTtftSec.map(String.init) ?? "",
            routingTimeoutText: rp?.firstFrameTimeoutSec.map(String.init) ?? "",
            routingSlowAutoOverride: rp?.slowTtftAuto.map { $0 ? 2 : 1 } ?? 0,
            showRoutingSection: draft.showRoutingSection,
            showEndpointsSection: draft.showEndpointsSection,
            didHydrate: true,
            baseVersion: ch.version
        )
        applyProgrammaticDraft(next)
        invalidateDetailProbeState()
        saveError = nil
        actionError = nil
    }

    func invalidateDetailProbeState() {
        probeGeneration &+= 1
        isProbing = false
        probeBanner = nil
    }

    func buildRoutingOverride() -> RoutingPolicyOverride {
        RoutingPolicyOverride(
            stickyTtlSec: Int(draft.routingStickyText.trimmingCharacters(in: .whitespaces)),
            slowTtftSec: Int(draft.routingSlowText.trimmingCharacters(in: .whitespaces)),
            slowTtftAuto: draft.routingSlowAutoOverride == 0 ? nil : (draft.routingSlowAutoOverride == 2),
            firstFrameTimeoutSec: Int(draft.routingTimeoutText.trimmingCharacters(in: .whitespaces))
        )
    }

    func updateChannelToggle(_ ch: AdminChannel, enabled: Bool? = nil, inlineImages: Bool? = nil) async {
        actionError = nil
        do {
            let updated = try await store.updateChannel(
                id: ch.channelId,
                UpdateChannelRequest(
                    version: draft.baseVersion ?? ch.version,
                    enabled: enabled,
                    inlineImages: inlineImages
                )
            )
            advanceChannelVersions(for: ch, to: updated.version)
            if isMounted {
                syncBaseVersionIfAdvanced(updated.version)
            }
        } catch is CancellationError {
            return
        } catch {
            guard isMounted else { return }
            actionError = error.localizedDescription
            tactile.runEnded(succeeded: false)
        }
    }

    func saveChanges() async {
        guard let ch = channel else { return }
        saveError = nil
        isSaving = true
        let savedRevision = formRevision
        let submittedRevision = router.settingsDrafts.setDraft(
            .channelDetail(draft),
            for: route,
            isDirty: isDirty
        )
        let submitToken = router.settingsDrafts.beginSubmitting(for: route)
        defer {
            isSaving = false
            router.settingsDrafts.endSubmitting(submitToken, for: route)
        }
        let apiKeyPatch: String? = draft.clearKeyPending
            ? ""
            : (draft.apiKeyDraft.isEmpty ? nil : draft.apiKeyDraft.trimmingCharacters(in: .whitespacesAndNewlines))
        let rp = buildRoutingOverride()
        let baseVersion = draft.baseVersion ?? ch.version
        do {
            let updated = try await store.updateChannel(
                id: ch.channelId,
                UpdateChannelRequest(
                    version: baseVersion,
                    name: draft.name.trimmingCharacters(in: .whitespacesAndNewlines),
                    executionMode: draft.executionMode,
                    machineId: draft.executionMode == .machine ? draft.machineId : "",
                    baseUrl: draft.baseUrl.trimmingCharacters(in: .whitespacesAndNewlines),
                    apiKey: apiKeyPatch,
                    supportedFormats: Array(draft.selectedFormats),
                    endpoints: draft.endpoints,
                    routingPolicy: rp.isEmpty ? nil : rp
                )
            )
            advanceChannelVersions(for: ch, to: updated.version)
            let cleared = router.settingsDrafts.clearDraftIfUnchanged(
                for: route,
                expectedRevision: submittedRevision
            )
            guard isMounted else { return }
            if cleared && formRevision == savedRevision {
                hydrateFromChannel(force: true)
            } else {
                syncBaseVersionIfAdvanced(updated.version)
            }
            tactile.runEnded(succeeded: true)
        } catch is CancellationError {
            return
        } catch {
            guard isMounted else { return }
            saveError = error.localizedDescription
            tactile.runEnded(succeeded: false)
        }
    }

    func probeSaved(_ ch: AdminChannel) async {
        probeGeneration &+= 1
        let capturedGen = probeGeneration
        let capturedSignature = SettingsAdminStore.detailProbeSignature(for: draft)
        let target = SettingsAdminStore.resolveDetailProbeTarget(channel: ch, draft: draft)
        isProbing = true
        probeBanner = nil
        defer {
            if probeGeneration == capturedGen { isProbing = false }
        }
        do {
            let res = try await store.probeChannel(target)
            guard isMounted,
                  probeGeneration == capturedGen,
                  SettingsAdminStore.detailProbeSignature(for: draft) == capturedSignature else { return }
            let ok = res.auth != "invalid" && res.error == nil
            probeBanner = (
                ok ? "探测成功，发现 \(res.models.count) 个模型" : "探测失败（\(res.error?.kind ?? res.auth)）",
                ok
            )
            tactile.runEnded(succeeded: ok)
        } catch is CancellationError {
            return
        } catch {
            guard isMounted,
                  probeGeneration == capturedGen,
                  SettingsAdminStore.detailProbeSignature(for: draft) == capturedSignature else { return }
            probeBanner = (error.localizedDescription, false)
            tactile.runEnded(succeeded: false)
        }
    }

    func refreshBalance(_ ch: AdminChannel) async {
        isRefreshingBalance = true
        actionError = nil
        defer { isRefreshingBalance = false }
        do {
            try await store.refreshChannelBalance(channelId: ch.channelId)
            tactile.branchSwitchTick()
        } catch is CancellationError {
            return
        } catch {
            actionError = error.localizedDescription
            tactile.runEnded(succeeded: false)
        }
    }

    func performDelete(_ ch: AdminChannel) async {
        isDeleting = true
        defer { isDeleting = false }
        do {
            try await store.deleteChannel(id: ch.channelId, version: draft.baseVersion ?? ch.version)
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
            actionError = error.localizedDescription
            saveError = error.localizedDescription
        }
    }
}
