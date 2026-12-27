import Foundation

extension ChatSessionStore {
    // MARK: - Live Activity Projection

    public var liveActivityState: MochyRunActivityState? {
        guard let branchId = activeBranchId else { return nil }
        let title = lookupBranchTitle?(branchId) ?? "对话"
        if let pending = pendingQuestions.first(where: { $0.isPending }) {
            return MochyRunActivityState(
                branchId: branchId,
                title: title,
                phase: .waitingQuestion,
                statusText: pending.prompts.first?.text ?? "等待你的回复",
                startedAt: runStartedAt ?? Date(),
                updatedAt: Date(),
                hasPendingQuestion: true
            )
        }
        guard isStreaming else { return nil }
        let lastAssistant = messages.last(where: { $0.role == .assistant })
        if let activeTool = lastAssistant?.toolCalls.last(where: { $0.status == .running }) {
            return MochyRunActivityState(
                branchId: branchId,
                title: title,
                phase: .runningTool,
                statusText: "正在使用 \(activeTool.name)",
                activeToolName: activeTool.name,
                startedAt: runStartedAt ?? Date(),
                updatedAt: Date()
            )
        }
        if lastAssistant?.isReasoningStreaming == true {
            return MochyRunActivityState(
                branchId: branchId,
                title: title,
                phase: .thinking,
                statusText: "正在思考…",
                startedAt: runStartedAt ?? Date(),
                updatedAt: Date()
            )
        }
        return MochyRunActivityState(
            branchId: branchId,
            title: title,
            phase: .responding,
            statusText: "正在回复…",
            startedAt: runStartedAt ?? Date(),
            updatedAt: Date()
        )
    }

    // MARK: - Channel Actions (`composer.md` §1 & `runs.md` §7)

    public func switchChannel(channelId: String, from: String = "") async {
        await switchChannelNow(to: channelId, from: from)
    }

    // MARK: - Questions & Attachment Uploads

    public func answerQuestion(id: String, answers: QuestionAnswerPayload) async throws {
        try await api.answerQuestion(id: id, answers: answers)
        pendingQuestions.removeAll(where: { $0.id == id })
        visibleQuestionIds.remove(id)
        if visibleQuestionIds.isEmpty {
            stopPresenceLoop()
        }
    }

    public func setQuestionViewing(questionId: String, viewing: Bool) {
        if viewing {
            let inserted = visibleQuestionIds.insert(questionId).inserted
            if presenceTask == nil {
                startPresenceLoop()
            } else if inserted {
                Task { [weak self] in await self?.reportPresence(questionId: questionId, watching: true) }
            }
        } else {
            let removed = visibleQuestionIds.remove(questionId) != nil
            if visibleQuestionIds.isEmpty { stopPresenceLoop() }
            if removed {
                Task { [weak self] in await self?.reportPresence(questionId: questionId, watching: false) }
            }
        }
    }

    /// Normalizes and uploads an image attachment directly without mutating composer `pendingUploads`.
    public func uploadDirectImageAttachment(
        data: Data,
        filename: String,
        mimeType: String? = nil,
        utTypeIdentifier: String? = nil
    ) async throws -> MessageAttachment {
        let normalized = try ChatImageNormalizer.normalize(
            data: data, filename: filename, mimeType: mimeType, utTypeIdentifier: utTypeIdentifier
        )
        return try await uploader.upload(itemId: UUID(), normalized: normalized) { _ in }
    }

    public func stopRun() async {
        guard !isStopping else { return }
        let capturedAccount = currentAccountKey
        let capturedGen = openGeneration
        isStopping = true
        do {
            if let branchId = activeBranchId {
                try await api.cancelBranch(branchId: branchId)
            } else if let key = activeAdmitKey {
                try await api.stopRunByKey(key: key)
            }
        } catch {
            guard isCurrentScope(account: capturedAccount, generation: capturedGen) else { return }
            isStopping = false
            errorMessage = "停止尚未确认：\(error.localizedDescription)"
        }
    }

    public func continueRun(selection: RunOverrides? = nil) async {
        guard let branchId = activeBranchId else { return }
        let capturedAccount = currentAccountKey
        let capturedGen = openGeneration
        errorMessage = nil
        let admitKey = UUID().uuidString.lowercased()
        activeAdmitKey = admitKey
        isStreaming = true
        isStopping = false
        runStartedAt = Date()

        do {
            let admitted = try await api.continueBranch(branchId: branchId, key: admitKey, agent: selection)
            guard isCurrentScope(account: capturedAccount, generation: capturedGen) else { return }
            startStream(branchId: admitted.branch, fromRound: false, cursor: nil, runId: admitted.run)
        } catch {
            guard isCurrentScope(account: capturedAccount, generation: capturedGen) else { return }
            isStreaming = false
            activeAdmitKey = nil
            errorMessage = error.localizedDescription
        }
    }

    public func regenerate(
        fromNodeId: String? = nil,
        atNo: Int64 = 0,
        selection: RunOverrides? = nil
    ) async {
        guard let branchId = activeBranchId, !isStreaming else { return }
        let capturedAccount = currentAccountKey
        let capturedGen = openGeneration
        errorMessage = nil
        let admitKey = UUID().uuidString.lowercased()
        activeAdmitKey = admitKey
        isStreaming = true
        isStopping = false
        runStartedAt = Date()
        let resolvedNo: Int64
        if atNo > 0 {
            resolvedNo = atNo
        } else if let nodeId = fromNodeId,
                  let matched = messages.first(where: { $0.nodeId == nodeId || $0.id == nodeId })?.rowNo {
            resolvedNo = matched
        } else {
            resolvedNo = 0
        }

        do {
            let admitted = try await api.regenerateBranch(
                branchId: branchId,
                treeId: activeTreeId,
                atNo: resolvedNo > 0 ? resolvedNo : nil,
                key: admitKey,
                agent: selection
            )
            guard isCurrentScope(account: capturedAccount, generation: capturedGen) else { return }
            if admitted.branch != branchId {
                stopStream()
                openGeneration &+= 1
                let switchedGen = openGeneration
                clearStreamCursor()
                stopPresenceLoop()
                visibleQuestionIds.removeAll()
                pendingQuestions = []
                inboxItems = []
                latestTrouble = nil
                isStopping = false
                activeBranchId = admitted.branch
                loadedBranchId = admitted.branch
                reconciledBranchId = nil
                activeTreeId = admitted.tree
                activeAdmitKey = admitKey
                isStreaming = true
                runStartedAt = Date()
                onBranchOpened?(admitted.branch)
                messages = []
                await reconcileBranch(
                    branchId: admitted.branch,
                    expectedGen: switchedGen,
                    preservePendingInbox: true
                )
                guard isCurrentBranch(account: capturedAccount, generation: switchedGen, branchId: admitted.branch) else {
                    return
                }
            } else {
                activeBranchId = admitted.branch
                loadedBranchId = admitted.branch
                activeTreeId = admitted.tree
                onBranchOpened?(admitted.branch)
            }
            isStreaming = true
            runStartedAt = Date()
            startStream(branchId: admitted.branch, fromRound: false, cursor: nil, runId: admitted.run)
        } catch {
            guard isCurrentScope(account: capturedAccount, generation: capturedGen) else { return }
            isStreaming = false
            isStopping = false
            activeAdmitKey = nil
            errorMessage = error.localizedDescription
        }
    }

    @discardableResult
    public func forkAndSend(
        parentNodeId: String? = nil,
        fromRoot: Bool = false,
        text: String,
        attachments: [MessageAttachment] = [],
        selection: RunOverrides? = nil,
        forkParentId: String? = nil
    ) async -> Bool {
        guard let treeId = activeTreeId else { return false }
        let apiParentId: String? = fromRoot
            ? nil
            : (forkParentId.flatMap { $0.isEmpty ? nil : $0 } ?? parentNodeId)
        guard fromRoot || (apiParentId?.isEmpty == false) else { return false }
        let originBranchId = activeBranchId
        guard beginForkSubmission(forBranchId: originBranchId) else { return false }
        defer { endForkSubmission(forBranchId: originBranchId) }
        let capturedAccount = currentAccountKey
        let capturedGen = openGeneration
        let deliveredImageIds = Set(attachments.compactMap { $0.kind == "image" ? $0.id : nil })
        let deliveredFileIds = Set(attachments.compactMap { $0.kind == "file" ? $0.id : nil })
        errorMessage = nil
        let messageBody = ChatAPIClient.buildMessagePayload(text: text, attachments: attachments)

        return await withBackgroundTask("mochy.forkAndSend") {
            do {
                let admitted = try await api.forkTree(
                    treeId: treeId,
                    parentNodeId: apiParentId,
                    fromRoot: fromRoot,
                    key: UUID().uuidString.lowercased(),
                    message: messageBody,
                    agent: selection
                )
                guard isCurrentScope(account: capturedAccount, generation: capturedGen) else { return false }
                stopStream()
                openGeneration &+= 1
                let forkedGen = openGeneration
                clearStreamCursor()
                stopPresenceLoop()
                visibleQuestionIds.removeAll()
                pendingQuestions = []
                inboxItems = []
                latestTrouble = nil
                isStopping = false
                removeDeliveredUploads(imageIds: deliveredImageIds, fileIds: deliveredFileIds)
                activeBranchId = admitted.branch
                loadedBranchId = admitted.branch
                activeTreeId = admitted.tree
                onBranchOpened?(admitted.branch)
                guard await prepareMessagesForFork(
                    parentNodeId: parentNodeId ?? "",
                    branchId: admitted.branch,
                    text: text,
                    attachments: attachments,
                    account: capturedAccount,
                    generation: forkedGen,
                    forkParentId: forkParentId,
                    fromRoot: fromRoot
                ) else { return false }
                reconciledBranchId = admitted.branch
                isStreaming = true
                runStartedAt = Date()
                startStream(branchId: admitted.branch, fromRound: false, cursor: nil, runId: admitted.run)
                return true
            } catch {
                if error is CancellationError || !isCurrentScope(account: capturedAccount, generation: capturedGen) {
                    return false
                }
                errorMessage = error.localizedDescription
                return false
            }
        }
    }

    // MARK: - Scope Guards & Background Task Wrapping

    func isCurrentScope(account: String?, generation: UInt64) -> Bool {
        currentAccountKey == account && openGeneration == generation
    }

    func isCurrentBranch(account: String?, generation: UInt64, branchId: String) -> Bool {
        isCurrentScope(account: account, generation: generation) && activeBranchId == branchId
    }

    func clearStreamCursor() {
        activeRunId = nil; lastEventID = nil; lastStreamActivityAt = nil
    }

    func withBackgroundTask<T>(_ name: String, _ operation: () async throws -> T) async rethrows -> T {
        let token = beginBackgroundTask?(name)
        defer { if let token { endBackgroundTask?(token) } }
        return try await operation()
    }
}
