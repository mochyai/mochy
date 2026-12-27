import MochyCore
import SwiftUI

/// Section 3 — 显示 (`SET-03`): exact 3 Web groups (`外观`, `消息阅读`, `工具调用`)
/// with all 15 iOS-applicable display controls live-bound to `PreferencesStore`.
/// Desktop/PWA-only `conversationPeek` and `fileInspectorStyle` are intentionally omitted
/// on iOS (see `docs/ios-ui-spec.md` §2 Decision Ledger).
struct SettingsDisplayPage: View {
    @Environment(PreferencesStore.self) private var prefs
    @Environment(TactileEngine.self) private var tactile

    var body: some View {
        SettingsSubPageShell("显示") {
            ScrollView {
                VStack(alignment: .leading, spacing: 28) {
                    appearanceGroup
                    readingGroup
                    toolCallGroup
                }
                .frame(maxWidth: 672, alignment: .leading)
                .padding(.horizontal, 16)
                .padding(.top, 4)
                .padding(.bottom, 40)
                .frame(maxWidth: .infinity)
            }
        }
    }

    // MARK: - Group 1: 外观 (9 controls)

    private var appearanceGroup: some View {
        MochySettingsGroup(title: "外观") {
            SettingsAppearanceSection(
                onSelectionFeedback: { tactile.branchSwitchTick() }
            )

            SettingsDisplayPillRow(
                title: "浅色风格",
                subtitle: nil,
                selection: Binding(
                    get: { prefs.lightStyle },
                    set: {
                        prefs.lightStyle = $0
                        tactile.branchSwitchTick()
                    }
                ),
                options: [
                    PillToggleOption(value: .clear, label: "清透"),
                    PillToggleOption(value: .classic, label: "经典"),
                ]
            )

            SettingsDisplaySwitchRow(
                title: "界面阴影",
                subtitle: nil,
                isOn: Binding(
                    get: { prefs.showShadow },
                    set: { prefs.showShadow = $0 }
                ),
                onToggle: { tactile.modeToggle() }
            )

            SettingsDisplayPillRow(
                title: "移动端样式",
                subtitle: nil,
                selection: Binding(
                    get: { prefs.immersiveChat },
                    set: {
                        prefs.immersiveChat = $0
                        tactile.branchSwitchTick()
                    }
                ),
                options: [
                    PillToggleOption(value: true, label: "沉浸"),
                    PillToggleOption(value: false, label: "卡片"),
                ]
            )

            SettingsDisplayPillRow(
                title: "会话列表",
                subtitle: "紧凑模式下，每项仅显示一行",
                selection: Binding(
                    get: { prefs.conversationListCompact },
                    set: {
                        prefs.conversationListCompact = $0
                        tactile.branchSwitchTick()
                    }
                ),
                options: [
                    PillToggleOption(value: false, label: "标准"),
                    PillToggleOption(value: true, label: "紧凑"),
                ]
            )

            SettingsDisplayPillRow(
                title: "子任务会话",
                subtitle: "由 Agent 启动的会话是否出现在会话列表",
                selection: Binding(
                    get: { prefs.hideSubagentConversations },
                    set: {
                        prefs.hideSubagentConversations = $0
                        tactile.branchSwitchTick()
                    }
                ),
                options: [
                    PillToggleOption(value: false, label: "显示"),
                    PillToggleOption(value: true, label: "隐藏"),
                ]
            )

            SettingsDisplayPillRow(
                title: "运行状态样式",
                subtitle: "会话运行时使用头像光圈或普通转圈提示",
                selection: Binding(
                    get: { prefs.conversationRunningHalo },
                    set: {
                        prefs.conversationRunningHalo = $0
                        tactile.branchSwitchTick()
                    }
                ),
                options: [
                    PillToggleOption(value: true, label: "光圈"),
                    PillToggleOption(value: false, label: "普通转圈"),
                ]
            )

            SettingsDisplayPillRow(
                title: "会话面板样式",
                subtitle: "右上角会话面板以侧栏或磁贴浮层打开",
                selection: Binding(
                    get: { prefs.sessionPanelLayout },
                    set: {
                        prefs.sessionPanelLayout = $0
                        tactile.branchSwitchTick()
                    }
                ),
                options: [
                    PillToggleOption(value: .drawer, label: "侧栏"),
                    PillToggleOption(value: .tiles, label: "磁贴"),
                ]
            )
        }
    }

    // MARK: - Group 2: 消息阅读 (3 controls)

    private var readingGroup: some View {
        MochySettingsGroup(title: "消息阅读") {
            SettingsDisplayPillRow(
                title: "次要长内容",
                subtitle: "控制思考过程等辅助内容的展开方式",
                selection: Binding(
                    get: { prefs.secondaryLongContentAutoCollapse },
                    set: {
                        prefs.secondaryLongContentAutoCollapse = $0
                        tactile.branchSwitchTick()
                    }
                ),
                options: [
                    PillToggleOption(value: false, label: "始终展开"),
                    PillToggleOption(value: true, label: "自动折叠"),
                ]
            )

            SettingsDisplayPillRow(
                title: "思考标题",
                subtitle: nil,
                selection: Binding(
                    get: { prefs.reasoningShowHeader },
                    set: {
                        prefs.reasoningShowHeader = $0
                        tactile.branchSwitchTick()
                    }
                ),
                options: [
                    PillToggleOption(value: false, label: "简洁"),
                    PillToggleOption(value: true, label: "带标题"),
                ]
            )

            SettingsDisplaySwitchRow(
                title: "消息时间",
                subtitle: nil,
                isOn: Binding(
                    get: { !prefs.hideTimestamp },
                    set: { prefs.hideTimestamp = !$0 }
                ),
                onToggle: { tactile.modeToggle() }
            )
        }
    }

    // MARK: - Group 3: 工具调用 (3 controls)

    private var toolCallGroup: some View {
        MochySettingsGroup(title: "工具调用") {
            SettingsDisplayPillRow(
                title: "工具调用样式",
                subtitle: nil,
                selection: Binding(
                    get: { prefs.toolCallCompact },
                    set: {
                        prefs.toolCallCompact = $0
                        tactile.branchSwitchTick()
                    }
                ),
                options: [
                    PillToggleOption(value: true, label: "简洁"),
                    PillToggleOption(value: false, label: "经典"),
                ]
            )

            SettingsDisplaySwitchRow(
                title: "合并工具调用",
                subtitle: "连续调用以一组摘要展示",
                isOn: Binding(
                    get: { prefs.mergeToolCalls },
                    set: { prefs.mergeToolCalls = $0 }
                ),
                onToggle: { tactile.modeToggle() }
            )

            SettingsDisplaySwitchRow(
                title: "流式工具自动展开",
                subtitle: "展开末尾连续运行中的工具，各自完成或出现其他消息后自动收起",
                isOn: Binding(
                    get: { prefs.autoExpandStreamingTools },
                    set: { prefs.autoExpandStreamingTools = $0 }
                ),
                onToggle: { tactile.modeToggle() }
            )
        }
    }
}
