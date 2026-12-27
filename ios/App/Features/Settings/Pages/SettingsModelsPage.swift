import MochyCore
import SwiftUI

/// Section 5 — 模型 (`SET-05` Level 1): catalog models list with `ModelAvatarView`,
/// route preview summary, chat/image filter, search, reorder, reset, and `+ 添加模型`.
struct SettingsModelsPage: View {
    enum CategoryFilter: String, Hashable, Sendable {
        case chat
        case image
    }

    let onAddModel: () -> Void
    let onSelectModel: (String) -> Void

    @Environment(SettingsAdminStore.self) private var store
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @State private var category: CategoryFilter = .chat
    @State private var searchText = ""
    @State private var isReordering = false
    @State private var showResetConfirm = false
    @State private var isResetting = false
    @State private var actionError: String?
    @FocusState private var isSearchFocused: Bool

    private var chatModels: [CatalogModel] { store.models.filter { !$0.isPureImageModel } }
    private var imageModels: [CatalogModel] { store.models.filter(\.isPureImageModel) }
    private var hasBothCategories: Bool { !chatModels.isEmpty && !imageModels.isEmpty }
    private var trimmedSearch: String { searchText.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() }

    private var displayedModels: [CatalogModel] {
        if !trimmedSearch.isEmpty {
            return store.models.filter {
                $0.name.lowercased().contains(trimmedSearch)
                    || $0.id.lowercased().contains(trimmedSearch)
                    || $0.description.lowercased().contains(trimmedSearch)
            }
        }
        guard hasBothCategories else { return store.models }
        return category == .chat ? chatModels : imageModels
    }

    var body: some View {
        SettingsSubPageShell("模型") {
            Button {
                tactile.modeToggle()
                onAddModel()
            } label: {
                HStack(spacing: 4) {
                    MochyHugeicon(.plus, size: 14)
                    Text("添加模型")
                }
            }
            .buttonStyle(MochyButtonStyle(.quiet, size: .sm))
        } content: {
            ZStack {
                ScrollView {
                    VStack(alignment: .leading, spacing: 20) {
                        if hasBothCategories {
                            PillToggleView(
                                selection: Binding(
                                    get: { category },
                                    set: {
                                        category = $0
                                        tactile.branchSwitchTick()
                                    }
                                ),
                                options: [
                                    PillToggleOption(value: CategoryFilter.chat, label: "对话 \(chatModels.count)"),
                                    PillToggleOption(value: CategoryFilter.image, label: "画图 \(imageModels.count)"),
                                ],
                                isDisabled: !trimmedSearch.isEmpty
                            )
                            .frame(maxWidth: 240)
                            .padding(.horizontal, 4)
                        }

                        if store.models.count > 8 {
                            MochySurfaceInputWell(isFocused: isSearchFocused) {
                                HStack(spacing: 8) {
                                    MochyHugeicon(.search, size: 15).foregroundStyle(tokens.ink3)
                                    TextField("", text: $searchText, prompt: Text("搜索模型").foregroundStyle(tokens.ink3))
                                        .textInputAutocapitalization(.never)
                                        .autocorrectionDisabled()
                                        .focused($isSearchFocused)
                                }
                            }
                        }

                        if let err = actionError ?? store.errorMessage, !err.isEmpty {
                            SettingsBannerView(text: err, tone: .danger)
                        }

                        if store.isLoadingModels && store.models.isEmpty {
                            HStack { Spacer(); ProgressView().tint(tokens.ink3); Spacer() }
                                .padding(.vertical, 40)
                        } else if displayedModels.isEmpty {
                            emptyState
                        } else {
                            modelListGroup
                        }

                        if !store.models.isEmpty {
                            VStack(alignment: .leading, spacing: 6) {
                                Button("重置模型列表") {
                                    tactile.modeToggle()
                                    showResetConfirm = true
                                }
                                .buttonStyle(MochyButtonStyle(.danger, size: .lg))

                                Text("恢复系统默认模型目录与顺序。")
                                    .font(MochyFont.caption)
                                    .foregroundStyle(tokens.ink3)
                            }
                            .padding(.horizontal, 8)
                            .padding(.top, 8)
                        }
                    }
                    .frame(maxWidth: 672, alignment: .leading)
                    .padding(.horizontal, 16)
                    .padding(.top, 4)
                    .padding(.bottom, 40)
                    .frame(maxWidth: .infinity)
                }
                .refreshable {
                    await store.loadModelsBundle()
                }

                if showResetConfirm {
                    MochyConfirmDialog(
                        title: "重置模型列表？",
                        message: "将恢复默认模型目录与排序，未绑定渠道的自建模型会被清理。",
                        confirmLabel: "重置",
                        isDestructive: true,
                        isBusy: isResetting,
                        onCancel: { showResetConfirm = false },
                        onConfirm: { Task { await performReset() } }
                    )
                }
            }
        }
        .task {
            async let m: Void = store.loadModelsBundle()
            async let c: Void = store.loadChannelsBundle()
            await m
            await c
        }
    }

    private var modelListGroup: some View {
        let canReorder = trimmedSearch.isEmpty && displayedModels.count > 1
        return MochySettingsGroup(title: "目录模型（\(displayedModels.count)）") {
            ForEach(Array(displayedModels.enumerated()), id: \.element.id) { index, model in
                modelRow(model, index: index, total: displayedModels.count, canReorder: canReorder)
            }
        }
    }

    private func modelRow(
        _ model: CatalogModel,
        index: Int,
        total: Int,
        canReorder: Bool
    ) -> some View {
        let routeSummary = routeSummaryText(for: model)
        return HStack(spacing: 4) {
            if canReorder {
                VStack(spacing: 0) {
                    Button {
                        Task { await moveModel(from: index, offset: -1) }
                    } label: {
                        MochyHugeicon(.chevronUp, size: 12)
                            .foregroundStyle(index > 0 ? tokens.ink2 : tokens.ink3.opacity(0.35))
                            .frame(width: 24, height: 20)
                    }
                    .buttonStyle(.plain)
                    .disabled(index == 0 || isReordering)

                    Button {
                        Task { await moveModel(from: index, offset: 1) }
                    } label: {
                        MochyHugeicon(.chevronDown, size: 12)
                            .foregroundStyle(index < total - 1 ? tokens.ink2 : tokens.ink3.opacity(0.35))
                            .frame(width: 24, height: 20)
                    }
                    .buttonStyle(.plain)
                    .disabled(index >= total - 1 || isReordering)
                }
            }

            Button {
                tactile.branchSwitchTick()
                onSelectModel(model.catalogId)
            } label: {
                HStack(spacing: 12) {
                    ModelAvatarView(
                        entries: [AvatarEntry(kind: .model, modelId: model.id, displayName: model.name)],
                        size: .list
                    )

                    VStack(alignment: .leading, spacing: 3) {
                        Text(model.name.isEmpty ? model.id : model.name)
                            .font(MochyFont.body)
                            .foregroundStyle(tokens.ink)
                            .lineLimit(1)

                        HStack(spacing: 5) {
                            if !model.available {
                                MochyHugeicon(.alertCircle, size: 12).foregroundStyle(tokens.warnInk)
                                Text("暂无可用渠道")
                                    .font(MochyFont.caption)
                                    .foregroundStyle(tokens.warnInk)
                            } else {
                                Text(routeSummary)
                                    .font(MochyFont.caption)
                                    .foregroundStyle(tokens.ink2)
                                    .lineLimit(1)
                            }
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)

                    if model.isPureImageModel {
                        MochyBadgeView("画图", tone: .neutral)
                    } else if let cw = model.contextWindow, cw > 0 {
                        MochyBadgeView(Self.formatContextWindow(cw), tone: .neutral)
                    }

                    MochyHugeicon(.chevronRight, size: 16).foregroundStyle(tokens.ink3)
                }
                .padding(.vertical, 10)
                .padding(.leading, canReorder ? 2 : 10)
                .padding(.trailing, 10)
                .frame(minHeight: 56, alignment: .leading)
            }
            .buttonStyle(MochyFlatRowButtonStyle(cornerRadius: 8))
        }
    }

    private var emptyState: some View {
        VStack(spacing: 10) {
            MochyHugeicon(.boxes, size: 30).foregroundStyle(tokens.ink3)
            Text(trimmedSearch.isEmpty ? "还没有模型" : "没有匹配的模型")
                .font(MochyFont.bodyMedium)
                .foregroundStyle(tokens.ink2)
            if trimmedSearch.isEmpty {
                Button {
                    onAddModel()
                } label: {
                    HStack(spacing: 6) {
                        MochyHugeicon(.plus, size: 14)
                        Text("添加模型")
                    }
                }
                .buttonStyle(MochyButtonStyle(.quiet, size: .md))
            }
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 36)
    }

    private func routeSummaryText(for model: CatalogModel) -> String {
        let linkedChannels = store.channels
            .filter { $0.enabled && $0.bindings.contains(where: { $0.modelId == model.id }) }
            .map(\.name)
        let officialNames = store.officialChannels
            .filter { !$0.isExhausted && $0.models.contains(model.id) }
            .map(\.name)
        let all = linkedChannels + officialNames
        if all.isEmpty { return model.id }
        return all.prefix(3).joined(separator: " → ")
    }

    private func moveModel(from index: Int, offset: Int) async {
        let target = index + offset
        guard displayedModels.indices.contains(index), displayedModels.indices.contains(target) else { return }
        actionError = nil
        isReordering = true
        defer { isReordering = false }
        let a = displayedModels[index].catalogId
        let b = displayedModels[target].catalogId
        var ids = store.models.map(\.catalogId)
        if let idxA = ids.firstIndex(of: a), let idxB = ids.firstIndex(of: b) {
            ids.swapAt(idxA, idxB)
        }
        do {
            try await store.reorderModels(ids: ids)
            tactile.thinkingDetent()
        } catch {
            actionError = error.localizedDescription
        }
    }

    private func performReset() async {
        actionError = nil
        isResetting = true
        defer {
            isResetting = false
            showResetConfirm = false
        }
        do {
            try await store.resetModels()
            tactile.swipeThresholdSnap()
        } catch {
            actionError = error.localizedDescription
        }
    }

    static func formatContextWindow(_ tokens: Int) -> String {
        if tokens >= 1_000_000 {
            let m = Double(tokens) / 1_000_000.0
            return m.truncatingRemainder(dividingBy: 1) == 0 ? "\(Int(m))M" : String(format: "%.1fM", m)
        }
        if tokens >= 1_000 {
            return "\(tokens / 1_000)K"
        }
        return "\(tokens)"
    }
}
