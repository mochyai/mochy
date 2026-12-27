import MochyCore
import SwiftUI
import UIKit
import UserNotifications

/// Device & Privacy groups inside `SettingsFeaturesPage`:
/// `本设备` (系统通知 + APNs, 外部链接, 触感反馈, 微交互音效) and `隐私与诊断` (参与体验改进计划).
struct SettingsFeaturesDeviceAndPrivacyGroups: View {
    let isSavingServerPref: Bool
    let onNotificationError: (String?) -> Void
    let onServerSave: (@escaping () async throws -> Void) -> Void

    @Environment(PreferencesStore.self) private var prefs
    @Environment(CapabilitiesStore.self) private var capabilitiesStore
    @Environment(AppDeviceController.self) private var deviceController
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens

    private var isSystemNotificationAuthorized: Bool {
        switch deviceController.notificationStatus {
        case .authorized, .provisional, .ephemeral: true
        default: false
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 28) {
            deviceGroup
            privacyGroup
        }
    }

    private var deviceGroup: some View {
        let serverPushEnabled = capabilitiesStore.push
        let notifIsOn = prefs.systemNotifications && isSystemNotificationAuthorized
        let pushPart = serverPushEnabled ? "服务端 APNs 已启用" : "服务端 APNs 未配置"

        return MochySettingsGroup(title: "本设备") {
            VStack(alignment: .leading, spacing: 6) {
                HStack(spacing: 12) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text("系统通知")
                            .font(MochyFont.body)
                            .foregroundStyle(tokens.ink)
                        Text("任务完成、提问或请求授权时通知你；正在看这个会话时不通知。（\(pushPart)）")
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.ink2)
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)

                    MochySwitchView(
                        isOn: Binding(
                            get: { notifIsOn },
                            set: { newValue in
                                tactile.modeToggle()
                                Task { await handleNotificationToggle(newValue) }
                            }
                        )
                    )
                    .accessibilityLabel("系统通知")
                    .accessibilityIdentifier("settings.enablePushButton")
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 6)
                .frame(minHeight: 56)

                if deviceController.notificationStatus == .denied {
                    Button("前往系统设置开启通知") {
                        if let url = URL(string: UIApplication.openSettingsURLString) {
                            UIApplication.shared.open(url)
                        }
                    }
                    .buttonStyle(MochyButtonStyle(.quiet, size: .sm))
                    .padding(.horizontal, 10)
                }
            }

            SettingsDisplayPillRow(
                title: "外部链接",
                subtitle: "点开指向其他网站的链接时的打开方式。",
                selection: Binding(
                    get: { prefs.openLinksInNewTab },
                    set: {
                        prefs.openLinksInNewTab = $0
                        tactile.branchSwitchTick()
                    }
                ),
                options: [
                    PillToggleOption(value: true, label: "Safari"),
                    PillToggleOption(value: false, label: "应用内"),
                ]
            )

            HStack(spacing: 12) {
                VStack(alignment: .leading, spacing: 2) {
                    Text("触感反馈")
                        .font(MochyFont.body)
                        .foregroundStyle(tokens.ink)
                    Text("在发送、切换档位与长按操作时提供轻柔物理反馈。")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink2)
                }
                .frame(maxWidth: .infinity, alignment: .leading)

                MochySwitchView(
                    isOn: Binding(
                        get: { prefs.hapticsEnabled },
                        set: {
                            prefs.hapticsEnabled = $0
                            if $0 { tactile.modeToggle() }
                        }
                    )
                )
                .accessibilityLabel("触感反馈")
                .accessibilityIdentifier("settings.hapticsToggle")
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 6)
            .frame(minHeight: 56)

            HStack(spacing: 12) {
                VStack(alignment: .leading, spacing: 2) {
                    Text("微交互音效")
                        .font(MochyFont.body)
                        .foregroundStyle(tokens.ink)
                    Text("自动遵循静音键，不打断音乐或播客。")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink2)
                }
                .frame(maxWidth: .infinity, alignment: .leading)

                MochySwitchView(
                    isOn: Binding(
                        get: { prefs.ambientSoundEnabled },
                        set: {
                            prefs.ambientSoundEnabled = $0
                            tactile.modeToggle()
                        }
                    )
                )
                .accessibilityLabel("微交互音效")
                .accessibilityIdentifier("settings.soundToggle")
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 6)
            .frame(minHeight: 56)
        }
    }

    private var privacyGroup: some View {
        MochySettingsGroup(title: "隐私与诊断") {
            HStack(spacing: 12) {
                VStack(alignment: .leading, spacing: 2) {
                    Text("参与体验改进计划")
                        .font(MochyFont.body)
                        .foregroundStyle(tokens.ink)
                    Text("开启后，将长期保存会话的模型请求、响应和聊天流原文，用于问题分析与体验改进。")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink2)
                }
                .frame(maxWidth: .infinity, alignment: .leading)

                MochySwitchView(
                    isOn: Binding(
                        get: { prefs.experienceImprovementEnabled },
                        set: { nextVal in
                            tactile.modeToggle()
                            onServerSave { try await prefs.setExperienceImprovementEnabled(nextVal) }
                        }
                    ),
                    isDisabled: isSavingServerPref
                )
                .accessibilityLabel("参与体验改进计划")
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 6)
            .frame(minHeight: 56)
        }
    }

    private func handleNotificationToggle(_ enabled: Bool) async {
        onNotificationError(nil)
        if let err = await deviceController.setSystemNotificationsEnabled(enabled, preferencesStore: prefs) {
            onNotificationError(err)
        }
    }
}
