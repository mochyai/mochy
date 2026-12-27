import MochyCore
import SwiftUI

/// Level-3 page under 功能: 渠道切换与路由策略 (`FeaturesRoutingPage` + `RoutingPolicySection`).
struct SettingsRoutingPage: View {
    @Environment(PreferencesStore.self) private var prefs
    @Environment(SettingsAdminStore.self) private var settingsAdminStore
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @State private var saving = false
    @State private var errorMessage: String?

    private var policy: RoutingPolicy { settingsAdminStore.routingPolicy }

    private var slowActionVeiled: Bool {
        policy.slowTtftSec == 0 || prefs.manualChannelSwitch
    }

    private var slowActionReason: String? {
        if policy.slowTtftSec == 0 {
            return "已关闭慢首字响应检测，当前不生效。"
        }
        if prefs.manualChannelSwitch {
            return "全局「渠道切换」为手动模式，慢首字时仅提示手动切换，不会自动切换。"
        }
        return nil
    }

    var body: some View {
        SettingsSubPageShell("渠道切换与路由策略") {
            ScrollView {
                VStack(alignment: .leading, spacing: 24) {
                    MochySettingsGroup(title: "失败切换") {
                        SettingsDisplayPillRow(
                            title: "渠道切换",
                            subtitle: "请求失败先在当前渠道重试，重试用完后换下一个渠道。",
                            selection: Binding(
                                get: { prefs.manualChannelSwitch },
                                set: { manual in
                                    tactile.modeToggle()
                                    Task { await saveManualSwitch(manual) }
                                }
                            ),
                            options: [
                                PillToggleOption(value: false, label: "自动"),
                                PillToggleOption(value: true, label: "手动"),
                            ]
                        )
                    }

                    Rectangle()
                        .fill(tokens.line)
                        .frame(height: 0.5)
                        .padding(.horizontal, 8)

                    MochySettingsGroup(
                        title: "路由与首字响应策略",
                        note: "作为全部渠道的默认值，也可在单个渠道详情页单独覆盖。"
                    ) {
                        VStack(alignment: .leading, spacing: 20) {
                            RoutingDurationFieldView(
                                title: "缓存粘性窗口",
                                description: "回退到非第一优先渠道后，在窗口期内沿用该渠道以命中提示词缓存；仅对非第一优先渠道生效。",
                                value: policy.stickyTtlSec,
                                presets: RoutingPolicyPresets.stickyTtl,
                                minBound: 30,
                                maxBound: 86_400,
                                allowMinutes: true,
                                isBusy: saving
                            ) { nextVal in
                                Task { await commitPolicyPatch(RoutingPolicyOverride(stickyTtlSec: nextVal)) }
                            }

                            RoutingDurationFieldView(
                                title: "慢首字响应阈值",
                                description: "等待模型输出首个实质字超过该时间后触发慢首字处理；不会打入失败观察期。",
                                value: policy.slowTtftSec,
                                presets: RoutingPolicyPresets.slowTtft,
                                minBound: 5,
                                maxBound: 600,
                                allowMinutes: false,
                                isBusy: saving
                            ) { nextVal in
                                Task { await commitPolicyPatch(RoutingPolicyOverride(slowTtftSec: nextVal)) }
                            }

                            slowTtftActionRow

                            RoutingDurationFieldView(
                                title: "首字超时红线",
                                description: "超过该时间仍未收到实质首字将终止当前尝试并切换渠道；非关闭时须大于慢首字阈值。",
                                value: policy.firstFrameTimeoutSec,
                                presets: RoutingPolicyPresets.firstFrameTimeout,
                                minBound: 10,
                                maxBound: 1_800,
                                allowMinutes: false,
                                isBusy: saving
                            ) { nextVal in
                                Task { await commitPolicyPatch(RoutingPolicyOverride(firstFrameTimeoutSec: nextVal)) }
                            }
                        }
                        .padding(.horizontal, 10)
                        .padding(.vertical, 6)
                    }

                    if let errorMessage, !errorMessage.isEmpty {
                        SettingsBannerView(text: errorMessage, tone: .danger)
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
            await settingsAdminStore.loadChannelsBundle()
        }
    }

    private var slowTtftActionRow: some View {
        VStack(alignment: .leading, spacing: 8) {
            VStack(alignment: .leading, spacing: 2) {
                Text("慢首字处理方式")
                    .font(MochyFont.body)
                    .foregroundStyle(slowActionVeiled ? tokens.ink3 : tokens.ink)

                Text(slowActionReason ?? "达到慢首字阈值时，在回复下方提示手动切换，或直接自动切换至下一渠道。")
                    .font(MochyFont.caption)
                    .foregroundStyle(slowActionVeiled ? tokens.ink3 : tokens.ink2)
            }

            PillToggleView(
                selection: Binding(
                    get: { policy.slowTtftAuto },
                    set: { auto in
                        guard !slowActionVeiled else { return }
                        tactile.modeToggle()
                        Task { await commitPolicyPatch(RoutingPolicyOverride(slowTtftAuto: auto)) }
                    }
                ),
                options: [
                    PillToggleOption(value: false, label: "提示手动切换"),
                    PillToggleOption(value: true, label: "自动切换"),
                ],
                isDisabled: slowActionVeiled || saving
            )
            .frame(maxWidth: 240)
        }
        .opacity(slowActionVeiled ? 0.72 : 1)
    }

    private func saveManualSwitch(_ manual: Bool) async {
        errorMessage = nil
        saving = true
        defer { saving = false }
        do {
            try await prefs.setManualChannelSwitch(manual)
        } catch {
            errorMessage = "设置保存失败，请重试"
        }
    }

    private func commitPolicyPatch(_ patch: RoutingPolicyOverride) async {
        errorMessage = nil
        let merged = RoutingPolicy(
            stickyTtlSec: patch.stickyTtlSec ?? policy.stickyTtlSec,
            slowTtftSec: patch.slowTtftSec ?? policy.slowTtftSec,
            slowTtftAuto: patch.slowTtftAuto ?? policy.slowTtftAuto,
            firstFrameTimeoutSec: patch.firstFrameTimeoutSec ?? policy.firstFrameTimeoutSec
        )
        if let problem = RoutingPolicyPresets.validate(merged) {
            errorMessage = problem
            return
        }
        saving = true
        defer { saving = false }
        do {
            try await settingsAdminStore.updateRoutingPolicy(patch)
            tactile.branchSwitchTick()
        } catch {
            errorMessage = "路由策略保存失败，请重试"
        }
    }
}

// MARK: - Presets, Validation & Duration Editor

enum RoutingPolicyPresets {
    struct Option: Identifiable {
        let value: Int
        let label: String
        var id: Int { value }
    }

    static let stickyTtl: [Option] = [
        Option(value: 0, label: "关闭"),
        Option(value: 300, label: "5 分钟"),
        Option(value: 900, label: "15 分钟"),
        Option(value: 1800, label: "30 分钟"),
        Option(value: 3600, label: "1 小时"),
    ]

    static let slowTtft: [Option] = [
        Option(value: 0, label: "关闭"),
        Option(value: 10, label: "10 秒"),
        Option(value: 20, label: "20 秒"),
        Option(value: 30, label: "30 秒"),
        Option(value: 60, label: "60 秒"),
    ]

    static let firstFrameTimeout: [Option] = [
        Option(value: 0, label: "关闭"),
        Option(value: 60, label: "60 秒"),
        Option(value: 120, label: "120 秒"),
        Option(value: 180, label: "180 秒"),
        Option(value: 300, label: "300 秒"),
    ]

    static func validate(_ policy: RoutingPolicy) -> String? {
        if policy.stickyTtlSec != 0 && !(30...86_400).contains(policy.stickyTtlSec) {
            return "缓存粘性窗口需为 0 或 30–86400 秒"
        }
        if policy.slowTtftSec != 0 && !(5...600).contains(policy.slowTtftSec) {
            return "慢首字响应阈值需为 0 或 5–600 秒"
        }
        if policy.firstFrameTimeoutSec != 0 && !(10...1_800).contains(policy.firstFrameTimeoutSec) {
            return "首字超时红线需为 0 或 10–1800 秒"
        }
        if policy.firstFrameTimeoutSec > 0 && policy.slowTtftSec > 0
            && policy.firstFrameTimeoutSec <= policy.slowTtftSec {
            return "首字超时红线须严格大于慢首字响应阈值（\(policy.slowTtftSec) 秒）"
        }
        return nil
    }

    static func formatDuration(_ sec: Int, allowMinutes: Bool) -> String {
        if sec == 0 { return "已关闭" }
        if allowMinutes && sec >= 60 && sec % 60 == 0 {
            let mins = sec / 60
            return mins >= 60 && mins % 60 == 0 ? "\(mins / 60) 小时" : "\(mins) 分钟"
        }
        return "\(sec) 秒"
    }
}

struct RoutingDurationFieldView: View {
    let title: String
    let description: String
    let value: Int
    let presets: [RoutingPolicyPresets.Option]
    let minBound: Int
    let maxBound: Int
    let allowMinutes: Bool
    let isBusy: Bool
    let onCommit: (Int) -> Void

    @Environment(\.mochyTokens) private var tokens
    @State private var customText = ""
    @State private var useMinutes = false
    @State private var localError: String?
    @FocusState private var isFocused: Bool

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                Text(title)
                    .font(MochyFont.body)
                    .foregroundStyle(tokens.ink)
                Spacer(minLength: 8)
                Text(RoutingPolicyPresets.formatDuration(value, allowMinutes: allowMinutes))
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(tokens.accentInk)
            }

            Text(description)
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink2)

            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    ForEach(presets) { option in
                        let selected = value == option.value
                        Button(option.label) {
                            localError = nil
                            onCommit(option.value)
                        }
                        .font(selected ? MochyFont.captionMedium : MochyFont.caption)
                        .foregroundStyle(selected ? tokens.accentInk : tokens.ink2)
                        .padding(.horizontal, 10)
                        .frame(minHeight: 32)
                        .background(
                            RoundedRectangle(cornerRadius: 6, style: .continuous)
                                .fill(selected ? tokens.accentFill1 : tokens.fill1)
                        )
                        .buttonStyle(.plain)
                        .disabled(isBusy)
                    }
                }
            }

            HStack(spacing: 8) {
                MochySurfaceInputWell(isFocused: isFocused, isInvalid: localError != nil) {
                    TextField(
                        "",
                        text: $customText,
                        prompt: Text("自定义（\(minBound)–\(maxBound) 秒或 0）").foregroundStyle(tokens.ink3)
                    )
                    .keyboardType(.numberPad)
                    .focused($isFocused)
                }

                if allowMinutes {
                    PillToggleView(
                        selection: $useMinutes,
                        options: [
                            PillToggleOption(value: false, label: "秒"),
                            PillToggleOption(value: true, label: "分"),
                        ]
                    )
                    .frame(width: 84)
                }

                Button("应用") {
                    applyCustom()
                }
                .buttonStyle(MochyButtonStyle(.quiet, size: .sm))
                .disabled(isBusy || customText.trimmingCharacters(in: .whitespaces).isEmpty)
            }

            if let localError {
                Text(localError)
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.dangerInk)
            }
        }
    }

    private func applyCustom() {
        let trimmed = customText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let rawNum = Int(trimmed), rawNum >= 0 else {
            localError = "请输入非负整数"
            return
        }
        let sec = (allowMinutes && useMinutes) ? rawNum * 60 : rawNum
        guard sec == 0 || (minBound...maxBound).contains(sec) else {
            localError = "有效范围为 0（关闭）或 \(minBound)–\(maxBound) 秒"
            return
        }
        localError = nil
        customText = ""
        isFocused = false
        onCommit(sec)
    }
}
