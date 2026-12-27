import Foundation
import Observation

/// Unified local display preferences + server-synced preferences store, matching
/// `web/src/shared/stores/preferenceStore.ts` defaults and concurrency/recovery semantics,
/// plus iOS-native `hapticsEnabled` and `ambientSoundEnabled`.
@Observable
@MainActor
public final class PreferencesStore {
    // MARK: - Local Display & Behavior Preferences (UserDefaults)

    public var theme: MochyThemeMode { didSet { saveString(theme.rawValue, key: .theme) } }
    public var accentPreset: MochyAccentPresetID {
        didSet {
            saveString(accentPreset.rawValue, key: .accentPreset)
            sharedUserDefaults?.set(accentPreset.rawValue, forKey: ThemeDefaultsStore.accentKey)
        }
    }
    public var lightStyle: MochyLightStyle {
        didSet {
            saveString(lightStyle.rawValue, key: .lightStyle)
            sharedUserDefaults?.set(lightStyle.rawValue, forKey: ThemeDefaultsStore.lightStyleKey)
        }
    }
    public var secondaryLongContentAutoCollapse: Bool {
        didSet { saveBool(secondaryLongContentAutoCollapse, key: .secondaryLongContentAutoCollapse) }
    }
    public var reasoningShowHeader: Bool { didSet { saveBool(reasoningShowHeader, key: .reasoningShowHeader) } }
    public var hideTimestamp: Bool { didSet { saveBool(hideTimestamp, key: .hideTimestamp) } }
    public var immersiveChat: Bool { didSet { saveBool(immersiveChat, key: .immersiveChat) } }
    public var conversationListCompact: Bool {
        didSet { saveBool(conversationListCompact, key: .conversationListCompact) }
    }
    public var conversationRunningHalo: Bool {
        didSet { saveBool(conversationRunningHalo, key: .conversationRunningHalo) }
    }
    public var conversationPeek: Bool { didSet { saveBool(conversationPeek, key: .conversationPeek) } }
    public var hideSubagentConversations: Bool {
        didSet { saveBool(hideSubagentConversations, key: .hideSubagentConversations) }
    }
    public var showShadow: Bool {
        didSet {
            saveBool(showShadow, key: .showShadow)
            sharedUserDefaults?.set(showShadow, forKey: ThemeDefaultsStore.showShadowKey)
        }
    }
    public var toolCallCompact: Bool { didSet { saveBool(toolCallCompact, key: .toolCallCompact) } }
    public var mergeToolCalls: Bool { didSet { saveBool(mergeToolCalls, key: .mergeToolCalls) } }
    public var autoExpandStreamingTools: Bool {
        didSet { saveBool(autoExpandStreamingTools, key: .autoExpandStreamingTools) }
    }
    public var sessionPanelLayout: MochySessionPanelLayout {
        didSet { saveString(sessionPanelLayout.rawValue, key: .sessionPanelLayout) }
    }
    public var fileInspectorStyle: MochyFileInspectorStyle {
        didSet { saveString(fileInspectorStyle.rawValue, key: .fileInspectorStyle) }
    }
    public var systemNotifications: Bool { didSet { saveBool(systemNotifications, key: .systemNotifications) } }
    public var openLinksInNewTab: Bool { didSet { saveBool(openLinksInNewTab, key: .openLinksInNewTab) } }

    // iOS-only hardware/sensory preferences (defaults: true)
    public var hapticsEnabled: Bool { didSet { saveBool(hapticsEnabled, key: .hapticsEnabled) } }
    public var ambientSoundEnabled: Bool { didSet { saveBool(ambientSoundEnabled, key: .ambientSoundEnabled) } }

    // MARK: - Server-Synced Preferences

    public private(set) var memoryEnabled: Bool = false
    public private(set) var memoryLoaded: Bool = false
    public private(set) var memoryModel: String = ""
    public private(set) var memoryDefaultModel: String = ""
    public private(set) var memoryRetryAt: String = ""
    public private(set) var experienceImprovementEnabled: Bool = false
    public private(set) var manualChannelSwitch: Bool = false
    public private(set) var defaultImageModel: String = ""
    public private(set) var titleSummaryEnabled: Bool = true
    public private(set) var titleSummaryModel: String = ""
    public private(set) var isLoadingServerPreferences: Bool = false
    public private(set) var lastServerError: String?

    private enum LocalKey: String {
        case theme
        case accentPreset
        case lightStyle
        case secondaryLongContentAutoCollapse
        case reasoningShowHeader
        case hideTimestamp
        case immersiveChat
        case conversationListCompact
        case conversationRunningHalo
        case conversationPeek
        case hideSubagentConversations
        case showShadow
        case toolCallCompact
        case mergeToolCalls
        case autoExpandStreamingTools
        case sessionPanelLayout
        case fileInspectorStyle
        case systemNotifications
        case openLinksInNewTab
        case hapticsEnabled
        case ambientSoundEnabled
    }

    private enum ServerDomain: CaseIterable {
        case memory
        case capture
        case model

        var topic: PreferenceTopic {
            switch self {
            case .memory: return .memory
            case .capture: return .capture
            case .model: return .model
            }
        }

        var rereadsOnDroppedWrite: Bool {
            switch self {
            case .memory, .model: return true
            case .capture: return false
            }
        }
    }

    private let api: PreferencesAPIClient?
    private let userDefaults: UserDefaults
    private let sharedUserDefaults: UserDefaults?
    private let storageKeyPrefix: String

    private var accountEpoch: UInt64 = 0
    private var topicSeq: [ServerDomain: UInt64] = [.memory: 0, .capture: 0, .model: 0]
    private var latestWriteSeq: [ServerDomain: UInt64] = [.memory: 0, .capture: 0, .model: 0]
    private var inFlightWrites: [ServerDomain: Int] = [.memory: 0, .capture: 0, .model: 0]
    private var pendingRecovery: [ServerDomain: Bool] = [.memory: false, .capture: false, .model: false]
    private var droppedWrite: [ServerDomain: Bool] = [.memory: false, .capture: false, .model: false]

    public init(
        session: AppSessionStore? = nil,
        userDefaults: UserDefaults = .standard,
        sharedUserDefaults: UserDefaults? = nil,
        storageKeyPrefix: String = "mochy.pref"
    ) {
        self.api = session.map { PreferencesAPIClient(session: $0.apiSession) }
        self.userDefaults = userDefaults
        self.sharedUserDefaults = sharedUserDefaults
        self.storageKeyPrefix = storageKeyPrefix

        let readStr: (LocalKey) -> String? = { key in
            userDefaults.string(forKey: "\(storageKeyPrefix).\(key.rawValue)")
        }
        let readBool: (LocalKey, Bool) -> Bool = { key, defaultValue in
            let fullKey = "\(storageKeyPrefix).\(key.rawValue)"
            guard userDefaults.object(forKey: fullKey) != nil else { return defaultValue }
            return userDefaults.bool(forKey: fullKey)
        }

        self.theme = readStr(.theme).flatMap(MochyThemeMode.init(rawValue:)) ?? .system
        self.accentPreset = readStr(.accentPreset).flatMap(MochyAccentPresetID.init(rawValue:)) ?? .defaultPreset
        self.lightStyle = readStr(.lightStyle).flatMap(MochyLightStyle.init(rawValue:)) ?? .clear
        self.secondaryLongContentAutoCollapse = readBool(.secondaryLongContentAutoCollapse, true)
        self.reasoningShowHeader = readBool(.reasoningShowHeader, false)
        self.hideTimestamp = readBool(.hideTimestamp, false)
        self.immersiveChat = readBool(.immersiveChat, true)
        self.conversationListCompact = readBool(.conversationListCompact, false)
        self.conversationRunningHalo = readBool(.conversationRunningHalo, true)
        self.conversationPeek = readBool(.conversationPeek, true)
        self.hideSubagentConversations = readBool(.hideSubagentConversations, false)
        self.showShadow = readBool(.showShadow, true)
        self.toolCallCompact = readBool(.toolCallCompact, true)
        self.mergeToolCalls = readBool(.mergeToolCalls, false)
        self.autoExpandStreamingTools = readBool(.autoExpandStreamingTools, true)
        self.sessionPanelLayout = readStr(.sessionPanelLayout).flatMap(MochySessionPanelLayout.init(rawValue:)) ?? .tiles
        self.fileInspectorStyle = readStr(.fileInspectorStyle).flatMap(MochyFileInspectorStyle.init(rawValue:)) ?? .inset
        self.systemNotifications = readBool(.systemNotifications, false)
        self.openLinksInNewTab = readBool(.openLinksInNewTab, true)
        self.hapticsEnabled = readBool(.hapticsEnabled, true)
        self.ambientSoundEnabled = readBool(.ambientSoundEnabled, true)

        sharedUserDefaults?.set(accentPreset.rawValue, forKey: ThemeDefaultsStore.accentKey)
        sharedUserDefaults?.set(lightStyle.rawValue, forKey: ThemeDefaultsStore.lightStyleKey)
        sharedUserDefaults?.set(showShadow, forKey: ThemeDefaultsStore.showShadowKey)
    }

    // MARK: - Local Helpers

    nonisolated public static func loadSharedThemeSnapshot(
        suiteName: String = ThemeDefaultsStore.appGroupSuiteName,
        fallback: UserDefaults = .standard
    ) -> (preset: MochyAccentPresetID, lightStyle: MochyLightStyle, showShadow: Bool) {
        (
            preset: ThemeDefaultsStore.loadAccentPreset(suiteName: suiteName, fallback: fallback),
            lightStyle: ThemeDefaultsStore.loadLightStyle(suiteName: suiteName, fallback: fallback),
            showShadow: ThemeDefaultsStore.loadShowShadow(suiteName: suiteName, fallback: fallback)
        )
    }

    public func cycleTheme() {
        switch theme {
        case .light: theme = .dark
        case .dark: theme = .system
        case .system: theme = .light
        }
    }

    // MARK: - Server Preference Sync

    /// Clears server-backed preferences on account/server switch so the prior account's values never leak.
    public func resetServerPreferences() {
        accountEpoch &+= 1
        for domain in ServerDomain.allCases {
            topicSeq[domain, default: 0] &+= 1
            latestWriteSeq[domain, default: 0] &+= 1
            inFlightWrites[domain] = 0
            pendingRecovery[domain] = false
            droppedWrite[domain] = false
        }
        memoryEnabled = false
        memoryLoaded = false
        memoryModel = ""
        memoryDefaultModel = ""
        memoryRetryAt = ""
        experienceImprovementEnabled = false
        manualChannelSwitch = false
        defaultImageModel = ""
        titleSummaryEnabled = true
        titleSummaryModel = ""
        lastServerError = nil
    }

    @discardableResult
    public func loadServerPreferences() async -> Bool {
        await reloadPreferenceTopic(.all)
    }

    /// Re-reads one domain or all three (`.all`). Partial failures or superseded topics preserve newer values.
    @discardableResult
    public func reloadPreferenceTopic(_ topic: PreferenceTopic) async -> Bool {
        guard let api else { return false }
        let domains: [ServerDomain] = switch topic {
        case .memory: [.memory]
        case .capture: [.capture]
        case .model: [.model]
        case .all: ServerDomain.allCases
        }
        let epoch = accountEpoch
        var readSeq: [ServerDomain: UInt64] = [:]
        for domain in domains {
            let next = topicSeq[domain, default: 0] &+ 1
            topicSeq[domain] = next
            readSeq[domain] = next
        }

        isLoadingServerPreferences = true
        defer { isLoadingServerPreferences = false }

        do {
            let prefs = try await api.getPreferences(topic: topic)
            guard epoch == accountEpoch else { return false }
            var confirmed = true
            for domain in domains {
                if inFlightWrites[domain, default: 0] > 0 || readSeq[domain] != topicSeq[domain] {
                    confirmed = false
                    continue
                }
                if !apply(domain: domain, patch: prefs) {
                    confirmed = false
                }
            }
            if confirmed {
                lastServerError = nil
            }
            return confirmed
        } catch {
            if epoch == accountEpoch {
                lastServerError = error.localizedDescription
            }
            return false
        }
    }

    public func setMemoryEnabled(_ value: Bool) async throws {
        try await updateServerPreference(.memory, patch: ServerPreferencesPatch(memoryEnabled: value))
    }

    public func setMemoryModel(_ model: String) async throws {
        try await updateServerPreference(.memory, patch: ServerPreferencesPatch(memoryModel: model))
    }

    public func setExperienceImprovementEnabled(_ value: Bool) async throws {
        try await updateServerPreference(.capture, patch: ServerPreferencesPatch(experienceImprovementEnabled: value))
    }

    public func setManualChannelSwitch(_ value: Bool) async throws {
        try await updateServerPreference(.model, patch: ServerPreferencesPatch(manualChannelSwitch: value))
    }

    public func setDefaultImageModel(_ model: String) async throws {
        try await updateServerPreference(.model, patch: ServerPreferencesPatch(defaultImageModel: model))
    }

    public func setTitleSummaryEnabled(_ value: Bool) async throws {
        try await updateServerPreference(.model, patch: ServerPreferencesPatch(titleSummaryEnabled: value))
    }

    public func setTitleSummaryModel(_ model: String) async throws {
        try await updateServerPreference(.model, patch: ServerPreferencesPatch(titleSummaryModel: model))
    }

    // MARK: - Private Helpers

    private func updateServerPreference(_ domain: ServerDomain, patch: ServerPreferencesPatch) async throws {
        guard let api else {
            throw MochyAPIError.notAuthenticated
        }
        let epoch = accountEpoch
        let writeId = latestWriteSeq[domain, default: 0] &+ 1
        latestWriteSeq[domain] = writeId
        topicSeq[domain, default: 0] &+= 1
        inFlightWrites[domain, default: 0] += 1

        var capturedError: Error?
        do {
            let confirmed = try await api.updatePreferences(patch)
            if epoch == accountEpoch {
                if writeId == latestWriteSeq[domain] {
                    pendingRecovery[domain] = false
                    apply(domain: domain, patch: confirmed)
                    lastServerError = nil
                } else if domain.rereadsOnDroppedWrite {
                    droppedWrite[domain] = true
                }
            }
        } catch {
            capturedError = error
            if epoch == accountEpoch {
                lastServerError = error.localizedDescription
                if writeId == latestWriteSeq[domain] {
                    pendingRecovery[domain] = true
                }
            }
        }

        if epoch == accountEpoch {
            inFlightWrites[domain] = max(0, inFlightWrites[domain, default: 1] - 1)
            topicSeq[domain, default: 0] &+= 1
            if inFlightWrites[domain, default: 0] == 0
                && (pendingRecovery[domain] == true || droppedWrite[domain] == true)
            {
                pendingRecovery[domain] = false
                droppedWrite[domain] = false
                await reloadPreferenceTopic(domain.topic)
            }
        }

        if let capturedError {
            throw capturedError
        }
    }

    @discardableResult
    private func apply(domain: ServerDomain, patch: ServerPreferencesPatch) -> Bool {
        switch domain {
        case .memory:
            guard let enabled = patch.memoryEnabled else { return false }
            memoryEnabled = enabled
            memoryLoaded = true
            if let model = patch.memoryModel { memoryModel = model }
            if let defModel = patch.memoryDefaultModel { memoryDefaultModel = defModel }
            if let retryAt = patch.memoryRetryAt { memoryRetryAt = retryAt }
            return true
        case .capture:
            guard let enabled = patch.experienceImprovementEnabled else { return false }
            experienceImprovementEnabled = enabled
            return true
        case .model:
            guard let manual = patch.manualChannelSwitch else { return false }
            manualChannelSwitch = manual
            if let imgModel = patch.defaultImageModel { defaultImageModel = imgModel }
            if let titleEnabled = patch.titleSummaryEnabled { titleSummaryEnabled = titleEnabled }
            if let titleModel = patch.titleSummaryModel { titleSummaryModel = titleModel }
            return true
        }
    }

    private func saveString(_ value: String, key: LocalKey) {
        userDefaults.set(value, forKey: "\(storageKeyPrefix).\(key.rawValue)")
    }

    private func saveBool(_ value: Bool, key: LocalKey) {
        userDefaults.set(value, forKey: "\(storageKeyPrefix).\(key.rawValue)")
    }
}
