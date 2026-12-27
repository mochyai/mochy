import MochyCore
import os
import SwiftUI

/// Section 5 — 模型详情与新建页 (`ModelDetailPage.vue`):
/// Presets picker, key/name/description, route preview hops & provider priority,
/// context window/max output, compaction mode & sweet-spot slider, thinking levels ladder,
/// custom instructions, and delete with `MochyConfirmDialog`.
struct SettingsModelDetailPage: View {
    static let logger = Logger(subsystem: "ai.mochy.ios", category: "SettingsModelDetailPage")
    static let defaultCompactionThreshold = 160_000
    let modelId: String?
    let onSavedNew: (CatalogModel) -> Void
    let onDeleted: () -> Void

    @Environment(SettingsAdminStore.self) var store
    @Environment(AppNavigationRouter.self) var router
    @Environment(TactileEngine.self) var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.dismiss) private var dismiss

    @State var draft = SettingsModelEditDraft()
    @State var lastProgrammaticDraft: SettingsModelEditDraft?
    @State var formRevision: UInt64 = 0
    @State var routeHops: [ModelRouteHop] = []
    @State var isSaving = false
    @State var saveError: String?
    @State var actionError: String?
    @State var showDeleteConfirm = false
    @State var isDeleting = false
    @State var isMounted = false

    var isCreating: Bool { modelId == nil }
    var route: SettingsRoute {
        if let modelId { return .modelDetail(modelId: modelId) }
        return .modelNew
    }
    var existingModel: CatalogModel? {
        guard let modelId else { return nil }
        return store.models.first(where: { $0.catalogId == modelId || $0.id == modelId })
    }

    var effectiveContextWindow: Int {
        Int(draft.contextWindowText.trimmingCharacters(in: .whitespaces))
            ?? existingModel?.contextWindow
            ?? 200_000
    }

    var sweetSpotValue: Int {
        existingModel?.sweetCompactionThreshold ?? max(32_000, Int(Double(effectiveContextWindow) * 0.72))
    }

    var isDirty: Bool {
        if isCreating { return true }
        guard draft.didHydrate, let m = existingModel else { return false }
        if draft.nameInput != m.name || draft.descInput != m.description { return true }
        if draft.contextWindowText != (m.contextWindow.map(String.init) ?? "") { return true }
        if draft.maxOutputText != (m.maxOutput.map(String.init) ?? "") { return true }
        if draft.compactionMode != (m.compactionMode ?? .sweet) { return true }
        if draft.compactionMode == .custom && draft.compactionThreshold != (m.compactionThreshold ?? sweetSpotValue) {
            return true
        }
        if draft.instructions != (m.instructions ?? "") { return true }
        let baselineCustom = m.thinkingLevels != nil
        if draft.isCustomThinking != baselineCustom { return true }
        if draft.isCustomThinking && draft.thinkingLevels != (m.thinkingLevels ?? []) { return true }
        if draft.priorityEnabled != m.providerPriorityEnabled { return true }
        if draft.priorityEnabled && draft.priorityOrder != (m.providerPriority ?? []) { return true }
        return false
    }

    var hasUnsavedChanges: Bool {
        if isCreating {
            return !draft.keyInput.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                || !draft.nameInput.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                || !draft.descInput.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                || !draft.contextWindowText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                || !draft.maxOutputText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                || draft.compactionMode != .sweet
                || draft.compactionThreshold != Self.defaultCompactionThreshold
                || !draft.instructions.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                || draft.isCustomThinking
                || !draft.thinkingLevels.isEmpty
        }
        return isDirty
    }

    private var effectiveIsSaving: Bool {
        isSaving || router.settingsDrafts.isSubmitting(for: route)
    }

    private var isFormLocked: Bool {
        (!isCreating && !draft.didHydrate) || effectiveIsSaving
    }

    var body: some View {
        SettingsSubPageShell(
            isCreating ? "添加模型" : (existingModel?.name ?? "模型详情"),
            isDirty: hasUnsavedChanges,
            onBack: {
                if hasUnsavedChanges {
                    SettingsEditorActions.requestDiscardAndPop(route: route, router: router)
                } else {
                    dismiss()
                }
            }
        ) {
            ZStack {
                ScrollView {
                    VStack(alignment: .leading, spacing: 24) {
                        if isCreating && !store.modelPresets.isEmpty {
                            presetsStrip
                        }

                        identityCard

                        if !isCreating {
                            ModelRoutesSectionView(
                                priorityEnabled: $draft.priorityEnabled,
                                priorityOrder: $draft.priorityOrder,
                                routeHops: routeHops,
                                channels: store.channels,
                                onSeedPriority: seedPriorityFromChannels,
                                onFeedback: { tactile.thinkingDetent() }
                            )
                        }

                        if existingModel?.isPureImageModel != true {
                            ModelCompactionAndAdvancedSections(
                                contextWindowText: $draft.contextWindowText,
                                maxOutputText: $draft.maxOutputText,
                                compactionMode: $draft.compactionMode,
                                compactionThreshold: $draft.compactionThreshold,
                                showAdvanced: $draft.showAdvanced,
                                thinkingLevels: $draft.thinkingLevels,
                                isCustomThinking: $draft.isCustomThinking,
                                instructions: $draft.instructions,
                                effectiveContextWindow: effectiveContextWindow,
                                sweetSpotValue: sweetSpotValue,
                                officialThinkingLevels: existingModel?.officialThinkingLevels,
                                officialInstructionsTemplate: existingModel?.officialInstructionsTemplate,
                                onDetentFeedback: { tactile.thinkingDetent() },
                                onTickFeedback: { tactile.branchSwitchTick() }
                            )
                        }

                        if !isCreating {
                            if let actionError, !actionError.isEmpty {
                                SettingsBannerView(text: actionError, tone: .danger)
                            }

                            Button("删除模型") {
                                tactile.modeToggle()
                                showDeleteConfirm = true
                            }
                            .buttonStyle(MochyButtonStyle(.danger, size: .lg))
                            .padding(.horizontal, 8)
                        }
                    }
                    .disabled(isFormLocked)
                    .frame(maxWidth: 672, alignment: .leading)
                    .padding(.horizontal, 16)
                    .padding(.top, 4)
                    .padding(.bottom, 108)
                    .frame(maxWidth: .infinity)
                }
                .scrollDismissesKeyboard(.interactively)

                if isDirty {
                    VStack {
                        Spacer()
                        MochySaveBar(
                            message: saveError ?? (isCreating ? "填写模型信息后添加" : "有未保存的修改"),
                            isError: saveError != nil,
                            cancelLabel: isCreating ? "取消" : "放弃",
                            saveLabel: isCreating ? "添加" : "保存",
                            isSaving: effectiveIsSaving,
                            isSaveDisabled: draft.keyInput.trimmingCharacters(in: .whitespaces).isEmpty
                                || draft.nameInput.trimmingCharacters(in: .whitespaces).isEmpty,
                            onCancel: {
                                router.settingsDrafts.clearDraft(for: route)
                                if isCreating { dismiss() } else { hydrate(force: true) }
                            },
                            onSave: { Task { await saveModel() } }
                        )
                    }
                }

                if showDeleteConfirm, let m = existingModel {
                    MochyConfirmDialog(
                        title: "删除模型「\(m.name)」？",
                        message: "将从目录中移除此模型，各渠道的对应绑定也会解除。",
                        confirmLabel: "删除模型",
                        isDestructive: true,
                        isBusy: isDeleting,
                        onCancel: { showDeleteConfirm = false },
                        onConfirm: { Task { await performDelete(m) } }
                    )
                }
            }
        }
        .onAppear {
            isMounted = true
            restoreDraftIfAvailable()
        }
        .onDisappear { isMounted = false }
        .onChange(of: draft) { _, newDraft in
            if lastProgrammaticDraft == newDraft {
                lastProgrammaticDraft = nil
                return
            }
            lastProgrammaticDraft = nil
            formRevision &+= 1
            guard isCreating || newDraft.didHydrate else { return }
            router.settingsDrafts.setDraft(.model(newDraft), for: route, isDirty: hasUnsavedChanges)
        }
        .onChange(of: router.settingsDrafts.discardRevision(for: route)) { _, _ in
            resetAfterExternalDiscard()
        }
        .onChange(of: router.settingsDrafts.discardRevision) { _, _ in
            if router.settingsDrafts.draft(for: route) == nil && hasUnsavedChanges {
                resetAfterExternalDiscard()
            }
        }
        .onChange(of: router.settingsDrafts.modelEditDraft(for: route)?.baseVersion) { _, newVersion in
            syncBaseVersionIfAdvanced(newVersion)
        }
        .onChange(of: router.settingsDrafts.isSubmitting(for: route)) { wasSubmitting, isNowSubmitting in
            if wasSubmitting && !isNowSubmitting && !isCreating && router.settingsDrafts.draft(for: route) == nil {
                hydrate(force: true)
            }
        }
        .task {
            await loadInitialData()
        }
    }

    private var presetsStrip: some View {
        ModelPresetsStripView(presets: store.modelPresets) { preset in
            applyPreset(preset)
            tactile.branchSwitchTick()
        }
    }

    private var identityCard: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack(spacing: 12) {
                ModelAvatarView(
                    entries: [AvatarEntry(kind: .model, modelId: draft.keyInput, displayName: draft.nameInput)],
                    size: .hero
                )
                VStack(alignment: .leading, spacing: 4) {
                    Text(draft.nameInput.isEmpty ? "新模型" : draft.nameInput)
                        .font(MochyFont.heading)
                        .foregroundStyle(tokens.ink)
                        .lineLimit(1)
                    if !draft.keyInput.isEmpty {
                        Text(draft.keyInput)
                            .font(MochyFont.metaMono)
                            .foregroundStyle(tokens.ink2)
                            .padding(.horizontal, 6)
                            .padding(.vertical, 2)
                            .background(RoundedRectangle(cornerRadius: 4).fill(tokens.fill2))
                    }
                }
                Spacer(minLength: 0)
            }

            if isCreating {
                VStack(alignment: .leading, spacing: 4) {
                    Text("模型 ID（key）").font(MochyFont.caption).foregroundStyle(tokens.ink2)
                    MochySurfaceInputWell(isFocused: false) {
                        TextField("", text: $draft.keyInput, prompt: Text("例如：claude-sonnet-4-6").foregroundStyle(tokens.ink3))
                            .font(MochyFont.code)
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                    }
                }
            }

            VStack(alignment: .leading, spacing: 4) {
                Text("显示名称").font(MochyFont.caption).foregroundStyle(tokens.ink2)
                MochySurfaceInputWell(isFocused: false) {
                    TextField("", text: $draft.nameInput, prompt: Text("模型名称").foregroundStyle(tokens.ink3))
                }
            }

            VStack(alignment: .leading, spacing: 4) {
                Text("简介").font(MochyFont.caption).foregroundStyle(tokens.ink2)
                MochySurfaceInputWell(isFocused: false) {
                    TextField("", text: $draft.descInput, prompt: Text("简要说明模型特点（可选）").foregroundStyle(tokens.ink3))
                }
            }
        }
        .padding(16)
        .background(RoundedRectangle(cornerRadius: 12, style: .continuous).fill(tokens.fill1))
    }
}
