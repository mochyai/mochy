import MochyCore
import SwiftUI

/// Tool capability switches, Level-3 global default image model radio picker, and Skills switches
/// matching `SessionPanelSections.vue` (`PNL-05`, `PNL-06`).
struct SessionPanelCapabilitiesSection: View {
    enum Mode {
        case tools
        case imageModel
        case skills
    }

    let mode: Mode
    @Bindable var controller: SessionPanelController
    let onOpenImageModel: () -> Void

    @Environment(ResponderStore.self) private var responderStore
    @Environment(PreferencesStore.self) private var preferencesStore
    @Environment(SettingsAdminStore.self) private var settingsAdminStore
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var openInfoId: String?
    @State private var savingImageModel = false
    @State private var imageModelError: String?

    private var toolsCatalog: [SessionToolOption] {
        SessionToolOption.catalog(from: settingsAdminStore.toolGroups)
    }

    private var imageModelOptions: [ModelEntry] {
        responderStore.models.filter { model in
            model.modalities.output.contains("image")
                || model.capabilities.output.contains("image")
        }
    }

    private var defaultImageModelName: String {
        let id = preferencesStore.defaultImageModel
        guard !id.isEmpty else { return "自动" }
        if let match = responderStore.models.first(where: { $0.id == id || $0.key == id || $0.name == id }) {
            return match.name
        }
        return id
    }

    var body: some View {
        switch mode {
        case .tools:
            toolsListView
        case .imageModel:
            imageModelPickerView
        case .skills:
            skillsListView
        }
    }

    // MARK: - Tools (`PNL-05` Level 2)

    private var toolsListView: some View {
        let availableIds = toolsCatalog.map(\.id)
        return VStack(alignment: .leading, spacing: 2) {
            ForEach(toolsCatalog) { tool in
                let isEnabled = controller.draftTools.contains(tool.id)
                VStack(alignment: .leading, spacing: 0) {
                    HStack(spacing: 10) {
                        toolIconView(for: tool.id)
                            .frame(width: 16, height: 16)

                        VStack(alignment: .leading, spacing: 3) {
                            HStack(spacing: 6) {
                                Text(tool.name)
                                    .font(MochyFont.captionMedium)
                                    .foregroundStyle(tokens.ink)
                                    .lineLimit(1)

                                if !tool.description.isEmpty {
                                    Button {
                                        tactile.branchSwitchTick()
                                        if reduceMotion {
                                            openInfoId = openInfoId == tool.id ? nil : tool.id
                                        } else {
                                            withAnimation(MochyMotion.layout) {
                                                openInfoId = openInfoId == tool.id ? nil : tool.id
                                            }
                                        }
                                    } label: {
                                        MochyHugeicon(.info, size: 13)
                                            .foregroundStyle(openInfoId == tool.id ? tokens.accentInk : tokens.ink3)
                                            .frame(width: 20, height: 20)
                                            .background(
                                                Circle()
                                                    .fill(openInfoId == tool.id ? tokens.accentFill1 : Color.clear)
                                            )
                                            .contentShape(Circle())
                                    }
                                    .buttonStyle(.plain)
                                    .accessibilityLabel("查看 \(tool.name) 说明")
                                }
                            }

                            if tool.id == "image" && isEnabled {
                                Button {
                                    tactile.branchSwitchTick()
                                    onOpenImageModel()
                                } label: {
                                    HStack(spacing: 3) {
                                        Text("全局默认 · \(defaultImageModelName)")
                                            .font(MochyFont.meta)
                                            .foregroundStyle(tokens.ink2)
                                            .lineLimit(1)
                                            .truncationMode(.tail)
                                        MochyHugeicon(.chevronRight, size: 12)
                                            .foregroundStyle(tokens.ink3)
                                    }
                                    .contentShape(Rectangle())
                                }
                                .buttonStyle(.plain)
                                .accessibilityLabel("选择默认画图模型")
                            }
                        }
                        .frame(maxWidth: .infinity, alignment: .leading)

                        MochySwitchIndicatorView(isOn: isEnabled, size: .small)
                    }
                    .padding(.horizontal, 10)
                    .padding(.vertical, 8)
                    .frame(minHeight: 44)
                    .contentShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                    .onTapGesture {
                        tactile.modeToggle()
                        controller.toggleTool(tool.id, availableIds: availableIds)
                    }

                    if !tool.description.isEmpty && openInfoId == tool.id {
                        Text(tool.description)
                            .font(MochyFont.meta)
                            .foregroundStyle(tokens.ink3)
                            .padding(EdgeInsets(top: 0, leading: 36, bottom: 6, trailing: 10))
                            .transition(.opacity)
                    }
                }
            }
        }
    }

    @ViewBuilder
    private func toolIconView(for id: String) -> some View {
        switch id {
        case "agent":
            AgentSymbolView(size: 16, state: .rest)
                .foregroundStyle(tokens.ink3)
        case "web":
            MochyHugeicon(.globe2, size: 16)
                .foregroundStyle(tokens.ink3)
        case "s3":
            MochyHugeicon(.fileText, size: 16)
                .foregroundStyle(tokens.ink3)
        case "image":
            MochyHugeicon(.image, size: 16)
                .foregroundStyle(tokens.ink3)
        default:
            MochyHugeicon(.code2, size: 16)
                .foregroundStyle(tokens.ink3)
        }
    }

    // MARK: - Global Default Image Model (`PNL-05` Level 3)

    private var imageModelPickerView: some View {
        let selectedId = preferencesStore.defaultImageModel
        return VStack(alignment: .leading, spacing: 4) {
            Text("全局默认，所有 Agent 共用；留空则自动选用首个可用模型。")
                .font(MochyFont.meta)
                .foregroundStyle(tokens.ink3)
                .padding(.horizontal, 10)
                .padding(.bottom, 4)

            if let imageModelError {
                Text(imageModelError)
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.dangerInk)
                    .padding(.horizontal, 10)
                    .padding(.bottom, 4)
            }

            Button {
                chooseGlobalImageModel("")
            } label: {
                HStack(spacing: 10) {
                    Circle()
                        .fill(tokens.fill2)
                        .frame(width: 20, height: 20)
                        .overlay {
                            MochyHugeicon(.image, size: 13)
                                .foregroundStyle(tokens.ink2)
                        }

                    VStack(alignment: .leading, spacing: 2) {
                        Text("自动")
                            .font(MochyFont.captionMedium)
                            .foregroundStyle(tokens.ink)
                        Text("自动选用首个可用的画图模型")
                            .font(MochyFont.meta)
                            .foregroundStyle(tokens.ink2)
                            .lineLimit(1)
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)

                    if selectedId.isEmpty {
                        MochyHugeicon(.check, size: 14)
                            .foregroundStyle(tokens.accentInk)
                    }
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 8)
                .frame(minHeight: 44)
                .background(
                    RoundedRectangle(cornerRadius: 10, style: .continuous)
                        .fill(selectedId.isEmpty ? tokens.accentFill1 : Color.clear)
                )
                .contentShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
            }
            .buttonStyle(.plain)
            .disabled(savingImageModel)

            ForEach(imageModelOptions) { model in
                let isSelected = selectedId == model.id || selectedId == model.key
                Button {
                    chooseGlobalImageModel(model.id)
                } label: {
                    HStack(spacing: 10) {
                        ModelAvatarView(
                            entries: [AvatarEntry(kind: .model, modelId: model.key, displayName: model.name)],
                            size: .message
                        )

                        VStack(alignment: .leading, spacing: 2) {
                            Text(model.name)
                                .font(MochyFont.captionMedium)
                                .foregroundStyle(tokens.ink)
                                .lineLimit(1)
                            if !model.available {
                                HStack(spacing: 4) {
                                    MochyHugeicon(.alertCircle, size: 11)
                                    Text("当前不可用")
                                        .font(MochyFont.meta)
                                }
                                .foregroundStyle(tokens.warnInk)
                            }
                        }
                        .frame(maxWidth: .infinity, alignment: .leading)

                        if isSelected {
                            MochyHugeicon(.check, size: 14)
                                .foregroundStyle(tokens.accentInk)
                        }
                    }
                    .padding(.horizontal, 10)
                    .padding(.vertical, 8)
                    .frame(minHeight: 44)
                    .background(
                        RoundedRectangle(cornerRadius: 10, style: .continuous)
                            .fill(isSelected ? tokens.accentFill1 : Color.clear)
                    )
                    .contentShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                }
                .buttonStyle(.plain)
                .disabled(savingImageModel)
            }

            if imageModelOptions.isEmpty {
                Text("还没有可用的画图模型，请先在模型设置中启用。")
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.ink3)
                    .padding(.horizontal, 10)
                    .padding(.top, 4)
            }
        }
    }

    private func chooseGlobalImageModel(_ id: String) {
        guard !savingImageModel, id != preferencesStore.defaultImageModel else { return }
        tactile.branchSwitchTick()
        imageModelError = nil
        savingImageModel = true
        Task {
            defer { savingImageModel = false }
            do {
                try await preferencesStore.setDefaultImageModel(id)
            } catch {
                imageModelError = "保存默认画图模型失败，请重试"
            }
        }
    }

    // MARK: - Skills (`PNL-06`)

    private var skillsListView: some View {
        let skills = settingsAdminStore.skills
        return VStack(alignment: .leading, spacing: 2) {
            if skills.isEmpty {
                Text("还没有可用的 Skill。")
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.ink3)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 4)
            } else {
                ForEach(skills) { skill in
                    let isOn = controller.draftSkills.contains(skill.name)
                    Button {
                        tactile.modeToggle()
                        controller.toggleSkill(skill.name)
                    } label: {
                        HStack(spacing: 10) {
                            VStack(alignment: .leading, spacing: 3) {
                                Text(skill.name)
                                    .font(MochyFont.captionMedium)
                                    .foregroundStyle(tokens.ink)
                                    .lineLimit(1)
                                if !skill.description.isEmpty {
                                    Text(skill.description)
                                        .font(MochyFont.meta)
                                        .foregroundStyle(tokens.ink2)
                                        .lineLimit(1)
                                        .truncationMode(.tail)
                                }
                            }
                            .frame(maxWidth: .infinity, alignment: .leading)

                            MochySwitchIndicatorView(isOn: isOn, size: .small)
                        }
                        .padding(.horizontal, 10)
                        .padding(.vertical, 8)
                        .frame(minHeight: 44)
                        .contentShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                    }
                    .buttonStyle(.plain)
                }
            }
        }
    }
}
