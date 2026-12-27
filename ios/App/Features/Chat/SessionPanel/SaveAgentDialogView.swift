import MochyCore
import SwiftUI

/// Centered modal dialog for saving or updating an Agent preset from the active session config,
/// bound to `router.chatContinuity.saveAgentDraft` (`SaveAgentDialogDraft`) with a unique
/// `sessionId` so unfinished edits survive Compact<->Regular transitions and older in-flight
/// completions never close or mutate a newly opened dialog.
struct SaveAgentDialogView: View {
    let draft: SaveAgentDialogDraft
    let onUpdateDraft: (SaveAgentDialogDraft) -> Void
    let onDismiss: (UUID) -> Void
    let onSaved: (UUID, ManagedAgent) -> Void

    @Environment(AppSessionStore.self) var sessionStore
    @Environment(ChatSessionStore.self) var chat
    @Environment(ResponderStore.self) var responder
    @Environment(SettingsAdminStore.self) var settingsAdminStore
    @Environment(TactileEngine.self) var tactile
    @Environment(AppNavigationRouter.self) var router: AppNavigationRouter?
    @Environment(\.mochyTokens) private var tokens

    @State var escapeHandlerId = UUID()
    @State private var modalInputId = UUID()

    var isSaving: Bool {
        if let router {
            guard let current = router.chatContinuity.saveAgentDraft,
                  current.sessionId == draft.sessionId else { return false }
            return current.isSubmitting
        }
        return draft.isSubmitting
    }

    private var targetPreset: AgentPreset? { draft.presetSnapshot }
    var managedTarget: ManagedAgent? {
        guard let id = draft.presetId else { return nil }
        return settingsAdminStore.agents.first(where: { $0.id == id }) ?? draft.managedSnapshot
    }
    private var isSavedPreset: Bool { targetPreset != nil && draft.presetId != nil }
    var isUpdate: Bool { isSavedPreset && draft.saveAction == .update }
    var contextIdentityChanged: Bool {
        chat.activeBranchId != draft.originBranchId || responder.selectedPreset?.id != draft.presetId
    }
    private var targetDeleted: Bool {
        guard let id = draft.presetId else { return false }
        return !settingsAdminStore.agents.isEmpty && !settingsAdminStore.agents.contains(where: { $0.id == id })
    }
    private var updateBlockedByDelete: Bool { isUpdate && targetDeleted }
    private var currentModelId: String { draft.modelId }
    private var currentModelName: String {
        if let matched = responder.models.first(where: { $0.key == draft.modelId || $0.id == draft.modelId }) {
            return matched.name
        }
        return draft.modelId
    }
    private var toolsCatalog: [SessionToolOption] { SessionToolOption.catalog(from: settingsAdminStore.toolGroups) }

    private var enabledToolSummary: String {
        let names = toolsCatalog
            .filter { draft.tools.contains($0.id) }
            .map(\.name)
        return names.isEmpty ? "未启用工具" : names.joined(separator: " · ")
    }

    private var instructionPreview: String? {
        let raw = managedTarget?.systemPrompt
            ?? targetPreset?.spec.instructions
            ?? responder.defaultConfig?.instructions
            ?? ""
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return nil }
        return trimmed.count > 120 ? String(trimmed.prefix(120)) + "…" : trimmed
    }

    private var thinkingLabel: String {
        switch draft.thinking {
        case "off": "思考关闭"
        case "auto": "思考自动"
        case "minimal": "极简思考"
        case "low": "轻度思考"
        case "medium": "标准思考"
        case "high": "深度思考"
        case "xhigh", "max": "极深思考"
        default: draft.thinking
        }
    }

    private var hasUpdateChanges: Bool {
        guard let preset = targetPreset else { return true }
        let trimmed = draft.name.trimmingCharacters(in: .whitespacesAndNewlines)
        let baseModel = preset.spec.modelKey ?? preset.spec.model
        return trimmed != preset.name
            || currentModelId != baseModel
            || draft.thinking != preset.spec.thinking
            || Set(draft.tools) != Set(preset.spec.toolGroups)
            || Set(draft.skills) != Set(preset.spec.skills)
    }

    private var submitDisabled: Bool {
        isSaving
            || draft.name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            || contextIdentityChanged
            || updateBlockedByDelete
            || (isUpdate && !hasUpdateChanges)
    }

    private var subtitleText: String {
        if !isSavedPreset {
            return "保存当前模型、思考选项与能力配置，下次可以直接选用。"
        }
        if isUpdate {
            return "未保存修改会继续保留，保存后将写回预设并同步到其他设备；提示词与描述请在设置页编辑。"
        }
        return "以当前配置另存为新的 Agent，不会改动原预设；提示词与描述请在设置页编辑。"
    }

    private var displayedError: String? {
        if contextIdentityChanged {
            return "当前会话或选中的 Agent 已变更，请关闭后重新打开保存。"
        }
        if updateBlockedByDelete {
            return "该 Agent 已被删除，无法更新；可改为「另存为新 Agent」。"
        }
        return draft.errorMessage
    }

    private var nameBinding: Binding<String> {
        Binding(
            get: { draft.name },
            set: { newValue in
                guard !isSaving else { return }
                let clamped = newValue.count > 40 ? String(newValue.prefix(40)) : newValue
                var updated = activeDraft(for: draft.sessionId) ?? draft
                updated.name = clamped
                onUpdateDraft(updated)
            }
        )
    }

    var body: some View {
        ZStack {
            Color.black.opacity(tokens.isDark ? 0.45 : 0.22)
                .ignoresSafeArea()
                .onTapGesture {
                    if !isSaving { onDismiss(draft.sessionId) }
                }

            VStack(alignment: .leading, spacing: 0) {
                HStack(alignment: .center, spacing: 10) {
                    Text(isSavedPreset ? "保存 Agent" : "给这个 Agent 起个名字")
                        .font(MochyFont.heading)
                        .foregroundStyle(tokens.ink)
                    Spacer(minLength: 8)
                    Button {
                        if !isSaving { onDismiss(draft.sessionId) }
                    } label: {
                        MochyHugeicon(.x, size: 17)
                            .foregroundStyle(tokens.ink2)
                            .frame(width: 28, height: 28)
                            .contentShape(Circle())
                    }
                    .buttonStyle(.plain)
                    .disabled(isSaving)
                    .accessibilityLabel("关闭保存")
                }

                Text(subtitleText)
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.ink2)
                    .padding(.top, 10)
                    .padding(.bottom, 20)

                Text("名称")
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.ink2)
                    .padding(.bottom, 8)

                TextField("例如：我的资料助手", text: nameBinding)
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink)
                    .padding(.horizontal, 12)
                    .padding(.vertical, 10)
                    .background(tokens.field, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                    .overlay(
                        RoundedRectangle(cornerRadius: 8, style: .continuous)
                            .strokeBorder(tokens.line, lineWidth: 1)
                    )
                    .disabled(isSaving)

                configSummaryBox
                    .padding(.top, 18)

                if isSavedPreset {
                    HStack(spacing: 18) {
                        radioOption(title: "更新当前 Agent", value: .update)
                        radioOption(title: "另存为新 Agent", value: .createNew)
                    }
                    .padding(.top, 20)
                }

                if let displayedError {
                    Text(displayedError)
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.dangerInk)
                        .padding(.top, 12)
                }

                HStack(spacing: 8) {
                    Spacer(minLength: 8)
                    Button("取消") {
                        if !isSaving { onDismiss(draft.sessionId) }
                    }
                    .buttonStyle(MochyButtonStyle(.quiet, size: .sm))
                    .disabled(isSaving)

                    Button {
                        Task { await submitSave() }
                    } label: {
                        Text(isSaving ? "保存中…" : (isUpdate ? "保存修改" : "保存 Agent"))
                            .font(MochyFont.captionMedium)
                            .foregroundStyle(submitDisabled ? tokens.ink3 : tokens.onAccent)
                            .padding(.horizontal, 14)
                            .frame(minHeight: 38)
                            .background(
                                RoundedRectangle(cornerRadius: 8, style: .continuous)
                                    .fill(submitDisabled ? tokens.fill2 : tokens.accent)
                            )
                    }
                    .buttonStyle(.plain)
                    .disabled(submitDisabled)
                    .accessibilityIdentifier("saveAgent.confirmButton")
                }
                .padding(.top, 22)
            }
            .padding(23)
            .frame(maxWidth: 400)
            .background(
                RoundedRectangle(cornerRadius: 16, style: .continuous)
                    .fill(tokens.raisedSolid)
            )
            .mochySpecularRim(cornerRadius: 16, style: .popover)
            .mochyElevation(.elev2)
            .padding(.horizontal, 16)
        }
        .onAppear {
            router?.setModalInputActive(true, id: modalInputId, tab: .chat)
            registerEscapeHandler()
        }
        .onDisappear {
            router?.setModalInputActive(false, id: modalInputId, tab: .chat)
            router?.unregisterEscapeHandler(id: escapeHandlerId)
        }
    }

    private var configSummaryBox: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 8) {
                ModelAvatarView(
                    entries: currentModelId.isEmpty
                        ? []
                        : [AvatarEntry(kind: .model, modelId: currentModelId, displayName: currentModelName)],
                    size: .message
                )
                Text(currentModelName.isEmpty ? "默认模型" : currentModelName)
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(tokens.ink)
                    .lineLimit(1)
                Spacer(minLength: 8)
                Text(thinkingLabel)
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.ink2)
            }

            Text(enabledToolSummary)
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink3)

            if let instructionPreview {
                Text(instructionPreview)
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink3)
                    .lineLimit(3)
            }
        }
        .padding(13)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(tokens.fill1, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 9, style: .continuous)
                .strokeBorder(tokens.edge, lineWidth: 1)
        )
    }

    private func radioOption(title: String, value: SaveAgentDraftAction) -> some View {
        let selected = draft.saveAction == value
        return Button {
            guard !isSaving else { return }
            tactile.branchSwitchTick()
            var updated = activeDraft(for: draft.sessionId) ?? draft
            updated.saveAction = value
            onUpdateDraft(updated)
        } label: {
            HStack(spacing: 6) {
                Circle()
                    .strokeBorder(selected ? tokens.accent : tokens.lineStrong, lineWidth: selected ? 5 : 1.5)
                    .frame(width: 16, height: 16)
                Text(title)
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink)
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(isSaving)
    }
}
