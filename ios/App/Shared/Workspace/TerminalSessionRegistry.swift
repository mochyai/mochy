import Foundation
import MochyCore
import Observation

/// Container-owned interactive terminal session registry injected via SwiftUI environment.
///
/// Preserves the live `TerminalSessionController`, its connection/preflight `Task`, and its single
/// `TerminalANSIParser` across Compact<->Regular remounts for the same container and auth scope,
/// while using per-entry identity tokens so scope observers never accumulate across reconnects.
@Observable
@MainActor
final class TerminalSessionRegistry {
    @MainActor
    private final class ActiveEntry {
        let token = UUID()
        let storeID: ObjectIdentifier
        let scopeKey: String
        let containerId: String
        let controller: TerminalSessionController
        var connectTask: Task<Void, Never>?
        var outputPumpTask: Task<Void, Never>?
        var parser = TerminalANSIParser()
        var parserGeneration: Int
        var didLogExitForGen: Int = -1

        init(storeID: ObjectIdentifier, scopeKey: String, containerId: String, controller: TerminalSessionController) {
            self.storeID = storeID; self.scopeKey = scopeKey
            self.containerId = containerId; self.controller = controller
            self.parserGeneration = controller.generation
        }

        func cancelConnectTask() { connectTask?.cancel(); connectTask = nil }
        func cancelOutputPump() { outputPumpTask?.cancel(); outputPumpTask = nil }
    }

    struct ScrollState: Equatable, Sendable {
        var isPinnedToBottom: Bool
        var scrollOffsetY: CGFloat
        var observedEvictedLines: Int = 0
        var lineStride: CGFloat = 0
    }

    @ObservationIgnored private var active: ActiveEntry?
    @ObservationIgnored private var scrollStates: [String: ScrollState] = [:]
    private(set) var activeContainerId: String?
    private(set) var renderedLinesStorage: [TerminalStyledLine] = []
    private(set) var renderedLinesGeneration: Int = 0
    private(set) var renderedEvictedLines: Int = 0
    private(set) var scopeGeneration: UInt64 = 0
    private(set) var commandDraftByEnvId: [String: String] = [:]

    func activeSession(for containerId: String) -> TerminalSessionController? {
        guard let entry = active, entry.containerId == containerId else { return nil }
        return entry.controller
    }

    func renderedLines(for containerId: String) -> [TerminalStyledLine] {
        guard activeContainerId == containerId else { return [] }
        return renderedLinesStorage
    }

    func scrollState(for containerId: String, generation: Int) -> ScrollState? {
        scrollStates["\(containerId)#\(generation)"]
    }

    func saveScrollState(_ state: ScrollState, for containerId: String, generation: Int) {
        scrollStates["\(containerId)#\(generation)"] = state
    }

    func totalEvictedLines(for containerId: String, generation: Int) -> Int {
        guard activeContainerId == containerId,
              renderedLinesGeneration == generation else { return 0 }
        return renderedEvictedLines
    }

    func appendExitNoticeIfNeeded(containerId: String, generation: Int, exitCode: Int) {
        guard let entry = active,
              entry.containerId == containerId,
              entry.controller.generation == generation,
              entry.didLogExitForGen != generation else { return }
        if entry.parserGeneration != generation {
            entry.parser.reset()
            entry.parserGeneration = generation
        }
        entry.didLogExitForGen = generation
        entry.parser.appendSystemNotice("[Process exited with code \(exitCode)]")
        syncRenderedSnapshot(from: entry)
    }

    private func syncRenderedSnapshot(from entry: ActiveEntry) {
        renderedLinesStorage = entry.parser.snapshotLines()
        renderedLinesGeneration = entry.parserGeneration
        renderedEvictedLines = entry.parser.totalEvictedLines
    }

    private func clearActiveEntry() {
        active?.cancelConnectTask()
        active?.cancelOutputPump()
        active?.parser.reset()
        active?.controller.disconnect()
        active = nil
        activeContainerId = nil
        renderedLinesStorage = []
        renderedLinesGeneration = 0
        renderedEvictedLines = 0
    }

    static func adjustedScrollOffset(
        saved: ScrollState,
        currentEvictedLines: Int,
        fallbackLineStride: CGFloat
    ) -> CGFloat {
        let newlyEvicted = max(0, currentEvictedLines - saved.observedEvictedLines)
        let stride = saved.lineStride > 0 ? saved.lineStride : fallbackLineStride
        guard newlyEvicted > 0, stride > 0 else { return max(0, saved.scrollOffsetY) }
        return max(0, saved.scrollOffsetY - CGFloat(newlyEvicted) * stride)
    }

    private func clearScrollStates(for containerId: String) {
        let prefix = "\(containerId)#"
        scrollStates = scrollStates.filter { !$0.key.hasPrefix(prefix) }
    }

    func commandDraft(for envId: String) -> String {
        commandDraftByEnvId[envId] ?? ""
    }

    func setCommandDraft(_ draft: String, for envId: String) {
        if draft.isEmpty {
            commandDraftByEnvId.removeValue(forKey: envId)
        } else {
            commandDraftByEnvId[envId] = draft
        }
    }

    func clearCommandDraft(for envId: String) {
        commandDraftByEnvId.removeValue(forKey: envId)
    }

    func resetForScopeChange() {
        scopeGeneration &+= 1
        disconnectAll()
        commandDraftByEnvId.removeAll()
        scrollStates.removeAll()
    }

    static func scopeKey(for state: AuthState) -> String? {
        guard case .ready(let server, let user, _) = state else { return nil }
        return "\(server.id):\(user.sub)"
    }

    /// Acquires the existing live controller when `containerId` and auth scope match, or creates
    /// a fresh controller from `store`. Prefer `ensureConnected(...)` so the registry owns the
    /// preflight/connect `Task` across view remounts.
    func acquire(
        store: EnvironmentsStore,
        sessionStore: AppSessionStore,
        containerId: String,
        forceReconnect: Bool = false
    ) -> (controller: TerminalSessionController, isReattaching: Bool)? {
        guard let scopeKey = Self.scopeKey(for: sessionStore.state) else {
            disconnectAll()
            return nil
        }
        let storeID = ObjectIdentifier(store)
        if !forceReconnect,
           let entry = active,
           entry.storeID == storeID,
           entry.scopeKey == scopeKey,
           entry.containerId == containerId,
           Self.isReusable(entry) {
            return (entry.controller, true)
        }

        disconnectAll()
        let fresh = store.makeTerminalSession()
        let entry = ActiveEntry(
            storeID: storeID,
            scopeKey: scopeKey,
            containerId: containerId,
            controller: fresh
        )
        active = entry
        activeContainerId = containerId
        startOutputPump(for: entry)
        watchScope(
            token: entry.token,
            store: store,
            sessionStore: sessionStore,
            scopeKey: scopeKey,
            containerId: containerId
        )
        return (fresh, false)
    }

    private func startOutputPump(for entry: ActiveEntry) {
        entry.cancelOutputPump()
        let controller = entry.controller
        let stream = controller.makeOutputStream(replayBuffered: true)
        entry.outputPumpTask = Task { @MainActor [weak self, weak entry] in
            for await chunk in stream {
                guard !Task.isCancelled, let self, let entry, self.active === entry else { break }
                if entry.parserGeneration != controller.generation {
                    entry.parser.reset()
                    entry.parserGeneration = controller.generation
                    entry.didLogExitForGen = -1
                }
                entry.parser.append(data: chunk)
                self.syncRenderedSnapshot(from: entry)
            }
        }
    }

    /// Acquires a controller and ensures a registry-owned connection/preflight task is started
    /// whenever the session is newly created (or `forceReconnect` is true). Canceling a SwiftUI
    /// view `.task` during preflight therefore never strands a permanently `.connecting` controller.
    func ensureConnected(
        store: EnvironmentsStore,
        sessionStore: AppSessionStore,
        containerId: String,
        cols: Int = 80,
        rows: Int = 24,
        preflight: Bool = true,
        forceReconnect: Bool = false
    ) -> (controller: TerminalSessionController, isReattaching: Bool)? {
        guard let acquired = acquire(
            store: store,
            sessionStore: sessionStore,
            containerId: containerId,
            forceReconnect: forceReconnect
        ) else {
            return nil
        }
        if !acquired.isReattaching {
            startConnectTask(
                containerId: containerId,
                cols: cols,
                rows: rows,
                preflight: preflight
            )
        }
        return acquired
    }

    /// Starts or replaces the registry-owned connect/preflight task for the active container.
    func startConnectTask(
        containerId: String,
        cols: Int = 80,
        rows: Int = 24,
        preflight: Bool = true
    ) {
        guard let entry = active, entry.containerId == containerId else { return }
        entry.cancelConnectTask()
        let expectedToken = entry.token
        let controller = entry.controller
        entry.connectTask = Task { @MainActor [weak self] in
            defer {
                if let self, let current = self.active, current.token == expectedToken {
                    current.connectTask = nil
                }
            }
            await controller.connect(
                containerId: containerId,
                cols: cols,
                rows: rows,
                preflight: preflight
            )
        }
    }

    /// Retries the currently active container session using a registry-owned task.
    func retry(containerId: String) {
        guard let entry = active, entry.containerId == containerId else { return }
        entry.cancelConnectTask()
        entry.parser.reset()
        entry.didLogExitForGen = -1
        renderedLinesStorage = []
        renderedEvictedLines = 0
        let expectedToken = entry.token
        let controller = entry.controller
        entry.connectTask = Task { @MainActor [weak self] in
            defer {
                if let self, let current = self.active, current.token == expectedToken {
                    current.connectTask = nil
                }
            }
            await controller.retry()
            if let self, let current = self.active, current.token == expectedToken,
               current.parserGeneration != controller.generation {
                current.parserGeneration = controller.generation
                self.renderedLinesGeneration = controller.generation
            }
        }
    }

    func disconnect(containerId: String) {
        disconnectIfMatching(containerId: containerId)
    }

    func disconnectIfMatching(containerId: String) {
        clearScrollStates(for: containerId)
        guard let entry = active, entry.containerId == containerId else { return }
        clearActiveEntry()
    }

    func disconnectUnlessMatching(containerId: String?, scopeKey: String? = nil) {
        guard let entry = active else { return }
        let containerChanged = entry.containerId != containerId
        let scopeChanged = scopeKey != nil && entry.scopeKey != scopeKey
        if containerChanged || scopeChanged {
            clearScrollStates(for: entry.containerId)
            clearActiveEntry()
        }
    }

    func disconnectAll() {
        clearActiveEntry()
        scrollStates.removeAll()
    }

    private func watchScope(
        token: UUID,
        store: EnvironmentsStore,
        sessionStore: AppSessionStore,
        scopeKey: String,
        containerId: String
    ) {
        withObservationTracking {
            _ = sessionStore.state // observe sign-out and server/account switches
            _ = store.containers // observe container sleep, deletion, or scope reset
        } onChange: { [weak self] in
            Task { @MainActor [weak self] in
                guard let self,
                      let entry = self.active,
                      entry.token == token else { return }
                let currentScope = Self.scopeKey(for: sessionStore.state)
                let stillRunning = store.containers.contains {
                    $0.id == containerId && $0.isRunning
                }
                if currentScope != scopeKey {
                    self.resetForScopeChange()
                } else if !stillRunning {
                    self.disconnectAll()
                } else {
                    self.watchScope(
                        token: token,
                        store: store,
                        sessionStore: sessionStore,
                        scopeKey: scopeKey,
                        containerId: containerId
                    )
                }
            }
        }
    }

    private static func isReusable(_ entry: ActiveEntry) -> Bool {
        switch entry.controller.state {
        case .ready:
            return true
        case .connecting:
            if entry.controller.hasLiveSocket {
                return true
            }
            if let task = entry.connectTask {
                return !task.isCancelled
            }
            return false
        case .idle, .exited, .disconnected, .error:
            return false
        }
    }
}
