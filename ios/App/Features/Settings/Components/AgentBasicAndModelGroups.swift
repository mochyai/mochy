import MochyCore
import SwiftUI

/// Basic info (`工作模式`, `名称`, `描述`) and Model (`对话模型`, `默认画图模型`, `思考档位`)
/// groups for `SettingsAgentDetailPage`.
struct AgentBasicAndModelGroupsView: View {
    @Binding var mode: AgentWorkMode
    @Binding var name: String
    @Binding var descriptionText: String
    @Binding var thinking: String
    let modelID: String
    let imageModelID: String
    let selectedModelObj: CatalogModel?
    let allModels: [CatalogModel]
    let availableThinkingLevels: [String]
    let onOpenModelPicker: () -> Void
    let onOpenImageModelPicker: () -> Void
    let onModeFeedback: () -> Void
    let onDetentFeedback: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        VStack(alignment: .leading, spacing: 24) {
            basicGroup
            modelGroup
        }
    }

    private var basicGroup: some View {
        MochySettingsGroup(title: "基本") {
            VStack(alignment: .leading, spacing: 12) {
                SettingsDisplayPillRow(
                    title: "工作模式",
                    subtitle: nil,
                    selection: Binding(
                        get: { mode },
                        set: {
                            mode = $0
                            onModeFeedback()
                        }
                    ),
                    options: [
                        PillToggleOption(value: AgentWorkMode.agent, label: "Agent"),
                        PillToggleOption(value: AgentWorkMode.chat, label: "Chat"),
                    ]
                )

                VStack(alignment: .leading, spacing: 4) {
                    Text("名称").font(MochyFont.caption).foregroundStyle(tokens.ink2)
                    MochySurfaceInputWell(isFocused: false) {
                        TextField("", text: $name, prompt: Text("输入 Agent 名称").foregroundStyle(tokens.ink3))
                    }
                }
                .padding(.horizontal, 8)

                VStack(alignment: .leading, spacing: 4) {
                    Text("描述").font(MochyFont.caption).foregroundStyle(tokens.ink2)
                    MochySurfaceInputWell(isFocused: false) {
                        TextField("", text: $descriptionText, prompt: Text("简要说明用途").foregroundStyle(tokens.ink3))
                    }
                    Text("主 Agent 分派子任务时据此选择。")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink3)
                }
                .padding(.horizontal, 8)
            }
        }
    }

    private var modelGroup: some View {
        MochySettingsGroup(title: "模型") {
            VStack(alignment: .leading, spacing: 8) {
                pickerButtonRow(
                    title: "对话模型",
                    value: selectedModelObj?.name ?? (modelID.isEmpty ? "请选择模型" : modelID),
                    isWarning: modelID.isEmpty || (selectedModelObj?.available == false),
                    action: onOpenModelPicker
                )

                pickerButtonRow(
                    title: "默认画图模型",
                    value: imageModelID.isEmpty
                        ? "跟随全局默认"
                        : (allModels.first(where: { $0.id == imageModelID })?.name ?? imageModelID),
                    isWarning: false,
                    action: onOpenImageModelPicker
                )

                VStack(alignment: .leading, spacing: 8) {
                    Text("思考档位").font(MochyFont.body).foregroundStyle(tokens.ink)
                    if availableThinkingLevels.isEmpty {
                        Text("该模型无可选思考档位。")
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.ink3)
                    } else {
                        ScrollView(.horizontal, showsIndicators: false) {
                            HStack(spacing: 6) {
                                thinkingChip(value: "", label: "自动")
                                ForEach(availableThinkingLevels, id: \.self) { lv in
                                    thinkingChip(value: lv, label: lv)
                                }
                            }
                        }
                    }
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 6)
            }
        }
    }

    private func thinkingChip(value: String, label: String) -> some View {
        let sel = thinking == value
        return Button(label) {
            thinking = value
            onDetentFeedback()
        }
        .font(sel ? MochyFont.captionMedium : MochyFont.caption)
        .foregroundStyle(sel ? tokens.accentInk : tokens.ink2)
        .padding(.horizontal, 10)
        .frame(minHeight: 32)
        .background(RoundedRectangle(cornerRadius: 6, style: .continuous).fill(sel ? tokens.accentFill1 : tokens.fill1))
        .buttonStyle(.plain)
    }

    private func pickerButtonRow(title: String, value: String, isWarning: Bool, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            HStack {
                Text(title).font(MochyFont.body).foregroundStyle(tokens.ink)
                Spacer(minLength: 8)
                Text(value)
                    .font(MochyFont.body)
                    .foregroundStyle(isWarning ? tokens.warnInk : tokens.ink2)
                    .lineLimit(1)
                MochyHugeicon(.chevronRight, size: 16).foregroundStyle(tokens.ink3)
            }
            .padding(.horizontal, 10)
            .frame(minHeight: 46)
        }
        .buttonStyle(MochyFlatRowButtonStyle(cornerRadius: 8))
    }
}
