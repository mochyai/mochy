import Foundation

extension SettingsAdminClient {
    // MARK: - Models

    public func fetchModels() async throws -> [CatalogModel] {
        let req = try session.authorizedRequest(path: "/api/models", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode([APICatalogModel].self, from: data)
            .filter { $0.officialOnly != true }
            .map { $0.toDomain() }
    }

    public func fetchModelPresets() async throws -> [ModelPreset] {
        let req = try session.authorizedRequest(path: "/api/models/presets", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode([APIModelPreset].self, from: data).map { $0.toDomain() }
    }

    public func fetchModelRoutePreview(modelId: String, branchId: String? = nil) async throws -> [ModelRouteHop] {
        let envelope = try await RoutePreviewTransport.fetchRaw(
            session: session,
            modelId: modelId,
            branchId: branchId,
            emptyOnNotFoundOrConflict: true
        )
        let visibleSkipReasons: Set<String> = ["machine_unavailable", "client_executor_unavailable"]
        let hops = envelope.hops ?? []
        return hops
            .filter { ($0.available == true) || ($0.reason.map { visibleSkipReasons.contains($0) } ?? false) }
            .map { h in
                let visibleReason = h.reason.flatMap { visibleSkipReasons.contains($0) ? $0 : nil }
                let expires = (h.stickyExpiresInMs ?? 0) > 0 ? h.stickyExpiresInMs : nil
                return ModelRouteHop(
                    providerId: (h.key?.isEmpty == false) ? h.key! : h.channel,
                    providerName: h.name ?? h.channel,
                    executionMode: h.location?.executionMode ?? .server,
                    available: h.available ?? false,
                    reason: visibleReason,
                    sticky: h.sticky == true,
                    stickyExpiresInMs: expires
                )
            }
    }

    public func matchUpstreamModel(_ upstream: String) async throws -> String {
        struct Payload: Encodable { let upstream: String }
        struct Response: Decodable { let match: String }
        let body = try JSONEncoder().encode(Payload(upstream: upstream))
        let req = try session.authorizedRequest(path: "/api/models/match", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(Response.self, from: data).match
    }

    public func createCatalogModel(_ request: CreateCatalogModelRequest) async throws -> CatalogModel {
        struct PriorityOrderItem: Encodable {
            let channel: String
            let upstream: String
        }
        struct PriorityBox: Encodable {
            let enabled: Bool
            let order: [PriorityOrderItem]?
        }
        struct Payload: Encodable {
            let key: String
            let name: String
            let description: String?
            let contextWindow: Int?
            let maxOutput: Int?
            let compactionMode: CompactionMode?
            let compactionThreshold: Int?
            let referenceModel: String?
            let instructions: String?
            let thinkingLevels: [String]?
            let priority: PriorityBox?
            private enum CodingKeys: String, CodingKey {
                case key, name, description, instructions, priority
                case contextWindow = "context_window"
                case maxOutput = "max_output"
                case compactionMode = "compaction_mode"
                case compactionThreshold = "compaction_threshold"
                case referenceModel = "reference_model"
                case thinkingLevels = "thinking_levels"
            }
        }
        var priority: PriorityBox?
        if request.providerPriorityEnabled != nil || request.providerPriority != nil {
            priority = PriorityBox(
                enabled: request.providerPriorityEnabled ?? false,
                order: request.providerPriority?.map {
                    PriorityOrderItem(channel: $0.providerId, upstream: $0.apiModelId)
                }
            )
        }
        let body = try JSONEncoder().encode(
            Payload(
                key: request.id,
                name: request.name,
                description: request.description,
                contextWindow: request.contextWindow,
                maxOutput: request.maxOutput,
                compactionMode: request.compactionMode,
                compactionThreshold: request.compactionThreshold,
                referenceModel: request.referenceModel,
                instructions: request.instructions,
                thinkingLevels: request.thinkingLevels,
                priority: priority
            )
        )
        let req = try session.authorizedRequest(path: "/api/catalog", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(APICatalogModel.self, from: data).toDomain()
    }

    public func updateCatalogModel(id: String, _ request: UpdateCatalogModelRequest) async throws -> CatalogModel {
        struct PriorityOrderItem: Encodable {
            let channel: String
            let upstream: String
        }
        struct PriorityPatch: Encodable {
            let enabled: Bool?
            let order: [PriorityOrderItem]?
        }
        struct Payload: Encodable {
            let version: Int
            let name: String?
            let description: String?
            let contextWindow: Int?
            let maxOutput: Int?
            let compactionMode: CompactionMode?
            let compactionThreshold: Int?
            let referenceModel: String?
            let instructions: String?
            let thinkingLevels: ThinkingLevelsPatch?
            let priority: PriorityPatch?

            private enum CodingKeys: String, CodingKey {
                case version, name, description, instructions, priority
                case contextWindow = "context_window"
                case maxOutput = "max_output"
                case compactionMode = "compaction_mode"
                case compactionThreshold = "compaction_threshold"
                case referenceModel = "reference_model"
                case thinkingLevels = "thinking_levels"
            }

            func encode(to encoder: Encoder) throws {
                var c = encoder.container(keyedBy: CodingKeys.self)
                try c.encode(version, forKey: .version)
                if let name { try c.encode(name, forKey: .name) }
                if let description { try c.encode(description, forKey: .description) }
                if let contextWindow { try c.encode(contextWindow, forKey: .contextWindow) }
                if let maxOutput { try c.encode(maxOutput, forKey: .maxOutput) }
                if let compactionMode { try c.encode(compactionMode, forKey: .compactionMode) }
                if let compactionThreshold { try c.encode(compactionThreshold, forKey: .compactionThreshold) }
                if let referenceModel { try c.encode(referenceModel, forKey: .referenceModel) }
                if let instructions { try c.encode(instructions, forKey: .instructions) }
                if let thinkingLevels {
                    switch thinkingLevels {
                    case .custom(let levels):
                        try c.encode(levels, forKey: .thinkingLevels)
                    case .resetToOfficial:
                        try c.encodeNil(forKey: .thinkingLevels)
                    }
                }
                if let priority { try c.encode(priority, forKey: .priority) }
            }
        }
        var priority: PriorityPatch?
        if request.providerPriorityEnabled != nil || request.providerPriority != nil {
            priority = PriorityPatch(
                enabled: request.providerPriorityEnabled,
                order: request.providerPriority?.map {
                    PriorityOrderItem(channel: $0.providerId, upstream: $0.apiModelId)
                }
            )
        }
        let body = try JSONEncoder().encode(
            Payload(
                version: request.version,
                name: request.name,
                description: request.description,
                contextWindow: request.contextWindow,
                maxOutput: request.maxOutput,
                compactionMode: request.compactionMode,
                compactionThreshold: request.compactionThreshold,
                referenceModel: request.referenceModel,
                instructions: request.instructions,
                thinkingLevels: request.thinkingLevels,
                priority: priority
            )
        )
        let req = try session.authorizedRequest(
            path: "/api/catalog/\(HTTPHelper.encodePathSegment(id))",
            method: "PATCH",
            body: body
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(APICatalogModel.self, from: data).toDomain()
    }

    public func deleteCatalogModel(id: String, version: Int = 1) async throws {
        let req = try session.authorizedRequest(
            path: "/api/catalog/\(HTTPHelper.encodePathSegment(id))",
            method: "DELETE",
            queryItems: [URLQueryItem(name: "version", value: String(version))]
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    public func reorderCatalogModels(ids: [String]) async throws {
        struct Payload: Encodable { let ids: [String] }
        let body = try JSONEncoder().encode(Payload(ids: ids))
        let req = try session.authorizedRequest(path: "/api/catalog/reorder", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    public func resetCatalogModels() async throws -> [CatalogModel] {
        let req = try session.authorizedRequest(path: "/api/catalog/reset", method: "POST")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode([APICatalogModel].self, from: data)
            .filter { $0.officialOnly != true }
            .map { $0.toDomain() }
    }
}
