import MochyCore
import SwiftUI

/// Section 4 — 2-step new channel creation (`ChannelNewPage.vue`):
/// Step 1 (填写连接 + 探测) <-> Step 2 (选择模型) with sticky `MochySaveBar`.
struct SettingsChannelNewPage: View {
    let presetId: String?
    let onCreated: (AdminChannel) -> Void

    @Environment(SettingsAdminStore.self) var store
    @Environment(EnvironmentsStore.self) var environmentsStore
    @Environment(AppNavigationRouter.self) var router
    @Environment(TactileEngine.self) var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.dismiss) private var dismiss

    @State var draft = SettingsChannelNewDraft()
    @State var lastProgrammaticDraft: SettingsChannelNewDraft?
    @State var formRevision: UInt64 = 0
    @State var isProbing = false
    @State var isSaving = false
    @State var saveError: String?
    @State var isMounted = false
    @FocusState private var isApiKeyFocused: Bool

    var route: SettingsRoute { .channelNew(presetId: presetId) }

    var preset: ChannelPreset? {
        guard let presetId else { return nil }
        return store.channelPresets.first(where: { $0.id == presetId })
    }

    var availableFormats: [String] {
        store.requestFormats.isEmpty
            ? ["openai-chat", "openai-responses", "anthropic-messages", "gemini"]
            : store.requestFormats
    }

    var hasUnsavedChanges: Bool {
        guard draft.didSeedPreset else { return false }
        let baseName = preset?.name ?? ""
        let baseURL = preset?.baseUrl ?? ""
        let baseFormats: Set<String> = preset.map { Set($0.formats) } ?? [availableFormats.first ?? "openai-chat"]
        return !draft.apiKey.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            || draft.name != baseName
            || draft.baseUrl != baseURL
            || draft.selectedFormats != baseFormats
            || draft.executionMode != .server
            || !draft.machineId.isEmpty
            || draft.inlineImages
            || !draft.selectedUpstreamIDs.isEmpty
            || draft.createdChannel != nil
    }

    private var effectiveCreatedChannel: AdminChannel? {
        if let local = draft.createdChannel { return local }
        guard let stored = router.settingsDrafts.channelNewDraft(for: route),
              stored.wizardSessionId == draft.wizardSessionId else { return nil }
        return stored.createdChannel
    }

    private var isConnectionLocked: Bool {
        effectiveCreatedChannel != nil
    }

    private var canSubmit: Bool {
        if effectiveCreatedChannel != nil { return true }
        let baseValid = !draft.name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            && !draft.baseUrl.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            && !draft.selectedFormats.isEmpty
        return preset == nil
            ? baseValid
            : (baseValid && !draft.apiKey.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
    }

    private var effectiveIsSaving: Bool {
        isSaving || router.settingsDrafts.isSubmitting(for: route)
    }

    private var isFormLocked: Bool {
        !draft.didSeedPreset || effectiveIsSaving
    }

    var body: some View {
        SettingsSubPageShell(
            preset?.name ?? "添加自定义渠道",
            isDirty: hasUnsavedChanges,
            onBack: {
                if hasUnsavedChanges {
                    SettingsEditorActions.requestDiscardAndPop(route: route, router: router)
                } else {
                    dismiss()
                }
            }
        ) {
            VStack(spacing: 0) {
                stepBar
                    .padding(.horizontal, 16)
                    .padding(.vertical, 8)
                    .disabled(isFormLocked)
                    .opacity(effectiveIsSaving ? 0.5 : 1)

                ScrollView {
                    VStack(alignment: .leading, spacing: 20) {
                        if draft.step == 1 {
                            connectionStep
                        } else {
                            modelsStep
                        }
                    }
                    .disabled(isFormLocked)
                    .frame(maxWidth: 672, alignment: .leading)
                    .padding(.horizontal, 16)
                    .padding(.top, 4)
                    .padding(.bottom, 100)
                    .frame(maxWidth: .infinity)
                }
                .scrollDismissesKeyboard(.interactively)
            }
            .overlay(alignment: .bottom) {
                MochySaveBar(
                    message: saveError ?? saveBarHint,
                    isError: saveError != nil,
                    cancelLabel: "取消",
                    saveLabel: effectiveCreatedChannel != nil
                        ? "重试绑定"
                        : ((preset == nil && draft.step == 1) ? "下一步" : "添加"),
                    isSaving: effectiveIsSaving,
                    isSaveDisabled: !canSubmit,
                    onCancel: {
                        router.settingsDrafts.clearDraft(for: route)
                        dismiss()
                    },
                    onSave: {
                        if effectiveCreatedChannel == nil && preset == nil && draft.step == 1 {
                            draft.step = 2
                            if draft.probeResult == nil { Task { await runProbe() } }
                        } else {
                            Task { await createAndBind() }
                        }
                    }
                )
            }
        }
        .onAppear {
            isMounted = true
            restoreDraftIfAvailable()
        }
        .onDisappear { isMounted = false }
        .onChange(of: draft) { oldDraft, newDraft in
            if lastProgrammaticDraft == newDraft {
                lastProgrammaticDraft = nil
                return
            }
            lastProgrammaticDraft = nil
            formRevision &+= 1
            guard newDraft.didSeedPreset else { return }
            var working = newDraft
            if working.applyConnectionEdit(from: oldDraft, isProbing: &isProbing) {
                applyProgrammaticDraft(working)
            }
            router.settingsDrafts.setDraft(.channelNew(working), for: route, isDirty: hasUnsavedChanges)
        }
        .onChange(of: router.settingsDrafts.channelNewDraft(for: route)?.createdChannel) { _, newCreated in
            if router.settingsDrafts.channelNewDraft(for: route)?.wizardSessionId == draft.wizardSessionId {
                syncCreatedChannelIfNeeded(newCreated)
            }
        }
        .onChange(of: router.settingsDrafts.revision(for: route)) { _, _ in
            syncStoredDraftProbeAndChannelIfNeeded()
        }
        .onChange(of: router.settingsDrafts.discardRevision(for: route)) { _, _ in
            resetToCleanBaseline()
        }
        .onChange(of: router.settingsDrafts.discardRevision) { _, _ in
            if router.settingsDrafts.draft(for: route) == nil && hasUnsavedChanges {
                resetToCleanBaseline()
            }
        }
        .task {
            restoreDraftIfAvailable()
            let revisionBeforeLoad = formRevision
            if presetId != nil && store.channelPresets.isEmpty {
                await store.loadChannelsBundle()
            }
            if !draft.didSeedPreset, formRevision == revisionBeforeLoad {
                seedFromPresetIfNeeded()
            }
            if store.models.isEmpty { await store.loadModelsBundle() }
            if environmentsStore.computers.isEmpty { await environmentsStore.loadMachinesAndDefault() }
        }
    }

    private var stepBar: some View {
        HStack(spacing: 10) {
            stepChip(number: 1, label: "填写连接")
            Rectangle().fill(tokens.line).frame(width: 24, height: 1)
            stepChip(number: 2, label: "选择模型")
            Spacer(minLength: 0)
        }
        .frame(maxWidth: 672)
    }

    private func stepChip(number: Int, label: String) -> some View {
        let active = draft.step == number
        return Button {
            guard !isFormLocked else { return }
            draft.step = number
            tactile.branchSwitchTick()
        } label: {
            HStack(spacing: 6) {
                Text("\(number)")
                    .font(MochyFont.metaMedium)
                    .foregroundStyle(active ? tokens.onAccent : tokens.ink2)
                    .frame(width: 20, height: 20)
                    .background(Circle().fill(active ? tokens.accent : tokens.fill2))
                Text(label)
                    .font(active ? MochyFont.bodyMedium : MochyFont.body)
                    .foregroundStyle(active ? tokens.ink : tokens.ink2)
            }
        }
        .buttonStyle(.plain)
    }

    private var connectionStep: some View {
        VStack(alignment: .leading, spacing: 20) {
            if let preset {
                HStack(spacing: 12) {
                    ChannelAvatarView(name: preset.name, baseURL: preset.baseUrl, presetId: preset.id, isOfficial: false, size: 48)
                    VStack(alignment: .leading, spacing: 2) {
                        Text(preset.name).font(MochyFont.heading).foregroundStyle(tokens.ink)
                        Text(preset.baseUrl).font(MochyFont.metaMono).foregroundStyle(tokens.ink3).lineLimit(1)
                    }
                    Spacer(minLength: 0)
                }
                .padding(14)
                .background(RoundedRectangle(cornerRadius: 12, style: .continuous).fill(tokens.fill1))
            }

            if isConnectionLocked {
                SettingsBannerView(
                    text: "渠道已创建，连接配置已锁定；可在「选择模型」中调整后点击重试绑定。",
                    tone: .warn
                )
            }

            MochySettingsGroup(title: "API Key") {
                HStack(spacing: 8) {
                    MochySurfaceInputWell(isFocused: isApiKeyFocused) {
                        Group {
                            if draft.showKey {
                                TextField("", text: $draft.apiKey, prompt: Text("粘贴 API Key").foregroundStyle(tokens.ink3))
                            } else {
                                SecureField("", text: $draft.apiKey, prompt: Text("粘贴 API Key").foregroundStyle(tokens.ink3))
                            }
                        }
                        .font(MochyFont.code)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                        .focused($isApiKeyFocused)
                        .disabled(isConnectionLocked)
                    }
                    .opacity(isConnectionLocked ? 0.6 : 1)

                    Button {
                        draft.showKey.toggle()
                    } label: {
                        MochyHugeicon(draft.showKey ? .eyeOff : .eye, size: 16)
                            .foregroundStyle(tokens.ink2)
                            .frame(width: 40, height: 40)
                    }
                    .buttonStyle(.plain)
                }
                .padding(.horizontal, 8)
            }

            HStack(spacing: 10) {
                Button {
                    Task { await runProbe() }
                } label: {
                    HStack(spacing: 6) {
                        if isProbing { ProgressView().controlSize(.small) }
                        else { MochyHugeicon(.zap, size: 14) }
                        Text(isProbing ? "探测中…" : "测试连接并读取模型")
                    }
                }
                .buttonStyle(MochyButtonStyle(.quiet, size: .md))
                .disabled(isProbing || isConnectionLocked || draft.baseUrl.trimmingCharacters(in: .whitespaces).isEmpty)

                if preset != nil {
                    Spacer(minLength: 0)
                    Button(draft.showAdvancedConnection ? "收起连接配置" : "查看或修改地址") {
                        withAnimation(MochyMotion.layout) { draft.showAdvancedConnection.toggle() }
                    }
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(tokens.accentInk)
                    .buttonStyle(.plain)
                }
            }
            .padding(.horizontal, 8)

            if let probeError = draft.probeError {
                SettingsBannerView(text: probeError, tone: .danger)
            } else if let result = draft.probeResult {
                probeSummaryBanner(result)
            }

            if preset == nil || draft.showAdvancedConnection {
                ChannelNewConnectionFormView(
                    name: $draft.name,
                    baseUrl: $draft.baseUrl,
                    selectedFormats: $draft.selectedFormats,
                    executionMode: $draft.executionMode,
                    machineId: $draft.machineId,
                    inlineImages: $draft.inlineImages,
                    availableFormats: availableFormats,
                    computers: environmentsStore.computers,
                    onFeedback: { tactile.branchSwitchTick() }
                )
                .disabled(isConnectionLocked)
                .opacity(isConnectionLocked ? 0.6 : 1)
            }
        }
    }

    private var modelsStep: some View {
        ChannelNewModelsStepView(
            probeResult: draft.probeResult,
            catalogModels: store.models,
            selectedUpstreamIDs: $draft.selectedUpstreamIDs,
            onToggleFeedback: { tactile.modeToggle() }
        )
    }

    private func probeSummaryBanner(_ result: ChannelProbeResult) -> some View {
        let isOK = result.auth == "ok" || result.auth == "valid" || result.error == nil
        let text: String
        if result.auth == "invalid" {
            text = "API Key 验证被拒，请检查 Key 是否正确。"
        } else if !result.models.isEmpty {
            text = "连接成功，读取到 \(result.models.count) 个模型（已自动勾选 \(draft.selectedUpstreamIDs.count) 个）。"
        } else {
            text = isOK ? "连接验证通过，暂未返回模型列表。" : "探测失败，请检查地址与网络。"
        }
        return SettingsBannerView(text: text, tone: isOK ? .ok : .warn)
    }

    private var saveBarHint: String {
        if preset != nil && draft.apiKey.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            return "粘贴 API Key 后可添加"
        }
        if draft.baseUrl.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            return "填写 Base URL 后继续"
        }
        return draft.selectedUpstreamIDs.isEmpty ? "准备添加渠道" : "将同时关联 \(draft.selectedUpstreamIDs.count) 个模型"
    }
}
