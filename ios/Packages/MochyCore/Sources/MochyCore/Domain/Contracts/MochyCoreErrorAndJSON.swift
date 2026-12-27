import Foundation

public enum MochyAPIError: LocalizedError, Equatable, Sendable {
    case notAuthenticated
    case httpStatus(Int, code: String?, message: String)
    case decodingFailed(String)
    case transport(String)
    case invalidRequest(String)

    public var statusCode: Int? {
        if case .httpStatus(let code, _, _) = self {
            return code
        }
        return nil
    }

    public var errorCode: String? {
        if case .httpStatus(_, let code, _) = self {
            return code
        }
        return nil
    }

    public var isUnauthorized: Bool {
        statusCode == 401
    }

    public var isNotFound: Bool {
        statusCode == 404
    }

    public var isForbidden: Bool {
        statusCode == 403
    }

    public var isConflict: Bool {
        statusCode == 409
    }

    public var isTransportOrRecoverable: Bool {
        switch self {
        case .transport:
            return true
        case .httpStatus(let code, _, _):
            return code == 502 || code == 503 || code == 504 || code == 408
        default:
            return false
        }
    }

    public var errorDescription: String? {
        switch self {
        case .notAuthenticated:
            return "尚未登录"
        case .httpStatus(let status, _, let message):
            return message.isEmpty ? "HTTP \(status)" : message
        case .decodingFailed(let detail):
            return "数据解析失败：\(detail)"
        case .transport(let detail):
            return detail.isEmpty ? "网络请求失败" : detail
        case .invalidRequest(let detail):
            return detail
        }
    }
}

public enum MochyJSON {
    public static func parseISO8601(_ raw: String) -> Date? {
        guard !raw.isEmpty else { return nil }
        let fractional = ISO8601DateFormatter()
        fractional.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        if let date = fractional.date(from: raw) {
            return date
        }
        let standard = ISO8601DateFormatter()
        standard.formatOptions = [.withInternetDateTime]
        return standard.date(from: raw)
    }

    public static func formatISO8601(_ date: Date) -> String {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return formatter.string(from: date)
    }
}
