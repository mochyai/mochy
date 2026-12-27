import MochyCore
import SwiftUI

/// Section 6 — Agent (`SET-06` Level 1): saved Agents list with `ModelAvatarView`,
/// reorder controls, search, and `+ 添加 Agent`.
struct SettingsAgentsPage: View {
    let onAddAgent: () -> Void
    let onSelectAgent: (String) -> Void

    @Environment(SettingsAdminStore.self) private var store
    @Environment(CapabilitiesStore.self) private var capabilitiesStore
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @State private var searchText = ""
    @State private var isReordering = false
    @State private var actionError: String?
    @FocusState private var isSearchFocused: Bool

    private var trimmedSearch: String { searchText.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() }

    private var displayedAgents: [ManagedAgent] {
        guard !trimmedSearch.isEmpty else { return store.agents }
        return store.agents.filter {
            $0.name.lowercased().contains(trimmedSearch)
                || $0.description.lowercased().contains(trimmedSearch)
                || $0.model.lowercased().contains(trimmedSearch)
        }
    }

    var body: some View {
        SettingsSubPageShell("Agent") {
            Button {
                tactile.modeToggle()
                onAddAgent()
            } label: {
                HStack(spacing: 4) {
                    MochyHugeicon(.plus, size: 14)
                    Text("添加 Agent")
                }
            }
            .buttonStyle(MochyButtonStyle(.quiet, size: .sm))
        } content: {
            ScrollView {
                VStack(alignment: .leading, spacing: 20) {
                    Text("已保存的 Agent 按此顺序显示在聊天的选择菜单中；也可在聊天中调整配置后「保存为 Agent」。")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink2)
                        .padding(.horizontal, 8)

                    if store.agents.count > 8 {
                        MochySurfaceInputWell(isFocused: isSearchFocused) {
                            HStack(spacing: 8) {
                                MochyHugeicon(.search, size: 15).foregroundStyle(tokens.ink3)
                                TextField("", text: $searchText, prompt: Text("搜索 Agent").foregroundStyle(tokens.ink3))
                                    .textInputAutocapitalization(.never)
                                    .autocorrectionDisabled()
                                    .focused($isSearchFocused)
                            }
                        }
                    }

                    if let err = actionError ?? store.errorMessage, !err.isEmpty {
                        SettingsBannerView(text: err, tone: .danger)
                    }

                    if store.isLoadingAgents && store.agents.isEmpty {
                        HStack { Spacer(); ProgressView().tint(tokens.ink3); Spacer() }
                            .padding(.vertical, 40)
                    } else if displayedAgents.isEmpty {
                        emptyState
                    } else {
                        let canReorder = trimmedSearch.isEmpty && displayedAgents.count > 1
                        MochySettingsGroup(title: "已保存的 Agent（\(displayedAgents.count)）") {
                            ForEach(Array(displayedAgents.enumerated()), id: \.element.id) { idx, agent in
                                agentRow(agent, index: idx, total: displayedAgents.count, canReorder: canReorder)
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
            .refreshable {
                await store.loadAgentsBundle(includeMemorySections: capabilitiesStore.memory)
            }
        }
        .task {
            async let a: Void = store.loadAgentsBundle(includeMemorySections: capabilitiesStore.memory)
            async let m: Void = store.loadModelsBundle()
            await a
            await m
        }
    }

    private func agentRow(
        _ agent: ManagedAgent,
        index: Int,
        total: Int,
        canReorder: Bool
    ) -> some View {
        let modelObj = store.models.first(where: { $0.id == agent.model })
        let modelUnavailable = !agent.model.isEmpty && !store.models.isEmpty && (modelObj == nil || modelObj?.available == false)

        return HStack(spacing: 4) {
            if canReorder {
                VStack(spacing: 0) {
                    Button {
                        Task { await moveAgent(from: index, offset: -1) }
                    } label: {
                        MochyHugeicon(.chevronUp, size: 12)
                            .foregroundStyle(index > 0 ? tokens.ink2 : tokens.ink3.opacity(0.35))
                            .frame(width: 24, height: 20)
                    }
                    .buttonStyle(.plain)
                    .disabled(index == 0 || isReordering)

                    Button {
                        Task { await moveAgent(from: index, offset: 1) }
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
                onSelectAgent(agent.id)
            } label: {
                HStack(spacing: 12) {
                    ModelAvatarView(
                        entries: [AvatarEntry(
                            kind: agent.mode == .agent ? .agent : .model,
                            modelId: agent.model,
                            displayName: agent.name
                        )],
                        size: .list
                    )

                    VStack(alignment: .leading, spacing: 3) {
                        HStack(spacing: 6) {
                            Text(agent.name)
                                .font(MochyFont.body)
                                .foregroundStyle(tokens.ink)
                                .lineLimit(1)
                            if agent.mode == .chat {
                                MochyBadgeView("Chat", tone: .neutral)
                            }
                        }

                        if modelUnavailable {
                            HStack(spacing: 4) {
                                MochyHugeicon(.alertCircle, size: 12).foregroundStyle(tokens.warnInk)
                                Text(modelObj == nil ? "所选模型已删除" : "所选模型暂无可用渠道")
                                    .font(MochyFont.caption)
                                    .foregroundStyle(tokens.warnInk)
                            }
                        } else {
                            Text(summaryText(for: agent, modelName: modelObj?.name ?? agent.model))
                                .font(MochyFont.caption)
                                .foregroundStyle(tokens.ink2)
                                .lineLimit(1)
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)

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
            AgentSymbolView(size: 32, state: .rest)
                .foregroundStyle(tokens.ink3)
            Text(trimmedSearch.isEmpty ? "还没有已保存的 Agent" : "没有匹配的 Agent")
                .font(MochyFont.bodyMedium)
                .foregroundStyle(tokens.ink2)
            if trimmedSearch.isEmpty {
                Button {
                    onAddAgent()
                } label: {
                    HStack(spacing: 6) {
                        MochyHugeicon(.plus, size: 14)
                        Text("添加 Agent")
                    }
                }
                .buttonStyle(MochyButtonStyle(.quiet, size: .md))
            }
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 36)
    }

    private func summaryText(for agent: ManagedAgent, modelName: String) -> String {
        var parts: [String] = []
        if !modelName.isEmpty { parts.append(modelName) }
        if let thinking = agent.thinking, !thinking.isEmpty { parts.append(thinking) }
        if agent.mode == .agent { parts.append("\(agent.tools.count) 个工具") }
        return parts.joined(separator: " · ")
    }

    private func moveAgent(from index: Int, offset: Int) async {
        let target = index + offset
        guard displayedAgents.indices.contains(index), displayedAgents.indices.contains(target) else { return }
        actionError = nil
        isReordering = true
        defer { isReordering = false }
        var ids = store.agents.map(\.id)
        let a = displayedAgents[index].id
        let b = displayedAgents[target].id
        if let idxA = ids.firstIndex(of: a), let idxB = ids.firstIndex(of: b) {
            ids.swapAt(idxA, idxB)
        }
        do {
            try await store.reorderAgents(ids: ids)
            tactile.thinkingDetent()
        } catch {
            actionError = error.localizedDescription
        }
    }
}
