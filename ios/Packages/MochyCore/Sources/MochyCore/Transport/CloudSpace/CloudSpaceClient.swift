import Foundation

@MainActor
public final class CloudSpaceClient {
    private let session: APISession

    public init(session: APISession) {
        self.session = session
    }

    func currentAuthContext() -> RequestAuthContext? {
        session.currentAuthContext()
    }

    public func fetchFiles(
        query: String? = nil,
        limit: Int? = nil,
        offset: Int? = nil,
        path: String? = nil
    ) async throws -> CloudFileListResponse {
        var items: [URLQueryItem] = []
        if let query, !query.isEmpty {
            items.append(URLQueryItem(name: "q", value: query))
        }
        if let limit {
            items.append(URLQueryItem(name: "limit", value: String(limit)))
        }
        if let offset {
            items.append(URLQueryItem(name: "offset", value: String(offset)))
        }
        if let path, !path.isEmpty {
            items.append(URLQueryItem(name: "path", value: path))
        }
        let req = try session.authorizedRequest(path: "/api/cloud-space/files", method: "GET", queryItems: items)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(CloudFileListResponse.self, from: data)
    }

    public func uploadFile(
        data fileData: Data,
        filename: String,
        mimeType: String = "application/octet-stream",
        path: String? = nil
    ) async throws -> CloudFile {
        try await uploadFile(
            data: fileData,
            filename: filename,
            mimeType: mimeType,
            path: path,
            expectedAuth: nil
        )
    }

    func uploadFile(
        data fileData: Data,
        filename: String,
        mimeType: String = "application/octet-stream",
        path: String? = nil,
        expectedAuth: RequestAuthContext?
    ) async throws -> CloudFile {
        let boundary = "MochyCloudSpace-\(UUID().uuidString)"
        var body = Data()
        func append(_ text: String) { body.append(Data(text.utf8)) }

        if let path, !path.isEmpty {
            append("--\(boundary)\r\n")
            append("Content-Disposition: form-data; name=\"path\"\r\n\r\n")
            append("\(path)\r\n")
        }

        let safeName = filename.replacingOccurrences(of: "\"", with: "_")
        append("--\(boundary)\r\n")
        append("Content-Disposition: form-data; name=\"file\"; filename=\"\(safeName)\"\r\n")
        append("Content-Type: \(mimeType)\r\n\r\n")
        body.append(fileData)
        append("\r\n--\(boundary)--\r\n")

        var req = try session.authorizedRequest(path: "/api/cloud-space/files", method: "POST", body: body)
        if let expectedAuth, HTTPHelper.authContext(from: req) != expectedAuth {
            throw CancellationError()
        }
        req.setValue("multipart/form-data; boundary=\(boundary)", forHTTPHeaderField: "Content-Type")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(CloudFile.self, from: data)
    }

    public func requestUploadPlan(path: String, files: [UploadPlanFile]) async throws -> UploadPlanResponse {
        struct Payload: Encodable {
            let path: String
            let files: [UploadPlanFile]
        }
        let body = try MochyJSON.makeEncoder().encode(Payload(path: path, files: files))
        let req = try session.authorizedRequest(path: "/api/cloud-space/upload-plan", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(UploadPlanResponse.self, from: data)
    }

    public func commitUploads(objectIds: [String]) async throws -> CloudSpaceCommitResponse {
        struct Payload: Encodable {
            let objectIds: [String]
            private enum CodingKeys: String, CodingKey { case objectIds = "object_ids" }
        }
        let body = try JSONEncoder().encode(Payload(objectIds: objectIds))
        let req = try session.authorizedRequest(path: "/api/cloud-space/commit", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(CloudSpaceCommitResponse.self, from: data)
    }

    public func createFolder(path: String) async throws -> CloudFile {
        struct Payload: Encodable { let path: String }
        let body = try JSONEncoder().encode(Payload(path: path))
        let req = try session.authorizedRequest(path: "/api/cloud-space/folders", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(CloudFile.self, from: data)
    }

    @discardableResult
    public func moveEntry(id: String, destPath: String) async throws -> CloudFile {
        struct Payload: Encodable {
            let destPath: String
            private enum CodingKeys: String, CodingKey { case destPath = "dest_path" }
        }
        let body = try JSONEncoder().encode(Payload(destPath: destPath))
        let encoded = HTTPHelper.encodePathSegment(id)
        let req = try session.authorizedRequest(
            path: "/api/cloud-space/entries/\(encoded)/move",
            method: "POST",
            body: body
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(CloudFile.self, from: data)
    }

    @discardableResult
    public func moveFolder(id: String, destPath: String) async throws -> MoveFolderResponse {
        struct Payload: Encodable {
            let destPath: String
            private enum CodingKeys: String, CodingKey { case destPath = "dest_path" }
        }
        let body = try JSONEncoder().encode(Payload(destPath: destPath))
        let encoded = HTTPHelper.encodePathSegment(id)
        let req = try session.authorizedRequest(
            path: "/api/cloud-space/folders/\(encoded)/move",
            method: "POST",
            body: body
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(MoveFolderResponse.self, from: data)
    }

    public func getDeleteImpact(id: String, isDir: Bool) async throws -> DeleteImpact {
        let segment = isDir ? "folders" : "entries"
        let encoded = HTTPHelper.encodePathSegment(id)
        let req = try session.authorizedRequest(
            path: "/api/cloud-space/\(segment)/\(encoded)/delete-impact",
            method: "GET"
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(DeleteImpact.self, from: data)
    }

    public func delete(
        id: String,
        isDir: Bool,
        force: Bool = false,
        impactToken: String? = nil
    ) async throws {
        let segment = isDir ? "folders" : "entries"
        let encoded = HTTPHelper.encodePathSegment(id)
        var items: [URLQueryItem] = []
        if force {
            items.append(URLQueryItem(name: "force", value: "true"))
        }
        if let impactToken, !impactToken.isEmpty {
            items.append(URLQueryItem(name: "impact_token", value: impactToken))
        }
        let req = try session.authorizedRequest(
            path: "/api/cloud-space/\(segment)/\(encoded)",
            method: "DELETE",
            queryItems: items
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        if resp.statusCode == 409, let conflict = Self.parseDeleteConflict(data: data) {
            throw conflict
        }
        try HTTPHelper.validate(data: data, response: resp)
    }

    public func fetchReferences(id: String) async throws -> [FileReference] {
        let encoded = HTTPHelper.encodePathSegment(id)
        let req = try session.authorizedRequest(
            path: "/api/cloud-space/entries/\(encoded)/references",
            method: "GET"
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        do {
            return try MochyJSON.makeDecoder().decode([FileReference].self, from: data)
        } catch {
            struct Envelope: Decodable { let references: [FileReference]? }
            let env = try HTTPHelper.decode(Envelope.self, from: data)
            return env.references ?? []
        }
    }

    public func getDownloadURL(id: String) async throws -> DownloadUrlResponse {
        let encoded = HTTPHelper.encodePathSegment(id)
        let req = try session.authorizedRequest(
            path: "/api/cloud-space/files/\(encoded)/download-url",
            method: "GET"
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(DownloadUrlResponse.self, from: data)
    }

    public func saveAttachment(_ request: SaveAttachmentRequest) async throws -> CloudFile {
        let body = try JSONEncoder().encode(request)
        let req = try session.authorizedRequest(
            path: "/api/cloud-space/save-attachment",
            method: "POST",
            body: body
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(CloudFile.self, from: data)
    }

    // MARK: - Conflict & URL Helpers

    static func parseDeleteConflict(data: Data) -> CloudDeleteConflictError? {
        struct WrappedConflict: Decodable {
            let error: String?
            let code: String?
            let message: String?
            let impact: DeleteImpact?
        }
        let decoder = MochyJSON.makeDecoder()
        do {
            let wrapped = try decoder.decode(WrappedConflict.self, from: data)
            if let impact = wrapped.impact {
                let drifted = wrapped.error == "delete_impact_changed" || wrapped.code == "delete_impact_changed"
                return CloudDeleteConflictError(impact: impact, drifted: drifted, message: wrapped.message ?? "")
            }
        } catch {
            // Fall through to direct DeleteImpact decoding.
        }
        do {
            let direct = try decoder.decode(DeleteImpact.self, from: data)
            let env: APIErrorEnvelope?
            do {
                env = try decoder.decode(APIErrorEnvelope.self, from: data)
            } catch {
                env = nil
            }
            let drifted = env?.error == "delete_impact_changed" || env?.code == "delete_impact_changed"
            return CloudDeleteConflictError(impact: direct, drifted: drifted, message: env?.message ?? "")
        } catch {
            return nil
        }
    }
}
