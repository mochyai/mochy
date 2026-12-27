import Foundation

public enum TerminalConnectionState: Equatable, Sendable {
    case idle
    case connecting
    case ready
    case exited(Int)
    case disconnected
    case error(String)
}

public enum TerminalServerEvent: Equatable, Sendable {
    case ready
    case exit(Int)
    case error(code: String?, message: String)
}

/// Wire protocol constants and framing helpers matching `internal/host/compat/containers/terminal.go`.
public enum TerminalProtocol {
    public static let subprotocol = "terminal.v1"
    public static let minCols = 2
    public static let maxCols = 500
    public static let minRows = 1
    public static let maxRows = 300
    public static let maxInputBytes = 64 * 1024

    public static func clampSize(cols: Int, rows: Int) -> (cols: Int, rows: Int) {
        let c = min(max(cols, minCols), maxCols)
        let r = min(max(rows, minRows), maxRows)
        return (c, r)
    }

    public static func buildWebSocketURL(
        origin: URL,
        containerId: String,
        cols: Int,
        rows: Int
    ) throws -> URL {
        let clamped = clampSize(cols: cols, rows: rows)
        var allowed = CharacterSet.urlPathAllowed
        allowed.remove(charactersIn: "/?#")
        let encodedId = containerId.addingPercentEncoding(withAllowedCharacters: allowed) ?? containerId

        guard var comps = URLComponents(url: origin, resolvingAgainstBaseURL: true) else {
            throw MochyAPIError.invalidRequest("无效服务器地址")
        }
        comps.scheme = (comps.scheme?.lowercased() == "https") ? "wss" : "ws"
        comps.percentEncodedPath = "/api/environments/\(encodedId)/terminal"
        comps.queryItems = [
            URLQueryItem(name: "cols", value: String(clamped.cols)),
            URLQueryItem(name: "rows", value: String(clamped.rows)),
        ]
        guard let url = comps.url else {
            throw MochyAPIError.invalidRequest("无法构造终端 WebSocket 地址")
        }
        return url
    }

    public static func encodeResizeFrame(cols: Int, rows: Int) throws -> String {
        let clamped = clampSize(cols: cols, rows: rows)
        return #"{"type":"resize","cols":\#(clamped.cols),"rows":\#(clamped.rows)}"#
    }

    public static func decodeServerMessage(_ text: String) throws -> TerminalServerEvent {
        guard let data = text.data(using: .utf8) else {
            throw MochyAPIError.decodingFailed("非 UTF-8 终端控制帧")
        }
        let parsed: Any
        do {
            parsed = try JSONSerialization.jsonObject(with: data)
        } catch {
            throw MochyAPIError.decodingFailed(error.localizedDescription)
        }
        guard let obj = parsed as? [String: Any],
              let type = obj["type"] as? String else {
            throw MochyAPIError.decodingFailed("终端控制消息缺少 type 字段")
        }
        switch type {
        case "ready":
            return .ready
        case "exit":
            let exitCode = (obj["exitCode"] as? NSNumber)?.intValue ?? 0
            return .exit(exitCode)
        case "error":
            let code = obj["code"] as? String
            let message = obj["message"] as? String ?? "终端发生错误"
            return .error(code: code, message: message)
        default:
            throw MochyAPIError.decodingFailed("未知终端控制消息类型：\(type)")
        }
    }
}

/// Fixed-capacity byte ring buffer for terminal output replay/scrollback snapshots.
public struct TerminalRingBuffer: Equatable, Sendable {
    public let capacityBytes: Int
    private var storage = Data()

    public init(capacityBytes: Int = 512 * 1024) {
        self.capacityBytes = max(1, capacityBytes)
    }

    public var count: Int { storage.count }

    public mutating func append(_ chunk: Data) {
        guard !chunk.isEmpty else { return }
        if chunk.count >= capacityBytes {
            storage = Data(chunk.suffix(capacityBytes))
            return
        }
        let overflow = (storage.count + chunk.count) - capacityBytes
        if overflow > 0 {
            storage.removeFirst(overflow)
        }
        storage.append(chunk)
    }

    public func snapshot() -> Data {
        storage
    }

    public mutating func clear() {
        storage.removeAll(keepingCapacity: false)
    }
}
