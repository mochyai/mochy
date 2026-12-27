import MochyCore
import SwiftUI

/// Section 6 — Agent 新建与详情页 (`AgentDetailPage.vue`).
struct SettingsAgentDetailPage: View {
    let agentId: String?
    let onSavedNew: (ManagedAgent) -> Void
    let onDeleted: () -> Void

    @Environment(SettingsAdminStore.self) var store
    @Environment(CapabilitiesStore.self) var capabilitiesStore
    @Environment(PreferencesStore.self) var preferencesStore
    @Environment(AppNavigationRouter.self) var router
    @Environment(TactileEngine.self) var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.dismiss) private var dismiss

    @State var draft = SettingsAgentEditDraft()
    @State var lastProgrammaticDraft: SettingsAgentEditDraft?
    @State var formRevision: UInt64 = 0
    @State private var activePicker: PickerTarget?
    @State var isSaving = false
    @State var saveError: String?
    @State var actionError: String?
    @State var showDeleteConfirm = false
    @State var isDeleting = false
    @State var isMounted = false

    private enum PickerTarget: String, Identifiable {
        case model, imageModel
        var id: String { rawValue }
    }

    struct DefaultNewAgentBaseline {
        let modelID: String
        let imageModelID: String
        let thinking: String
        let systemPrompt: String
        let tools: Set<String>
        let skills: Set<String>
    }

    var isCreating: Bool { agentId == nil }
    var route: SettingsRoute {
        if let agentId { return .agentDetail(agentId: agentId) }
        return .agentNew
    }
    var existing: ManagedAgent? {
        guard let agentId else { return nil }
        return store.agents.first(where: { $0.id == agentId })
    }

    var defaultNewAgentBaseline: DefaultNewAgentBaseline {
        let def = store.defaultAgentConfig
        let defaultModel = def?.model.isEmpty == false
            ? (def?.model ?? "")
            : (store.models.first(where: { $0.available && $0.outputsText })?.id ?? store.models.first?.id ?? "")
        return DefaultNewAgentBaseline(
            modelID: defaultModel,
            imageModelID: def?.imageModel ?? "",
            thinking: def?.thinking ?? "",
            systemPrompt: def?.systemPrompt ?? "",
            tools: Set(def?.tools ?? store.toolGroups),
            skills: Set(def?.skills ?? [])
        )
    }

    private var selectedModelObj: CatalogModel? {
        store.models.first(where: { $0.id == draft.modelID })
    }

    private var availableThinkingLevels: [String] {
        selectedModelObj?.thinkingLevels ?? selectedModelObj?.officialThinkingLevels ?? []
    }

    private var isMemoryVeiled: Bool {
        draft.mode == .chat || !capabilitiesStore.memory || !preferencesStore.memoryEnabled
    }

    private var isEnvVeiled: Bool {
        draft.mode == .chat || capabilitiesStore.sandboxes.isEmpty
    }

    var isDirty: Bool {
        if isCreating { return true }
        guard draft.didHydrate, let a = existing else { return false }
        return draft.mode != a.mode
            || draft.name != a.name
            || draft.descriptionText != a.description
            || draft.modelID != a.model
            || draft.imageModelID != (a.imageModel ?? "")
            || draft.thinking != (a.thinking ?? "")
            || draft.systemPrompt != a.systemPrompt
            || draft.selectedTools != Set(a.tools)
            || draft.selectedSkills != Set(a.skills)
            || draft.selectedMemorySections != Set(a.memorySections)
            || draft.lockEnv != (a.envPolicy == .isolated)
    }

    var hasUnsavedChanges: Bool {
        if isCreating {
            guard draft.didHydrate else { return false }
            let base = defaultNewAgentBaseline
            return !draft.name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                || !draft.descriptionText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                || draft.mode != .agent
                || draft.modelID != base.modelID
                || draft.imageModelID != base.imageModelID
                || draft.thinking != base.thinking
                || draft.systemPrompt != base.systemPrompt
                || draft.selectedTools != base.tools
                || draft.selectedSkills != base.skills
                || !draft.selectedMemorySections.isEmpty
                || draft.lockEnv
        }
        return isDirty
    }

    private var effectiveIsSaving: Bool {
        isSaving || router.settingsDrafts.isSubmitting(for: route)
    }

    private var isFormLocked: Bool {
        !draft.didHydrate || effectiveIsSaving
    }

    var body: some View {
        SettingsSubPageShell(
            isCreating ? "添加 Agent" : (existing?.name ?? "Agent 详情"),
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
                        headerCard

                        AgentBasicAndModelGroupsView(
                            mode: $draft.mode,
                            name: $draft.name,
                            descriptionText: $draft.descriptionText,
                            thinking: $draft.thinking,
                            modelID: draft.modelID,
                            imageModelID: draft.imageModelID,
                            selectedModelObj: selectedModelObj,
                            allModels: store.models,
                            availableThinkingLevels: availableThinkingLevels,
                            onOpenModelPicker: { activePicker = .model },
                            onOpenImageModelPicker: { activePicker = .imageModel },
                            onModeFeedback: { tactile.modeToggle() },
                            onDetentFeedback: { tactile.thinkingDetent() }
                        )

                        systemPromptGroup

                        AgentCapabilityGroupsView(
                            mode: draft.mode,
                            showMemoryCapability: capabilitiesStore.memory,
                            isMemoryVeiled: isMemoryVeiled,
                            isEnvVeiled: isEnvVeiled,
                            allToolGroups: store.toolGroups,
                            allSkills: store.skills,
                            allMemorySections: store.memorySections,
                            selectedTools: $draft.selectedTools,
                            selectedSkills: $draft.selectedSkills,
                            selectedMemorySections: $draft.selectedMemorySections,
                            lockEnv: $draft.lockEnv,
                            onToggleFeedback: { tactile.modeToggle() }
                        )

                        if !isCreating {
                            if let actionError, !actionError.isEmpty {
                                SettingsBannerView(text: actionError, tone: .danger)
                            }

                            Button("删除 Agent") {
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
                            message: saveError ?? (isCreating ? "配置完成后点击添加" : "有未保存的修改"),
                            isError: saveError != nil,
                            cancelLabel: isCreating ? "取消" : "放弃",
                            saveLabel: isCreating ? "添加" : "保存",
                            isSaving: effectiveIsSaving,
                            isSaveDisabled: draft.name.trimmingCharacters(in: .whitespaces).isEmpty || draft.modelID.isEmpty,
                            onCancel: {
                                router.settingsDrafts.clearDraft(for: route)
                                if isCreating { dismiss() } else { hydrate(force: true) }
                            },
                            onSave: { Task { await saveAgent() } }
                        )
                    }
                }

                if showDeleteConfirm, let a = existing {
                    MochyConfirmDialog(
                        title: "删除 Agent「\(a.name)」？",
                        message: "删除后将从聊天选择菜单中移除，无法恢复。",
                        confirmLabel: "删除 Agent",
                        isDestructive: true,
                        isBusy: isDeleting,
                        onCancel: { showDeleteConfirm = false },
                        onConfirm: { Task { await performDelete(a) } }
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
            guard newDraft.didHydrate else { return }
            router.settingsDrafts.setDraft(.agent(newDraft), for: route, isDirty: hasUnsavedChanges)
        }
        .onChange(of: router.settingsDrafts.discardRevision(for: route)) { _, _ in
            hydrate(force: true)
        }
        .onChange(of: router.settingsDrafts.discardRevision) { _, _ in
            if router.settingsDrafts.draft(for: route) == nil && hasUnsavedChanges {
                hydrate(force: true)
            }
        }
        .onChange(of: router.settingsDrafts.agentEditDraft(for: route)?.baseVersion) { _, newVersion in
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
        .sheet(item: $activePicker) { target in
            switch target {
            case .model:
                SettingsModelPickerSheet(
                    title: "选择模型",
                    models: store.models.filter { draft.mode == .chat ? $0.outputsText : ($0.outputsText && $0.supportsTools != false) },
                    selectedID: draft.modelID,
                    emptyOptionTitle: nil,
                    emptyOptionSubtitle: nil,
                    onSelect: { chosen in draft.modelID = chosen }
                )
            case .imageModel:
                SettingsModelPickerSheet(
                    title: "默认画图模型",
                    models: store.models.filter(\.outputsImage),
                    selectedID: draft.imageModelID,
                    emptyOptionTitle: "跟随全局默认",
                    emptyOptionSubtitle: "使用「功能」中设置的默认画图模型",
                    onSelect: { chosen in draft.imageModelID = chosen }
                )
            }
        }
    }

    private var headerCard: some View {
        HStack(spacing: 12) {
            ModelAvatarView(
                entries: [AvatarEntry(
                    kind: draft.mode == .agent ? .agent : .model,
                    modelId: draft.modelID,
                    displayName: draft.name
                )],
                size: .hero
            )
            VStack(alignment: .leading, spacing: 3) {
                Text(draft.name.trimmingCharacters(in: .whitespaces).isEmpty ? "新 Agent" : draft.name)
                    .font(MochyFont.heading)
                    .foregroundStyle(tokens.ink)
                    .lineLimit(1)
                Text(liveSummary)
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink2)
                    .lineLimit(2)
            }
            Spacer(minLength: 0)
        }
        .padding(14)
        .background(RoundedRectangle(cornerRadius: 12, style: .continuous).fill(tokens.fill1))
    }

    private var systemPromptGroup: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack {
                Text("系统提示词").font(MochyFont.caption).foregroundStyle(tokens.ink3)
                Spacer(minLength: 0)
                Text("\(draft.systemPrompt.count) 字").font(MochyFont.metaMono).foregroundStyle(tokens.ink3)
            }
            .padding(.horizontal, 8)

            MochySurfaceInputWell(isFocused: false) {
                TextEditor(text: $draft.systemPrompt)
                    .font(MochyFont.body)
                    .foregroundStyle(tokens.ink)
                    .scrollContentBackground(.hidden)
                    .frame(minHeight: 160)
            }
            .padding(.horizontal, 8)
        }
    }

    private var liveSummary: String {
        let modelLabel = selectedModelObj?.name ?? (draft.modelID.isEmpty ? "未选模型" : draft.modelID)
        var parts = [draft.mode == .agent ? "Agent" : "Chat", modelLabel]
        if draft.mode == .agent {
            parts.append("\(draft.selectedTools.count) 个工具")
            if !draft.selectedSkills.isEmpty { parts.append("\(draft.selectedSkills.count) 个技能") }
        }
        return parts.joined(separator: " · ")
    }
}
