import MochyCore
import SwiftUI

/// Draggable concave glass segmented pill (`对话 | 画图`) inside `ComposerResponderMenu` (`T-36`).
struct ResponderChatCategoryPillView: View {
    @Binding var selectedTab: Int // 0 = 对话, 1 = 画图
    let textCount: Int
    let imageCount: Int
    let onSwitch: (Int) -> Void

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var dragOffset: CGFloat = 0
    @State private var isDragging = false

    var body: some View {
        GeometryReader { geo in
            let innerWidth = max(40, geo.size.width - 4)
            let halfWidth = innerWidth / 2
            let restingX: CGFloat = selectedTab == 1 ? halfWidth : 0
            let thumbX = min(halfWidth, max(0, restingX + dragOffset))

            ZStack(alignment: .leading) {
                Capsule()
                    .fill(Color.clear)
                    .frame(width: halfWidth, height: 26)
                    .mochyGlassThumb(isPressed: isDragging)
                    .offset(x: thumbX)
                    .animation(isDragging || reduceMotion ? nil : MochyMotion.layout, value: selectedTab)
                    .animation(isDragging || reduceMotion ? nil : MochyMotion.layout, value: dragOffset)
                    .allowsHitTesting(false)

                HStack(spacing: 0) {
                    segmentButton(index: 0, label: "对话", count: textCount) {
                        MochyConversationIcon(size: 12)
                    }
                    segmentButton(index: 1, label: "画图", count: imageCount) {
                        MochyHugeicon(.image, size: 12)
                    }
                }
            }
            .padding(2)
            .mochySunkTrack()
            .simultaneousGesture(
                DragGesture(minimumDistance: 5)
                    .onChanged { value in
                        guard abs(value.translation.width) >= abs(value.translation.height) else { return }
                        isDragging = true
                        if selectedTab == 0 {
                            dragOffset = max(0, min(halfWidth, value.translation.width))
                        } else {
                            dragOffset = min(0, max(-halfWidth, value.translation.width))
                        }
                    }
                    .onEnded { _ in
                        guard isDragging else { return }
                        let moved = dragOffset
                        let threshold = min(20, halfWidth * 0.25)
                        isDragging = false
                        dragOffset = 0
                        if abs(moved) > threshold {
                            let next = selectedTab == 0 ? 1 : 0
                            onSwitch(next)
                        }
                    }
            )
        }
        .frame(height: 30)
    }

    private func segmentButton<Icon: View>(
        index: Int,
        label: String,
        count: Int,
        @ViewBuilder icon: () -> Icon
    ) -> some View {
        let isSelected = selectedTab == index
        return Button {
            if selectedTab != index {
                onSwitch(index)
            }
        } label: {
            HStack(spacing: 4) {
                icon()
                Text(label)
                    .font(MochyFont.captionMedium)
                Text("\(count)")
                    .font(MochyFont.labelSm)
                    .monospacedDigit()
                    .foregroundStyle(isSelected ? tokens.ink2 : tokens.ink3)
            }
            .foregroundStyle(isSelected ? tokens.ink : tokens.ink3)
            .frame(maxWidth: .infinity, minHeight: 26, maxHeight: 26)
            .contentShape(Capsule())
        }
        .buttonStyle(.plain)
        .accessibilityAddTraits(isSelected ? [.isButton, .isSelected] : .isButton)
        .accessibilityIdentifier(index == 0 ? "responderMenu.chatTabText" : "responderMenu.chatTabImage")
    }
}

/// Compact modal sheet for saving the current temporary/modified Agent preset (`T-36`).
struct SaveAgentPresetSheetView: View {
    let isUpdatingExisting: Bool
    let existingPreset: AgentPreset?
    let onSaved: (String) -> Void

    @Environment(ResponderStore.self) private var responder
    @Environment(SettingsAdminStore.self) private var settingsAdminStore
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.dismiss) private var dismiss

    @State private var name: String = ""
    @State private var isSaving = false
    @State private var errorMessage: String?

    private var sheetTitle: String {
        if isUpdatingExisting, existingPreset != nil {
            return "保存当前修改"
        }
        return existingPreset == nil ? "保存为具名 Agent" : "另存为新 Agent"
    }

    var body: some View {
        ZStack {
            MochyWindowCanvas().ignoresSafeArea()

            VStack(alignment: .leading, spacing: 16) {
                HStack {
                    Text(sheetTitle)
                        .font(MochyFont.heading)
                        .foregroundStyle(tokens.ink)
                    Spacer()
                    Button {
                        dismiss()
                    } label: {
                        MochyHugeicon(.x, size: 18)
                            .foregroundStyle(tokens.ink2)
                            .frame(width: 36, height: 36)
                    }
                    .buttonStyle(.plain)
                }

                VStack(alignment: .leading, spacing: 6) {
                    Text("Agent 名称")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink2)

                    TextField("例如：代码审查助手", text: $name)
                        .font(MochyFont.body)
                        .foregroundStyle(tokens.ink)
                        .padding(.horizontal, 12)
                        .padding(.vertical, 10)
                        .background(tokens.field, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                        .overlay(
                            RoundedRectangle(cornerRadius: 10, style: .continuous)
                                .strokeBorder(tokens.lineStrong, lineWidth: 0.5)
                        )
                }

                if let errorMessage {
                    Text(errorMessage)
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.dangerInk)
                }

                HStack(spacing: 10) {
                    Spacer()
                    Button("取消") {
                        dismiss()
                    }
                    .buttonStyle(MochyButtonStyle(variant: .quiet))

                    Button(isSaving ? "保存中…" : "保存") {
                        Task { await savePreset() }
                    }
                    .buttonStyle(MochyButtonStyle(variant: .primary))
                    .disabled(isSaving || name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                }

                Spacer(minLength: 0)
            }
            .padding(20)
        }
        .onAppear {
            if let existingPreset {
                name = isUpdatingExisting ? existingPreset.name : "\(existingPreset.name) 副本"
            }
        }
    }

    private func savePreset() async {
        let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        isSaving = true
        errorMessage = nil
        defer { isSaving = false }

        let modelKey = responder.selectedModel?.key ?? responder.selectedModel?.id ?? responder.selectedModelId
        let thinking = responder.supportsThinking ? responder.thinkingLevel : nil

        do {
            let savedId: String
            if isUpdatingExisting, let preset = existingPreset {
                let updated = try await settingsAdminStore.patchAgentOverrides(
                    id: preset.id,
                    PatchAgentOverridesRequest(
                        version: Int(preset.version),
                        name: trimmed,
                        model: modelKey,
                        thinking: thinking
                    )
                )
                savedId = updated.id
            } else {
                let instructions = existingPreset?.spec.instructions ?? responder.defaultConfig?.instructions ?? ""
                let tools = existingPreset?.spec.toolGroups ?? responder.defaultConfig?.toolGroups ?? []
                let skills = existingPreset?.spec.skills ?? responder.defaultConfig?.skills ?? []
                let created = try await settingsAdminStore.createAgent(
                    CreateAgentRequest(
                        name: trimmed,
                        description: existingPreset?.spec.description,
                        mode: .agent,
                        systemPrompt: instructions,
                        model: modelKey,
                        imageModel: existingPreset?.spec.imageModel,
                        thinking: thinking,
                        tools: tools,
                        skills: skills
                    )
                )
                savedId = created.id
            }
            await responder.load()
            responder.selectPreset(id: savedId)
            tactile.sendLanding()
            onSaved(savedId)
            dismiss()
        } catch {
            errorMessage = agentConflictMessage(for: error) ?? error.localizedDescription
        }
    }
}

/// Pinned footer action stack for `ResponderSheetView` (`T-36`):
/// Save Agent, Reset configuration, and Manage Agent/Models entry.
struct ResponderMenuFooterView: View {
    let showAgentActions: Bool
    let showResetAction: Bool
    let saveLabel: String
    let resetLabel: String
    let settingsLabel: String
    let onSave: () -> Void
    let onReset: () -> Void
    let onOpenSettings: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        let actionCount = (showAgentActions ? 1 : 0) + (showResetAction ? 1 : 0) + 1
        let alignLeading = actionCount > 1

        VStack(spacing: 2) {
            Rectangle()
                .fill(tokens.edge)
                .frame(height: 1)
                .padding(.bottom, 4)

            if showAgentActions {
                footerButton(icon: .bookmark, label: saveLabel, tint: tokens.ink, alignLeading: alignLeading, action: onSave)
                    .accessibilityIdentifier("responderMenu.saveAgent")

                if showResetAction {
                    footerButton(icon: .rotateCcw, label: resetLabel, tint: tokens.ink2, alignLeading: alignLeading, action: onReset)
                        .accessibilityIdentifier("responderMenu.resetAgent")
                }
            }

            footerButton(icon: .settings, label: settingsLabel, tint: tokens.ink, alignLeading: alignLeading, action: onOpenSettings)
                .accessibilityIdentifier("responderMenu.openSettings")
        }
        .padding(.horizontal, 8)
        .padding(.bottom, 8)
    }

    private func footerButton(
        icon: MochyIconName,
        label: String,
        tint: Color,
        alignLeading: Bool,
        action: @escaping () -> Void
    ) -> some View {
        Button(action: action) {
            HStack(spacing: 8) {
                MochyHugeicon(icon, size: 14)
                Text(label)
                    .font(MochyFont.captionMedium)
                    .lineLimit(1)
            }
            .foregroundStyle(tint)
            .frame(maxWidth: .infinity, alignment: alignLeading ? .leading : .center)
            .padding(.horizontal, 8)
            .padding(.vertical, 7)
            .contentShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
        }
        .buttonStyle(.plain)
    }
}
