import Foundation
import Observation
import os

public extension TerminalProtocol {
    static func buildWebSocketRequest(
        origin: URL,
        bearerToken: String,
        containerId: String,
        cols: Int,
        rows: Int
    ) throws -> URLRequest {
        guard !bearerToken.isEmpty else {
            throw MochyAPIError.notAuthenticated
        }
        let wsURL = try buildWebSocketURL(
            origin: origin,
            containerId: containerId,
            cols: cols,
            rows: rows
        )
        var request = URLRequest(url: wsURL)
        request.setValue("Bearer \(bearerToken)", forHTTPHeaderField: "Authorization")
        request.setValue(subprotocol, forHTTPHeaderField: "Sec-WebSocket-Protocol")
        let originHeader = origin.absoluteString.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
        request.setValue(originHeader, forHTTPHeaderField: "Origin")
        return request
    }
}

@Observable
@MainActor
public final class TerminalSessionClient {
    private static let logger = Logger(subsystem: "ai.mochy.ios", category: "TerminalSessionClient")
    public private(set) var state: TerminalConnectionState = .idle
    public private(set) var containerId: String?
    public private(set) var cols: Int = 80
    public private(set) var rows: Int = 24
    public private(set) var exitCode: Int?
    public private(set) var lastError: String?
    public private(set) var generation: Int = 0
    public private(set) var outputBuffer: TerminalRingBuffer

    private let session: APISession
    private let environmentsClient: EnvironmentsClient
    private var webSocketTask: URLSessionWebSocketTask?
    private var receiveTask: Task<Void, Never>?
    private var streamContinuations: [UUID: AsyncStream<Data>.Continuation] = [:]

    /// True while a WebSocket task and receive loop are actively attached (including during
    /// the initial `.connecting` handshake before the server sends `ready`).
    public var hasLiveSocket: Bool {
        guard webSocketTask != nil, let receiveTask else { return false }
        return !receiveTask.isCancelled
    }

    public init(session: APISession, bufferCapacityBytes: Int = 512 * 1024) {
        self.session = session
        self.environmentsClient = EnvironmentsClient(session: session)
        self.outputBuffer = TerminalRingBuffer(capacityBytes: bufferCapacityBytes)
    }

    /// Creates a live output stream delivering binary PTY frames as they arrive.
    public func makeOutputStream(replayBuffered: Bool = false) -> AsyncStream<Data> {
        let id = UUID()
        let initialSnapshot = replayBuffered ? outputBuffer.snapshot() : Data()
        return AsyncStream { continuation in
            if !initialSnapshot.isEmpty {
                continuation.yield(initialSnapshot)
            }
            self.streamContinuations[id] = continuation
            continuation.onTermination = { [weak self] _ in
                Task { @MainActor in
                    self?.streamContinuations.removeValue(forKey: id)
                }
            }
        }
    }

    public func connect(
        containerId: String,
        cols: Int = 80,
        rows: Int = 24,
        preflight: Bool = true
    ) async {
        disconnectInternal(newState: .connecting)
        let clamped = TerminalProtocol.clampSize(cols: cols, rows: rows)
        self.containerId = containerId
        self.cols = clamped.cols
        self.rows = clamped.rows
        self.exitCode = nil
        self.lastError = nil
        generation &+= 1
        let gen = generation

        guard let origin = session.activeOrigin,
              let token = session.currentBearerToken(),
              !token.isEmpty else {
            fail(message: MochyAPIError.notAuthenticated.localizedDescription, generation: gen)
            return
        }

        if preflight {
            do {
                let detail = try await environmentsClient.fetchEnvironment(id: containerId)
                guard gen == generation else { return }
                if !detail.isRunning {
                    fail(message: "环境未在运行中，请先唤醒后再连接终端。", generation: gen)
                    return
                }
            } catch {
                if error is CancellationError || Task.isCancelled || (error as? URLError)?.code == .cancelled {
                    if gen == generation, state == .connecting {
                        state = .disconnected
                    }
                    return
                }
                fail(message: error.localizedDescription, generation: gen)
                return
            }
        }

        let request: URLRequest
        do {
            request = try TerminalProtocol.buildWebSocketRequest(
                origin: origin,
                bearerToken: token,
                containerId: containerId,
                cols: clamped.cols,
                rows: clamped.rows
            )
        } catch {
            fail(message: error.localizedDescription, generation: gen)
            return
        }

        let task = session.urlSession.webSocketTask(with: request)
        self.webSocketTask = task
        task.resume()
        startReceiveLoop(task: task, generation: gen)
    }

    public func retry() async {
        guard let containerId else { return }
        await connect(containerId: containerId, cols: cols, rows: rows, preflight: true)
    }

    public func disconnect() {
        disconnectInternal(newState: .disconnected)
    }

    public func sendInput(_ text: String) async throws {
        try await sendInput(Data(text.utf8))
    }

    public func sendInput(_ data: Data) async throws {
        guard let task = webSocketTask else {
            throw MochyAPIError.invalidRequest("终端未连接")
        }
        guard !data.isEmpty else { return }
        var offset = 0
        while offset < data.count {
            let end = min(offset + TerminalProtocol.maxInputBytes, data.count)
            let chunk = data.subdata(in: offset..<end)
            try await task.send(.data(chunk))
            offset = end
        }
    }

    public func resize(cols: Int, rows: Int) async throws {
        let clamped = TerminalProtocol.clampSize(cols: cols, rows: rows)
        self.cols = clamped.cols
        self.rows = clamped.rows
        guard let task = webSocketTask else { return }
        let frame = try TerminalProtocol.encodeResizeFrame(cols: clamped.cols, rows: clamped.rows)
        try await task.send(.string(frame))
    }

    public func clearBuffer() {
        outputBuffer.clear()
    }

    // MARK: - Private

    private func startReceiveLoop(task: URLSessionWebSocketTask, generation gen: Int) {
        receiveTask?.cancel()
        receiveTask = Task { @MainActor [weak self] in
            while let self, !Task.isCancelled, gen == self.generation {
                do {
                    let message = try await task.receive()
                    guard gen == self.generation else { break }
                    switch message {
                    case .data(let bytes):
                        self.handleOutputBytes(bytes)
                    case .string(let text):
                        self.handleControlText(text, generation: gen)
                    @unknown default:
                        break
                    }
                } catch {
                    guard gen == self.generation else { break }
                    if case .exited = self.state { break }
                    if case .error = self.state { break }
                    if case .disconnected = self.state { break }
                    self.state = .disconnected
                    self.lastError = error.localizedDescription
                    break
                }
            }
        }
    }

    private func handleOutputBytes(_ bytes: Data) {
        outputBuffer.append(bytes)
        for continuation in streamContinuations.values {
            continuation.yield(bytes)
        }
    }

    private func handleControlText(_ text: String, generation gen: Int) {
        do {
            let event = try TerminalProtocol.decodeServerMessage(text)
            switch event {
            case .ready:
                state = .ready
                lastError = nil
                let currentCols = cols
                let currentRows = rows
                Task { @MainActor [weak self] in
                    guard let self, gen == self.generation else { return }
                    do {
                        try await self.resize(cols: currentCols, rows: currentRows)
                    } catch {
                        Self.logger.debug("Initial terminal resize sync failed: \(error.localizedDescription)")
                    }
                }
            case .exit(let code):
                exitCode = code
                state = .exited(code)
                webSocketTask?.cancel(with: .normalClosure, reason: nil)
                webSocketTask = nil
            case .error(_, let message):
                lastError = message
                state = .error(message)
                webSocketTask?.cancel(with: .normalClosure, reason: nil)
                webSocketTask = nil
            }
        } catch {
            lastError = error.localizedDescription
        }
    }

    private func fail(message: String, generation gen: Int) {
        guard gen == generation else { return }
        lastError = message
        state = .error(message)
    }

    private func disconnectInternal(newState: TerminalConnectionState) {
        generation &+= 1
        receiveTask?.cancel()
        receiveTask = nil
        webSocketTask?.cancel(with: .normalClosure, reason: nil)
        webSocketTask = nil
        state = newState
    }
}
