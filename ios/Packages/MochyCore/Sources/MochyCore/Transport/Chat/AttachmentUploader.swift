import CryptoKit
import Foundation
import os

/// Stateless uploader for chat image and raw file attachments: presigned direct PUT + commit
/// with multipart proxy fallback.
@MainActor
public struct AttachmentUploader {
    private static let logger = Logger(subsystem: "ai.mochy.ios", category: "AttachmentUploader")
    private let session: APISession

    public init(session: APISession) {
        self.session = session
    }

    private struct PresignResponse: Decodable {
        let uploadUrl: String
        let objectId: String?
        let uploadId: String?
        let s3Key: String
        let headers: [String: String]?

        private enum CodingKeys: String, CodingKey {
            case uploadUrl = "upload_url"
            case objectId = "object_id"
            case uploadId = "upload_id"
            case s3Key = "s3_key"
            case headers
        }
    }

    private struct UploadResponse: Decodable {
        let s3Key: String
        let name: String
        let mime: String
        let size: Int64

        private enum CodingKeys: String, CodingKey {
            case s3Key = "s3_key"
            case name, mime, size
        }
    }

    private struct S3KeyEnvelope: Decodable {
        let s3Key: String

        private enum CodingKeys: String, CodingKey {
            case s3Key = "s3_key"
        }
    }

    /// Uploads a raw non-image file via multipart `POST /api/files/upload` and returns its `s3_key`.
    public func uploadRawFile(
        data: Data,
        filename: String,
        mimeType: String
    ) async throws -> String {
        let pinnedAuthGen = session.authGeneration
        guard session.authGeneration == pinnedAuthGen else { throw CancellationError() }

        let idemKey = UUID().uuidString.lowercased()
        let boundary = "MochyFile-\(UUID().uuidString)"
        var body = Data()
        func append(_ text: String) { body.append(Data(text.utf8)) }

        let safeName = HTTPHelper.sanitizeMultipartFilename(filename)
        append("--\(boundary)\r\n")
        append("Content-Disposition: form-data; name=\"idem_key\"\r\n\r\n")
        append("\(idemKey)\r\n")
        append("--\(boundary)\r\n")
        append("Content-Disposition: form-data; name=\"file\"; filename=\"\(safeName)\"\r\n")
        append("Content-Type: \(mimeType)\r\n\r\n")
        body.append(data)
        append("\r\n--\(boundary)--\r\n")

        guard session.authGeneration == pinnedAuthGen else { throw CancellationError() }
        var req = try session.authorizedRequest(path: "/api/files/upload", method: "POST", body: body)
        req.setValue("multipart/form-data; boundary=\(boundary)", forHTTPHeaderField: "Content-Type")
        let (respData, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        guard session.authGeneration == pinnedAuthGen else { throw CancellationError() }
        try HTTPHelper.validate(data: respData, response: resp)
        let key = try HTTPHelper.decode(S3KeyEnvelope.self, from: respData).s3Key
        guard !key.isEmpty else {
            throw MochyAPIError.decodingFailed("上传响应缺少 s3_key")
        }
        return key
    }

    func upload(
        itemId: UUID,
        normalized: NormalizedChatImage,
        onProgress: @escaping @MainActor (Double) -> Void
    ) async throws -> MessageAttachment {
        let pinnedAuthGen = session.authGeneration
        let idemKey = UUID().uuidString.lowercased()
        let shaHex = SHA256.hash(data: normalized.data).map { String(format: "%02x", $0) }.joined()

        do {
            return try await presignAndUploadDirect(
                itemId: itemId,
                normalized: normalized,
                sha256: shaHex,
                idemKey: idemKey,
                pinnedAuthGen: pinnedAuthGen,
                onProgress: onProgress
            )
        } catch {
            if error is CancellationError { throw error }
            guard session.authGeneration == pinnedAuthGen else { throw CancellationError() }
            Self.logger.debug("Direct presigned upload failed, falling back to multipart proxy: \(error.localizedDescription)")
        }

        guard session.authGeneration == pinnedAuthGen else { throw CancellationError() }
        let uploaded = try await uploadViaMultipartProxy(
            normalized: normalized,
            idemKey: idemKey,
            pinnedAuthGen: pinnedAuthGen,
            onProgress: onProgress
        )
        guard session.authGeneration == pinnedAuthGen else { throw CancellationError() }
        return MessageAttachment(
            id: itemId.uuidString,
            kind: "image",
            key: uploaded.s3Key,
            mimeType: uploaded.mime.isEmpty ? normalized.mimeType : uploaded.mime,
            filename: uploaded.name.isEmpty ? normalized.filename : uploaded.name,
            size: uploaded.size
        )
    }

    private func presignAndUploadDirect(
        itemId: UUID,
        normalized: NormalizedChatImage,
        sha256: String,
        idemKey: String,
        pinnedAuthGen: UInt64,
        onProgress: @escaping @MainActor (Double) -> Void
    ) async throws -> MessageAttachment {
        guard session.authGeneration == pinnedAuthGen else { throw CancellationError() }
        struct PresignBody: Encodable {
            let filename: String
            let contentType: String
            let size: Int
            let sha256: String
            let idemKey: String
            private enum CodingKeys: String, CodingKey {
                case filename, size, sha256
                case contentType = "content_type"
                case idemKey = "idem_key"
            }
        }
        let body = try JSONEncoder().encode(
            PresignBody(
                filename: normalized.filename,
                contentType: normalized.mimeType,
                size: normalized.data.count,
                sha256: sha256,
                idemKey: idemKey
            )
        )
        let req = try session.authorizedRequest(path: "/api/files/presign-upload", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        guard session.authGeneration == pinnedAuthGen else { throw CancellationError() }
        try HTTPHelper.validate(data: data, response: resp)
        let pre = try HTTPHelper.decode(PresignResponse.self, from: data)
        guard let putURL = URL(string: pre.uploadUrl) else {
            throw MochyAPIError.invalidRequest("无效直传地址")
        }

        onProgress(0.4)
        var putReq = URLRequest(url: putURL)
        putReq.httpMethod = "PUT"
        putReq.httpBody = normalized.data
        putReq.setValue(normalized.mimeType, forHTTPHeaderField: "Content-Type")
        for (k, v) in pre.headers ?? [:] {
            putReq.setValue(v, forHTTPHeaderField: k)
        }
        let (putData, putResp) = try await HTTPHelper.perform(session: session.urlSession, request: putReq)
        guard session.authGeneration == pinnedAuthGen else { throw CancellationError() }
        try HTTPHelper.validate(data: putData, response: putResp)

        onProgress(0.85)
        let objectId = pre.objectId ?? pre.uploadId ?? ""
        struct CommitBody: Encodable {
            let objectId: String
            private enum CodingKeys: String, CodingKey { case objectId = "object_id" }
        }
        let commitData = try JSONEncoder().encode(CommitBody(objectId: objectId))
        guard session.authGeneration == pinnedAuthGen else { throw CancellationError() }
        let commitReq = try session.authorizedRequest(path: "/api/files/commit", method: "POST", body: commitData)
        let (cData, cResp) = try await HTTPHelper.perform(session: session.urlSession, request: commitReq)
        guard session.authGeneration == pinnedAuthGen else { throw CancellationError() }
        try HTTPHelper.validate(data: cData, response: cResp)
        let committed = try HTTPHelper.decode(UploadResponse.self, from: cData)

        return MessageAttachment(
            id: itemId.uuidString,
            kind: "image",
            key: committed.s3Key,
            mimeType: committed.mime.isEmpty ? normalized.mimeType : committed.mime,
            filename: committed.name.isEmpty ? normalized.filename : committed.name,
            size: committed.size
        )
    }

    private func uploadViaMultipartProxy(
        normalized: NormalizedChatImage,
        idemKey: String,
        pinnedAuthGen: UInt64,
        onProgress: @escaping @MainActor (Double) -> Void
    ) async throws -> UploadResponse {
        guard session.authGeneration == pinnedAuthGen else { throw CancellationError() }
        let boundary = "MochyBoundary-\(UUID().uuidString)"
        var body = Data()
        func append(_ string: String) { body.append(Data(string.utf8)) }

        append("--\(boundary)\r\n")
        append("Content-Disposition: form-data; name=\"idem_key\"\r\n\r\n")
        append("\(idemKey)\r\n")

        let safeName = HTTPHelper.sanitizeMultipartFilename(normalized.filename)
        append("--\(boundary)\r\n")
        append("Content-Disposition: form-data; name=\"file\"; filename=\"\(safeName)\"\r\n")
        append("Content-Type: \(normalized.mimeType)\r\n\r\n")
        body.append(normalized.data)
        append("\r\n--\(boundary)--\r\n")

        guard session.authGeneration == pinnedAuthGen else { throw CancellationError() }
        var req = try session.authorizedRequest(path: "/api/files/upload", method: "POST", body: body)
        req.setValue("multipart/form-data; boundary=\(boundary)", forHTTPHeaderField: "Content-Type")
        onProgress(0.5)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        guard session.authGeneration == pinnedAuthGen else { throw CancellationError() }
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(UploadResponse.self, from: data)
    }
}
