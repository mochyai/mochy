import Foundation

/// All 9 Web settings sections in exact canonical order.
public enum SettingsSection: String, Hashable, CaseIterable, Identifiable, Sendable {
    case account
    case features
    case display
    case channels
    case models
    case agents
    case search
    case devices
    case usage

    public var id: String { rawValue }

    public var title: String {
        switch self {
        case .account: "账户"
        case .features: "功能"
        case .display: "显示"
        case .channels: "渠道"
        case .models: "模型"
        case .agents: "Agent"
        case .search: "网页搜索"
        case .devices: "我的设备"
        case .usage: "用量统计"
        }
    }

    public static func from(sectionName: String) -> SettingsSection? {
        switch sectionName.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
        case "account", "general", "servers", "about": .account
        case "features", "memory", "experience": .features
        case "display", "appearance": .display
        case "channels": .channels
        case "models": .models
        case "agents": .agents
        case "search": .search
        case "devices": .devices
        case "usage": .usage
        default: nil
        }
    }
}

/// Typed navigation destinations inside `SettingsView`'s `NavigationStack`.
public enum SettingsRoute: Hashable, Sendable {
    case section(SettingsSection)
    case featuresRouting
    case channelPresets
    case channelNew(presetId: String?)
    case channelDetail(channelId: String)
    case channelOfficialDetail(channelId: String)
    case channelModels(channelId: String)
    case modelNew
    case modelDetail(modelId: String)
    case agentNew
    case agentDetail(agentId: String)
}

/// Stable key for a single channel model binding editor draft.
public struct SettingsChannelBindingKey: Hashable, Sendable {
    public let channelId: String
    public let modelId: String
    public let upstreamId: String

    public init(channelId: String, modelId: String, upstreamId: String = "") {
        self.channelId = channelId
        self.modelId = modelId
        self.upstreamId = upstreamId
    }
}

/// Draft snapshot for `ChannelBindingSheet` keyed by `SettingsChannelBindingKey`.
public struct SettingsChannelBindingDraft: Equatable, Sendable {
    public var upstreamID: String
    public var targetModelID: String
    public var selectedFormats: Set<String>
    public var baseChannelVersion: Int?
    public var baseModelVersion: Int?
    public var didHydrate: Bool

    public init(
        upstreamID: String = "",
        targetModelID: String = "",
        selectedFormats: Set<String> = [],
        baseChannelVersion: Int? = nil,
        baseModelVersion: Int? = nil,
        didHydrate: Bool = false
    ) {
        self.upstreamID = upstreamID
        self.targetModelID = targetModelID
        self.selectedFormats = selectedFormats
        self.baseChannelVersion = baseChannelVersion
        self.baseModelVersion = baseModelVersion
        self.didHydrate = didHydrate
    }
}

/// Draft snapshot for `SettingsChannelNewPage` keyed by `SettingsRoute.channelNew(presetId:)`.
public struct SettingsChannelNewDraft: Equatable, Sendable {
    public var wizardSessionId: UUID
    public var probeGeneration: UInt64
    public var step: Int
    public var name: String
    public var baseUrl: String
    public var apiKey: String
    public var apiKeyRevision: Int
    public var showKey: Bool
    public var selectedFormats: Set<String>
    public var executionMode: ProviderExecutionMode
    public var machineId: String
    public var inlineImages: Bool
    public var showAdvancedConnection: Bool
    public var probeResult: ChannelProbeResult?
    public var probeError: String?
    public var selectedUpstreamIDs: Set<String>
    public var didSeedPreset: Bool
    public var createdChannel: AdminChannel?
    public var probeSignature: String?
    public var hasCompletedProbe: Bool

    public init(
        wizardSessionId: UUID = UUID(), probeGeneration: UInt64 = 0, step: Int = 1,
        name: String = "", baseUrl: String = "", apiKey: String = "", apiKeyRevision: Int = 0,
        showKey: Bool = false, selectedFormats: Set<String> = [],
        executionMode: ProviderExecutionMode = .server, machineId: String = "",
        inlineImages: Bool = false, showAdvancedConnection: Bool = false,
        probeResult: ChannelProbeResult? = nil, probeError: String? = nil,
        selectedUpstreamIDs: Set<String> = [], didSeedPreset: Bool = false,
        createdChannel: AdminChannel? = nil, probeSignature: String? = nil,
        hasCompletedProbe: Bool = false
    ) {
        self.wizardSessionId = wizardSessionId; self.probeGeneration = probeGeneration
        self.step = step; self.name = name; self.baseUrl = baseUrl; self.apiKey = apiKey
        self.apiKeyRevision = apiKeyRevision; self.showKey = showKey
        self.selectedFormats = selectedFormats; self.executionMode = executionMode
        self.machineId = machineId; self.inlineImages = inlineImages
        self.showAdvancedConnection = showAdvancedConnection; self.probeResult = probeResult
        self.probeError = probeError; self.selectedUpstreamIDs = selectedUpstreamIDs
        self.didSeedPreset = didSeedPreset; self.createdChannel = createdChannel
        self.probeSignature = probeSignature; self.hasCompletedProbe = hasCompletedProbe
    }

    public var computedProbeSignature: String {
        let url = baseUrl.trimmingCharacters(in: .whitespacesAndNewlines)
        let formats = selectedFormats.sorted().joined(separator: ",")
        let machine = executionMode == .machine ? machineId : ""
        return "\(url)|\(formats)|\(executionMode.rawValue)|\(machine)|\(apiKeyRevision)"
    }

    /// Reconciles connection edits against `previous`, invalidating stale probes and immediately
    /// resetting `isProbing` whenever `probeGeneration` advances so the probe button never locks.
    @discardableResult
    public mutating func applyConnectionEdit(
        from previous: SettingsChannelNewDraft,
        isProbing: inout Bool
    ) -> Bool {
        var mutated = false
        if previous.apiKey != apiKey {
            apiKeyRevision &+= 1
            mutated = true
        }
        if previous.computedProbeSignature != computedProbeSignature {
            probeGeneration &+= 1
            probeResult = nil
            probeError = nil
            probeSignature = nil
            hasCompletedProbe = false
            if createdChannel == nil { selectedUpstreamIDs = [] }
            isProbing = false
            mutated = true
        } else if let sig = probeSignature, sig != computedProbeSignature {
            probeResult = nil
            probeError = nil
            probeSignature = nil
            hasCompletedProbe = false
            if createdChannel == nil { selectedUpstreamIDs = [] }
            mutated = true
        }
        return mutated
    }
}

/// Draft snapshot for `SettingsChannelDetailPage` keyed by `SettingsRoute.channelDetail(channelId:)`.
public struct SettingsChannelEditDraft: Equatable, Sendable {
    public var name: String
    public var baseUrl: String
    public var apiKeyDraft: String
    public var clearKeyPending: Bool
    public var selectedFormats: Set<String>
    public var endpoints: [String: ProviderEndpoint]
    public var executionMode: ProviderExecutionMode
    public var machineId: String
    public var routingStickyText: String
    public var routingSlowText: String
    public var routingTimeoutText: String
    public var routingSlowAutoOverride: Int
    public var showRoutingSection: Bool
    public var showEndpointsSection: Bool
    public var didHydrate: Bool
    public var baseVersion: Int?
    public var editingBindingKey: SettingsChannelBindingKey?

    public init(
        name: String = "",
        baseUrl: String = "",
        apiKeyDraft: String = "",
        clearKeyPending: Bool = false,
        selectedFormats: Set<String> = [],
        endpoints: [String: ProviderEndpoint] = [:],
        executionMode: ProviderExecutionMode = .server,
        machineId: String = "",
        routingStickyText: String = "",
        routingSlowText: String = "",
        routingTimeoutText: String = "",
        routingSlowAutoOverride: Int = 0,
        showRoutingSection: Bool = false,
        showEndpointsSection: Bool = false,
        didHydrate: Bool = false,
        baseVersion: Int? = nil,
        editingBindingKey: SettingsChannelBindingKey? = nil
    ) {
        self.name = name
        self.baseUrl = baseUrl
        self.apiKeyDraft = apiKeyDraft
        self.clearKeyPending = clearKeyPending
        self.selectedFormats = selectedFormats
        self.endpoints = endpoints
        self.executionMode = executionMode
        self.machineId = machineId
        self.routingStickyText = routingStickyText
        self.routingSlowText = routingSlowText
        self.routingTimeoutText = routingTimeoutText
        self.routingSlowAutoOverride = routingSlowAutoOverride
        self.showRoutingSection = showRoutingSection
        self.showEndpointsSection = showEndpointsSection
        self.didHydrate = didHydrate
        self.baseVersion = baseVersion
        self.editingBindingKey = editingBindingKey
    }
}

/// Draft snapshot for `SettingsModelDetailPage` keyed by `.modelNew` or `.modelDetail(modelId:)`.
public struct SettingsModelEditDraft: Equatable, Sendable {
    public var keyInput: String
    public var nameInput: String
    public var descInput: String
    public var contextWindowText: String
    public var maxOutputText: String
    public var compactionMode: CompactionMode
    public var compactionThreshold: Int
    public var instructions: String
    public var thinkingLevels: [String]
    public var isCustomThinking: Bool
    public var priorityEnabled: Bool
    public var priorityOrder: [ProviderPriorityEntry]
    public var showAdvanced: Bool
    public var didHydrate: Bool
    public var baseVersion: Int?

    public init(
        keyInput: String = "",
        nameInput: String = "",
        descInput: String = "",
        contextWindowText: String = "",
        maxOutputText: String = "",
        compactionMode: CompactionMode = .sweet,
        compactionThreshold: Int = 160_000,
        instructions: String = "",
        thinkingLevels: [String] = [],
        isCustomThinking: Bool = false,
        priorityEnabled: Bool = false,
        priorityOrder: [ProviderPriorityEntry] = [],
        showAdvanced: Bool = false,
        didHydrate: Bool = false,
        baseVersion: Int? = nil
    ) {
        self.keyInput = keyInput
        self.nameInput = nameInput
        self.descInput = descInput
        self.contextWindowText = contextWindowText
        self.maxOutputText = maxOutputText
        self.compactionMode = compactionMode
        self.compactionThreshold = compactionThreshold
        self.instructions = instructions
        self.thinkingLevels = thinkingLevels
        self.isCustomThinking = isCustomThinking
        self.priorityEnabled = priorityEnabled
        self.priorityOrder = priorityOrder
        self.showAdvanced = showAdvanced
        self.didHydrate = didHydrate
        self.baseVersion = baseVersion
    }
}

/// Draft snapshot for `SettingsAgentDetailPage` keyed by `.agentNew` or `.agentDetail(agentId:)`.
public struct SettingsAgentEditDraft: Equatable, Sendable {
    public var mode: AgentWorkMode
    public var name: String
    public var descriptionText: String
    public var modelID: String
    public var imageModelID: String
    public var thinking: String
    public var systemPrompt: String
    public var selectedTools: Set<String>
    public var selectedSkills: Set<String>
    public var selectedMemorySections: Set<String>
    public var lockEnv: Bool
    public var didHydrate: Bool
    public var baseVersion: Int?

    public init(
        mode: AgentWorkMode = .agent,
        name: String = "",
        descriptionText: String = "",
        modelID: String = "",
        imageModelID: String = "",
        thinking: String = "",
        systemPrompt: String = "",
        selectedTools: Set<String> = [],
        selectedSkills: Set<String> = [],
        selectedMemorySections: Set<String> = [],
        lockEnv: Bool = false,
        didHydrate: Bool = false,
        baseVersion: Int? = nil
    ) {
        self.mode = mode
        self.name = name
        self.descriptionText = descriptionText
        self.modelID = modelID
        self.imageModelID = imageModelID
        self.thinking = thinking
        self.systemPrompt = systemPrompt
        self.selectedTools = selectedTools
        self.selectedSkills = selectedSkills
        self.selectedMemorySections = selectedMemorySections
        self.lockEnv = lockEnv
        self.didHydrate = didHydrate
        self.baseVersion = baseVersion
    }
}

/// Draft snapshot for unsaved per-provider API key inputs on `SettingsWebSearchPage`.
public struct SettingsWebSearchKeyDraft: Equatable, Sendable {
    public var keysByProvider: [String: String]
    public init(keysByProvider: [String: String] = [:]) { self.keysByProvider = keysByProvider }
}

/// Unified key indexing every Settings draft slot (route editor, channel binding sheet, or web search keys).
public enum SettingsDraftKey: Hashable, Sendable {
    case route(SettingsRoute)
    case channelBinding(SettingsChannelBindingKey)
    case webSearch
}

/// Single per-key state slot owned by `SettingsEditorDraftStore`.
public struct SettingsDraftSlot: Equatable, Sendable {
    public var draft: SettingsEditorDraft?
    public var isDirty: Bool
    public var submittingToken: UUID?
    public var bindingMutationCompleted: Bool
    public var revision: Int
    public var discardRevision: Int

    public var isSubmitting: Bool { submittingToken != nil }

    public init(
        draft: SettingsEditorDraft? = nil, isDirty: Bool = false, submittingToken: UUID? = nil,
        bindingMutationCompleted: Bool = false, revision: Int = 0, discardRevision: Int = 0
    ) {
        self.draft = draft; self.isDirty = isDirty; self.submittingToken = submittingToken
        self.bindingMutationCompleted = bindingMutationCompleted
        self.revision = revision; self.discardRevision = discardRevision
    }
}

/// Typed editor draft payload stored in `SettingsEditorDraftStore` keyed by `SettingsDraftKey`.
public enum SettingsEditorDraft: Equatable, Sendable {
    case channelNew(SettingsChannelNewDraft)
    case channelDetail(SettingsChannelEditDraft)
    case channelBinding(SettingsChannelBindingDraft)
    case model(SettingsModelEditDraft)
    case agent(SettingsAgentEditDraft)
    case webSearch(SettingsWebSearchKeyDraft)
}
