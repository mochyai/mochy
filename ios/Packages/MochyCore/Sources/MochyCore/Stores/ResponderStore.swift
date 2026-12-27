import Foundation
import Observation
import os

@Observable
@MainActor
public final class ResponderStore {
    private static let logger = Logger(subsystem: "ai.mochy.ios", category: "ResponderStore")
    public var mode: ResponderMode = .agent
    public private(set) var presets: [AgentPreset] = []
    public private(set) var models: [ModelEntry] = []
    public private(set) var defaultConfig: DefaultAgentConfig?
    public var selectedPresetId: String?
    public var selectedModelId: String?
    public var thinkingLevel: String = ThinkingRules.defaultLevel
    public private(set) var draftRouteHint: String?
    public private(set) var isLoading: Bool = false
    public private(set) var loadFailed: Bool = false

    private let session: AppSessionStore
    private let api: ResponderAPIClient
    private let userDefaults: UserDefaults
    private let storageKeyPrefix: String
    private var overridesByPreset: [String: PresetOverrides] = [:]
    private var temporaryOverrides: PresetOverrides = PresetOverrides()
    private var userModifiedSelection = false
    private var routeQueryGeneration: UInt64 = 0
    private var scopeGeneration: UInt64 = 0

    public init(
        session: AppSessionStore,
        userDefaults: UserDefaults = .standard,
        storageKeyPrefix: String = "mochy.ios"
    ) {
        self.session = session
        self.api = ResponderAPIClient(session: session.apiSession)
        self.userDefaults = userDefaults
        self.storageKeyPrefix = storageKeyPrefix
        restoreRememberedSelection()
    }

    /// Agent presets shown in the composer (excludes `mode == "chat"` presets per `composer.md` §4).
    public var selectablePresets: [AgentPreset] {
        presets.filter { $0.spec.mode != "chat" }
    }

    public var selectedPreset: AgentPreset? {
        guard mode == .agent, let id = selectedPresetId else { return nil }
        return selectablePresets.first(where: { $0.id == id })
    }

    public var selectedModel: Optional<ModelEntry> {
        if let id = selectedModelId {
            if let match = models.first(where: { $0.id == id || $0.key == id || $0.name == id }) {
                return match
            }
        }
        return models.first
    }

    public var thinkingLadder: [String] {
        selectedModel?.effectiveThinkingLadder ?? []
    }

    public var supportsThinking: Bool {
        !thinkingLadder.isEmpty && !(selectedModel?.isPureImage ?? false)
    }

    public var displayTitle: String {
        if mode == .agent, let preset = selectedPreset {
            return preset.name
        }
        return selectedModel?.name ?? "--"
    }

    // MARK: - Loading

    public func load() async {
        let capturedScope = scopeGeneration
        let capturedAccount = currentAccountKey
        isLoading = true
        loadFailed = false
        defer {
            if scopeGeneration == capturedScope {
                isLoading = false
            }
        }

        do {
            async let modelsTask = api.fetchModels()
            async let agentsTask = api.fetchAgents()
            let (loadedModels, loadedAgents) = try await (modelsTask, agentsTask)
            guard scopeGeneration == capturedScope, currentAccountKey == capturedAccount else { return }

            models = loadedModels
            presets = loadedAgents.agents
            defaultConfig = loadedAgents.defaultConfig

            reconcileSelectionWithCatalog()
        } catch {
            if error is CancellationError { return }
            guard scopeGeneration == capturedScope, currentAccountKey == capturedAccount else { return }
            loadFailed = true
        }
    }

    // MARK: - Selection Mutation

    public func setMode(_ newMode: ResponderMode) {
        guard mode != newMode else { return }
        userModifiedSelection = true
        if newMode == .chat {
            // Decouple Chat from Agent preset while remembering preset ID (`composer.md` §4).
            temporaryOverrides.thinking = thinkingLevel
        } else {
            // Returning to Agent: restore preset model/thinking if a preset is selected.
            if let presetId = selectedPresetId,
               let preset = selectablePresets.first(where: { $0.id == presetId }) {
                let ov = overridesByPreset[presetId]
                let modelRef = ov?.model ?? preset.spec.modelKey ?? preset.spec.model
                if let matched = findModel(matching: modelRef), matched.supportsTools {
                    selectedModelId = matched.id
                }
                let rawThinking = ov?.thinking ?? preset.spec.thinking
                thinkingLevel = normalizeThinking(rawThinking)
            } else if let current = selectedModel, !current.supportsTools {
                if let toolCapable = models.first(where: { $0.supportsTools }) {
                    selectedModelId = toolCapable.id
                }
            }
        }
        mode = newMode
        persistRememberedSelection()
    }

    public func selectPreset(id: String?) {
        userModifiedSelection = true
        mode = .agent
        selectedPresetId = id
        if let id, let preset = selectablePresets.first(where: { $0.id == id }) {
            let ov = overridesByPreset[id]
            let modelRef = ov?.model ?? preset.spec.modelKey ?? preset.spec.model
            if let matched = findModel(matching: modelRef) {
                selectedModelId = matched.id
            }
            thinkingLevel = normalizeThinking(ov?.thinking ?? preset.spec.thinking)
        }
        draftRouteHint = nil
        persistRememberedSelection()
    }

    public func selectModel(id: String) {
        userModifiedSelection = true
        selectedModelId = id
        if mode == .agent, let presetId = selectedPresetId {
            var ov = overridesByPreset[presetId] ?? PresetOverrides()
            ov.model = id
            overridesByPreset[presetId] = ov
        }
        thinkingLevel = normalizeThinking(thinkingLevel)
        draftRouteHint = nil
        persistRememberedSelection()
    }

    public func setThinkingLevel(_ level: String) {
        userModifiedSelection = true
        let normalized = normalizeThinking(level)
        thinkingLevel = normalized
        if mode == .agent, let presetId = selectedPresetId {
            var ov = overridesByPreset[presetId] ?? PresetOverrides()
            ov.thinking = normalized
            overridesByPreset[presetId] = ov
        } else {
            temporaryOverrides.thinking = normalized
        }
        persistRememberedSelection()
    }

    // MARK: - Draft Route Preview (`composer.md` §5)

    public func queryDraftRoute(forBranch branchId: String?) async {
        guard selectedModel != nil else {
            draftRouteHint = nil
            return
        }
        routeQueryGeneration &+= 1
        let gen = routeQueryGeneration
        let capturedScope = scopeGeneration
        let capturedAccount = currentAccountKey
        do {
            let preview = try await fetchDraftRoutePreview(forBranch: branchId, includeThinking: true)
            guard routeQueryGeneration == gen,
                  scopeGeneration == capturedScope,
                  currentAccountKey == capturedAccount else { return }
            draftRouteHint = preview?.hintText
        } catch {
            if routeQueryGeneration == gen,
               scopeGeneration == capturedScope,
               currentAccountKey == capturedAccount {
                draftRouteHint = nil
            }
        }
    }

    public func fetchDraftRouteHops(forBranch branchId: String?) async throws -> [RouteHop] {
        try await fetchDraftRoutePreview(forBranch: branchId, includeThinking: false)?.hops ?? []
    }

    private func fetchDraftRoutePreview(forBranch branchId: String?, includeThinking: Bool) async throws -> DraftRoutePreview? {
        guard let model = selectedModel else { return nil }
        let thinking = (includeThinking && supportsThinking && !thinkingLevel.isEmpty) ? thinkingLevel : nil
        return try await api.fetchRoutePreview(
            modelId: model.id,
            branchId: branchId,
            thinking: thinking
        )
    }

    public func clearDraftRouteHint() {
        routeQueryGeneration &+= 1
        draftRouteHint = nil
    }

    // MARK: - Resume From History (`composer.md` §4)

    public func resumeFromHistory(messages: [ChatMessageItem]) {
        guard !userModifiedSelection else { return }
        guard let lastAssistant = messages.last(where: { $0.role == .assistant && !$0.isHidden }) else {
            return
        }
        if let rawMode = lastAssistant.senderMode, let parsedMode = ResponderMode(rawValue: rawMode) {
            mode = parsedMode
        }
        if mode == .agent, let agentId = lastAssistant.senderAgentId,
           selectablePresets.contains(where: { $0.id == agentId }) {
            selectedPresetId = agentId
        }
        if let modelRef = lastAssistant.senderModel, let matched = findModel(matching: modelRef) {
            selectedModelId = matched.id
            thinkingLevel = normalizeThinking(thinkingLevel)
        }
    }

    public func markNewSession() {
        userModifiedSelection = false
        draftRouteHint = nil
        restoreRememberedSelection()
        reconcileSelectionWithCatalog()
    }

    // MARK: - Run Selection Builder

    public func buildSelectionOverrides() -> RunOverrides {
        let modelKey = selectedModel?.key ?? selectedModel?.id ?? selectedModelId
        let effectiveThinking: String? = supportsThinking ? thinkingLevel : nil

        if mode == .chat {
            // Pure Chat path (`composer.md` §4): never carries saved agent preset instructions or tools.
            return RunOverrides(
                presetID: "builtin:chat",
                model: modelKey,
                thinking: effectiveThinking,
                chat: true
            )
        }

        if let preset = selectedPreset {
            let ov = overridesByPreset[preset.id]
            return RunOverrides(
                presetID: preset.id,
                model: modelKey,
                thinking: effectiveThinking,
                tools: ov?.tools,
                skills: ov?.skills,
                imageModel: ov?.imageModel
            )
        }

        return RunOverrides(
            model: modelKey,
            thinking: effectiveThinking,
            tools: temporaryOverrides.tools,
            skills: temporaryOverrides.skills,
            imageModel: temporaryOverrides.imageModel
        )
    }

    public func resetForScopeChange() {
        scopeGeneration &+= 1
        routeQueryGeneration &+= 1
        mode = .agent
        presets = []
        models = []
        defaultConfig = nil
        selectedPresetId = nil
        selectedModelId = nil
        thinkingLevel = ThinkingRules.defaultLevel
        draftRouteHint = nil
        isLoading = false
        loadFailed = false
        overridesByPreset = [:]
        temporaryOverrides = PresetOverrides()
        userModifiedSelection = false
        restoreRememberedSelection()
    }

    public func reset() {
        resetForScopeChange()
    }

    // MARK: - Private Helpers

    private func findModel(matching ref: String) -> Optional<ModelEntry> {
        guard !ref.isEmpty else { return nil }
        return models.first(where: { $0.id == ref || $0.key == ref || $0.name == ref })
    }

    private func normalizeThinking(_ raw: String) -> String {
        let ladder = thinkingLadder
        guard !ladder.isEmpty else { return ThinkingRules.defaultLevel }
        return ThinkingRules.thinkingWithin(ThinkingRules.readThinking(raw), supported: ladder)
    }

    private func reconcileSelectionWithCatalog() {
        if let presetId = selectedPresetId, !selectablePresets.contains(where: { $0.id == presetId }) {
            selectedPresetId = nil
        }
        if let modelId = selectedModelId, findModel(matching: modelId) == nil {
            selectedModelId = nil
        }
        if selectedModelId == nil {
            if let preset = selectedPreset,
               let matched = findModel(matching: preset.spec.modelKey ?? preset.spec.model) {
                selectedModelId = matched.id
            } else if let def = defaultConfig,
                      let matched = findModel(matching: def.modelKey ?? def.model) {
                selectedModelId = matched.id
            } else {
                selectedModelId = models.first?.id
            }
        }
        thinkingLevel = normalizeThinking(thinkingLevel)
    }

    private var currentAccountKey: String? {
        guard let server = session.activeServer else { return nil }
        let sub = session.state.user?.sub ?? server.lastUser?.sub ?? "anon"
        return "\(server.id.uuidString):\(sub)"
    }

    private var rememberedStorageKey: String {
        let serverScope = session.activeServer?.id.uuidString ?? "default"
        let userScope = session.state.user?.sub ?? session.activeServer?.lastUser?.sub ?? "anon"
        return "\(storageKeyPrefix).rememberedSelection.\(serverScope).\(userScope).v1"
    }

    private func restoreRememberedSelection() {
        guard let data = userDefaults.data(forKey: rememberedStorageKey) else { return }
        let saved: RememberedSelection
        do {
            saved = try MochyJSON.makeDecoder().decode(RememberedSelection.self, from: data)
        } catch {
            Self.logger.debug("Ignoring unreadable remembered responder selection: \(error.localizedDescription)")
            return
        }
        mode = saved.mode
        selectedPresetId = saved.agentId
        selectedModelId = saved.modelId ?? saved.modelName
        overridesByPreset = saved.overrides
        temporaryOverrides = saved.temporary ?? PresetOverrides()
        if let th = saved.temporary?.thinking {
            thinkingLevel = ThinkingRules.readThinking(th)
        }
    }

    private func persistRememberedSelection() {
        let record = RememberedSelection(
            mode: mode,
            agentId: selectedPresetId,
            modelId: selectedModelId,
            modelName: selectedModel?.name,
            lastAgentModelId: (mode == .agent && selectedModel?.supportsTools == true) ? selectedModel?.id : nil,
            temporary: temporaryOverrides.isEmpty ? nil : temporaryOverrides,
            overrides: overridesByPreset
        )
        do {
            let data = try MochyJSON.makeEncoder().encode(record)
            userDefaults.set(data, forKey: rememberedStorageKey)
        } catch {
            Self.logger.error("Failed to persist responder selection: \(error.localizedDescription)")
        }
    }
}
