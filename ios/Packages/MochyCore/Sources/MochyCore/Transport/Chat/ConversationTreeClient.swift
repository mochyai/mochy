import Foundation

/// Typed REST & SSE helper client for conversation trees, branch files, attachment resolution,
/// branch environments, background tasks, timed monitors, channel switching, and activity search.
@MainActor
public struct ConversationTreeClient {
    public static let resolveAttachmentsBatchSize = 64

    private let session: APISession

    public init(session: APISession) {
        self.session = session
    }

    // MARK: - Conversation Tree & Branch Reads

    /// `GET /api/trees/{id}/messages` — flat tree snapshot deduplicated by row `no`.
    public func fetchTreeMessages(treeOrBranchId: String) async throws -> TreeMessagesSnapshot {
        struct TreeBranchDTO: Decodable {
            let branchId: String?
            let messages: [HistoryMapper.RowDTO]?
            private enum CodingKeys: String, CodingKey {
                case branchId = "branch_id"
                case messages
            }
        }
        struct TreeMessagesDTO: Decodable {
            let treeId: String?
            let branches: [TreeBranchDTO]?
            private enum CodingKeys: String, CodingKey {
                case treeId = "tree_id"
                case branches
            }
        }

        let encoded = HTTPHelper.encodePathSegment(treeOrBranchId)
        let req = try session.authorizedRequest(path: "/api/trees/\(encoded)/messages", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        let dto = try HTTPHelper.decode(TreeMessagesDTO.self, from: data)

        var seenNos = Set<Int64>()
        var flatRows: [HistoryMapper.RowDTO] = []
        for branch in dto.branches ?? [] {
            for row in branch.messages ?? [] {
                if seenNos.insert(row.no).inserted {
                    flatRows.append(row)
                }
            }
        }
        return TreeMessagesSnapshot(
            treeId: dto.treeId ?? treeOrBranchId,
            messages: HistoryMapper.mapRows(flatRows)
        )
    }

    /// `GET /api/branches/{id}/leaf` — resolves the descendant leaf branch to open.
    public func fetchBranchLeaf(branchId: String) async throws -> String {
        struct LeafDTO: Decodable {
            let branchId: String
            private enum CodingKeys: String, CodingKey { case branchId = "branch_id" }
        }
        let encoded = HTTPHelper.encodePathSegment(branchId)
        let req = try session.authorizedRequest(path: "/api/branches/\(encoded)/leaf", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(LeafDTO.self, from: data).branchId
    }

    /// `GET /api/branches/{id}/files` — lists uploaded, delivered, and referenced files.
    /// Returns `[]` on 404/405 matching `web/src/features/chat/api/branchFilesApi.ts`.
    public func fetchBranchFiles(branchId: String) async throws -> [BranchFileItem] {
        struct FilesEnvelope: Decodable {
            let files: [BranchFileItem]?
        }
        let encoded = HTTPHelper.encodePathSegment(branchId)
        let req = try session.authorizedRequest(path: "/api/branches/\(encoded)/files", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        if resp.statusCode == 404 || resp.statusCode == 405 {
            return []
        }
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(FilesEnvelope.self, from: data).files ?? []
    }

    /// `POST /api/branches/{id}/attachments/resolve` — resolves refs in batches of 64.
    public func resolveBranchAttachments(
        branchId: String,
        refs: [String]
    ) async throws -> [String: ResolvedAttachmentItem] {
        struct ResolveRequest: Encodable { let refs: [String] }
        struct ResolveResponse: Decodable { let resolved: [String: ResolvedAttachmentItem]? }

        var seen = Set<String>()
        let uniqueRefs = refs.filter { !$0.isEmpty && seen.insert($0).inserted }
        guard !uniqueRefs.isEmpty else { return [:] }

        let encoded = HTTPHelper.encodePathSegment(branchId)
        var merged: [String: ResolvedAttachmentItem] = [:]
        var idx = 0
        while idx < uniqueRefs.count {
            let end = min(idx + Self.resolveAttachmentsBatchSize, uniqueRefs.count)
            let batch = Array(uniqueRefs[idx..<end])
            idx = end

            let body = try JSONEncoder().encode(ResolveRequest(refs: batch))
            let req = try session.authorizedRequest(
                path: "/api/branches/\(encoded)/attachments/resolve",
                method: "POST",
                body: body
            )
            let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
            try HTTPHelper.validate(data: data, response: resp)
            let parsed = try HTTPHelper.decode(ResolveResponse.self, from: data)
            for (k, v) in parsed.resolved ?? [:] {
                merged[k] = v
            }
        }
        return merged
    }

    /// `GET /api/branches/{id}/attachments/content?ref=...` — fetches raw attachment bytes.
    public func fetchAttachmentContent(
        branchId: String,
        ref: String
    ) async throws -> (data: Data, mimeType: String) {
        let encoded = HTTPHelper.encodePathSegment(branchId)
        let req = try session.authorizedRequest(
            path: "/api/branches/\(encoded)/attachments/content",
            method: "GET",
            queryItems: [URLQueryItem(name: "ref", value: ref)]
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        let mime = resp.mimeType ?? resp.value(forHTTPHeaderField: "Content-Type") ?? "application/octet-stream"
        return (data, mime)
    }

    /// `POST /api/branches/{id}/switch-channel` — asks the active run to switch provider channels.
    public func switchChannel(
        branchId: String,
        to channelId: String? = nil,
        from previousProviderId: String? = nil
    ) async throws {
        var payload: [String: String] = [:]
        if let to = channelId?.trimmingCharacters(in: .whitespacesAndNewlines), !to.isEmpty {
            payload["to"] = to
        }
        if let from = previousProviderId?.trimmingCharacters(in: .whitespacesAndNewlines), !from.isEmpty {
            payload["from"] = from
        }
        let body = try JSONEncoder().encode(payload)
        let encoded = HTTPHelper.encodePathSegment(branchId)
        let req = try session.authorizedRequest(
            path: "/api/branches/\(encoded)/switch-channel",
            method: "POST",
            body: body
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    // MARK: - Branch Environment Mounts, Focus & Lock

    public func fetchBranchEnvironment(branchId: String) async throws -> BranchEnvironmentState {
        let encoded = HTTPHelper.encodePathSegment(branchId)
        let req = try session.authorizedRequest(path: "/api/branches/\(encoded)/environment", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(BranchEnvironmentState.self, from: data)
    }

    public func mountBranchMachine(branchId: String, machineId: String) async throws {
        let body = try JSONEncoder().encode(["machine_id": machineId])
        let encoded = HTTPHelper.encodePathSegment(branchId)
        let req = try session.authorizedRequest(
            path: "/api/branches/\(encoded)/environment/mounts",
            method: "POST",
            body: body
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    public func mountBranchWorld(branchId: String, worldId: String) async throws {
        let body = try JSONEncoder().encode(["world_id": worldId])
        let encoded = HTTPHelper.encodePathSegment(branchId)
        let req = try session.authorizedRequest(
            path: "/api/branches/\(encoded)/environment/mounts",
            method: "POST",
            body: body
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    public func unmountBranchMachine(branchId: String, machineId: String) async throws {
        let encodedBranch = HTTPHelper.encodePathSegment(branchId)
        let encodedMachine = HTTPHelper.encodePathSegment(machineId)
        let req = try session.authorizedRequest(
            path: "/api/branches/\(encodedBranch)/environment/mounts/\(encodedMachine)",
            method: "DELETE"
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    public func unmountBranchWorld(branchId: String, worldId: String) async throws {
        let encodedBranch = HTTPHelper.encodePathSegment(branchId)
        let encodedWorld = HTTPHelper.encodePathSegment(worldId)
        let req = try session.authorizedRequest(
            path: "/api/branches/\(encodedBranch)/environment/world-mounts/\(encodedWorld)",
            method: "DELETE"
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    public func setBranchEnvironmentFocus(branchId: String, focus: BranchFocusRequest) async throws {
        let payload: [String: String]
        switch focus {
        case .none:
            payload = ["kind": "none"]
        case .machine(let machineId):
            let trimmed = machineId.trimmingCharacters(in: .whitespacesAndNewlines)
            payload = trimmed.isEmpty ? ["kind": "none"] : ["kind": "machine", "machine_id": trimmed]
        case .sandbox(let worldId):
            let trimmed = worldId.trimmingCharacters(in: .whitespacesAndNewlines)
            payload = trimmed.isEmpty ? ["kind": "none"] : ["kind": "sandbox", "world_id": trimmed]
        }
        let body = try JSONEncoder().encode(payload)
        let encoded = HTTPHelper.encodePathSegment(branchId)
        let req = try session.authorizedRequest(
            path: "/api/branches/\(encoded)/environment/focus",
            method: "PUT",
            body: body
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    public func setBranchEnvironmentLock(branchId: String, locked: Bool) async throws -> BranchEnvironmentState? {
        struct LockBody: Encodable { let locked: Bool }
        let body = try JSONEncoder().encode(LockBody(locked: locked))
        let encoded = HTTPHelper.encodePathSegment(branchId)
        let req = try session.authorizedRequest(
            path: "/api/branches/\(encoded)/environment/lock",
            method: "PUT",
            body: body
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        guard !data.isEmpty else { return nil }
        return try HTTPHelper.decode(BranchEnvironmentState.self, from: data)
    }

    // MARK: - Background Tasks, Subagents & Timed Monitors

    public func fetchTreeTasks(treeId: String, includeAgents: Bool = true) async throws -> TreeTasksSnapshot {
        let encoded = HTTPHelper.encodePathSegment(treeId)
        let items = includeAgents ? [URLQueryItem(name: "agents", value: "1")] : []
        let req = try session.authorizedRequest(
            path: "/api/trees/\(encoded)/tasks",
            method: "GET",
            queryItems: items
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(TreeTasksSnapshot.self, from: data)
    }

    @discardableResult
    public func cancelTreeTask(treeId: String, taskId: String) async throws -> BackgroundTaskItem {
        let encodedTree = HTTPHelper.encodePathSegment(treeId)
        let encodedTask = HTTPHelper.encodePathSegment(taskId)
        let req = try session.authorizedRequest(
            path: "/api/trees/\(encodedTree)/tasks/\(encodedTask)/cancel",
            method: "POST"
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(BackgroundTaskItem.self, from: data)
    }

    public func cancelBranchRun(branchId: String, activeId: String? = nil) async throws {
        let encoded = HTTPHelper.encodePathSegment(branchId)
        let items = activeId.flatMap { $0.isEmpty ? nil : [URLQueryItem(name: "active_id", value: $0)] } ?? []
        let req = try session.authorizedRequest(
            path: "/api/branches/\(encoded)/cancel",
            method: "POST",
            queryItems: items
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    public func fetchTreeMonitors(treeId: String) async throws -> [MonitorItem] {
        struct MonitorsEnvelope: Decodable {
            let monitors: [MonitorItem]?
        }
        let encoded = HTTPHelper.encodePathSegment(treeId)
        let req = try session.authorizedRequest(path: "/api/trees/\(encoded)/monitors", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(MonitorsEnvelope.self, from: data).monitors ?? []
    }

    @discardableResult
    public func cancelTreeMonitor(treeId: String, monitorId: String) async throws -> MonitorItem {
        let encodedTree = HTTPHelper.encodePathSegment(treeId)
        let encodedMonitor = HTTPHelper.encodePathSegment(monitorId)
        let req = try session.authorizedRequest(
            path: "/api/trees/\(encodedTree)/monitors/\(encodedMonitor)/cancel",
            method: "POST"
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(MonitorItem.self, from: data)
    }

    // MARK: - Activity Search & Stream Helpers

    /// `GET /api/activity/search?q=...&limit=...` preserving `previous_titles`.
    public func searchConversations(query: String, limit: Int = 100) async throws -> [ActivitySearchResultItem] {
        struct SearchEnvelope: Decodable {
            let branches: [ActivitySearchResultItem]?
        }
        let trimmed = query.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return [] }
        let req = try session.authorizedRequest(
            path: "/api/activity/search",
            method: "GET",
            queryItems: [
                URLQueryItem(name: "q", value: trimmed),
                URLQueryItem(name: "limit", value: String(limit)),
            ]
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(SearchEnvelope.self, from: data).branches ?? []
    }

    /// `GET /api/activity/list?tree={treeId}` — single-tree snapshot for live map sync polling.
    public func fetchActivityTree(treeId: String) async throws -> ActivitySnapshotResponse {
        let req = try session.authorizedRequest(
            path: "/api/activity/list",
            method: "GET",
            queryItems: [URLQueryItem(name: "tree", value: treeId)]
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(ActivitySnapshotResponse.self, from: data)
    }

    public func makeActivityStreamRequest(
        limit: Int = ActivityStreamHelper.defaultPageLimit,
        known: [String: Int64] = [:]
    ) throws -> URLRequest {
        try ActivityStreamHelper.makeStreamRequest(session: session, limit: limit, known: known)
    }
}
