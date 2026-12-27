import MochyCore
import SwiftUI

/// Section 7 — 网页搜索 (`SET-07`):
/// Exact 5 Web groups (`搜索方式`, `搜索模型`, `搜索提供商`, `抓取方式`, `抓取提供商`)
/// with in-place disabled veiling, immediate save, and shared write-only provider API keys.
struct SettingsWebSearchPage: View {
    @Environment(SettingsAdminStore.self) private var store
    @Environment(AppNavigationRouter.self) private var router
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.dismiss) private var dismiss
    @State private var busy = false
    @State private var pickingSearchProvider = false
    @State private var pickingFetchProvider = false
    @State private var saveError: String?

    private var settings: WebSearchSettings? { store.searchSettings }
    private var effectiveBusy: Bool { busy || router.settingsDrafts.isSubmitting(for: .webSearch) }
    private var hasUnsavedKeyDraft: Bool { router.settingsDrafts.isDirty(for: .webSearch) }

    private var effectiveMethod: SearchMethod {
        if pickingSearchProvider { return .provider }
        return settings?.method ?? .auto
    }

    private var effectiveFetchMethod: FetchMethod {
        if pickingFetchProvider { return .provider }
        return settings?.fetchMethod ?? .auto
    }

    var body: some View {
        SettingsSubPageShell(
            "网页搜索",
            isDirty: hasUnsavedKeyDraft,
            onBack: {
                if hasUnsavedKeyDraft {
                    let navRouter = router
                    navRouter.requestDiscardSettingsSlot(.webSearch) { [weak navRouter] in
                        guard let navRouter else { return }
                        if navRouter.settingsPath.last == .section(.search) {
                            navRouter.settingsPath.removeLast()
                        }
                    }
                } else {
                    dismiss()
                }
            }
        ) {
            ScrollView {
                VStack(alignment: .leading, spacing: 28) {
                    if let settings {
                        searchMethodGroup(settings)
                        searchModelGroup(settings)
                        WebSearchProviderKeyGroupView(
                            title: "搜索提供商",
                            providers: settings.providers,
                            chosen: settings.provider,
                            savedKeys: settings.keys,
                            isActive: effectiveMethod == .provider,
                            isBusy: effectiveBusy,
                            onChoose: { provider in
                                tactile.branchSwitchTick()
                                Task {
                                    let ok = await commitUpdate(method: .provider, provider: provider)
                                    if ok { pickingSearchProvider = false }
                                }
                            },
                            onSaveKey: { provider, key, expectedDraft in
                                await commitProviderKeyUpdate(
                                    provider: provider,
                                    key: key,
                                    expectedDraft: expectedDraft
                                )
                            }
                        )

                        fetchMethodGroup(settings)

                        WebSearchProviderKeyGroupView(
                            title: "抓取提供商",
                            providers: settings.fetchProviders,
                            chosen: settings.fetchProvider,
                            savedKeys: settings.keys,
                            isActive: effectiveFetchMethod == .provider,
                            isBusy: effectiveBusy,
                            onChoose: { provider in
                                tactile.branchSwitchTick()
                                Task {
                                    let ok = await commitUpdate(fetchMethod: .provider, fetchProvider: provider)
                                    if ok { pickingFetchProvider = false }
                                }
                            },
                            onSaveKey: { provider, key, expectedDraft in
                                await commitProviderKeyUpdate(
                                    provider: provider,
                                    key: key,
                                    expectedDraft: expectedDraft
                                )
                            }
                        )

                        if let saveError, !saveError.isEmpty {
                            SettingsBannerView(text: saveError, tone: .danger)
                        }
                    } else if let error = store.errorMessage, !error.isEmpty {
                        SettingsBannerView(text: error, tone: .danger)
                    } else {
                        HStack {
                            Spacer()
                            ProgressView().tint(tokens.ink3)
                            Spacer()
                        }
                        .padding(.vertical, 40)
                    }
                }
                .frame(maxWidth: 672, alignment: .leading)
                .padding(.horizontal, 16)
                .padding(.top, 4)
                .padding(.bottom, 40)
                .frame(maxWidth: .infinity)
            }
            .refreshable {
                await store.loadWebSearchSettings()
            }
        }
        .task {
            async let searchTask: Void = store.loadWebSearchSettings()
            async let modelsTask: Void = store.loadModelsBundle()
            await searchTask
            await modelsTask
        }
    }

    private func searchMethodGroup(_ settings: WebSearchSettings) -> some View {
        let note = settings.deployment.isEmpty
            ? "部署未配置默认提供商，自动方式将使用当前对话模型自带的搜索"
            : "部署默认：\(Self.providerDisplayName(settings.deployment))"

        return MochySettingsGroup(title: "搜索方式", note: note) {
            radioRow(
                title: "自动",
                subtitle: "用部署配置的提供商，没有时用当前对话模型自带的搜索",
                selected: effectiveMethod == .auto,
                disabled: effectiveBusy
            ) { chooseSearchMethod(.auto) }

            radioRow(
                title: "模型搜索",
                subtitle: "由一个模型用它自带的搜索去搜",
                selected: effectiveMethod == .model,
                disabled: effectiveBusy
            ) { chooseSearchMethod(.model) }

            radioRow(
                title: "搜索提供商",
                subtitle: "用你自己的 API Key 调用托管搜索服务",
                selected: effectiveMethod == .provider,
                disabled: effectiveBusy
            ) { chooseSearchMethod(.provider) }
        }
    }

    private func searchModelGroup(_ settings: WebSearchSettings) -> some View {
        let active = effectiveMethod == .model
        let modelGone = !settings.model.isEmpty
            && !store.isLoadingModels
            && !store.models.isEmpty
            && !store.models.contains(where: { $0.id == settings.model })

        return MochySettingsGroup(title: "搜索模型") {
            VStack(alignment: .leading, spacing: 2) {
                radioRow(
                    title: "当前对话的模型",
                    subtitle: nil,
                    selected: settings.model.isEmpty,
                    disabled: effectiveBusy || !active
                ) {
                    guard !settings.model.isEmpty else { return }
                    tactile.branchSwitchTick()
                    Task { await commitUpdate(model: "") }
                }

                ForEach(store.models) { model in
                    radioRow(
                        title: model.name.isEmpty ? model.id : model.name,
                        subtitle: nil,
                        selected: settings.model == model.id,
                        disabled: effectiveBusy || !active
                    ) {
                        guard settings.model != model.id else { return }
                        tactile.branchSwitchTick()
                        Task { await commitUpdate(model: model.id) }
                    }
                }

                if modelGone {
                    Text("指定的模型已删除，请重新选择。")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.dangerInk)
                        .padding(.horizontal, 10)
                        .padding(.top, 6)
                }
            }
            .opacity(active ? 1 : 0.5)
        }
    }

    private func fetchMethodGroup(_ settings: WebSearchSettings) -> some View {
        let note = settings.deploymentFetch.isEmpty
            ? "部署未配置抓取提供商，自动方式将由服务端直接抓取"
            : "部署默认：\(Self.providerDisplayName(settings.deploymentFetch))"

        return MochySettingsGroup(title: "抓取方式", note: note) {
            radioRow(
                title: "自动",
                subtitle: "用部署配置的抓取提供商，没有时由服务端直接抓取",
                selected: effectiveFetchMethod == .auto,
                disabled: effectiveBusy
            ) { chooseFetchMethod(.auto) }

            radioRow(
                title: "直接抓取",
                subtitle: "总由服务端直接抓取网页",
                selected: effectiveFetchMethod == .direct,
                disabled: effectiveBusy
            ) { chooseFetchMethod(.direct) }

            radioRow(
                title: "抓取提供商",
                subtitle: "用你自己的 API Key 调用托管抓取服务",
                selected: effectiveFetchMethod == .provider,
                disabled: effectiveBusy
            ) { chooseFetchMethod(.provider) }
        }
    }

    private func chooseSearchMethod(_ method: SearchMethod) {
        guard !effectiveBusy, method != effectiveMethod else { return }
        tactile.branchSwitchTick()
        if method == .provider && (settings?.provider.isEmpty ?? true) {
            pickingSearchProvider = true
            return
        }
        pickingSearchProvider = false
        Task { await commitUpdate(method: method) }
    }

    private func chooseFetchMethod(_ method: FetchMethod) {
        guard !effectiveBusy, method != effectiveFetchMethod else { return }
        tactile.branchSwitchTick()
        if method == .provider && (settings?.fetchProvider.isEmpty ?? true) {
            pickingFetchProvider = true
            return
        }
        pickingFetchProvider = false
        Task { await commitUpdate(fetchMethod: method) }
    }

    private func commitProviderKeyUpdate(
        provider: String,
        key: String,
        expectedDraft: String
    ) async -> Bool {
        let ok = await commitUpdate(keys: [provider: key])
        if ok {
            router.settingsDrafts.clearWebSearchKeyIfUnchanged(
                for: provider,
                expectedValue: expectedDraft
            )
        }
        return ok
    }

    @discardableResult
    private func commitUpdate(
        method: SearchMethod? = nil,
        model: String? = nil,
        provider: String? = nil,
        fetchMethod: FetchMethod? = nil,
        fetchProvider: String? = nil,
        keys: [String: String]? = nil
    ) async -> Bool {
        guard let current = settings, !effectiveBusy else { return false }
        busy = true
        let submitToken = router.settingsDrafts.beginSubmitting(for: .webSearch)
        saveError = nil
        defer {
            busy = false
            router.settingsDrafts.endSubmitting(submitToken, for: .webSearch)
        }
        do {
            let update = WebSearchSettingsUpdate(
                method: method ?? current.method,
                model: model ?? current.model,
                provider: provider ?? current.provider,
                fetchMethod: fetchMethod ?? current.fetchMethod,
                fetchProvider: fetchProvider ?? current.fetchProvider,
                keys: keys
            )
            try await store.updateWebSearchSettings(update)
            if keys != nil { tactile.runEnded(succeeded: true) }
            return true
        } catch {
            saveError = error.localizedDescription.isEmpty ? "未能保存" : error.localizedDescription
            tactile.runEnded(succeeded: false)
            return false
        }
    }

    private func radioRow(
        title: String,
        subtitle: String?,
        selected: Bool,
        disabled: Bool,
        action: @escaping () -> Void
    ) -> some View {
        Button(action: action) {
            HStack(spacing: 12) {
                VStack(alignment: .leading, spacing: 2) {
                    Text(title)
                        .font(MochyFont.body)
                        .foregroundStyle(tokens.ink)
                    if let subtitle, !subtitle.isEmpty {
                        Text(subtitle)
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.ink2)
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)

                MochyHugeicon(.check, size: 16)
                    .foregroundStyle(tokens.accent)
                    .opacity(selected ? 1 : 0)
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 8)
            .frame(minHeight: 46, alignment: .leading)
        }
        .buttonStyle(MochyFlatRowButtonStyle(cornerRadius: 8))
        .disabled(disabled)
    }

    static func providerDisplayName(_ raw: String) -> String {
        switch raw.lowercased() {
        case "brave": "Brave"
        case "deepseek": "DeepSeek"
        case "exa": "Exa"
        case "firecrawl": "Firecrawl"
        case "jina": "Jina"
        case "tavily": "Tavily"
        default: raw
        }
    }
}
