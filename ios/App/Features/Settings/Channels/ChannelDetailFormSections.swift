import MochyCore
import SwiftUI

/// Read-only official channel detail body inside `SettingsChannelDetailPage`.
struct OfficialChannelDetailView: View {
    let official: OfficialChannel

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        VStack(alignment: .leading, spacing: 20) {
            HStack(spacing: 12) {
                ChannelAvatarView(name: official.name, baseURL: nil, presetId: nil, isOfficial: true, size: 48)
                VStack(alignment: .leading, spacing: 4) {
                    HStack(spacing: 6) {
                        Text(official.name).font(MochyFont.heading).foregroundStyle(tokens.ink)
                        MochyBadgeView(official.label.isEmpty ? "官方" : official.label, tone: .accent)
                    }
                    Text("由本站提供，不可编辑或删除；可在渠道列表中调整顺序。")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink2)
                }
            }
            .padding(14)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(RoundedRectangle(cornerRadius: 12, style: .continuous).fill(tokens.fill1))

            if let balance = official.balance {
                MochySettingsGroup(title: "可用余额") {
                    HStack {
                        Text(String(format: "$%.2f", balance))
                            .font(MochyFont.displayXL.monospacedDigit())
                            .foregroundStyle(balance <= 0 ? tokens.warnInk : tokens.ink)
                        Spacer(minLength: 0)
                        if balance <= 0 { MochyBadgeView("余额用尽", tone: .warn) }
                    }
                    .padding(12)
                    .background(RoundedRectangle(cornerRadius: 10, style: .continuous).fill(tokens.fill1))
                }
            }

            MochySettingsGroup(title: "提供的模型（\(official.models.count)）") {
                ForEach(official.models, id: \.self) { modelID in
                    HStack(spacing: 10) {
                        ModelAvatarView(
                            entries: [AvatarEntry(kind: .model, modelId: modelID, displayName: modelID)],
                            size: .compact
                        )
                        Text(modelID).font(MochyFont.codeSmall).foregroundStyle(tokens.ink)
                        Spacer(minLength: 0)
                    }
                    .padding(.horizontal, 10)
                    .frame(minHeight: 42)
                }
            }
        }
    }
}

/// Editable channel connection, formats, endpoints, execution location, and routing override form.
struct ChannelConnectionFormView: View {
    let hasSavedApiKey: Bool
    let availableFormats: [String]
    let computers: [MachineInfo]

    @Binding var name: String
    @Binding var baseUrl: String
    @Binding var apiKeyDraft: String
    @Binding var clearKeyPending: Bool
    @Binding var selectedFormats: Set<String>
    @Binding var endpoints: [String: ProviderEndpoint]
    @Binding var executionMode: ProviderExecutionMode
    @Binding var machineId: String
    @Binding var routingStickyText: String
    @Binding var routingSlowText: String
    @Binding var routingTimeoutText: String
    @Binding var routingSlowAutoOverride: Int
    @Binding var showEndpointsSection: Bool
    @Binding var showRoutingSection: Bool
    let onFeedback: () -> Void

    @Environment(\.mochyTokens) private var tokens
    @FocusState private var focusedField: Field?

    private enum Field { case name, baseUrl, apiKey }

    var body: some View {
        MochySettingsGroup(title: "连接配置") {
            VStack(alignment: .leading, spacing: 14) {
                VStack(alignment: .leading, spacing: 6) {
                    Text("名称").font(MochyFont.caption).foregroundStyle(tokens.ink2)
                    MochySurfaceInputWell(isFocused: focusedField == .name) {
                        TextField("渠道名称", text: $name).focused($focusedField, equals: .name)
                    }
                }

                VStack(alignment: .leading, spacing: 6) {
                    Text("Base URL").font(MochyFont.caption).foregroundStyle(tokens.ink2)
                    MochySurfaceInputWell(isFocused: focusedField == .baseUrl) {
                        TextField("https://...", text: $baseUrl)
                            .font(MochyFont.code)
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                            .focused($focusedField, equals: .baseUrl)
                    }
                }

                VStack(alignment: .leading, spacing: 6) {
                    HStack {
                        Text("API Key").font(MochyFont.caption).foregroundStyle(tokens.ink2)
                        Spacer(minLength: 0)
                        if hasSavedApiKey && !clearKeyPending {
                            Button("清除 Key") { clearKeyPending = true; apiKeyDraft = "" }
                                .font(MochyFont.captionMedium)
                                .foregroundStyle(tokens.dangerInk)
                                .buttonStyle(.plain)
                        } else if clearKeyPending {
                            Text("保存后将清除 Key").font(MochyFont.caption).foregroundStyle(tokens.warnInk)
                        }
                    }
                    MochySurfaceInputWell(isFocused: focusedField == .apiKey) {
                        SecureField(
                            "",
                            text: $apiKeyDraft,
                            prompt: Text(hasSavedApiKey ? "已保存，输入新 Key 以替换" : "粘贴 API Key").foregroundStyle(tokens.ink3)
                        )
                        .font(MochyFont.code)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                        .focused($focusedField, equals: .apiKey)
                        .onChange(of: apiKeyDraft) { _, val in
                            if !val.isEmpty { clearKeyPending = false }
                        }
                    }
                }

                VStack(alignment: .leading, spacing: 6) {
                    Text("接口格式").font(MochyFont.caption).foregroundStyle(tokens.ink2)
                    LazyVGrid(columns: [GridItem(.adaptive(minimum: 135), spacing: 6)], spacing: 6) {
                        ForEach(availableFormats, id: \.self) { fmt in
                            let on = selectedFormats.contains(fmt)
                            Button {
                                if on { selectedFormats.remove(fmt) } else { selectedFormats.insert(fmt) }
                                onFeedback()
                            } label: {
                                HStack(spacing: 6) {
                                    MochyCheckboxView(isChecked: on)
                                    Text(fmt).font(MochyFont.codeSmall).foregroundStyle(tokens.ink).lineLimit(1)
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
                    ForEach(computers) { m in
                        let sel = machineId == m.id
                        Button { machineId = m.id } label: {
                            HStack(spacing: 8) {
                                StatusLampView(kind: m.online ? .ok : .idle, size: 6)
                                Text(m.name.isEmpty ? m.hostname : m.name).font(MochyFont.body).foregroundStyle(tokens.ink)
                                Spacer(minLength: 0)
                                if sel { MochyHugeicon(.check, size: 15).foregroundStyle(tokens.accent) }
                            }
                            .padding(.horizontal, 10)
                            .frame(minHeight: 40)
                        }
                        .buttonStyle(MochyFlatRowButtonStyle(isSelected: sel, cornerRadius: 8))
                    }
                }

                collapsibleEndpoints
                collapsibleRoutingOverride
            }
            .padding(.horizontal, 8)
        }
    }

    private var collapsibleEndpoints: some View {
        VStack(alignment: .leading, spacing: 8) {
            Button {
                withAnimation(MochyMotion.layout) { showEndpointsSection.toggle() }
            } label: {
                HStack(spacing: 6) {
                    MochyHugeicon(showEndpointsSection ? .chevronDown : .chevronRight, size: 14)
                        .foregroundStyle(tokens.ink3)
                    Text("自定义端点路径").font(MochyFont.captionMedium).foregroundStyle(tokens.ink2)
                    Spacer(minLength: 0)
                }
                .frame(minHeight: 36)
            }
            .buttonStyle(.plain)

            if showEndpointsSection {
                ForEach(Array(selectedFormats).sorted(), id: \.self) { fmt in
                    let binding = Binding<String>(
                        get: { endpoints[fmt]?.url ?? "" },
                        set: { next in
                            let trimmed = next.trimmingCharacters(in: .whitespacesAndNewlines)
                            if trimmed.isEmpty {
                                endpoints.removeValue(forKey: fmt)
                            } else {
                                endpoints[fmt] = ProviderEndpoint(mode: "full", url: trimmed)
                            }
                        }
                    )
                    VStack(alignment: .leading, spacing: 4) {
                        Text(fmt).font(MochyFont.metaMono).foregroundStyle(tokens.ink3)
                        MochySurfaceInputWell(isFocused: false) {
                            TextField("", text: binding, prompt: Text("留空使用默认路径").foregroundStyle(tokens.ink3))
                                .font(MochyFont.codeSmall)
                                .textInputAutocapitalization(.never)
                                .autocorrectionDisabled()
                        }
                    }
                }
            }
        }
    }

    private var collapsibleRoutingOverride: some View {
        VStack(alignment: .leading, spacing: 8) {
            Button {
                withAnimation(MochyMotion.layout) { showRoutingSection.toggle() }
            } label: {
                HStack(spacing: 6) {
                    MochyHugeicon(showRoutingSection ? .chevronDown : .chevronRight, size: 14)
                        .foregroundStyle(tokens.ink3)
                    Text("单渠道路由策略覆盖").font(MochyFont.captionMedium).foregroundStyle(tokens.ink2)
                    Spacer(minLength: 0)
                }
                .frame(minHeight: 36)
            }
            .buttonStyle(.plain)

            if showRoutingSection {
                VStack(alignment: .leading, spacing: 10) {
                    overrideField("缓存粘性窗口（秒，留空继承全局）", text: $routingStickyText)
                    overrideField("慢首字响应阈值（秒，留空继承全局）", text: $routingSlowText)
                    overrideField("首字超时红线（秒，留空继承全局）", text: $routingTimeoutText)
                    SettingsDisplayPillRow(
                        title: "慢首字处理方式",
                        subtitle: nil,
                        selection: $routingSlowAutoOverride,
                        options: [
                            PillToggleOption(value: 0, label: "继承"),
                            PillToggleOption(value: 1, label: "手动"),
                            PillToggleOption(value: 2, label: "自动"),
                        ]
                    )
                }
            }
        }
    }

    private func overrideField(_ label: String, text: Binding<String>) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(label).font(MochyFont.caption).foregroundStyle(tokens.ink3)
            MochySurfaceInputWell(isFocused: false) {
                TextField("", text: text, prompt: Text("继承全局").foregroundStyle(tokens.ink3))
                    .keyboardType(.numberPad)
                    .font(MochyFont.codeSmall)
            }
        }
    }
}
