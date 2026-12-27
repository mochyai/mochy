import MochyCore
import SwiftUI

/// Full Web-parity `ComposerResponderMenu` (`T-36`) rendered as an anchored `.workspace-popover` (`256pt` wide):
/// - Chat mode: draggable `对话 | 画图` concave glass segmented pill (when both text and image
///   models exist) with model counts, locked max viewport height, and horizontal slide.
/// - Agent mode: saved presets list + pinned bottom `使用模型` drill-in (`>` -> `ArrowLeft` back
///   to tool-capable models), plus footer Save / Reset / Manage actions.
struct ResponderSheetView: View {
    let isModified: Bool
    let onDismiss: (() -> Void)?
    let onOpenSettings: ((String) -> Void)?

    @Environment(ResponderStore.self) private var responder
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyAdaptiveMetrics) private var adaptiveMetrics
    @Environment(\.dismiss) private var dismiss
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency
    @Environment(AppNavigationRouter.self) private var router: AppNavigationRouter?

    @State private var subpage: Int = 0
    @State private var slideFromTrailing = true
    @State private var lockedChatMinHeight: CGFloat = 0
    @State private var showingSaveAgentSheet = false

    init(
        isModified: Bool = false,
        onDismiss: (() -> Void)? = nil,
        onOpenSettings: ((String) -> Void)? = nil
    ) {
        self.isModified = isModified
        self.onDismiss = onDismiss
        self.onOpenSettings = onOpenSettings
    }

    private var chatTextModels: [ModelEntry] {
        responder.models.filter { !$0.modalities.output.contains("image") }
    }

    private var chatImageModels: [ModelEntry] {
        responder.models.filter { $0.modalities.output.contains("image") }
    }

    private var agentCapableModels: [ModelEntry] {
        responder.models.filter { $0.supportsTools && !$0.isPureImage }
    }

    private var isChatTabbed: Bool {
        responder.mode == .chat && !chatTextModels.isEmpty && !chatImageModels.isEmpty
    }

    private var hasSavedAgents: Bool { !responder.selectablePresets.isEmpty }
    private var isAgentInstancesPage: Bool { responder.mode == .agent && hasSavedAgents && subpage == 0 }
    private var isAgentModelsDrillIn: Bool { responder.mode == .agent && hasSavedAgents && subpage == 1 }
    private var isTempAgentOnly: Bool { responder.mode == .agent && !hasSavedAgents }
    private var isTemporaryAgent: Bool { responder.mode == .agent && responder.selectedPresetId == nil }

    private var listedModels: [ModelEntry] {
        if responder.mode == .agent {
            return agentCapableModels.isEmpty ? responder.models : agentCapableModels
        }
        if !isChatTabbed { return responder.models }
        return subpage == 1 ? chatImageModels : chatTextModels
    }

    private var showAgentFooterActions: Bool {
        responder.mode == .agent && (!hasSavedAgents || subpage == 0)
    }

    private var saveActionLabel: String {
        if isTemporaryAgent { return "保存为具名 Agent" }
        return isModified ? "保存当前修改" : "另存为新 Agent"
    }

    private var resetActionLabel: String {
        isTemporaryAgent ? "恢复默认配置" : "恢复已保存配置"
    }

    private var settingsActionLabel: String {
        responder.mode == .agent ? "管理 Agent" : "管理模型"
    }

    var body: some View {
        menuBody
            .frame(width: adaptiveMetrics.isRegularShell ? 340 : 256)
            .background(
                RoundedRectangle(cornerRadius: 16, style: .continuous)
                    .fill(reduceTransparency ? tokens.raisedSolid : tokens.popoverGlass)
            )
            .onAppear {
            if responder.mode == .chat,
               let current = responder.selectedModel,
               current.modalities.output.contains("image"),
               isChatTabbed {
                subpage = 1
            } else {
                subpage = 0
            }
        }
        .sheet(isPresented: $showingSaveAgentSheet) {
            SaveAgentPresetSheetView(
                isUpdatingExisting: !isTemporaryAgent && isModified,
                existingPreset: responder.selectedPreset
            ) { _ in
                closeMenu()
            }
            .presentationDetents([.height(260)])
            .presentationDragIndicator(.visible)
        }
    }

    // MARK: - Menu Body & Subpages

    private var menuBody: some View {
        VStack(alignment: .leading, spacing: 0) {
            if isChatTabbed {
                ResponderChatCategoryPillView(
                    selectedTab: $subpage,
                    textCount: chatTextModels.count,
                    imageCount: chatImageModels.count
                ) { next in
                    switchSubpage(to: next)
                }
                .padding(.horizontal, 8)
                .padding(.top, 8)
                .padding(.bottom, 4)
            } else if isTempAgentOnly {
                tempAgentHeader
            }

            viewportContent
                .frame(minHeight: isChatTabbed ? lockedChatMinHeight : nil)
                .frame(maxHeight: responder.mode == .agent ? 360 : 280)

            footerActions
        }
    }

    private var tempAgentHeader: some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack {
                Text("使用模型")
                    .font(MochyFont.metaMedium)
                    .foregroundStyle(tokens.ink2)
                Spacer()
                Text("临时 Agent 使用")
                    .font(MochyFont.labelSm)
                    .foregroundStyle(tokens.ink3)
            }
            Text("还没有保存的 Agent。先用，合适了再保存。")
                .font(MochyFont.labelSm)
                .foregroundStyle(tokens.ink3)
        }
        .padding(.horizontal, 12)
        .padding(.top, 8)
        .padding(.bottom, 4)
    }

    @ViewBuilder
    private var viewportContent: some View {
        if isAgentInstancesPage {
            agentInstancesPage
                .transition(slideTransition)
        } else {
            modelsListPage
                .id("models-\(responder.mode.rawValue)-\(subpage)")
                .transition(slideTransition)
        }
    }

    private var slideTransition: AnyTransition {
        guard !reduceMotion else { return .identity }
        let edge: Edge = slideFromTrailing ? .trailing : .leading
        return .asymmetric(
            insertion: .move(edge: edge).combined(with: .opacity),
            removal: .opacity
        )
    }

    private var agentInstancesPage: some View {
        VStack(alignment: .leading, spacing: 0) {
            Text("Agent")
                .font(MochyFont.metaMedium)
                .foregroundStyle(tokens.ink2)
                .padding(.horizontal, 12)
                .padding(.top, 8)
                .padding(.bottom, 4)

            ScrollView {
                VStack(spacing: 2) {
                    ResponderTemporaryAgentRow(
                        responder: responder,
                        isSelected: responder.selectedPresetId == nil
                    ) {
                        tactile.branchSwitchTick()
                        responder.selectPreset(id: nil)
                        closeMenu()
                    }

                    ForEach(responder.selectablePresets) { preset in
                        ResponderPresetRow(
                            preset: preset,
                            models: responder.models,
                            isSelected: responder.selectedPresetId == preset.id
                        ) {
                            tactile.branchSwitchTick()
                            responder.selectPreset(id: preset.id)
                            closeMenu()
                        }
                    }
                }
                .padding(4)
            }

            Rectangle()
                .fill(tokens.edge)
                .frame(height: 1)
                .padding(.horizontal, 6)

            ResponderModelDrillInRow(selectedModel: responder.selectedModel) {
                switchSubpage(to: 1)
            }
            .padding(4)
        }
    }

    private var modelsListPage: some View {
        VStack(alignment: .leading, spacing: 0) {
            if isAgentModelsDrillIn {
                HStack(spacing: 8) {
                    Button {
                        switchSubpage(to: 0)
                    } label: {
                        HStack(spacing: 4) {
                            MochyHugeicon(.arrowLeft, size: 13)
                            Text(responder.selectedPreset?.name ?? "临时 Agent")
                                .font(MochyFont.metaMedium)
                                .lineLimit(1)
                                .truncationMode(.tail)
                        }
                        .foregroundStyle(tokens.ink2)
                        .padding(.horizontal, 6)
                        .padding(.vertical, 3)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityIdentifier("responderMenu.agentModelBack")

                    Spacer(minLength: 4)

                    Text("使用模型")
                        .font(MochyFont.labelSm)
                        .foregroundStyle(tokens.ink3)
                }
                .padding(.horizontal, 8)
                .padding(.top, 8)
                .padding(.bottom, 4)
            }

            ScrollView {
                VStack(spacing: 2) {
                    if listedModels.isEmpty {
                        Text("暂无可用模型")
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.ink3)
                            .frame(maxWidth: .infinity)
                            .padding(.vertical, 20)
                    } else {
                        ForEach(listedModels) { model in
                            ResponderModelRow(
                                model: model,
                                isSelected: responder.selectedModel?.id == model.id
                            ) {
                                tactile.branchSwitchTick()
                                responder.selectModel(id: model.id)
                                closeMenu()
                            }
                        }
                    }
                }
                .padding(4)
                .background {
                    GeometryReader { geo in
                        Color.clear
                            .onAppear { recordChatHeight(geo.size.height) }
                            .onChange(of: geo.size.height) { _, h in recordChatHeight(h) }
                    }
                }
            }
        }
    }

    // MARK: - Footer Actions

    private var footerActions: some View {
        ResponderMenuFooterView(
            showAgentActions: showAgentFooterActions,
            showResetAction: showAgentFooterActions && (isModified || isTemporaryAgent),
            saveLabel: saveActionLabel,
            resetLabel: resetActionLabel,
            settingsLabel: settingsActionLabel,
            onSave: {
                tactile.modeToggle()
                showingSaveAgentSheet = true
            },
            onReset: {
                tactile.branchSwitchTick()
                resetCurrentAgentSelection()
                closeMenu()
            },
            onOpenSettings: {
                tactile.modeToggle()
                let section = responder.mode == .agent ? "agents" : "models"
                closeMenu()
                if let onOpenSettings {
                    onOpenSettings(section)
                } else {
                    router?.openSettings(section: SettingsSection.from(sectionName: section))
                }
            }
        )
    }

    // MARK: - Helpers

    private func switchSubpage(to next: Int) {
        guard next != subpage else { return }
        tactile.modeToggle()
        slideFromTrailing = next > subpage
        if reduceMotion {
            subpage = next
        } else {
            withAnimation(MochyMotion.layout) { subpage = next }
        }
    }

    private func recordChatHeight(_ height: CGFloat) {
        guard isChatTabbed else { return }
        let capped = min(280, height)
        if capped > lockedChatMinHeight { lockedChatMinHeight = capped }
    }

    private func resetCurrentAgentSelection() {
        if let preset = responder.selectedPreset {
            let ref = preset.spec.modelKey ?? preset.spec.model
            if let matched = responder.models.first(where: { $0.id == ref || $0.key == ref || $0.name == ref }) {
                responder.selectModel(id: matched.id)
            }
            responder.setThinkingLevel(preset.spec.thinking)
        } else if let def = responder.defaultConfig {
            let ref = def.modelKey ?? def.model
            if let matched = responder.models.first(where: { $0.id == ref || $0.key == ref || $0.name == ref }) {
                responder.selectModel(id: matched.id)
            }
            responder.setThinkingLevel(def.thinking)
        }
    }

    private func closeMenu() {
        if let onDismiss { onDismiss() } else { dismiss() }
    }
}
