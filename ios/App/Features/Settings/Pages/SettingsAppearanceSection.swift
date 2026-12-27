import MochyCore
import SwiftUI

/// Web-parity theme mode toggle and 9 circular 20pt OKLCH accent swatches (`36x36pt` touch target,
/// `2pt tokens.ink` active ring), live-bound to `PreferencesStore`.
struct SettingsAppearanceSection: View {
    let onSelectionFeedback: () -> Void

    @Environment(PreferencesStore.self) private var prefs
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var themeBinding: Binding<MochyThemeMode> {
        Binding(
            get: { prefs.theme },
            set: { newValue in
                prefs.theme = newValue
                onSelectionFeedback()
            }
        )
    }

    var body: some View {
        let themeOptions: [PillToggleOption<MochyThemeMode>] = [
            PillToggleOption(value: .light, label: "浅色"),
            PillToggleOption(value: .dark, label: "深色"),
            PillToggleOption(value: .system, label: "跟随系统"),
        ]

        VStack(alignment: .leading, spacing: 2) {
            SettingsDisplayPillRow(
                title: "主题",
                subtitle: nil,
                selection: themeBinding,
                options: themeOptions,
                pickerIdentifier: "settings.appearancePicker"
            )

            VStack(alignment: .leading, spacing: 8) {
                Text("主题色")
                    .font(MochyFont.body)
                    .foregroundStyle(tokens.ink)

                HStack(spacing: 4) {
                    ForEach(MochyAccentPresetID.allCases) { presetID in
                        accentSwatch(presetID)
                    }
                    Spacer(minLength: 0)
                }
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 8)
            .frame(minHeight: 52, alignment: .leading)
        }
    }

    private func accentSwatch(_ presetID: MochyAccentPresetID) -> some View {
        let swatchTokens = MochyTokens.derive(
            preset: presetID,
            isDark: colorScheme == .dark,
            lightStyle: prefs.lightStyle
        )
        let isSelected = prefs.accentPreset == presetID

        return Button {
            if reduceMotion {
                prefs.accentPreset = presetID
            } else {
                withAnimation(MochyMotion.pop) {
                    prefs.accentPreset = presetID
                }
            }
            onSelectionFeedback()
        } label: {
            ZStack {
                if isSelected {
                    Circle()
                        .strokeBorder(tokens.ink, lineWidth: 2)
                        .frame(width: 26, height: 26)
                }

                Circle()
                    .fill(swatchTokens.accent)
                    .frame(width: 20, height: 20)
                    .overlay {
                        Circle()
                            .strokeBorder(tokens.line, lineWidth: 1)
                    }
            }
            .frame(width: 36, height: 36)
            .contentShape(Circle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(presetID.displayName)
        .accessibilityAddTraits(isSelected ? [.isButton, .isSelected] : .isButton)
        .accessibilityIdentifier("settings.accent.\(presetID.rawValue)")
    }
}

/// Shared stacked/inline display preference row with `PillToggleView`.
struct SettingsDisplayPillRow<Value: Hashable & Sendable>: View {
    let title: String
    let subtitle: String?
    @Binding var selection: Value
    let options: [PillToggleOption<Value>]
    var pickerIdentifier: String? = nil

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        ViewThatFits(in: .horizontal) {
            HStack(spacing: 12) {
                labelStack
                Spacer(minLength: 8)
                pillControl
                    .frame(minWidth: options.count >= 3 ? 210 : 148, maxWidth: options.count >= 3 ? 240 : 196)
            }

            VStack(alignment: .leading, spacing: 8) {
                labelStack
                pillControl
            }
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 8)
        .frame(minHeight: 48, alignment: .leading)
    }

    private var labelStack: some View {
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
        .fixedSize(horizontal: false, vertical: true)
    }

    @ViewBuilder
    private var pillControl: some View {
        let toggle = PillToggleView(selection: $selection, options: options)
        if let pickerIdentifier {
            toggle
                .accessibilityElement(children: .contain)
                .accessibilityIdentifier(pickerIdentifier)
        } else {
            toggle
        }
    }
}

/// Shared display preference row with `MochySwitchView`.
struct SettingsDisplaySwitchRow: View {
    let title: String
    let subtitle: String?
    @Binding var isOn: Bool
    var onToggle: (() -> Void)? = nil

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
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

            MochySwitchView(
                isOn: Binding(
                    get: { isOn },
                    set: { newValue in
                        isOn = newValue
                        onToggle?()
                    }
                )
            )
            .accessibilityLabel(title)
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 6)
        .frame(minHeight: 48)
    }
}
