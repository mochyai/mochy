import MochyCore
import SwiftUI

/// Level-3 `选择模型` page (`ChannelModelsPage.vue`) with instant bind/unbind checkboxes.
struct SettingsChannelModelsPage: View {
    let channelId: String

    @Environment(SettingsAdminStore.self) private var store
    @Environment(AppNavigationRouter.self) private var router
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @State private var probedModels: [ChannelProbedModel] = []
    @State private var isProbing = false
    @State private var probeError: String?
    @State private var searchText = ""
    @State private var customUpstream = ""
    @State private var busyIDs: Set<String> = []
    @State private var actionError: String?
    @FocusState private var isSearchFocused: Bool

    private var channel: AdminChannel? {
        store.channels.first(where: { $0.channelId == channelId || $0.id == channelId })
    }

    private var boundUpstreams: Set<String> {
        Set((channel?.bindings ?? []).map { $0.overrideApiId ?? $0.modelId })
    }

    private var displayIDs: [String] {
        let probed = probedModels.map(\.id)
        let combined = Array(NSOrderedSet(array: probed + Array(boundUpstreams)).compactMap { $0 as? String })
        let q = searchText.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        if q.isEmpty { return combined }
        return combined.filter { $0.lowercased().contains(q) }
    }

    var body: some View {
        SettingsSubPageShell("选择模型") {
            Button {
                Task { await loadProbe() }
            } label: {
                if isProbing { ProgressView().controlSize(.small) }
                else { MochyHugeicon(.refreshCw, size: 15).foregroundStyle(tokens.ink2) }
            }
            .buttonStyle(.plain)
            .frame(width: 36, height: 36)
            .disabled(isProbing)
        } content: {
            ScrollView {
                VStack(alignment: .leading, spacing: 18) {
                    MochySurfaceInputWell(isFocused: isSearchFocused) {
                        HStack(spacing: 8) {
                            MochyHugeicon(.search, size: 15).foregroundStyle(tokens.ink3)
                            TextField("", text: $searchText, prompt: Text("筛选模型 ID").foregroundStyle(tokens.ink3))
                                .textInputAutocapitalization(.never)
                                .autocorrectionDisabled()
                                .focused($isSearchFocused)
                        }
                    }

                    if let err = actionError ?? probeError, !err.isEmpty {
                        SettingsBannerView(text: err, tone: .danger)
                    }

                    HStack(spacing: 8) {
                        MochySurfaceInputWell(isFocused: false) {
                            TextField("", text: $customUpstream, prompt: Text("手动添加模型 ID").foregroundStyle(tokens.ink3))
                                .font(MochyFont.codeSmall)
                                .textInputAutocapitalization(.never)
                                .autocorrectionDisabled()
                        }
                        Button("添加") {
                            let id = customUpstream.trimmingCharacters(in: .whitespacesAndNewlines)
                            guard !id.isEmpty else { return }
                            customUpstream = ""
                            Task { await bindUpstream(id, suggestedModel: nil) }
                        }
                        .buttonStyle(MochyButtonStyle(.quiet, size: .sm))
                        .disabled(customUpstream.trimmingCharacters(in: .whitespaces).isEmpty)
                    }

                    if isProbing && displayIDs.isEmpty {
                        HStack { Spacer(); ProgressView().tint(tokens.ink3); Spacer() }
                            .padding(.vertical, 32)
                    } else if displayIDs.isEmpty {
                        Text("暂未读取到渠道模型，可在上方手动添加模型 ID。")
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.ink2)
                            .padding(.horizontal, 8)
                    } else {
                        let probeLookup = Dictionary(
                            probedModels.map { ($0.id, $0) },
                            uniquingKeysWith: { first, _ in first }
                        )
                        MochySettingsGroup(title: "渠道模型（已勾 \(boundUpstreams.count)）") {
                            ForEach(displayIDs, id: \.self) { upstream in
                                let isBound = boundUpstreams.contains(upstream)
                                let isBusy = busyIDs.contains(upstream)
                                let suggested = probeLookup[upstream]?.match
                                Button {
                                    Task {
                                        if isBound {
                                            await unbindUpstream(upstream)
                                        } else {
                                            await bindUpstream(upstream, suggestedModel: suggested)
                                        }
                                    }
                                } label: {
                                    HStack(spacing: 10) {
                                        if isBusy {
                                            ProgressView().controlSize(.small).frame(width: 18, height: 18)
                                        } else {
                                            MochyCheckboxView(isChecked: isBound)
                                        }
                                        VStack(alignment: .leading, spacing: 2) {
                                            Text(upstream)
                                                .font(MochyFont.codeSmall)
                                                .foregroundStyle(tokens.ink)
                                                .lineLimit(1)
                                            if let suggested, !suggested.isEmpty {
                                                Text("匹配：\(suggested)")
                                                    .font(MochyFont.caption)
                                                    .foregroundStyle(tokens.accentInk)
                                            }
                                        }
                                        Spacer(minLength: 0)
                                    }
                                    .padding(.horizontal, 10)
                                    .padding(.vertical, 8)
                                    .frame(minHeight: 44)
                                }
                                .buttonStyle(MochyFlatRowButtonStyle(cornerRadius: 8))
                                .disabled(isBusy)
                            }
                        }
                    }
                }
                .frame(maxWidth: 672, alignment: .leading)
                .padding(.horizontal, 16)
                .padding(.top, 4)
                .padding(.bottom, 40)
                .frame(maxWidth: .infinity)
            }
        }
        .task {
            if store.models.isEmpty { await store.loadModelsBundle() }
            await loadProbe()
        }
    }

    private func loadProbe() async {
        guard let ch = channel else { return }
        isProbing = true
        probeError = nil
        defer { isProbing = false }
        do {
            let res = try await store.probeChannel(.saved(providerId: ch.id, channelId: ch.channelId))
            var seen = Set<String>()
            probedModels = res.models.filter { seen.insert($0.id).inserted }
        } catch is CancellationError {
            return
        } catch {
            probeError = error.localizedDescription
        }
    }

    private func bindUpstream(_ upstream: String, suggestedModel: String?) async {
        guard channel != nil else { return }
        let scopeToken = store.captureScopeToken()
        actionError = nil
        busyIDs.insert(upstream)
        defer { busyIDs.remove(upstream) }
        do {
            try await store.ensureModelsLoadedForBinding()
        } catch is CancellationError {
            return
        } catch {
            guard store.isCurrentScopeToken(scopeToken) else { return }
            actionError = "加载模型目录失败，请重试：\(error.localizedDescription)"
            return
        }
        guard store.isCurrentScopeToken(scopeToken), let ch = channel else { return }
        let matchedModel = SettingsAdminStore.resolveCatalogModelForBinding(
            suggestedMatch: suggestedModel,
            upstreamId: upstream,
            in: store.models
        )
        let matchedCatalogId = matchedModel?.catalogId ?? ""
        let sentChannelVersion = ch.version
        do {
            let bumped = try await store.addChannelBinding(
                providerId: ch.channelId,
                modelId: matchedCatalogId,
                overrideApiId: upstream,
                target: BindingTarget(
                    channelId: ch.channelId,
                    channelVersion: sentChannelVersion,
                    catalogId: matchedCatalogId.isEmpty ? nil : matchedCatalogId,
                    modelVersion: matchedModel?.version
                )
            )
            await store.loadChannelsBundle()
            guard store.isCurrentScopeToken(scopeToken) else { return }
            advanceParentVersions(channel: ch, modelId: matchedCatalogId, sentChannelVersion: sentChannelVersion, bumpedChannelVersion: bumped)
            tactile.modeToggle()
        } catch is CancellationError {
            return
        } catch {
            guard store.isCurrentScopeToken(scopeToken) else { return }
            actionError = error.localizedDescription
        }
    }

    private func unbindUpstream(_ upstream: String) async {
        guard let ch = channel else { return }
        let scopeToken = store.captureScopeToken()
        actionError = nil
        busyIDs.insert(upstream)
        defer { busyIDs.remove(upstream) }
        let existing = ch.bindings.first(where: { ($0.overrideApiId ?? $0.modelId) == upstream })
        let rawModelId = existing?.modelId ?? ""
        var resolved = SettingsAdminStore.resolveUnbindTarget(rawModelId: rawModelId, in: store.models)
        if resolved == nil && !rawModelId.isEmpty {
            if store.models.isEmpty {
                do {
                    try await store.ensureModelsLoadedForBinding()
                } catch is CancellationError {
                    return
                } catch {
                    guard store.isCurrentScopeToken(scopeToken) else { return }
                    actionError = "加载模型目录失败，请重试：\(error.localizedDescription)"
                    return
                }
            } else {
                await store.loadModelsBundle()
            }
            guard store.isCurrentScopeToken(scopeToken) else { return }
            resolved = SettingsAdminStore.resolveUnbindTarget(rawModelId: rawModelId, in: store.models)
        }
        guard let resolved, let latestChannel = channel else {
            actionError = "未找到对应的目录模型，请刷新后重试"
            return
        }
        let catalogId = resolved.catalogId
        let sentChannelVersion = latestChannel.version
        do {
            let bumped = try await store.deleteChannelBinding(
                providerId: latestChannel.channelId,
                modelId: catalogId,
                overrideApiId: upstream,
                target: BindingTarget(
                    channelId: latestChannel.channelId,
                    channelVersion: sentChannelVersion,
                    catalogId: catalogId.isEmpty ? nil : catalogId,
                    modelVersion: resolved.modelVersion
                )
            )
            await store.loadChannelsBundle()
            guard store.isCurrentScopeToken(scopeToken) else { return }
            advanceParentVersions(channel: latestChannel, modelId: catalogId, sentChannelVersion: sentChannelVersion, bumpedChannelVersion: bumped)
            tactile.modeToggle()
        } catch is CancellationError {
            return
        } catch {
            guard store.isCurrentScopeToken(scopeToken) else { return }
            actionError = error.localizedDescription
        }
    }

    private func advanceParentVersions(
        channel: AdminChannel,
        modelId: String,
        sentChannelVersion: Int,
        bumpedChannelVersion: Int?
    ) {
        if modelId.isEmpty, let bumped = bumpedChannelVersion, bumped > sentChannelVersion {
            router.settingsDrafts.advanceChannelVersion(
                channelId: channel.channelId,
                to: bumped,
                onlyIfMatching: sentChannelVersion
            )
            if channel.id != channel.channelId {
                router.settingsDrafts.advanceChannelVersion(
                    channelId: channel.id,
                    to: bumped,
                    onlyIfMatching: sentChannelVersion
                )
            }
            return
        }
        if !modelId.isEmpty,
           let refreshedModel = store.models.first(where: { $0.id == modelId || $0.catalogId == modelId }) {
            router.settingsDrafts.advanceModelVersion(modelId: refreshedModel.catalogId, to: refreshedModel.version)
            if refreshedModel.id != refreshedModel.catalogId {
                router.settingsDrafts.advanceModelVersion(modelId: refreshedModel.id, to: refreshedModel.version)
            }
        }
    }
}
