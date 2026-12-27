import Foundation
import Observation

/// L2 interactive terminal session facade wrapping `TerminalSessionClient` so SwiftUI views never
/// import or instantiate L1 WebSocket transport directly.
@Observable
@MainActor
public final class TerminalSessionController {
    private let client: TerminalSessionClient

    public var state: TerminalConnectionState { client.state }
    public var containerId: String? { client.containerId }
    public var cols: Int { client.cols }
    public var rows: Int { client.rows }
    public var exitCode: Int? { client.exitCode }
    public var lastError: String? { client.lastError }
    public var generation: Int { client.generation }
    public var hasLiveSocket: Bool { client.hasLiveSocket }
    public var outputBuffer: TerminalRingBuffer { client.outputBuffer }

    internal init(apiSession: APISession, bufferCapacityBytes: Int = 512 * 1024) {
        self.client = TerminalSessionClient(session: apiSession, bufferCapacityBytes: bufferCapacityBytes)
    }

    public init(session: AppSessionStore, bufferCapacityBytes: Int = 512 * 1024) {
        self.client = TerminalSessionClient(session: session.apiSession, bufferCapacityBytes: bufferCapacityBytes)
    }

    public func makeOutputStream(replayBuffered: Bool = false) -> AsyncStream<Data> {
        client.makeOutputStream(replayBuffered: replayBuffered)
    }

    public func connect(
        containerId: String,
        cols: Int = 80,
        rows: Int = 24,
        preflight: Bool = true
    ) async {
        await client.connect(containerId: containerId, cols: cols, rows: rows, preflight: preflight)
    }

    public func retry() async {
        await client.retry()
    }

    public func disconnect() {
        client.disconnect()
    }

    public func sendInput(_ text: String) async throws {
        try await client.sendInput(text)
    }

    public func sendInput(_ data: Data) async throws {
        try await client.sendInput(data)
    }

    public func resize(cols: Int, rows: Int) async throws {
        try await client.resize(cols: cols, rows: rows)
    }

    public func clearBuffer() {
        client.clearBuffer()
    }
}
