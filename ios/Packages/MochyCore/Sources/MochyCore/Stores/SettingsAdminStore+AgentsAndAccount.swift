import Foundation

extension SettingsAdminStore {
    // MARK: - Agents & Registry

    public func loadAgentsBundle(includeMemorySections: Bool = false) async {
        let scope = captureScopeToken()
        isLoadingAgents = true
        errorMessage = nil
        defer { if isCurrentScopeToken(scope) { isLoadingAgents = false } }
        do {
            async let aTask = client.fetchAgents()
            async let tTask = client.fetchRegistryToolGroups()
            async let sTask = client.fetchRegistrySkills()
            let (agentResp, tools, skillList) = try await (aTask, tTask, sTask)
            guard isCurrentScopeToken(scope) else { return }
            agents = agentResp.agents
            defaultAgentConfig = agentResp.defaultConfig
            toolGroups = tools
            skills = skillList
            if includeMemorySections {
                do {
                    let loadedMemory = try await client.fetchMemorySections()
                    guard isCurrentScopeToken(scope) else { return }
                    memorySections = loadedMemory
                } catch {
                    if error is CancellationError { throw error }
                    guard isCurrentScopeToken(scope) else { return }
                    Self.logger.debug("Optional memory sections unavailable: \(error.localizedDescription)")
                    memorySections = []
                }
            }
        } catch {
            if error is CancellationError { return }
            guard isCurrentScopeToken(scope) else { return }
            errorMessage = error.localizedDescription
        }
    }

    @discardableResult
    public func createAgent(_ request: CreateAgentRequest) async throws -> ManagedAgent {
        let scope = captureScopeToken()
        let created = try await runScopedMutation(scope) { try await client.createAgent(request) }
        agents.append(created)
        return created
    }

    @discardableResult
    public func updateAgent(id: String, _ request: UpdateAgentRequest) async throws -> ManagedAgent {
        let scope = captureScopeToken()
        let updated = try await runScopedMutation(scope) { try await client.updateAgent(id: id, request) }
        if let idx = agents.firstIndex(where: { $0.id == updated.id }) {
            agents[idx] = updated
        }
        return updated
    }

    @discardableResult
    public func patchAgentOverrides(id: String, _ request: PatchAgentOverridesRequest) async throws -> ManagedAgent {
        let scope = captureScopeToken()
        let updated = try await runScopedMutation(scope) { try await client.patchAgentOverrides(id: id, request) }
        if let idx = agents.firstIndex(where: { $0.id == updated.id }) {
            agents[idx] = updated
        }
        return updated
    }

    public func deleteAgent(id: String, version: Int) async throws {
        let scope = captureScopeToken()
        try await runScopedMutation(scope) { try await client.deleteAgent(id: id, version: version) }
        agents.removeAll { $0.id == id }
    }

    public func reorderAgents(ids: [String]) async throws {
        let scope = captureScopeToken()
        let refreshed = try await runScopedMutation(scope) {
            try await client.reorderAgents(ids: ids)
            guard isCurrentScopeToken(scope) else { throw CancellationError() }
            return try await client.fetchAgents()
        }
        agents = refreshed.agents
    }

    /// Resolves a probed match hint (or upstream ID fallback) against imported `catalogModels`,
    /// matching either `id` (model key) or `catalogId`. Returns `nil` when no imported catalog
    /// model matches so callers fall back to `/unlinked`.
    public static func resolveCatalogModelForBinding(
        suggestedMatch: String?,
        upstreamId: String,
        in catalogModels: [CatalogModel]
    ) -> CatalogModel? {
        if let hint = suggestedMatch?.trimmingCharacters(in: .whitespacesAndNewlines), !hint.isEmpty {
            return catalogModels.first(where: { $0.id == hint || $0.catalogId == hint })
        }
        let trimmedUpstream = upstreamId.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmedUpstream.isEmpty else { return nil }
        return catalogModels.first(where: { $0.id == trimmedUpstream || $0.catalogId == trimmedUpstream })
    }

    /// Resolves a binding's target catalog model for unbinding. Unlinked bindings (`rawModelId`
    /// empty) return `("", nil)`; linked bindings require a resolved catalog model ID and version
    /// and return `nil` when unresolved rather than falling back to a business key or version `1`.
    public static func resolveUnbindTarget(
        rawModelId: String,
        in catalogModels: [CatalogModel]
    ) -> (catalogId: String, modelVersion: Int?)? {
        let trimmed = rawModelId.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return ("", nil) }
        guard let resolved = resolveCatalogModelForBinding(
            suggestedMatch: trimmed, upstreamId: "", in: catalogModels
        ) else { return nil }
        return (resolved.catalogId, resolved.version)
    }

    /// Resolves `from` and `to` sides of a channel binding replacement to real `catalogId` and
    /// `version` values via `resolveCatalogModelForBinding`, returning `nil` if a non-empty model
    /// target cannot be resolved in `catalogModels` (never passing business keys or hardcoded `1`).
    public static func buildReplaceBindingRequest(
        fromModelId: String,
        fromUpstream: String,
        fromBaseModelVersion: Int?,
        toModelId: String,
        toUpstream: String,
        channelVersion: Int,
        formats: [String],
        catalogModels: [CatalogModel]
    ) -> ReplaceBindingRequest? {
        let trimmedFrom = fromModelId.trimmingCharacters(in: .whitespacesAndNewlines)
        let fromSide: BindingSide
        if trimmedFrom.isEmpty {
            fromSide = BindingSide(model: "", upstream: fromUpstream, version: channelVersion)
        } else {
            guard let resolvedFrom = resolveCatalogModelForBinding(
                suggestedMatch: trimmedFrom, upstreamId: "", in: catalogModels
            ) else { return nil }
            fromSide = BindingSide(
                model: resolvedFrom.catalogId,
                upstream: fromUpstream,
                version: fromBaseModelVersion ?? resolvedFrom.version
            )
        }

        let trimmedTo = toModelId.trimmingCharacters(in: .whitespacesAndNewlines)
        let toSide: BindingSide
        if trimmedTo.isEmpty {
            toSide = BindingSide(model: "", upstream: toUpstream, version: channelVersion)
        } else {
            guard let resolvedTo = resolveCatalogModelForBinding(
                suggestedMatch: trimmedTo, upstreamId: "", in: catalogModels
            ) else { return nil }
            let toVer = (resolvedTo.catalogId == fromSide.model && fromBaseModelVersion != nil)
                ? (fromBaseModelVersion ?? resolvedTo.version)
                : resolvedTo.version
            toSide = BindingSide(model: resolvedTo.catalogId, upstream: toUpstream, version: toVer)
        }

        return ReplaceBindingRequest(from: fromSide, to: toSide, formats: formats)
    }

    /// Selects `.draft(...)` when edited connection parameters differ from the saved `channel`
    /// (base URL, non-empty/cleared API key, formats, endpoints, or execution location); otherwise
    /// probes the saved channel directly.
    public static func resolveDetailProbeTarget(
        channel: AdminChannel,
        draft: SettingsChannelEditDraft
    ) -> ChannelProbeTarget {
        let editedBaseUrl = draft.baseUrl.trimmingCharacters(in: .whitespacesAndNewlines)
        let savedBaseUrl = channel.baseUrl.trimmingCharacters(in: .whitespacesAndNewlines)
        let editedApiKey = draft.apiKeyDraft.trimmingCharacters(in: .whitespacesAndNewlines)
        let hasConnectionDiff = editedBaseUrl != savedBaseUrl
            || !editedApiKey.isEmpty
            || draft.clearKeyPending
            || draft.selectedFormats != Set(channel.supportedFormats)
            || draft.endpoints != channel.endpoints
            || draft.executionMode != channel.executionMode
            || (draft.executionMode == .machine && draft.machineId != channel.machineId)
        guard hasConnectionDiff else {
            return .saved(providerId: channel.id, channelId: channel.channelId, apiKey: nil)
        }
        let draftKey: String? = draft.clearKeyPending ? nil : (editedApiKey.isEmpty ? nil : editedApiKey)
        return .draft(
            baseUrl: editedBaseUrl,
            formats: Array(draft.selectedFormats).sorted(),
            endpoints: draft.endpoints,
            apiKey: draftKey,
            executionMode: draft.executionMode,
            machineId: draft.executionMode == .machine ? draft.machineId : nil
        )
    }

    /// Fingerprint of connection parameters that affect channel detail probing.
    public static func detailProbeSignature(for draft: SettingsChannelEditDraft) -> String {
        let url = draft.baseUrl.trimmingCharacters(in: .whitespacesAndNewlines)
        let formats = draft.selectedFormats.sorted().joined(separator: ",")
        let endpoints = draft.endpoints.keys.sorted().map { k -> String in
            let ep = draft.endpoints[k]
            return "\(k)=\(ep?.mode ?? "")|\(ep?.url ?? "")"
        }.joined(separator: ";")
        let machine = draft.executionMode == .machine ? draft.machineId : ""
        let key = draft.apiKeyDraft.trimmingCharacters(in: .whitespacesAndNewlines)
        return "\(url)|\(formats)|\(endpoints)|\(draft.executionMode.rawValue)|\(machine)|\(draft.clearKeyPending)|\(key)"
    }

    // MARK: - Web Search, Usage & Avatar

    public func loadWebSearchSettings() async {
        let scope = captureScopeToken()
        isLoadingSearch = true
        errorMessage = nil
        defer { if isCurrentScopeToken(scope) { isLoadingSearch = false } }
        do {
            let loaded = try await client.fetchWebSearchSettings()
            guard isCurrentScopeToken(scope) else { return }
            searchSettings = loaded
        } catch {
            if error is CancellationError { return }
            guard isCurrentScopeToken(scope) else { return }
            errorMessage = error.localizedDescription
        }
    }

    @discardableResult
    public func updateWebSearchSettings(_ update: WebSearchSettingsUpdate) async throws -> WebSearchSettings {
        let scope = captureScopeToken()
        let updated = try await runScopedMutation(scope) { try await client.updateWebSearchSettings(update) }
        searchSettings = updated
        return updated
    }

    public func loadUsageSummary(from: String? = nil, to: String? = nil) async {
        let scope = captureScopeToken()
        isLoadingUsage = true
        errorMessage = nil
        defer { if isCurrentScopeToken(scope) { isLoadingUsage = false } }
        do {
            let cells = try await client.fetchUsageSummary(from: from, to: to)
            guard isCurrentScopeToken(scope) else { return }
            usageCells = cells
            usageRollup = UsageStatsCalculator.rollup(cells)
        } catch {
            if error is CancellationError { return }
            guard isCurrentScopeToken(scope) else { return }
            errorMessage = error.localizedDescription
        }
    }

    public func uploadAvatar(data: Data, filename: String, mimeType: String) async throws {
        let scope = captureScopeToken()
        isUploadingAvatar = true
        defer { if isCurrentScopeToken(scope) { isUploadingAvatar = false } }
        try await runScopedMutation(scope) {
            try await client.uploadAvatar(data: data, filename: filename, mimeType: mimeType)
        }
        avatarVersion &+= 1
    }

    public func resetForScopeChange() {
        scopeGeneration &+= 1
        channels = []
        officialChannels = []
        channelPresets = []
        requestFormats = []
        routingPolicy = .defaultPolicy
        balancesByChannelId = [:]
        models = []
        modelPresets = []
        agents = []
        defaultAgentConfig = nil
        toolGroups = []
        skills = []
        memorySections = []
        searchSettings = nil
        usageCells = []
        usageRollup = .empty
        avatarVersion = 0
        isLoadingChannels = false
        isLoadingModels = false
        isLoadingAgents = false
        isLoadingSearch = false
        isLoadingUsage = false
        isUploadingAvatar = false
        errorMessage = nil
    }
}

public extension SettingsChannelNewDraft {
    mutating func applyProbeOutcome(
        result: ChannelProbeResult?,
        error: String?,
        signature: String?,
        importedModels: [CatalogModel]? = nil
    ) {
        guard let result, result.auth != "invalid", result.error == nil else {
            probeResult = nil
            if let error, !error.isEmpty {
                probeError = error
            } else if result?.auth == "invalid" {
                probeError = "API Key 验证被拒，请检查 Key 是否正确。"
            } else if let errKind = result?.error?.kind, !errKind.isEmpty {
                probeError = "探测失败（\(errKind)）"
            } else {
                probeError = "探测失败，请检查地址与网络。"
            }
            probeSignature = nil
            if createdChannel == nil { selectedUpstreamIDs = [] }
            // Preserve `hasCompletedProbe` across same-connection re-probe failures; only
            // connection parameter edits (`applyConnectionEdit`) reset auto-selection eligibility.
            return
        }
        probeResult = result
        probeError = error
        probeSignature = signature
        let returnedIDs = Set(result.models.map(\.id))
        if !hasCompletedProbe {
            if let importedModels {
                selectedUpstreamIDs = Set(result.models.compactMap { item in
                    guard let match = item.match?.trimmingCharacters(in: .whitespacesAndNewlines),
                          !match.isEmpty else { return nil }
                    return importedModels.contains(where: { $0.id == match || $0.catalogId == match }) ? item.id : nil
                })
            } else {
                selectedUpstreamIDs = Set(result.models.filter { $0.match?.isEmpty == false }.map(\.id))
            }
            hasCompletedProbe = true
        } else {
            selectedUpstreamIDs.formIntersection(returnedIDs)
        }
    }
}
