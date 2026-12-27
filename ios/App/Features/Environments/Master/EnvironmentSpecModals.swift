import MochyCore
import SwiftUI

/// Rename, Upgrade Spec / Startup Script, and Create Workspace modal cards.
struct RenameEnvironmentModalCard: View {
    let target: EnvironmentRenameTarget
    let submitting: Bool
    let onCancel: () -> Void
    let onConfirm: (String) -> Void

    @Environment(\.mochyTokens) private var tokens
    @State private var value: String
    @FocusState private var focused: Bool

    init(
        target: EnvironmentRenameTarget,
        submitting: Bool,
        onCancel: @escaping () -> Void,
        onConfirm: @escaping (String) -> Void
    ) {
        self.target = target
        self.submitting = submitting
        self.onCancel = onCancel
        self.onConfirm = onConfirm
        self._value = State(initialValue: target.name)
    }

    private var trimmed: String {
        value.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    var body: some View {
        MochyWorkspacePlate(cornerRadius: 20) {
            VStack(alignment: .leading, spacing: 16) {
                Text(target.kind == .machine ? "重命名设备" : "重命名环境")
                    .font(MochyFont.heading)
                    .foregroundStyle(tokens.ink)

                MochySurfaceInputWell(isFocused: focused) {
                    TextField("输入新名称", text: $value)
                        .focused($focused)
                        .submitLabel(.done)
                        .onChange(of: value) { _, newValue in
                            if newValue.count > 64 { value = String(newValue.prefix(64)) }
                        }
                        .onSubmit {
                            if !trimmed.isEmpty && !submitting { onConfirm(trimmed) }
                        }
                }

                HStack(spacing: 10) {
                    Button("取消", action: onCancel)
                        .buttonStyle(MochyButtonStyle(.quiet, size: .md, fullWidth: true))
                        .disabled(submitting)

                    Button(submitting ? "保存中…" : "保存") {
                        onConfirm(trimmed)
                    }
                    .buttonStyle(MochyButtonStyle(.primary, size: .md, fullWidth: true))
                    .disabled(trimmed.isEmpty || submitting)
                }
            }
            .padding(20)
        }
        .frame(maxWidth: 360)
        .onAppear { focused = true }
    }
}

struct SpecStartupModalCard: View {
    let env: ContainerDetail
    let mode: EnvironmentSpecMode
    let availableTiers: [String]
    let availableProfiles: [String]
    let submitting: Bool
    let onCancel: () -> Void
    let onConfirm: (UpgradeEnvironmentSpecRequest) -> Void

    @Environment(\.mochyTokens) private var tokens
    @State private var selectedTier: String
    @State private var selectedProfile: String
    @State private var startupCmd: String
    @FocusState private var startupFocused: Bool

    init(
        env: ContainerDetail,
        mode: EnvironmentSpecMode,
        availableTiers: [String],
        availableProfiles: [String],
        submitting: Bool,
        onCancel: @escaping () -> Void,
        onConfirm: @escaping (UpgradeEnvironmentSpecRequest) -> Void
    ) {
        self.env = env
        self.mode = mode
        self.availableTiers = availableTiers
        self.availableProfiles = availableProfiles
        self.submitting = submitting
        self.onCancel = onCancel
        self.onConfirm = onConfirm
        self._selectedTier = State(initialValue: env.capabilityTier ?? availableTiers.first ?? "")
        self._selectedProfile = State(initialValue: env.profile ?? availableProfiles.first ?? "")
        self._startupCmd = State(initialValue: env.startupCmd ?? "")
    }

    private var showTierPicker: Bool { mode == .spec && availableTiers.count > 1 }
    private var showProfilePicker: Bool { mode == .spec && availableProfiles.count > 1 }

    var body: some View {
        MochyWorkspacePlate(cornerRadius: 20) {
            VStack(alignment: .leading, spacing: 16) {
                Text(mode == .spec ? "配置与规格" : "启动脚本设置")
                    .font(MochyFont.heading)
                    .foregroundStyle(tokens.ink)

                VStack(alignment: .leading, spacing: 12) {
                    if showTierPicker {
                        EnvironmentOptionMenuRow(
                            title: "规格档位",
                            selection: $selectedTier,
                            options: availableTiers,
                            labelFor: { $0 }
                        )
                    }

                    if showProfilePicker {
                        EnvironmentOptionMenuRow(
                            title: "资源配置",
                            selection: $selectedProfile,
                            options: availableProfiles,
                            labelFor: EnvironmentDisplay.formatProfileLabel
                        )
                    }

                    VStack(alignment: .leading, spacing: 6) {
                        Text("启动命令（唤醒时执行）")
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.ink2)

                        ZStack(alignment: .topLeading) {
                            if startupCmd.isEmpty {
                                Text("例如：~/.mochy/on-start.sh")
                                    .font(MochyFont.codeSmall)
                                    .foregroundStyle(tokens.ink3)
                                    .padding(.horizontal, 12)
                                    .padding(.vertical, 10)
                                    .allowsHitTesting(false)
                            }
                            TextEditor(text: $startupCmd)
                                .font(MochyFont.codeSmall)
                                .foregroundStyle(tokens.ink)
                                .scrollContentBackground(.hidden)
                                .focused($startupFocused)
                                .padding(.horizontal, 8)
                                .padding(.vertical, 4)
                                .frame(height: 82)
                        }
                        .background(
                            RoundedRectangle(cornerRadius: 8, style: .continuous)
                                .fill(startupFocused ? tokens.field : tokens.fill1)
                        )
                        .overlay {
                            if startupFocused {
                                RoundedRectangle(cornerRadius: 8, style: .continuous)
                                    .strokeBorder(tokens.mark, lineWidth: 1.5)
                            }
                        }
                    }
                }

                HStack(spacing: 10) {
                    Button("取消", action: onCancel)
                        .buttonStyle(MochyButtonStyle(.quiet, size: .md, fullWidth: true))
                        .disabled(submitting)

                    Button(submitting ? "保存中…" : "应用") {
                        var req = UpgradeEnvironmentSpecRequest()
                        if mode == .spec {
                            if showTierPicker && !selectedTier.isEmpty { req.capabilityTier = selectedTier }
                            if showProfilePicker && !selectedProfile.isEmpty { req.profile = selectedProfile }
                        }
                        req.startupCmd = startupCmd.trimmingCharacters(in: .whitespacesAndNewlines)
                        onConfirm(req)
                    }
                    .buttonStyle(MochyButtonStyle(.primary, size: .md, fullWidth: true))
                    .disabled(submitting)
                }
            }
            .padding(20)
        }
        .frame(maxWidth: 360)
    }
}

struct CreateWorkspaceModalCard: View {
    let placeholderName: String
    let availableTiers: [String]
    let availableProfiles: [String]
    let submitting: Bool
    let onCancel: () -> Void
    let onConfirm: (CreateEnvironmentRequest) -> Void

    @Environment(\.mochyTokens) private var tokens
    @State private var name: String = ""
    @State private var selectedTier: String
    @State private var selectedProfile: String
    @FocusState private var nameFocused: Bool

    init(
        placeholderName: String,
        availableTiers: [String],
        availableProfiles: [String],
        submitting: Bool,
        onCancel: @escaping () -> Void,
        onConfirm: @escaping (CreateEnvironmentRequest) -> Void
    ) {
        self.placeholderName = placeholderName
        self.availableTiers = availableTiers
        self.availableProfiles = availableProfiles
        self.submitting = submitting
        self.onCancel = onCancel
        self.onConfirm = onConfirm
        self._selectedTier = State(initialValue: availableTiers.first ?? "")
        self._selectedProfile = State(initialValue: availableProfiles.first ?? "")
    }

    var body: some View {
        MochyWorkspacePlate(cornerRadius: 20) {
            VStack(alignment: .leading, spacing: 16) {
                Text("新建工作区")
                    .font(MochyFont.heading)
                    .foregroundStyle(tokens.ink)

                VStack(alignment: .leading, spacing: 12) {
                    VStack(alignment: .leading, spacing: 6) {
                        Text("名称（可选）")
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.ink2)

                        MochySurfaceInputWell(isFocused: nameFocused) {
                            TextField(placeholderName, text: $name)
                                .focused($nameFocused)
                                .onChange(of: name) { _, newValue in
                                    if newValue.count > 64 { name = String(newValue.prefix(64)) }
                                }
                        }
                    }

                    if availableTiers.count > 1 {
                        EnvironmentOptionMenuRow(
                            title: "规格档位",
                            selection: $selectedTier,
                            options: availableTiers,
                            labelFor: { $0 }
                        )
                    }

                    if availableProfiles.count > 1 {
                        EnvironmentOptionMenuRow(
                            title: "资源配置",
                            selection: $selectedProfile,
                            options: availableProfiles,
                            labelFor: EnvironmentDisplay.formatProfileLabel
                        )
                    }
                }

                HStack(spacing: 10) {
                    Button("取消", action: onCancel)
                        .buttonStyle(MochyButtonStyle(.quiet, size: .md, fullWidth: true))
                        .disabled(submitting)

                    Button(submitting ? "创建中…" : "创建工作区") {
                        let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
                        let req = CreateEnvironmentRequest(
                            name: trimmed.isEmpty ? nil : trimmed,
                            trust: .personal,
                            persistent: true,
                            confirmAdditionalPersistent: true,
                            profile: availableProfiles.count > 1 ? selectedProfile : nil,
                            capabilityTier: availableTiers.count > 1 ? selectedTier : nil
                        )
                        onConfirm(req)
                    }
                    .buttonStyle(MochyButtonStyle(.primary, size: .md, fullWidth: true))
                    .disabled(submitting)
                }
            }
            .padding(20)
        }
        .frame(maxWidth: 360)
    }
}

private struct EnvironmentOptionMenuRow: View {
    let title: String
    @Binding var selection: String
    let options: [String]
    let labelFor: (String) -> String

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(title)
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink2)

            Menu {
                ForEach(options, id: \.self) { option in
                    Button {
                        selection = option
                    } label: {
                        HStack {
                            Text(labelFor(option))
                            if selection == option {
                                MochyHugeicon(.check, size: 14)
                            }
                        }
                    }
                }
            } label: {
                HStack {
                    Text(labelFor(selection))
                        .font(MochyFont.body)
                        .foregroundStyle(tokens.ink)
                    Spacer(minLength: 8)
                    MochyHugeicon(.chevronDown, size: 14)
                        .foregroundStyle(tokens.ink3)
                }
                .padding(.horizontal, 12)
                .frame(minHeight: 40)
                .background(
                    RoundedRectangle(cornerRadius: 8, style: .continuous)
                        .fill(tokens.fill1)
                )
            }
        }
    }
}
