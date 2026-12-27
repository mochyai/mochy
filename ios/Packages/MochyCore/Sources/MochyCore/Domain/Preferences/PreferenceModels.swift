import Foundation

/// Light-mode surface style matching `web/src/shared/theme/palette.ts`.
public enum MochyLightStyle: String, Codable, Equatable, Hashable, CaseIterable, Identifiable, Sendable {
    case clear
    case classic

    public var id: String { rawValue }
}

/// App appearance mode matching `web/src/shared/stores/preferenceStore.ts`.
public enum MochyThemeMode: String, Codable, Equatable, Hashable, CaseIterable, Sendable {
    case light
    case dark
    case system
}

/// Session panel presentation matching `web/src/shared/stores/preferenceStore.ts`.
public enum MochySessionPanelLayout: String, Codable, Equatable, Hashable, CaseIterable, Sendable {
    case drawer
    case tiles
}

/// File inspector presentation matching `web/src/shared/stores/preferenceStore.ts`.
public enum MochyFileInspectorStyle: String, Codable, Equatable, Hashable, CaseIterable, Sendable {
    case inset
    case tapered
}

/// All 9 OKLCH accent presets from `web/src/shared/theme/palette.ts` and `MochyPalette.swift`.
public enum MochyAccentPresetID: String, Codable, Equatable, Hashable, CaseIterable, Identifiable, Sendable {
    case violet
    case indigo
    case steel
    case pine
    case champagne
    case rose
    case berry
    case iris
    case graphite

    public static let defaultPreset: MochyAccentPresetID = .violet

    public var id: String { rawValue }

    public var displayName: String {
        switch self {
        case .violet: return "紫"
        case .indigo: return "靛蓝"
        case .steel: return "钢蓝"
        case .pine: return "松绿"
        case .champagne: return "香槟金"
        case .rose: return "绯红"
        case .berry: return "莓红"
        case .iris: return "鸢尾"
        case .graphite: return "石墨"
        }
    }

    public var hue: Double {
        switch self {
        case .violet: return 286
        case .indigo: return 264
        case .steel: return 240
        case .pine: return 168
        case .champagne: return 66
        case .rose: return 10
        case .berry: return 345
        case .iris: return 318
        case .graphite: return 0
        }
    }

    public var isNeutral: Bool { self == .graphite }
}

/// Server-synced preference domain topic matching `web/src/shared/api/preferencesApi.ts`.
public enum PreferenceTopic: String, Codable, Equatable, Hashable, CaseIterable, Sendable {
    case memory
    case capture
    case model
    case all = "*"
}

/// Partial server-confirmed preference payload across `/api/memory/settings`,
/// `/api/experience/consent`, and `/api/model/settings`.
public struct ServerPreferencesPatch: Equatable, Sendable {
    public var memoryEnabled: Bool?
    public var memoryModel: String?
    public var memoryDefaultModel: String?
    public var memoryRetryAt: String?
    public var experienceImprovementEnabled: Bool?
    public var manualChannelSwitch: Bool?
    public var defaultImageModel: String?
    public var titleSummaryEnabled: Bool?
    public var titleSummaryModel: String?

    public init(
        memoryEnabled: Bool? = nil,
        memoryModel: String? = nil,
        memoryDefaultModel: String? = nil,
        memoryRetryAt: String? = nil,
        experienceImprovementEnabled: Bool? = nil,
        manualChannelSwitch: Bool? = nil,
        defaultImageModel: String? = nil,
        titleSummaryEnabled: Bool? = nil,
        titleSummaryModel: String? = nil
    ) {
        self.memoryEnabled = memoryEnabled
        self.memoryModel = memoryModel
        self.memoryDefaultModel = memoryDefaultModel
        self.memoryRetryAt = memoryRetryAt
        self.experienceImprovementEnabled = experienceImprovementEnabled
        self.manualChannelSwitch = manualChannelSwitch
        self.defaultImageModel = defaultImageModel
        self.titleSummaryEnabled = titleSummaryEnabled
        self.titleSummaryModel = titleSummaryModel
    }

    public var isEmpty: Bool {
        memoryEnabled == nil
            && memoryModel == nil
            && memoryDefaultModel == nil
            && memoryRetryAt == nil
            && experienceImprovementEnabled == nil
            && manualChannelSwitch == nil
            && defaultImageModel == nil
            && titleSummaryEnabled == nil
            && titleSummaryModel == nil
    }

    public mutating func merge(_ other: ServerPreferencesPatch) {
        if let v = other.memoryEnabled { memoryEnabled = v }
        if let v = other.memoryModel { memoryModel = v }
        if let v = other.memoryDefaultModel { memoryDefaultModel = v }
        if let v = other.memoryRetryAt { memoryRetryAt = v }
        if let v = other.experienceImprovementEnabled { experienceImprovementEnabled = v }
        if let v = other.manualChannelSwitch { manualChannelSwitch = v }
        if let v = other.defaultImageModel { defaultImageModel = v }
        if let v = other.titleSummaryEnabled { titleSummaryEnabled = v }
        if let v = other.titleSummaryModel { titleSummaryModel = v }
    }
}
