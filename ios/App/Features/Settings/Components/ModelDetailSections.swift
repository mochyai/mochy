import MochyCore
import SwiftUI

/// Routes & provider priority section for `SettingsModelDetailPage`.
struct ModelRoutesSectionView: View {
    @Binding var priorityEnabled: Bool
    @Binding var priorityOrder: [ProviderPriorityEntry]
    let routeHops: [ModelRouteHop]
    let channels: [AdminChannel]
    let onSeedPriority: () -> Void
    let onFeedback: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        MochySettingsGroup(title: "渠道路由与优先级") {
            VStack(alignment: .leading, spacing: 10) {
                SettingsDisplayPillRow(
                    title: "渠道排序方式",
                    subtitle: nil,
                    selection: Binding(
                        get: { priorityEnabled },
                        set: { next in
                            priorityEnabled = next
                            if next && priorityOrder.isEmpty { onSeedPriority() }
                            onFeedback()
                        }
                    ),
                    options: [
                        PillToggleOption(value: false, label: "跟随全局"),
                        PillToggleOption(value: true, label: "单独排序"),
                    ]
                )

                if priorityEnabled {
                    ForEach(Array(priorityOrder.enumerated()), id: \.offset) { idx, entry in
                        let chName = channels.first(where: { $0.channelId == entry.providerId || $0.id == entry.providerId })?.name ?? entry.providerId
                        HStack(spacing: 10) {
                            Text("\(idx + 1)")
                                .font(MochyFont.metaMono)
                                .foregroundStyle(tokens.ink3)
                                .frame(width: 20)
                            VStack(alignment: .leading, spacing: 1) {
                                Text(chName).font(MochyFont.body).foregroundStyle(tokens.ink)
                                Text(entry.apiModelId).font(MochyFont.metaMono).foregroundStyle(tokens.ink3)
                            }
                            Spacer(minLength: 4)
                            Button {
                                guard idx > 0 else { return }
                                priorityOrder.swapAt(idx, idx - 1)
                                onFeedback()
                            } label: {
                                MochyHugeicon(.chevronUp, size: 14)
                                    .foregroundStyle(idx > 0 ? tokens.ink2 : tokens.ink3.opacity(0.35))
                                    .frame(width: 30, height: 30)
                            }
                            .buttonStyle(.plain)
                            .disabled(idx == 0)

                            Button {
                                guard idx < priorityOrder.count - 1 else { return }
                                priorityOrder.swapAt(idx, idx + 1)
                                onFeedback()
                            } label: {
                                MochyHugeicon(.chevronDown, size: 14)
                                    .foregroundStyle(idx < priorityOrder.count - 1 ? tokens.ink2 : tokens.ink3.opacity(0.35))
                                    .frame(width: 30, height: 30)
                            }
                            .buttonStyle(.plain)
                            .disabled(idx >= priorityOrder.count - 1)
                        }
                        .padding(.horizontal, 10)
                        .frame(minHeight: 44)
                    }
                } else if !routeHops.isEmpty {
                    ForEach(Array(routeHops.enumerated()), id: \.offset) { idx, hop in
                        HStack(spacing: 10) {
                            Text("\(idx + 1)")
                                .font(MochyFont.metaMono)
                                .foregroundStyle(tokens.ink3)
                                .frame(width: 20)
                            StatusLampView(kind: hop.available ? .ok : .warn, size: 6)
                            Text(hop.providerName)
                                .font(MochyFont.body)
                                .foregroundStyle(tokens.ink2)
                            Spacer(minLength: 4)
                            if hop.sticky { MochyBadgeView("粘性", tone: .accent) }
                            if let reason = hop.reason { MochyBadgeView(reason, tone: .warn) }
                        }
                        .padding(.horizontal, 10)
                        .frame(minHeight: 40)
                    }
                } else {
                    Text("暂未在任何已启用渠道中绑定此模型。")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink2)
                        .padding(.horizontal, 10)
                }
            }
        }
    }
}

/// Context window, max output, compaction mode, and collapsible advanced section
/// (thinking levels ladder + custom instructions) for `SettingsModelDetailPage`.
struct ModelCompactionAndAdvancedSections: View {
    @Binding var contextWindowText: String
    @Binding var maxOutputText: String
    @Binding var compactionMode: CompactionMode
    @Binding var compactionThreshold: Int
    @Binding var showAdvanced: Bool
    @Binding var thinkingLevels: [String]
    @Binding var isCustomThinking: Bool
    @Binding var instructions: String

    let effectiveContextWindow: Int
    let sweetSpotValue: Int
    let officialThinkingLevels: [String]?
    let officialInstructionsTemplate: String?
    let onDetentFeedback: () -> Void
    let onTickFeedback: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        VStack(alignment: .leading, spacing: 24) {
            MochySettingsGroup(title: "上下文与压缩") {
                VStack(alignment: .leading, spacing: 12) {
                    HStack(spacing: 10) {
                        VStack(alignment: .leading, spacing: 4) {
                            Text("上下文窗口").font(MochyFont.caption).foregroundStyle(tokens.ink2)
                            MochySurfaceInputWell(isFocused: false) {
                                TextField("", text: $contextWindowText, prompt: Text("200000").foregroundStyle(tokens.ink3))
                                    .keyboardType(.numberPad)
                                    .font(MochyFont.codeSmall)
                            }
                        }

                        VStack(alignment: .leading, spacing: 4) {
                            Text("最大输出").font(MochyFont.caption).foregroundStyle(tokens.ink2)
                            MochySurfaceInputWell(isFocused: false) {
                                TextField("", text: $maxOutputText, prompt: Text("自动").foregroundStyle(tokens.ink3))
                                    .keyboardType(.numberPad)
                                    .font(MochyFont.codeSmall)
                            }
                        }
                    }
                    .padding(.horizontal, 8)

                    SettingsDisplayPillRow(
                        title: "压缩阈值",
                        subtitle: nil,
                        selection: Binding(
                            get: { compactionMode },
                            set: { mode in
                                compactionMode = mode
                                if mode == .custom && compactionThreshold == 0 {
                                    compactionThreshold = sweetSpotValue
                                }
                                onTickFeedback()
                            }
                        ),
                        options: [
                            PillToggleOption(value: CompactionMode.sweet, label: "推荐甜点"),
                            PillToggleOption(value: CompactionMode.full, label: "跑满窗口"),
                            PillToggleOption(value: CompactionMode.custom, label: "自定义"),
                        ]
                    )

                    if compactionMode == .custom {
                        CompactionSweetSliderView(
                            contextWindow: effectiveContextWindow,
                            sweetSpot: sweetSpotValue,
                            threshold: $compactionThreshold,
                            onMagnetSnap: onDetentFeedback
                        )
                        .padding(.horizontal, 8)
                    }
                }
            }

            VStack(alignment: .leading, spacing: 14) {
                Rectangle().fill(tokens.line).frame(height: 0.5).padding(.horizontal, 8)

                Button {
                    withAnimation(MochyMotion.layout) { showAdvanced.toggle() }
                    onTickFeedback()
                } label: {
                    HStack(spacing: 8) {
                        MochyHugeicon(showAdvanced ? .chevronDown : .chevronRight, size: 15)
                            .foregroundStyle(tokens.ink3)
                        Text("高级").font(MochyFont.bodyMedium).foregroundStyle(tokens.ink)
                        if !showAdvanced {
                            MochyBadgeView("\(thinkingLevels.count) 档思考", tone: isCustomThinking ? .accent : .neutral)
                            if !instructions.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                                MochyBadgeView("补充指令", tone: .accent)
                            }
                        }
                        Spacer(minLength: 0)
                    }
                    .padding(.horizontal, 8)
                    .frame(minHeight: 44)
                }
                .buttonStyle(.plain)

                if showAdvanced {
                    VStack(alignment: .leading, spacing: 20) {
                        ThinkingLadderEditorView(
                            levels: Binding(
                                get: { thinkingLevels },
                                set: { newLevels in
                                    thinkingLevels = newLevels
                                    isCustomThinking = true
                                }
                            ),
                            isCustom: isCustomThinking,
                            hasOfficialDefault: officialThinkingLevels != nil,
                            onResetDefault: {
                                isCustomThinking = false
                                thinkingLevels = officialThinkingLevels ?? []
                            },
                            onFeedback: onDetentFeedback
                        )

                        VStack(alignment: .leading, spacing: 6) {
                            HStack {
                                Text("补充指令").font(MochyFont.body).foregroundStyle(tokens.ink)
                                Spacer(minLength: 8)
                                if let tpl = officialInstructionsTemplate, !tpl.isEmpty, instructions.isEmpty {
                                    Button("填入官方优化模板") {
                                        instructions = tpl
                                        onTickFeedback()
                                    }
                                    .font(MochyFont.captionMedium)
                                    .foregroundStyle(tokens.accentInk)
                                    .buttonStyle(.plain)
                                } else if !instructions.isEmpty {
                                    Button("清空") { instructions = "" }
                                        .font(MochyFont.captionMedium)
                                        .foregroundStyle(tokens.ink2)
                                        .buttonStyle(.plain)
                                }
                            }

                            Text("以 developer 角色追加给该模型。")
                                .font(MochyFont.caption)
                                .foregroundStyle(tokens.ink2)

                            MochySurfaceInputWell(isFocused: false) {
                                TextEditor(text: $instructions)
                                    .font(MochyFont.body)
                                    .foregroundStyle(tokens.ink)
                                    .scrollContentBackground(.hidden)
                                    .frame(minHeight: 110)
                            }
                        }
                    }
                    .padding(.horizontal, 8)
                }
            }
        }
    }
}

/// Horizontal quick-fill presets strip displayed when adding a new catalog model.
struct ModelPresetsStripView: View {
    let presets: [ModelPreset]
    let onSelectPreset: (ModelPreset) -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        MochySettingsGroup(title: "从预设快速填充") {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 8) {
                    ForEach(presets.prefix(16)) { preset in
                        Button {
                            onSelectPreset(preset)
                        } label: {
                            HStack(spacing: 6) {
                                ModelAvatarView(
                                    entries: [AvatarEntry(kind: .model, modelId: preset.id, displayName: preset.name)],
                                    size: .message
                                )
                                Text(preset.name)
                                    .font(MochyFont.captionMedium)
                                    .foregroundStyle(tokens.ink)
                                    .lineLimit(1)
                            }
                            .padding(.horizontal, 10)
                            .frame(height: 36)
                            .background(RoundedRectangle(cornerRadius: 8, style: .continuous).fill(tokens.fill1))
                        }
                        .buttonStyle(.plain)
                    }
                }
                .padding(.horizontal, 4)
            }
        }
    }
}
