import MochyCore
import SwiftUI

/// Tools, Skills, Memory Sections, and Execution Environment groups for `SettingsAgentDetailPage`.
struct AgentCapabilityGroupsView: View {
    let mode: AgentWorkMode
    let showMemoryCapability: Bool
    let isMemoryVeiled: Bool
    let isEnvVeiled: Bool
    let allToolGroups: [String]
    let allSkills: [SkillCatalogEntry]
    let allMemorySections: [MemorySection]
    @Binding var selectedTools: Set<String>
    @Binding var selectedSkills: Set<String>
    @Binding var selectedMemorySections: Set<String>
    @Binding var lockEnv: Bool
    let onToggleFeedback: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        VStack(alignment: .leading, spacing: 24) {
            if mode == .agent {
                toolsGroup
                skillsGroup
            }
            if showMemoryCapability {
                memorySectionsGroup
            }
            executionEnvGroup
        }
    }

    private var toolsGroup: some View {
        let allSelected = !allToolGroups.isEmpty && allToolGroups.allSatisfy { selectedTools.contains($0) }
        return VStack(alignment: .leading, spacing: 8) {
            HStack {
                Text("工具 · 已选 \(selectedTools.intersection(Set(allToolGroups)).count)/\(allToolGroups.count)")
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink3)
                Spacer(minLength: 0)
                if !allToolGroups.isEmpty {
                    Button(allSelected ? "全不选" : "全选") {
                        selectedTools = allSelected ? [] : Set(allToolGroups)
                        onToggleFeedback()
                    }
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(tokens.accentInk)
                    .buttonStyle(.plain)
                }
            }
            .padding(.horizontal, 8)

            if allToolGroups.isEmpty {
                Text("暂无可用工具。")
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink2)
                    .padding(.horizontal, 10)
            } else {
                LazyVGrid(columns: [GridItem(.flexible(), spacing: 8), GridItem(.flexible(), spacing: 8)], spacing: 6) {
                    ForEach(allToolGroups, id: \.self) { group in
                        let checked = selectedTools.contains(group)
                        Button {
                            if checked { selectedTools.remove(group) } else { selectedTools.insert(group) }
                            onToggleFeedback()
                        } label: {
                            HStack(spacing: 8) {
                                MochyCheckboxView(isChecked: checked)
                                Text(group).font(MochyFont.codeSmall).foregroundStyle(tokens.ink).lineLimit(1)
                                Spacer(minLength: 0)
                            }
                            .padding(.horizontal, 10)
                            .frame(minHeight: 40)
                            .background(RoundedRectangle(cornerRadius: 8, style: .continuous).fill(tokens.fill1))
                        }
                        .buttonStyle(.plain)
                    }
                }
                .padding(.horizontal, 8)
            }
        }
    }

    private var skillsGroup: some View {
        MochySettingsGroup(title: "技能 · 已选 \(selectedSkills.count)/\(allSkills.count)") {
            if allSkills.isEmpty {
                Text("暂无可用技能。")
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink2)
                    .padding(.horizontal, 10)
            } else {
                ForEach(allSkills) { skill in
                    let checked = selectedSkills.contains(skill.name)
                    Button {
                        if checked { selectedSkills.remove(skill.name) } else { selectedSkills.insert(skill.name) }
                        onToggleFeedback()
                    } label: {
                        HStack(spacing: 10) {
                            MochyCheckboxView(isChecked: checked)
                            VStack(alignment: .leading, spacing: 2) {
                                Text(skill.name).font(MochyFont.codeSmall).foregroundStyle(tokens.ink)
                                if !skill.description.isEmpty {
                                    Text(skill.description).font(MochyFont.caption).foregroundStyle(tokens.ink2).lineLimit(2)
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
        }
    }

    private var memorySectionsGroup: some View {
        let knownNames = Set(allMemorySections.map(\.name))
        let orphanNames = selectedMemorySections.subtracting(knownNames).sorted()
        return MochySettingsGroup(
            title: "记忆分区 · 已选 \(selectedMemorySections.count)/\(allMemorySections.count)",
            note: isMemoryVeiled ? "仅在 Agent 模式且开启记忆功能时生效（已有配置保持不变）。" : nil
        ) {
            VStack(alignment: .leading, spacing: 2) {
                if allMemorySections.isEmpty && orphanNames.isEmpty {
                    Text("还没有分区，记忆整理时会自动生成。")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink2)
                        .padding(.horizontal, 10)
                } else {
                    ForEach(allMemorySections) { section in
                        let checked = selectedMemorySections.contains(section.name)
                        Button {
                            if checked { selectedMemorySections.remove(section.name) } else { selectedMemorySections.insert(section.name) }
                            onToggleFeedback()
                        } label: {
                            HStack(spacing: 10) {
                                MochyCheckboxView(isChecked: checked, isDisabled: isMemoryVeiled)
                                VStack(alignment: .leading, spacing: 2) {
                                    Text(section.name).font(MochyFont.body).foregroundStyle(tokens.ink)
                                    if !section.description.isEmpty {
                                        Text(section.description).font(MochyFont.caption).foregroundStyle(tokens.ink2)
                                    }
                                }
                                Spacer(minLength: 0)
                            }
                            .padding(.horizontal, 10)
                            .padding(.vertical, 8)
                            .frame(minHeight: 44)
                        }
                        .buttonStyle(MochyFlatRowButtonStyle(cornerRadius: 8))
                        .disabled(isMemoryVeiled)
                    }

                    ForEach(orphanNames, id: \.self) { orphan in
                        Button {
                            selectedMemorySections.remove(orphan)
                        } label: {
                            HStack(spacing: 10) {
                                MochyCheckboxView(isChecked: true, isDisabled: isMemoryVeiled)
                                VStack(alignment: .leading, spacing: 2) {
                                    Text(orphan).font(MochyFont.body).foregroundStyle(tokens.ink3)
                                    Text("已不存在（取消勾选即可移除）").font(MochyFont.caption).foregroundStyle(tokens.warnInk)
                                }
                                Spacer(minLength: 0)
                            }
                            .padding(.horizontal, 10)
                            .frame(minHeight: 44)
                        }
                        .buttonStyle(MochyFlatRowButtonStyle(cornerRadius: 8))
                        .disabled(isMemoryVeiled)
                    }
                }
            }
            .opacity(isMemoryVeiled ? 0.5 : 1)
        }
    }

    private var executionEnvGroup: some View {
        MochySettingsGroup(title: "执行环境") {
            HStack(spacing: 12) {
                VStack(alignment: .leading, spacing: 2) {
                    Text("默认锁定环境")
                        .font(MochyFont.body)
                        .foregroundStyle(isEnvVeiled ? tokens.ink3 : tokens.ink)
                    Text("新会话开局使用独立沙箱并开启环境锁定，文件空间仅可读不可写。")
                        .font(MochyFont.caption)
                        .foregroundStyle(isEnvVeiled ? tokens.ink3 : tokens.ink2)
                }
                .frame(maxWidth: .infinity, alignment: .leading)

                MochySwitchView(isOn: $lockEnv, isDisabled: isEnvVeiled)
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 6)
            .frame(minHeight: 56)
            .opacity(isEnvVeiled ? 0.55 : 1)
        }
    }
}
