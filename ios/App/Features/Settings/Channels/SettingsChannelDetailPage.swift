import MochyCore
import SwiftUI

/// Section 4 — 渠道详情页 (`ChannelDetailPage.vue`):
/// Handles read-only official channels & full CRUD editable user channels.
struct SettingsChannelDetailPage: View {
    let channelId: String
    let isOfficial: Bool
    let onManageModels: (String) -> Void
    let onDeleted: () -> Void

    @Environment(SettingsAdminStore.self) var store
    @Environment(EnvironmentsStore.self) var environmentsStore
    @Environment(AppNavigationRouter.self) var router
    @Environment(TactileEngine.self) var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.dismiss) private var dismiss

    @State var draft = SettingsChannelEditDraft()
    @State var lastProgrammaticDraft: SettingsChannelEditDraft?
    @State var formRevision: UInt64 = 0
    @State var probeGeneration: UInt64 = 0
    @State var isProbing = false
    @State var probeBanner: (text: String, ok: Bool)?
    @State var isRefreshingBalance = false
    @State var isSaving = false
    @State var saveError: String?
    @State var actionError: String?
    @State var showDeleteConfirm = false
    @State var isDeleting = false
    @State var isMounted = false

    var route: SettingsRoute {
        isOfficial ? .channelOfficialDetail(channelId: channelId) : .channelDetail(channelId: channelId)
    }

    var channel: AdminChannel? {
        store.channels.first(where: { $0.channelId == channelId || $0.id == channelId })
    }
    var officialChannel: OfficialChannel? {
        store.officialChannels.first(where: { $0.id == channelId })
    }
    var availableFormats: [String] {
        store.requestFormats.isEmpty
            ? ["openai-chat", "openai-responses", "anthropic-messages", "gemini"]
            : store.requestFormats
    }

    var isDirty: Bool {
        guard !isOfficial, draft.didHydrate, let ch = channel else { return false }
        if draft.name != ch.name || draft.baseUrl != ch.baseUrl { return true }
        if !draft.apiKeyDraft.isEmpty || draft.clearKeyPending { return true }
        if draft.selectedFormats != Set(ch.supportedFormats) { return true }
        if draft.executionMode != ch.executionMode || draft.machineId != ch.machineId { return true }
        if draft.endpoints != ch.endpoints { return true }
        if buildRoutingOverride() != (ch.routingPolicy ?? RoutingPolicyOverride()) { return true }
        return false
    }

    var dirtyBindingKeysForChannel: [SettingsChannelBindingKey] {
        let matchedChannelID = channel?.channelId
        return router.settingsDrafts.slots.compactMap { key, slot in
            guard slot.isDirty, case .channelBinding(let bindingKey) = key else { return nil }
            guard bindingKey.channelId == channelId || bindingKey.channelId == matchedChannelID else { return nil }
            return bindingKey
        }
    }

    var hasUnsavedChannelOrBindingChanges: Bool {
        isDirty || !dirtyBindingKeysForChannel.isEmpty
    }

    private var editingBindingKeyBinding: Binding<SettingsChannelBindingKey?> {
        Binding(
            get: { draft.editingBindingKey },
            set: { next in
                guard draft.editingBindingKey != next else { return }
                draft.editingBindingKey = next
            }
        )
    }

    private var effectiveIsSaving: Bool {
        isSaving || router.settingsDrafts.isSubmitting(for: route)
    }

    private var isFormLocked: Bool {
        (!isOfficial && !draft.didHydrate) || effectiveIsSaving
    }

    var body: some View {
        SettingsSubPageShell(
            channel?.name ?? officialChannel?.name ?? "渠道详情",
            isDirty: hasUnsavedChannelOrBindingChanges,
            onBack: { handleBackNavigation(dismiss: dismiss) }
        ) {
            ZStack {
                ScrollView {
                    VStack(alignment: .leading, spacing: 24) {
                        if isOfficial, let official = officialChannel {
                            OfficialChannelDetailView(official: official)
                        } else if let ch = channel {
                            editableChannelBody(ch)
                                .disabled(isFormLocked)
                        } else {
                            Text("未找到该渠道")
                                .font(MochyFont.body)
                                .foregroundStyle(tokens.ink2)
                                .padding(24)
                        }
                    }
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
                            message: saveError ?? "有未保存的修改",
                            isError: saveError != nil,
                            isSaving: effectiveIsSaving,
                            isSaveDisabled: draft.name.trimmingCharacters(in: .whitespaces).isEmpty
                                || draft.baseUrl.trimmingCharacters(in: .whitespaces).isEmpty
                                || draft.selectedFormats.isEmpty,
                            onCancel: {
                                router.settingsDrafts.clearDraft(for: route)
                                hydrateFromChannel(force: true)
                            },
                            onSave: { Task { await saveChanges() } }
                        )
                    }
                }

                if showDeleteConfirm, let ch = channel {
                    MochyConfirmDialog(
                        title: "删除渠道「\(ch.name)」？",
                        message: "将移除此渠道及其 API Key 和模型绑定，无法恢复。",
                        confirmLabel: "删除渠道",
                        isDestructive: true,
                        isBusy: isDeleting,
                        onCancel: { showDeleteConfirm = false },
                        onConfirm: { Task { await performDelete(ch) } }
                    )
                }
            }
        }
        .onAppear {
            isMounted = true
            restoreDraftIfAvailable()
            syncCleanChannelVersionIfNeeded(channel?.version)
        }
        .onDisappear { isMounted = false }
        .onChange(of: draft) { oldDraft, newDraft in
            if lastProgrammaticDraft == newDraft {
                lastProgrammaticDraft = nil
                return
            }
            lastProgrammaticDraft = nil
            formRevision &+= 1
            if oldDraft.didHydrate && newDraft.didHydrate
                && SettingsAdminStore.detailProbeSignature(for: oldDraft)
                    != SettingsAdminStore.detailProbeSignature(for: newDraft) {
                invalidateDetailProbeState()
            }
            guard !isOfficial, newDraft.didHydrate else { return }
            router.settingsDrafts.setDraft(.channelDetail(newDraft), for: route, isDirty: isDirty)
        }
        .onChange(of: router.settingsDrafts.discardRevision(for: route)) { _, _ in
            guard !isOfficial else { return }
            hydrateFromChannel(force: true)
        }
        .onChange(of: router.settingsDrafts.discardRevision) { _, _ in
            guard !isOfficial, router.settingsDrafts.draft(for: route) == nil && isDirty else { return }
            hydrateFromChannel(force: true)
        }
        .onChange(of: router.settingsDrafts.channelEditDraft(for: route)?.baseVersion) { _, newVersion in
            guard !isOfficial else { return }
            syncBaseVersionIfAdvanced(newVersion)
        }
        .onChange(of: channel?.version) { _, newVersion in
            syncCleanChannelVersionIfNeeded(newVersion)
        }
        .onChange(of: router.settingsDrafts.isSubmitting(for: route)) { wasSubmitting, isNowSubmitting in
            if wasSubmitting && !isNowSubmitting && !isOfficial && router.settingsDrafts.draft(for: route) == nil {
                hydrateFromChannel(force: true)
            }
        }
        .task {
            restoreDraftIfAvailable()
            let revisionBeforeLoad = formRevision
            if store.channels.isEmpty && store.officialChannels.isEmpty {
                await store.loadChannelsBundle()
            }
            if environmentsStore.computers.isEmpty {
                await environmentsStore.loadMachinesAndDefault()
            }
            guard !draft.didHydrate, formRevision == revisionBeforeLoad else { return }
            hydrateFromChannel(force: false)
        }
        .navigationDestination(item: editingBindingKeyBinding) { key in
            if let ch = channel, let binding = resolveBinding(for: key, in: ch) {
                ChannelBindingSheet(channel: ch, binding: binding)
            } else {
                Color.clear
                    .task {
                        if draft.editingBindingKey == key {
                            draft.editingBindingKey = nil
                        }
                    }
            }
        }
    }

    private func editableChannelBody(_ ch: AdminChannel) -> some View {
        VStack(alignment: .leading, spacing: 24) {
            HStack(spacing: 12) {
                ChannelAvatarView(name: ch.name, baseURL: ch.baseUrl, presetId: ch.presetId, isOfficial: false, size: 48)
                VStack(alignment: .leading, spacing: 3) {
                    Text(ch.name).font(MochyFont.heading).foregroundStyle(tokens.ink).lineLimit(1)
                    Text(ch.enabled ? "已启用 · \(ch.bindings.count) 个模型" : "未启用")
                        .font(MochyFont.caption)
                        .foregroundStyle(ch.enabled ? tokens.okInk : tokens.ink2)
                }
                Spacer(minLength: 8)
                MochySwitchView(
                    isOn: Binding(
                        get: { ch.enabled },
                        set: { next in
                            tactile.modeToggle()
                            Task { await updateChannelToggle(ch, enabled: next) }
                        }
                    )
                )
            }
            .padding(14)
            .background(RoundedRectangle(cornerRadius: 12, style: .continuous).fill(tokens.fill1))

            if let actionError, !actionError.isEmpty {
                SettingsBannerView(text: actionError, tone: .danger)
            }

            ChannelDetailModelsGroupView(
                channel: ch,
                balance: store.balancesByChannelId[ch.channelId],
                isProbing: isProbing,
                isRefreshingBalance: isRefreshingBalance,
                probeBanner: probeBanner,
                onProbe: { Task { await probeSaved(ch) } },
                onRefreshBalance: { Task { await refreshBalance(ch) } },
                onManageModels: {
                    tactile.branchSwitchTick()
                    onManageModels(ch.channelId)
                },
                onEditBinding: { binding in
                    draft.editingBindingKey = SettingsChannelBindingKey(
                        channelId: ch.channelId,
                        modelId: binding.modelId,
                        upstreamId: binding.overrideApiId ?? binding.modelId
                    )
                }
            )

            ChannelConnectionFormView(
                hasSavedApiKey: ch.hasApiKey,
                availableFormats: availableFormats,
                computers: environmentsStore.computers,
                name: $draft.name,
                baseUrl: $draft.baseUrl,
                apiKeyDraft: $draft.apiKeyDraft,
                clearKeyPending: $draft.clearKeyPending,
                selectedFormats: $draft.selectedFormats,
                endpoints: $draft.endpoints,
                executionMode: $draft.executionMode,
                machineId: $draft.machineId,
                routingStickyText: $draft.routingStickyText,
                routingSlowText: $draft.routingSlowText,
                routingTimeoutText: $draft.routingTimeoutText,
                routingSlowAutoOverride: $draft.routingSlowAutoOverride,
                showEndpointsSection: $draft.showEndpointsSection,
                showRoutingSection: $draft.showRoutingSection,
                onFeedback: { tactile.branchSwitchTick() }
            )

            MochySettingsGroup(title: "兼容") {
                SettingsDisplaySwitchRow(
                    title: "图片内联发送",
                    subtitle: "将图片转为 base64 内联发送，兼容不支持外链图片的中转。",
                    isOn: Binding(
                        get: { ch.inlineImages },
                        set: { next in
                            tactile.modeToggle()
                            Task { await updateChannelToggle(ch, inlineImages: next) }
                        }
                    )
                )
            }

            Button("删除渠道") {
                tactile.modeToggle()
                showDeleteConfirm = true
            }
            .buttonStyle(MochyButtonStyle(.danger, size: .lg))
            .padding(.horizontal, 8)
        }
    }
}

extension ProviderModelBinding: @retroactive Identifiable {
    public var id: String { "\(modelId)|\(overrideApiId ?? "")" }
}
