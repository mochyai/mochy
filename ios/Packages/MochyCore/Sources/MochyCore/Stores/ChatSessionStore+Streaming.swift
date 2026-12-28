import Foundation
import os

private let chatStreamingLogger = Logger(subsystem: "ai.mochy.ios", category: "ChatSessionStore")

extension ChatSessionStore {
    // MARK: - Foreground & Network Recovery

    /// Reconnects the active branch event stream or reconciles its messages when returning to
    /// foreground or recovering from an offline network path, without tearing down a healthy live stream.
    public func handleForeground(networkRecovered: Bool = false) {
        guard case .ready = session.state, let branchId = activeBranchId else { return }
        if activeAdmitKey != nil && streamTask == nil && lastEventID == nil { return }
        if isStreaming || isBranchRunningInFeed?(branchId) == true {
            let hasLiveTask = streamTask.map { !$0.isCancelled } ?? false
            let isStale = lastStreamActivityAt.map {
                Date().timeIntervalSince($0) >= Self.streamStaleThresholdSeconds
            } ?? true
            if !networkRecovered && hasLiveTask && !isStale { return }
            let resumeCursor = lastEventID
            startStream(branchId: branchId, fromRound: resumeCursor == nil, cursor: resumeCursor, runId: activeRunId)
            return
        }
        let gen = openGeneration
        let account = currentAccountKey
        Task { [weak self] in
            guard let self, self.isCurrentBranch(account: account, generation: gen, branchId: branchId) else { return }
            await self.reconcileBranch(branchId: branchId, expectedGen: gen)
        }
    }

    // MARK: - Uploads

    func executeUpload(itemId: UUID, normalized: NormalizedChatImage) async -> MessageAttachment? {
        let capturedEpoch = accountScopeEpoch
        let capturedAccount = currentAccountKey
        return await withBackgroundTask("mochy.uploadImage") {
            do {
                let attachment = try await uploader.upload(itemId: itemId, normalized: normalized) { [weak self] progress in
                    guard let self, self.accountScopeEpoch == capturedEpoch, self.currentAccountKey == capturedAccount else { return }
                    self.updateUploadStatus(id: itemId, status: .uploading(progress: progress))
                }
                guard accountScopeEpoch == capturedEpoch, currentAccountKey == capturedAccount else { return nil }
                if let key = attachment.key { updateUploadStatus(id: itemId, status: .uploaded(s3Key: key)) }
                return attachment
            } catch {
                guard accountScopeEpoch == capturedEpoch, currentAccountKey == capturedAccount else { return nil }
                updateUploadStatus(id: itemId, status: .failed(error.localizedDescription))
                errorMessage = error.localizedDescription
                return nil
            }
        }
    }

    func executeFileUpload(itemId: UUID, data: Data, filename: String, mimeType: String) async -> MessageAttachment? {
        let capturedEpoch = accountScopeEpoch
        let capturedAccount = currentAccountKey
        updateFileUploadStatus(id: itemId, status: .uploading(progress: 0.35))
        return await withBackgroundTask("mochy.uploadFile") {
            do {
                let key = try await uploader.uploadRawFile(data: data, filename: filename, mimeType: mimeType)
                guard accountScopeEpoch == capturedEpoch, currentAccountKey == capturedAccount else { return nil }
                updateFileUploadStatus(id: itemId, status: .uploaded(s3Key: key))
                return MessageAttachment(
                    id: itemId.uuidString, kind: "file", key: key,
                    mimeType: mimeType, filename: filename, size: Int64(data.count)
                )
            } catch {
                guard accountScopeEpoch == capturedEpoch, currentAccountKey == capturedAccount else { return nil }
                updateFileUploadStatus(id: itemId, status: .failed(error.localizedDescription))
                errorMessage = error.localizedDescription
                return nil
            }
        }
    }

    // MARK: - Branch Reconciliation

    func reconcileBranch(branchId: String, expectedGen: UInt64, preservePendingInbox: Bool = false) async {
        let expectedAccount = currentAccountKey
        let fetchStartCacheSeq = queuedFileCacheMutationSeq
        let fetchStartInboxSeq = inboxMutationSeq
        do {
            async let msgsTask = api.fetchBranchMessages(branchId: branchId)
            async let questionsTask = api.fetchPendingQuestions(branchId: branchId)
            async let inboxTask = api.fetchBranchInbox(branchId: branchId)

            let (fetched, questions, inbox) = try await (msgsTask, questionsTask, inboxTask)
            guard isCurrentBranch(account: expectedAccount, generation: expectedGen, branchId: branchId) else { return }

            if let tree = fetched.treeId, !tree.isEmpty { activeTreeId = tree }
            reconcileMessages(with: fetched.messages)
            pendingQuestions = questions
            let previousBranchInbox = inboxItems.filter { $0.branchId.isEmpty || $0.branchId == branchId }
            let nonQueuedServerIds = Set(inbox.filter { $0.status != "queued" }.map(\.item))
            let nonQueuedServerKeys = Set(inbox.filter { $0.status != "queued" }.compactMap(\.key).filter { !$0.isEmpty })
            var mergedInbox = inbox.filter { $0.status == "queued" && !isSettledInboxItem($0) }
            let inboxMutatedDuringFetch = inboxMutationSeq != fetchStartInboxSeq
            if preservePendingInbox || inboxMutatedDuringFetch {
                let extra = inboxItems.filter { local in
                    guard (local.branchId.isEmpty || local.branchId == branchId),
                          local.status == "queued",
                          !isSettledInboxItem(local),
                          !nonQueuedServerIds.contains(local.item),
                          !(local.key.map { nonQueuedServerKeys.contains($0) } ?? false),
                          !mergedInbox.contains(where: { $0.item == local.item }) else {
                        return false
                    }
                    if preservePendingInbox { return true }
                    return (inboxItemAddedSeqById[local.item] ?? 0) > fetchStartInboxSeq
                }
                mergedInbox.append(contentsOf: extra)
            }
            pruneCachedQueuedFilesAfterReconcile(
                branchId: branchId, previousItems: previousBranchInbox,
                fetchedInbox: inbox, mergedInbox: mergedInbox,
                fetchStartCacheSeq: fetchStartCacheSeq
            )
            let activeMergedIds = Set(mergedInbox.map(\.item))
            inboxItemAddedSeqById = inboxItemAddedSeqById.filter { activeMergedIds.contains($0.key) }
            inboxItems = attachCachedQueuedFiles(to: mergedInbox)
            loadedBranchId = branchId
            reconciledBranchId = branchId

            if let accountKey = currentAccountKey {
                conversationCache.write(accountKey: accountKey, branchId: branchId, messages: messages, to: userDefaults)
            }
            if !visibleQuestionIds.isEmpty && presenceTask == nil {
                startPresenceLoop()
            }
        } catch let apiErr as MochyAPIError where apiErr.isNotFound {
            guard isCurrentBranch(account: expectedAccount, generation: expectedGen, branchId: branchId) else { return }
            errorMessage = "该对话已被删除"
        } catch let apiErr as MochyAPIError where apiErr.isForbidden {
            guard isCurrentBranch(account: expectedAccount, generation: expectedGen, branchId: branchId) else { return }
            errorMessage = "无权访问该会话"
        } catch {
            if error is CancellationError || Task.isCancelled || (error as? URLError)?.code == .cancelled {
                if isCurrentBranch(account: expectedAccount, generation: expectedGen, branchId: branchId),
                   reconciledBranchId != branchId {
                    loadedBranchId = nil
                }
                return
            }
            if isCurrentBranch(account: expectedAccount, generation: expectedGen, branchId: branchId) && messages.isEmpty {
                errorMessage = error.localizedDescription
            }
        }
    }

    private func reconcileMessages(with loaded: [ChatMessageItem]) {
        let priorTail = messages.last
        var merged = loaded
        if let priorTail, let errText = priorTail.errorText, !errText.isEmpty {
            if let lastLoaded = merged.last, lastLoaded.id == priorTail.id {
                merged[merged.count - 1].errorText = errText
                merged[merged.count - 1].trouble = priorTail.trouble
            } else if merged.count < messages.count {
                merged.append(priorTail)
            }
        }
        messages = merged
    }

    func prepareMessagesForFork(
        parentNodeId: String, branchId: String, text: String, attachments: [MessageAttachment],
        account: String?, generation: UInt64, forkParentId: String? = nil, fromRoot: Bool = false
    ) async -> Bool {
        let hasNew = !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || !attachments.isEmpty
        let makeUserMsg = { ChatMessageItem(id: "fork-\(UUID().uuidString.lowercased())", branchId: branchId, role: .user, content: text, attachments: attachments) }
        if fromRoot {
            messages = hasNew ? [makeUserMsg()] : []
            return true
        }
        if let anchor = forkParentId {
            if anchor.isEmpty {
                messages = hasNew ? [makeUserMsg()] : []
                return true
            }
            if let idx = messages.lastIndex(where: { $0.nodeId == anchor || $0.id == anchor }) {
                messages = Array(messages[...idx]) + (hasNew ? [makeUserMsg()] : [])
                return true
            }
        } else if let idx = messages.lastIndex(where: { $0.nodeId == parentNodeId || $0.id == parentNodeId }) {
            let prefix = (hasNew && messages[idx].role == .user) ? Array(messages[..<idx]) : Array(messages[...idx])
            messages = prefix + (hasNew ? [makeUserMsg()] : [])
            return true
        }
        messages = []
        await reconcileBranch(branchId: branchId, expectedGen: generation)
        return isCurrentBranch(account: account, generation: generation, branchId: branchId)
    }

    // MARK: - AG-UI 1.0 Stream Reconnect Loop

    private func progressMarker(_ r: AGUIStreamReducer) -> [Int] {
        var content = 0, reasoning = 0, attachments = 0, tools = 0, args = 0, results = 0, resultImages = 0
        for msg in r.messages {
            content += msg.content.utf8.count
            reasoning += msg.reasoning.utf8.count
            attachments += msg.attachments.count
            tools += msg.toolCalls.count
            for tool in msg.toolCalls {
                args += tool.argumentsJSON.utf8.count
                results += tool.resultText?.utf8.count ?? 0
                resultImages += tool.resultImages.count
            }
        }
        return [r.messages.count, content, reasoning, attachments, tools, args, results, resultImages,
                r.pendingQuestions.count, r.deliveredInboxIDs.count, r.withdrawnInboxIDs.count]
    }

    func startStream(branchId: String, fromRound: Bool, cursor: String?, runId: String? = nil) {
        stopStream()
        isStreaming = true
        activeRunId = runId
        lastEventID = cursor
        lastAppliedReducerEnvFocusSeq = 0
        lastStreamActivityAt = Date()
        if runStartedAt == nil { runStartedAt = Date() }

        let gen = openGeneration
        let account = currentAccountKey
        streamGeneration &+= 1
        let thisStreamGen = streamGeneration
        streamTask = Task { [weak self] in
            guard let self else { return }
            defer { if self.streamGeneration == thisStreamGen { self.streamTask = nil } }
            var currentCursor = cursor
            var useFromRound = fromRound
            var reducer = AGUIStreamReducer(messages: self.messages, pendingQuestions: self.pendingQuestions)
            var reconnectAttempts = 0
            var consecutiveStreamResets = 0
            let maxAttempts = 8
            let stopRunState = {
                if self.isCurrentScope(account: account, generation: gen) {
                    self.isStreaming = false
                    self.isStopping = false
                    self.activeAdmitKey = nil
                }
            }

            while !Task.isCancelled && self.isCurrentScope(account: account, generation: gen) {
                var hitStreamReset = false
                do {
                    let stream = try self.api.streamBranchEvents(
                        branchId: branchId, fromRound: useFromRound, cursor: currentCursor,
                        runId: self.activeRunId ?? runId, sseClient: self.sseClient
                    )
                    for try await sseEvent in stream {
                        if Task.isCancelled || !self.isCurrentScope(account: account, generation: gen) { return }
                        self.lastStreamActivityAt = Date()
                        let before = self.progressMarker(reducer)
                        var applySucceeded = false
                        do {
                            try reducer.apply(sseEvent: sseEvent)
                            applySucceeded = true
                        } catch {
                            chatStreamingLogger.debug("Ignoring malformed AG-UI SSE event: \(error.localizedDescription)")
                        }
                        if applySucceeded, !reducer.needsStreamReset, self.progressMarker(reducer) != before {
                            reconnectAttempts = 0
                            consecutiveStreamResets = 0
                        }
                        if let eventID = reducer.lastEventID, !eventID.isEmpty {
                            currentCursor = eventID
                            self.lastEventID = eventID
                        }
                        if let infoRunId = reducer.runInfo?.runId, !infoRunId.isEmpty {
                            self.activeRunId = infoRunId
                        }
                        self.applyReducerState(reducer)
                        if reducer.needsStreamReset { hitStreamReset = true; break }
                        if reducer.terminalOutcome != nil {
                            self.finishStream(branchId: branchId, reducer: reducer, expectedAccount: account, expectedGen: gen)
                            return
                        }
                    }
                    reducer.needsStreamReset = false
                } catch MochyAPIError.notAuthenticated {
                    stopRunState()
                    return
                } catch let sseErr as SSEError {
                    if case .httpStatus(let code, _) = sseErr, code == 401 || code == 403 || code == 404 {
                        stopRunState()
                        if self.isCurrentScope(account: account, generation: gen) {
                            if code == 404 { await self.reconcileBranch(branchId: branchId, expectedGen: gen) }
                            else if code == 403 { self.errorMessage = "无权访问该会话" }
                        }
                        return
                    }
                } catch {
                    if Task.isCancelled { return }
                }

                if hitStreamReset { consecutiveStreamResets += 1 }
                reconnectAttempts += 1
                if reconnectAttempts > maxAttempts || consecutiveStreamResets > maxAttempts {
                    stopRunState()
                    if self.isCurrentScope(account: account, generation: gen) {
                        await self.reconcileBranch(branchId: branchId, expectedGen: gen)
                    }
                    return
                }
                let delayMs = min(500 * (1 << min(reconnectAttempts - 1, 3)), 4000)
                useFromRound = (currentCursor == nil)
                do { try await Task.sleep(for: .milliseconds(delayMs)) } catch { return }
            }
        }
    }

    func applyReducerState(_ reducer: AGUIStreamReducer) {
        messages = reducer.messages
        pendingQuestions = reducer.pendingQuestions
        latestTrouble = reducer.latestTrouble
        if reducer.environmentFocusSeq != lastAppliedReducerEnvFocusSeq,
           let envFocus = reducer.latestEnvironmentFocus {
            lastAppliedReducerEnvFocusSeq = reducer.environmentFocusSeq
            liveEnvironmentFocus = envFocus
            liveEnvironmentFocusSeq &+= 1
        }
        if !reducer.deliveredInboxIDs.isEmpty {
            deliveredInboxItemIds.formUnion(reducer.deliveredInboxIDs)
        }
        if !reducer.withdrawnInboxIDs.isEmpty {
            for itemId in reducer.withdrawnInboxIDs { markItemRecalled(itemId) }
        }
        if !reducer.deliveredInboxIDs.isEmpty || !reducer.withdrawnInboxIDs.isEmpty {
            let settled = reducer.deliveredInboxIDs.union(reducer.withdrawnInboxIDs)
            pruneCachedQueuedFileAttachments(for: settled)
            let before = inboxItems.count
            inboxItems.removeAll(where: { settled.contains($0.item) || isItemRecalled($0.item) })
            for id in settled { inboxItemAddedSeqById.removeValue(forKey: id) }
            if inboxItems.count != before { inboxMutationSeq &+= 1 }
        }
        if !visibleQuestionIds.isEmpty && !pendingQuestions.isEmpty && presenceTask == nil {
            startPresenceLoop()
        }
    }

    func finishStream(branchId: String, reducer: AGUIStreamReducer, expectedAccount: String?, expectedGen: UInt64) {
        guard isCurrentScope(account: expectedAccount, generation: expectedGen) else { return }
        isStreaming = false
        isStopping = false
        activeAdmitKey = nil
        clearStreamCursor()
        if let outcome = reducer.terminalOutcome {
            onRunEnded?(reducer.runInfo?.runId ?? "", outcome)
        }
        Task { [weak self] in
            guard let self, self.isCurrentBranch(account: expectedAccount, generation: expectedGen, branchId: branchId) else { return }
            await self.reconcileBranch(branchId: branchId, expectedGen: expectedGen)
        }
    }

    func stopStream() {
        streamGeneration &+= 1
        streamTask?.cancel()
        streamTask = nil
        isStreaming = false
    }

    // MARK: - Per-Question Presence Heartbeat (`runs.md` §6)

    func startPresenceLoop() {
        stopPresenceLoop()
        guard !visibleQuestionIds.isEmpty else { return }
        presenceTask = Task { [weak self] in
            guard let self else { return }
            while !Task.isCancelled && !self.visibleQuestionIds.isEmpty {
                let ids = self.pendingQuestions.filter { $0.isPending && self.visibleQuestionIds.contains($0.id) }.map(\.id)
                for id in ids { await self.reportPresence(questionId: id, watching: true) }
                do { try await Task.sleep(for: self.presenceInterval) } catch { return }
            }
        }
    }

    func stopPresenceLoop() { presenceTask?.cancel(); presenceTask = nil }

    func reportPresence(questionId: String, watching: Bool) async {
        presenceSeq &+= 1
        await api.sendQuestionPresence(questionId: questionId, clientId: presenceClientID, watching: watching, seq: presenceSeq)
    }
}
