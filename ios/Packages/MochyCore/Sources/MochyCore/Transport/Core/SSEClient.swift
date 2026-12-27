import Foundation
import Synchronization

public enum SSEError: LocalizedError, Equatable, Sendable {
    case httpStatus(Int, String)
    case keepaliveTimeout
    case invalidResponse

    public var errorDescription: String? {
        switch self {
        case .httpStatus(let code, let body):
            return body.isEmpty ? "SSE HTTP \(code)" : "SSE HTTP \(code): \(body)"
        case .keepaliveTimeout:
            return "SSE 流超时未收到心跳或数据"
        case .invalidResponse:
            return "无效的 SSE 响应"
        }
    }
}

/// Pure incremental Server-Sent Events parser with UTF-8 BOM stripping and comment handling.
public struct SSEParser: Sendable {
    private var strippedBOM = false
    private var eventName: String?
    private var dataLines: [String] = []
    private var lastEventID: String?
    private var retryMS: Int?

    public init() {}

    /// Feeds one line (without trailing CR/LF). Returns an `SSEEvent` when a blank line dispatches a buffered event.
    public mutating func feedLine(_ rawLine: String) -> SSEEvent? {
        var line = rawLine
        if !strippedBOM {
            strippedBOM = true
            if line.hasPrefix("\u{FEFF}") {
                line.removeFirst()
            }
        }
        if line.hasSuffix("\r") {
            line.removeLast()
        }

        if line.isEmpty {
            return dispatch()
        }
        // Comment line (e.g. `: keepalive`) — ignored by parser, still counts as wire activity for watchdog.
        if line.hasPrefix(":") {
            return nil
        }

        let field: String
        var value: String
        if let colon = line.firstIndex(of: ":") {
            field = String(line[..<colon])
            let after = line.index(after: colon)
            value = String(line[after...])
            if value.hasPrefix(" ") {
                value.removeFirst()
            }
        } else {
            field = line
            value = ""
        }

        switch field {
        case "event":
            eventName = value
        case "data":
            dataLines.append(value)
        case "id":
            if !value.contains("\0") {
                lastEventID = value
            }
        case "retry":
            if let ms = Int(value), ms >= 0 {
                retryMS = ms
            }
        default:
            break
        }
        return nil
    }

    public mutating func finish() -> SSEEvent? {
        dispatch()
    }

    private mutating func dispatch() -> SSEEvent? {
        guard !dataLines.isEmpty else {
            eventName = nil
            retryMS = nil
            return nil
        }
        let event = SSEEvent(
            event: eventName,
            data: dataLines.joined(separator: "\n"),
            id: lastEventID,
            retry: retryMS
        )
        eventName = nil
        dataLines.removeAll(keepingCapacity: true)
        retryMS = nil
        return event
    }
}

public struct SSEClient: Sendable {
    public static let defaultKeepaliveTimeout: Duration = .milliseconds(6500)

    private let session: URLSession
    public let keepaliveTimeout: Duration?

    public init(
        session: URLSession = .shared,
        keepaliveTimeout: Duration? = SSEClient.defaultKeepaliveTimeout
    ) {
        self.session = session
        self.keepaliveTimeout = keepaliveTimeout
    }

    @MainActor
    public init(
        session: APISession,
        keepaliveTimeout: Duration? = SSEClient.defaultKeepaliveTimeout
    ) {
        self.session = session.urlSession
        self.keepaliveTimeout = keepaliveTimeout
    }

    /// Streams SSE events for `request`. Any byte or comment line (such as `: keepalive`) resets the watchdog timer.
    public func stream(request: URLRequest) -> AsyncThrowingStream<SSEEvent, Error> {
        let session = self.session
        let timeout = self.keepaliveTimeout
        // Capture request-scoped auth identity before mutating headers or awaiting bytes.
        let capturedAuth = HTTPHelper.authContext(from: request)

        return AsyncThrowingStream { continuation in
            let task = Task {
                var req = request
                if req.value(forHTTPHeaderField: "Accept") == nil {
                    req.setValue("text/event-stream", forHTTPHeaderField: "Accept")
                }
                req.setValue("no-cache", forHTTPHeaderField: "Cache-Control")

                let bytes: URLSession.AsyncBytes
                let response: URLResponse
                do {
                    (bytes, response) = try await session.bytes(for: req)
                } catch {
                    continuation.finish(throwing: error)
                    return
                }

                guard let http = response as? HTTPURLResponse else {
                    continuation.finish(throwing: SSEError.invalidResponse)
                    return
                }
                guard (200..<300).contains(http.statusCode) else {
                    if http.statusCode == 401, let capturedAuth {
                        HTTPHelper.notifyUnauthorized(capturedAuth)
                    }
                    var bodyBytes: [UInt8] = []
                    do {
                        for try await b in bytes {
                            bodyBytes.append(b)
                            if bodyBytes.count >= 4096 { break }
                        }
                    } catch {}
                    let msg = String(decoding: bodyBytes, as: UTF8.self)
                    continuation.finish(throwing: SSEError.httpStatus(http.statusCode, msg))
                    return
                }

                let watchdog = WatchdogState()
                let watchdogTask: Task<Void, Never>?
                if let timeout {
                    watchdogTask = Task {
                        while !Task.isCancelled {
                            let elapsed = watchdog.elapsed()
                            if elapsed >= timeout {
                                watchdog.markTimedOut()
                                continuation.finish(throwing: SSEError.keepaliveTimeout)
                                return
                            }
                            let remaining = timeout - elapsed
                            let step = remaining < .milliseconds(50) ? .milliseconds(50) : remaining
                            do {
                                try await Task.sleep(for: step)
                            } catch {
                                return
                            }
                        }
                    }
                } else {
                    watchdogTask = nil
                }
                defer { watchdogTask?.cancel() }

                var parser = SSEParser()
                var lineBuffer: [UInt8] = []
                lineBuffer.reserveCapacity(256)

                do {
                    for try await byte in bytes {
                        if watchdog.isTimedOut || Task.isCancelled {
                            return
                        }
                        watchdog.touch()
                        if byte == 0x0A { // '\n'
                            let line = String(decoding: lineBuffer, as: UTF8.self)
                            lineBuffer.removeAll(keepingCapacity: true)
                            if let event = parser.feedLine(line) {
                                continuation.yield(event)
                            }
                        } else {
                            lineBuffer.append(byte)
                        }
                    }
                    if !lineBuffer.isEmpty {
                        let line = String(decoding: lineBuffer, as: UTF8.self)
                        if let event = parser.feedLine(line) {
                            continuation.yield(event)
                        }
                    }
                    if let tail = parser.finish() {
                        continuation.yield(tail)
                    }
                    if !watchdog.isTimedOut {
                        continuation.finish()
                    }
                } catch {
                    if !watchdog.isTimedOut {
                        continuation.finish(throwing: error)
                    }
                }
            }

            continuation.onTermination = { _ in
                task.cancel()
            }
        }
    }
}

private final class WatchdogState: Sendable {
    private struct State: Sendable {
        var lastActivity: ContinuousClock.Instant
        var timedOut = false
    }

    private let clock = ContinuousClock()
    private let state: Mutex<State>

    init() {
        self.state = Mutex(State(lastActivity: clock.now))
    }

    func touch() {
        let now = clock.now
        state.withLock { $0.lastActivity = now }
    }

    func elapsed() -> Duration {
        let last = state.withLock { $0.lastActivity }
        return last.duration(to: clock.now)
    }

    func markTimedOut() {
        state.withLock { $0.timedOut = true }
    }

    var isTimedOut: Bool {
        state.withLock { $0.timedOut }
    }
}
