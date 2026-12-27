import Foundation

struct APIErrorEnvelope: Decodable {
    let error: String?
    let code: String?
    let message: String?
}

public extension MochyJSON {
    static func makeDecoder() -> JSONDecoder {
        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = .custom { decoder in
            let container = try decoder.singleValueContainer()
            let raw = try container.decode(String.self)
            if let date = parseISO8601(raw) {
                return date
            }
            throw DecodingError.dataCorruptedError(
                in: container,
                debugDescription: "Invalid ISO8601 date: \(raw)"
            )
        }
        return decoder
    }

    static func makeEncoder() -> JSONEncoder {
        let encoder = JSONEncoder()
        encoder.dateEncodingStrategy = .custom { date, encoder in
            var container = encoder.singleValueContainer()
            try container.encode(formatISO8601(date))
        }
        return encoder
    }
}

struct RequestAuthContext: Sendable, Equatable {
    let sessionID: UUID
    let epoch: UInt64
    let authorization: String
    private let report: @Sendable (UInt64, String) -> Void

    init(
        sessionID: UUID,
        epoch: UInt64,
        authorization: String,
        report: @escaping @Sendable (UInt64, String) -> Void = { _, _ in }
    ) {
        self.sessionID = sessionID
        self.epoch = epoch
        self.authorization = authorization
        self.report = report
    }

    static func == (lhs: RequestAuthContext, rhs: RequestAuthContext) -> Bool {
        lhs.sessionID == rhs.sessionID
            && lhs.epoch == rhs.epoch
            && lhs.authorization == rhs.authorization
    }

    func notifyUnauthorized() {
        report(epoch, authorization)
    }
}

final class RequestAuthBox: NSObject {
    let sessionID: UUID
    let epoch: UInt64
    let report: @Sendable (UInt64, String) -> Void

    init(
        sessionID: UUID,
        epoch: UInt64,
        report: @escaping @Sendable (UInt64, String) -> Void
    ) {
        self.sessionID = sessionID
        self.epoch = epoch
        self.report = report
    }
}

enum HTTPHelper {
    private static let authBoxPropertyKey = "ai.mochy.requestAuthBox"

    static func attachAuthBox(_ box: RequestAuthBox, to request: inout URLRequest) {
        guard let mutable = (request as NSURLRequest).mutableCopy() as? NSMutableURLRequest else {
            return
        }
        URLProtocol.setProperty(box, forKey: authBoxPropertyKey, in: mutable)
        request = mutable as URLRequest
    }

    static func authContext(from request: URLRequest) -> RequestAuthContext? {
        guard let box = URLProtocol.property(forKey: authBoxPropertyKey, in: request) as? RequestAuthBox,
              let authorization = request.value(forHTTPHeaderField: "Authorization"),
              !authorization.isEmpty else {
            return nil
        }
        return RequestAuthContext(
            sessionID: box.sessionID,
            epoch: box.epoch,
            authorization: authorization,
            report: box.report
        )
    }

    static func notifyUnauthorized(_ context: RequestAuthContext) {
        context.notifyUnauthorized()
    }

    static func perform(
        session: URLSession,
        request: URLRequest
    ) async throws -> (Data, HTTPURLResponse) {
        // Capture auth identity before awaiting so subsequent scope switches never alter it.
        let capturedAuth = authContext(from: request)
        let data: Data
        let response: URLResponse
        do {
            (data, response) = try await session.data(for: request)
        } catch {
            if error is CancellationError || (error as? URLError)?.code == .cancelled {
                throw CancellationError()
            }
            throw MochyAPIError.transport(error.localizedDescription)
        }
        guard let http = response as? HTTPURLResponse else {
            throw MochyAPIError.transport("非 HTTP 响应")
        }
        if http.statusCode == 401, let capturedAuth {
            notifyUnauthorized(capturedAuth)
        }
        return (data, http)
    }

    static func validate(data: Data, response: HTTPURLResponse) throws {
        guard (200..<300).contains(response.statusCode) else {
            let envelope: APIErrorEnvelope?
            do {
                envelope = try JSONDecoder().decode(APIErrorEnvelope.self, from: data)
            } catch {
                envelope = nil
            }
            let code = envelope?.code ?? (envelope?.message != nil ? envelope?.error : nil)
            let message = envelope?.message ?? envelope?.error ?? String(data: data, encoding: .utf8)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            throw MochyAPIError.httpStatus(response.statusCode, code: code, message: message)
        }
    }

    static func decode<T: Decodable>(_ type: T.Type, from data: Data) throws -> T {
        do {
            return try MochyJSON.makeDecoder().decode(T.self, from: data)
        } catch {
            throw MochyAPIError.decodingFailed(error.localizedDescription)
        }
    }

    static func encodePathSegment(_ raw: String) -> String {
        var allowed = CharacterSet.urlPathAllowed
        allowed.remove(charactersIn: "/?#")
        return raw.addingPercentEncoding(withAllowedCharacters: allowed) ?? raw
    }

    static func sanitizeMultipartFilename(_ filename: String) -> String {
        filename
            .replacingOccurrences(of: "\\", with: "_")
            .replacingOccurrences(of: "\"", with: "_")
            .replacingOccurrences(of: "\r", with: "_")
            .replacingOccurrences(of: "\n", with: "_")
    }
}
