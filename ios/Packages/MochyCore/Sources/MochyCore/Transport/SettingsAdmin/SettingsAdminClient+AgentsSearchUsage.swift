import Foundation

extension SettingsAdminClient {
    // MARK: - Agents & Registry

    public func fetchAgents() async throws -> ManagedAgentListResult {
        let req = try session.authorizedRequest(path: "/api/agents", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        let wire = try HTTPHelper.decode(APIAgentsResponse.self, from: data)
        let list = (wire.agents ?? []).filter { $0.readOnly != true }.map { $0.toDomain() }
        return ManagedAgentListResult(agents: list, defaultConfig: wire.defaultConfig?.toDomain())
    }

    public func createAgent(_ request: CreateAgentRequest) async throws -> ManagedAgent {
        struct Payload: Encodable { let spec: APIAgentSpecOut }
        let body = try JSONEncoder().encode(Payload(spec: APIAgentSpecOut(create: request)))
        let req = try session.authorizedRequest(path: "/api/agents", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(APIAgentItem.self, from: data).toDomain()
    }

    public func updateAgent(id: String, _ request: UpdateAgentRequest) async throws -> ManagedAgent {
        struct Payload: Encodable {
            let version: Int
            let spec: APIAgentSpecOut
        }
        let body = try JSONEncoder().encode(Payload(version: request.version, spec: APIAgentSpecOut(update: request)))
        let req = try session.authorizedRequest(
            path: "/api/agents/\(HTTPHelper.encodePathSegment(id))",
            method: "PUT",
            body: body
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(APIAgentItem.self, from: data).toDomain()
    }

    public func patchAgentOverrides(id: String, _ request: PatchAgentOverridesRequest) async throws -> ManagedAgent {
        let body = try JSONEncoder().encode(request)
        let req = try session.authorizedRequest(
            path: "/api/agents/\(HTTPHelper.encodePathSegment(id))",
            method: "PATCH",
            body: body
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(APIAgentItem.self, from: data).toDomain()
    }

    public func deleteAgent(id: String, version: Int) async throws {
        let req = try session.authorizedRequest(
            path: "/api/agents/\(HTTPHelper.encodePathSegment(id))",
            method: "DELETE",
            queryItems: [URLQueryItem(name: "version", value: String(version))]
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    public func reorderAgents(ids: [String]) async throws {
        struct Payload: Encodable { let ids: [String] }
        let body = try JSONEncoder().encode(Payload(ids: ids))
        let req = try session.authorizedRequest(path: "/api/agents/reorder", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    public func fetchRegistryToolGroups() async throws -> [String] {
        struct Envelope: Decodable { let groups: [String]? }
        let req = try session.authorizedRequest(path: "/api/tools", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(Envelope.self, from: data).groups ?? []
    }

    public func fetchRegistrySkills() async throws -> [SkillCatalogEntry] {
        struct WireSkill: Decodable {
            let name: String
            let description: String?
            let disableModelInvocation: Bool?
            private enum CodingKeys: String, CodingKey {
                case name, description
                case disableModelInvocation = "disable_model_invocation"
            }
        }
        struct Envelope: Decodable { let skills: [WireSkill]? }
        let req = try session.authorizedRequest(path: "/api/skills", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return (try HTTPHelper.decode(Envelope.self, from: data).skills ?? [])
            .filter { $0.disableModelInvocation != true }
            .map { SkillCatalogEntry(name: $0.name, description: $0.description ?? "") }
    }

    public func fetchMemorySections() async throws -> [MemorySection] {
        struct WireSection: Decodable {
            let name: String
            let description: String?
        }
        struct Envelope: Decodable { let sections: [WireSection]? }
        let req = try session.authorizedRequest(path: "/api/memory/sections", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return (try HTTPHelper.decode(Envelope.self, from: data).sections ?? [])
            .map { MemorySection(name: $0.name, description: $0.description ?? "") }
    }

    // MARK: - Web Search, Usage Stats & Account Avatar

    public func fetchWebSearchSettings() async throws -> WebSearchSettings {
        let req = try session.authorizedRequest(path: "/api/tools/web-settings", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(WebSearchSettings.self, from: data)
    }

    public func updateWebSearchSettings(_ update: WebSearchSettingsUpdate) async throws -> WebSearchSettings {
        let body = try JSONEncoder().encode(update)
        let req = try session.authorizedRequest(path: "/api/tools/web-settings", method: "PUT", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(WebSearchSettings.self, from: data)
    }

    public func fetchUsageSummary(from: String? = nil, to: String? = nil) async throws -> [UsageCell] {
        var items: [URLQueryItem] = []
        if let from, !from.isEmpty { items.append(URLQueryItem(name: "from", value: from)) }
        if let to, !to.isEmpty { items.append(URLQueryItem(name: "to", value: to)) }
        let req = try session.authorizedRequest(path: "/api/admin/usage/summary", method: "GET", queryItems: items)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode([UsageCell].self, from: data)
    }

    public func userAvatarURL(sub: String, version: Int? = nil) -> URL? {
        guard let origin = session.activeOrigin else { return nil }
        let path = "/api/user/\(HTTPHelper.encodePathSegment(sub))/avatar"
        guard let base = URL(string: path, relativeTo: origin)?.absoluteURL else { return nil }
        guard let version else { return base }
        var comps = URLComponents(url: base, resolvingAgainstBaseURL: true)
        comps?.queryItems = [URLQueryItem(name: "v", value: String(version))]
        return comps?.url ?? base
    }

    /// Uploads user avatar image (`POST /api/user/avatar` with multipart `file`, matching `web/src/shared/api/auth.ts`).
    public func uploadAvatar(data fileData: Data, filename: String, mimeType: String) async throws {
        let boundary = "MochyAvatar-\(UUID().uuidString)"
        var body = Data()
        let safeName = filename.replacingOccurrences(of: "\"", with: "_")
        body.append(Data("--\(boundary)\r\n".utf8))
        body.append(Data("Content-Disposition: form-data; name=\"file\"; filename=\"\(safeName)\"\r\n".utf8))
        body.append(Data("Content-Type: \(mimeType)\r\n\r\n".utf8))
        body.append(fileData)
        body.append(Data("\r\n--\(boundary)--\r\n".utf8))

        var req = try session.authorizedRequest(path: "/api/user/avatar", method: "POST", body: body)
        req.setValue("multipart/form-data; boundary=\(boundary)", forHTTPHeaderField: "Content-Type")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }
}
