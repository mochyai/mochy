import MochyCore
import os
import SwiftUI

extension EnvironmentTerminalTabView {
    var estimatedLineStride: CGFloat {
        max(14.0, fontSize * 1.38 + 2.0)
    }

    // MARK: - WebSocket Lifecycle, Scroll Continuity & I/O

    func connectAndStream() async {
        guard env.isRunning else {
            terminalRegistry.disconnectIfMatching(containerId: env.id)
            terminalSession = nil
            return
        }
        let forceReconnect = reconnectToken != lastHandledReconnectToken
        lastHandledReconnectToken = reconnectToken

        guard let acquired = terminalRegistry.ensureConnected(
            store: environmentsStore,
            sessionStore: sessionStore,
            containerId: env.id,
            cols: lastSentGrid.cols,
            rows: lastSentGrid.rows,
            preflight: true,
            forceReconnect: forceReconnect
        ) else {
            terminalSession = nil
            return
        }
        let session = acquired.controller
        terminalSession = session

        let key = "\(env.id)#\(session.generation)"
        if acquired.isReattaching {
            if restoredScrollKey != key {
                restoredScrollKey = key
                applySavedScrollState(for: session)
            }
            if let metrics = lastScrollMetrics {
                applyPendingScrollRestoreIfPossible(metrics: metrics)
            }
        } else {
            restoredScrollKey = key
            accountedEvictedLines = terminalRegistry.totalEvictedLines(for: env.id, generation: session.generation)
            isPinnedToBottom = true
            currentScrollOffsetY = 0
            pendingScrollRestore = nil
        }

        if case .exited(let code) = session.state {
            terminalRegistry.appendExitNoticeIfNeeded(
                containerId: env.id,
                generation: session.generation,
                exitCode: code
            )
        }

        if acquired.isReattaching,
           session.cols != lastSentGrid.cols || session.rows != lastSentGrid.rows {
            do {
                try await session.resize(cols: lastSentGrid.cols, rows: lastSentGrid.rows)
            } catch {
                Self.logger.debug("Terminal reattach resize failed: \(error.localizedDescription)")
            }
        }
    }

    func handleEvictedLinesChange(_ latestEvicted: Int) {
        guard latestEvicted > accountedEvictedLines else { return }
        let extraEvicted = latestEvicted - accountedEvictedLines
        accountedEvictedLines = latestEvicted
        if case .offset(let targetY) = pendingScrollRestore {
            pendingScrollRestore = .offset(max(0, targetY - CGFloat(extraEvicted) * estimatedLineStride))
        }
    }

    func retryOrReconnect() {
        sendError = nil
        if terminalRegistry.activeContainerId == env.id, terminalSession != nil {
            terminalRegistry.retry(containerId: env.id)
        } else {
            reconnectToken &+= 1
        }
    }

    func handleConnectionStateChange(_ nextState: TerminalConnectionState) {
        switch nextState {
        case .ready:
            sendError = nil
            tactile.runEnded(succeeded: true)
        case .exited(let code):
            if let session = terminalSession {
                terminalRegistry.appendExitNoticeIfNeeded(
                    containerId: env.id,
                    generation: session.generation,
                    exitCode: code
                )
            }
        case .error:
            tactile.runEnded(succeeded: false)
        default:
            break
        }
    }

    func prepareScrollRestoreFromRegistry() {
        guard env.isRunning,
              let session = terminalRegistry.activeSession(for: env.id) else {
            return
        }
        let key = "\(env.id)#\(session.generation)"
        if restoredScrollKey != key {
            restoredScrollKey = key
            applySavedScrollState(for: session)
        }
        if let metrics = lastScrollMetrics {
            applyPendingScrollRestoreIfPossible(metrics: metrics)
        }
    }

    func applySavedScrollState(for session: TerminalSessionController) {
        if let saved = terminalRegistry.scrollState(for: env.id, generation: session.generation) {
            let currentEvicted = max(
                saved.observedEvictedLines,
                terminalRegistry.totalEvictedLines(for: env.id, generation: session.generation)
            )
            accountedEvictedLines = currentEvicted
            let adjustedY = TerminalSessionRegistry.adjustedScrollOffset(
                saved: saved,
                currentEvictedLines: currentEvicted,
                fallbackLineStride: estimatedLineStride
            )
            isPinnedToBottom = saved.isPinnedToBottom
            currentScrollOffsetY = adjustedY
            pendingScrollRestore = saved.isPinnedToBottom ? .bottom : .offset(adjustedY)
        } else {
            accountedEvictedLines = terminalRegistry.totalEvictedLines(for: env.id, generation: session.generation)
            isPinnedToBottom = true
            currentScrollOffsetY = 0
            pendingScrollRestore = renderedLines.isEmpty ? nil : .bottom
        }
    }

    @discardableResult
    func applyPendingScrollRestoreIfPossible(metrics: TerminalScrollMetrics) -> Bool {
        guard let restore = pendingScrollRestore else { return false }
        switch restore {
        case .offset(let targetY):
            guard !renderedLines.isEmpty, metrics.contentHeight > metrics.containerHeight else { return false }
            let clampedY = min(max(0, targetY), max(0, metrics.contentHeight - metrics.containerHeight))
            pendingScrollRestore = nil
            currentScrollOffsetY = clampedY
            scrollPosition.scrollTo(y: clampedY)
            return true
        case .bottom:
            guard !renderedLines.isEmpty, metrics.containerHeight > 0, metrics.contentHeight > 0 else { return false }
            pendingScrollRestore = nil
            if metrics.contentHeight > metrics.containerHeight {
                currentScrollOffsetY = max(0, metrics.contentHeight - metrics.containerHeight)
                scrollPosition.scrollTo(edge: .bottom)
            } else {
                currentScrollOffsetY = 0
            }
            return true
        }
    }

    func handleScrollGeometryChange(_ metrics: TerminalScrollMetrics) {
        lastScrollMetrics = metrics
        if applyPendingScrollRestoreIfPossible(metrics: metrics) {
            return
        }
        if pendingScrollRestore != nil {
            return
        }
        currentScrollOffsetY = max(0, metrics.visibleMinY)
        let distanceFromBottom = metrics.contentHeight - metrics.visibleMaxY
        if metrics.contentHeight <= metrics.containerHeight || distanceFromBottom <= 36 {
            if !isPinnedToBottom {
                isPinnedToBottom = true
                persistScrollState()
            }
        } else if isUserScrolling {
            if isPinnedToBottom { isPinnedToBottom = false }
            persistScrollState()
        }
    }

    func registerTerminalEscapeHandler() {
        let navRouter = router
        let prefersOverlayMaster = adaptiveMetrics.prefersOverlayMasterWhenExpanded
        let coveredByOverlay = isCoveredByOverlayMaster
        let isInputFocused = inputFocused
        navRouter.registerEscapeHandler(
            id: terminalEscapeId,
            priority: EscapeHandlerPriority.terminalFallback,
            tab: .environments
        ) { [weak navRouter] in
            guard let navRouter,
                  navRouter.effectiveActiveTab == .environments,
                  !navRouter.isGlobalSearchSuppressed,
                  navRouter.environmentPreviewFile == nil,
                  !coveredByOverlay,
                  isInputFocused,
                  inputFocused else { return false }
            if prefersOverlayMaster && !navRouter.isMasterCollapsed(for: .environments) {
                return false
            }
            guard env.isRunning,
                  let session = terminalSession,
                  session.state == .ready else { return false }
            sendRawBytes("\u{1B}")
            return true
        }
    }

    func persistScrollState(for containerId: String? = nil) {
        let targetId = containerId ?? env.id
        guard let session = terminalSession,
              terminalRegistry.activeSession(for: targetId) === session else { return }
        let evicted = terminalRegistry.totalEvictedLines(for: targetId, generation: session.generation)
        terminalRegistry.saveScrollState(
            TerminalSessionRegistry.ScrollState(
                isPinnedToBottom: isPinnedToBottom,
                scrollOffsetY: currentScrollOffsetY,
                observedEvictedLines: evicted,
                lineStride: estimatedLineStride
            ),
            for: targetId,
            generation: session.generation
        )
    }

    func submitCommandLine() {
        guard !isCoveredByOverlayMaster,
              !isSendingCommand,
              let session = terminalSession,
              session.state == .ready else { return }
        isSendingCommand = true
        let wasPinned = isPinnedToBottom
        isPinnedToBottom = true
        pendingScrollRestore = nil
        if !wasPinned {
            scrollPosition.scrollTo(edge: .bottom)
        }
        persistScrollState()
        let currentEnvId = env.id
        let capturedScope = terminalRegistry.scopeGeneration
        let submittedDraft = terminalRegistry.commandDraft(for: currentEnvId)
        terminalRegistry.clearCommandDraft(for: currentEnvId)
        let payload = submittedDraft + "\r"
        sendError = nil
        Task {
            defer { isSendingCommand = false }
            do {
                try await session.sendInput(payload)
            } catch {
                Self.logger.warning("Terminal sendInput failed: \(error.localizedDescription)")
                guard terminalRegistry.scopeGeneration == capturedScope,
                      terminalRegistry.activeSession(for: currentEnvId) === session else {
                    return
                }
                if terminalRegistry.commandDraft(for: currentEnvId).isEmpty && !submittedDraft.isEmpty {
                    terminalRegistry.setCommandDraft(submittedDraft, for: currentEnvId)
                }
                sendError = error.localizedDescription
                tactile.runEnded(succeeded: false)
            }
        }
    }

    func sendRawBytes(_ text: String) {
        guard let session = terminalSession, session.state == .ready else { return }
        let currentEnvId = env.id
        let capturedScope = terminalRegistry.scopeGeneration
        sendError = nil
        Task {
            do {
                try await session.sendInput(text)
            } catch {
                Self.logger.warning("Terminal sendInput failed: \(error.localizedDescription)")
                guard terminalRegistry.scopeGeneration == capturedScope,
                      terminalRegistry.activeSession(for: currentEnvId) === session else {
                    return
                }
                sendError = error.localizedDescription
                tactile.runEnded(succeeded: false)
            }
        }
    }

    func scheduleResize(for size: CGSize) {
        guard size.width > 40, size.height > 40 else { return }
        let charWidth = max(6.0, fontSize * 0.62)
        let lineHeight = max(12.0, fontSize * 1.38)
        let cols = max(20, Int((size.width - 24) / charWidth))
        let rows = max(6, Int((size.height - 20) / lineHeight))
        let clamped = TerminalProtocol.clampSize(cols: cols, rows: rows)
        guard clamped.cols != lastSentGrid.cols || clamped.rows != lastSentGrid.rows else { return }
        lastSentGrid = clamped

        resizeDebounceTask?.cancel()
        resizeDebounceTask = Task {
            do { try await Task.sleep(nanoseconds: 40_000_000) } catch { return }
            guard let session = terminalSession else { return }
            do {
                try await session.resize(cols: clamped.cols, rows: clamped.rows)
            } catch {
                Self.logger.debug("Terminal resize failed: \(error.localizedDescription)")
            }
        }
    }
}
