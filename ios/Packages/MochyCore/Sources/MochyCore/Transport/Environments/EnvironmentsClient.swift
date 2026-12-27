import Foundation

@MainActor
public final class EnvironmentsClient {
    let session: APISession

    public init(session: APISession) {
        self.session = session
    }

    // MARK: - Environments

    public func fetchEnvironments() async throws -> [ContainerDetail] {
        let req = try session.authorizedRequest(path: "/api/environments", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode([ContainerDetail].self, from: data)
    }

    public func fetchEnvironment(id: String) async throws -> ContainerDetail {
        let req = try session.authorizedRequest(
            path: "/api/environments/\(HTTPHelper.encodePathSegment(id))",
            method: "GET"
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(ContainerDetail.self, from: data)
    }

    public func createEnvironment(_ request: CreateEnvironmentRequest) async throws -> ContainerDetail {
        let body = try JSONEncoder().encode(request)
        let req = try session.authorizedRequest(path: "/api/environments", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(ContainerDetail.self, from: data)
    }

    public func renameEnvironment(id: String, name: String) async throws -> ContainerDetail {
        struct Payload: Encodable { let name: String }
        let body = try JSONEncoder().encode(Payload(name: name))
        let req = try session.authorizedRequest(
            path: "/api/environments/\(HTTPHelper.encodePathSegment(id))",
            method: "PATCH",
            body: body
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(ContainerDetail.self, from: data)
    }

    public func upgradeSpec(
        id: String,
        request: UpgradeEnvironmentSpecRequest
    ) async throws -> ContainerDetail {
        let body = try JSONEncoder().encode(request)
        let req = try session.authorizedRequest(
            path: "/api/environments/\(HTTPHelper.encodePathSegment(id))/spec",
            method: "PATCH",
            body: body
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try validateOrThrowWorldBusy(data: data, response: resp)
        return try HTTPHelper.decode(ContainerDetail.self, from: data)
    }

    public func wake(id: String) async throws -> ContainerDetail {
        let req = try session.authorizedRequest(
            path: "/api/environments/\(HTTPHelper.encodePathSegment(id))/wake",
            method: "POST",
            body: Data("{}".utf8)
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try validateOrThrowWorldBusy(data: data, response: resp)
        return try HTTPHelper.decode(ContainerDetail.self, from: data)
    }

    public func sleep(id: String) async throws -> ContainerDetail {
        let req = try session.authorizedRequest(
            path: "/api/environments/\(HTTPHelper.encodePathSegment(id))/sleep",
            method: "POST",
            body: Data("{}".utf8)
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try validateOrThrowWorldBusy(data: data, response: resp)
        return try HTTPHelper.decode(ContainerDetail.self, from: data)
    }

    public func deleteEnvironment(id: String) async throws {
        let req = try session.authorizedRequest(
            path: "/api/environments/\(HTTPHelper.encodePathSegment(id))",
            method: "DELETE",
            queryItems: [URLQueryItem(name: "confirm", value: "true")]
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try validateOrThrowWorldBusy(data: data, response: resp)
    }

    // MARK: - Environment Files

    public func fetchFiles(
        environmentId: String,
        path: String = "/",
        limit: Int = 100,
        cursor: String? = nil
    ) async throws -> ContainerFileListResponse {
        var items = [
            URLQueryItem(name: "path", value: path),
            URLQueryItem(name: "limit", value: String(limit)),
        ]
        if let cursor, !cursor.isEmpty {
            items.append(URLQueryItem(name: "cursor", value: cursor))
        }
        let req = try session.authorizedRequest(
            path: "/api/environments/\(HTTPHelper.encodePathSegment(environmentId))/files",
            method: "GET",
            queryItems: items
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(ContainerFileListResponse.self, from: data)
    }

    public func uploadFile(
        environmentId: String,
        data fileData: Data,
        filename: String,
        mimeType: String = "application/octet-stream"
    ) async throws -> UploadEnvironmentFileResponse {
        let boundary = "MochyEnvFile-\(UUID().uuidString)"
        var body = Data()
        let safeName = filename.replacingOccurrences(of: "\"", with: "_")
        body.append(Data("--\(boundary)\r\n".utf8))
        body.append(Data("Content-Disposition: form-data; name=\"file\"; filename=\"\(safeName)\"\r\n".utf8))
        body.append(Data("Content-Type: \(mimeType)\r\n\r\n".utf8))
        body.append(fileData)
        body.append(Data("\r\n--\(boundary)--\r\n".utf8))

        var req = try session.authorizedRequest(
            path: "/api/environments/\(HTTPHelper.encodePathSegment(environmentId))/files",
            method: "POST",
            body: body
        )
        req.setValue("multipart/form-data; boundary=\(boundary)", forHTTPHeaderField: "Content-Type")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(UploadEnvironmentFileResponse.self, from: data)
    }

    // MARK: - Previews

    public func fetchPreviews(
        environmentId: String,
        isMachine: Bool = false
    ) async throws -> [PreviewGrant] {
        let items: [URLQueryItem] = isMachine
            ? [URLQueryItem(name: "target_kind", value: "local_host")]
            : []
        let req = try session.authorizedRequest(
            path: "/api/environments/\(HTTPHelper.encodePathSegment(environmentId))/previews",
            method: "GET",
            queryItems: items
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode([PreviewGrant].self, from: data)
    }

    public func createPreview(
        environmentId: String,
        request: CreatePreviewRequest
    ) async throws -> PreviewGrant {
        let body = try JSONEncoder().encode(request)
        let req = try session.authorizedRequest(
            path: "/api/environments/\(HTTPHelper.encodePathSegment(environmentId))/previews",
            method: "POST",
            body: body
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(PreviewGrant.self, from: data)
    }

    public func revokePreview(previewId: String) async throws {
        let req = try session.authorizedRequest(
            path: "/api/environments/previews/\(HTTPHelper.encodePathSegment(previewId))",
            method: "DELETE"
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    public func mintPreviewOpenTicket(previewId: String) async throws -> OpenTicketResult {
        let req = try session.authorizedRequest(
            path: "/api/environments/previews/\(HTTPHelper.encodePathSegment(previewId))/open-ticket",
            method: "POST",
            body: Data("{}".utf8)
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(OpenTicketResult.self, from: data)
    }

    // MARK: - Machines, Pairing & Default Environment

    public func fetchMachines() async throws -> [MachineInfo] {
        struct Envelope: Decodable { let machines: [MachineInfo]? }
        let req = try session.authorizedRequest(path: "/api/machines", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(Envelope.self, from: data).machines ?? []
    }

    public func fetchHostMachine() async throws -> HostMachineResponse {
        let req = try session.authorizedRequest(path: "/api/machines/host", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(HostMachineResponse.self, from: data)
    }

    public func renameMachine(id: String, name: String) async throws -> MachineInfo {
        struct Payload: Encodable { let name: String }
        let body = try JSONEncoder().encode(Payload(name: name))
        let req = try session.authorizedRequest(
            path: "/api/machines/\(HTTPHelper.encodePathSegment(id))",
            method: "PATCH",
            body: body
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(MachineInfo.self, from: data)
    }

    public func revokeMachine(id: String) async throws {
        let req = try session.authorizedRequest(
            path: "/api/machines/\(HTTPHelper.encodePathSegment(id))",
            method: "DELETE"
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    public func fetchInstallDownloadURL() async throws -> String {
        struct Envelope: Decodable {
            let downloadUrl: String?
            private enum CodingKeys: String, CodingKey { case downloadUrl = "download_url" }
        }
        let req = try session.authorizedRequest(path: "/api/machines/install", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(Envelope.self, from: data).downloadUrl ?? ""
    }

    public func fetchPairPreview(code: String) async throws -> PairPreview {
        let normalized = normalizePairCode(code)
        let req = try session.authorizedRequest(
            path: "/api/machines/pair/\(HTTPHelper.encodePathSegment(normalized))",
            method: "GET"
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(PairPreview.self, from: data)
    }

    public func fetchPairPreview(token: String) async throws -> PairPreview {
        let req = try session.authorizedRequest(
            path: "/api/machines/pair",
            method: "GET",
            queryItems: [URLQueryItem(name: "token", value: token)]
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(PairPreview.self, from: data)
    }

    public func confirmPair(code: String, name: String) async throws -> PairConfirmResponse {
        struct Payload: Encodable {
            let code: String
            let name: String
        }
        let body = try JSONEncoder().encode(Payload(code: normalizePairCode(code), name: name))
        let req = try session.authorizedRequest(path: "/api/machines/pair/confirm", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(PairConfirmResponse.self, from: data)
    }

    public func confirmPair(token: String, name: String) async throws -> PairConfirmResponse {
        struct Payload: Encodable {
            let token: String
            let name: String
        }
        let body = try JSONEncoder().encode(Payload(token: token, name: name))
        let req = try session.authorizedRequest(path: "/api/machines/pair/confirm", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(PairConfirmResponse.self, from: data)
    }

    public func fetchDefaultEnvironment() async throws -> DefaultEnvironmentResponse {
        let req = try session.authorizedRequest(path: "/api/environment/default", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(DefaultEnvironmentResponse.self, from: data)
    }

    @discardableResult
    public func setDefaultEnvironment(machineId: String) async throws -> String {
        struct Payload: Encodable {
            let machineId: String
            private enum CodingKeys: String, CodingKey { case machineId = "machine_id" }
        }
        let trimmed = machineId.trimmingCharacters(in: .whitespacesAndNewlines)
        let body = try JSONEncoder().encode(Payload(machineId: trimmed))
        let req = try session.authorizedRequest(path: "/api/environment/default", method: "PUT", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return trimmed
    }

    // MARK: - Helpers

    private func validateOrThrowWorldBusy(data: Data, response: HTTPURLResponse) throws {
        if response.statusCode == 409, let busy = Self.parseWorldBusy(data: data) {
            throw busy
        }
        try HTTPHelper.validate(data: data, response: response)
    }

    static func parseWorldBusy(data: Data) -> WorldBusyError? {
        struct BusyBody: Decodable {
            let error: String?
            let message: String?
            let activeHolds: [String]?
            private enum CodingKeys: String, CodingKey {
                case error, message
                case activeHolds = "active_holds"
            }
        }
        let body: BusyBody
        do {
            body = try JSONDecoder().decode(BusyBody.self, from: data)
        } catch {
            return nil
        }
        guard body.error == "world_busy" else {
            return nil
        }
        let msg = (body.message?.isEmpty == false) ? body.message! : "环境有活跃任务"
        return WorldBusyError(message: msg, activeHolds: body.activeHolds ?? [])
    }
}
