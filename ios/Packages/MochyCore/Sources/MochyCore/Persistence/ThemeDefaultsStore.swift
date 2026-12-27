import Foundation

/// Persistence helper for reading and writing the active accent preset and light surface style
/// across the main app and the App Group suite shared with extensions.
public enum ThemeDefaultsStore {
    public static let defaultAppGroupSuiteName = "group.ai.mochy.ios"
    public static let appGroupInfoDictionaryKey = "MochyAppGroupIdentifier"
    public static let accentKey = "mochy.theme.accent"
    public static let lightStyleKey = "mochy.theme.lightStyle"
    public static let showShadowKey = "mochy.theme.showShadow"

    public static var appGroupSuiteName: String {
        if let raw = Bundle.main.object(forInfoDictionaryKey: appGroupInfoDictionaryKey) as? String {
            let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
            if !trimmed.isEmpty, !trimmed.contains("$(") {
                return trimmed
            }
        }
        return defaultAppGroupSuiteName
    }

    public static func saveAccentPreset(
        _ preset: MochyAccentPresetID,
        suiteName: String = appGroupSuiteName
    ) {
        UserDefaults(suiteName: suiteName)?.set(preset.rawValue, forKey: accentKey)
    }

    public static func loadAccentPreset(
        suiteName: String = appGroupSuiteName,
        fallback: UserDefaults = .standard
    ) -> MochyAccentPresetID {
        if let raw = UserDefaults(suiteName: suiteName)?.string(forKey: accentKey),
           let preset = MochyAccentPresetID(rawValue: raw) {
            return preset
        }
        if let raw = fallback.string(forKey: accentKey),
           let preset = MochyAccentPresetID(rawValue: raw) {
            return preset
        }
        return .violet
    }

    public static func saveLightStyle(
        _ style: MochyLightStyle,
        suiteName: String = appGroupSuiteName
    ) {
        UserDefaults(suiteName: suiteName)?.set(style.rawValue, forKey: lightStyleKey)
    }

    public static func loadLightStyle(
        suiteName: String = appGroupSuiteName,
        fallback: UserDefaults = .standard
    ) -> MochyLightStyle {
        if let raw = UserDefaults(suiteName: suiteName)?.string(forKey: lightStyleKey),
           let style = MochyLightStyle(rawValue: raw) {
            return style
        }
        if let raw = fallback.string(forKey: lightStyleKey),
           let style = MochyLightStyle(rawValue: raw) {
            return style
        }
        return .clear
    }

    public static func saveShowShadow(
        _ showShadow: Bool,
        suiteName: String = appGroupSuiteName
    ) {
        UserDefaults(suiteName: suiteName)?.set(showShadow, forKey: showShadowKey)
    }

    public static func loadShowShadow(
        suiteName: String = appGroupSuiteName,
        fallback: UserDefaults = .standard
    ) -> Bool {
        if let suite = UserDefaults(suiteName: suiteName), suite.object(forKey: showShadowKey) != nil {
            return suite.bool(forKey: showShadowKey)
        }
        if fallback.object(forKey: showShadowKey) != nil {
            return fallback.bool(forKey: showShadowKey)
        }
        return true
    }
}
