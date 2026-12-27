import MochyCore
import SwiftUI

/// Advanced connection fields (name, base URL, formats, execution location, inline images)
/// for `SettingsChannelNewPage`.
struct ChannelNewConnectionFormView: View {
    @Binding var name: String
    @Binding var baseUrl: String
    @Binding var selectedFormats: Set<String>
    @Binding var executionMode: ProviderExecutionMode
    @Binding var machineId: String
    @Binding var inlineImages: Bool
    let availableFormats: [String]
    let computers: [MachineInfo]
    let onFeedback: () -> Void

    @Environment(\.mochyTokens) private var tokens
    @FocusState private var focusedField: Field?

    private enum Field { case name, baseUrl }

    var body: some View {
        MochySettingsGroup(title: "连接信息") {
            VStack(alignment: .leading, spacing: 12) {
                VStack(alignment: .leading, spacing: 6) {
                    Text("渠道名称").font(MochyFont.caption).foregroundStyle(tokens.ink2)
                    MochySurfaceInputWell(isFocused: focusedField == .name) {
                        TextField("", text: $name, prompt: Text("例如：OpenRouter").foregroundStyle(tokens.ink3))
                            .focused($focusedField, equals: .name)
                    }
                }

                VStack(alignment: .leading, spacing: 6) {
                    Text("Base URL").font(MochyFont.caption).foregroundStyle(tokens.ink2)
                    MochySurfaceInputWell(isFocused: focusedField == .baseUrl) {
                        TextField("", text: $baseUrl, prompt: Text("https://api.example.com/v1").foregroundStyle(tokens.ink3))
                            .font(MochyFont.code)
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                            .focused($focusedField, equals: .baseUrl)
                    }
                }

                VStack(alignment: .leading, spacing: 6) {
                    Text("接口格式").font(MochyFont.caption).foregroundStyle(tokens.ink2)
                    LazyVGrid(columns: [GridItem(.adaptive(minimum: 130), spacing: 6)], spacing: 6) {
                        ForEach(availableFormats, id: \.self) { fmt in
                            let selected = selectedFormats.contains(fmt)
                            Button {
                                if selected { selectedFormats.remove(fmt) } else { selectedFormats.insert(fmt) }
                                onFeedback()
                            } label: {
                                HStack(spacing: 6) {
                                    MochyCheckboxView(isChecked: selected)
                                    Text(fmt)
                                        .font(MochyFont.codeSmall)
                                        .foregroundStyle(tokens.ink)
                                        .lineLimit(1)
                                    Spacer(minLength: 0)
                                }
                                .padding(.horizontal, 8)
                                .frame(minHeight: 36)
                                .background(RoundedRectangle(cornerRadius: 8, style: .continuous).fill(tokens.fill1))
                            }
                            .buttonStyle(.plain)
                        }
                    }
                }

                SettingsDisplayPillRow(
                    title: "发送位置",
                    subtitle: nil,
                    selection: $executionMode,
                    options: [
                        PillToggleOption(value: ProviderExecutionMode.server, label: "服务端"),
                        PillToggleOption(value: ProviderExecutionMode.machine, label: "我的电脑"),
                    ]
                )

                if executionMode == .machine {
                    VStack(alignment: .leading, spacing: 6) {
                        Text("选择执行请求的电脑")
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.ink2)
                        ForEach(computers) { m in
                            let isSelected = machineId == m.id
                            Button {
                                machineId = m.id
                                onFeedback()
                            } label: {
                                HStack(spacing: 8) {
                                    StatusLampView(kind: m.online ? .ok : .idle, size: 6)
                                    Text(m.name.isEmpty ? m.hostname : m.name)
                                        .font(MochyFont.body)
                                        .foregroundStyle(tokens.ink)
                                    Spacer(minLength: 0)
                                    if isSelected {
                                        MochyHugeicon(.check, size: 15).foregroundStyle(tokens.accent)
                                    }
                                }
                                .padding(.horizontal, 10)
                                .frame(minHeight: 40)
                            }
                            .buttonStyle(MochyFlatRowButtonStyle(isSelected: isSelected, cornerRadius: 8))
                        }
                    }
                }

                SettingsDisplaySwitchRow(
                    title: "图片内联发送",
                    subtitle: "遇到不支持外链图片的中转时开启。",
                    isOn: $inlineImages
                )
            }
            .padding(.horizontal, 8)
        }
    }
}

/// Step 2 model selection checklist for `SettingsChannelNewPage`.
struct ChannelNewModelsStepView: View {
    let probeResult: ChannelProbeResult?
    let catalogModels: [CatalogModel]
    @Binding var selectedUpstreamIDs: Set<String>
    let onToggleFeedback: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            if let result = probeResult, !result.models.isEmpty {
                MochySettingsGroup(title: "渠道返回的模型（已选 \(selectedUpstreamIDs.count)）") {
                    ForEach(result.models) { item in
                        let checked = selectedUpstreamIDs.contains(item.id)
                        Button {
                            toggleSelection(item.id, isChecked: checked)
                        } label: {
                            HStack(spacing: 10) {
                                MochyCheckboxView(isChecked: checked)
                                VStack(alignment: .leading, spacing: 2) {
                                    Text(item.id).font(MochyFont.codeSmall).foregroundStyle(tokens.ink).lineLimit(1)
                                    if let matched = item.match, !matched.isEmpty {
                                        Text("匹配模型：\(matched)").font(MochyFont.caption).foregroundStyle(tokens.accentInk)
                                    }
                                }
                                Spacer(minLength: 0)
                            }
                            .padding(.horizontal, 10)
                            .padding(.vertical, 8)
                            .frame(minHeight: 44)
                        }
                        .buttonStyle(MochyFlatRowButtonStyle(cornerRadius: 8))
                    }
                }
            } else {
                MochySettingsGroup(title: "从我的模型中选择") {
                    if catalogModels.isEmpty {
                        Text("暂未探测到上游模型列表，也可以先添加渠道后再配置绑定。")
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.ink2)
                            .padding(.horizontal, 10)
                    } else {
                        ForEach(catalogModels) { model in
                            let checked = selectedUpstreamIDs.contains(model.id)
                            Button {
                                toggleSelection(model.id, isChecked: checked)
                            } label: {
                                HStack(spacing: 10) {
                                    MochyCheckboxView(isChecked: checked)
                                    ModelAvatarView(
                                        entries: [AvatarEntry(kind: .model, modelId: model.id, displayName: model.name)],
                                        size: .compact
                                    )
                                    Text(model.name.isEmpty ? model.id : model.name)
                                        .font(MochyFont.body)
                                        .foregroundStyle(tokens.ink)
                                    Spacer(minLength: 0)
                                }
                                .padding(.horizontal, 10)
                                .frame(minHeight: 44)
                            }
                            .buttonStyle(MochyFlatRowButtonStyle(cornerRadius: 8))
                        }
                    }
                }
            }
        }
    }

    private func toggleSelection(_ id: String, isChecked: Bool) {
        if isChecked { selectedUpstreamIDs.remove(id) } else { selectedUpstreamIDs.insert(id) }
        onToggleFeedback()
    }
}
