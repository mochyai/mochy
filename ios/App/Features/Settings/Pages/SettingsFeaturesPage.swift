import MochyCore
import SwiftUI

/// Section 2 — 功能 (`SET-02` + `SET-IOS-02` + `SET-IOS-03`).
struct SettingsFeaturesPage: View {
    let onOpenRouting: () -> Void

    @Environment(PreferencesStore.self) private var prefs
    @Environment(SettingsAdminStore.self) private var settingsAdminStore
    @Environment(AppDeviceController.self) private var deviceController
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @State private var activePicker: ModelPickerTarget?
    @State private var featureError: String?
    @State private var isSavingServerPref = false

    private enum ModelPickerTarget: String, Identifiable {
        case memory
        case titleSummary
        case defaultImage

        var id: String { rawValue }
    }

    private var models: [CatalogModel] { settingsAdminStore.models }

    var body: some View {
        SettingsSubPageShell("功能") {
            ScrollView {
                VStack(alignment: .leading, spacing: 28) {
                    aiCapabilitiesGroup
                    routingGroup
                    SettingsFeaturesDeviceAndPrivacyGroups(
                        isSavingServerPref: isSavingServerPref,
                        onNotificationError: { featureError = $0 },
                        onServerSave: { op in
                            Task { await runServerSave(op) }
                        }
                    )

                    if let featureError, !featureError.isEmpty {
                        SettingsBannerView(text: featureError, tone: .danger)
                    }
                }
                .frame(maxWidth: 672, alignment: .leading)
                .padding(.horizontal, 16)
                .padding(.top, 4)
                .padding(.bottom, 40)
                .frame(maxWidth: .infinity)
            }
            .refreshable {
                await loadData()
            }
        }
        .task {
            await loadData()
        }
        .sheet(item: $activePicker) { target in
            modelPickerSheet(for: target)
        }
    }

    private var aiCapabilitiesGroup: some View {
        let memoryEnabled = prefs.memoryEnabled
        let titleEnabled = prefs.titleSummaryEnabled

        return MochySettingsGroup(title: "智能与能力") {
            serverSwitchRow(
                title: "Agent 记忆",
                subtitle: "跨对话记住你的偏好与重要上下文。",
                isOn: memoryEnabled
            ) { newVal in
                try await prefs.setMemoryEnabled(newVal)
            }

            veiledModelRow(
                title: "记忆整理模型",
                subtitle: memoryModelSubtitle(enabled: memoryEnabled),
                valueText: resolvedModelLabel(prefs.memoryModel, defaultFallback: memoryDefaultLabel),
                isVeiled: !memoryEnabled,
                isWarning: memoryEnabled && isSelectedModelUnavailable(prefs.memoryModel)
            ) {
                activePicker = .memory
            }

            serverSwitchRow(
                title: "会话标题总结",
                subtitle: "首轮对话自动生成标题，后续随话题演进自动更新。",
                isOn: titleEnabled
            ) { newVal in
                try await prefs.setTitleSummaryEnabled(newVal)
            }

            veiledModelRow(
                title: "标题总结模型",
                subtitle: titleEnabled ? "留空则跟随当前对话模型。" : "开启会话标题总结后可选",
                valueText: resolvedModelLabel(prefs.titleSummaryModel, defaultFallback: "默认"),
                isVeiled: !titleEnabled,
                isWarning: titleEnabled && isSelectedModelUnavailable(prefs.titleSummaryModel)
            ) {
                activePicker = .titleSummary
            }

            veiledModelRow(
                title: "默认画图模型",
                subtitle: "Agent 画图时默认使用的模型；留空则自动选用首个可用模型。",
                valueText: resolvedModelLabel(prefs.defaultImageModel, defaultFallback: "自动"),
                isVeiled: false,
                isWarning: isSelectedModelUnavailable(prefs.defaultImageModel)
            ) {
                activePicker = .defaultImage
            }
        }
    }

    private var routingGroup: some View {
        MochySettingsGroup(title: "渠道与路由") {
            Button {
                tactile.branchSwitchTick()
                onOpenRouting()
            } label: {
                HStack(spacing: 12) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text("渠道切换与路由策略")
                            .font(MochyFont.body)
                            .foregroundStyle(tokens.ink)
                        Text("失败切换方式、缓存粘性与首字超时默认策略")
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.ink2)
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)

                    HStack(spacing: 4) {
                        Text(prefs.manualChannelSwitch ? "手动切换" : "自动切换")
                            .font(MochyFont.body)
                            .foregroundStyle(tokens.ink2)
                        MochyHugeicon(.chevronRight, size: 16)
                            .foregroundStyle(tokens.ink3)
                    }
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 8)
                .frame(minHeight: 54, alignment: .leading)
            }
            .buttonStyle(MochyFlatRowButtonStyle(cornerRadius: 8))
        }
    }

    private func serverSwitchRow(
        title: String,
        subtitle: String,
        isOn: Bool,
        action: @escaping (Bool) async throws -> Void
    ) -> some View {
        HStack(spacing: 12) {
            VStack(alignment: .leading, spacing: 2) {
                Text(title).font(MochyFont.body).foregroundStyle(tokens.ink)
                Text(subtitle).font(MochyFont.caption).foregroundStyle(tokens.ink2)
            }
            .frame(maxWidth: .infinity, alignment: .leading)

            MochySwitchView(
                isOn: Binding(
                    get: { isOn },
                    set: { newVal in
                        tactile.modeToggle()
                        Task { await runServerSave { try await action(newVal) } }
                    }
                ),
                isDisabled: isSavingServerPref
            )
            .accessibilityLabel(title)
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 6)
        .frame(minHeight: 56)
    }

    private func veiledModelRow(
        title: String,
        subtitle: String,
        valueText: String,
        isVeiled: Bool,
        isWarning: Bool,
        action: @escaping () -> Void
    ) -> some View {
        Button {
            guard !isVeiled else { return }
            tactile.branchSwitchTick()
            action()
        } label: {
            HStack(spacing: 12) {
                VStack(alignment: .leading, spacing: 2) {
                    Text(title)
                        .font(MochyFont.body)
                        .foregroundStyle(isVeiled ? tokens.ink3 : tokens.ink)
                    Text(subtitle)
                        .font(MochyFont.caption)
                        .foregroundStyle(isWarning ? tokens.warnInk : (isVeiled ? tokens.ink3 : tokens.ink2))
                }
                .frame(maxWidth: .infinity, alignment: .leading)

                HStack(spacing: 4) {
                    Text(valueText)
                        .font(MochyFont.body)
                        .foregroundStyle(isVeiled ? tokens.ink3 : tokens.ink2)
                        .lineLimit(1)
                    MochyHugeicon(.chevronRight, size: 16).foregroundStyle(tokens.ink3)
                }
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 8)
            .frame(minHeight: 54, alignment: .leading)
            .opacity(isVeiled ? 0.6 : 1)
        }
        .buttonStyle(MochyFlatRowButtonStyle(cornerRadius: 8))
        .disabled(isVeiled || isSavingServerPref)
    }

    @ViewBuilder
    private func modelPickerSheet(for target: ModelPickerTarget) -> some View {
        switch target {
        case .memory:
            SettingsModelPickerSheet(
                title: "记忆整理模型",
                models: models.filter(\.outputsText),
                selectedID: prefs.memoryModel,
                emptyOptionTitle: memoryDefaultLabel,
                emptyOptionSubtitle: "自动使用默认整理模型",
                onSelect: { chosen in
                    Task { await runServerSave { try await prefs.setMemoryModel(chosen) } }
                }
            )
        case .titleSummary:
            SettingsModelPickerSheet(
                title: "标题总结模型",
                models: models.filter(\.outputsText),
                selectedID: prefs.titleSummaryModel,
                emptyOptionTitle: "默认（跟随对话模型）",
                emptyOptionSubtitle: "使用当前对话的模型生成标题",
                onSelect: { chosen in
                    Task { await runServerSave { try await prefs.setTitleSummaryModel(chosen) } }
                }
            )
        case .defaultImage:
            SettingsModelPickerSheet(
                title: "默认画图模型",
                models: models.filter(\.outputsImage),
                selectedID: prefs.defaultImageModel,
                emptyOptionTitle: "自动",
                emptyOptionSubtitle: "自动选用首个可用的画图模型",
                onSelect: { chosen in
                    Task { await runServerSave { try await prefs.setDefaultImageModel(chosen) } }
                }
            )
        }
    }

    private func loadData() async {
        async let prefsTask: Bool = prefs.loadServerPreferences()
        async let modelsTask: Void = settingsAdminStore.loadModelsBundle()
        async let notifTask: Void = deviceController.refreshNotificationStatus()
        await modelsTask
        await notifTask
        if !(await prefsTask), let serverError = prefs.lastServerError, !serverError.isEmpty {
            featureError = serverError
        }
    }

    private func runServerSave(_ op: () async throws -> Void) async {
        featureError = nil
        isSavingServerPref = true
        defer { isSavingServerPref = false }
        do {
            try await op()
        } catch {
            featureError = "设置保存失败，请重试"
        }
    }

    private var memoryDefaultLabel: String {
        if !prefs.memoryDefaultModel.isEmpty {
            let name = models.first(where: { $0.id == prefs.memoryDefaultModel })?.name ?? prefs.memoryDefaultModel
            return "默认（\(name)）"
        }
        return "默认（跟随对话模型）"
    }

    private func memoryModelSubtitle(enabled: Bool) -> String {
        if !enabled { return "开启记忆后可选" }
        if !prefs.memoryRetryAt.isEmpty {
            return "记忆整理暂停中，将于 \(prefs.memoryRetryAt) 自动重试"
        }
        if isSelectedModelUnavailable(prefs.memoryModel) {
            return "当前所选模型暂无可用渠道"
        }
        return "用于后台整理与摘要记忆的模型。"
    }

    private func resolvedModelLabel(_ id: String, defaultFallback: String) -> String {
        guard !id.isEmpty else { return defaultFallback }
        if let found = models.first(where: { $0.id == id }) {
            return found.name.isEmpty ? found.id : found.name
        }
        return id
    }

    private func isSelectedModelUnavailable(_ id: String) -> Bool {
        guard !id.isEmpty, !models.isEmpty else { return false }
        guard let found = models.first(where: { $0.id == id }) else { return true }
        return !found.available
    }
}
