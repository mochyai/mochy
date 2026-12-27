import MochyCore
import SwiftUI

/// Full-screen pushed page to edit a single channel model binding (`BindingSheet.vue`).
struct ChannelBindingSheet: View {
    let channel: AdminChannel
    let binding: ProviderModelBinding

    @Environment(SettingsAdminStore.self) private var store
    @Environment(AppNavigationRouter.self) private var router
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.dismiss) private var dismiss

    @State private var draft = SettingsChannelBindingDraft()
    @State private var lastProgrammaticDraft: SettingsChannelBindingDraft?
    @State private var isSaving = false
    @State private var showRemoveConfirm = false
    @State private var isMounted = false
    @State private var errorMessage: String?

    init(channel: AdminChannel, binding: ProviderModelBinding) {
        self.channel = channel
        self.binding = binding
    }

    private var bindingKey: SettingsChannelBindingKey {
        SettingsChannelBindingKey(
            channelId: channel.channelId,
            modelId: binding.modelId,
            upstreamId: binding.overrideApiId ?? binding.modelId
        )
    }

    private var effectiveIsSaving: Bool {
        isSaving || router.settingsDrafts.isSubmittingChannelBinding(for: bindingKey)
    }

    private var isDirty: Bool {
        guard draft.didHydrate else { return false }
        return draft.upstreamID != (binding.overrideApiId ?? binding.modelId)
            || draft.targetModelID != binding.modelId
            || draft.selectedFormats != Set(binding.supportedFormats)
    }

    var body: some View {
        SettingsSubPageShell(
            "编辑绑定",
            isDirty: isDirty,
            onBack: {
                if isDirty {
                    router.requestDiscardSettingsBinding(bindingKey) {
                        dismiss()
                    }
                } else {
                    router.settingsDrafts.clearChannelBindingDraft(for: bindingKey)
                    dismiss()
                }
            }
        ) {
            ZStack {
                ScrollView {
                    VStack(alignment: .leading, spacing: 20) {
                        HStack(spacing: 12) {
                            ModelAvatarView(
                                entries: [AvatarEntry(
                                    kind: .model,
                                    modelId: draft.targetModelID.isEmpty ? draft.upstreamID : draft.targetModelID,
                                    displayName: draft.upstreamID
                                )],
                                size: .hero
                            )
                            VStack(alignment: .leading, spacing: 4) {
                                Text("渠道内模型 ID").font(MochyFont.caption).foregroundStyle(tokens.ink3)
                                MochySurfaceInputWell(isFocused: false) {
                                    TextField("upstream-id", text: $draft.upstreamID)
                                        .font(MochyFont.code)
                                        .textInputAutocapitalization(.never)
                                        .autocorrectionDisabled()
                                }
                            }
                        }

                        if draft.targetModelID.isEmpty {
                            SettingsBannerView(text: "当前未关联目录模型，无法在对话中直接选用。", tone: .warn)
                        }

                        MochySettingsGroup(title: "关联目录模型") {
                            Button {
                                draft.targetModelID = ""
                            } label: {
                                HStack {
                                    Text("暂不关联").font(MochyFont.body).foregroundStyle(tokens.ink2)
                                    Spacer(minLength: 0)
                                    if draft.targetModelID.isEmpty {
                                        MochyHugeicon(.check, size: 15).foregroundStyle(tokens.accent)
                                    }
                                }
                                .padding(.horizontal, 10)
                                .frame(minHeight: 42)
                            }
                            .buttonStyle(MochyFlatRowButtonStyle(isSelected: draft.targetModelID.isEmpty, cornerRadius: 8))

                            ForEach(store.models) { model in
                                let sel = draft.targetModelID == model.id
                                Button {
                                    draft.targetModelID = model.id
                                } label: {
                                    HStack(spacing: 10) {
                                        ModelAvatarView(
                                            entries: [AvatarEntry(kind: .model, modelId: model.id, displayName: model.name)],
                                            size: .compact
                                        )
                                        Text(model.name.isEmpty ? model.id : model.name)
                                            .font(MochyFont.body)
                                            .foregroundStyle(tokens.ink)
                                        Spacer(minLength: 0)
                                        if sel { MochyHugeicon(.check, size: 15).foregroundStyle(tokens.accent) }
                                    }
                                    .padding(.horizontal, 10)
                                    .frame(minHeight: 44)
                                }
                                .buttonStyle(MochyFlatRowButtonStyle(isSelected: sel, cornerRadius: 8))
                            }
                        }

                        if channel.supportedFormats.count > 1 {
                            MochySettingsGroup(title: "接口格式覆盖（留空跟随渠道）") {
                                HStack(spacing: 6) {
                                    ForEach(channel.supportedFormats, id: \.self) { fmt in
                                        let on = draft.selectedFormats.contains(fmt)
                                        Button(fmt) {
                                            if on { draft.selectedFormats.remove(fmt) } else { draft.selectedFormats.insert(fmt) }
                                        }
                                        .font(MochyFont.codeSmall)
                                        .foregroundStyle(on ? tokens.accentInk : tokens.ink2)
                                        .padding(.horizontal, 10)
                                        .frame(minHeight: 34)
                                        .background(RoundedRectangle(cornerRadius: 6, style: .continuous).fill(on ? tokens.accentFill1 : tokens.fill1))
                                        .buttonStyle(.plain)
                                    }
                                }
                                .padding(.horizontal, 8)
                            }
                        }

                        if !isDirty, let errorMessage {
                            SettingsBannerView(text: errorMessage, tone: .danger)
                        }

                        Button("从渠道移除") {
                            tactile.modeToggle()
                            showRemoveConfirm = true
                        }
                        .buttonStyle(MochyButtonStyle(.danger, size: .lg))
                        .disabled(effectiveIsSaving)
                        .padding(.horizontal, 8)
                    }
                    .disabled(!draft.didHydrate || effectiveIsSaving)
                    .frame(maxWidth: 672, alignment: .leading)
                    .padding(.horizontal, 16)
                    .padding(.top, 4)
                    .padding(.bottom, isDirty ? 104 : 40)
                    .frame(maxWidth: .infinity)
                }
                .scrollDismissesKeyboard(.interactively)

                if isDirty {
                    VStack {
                        Spacer()
                        MochySaveBar(
                            message: errorMessage ?? "有未保存的修改",
                            isError: errorMessage != nil,
                            isSaving: effectiveIsSaving,
                            isSaveDisabled: draft.upstreamID.trimmingCharacters(in: .whitespaces).isEmpty,
                            onCancel: {
                                router.settingsDrafts.clearChannelBindingDraft(for: bindingKey)
                                hydrateCleanDraft()
                            },
                            onSave: { Task { await saveBinding() } }
                        )
                    }
                }

                if showRemoveConfirm {
                    MochyConfirmDialog(
                        title: "从渠道移除此模型？",
                        message: "移除后该渠道不再提供 \(draft.upstreamID)。",
                        confirmLabel: "移除",
                        isDestructive: true,
                        isBusy: effectiveIsSaving,
                        onCancel: { showRemoveConfirm = false },
                        onConfirm: { Task { await removeBinding() } }
                    )
                }
            }
        }
        .onAppear {
            isMounted = true
            if router.settingsDrafts.consumeBindingMutationCompleted(for: bindingKey) { dismiss(); return }
            restoreOrHydrateDraft()
        }
        .task {
            if store.models.isEmpty { await store.loadModelsBundle() }
            if !binding.modelId.isEmpty, draft.didHydrate, draft.baseModelVersion == nil {
                let resolved = SettingsAdminStore.resolveCatalogModelForBinding(
                    suggestedMatch: binding.modelId, upstreamId: "", in: store.models
                )
                syncBaseVersionsIfAdvanced(channelVersion: nil, modelVersion: resolved?.version)
            }
        }
        .onDisappear { isMounted = false }
        .onChange(of: draft) { _, newDraft in
            if lastProgrammaticDraft == newDraft { lastProgrammaticDraft = nil; return }
            lastProgrammaticDraft = nil
            guard newDraft.didHydrate else { return }
            router.settingsDrafts.setChannelBindingDraft(newDraft, for: bindingKey, isDirty: isDirty)
        }
        .onChange(of: router.settingsDrafts.channelBindingDiscardRevision(for: bindingKey)) { _, _ in hydrateCleanDraft() }
        .onChange(of: router.settingsDrafts.discardRevision) { _, _ in
            if router.settingsDrafts.channelBindingDraft(for: bindingKey) == nil && isDirty { hydrateCleanDraft() }
        }
        .onChange(of: router.settingsDrafts.channelBindingDraft(for: bindingKey)?.baseChannelVersion) { _, v in
            syncBaseVersionsIfAdvanced(channelVersion: v, modelVersion: nil)
        }
        .onChange(of: router.settingsDrafts.channelBindingDraft(for: bindingKey)?.baseModelVersion) { _, v in
            syncBaseVersionsIfAdvanced(channelVersion: nil, modelVersion: v)
        }
        .onChange(of: router.settingsDrafts.isSubmittingChannelBinding(for: bindingKey)) { was, now in
            if was && !now && router.settingsDrafts.consumeBindingMutationCompleted(for: bindingKey) { dismiss() }
        }
    }

    private func applyProgrammaticDraft(_ next: SettingsChannelBindingDraft) {
        lastProgrammaticDraft = next
        draft = next
    }

    private func syncBaseVersionsIfAdvanced(channelVersion: Int?, modelVersion: Int?) {
        guard draft.didHydrate else { return }
        var next = draft
        var changed = false
        if let channelVersion, next.baseChannelVersion.map({ channelVersion > $0 }) ?? true {
            next.baseChannelVersion = channelVersion
            changed = true
        }
        if let modelVersion, next.baseModelVersion.map({ modelVersion > $0 }) ?? true {
            next.baseModelVersion = modelVersion
            changed = true
        }
        if changed {
            applyProgrammaticDraft(next)
        }
    }

    private func advanceRefreshedVersions(affectedModelIDs: [String]) {
        // Never overwrite an active channel detail draft's baseVersion from a catalog reload;
        // channel baseVersion only advances from createChannel/updateChannel responses.
        for modelID in Set(affectedModelIDs) where !modelID.isEmpty {
            if let refreshedModel = store.models.first(where: { $0.id == modelID || $0.catalogId == modelID }) {
                router.settingsDrafts.advanceModelVersion(modelId: refreshedModel.catalogId, to: refreshedModel.version)
                if refreshedModel.id != refreshedModel.catalogId {
                    router.settingsDrafts.advanceModelVersion(modelId: refreshedModel.id, to: refreshedModel.version)
                }
            }
        }
    }

    private func restoreOrHydrateDraft() {
        guard !draft.didHydrate else { return }
        if let saved = router.settingsDrafts.channelBindingDraft(for: bindingKey), saved.didHydrate {
            applyProgrammaticDraft(saved)
        } else {
            hydrateCleanDraft()
        }
    }

    private func hydrateCleanDraft() {
        let resolvedModel = binding.modelId.isEmpty ? nil : SettingsAdminStore.resolveCatalogModelForBinding(
            suggestedMatch: binding.modelId, upstreamId: "", in: store.models
        )
        applyProgrammaticDraft(SettingsChannelBindingDraft(
            upstreamID: binding.overrideApiId ?? binding.modelId, targetModelID: binding.modelId,
            selectedFormats: Set(binding.supportedFormats),
            baseChannelVersion: channel.version, baseModelVersion: resolvedModel?.version, didHydrate: true
        ))
        errorMessage = nil
    }

    private func advanceUnlinkedChannelVersionIfMatching(sentVersion: Int, bumpedVersion: Int?) {
        guard let bumpedVersion, bumpedVersion > sentVersion else { return }
        router.settingsDrafts.advanceChannelVersion(channelId: channel.channelId, to: bumpedVersion, onlyIfMatching: sentVersion)
        if channel.id != channel.channelId {
            router.settingsDrafts.advanceChannelVersion(channelId: channel.id, to: bumpedVersion, onlyIfMatching: sentVersion)
        }
    }

    private func saveBinding() async {
        errorMessage = nil; isSaving = true
        let scopeToken = store.captureScopeToken()
        let submittedRevision = router.settingsDrafts.setChannelBindingDraft(draft, for: bindingKey, isDirty: isDirty)
        let submitToken = router.settingsDrafts.beginSubmittingChannelBinding(for: bindingKey)
        defer { isSaving = false; router.settingsDrafts.endSubmittingChannelBinding(submitToken, for: bindingKey) }
        if store.models.isEmpty && (!binding.modelId.isEmpty || !draft.targetModelID.isEmpty) {
            await store.loadModelsBundle()
            guard store.isCurrentScopeToken(scopeToken) else { return }
        }
        let oldUpstream = binding.overrideApiId ?? binding.modelId
        let newUpstream = draft.upstreamID.trimmingCharacters(in: .whitespacesAndNewlines)
        let sentChannelVersion = draft.baseChannelVersion ?? channel.version
        guard let request = SettingsAdminStore.buildReplaceBindingRequest(
            fromModelId: binding.modelId, fromUpstream: oldUpstream,
            fromBaseModelVersion: draft.baseModelVersion,
            toModelId: draft.targetModelID, toUpstream: newUpstream,
            channelVersion: sentChannelVersion,
            formats: Array(draft.selectedFormats), catalogModels: store.models
        ) else {
            guard isMounted else { return }
            errorMessage = "未找到对应的目录模型，请刷新后重试"
            return
        }
        do {
            let response = try await store.replaceChannelBinding(channel: channel.channelId, request: request)
            await store.loadChannelsBundle()
            guard store.isCurrentScopeToken(scopeToken) else { return }
            let unlinkedCandidates = [
                binding.modelId.isEmpty ? response.fromVersion : nil,
                draft.targetModelID.isEmpty ? response.toVersion : nil,
            ].compactMap { $0 }
            advanceUnlinkedChannelVersionIfMatching(sentVersion: sentChannelVersion, bumpedVersion: unlinkedCandidates.max())
            advanceRefreshedVersions(affectedModelIDs: [binding.modelId, draft.targetModelID])
            let cleared = router.settingsDrafts.clearChannelBindingDraftIfUnchanged(for: bindingKey, expectedRevision: submittedRevision)
            if cleared && !isMounted { router.settingsDrafts.markBindingMutationCompleted(for: bindingKey) }
            guard isMounted else { return }
            tactile.runEnded(succeeded: true)
            if cleared { dismiss() }
        } catch is CancellationError {
            return
        } catch {
            if case MochyAPIError.httpStatus(409, _, _) = error, store.isCurrentScopeToken(scopeToken) {
                advanceRefreshedVersions(affectedModelIDs: [binding.modelId, draft.targetModelID])
            }
            guard isMounted else { return }
            errorMessage = error.localizedDescription
        }
    }

    private func removeBinding() async {
        errorMessage = nil; isSaving = true
        let scopeToken = store.captureScopeToken()
        let submitToken = router.settingsDrafts.beginSubmittingChannelBinding(for: bindingKey)
        defer { isSaving = false; router.settingsDrafts.endSubmittingChannelBinding(submitToken, for: bindingKey) }
        if store.models.isEmpty && !binding.modelId.isEmpty {
            await store.loadModelsBundle()
            guard store.isCurrentScopeToken(scopeToken) else { showRemoveConfirm = false; return }
        }
        let sentChannelVersion = draft.baseChannelVersion ?? channel.version
        guard let resolved = SettingsAdminStore.resolveUnbindTarget(rawModelId: binding.modelId, in: store.models) else {
            showRemoveConfirm = false
            guard isMounted else { return }
            errorMessage = "未找到对应的目录模型，请刷新后重试"
            return
        }
        let catalogId = resolved.catalogId
        let modelVer = draft.baseModelVersion ?? resolved.modelVersion
        do {
            let bumpedVersion = try await store.deleteChannelBinding(
                providerId: channel.channelId, modelId: catalogId,
                overrideApiId: binding.overrideApiId ?? binding.modelId,
                target: BindingTarget(
                    channelId: channel.channelId, channelVersion: sentChannelVersion,
                    catalogId: catalogId.isEmpty ? nil : catalogId, modelVersion: modelVer
                )
            )
            await store.loadChannelsBundle()
            guard store.isCurrentScopeToken(scopeToken) else { showRemoveConfirm = false; return }
            if binding.modelId.isEmpty {
                advanceUnlinkedChannelVersionIfMatching(sentVersion: sentChannelVersion, bumpedVersion: bumpedVersion)
            }
            advanceRefreshedVersions(affectedModelIDs: [binding.modelId])
            router.settingsDrafts.clearChannelBindingDraft(for: bindingKey)
            if !isMounted { router.settingsDrafts.markBindingMutationCompleted(for: bindingKey) }
            showRemoveConfirm = false
            guard isMounted else { return }
            dismiss()
        } catch is CancellationError {
            showRemoveConfirm = false
        } catch {
            showRemoveConfirm = false
            if case MochyAPIError.httpStatus(409, _, _) = error, store.isCurrentScopeToken(scopeToken) {
                advanceRefreshedVersions(affectedModelIDs: [binding.modelId])
            }
            guard isMounted else { return }
            errorMessage = error.localizedDescription
        }
    }
}
