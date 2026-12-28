import Foundation

public struct AGUIStreamReducer: Equatable, Sendable {
    public var runInfo: AGUIRunInfo?
    public var messages: [ChatMessageItem]
    public var pendingQuestions: [PendingQuestionItem]
    public var deliveredInboxIDs: Set<String>
    public var withdrawnInboxIDs: Set<String>
    public var latestTrouble: RunTroubleState?
    public var latestEnvironmentFocus: StreamEnvironmentFocus?
    public var environmentFocusSeq: UInt64 = 0
    public var isRunning: Bool
    public var isReplaying: Bool
    public var needsStreamReset: Bool
    public var terminalOutcome: RunOutcomeStatus?
    public var lastEventID: String?

    private var activeReasoningParentID: String?
    private var reasoningToParent: [String: String] = [:]
    var toolCallToMessageID: [String: String] = [:]

    public init(
        messages: [ChatMessageItem] = [],
        pendingQuestions: [PendingQuestionItem] = []
    ) {
        self.messages = messages
        self.pendingQuestions = pendingQuestions
        self.deliveredInboxIDs = []
        self.withdrawnInboxIDs = []
        self.isRunning = false
        self.isReplaying = false
        self.needsStreamReset = false
    }

    public mutating func apply(sseEvent: SSEEvent) throws {
        if let id = sseEvent.id, !id.isEmpty {
            lastEventID = id
        }
        guard let data = sseEvent.data.data(using: .utf8) else { return }
        let event = try AGUIEventParser.parse(data: data)
        apply(event: event)
    }

    public mutating func apply(event: AGUIEvent) {
        switch event {
        case .runStarted(let info):
            runInfo = info
            isRunning = true
            terminalOutcome = nil
            needsStreamReset = false
            isReplaying = info.liveCursor != nil && !(info.liveCursor?.isEmpty ?? true)

        case .textMessageStart(let messageId, _):
            let idx = ensureAssistantMessage(id: messageId)
            messages[idx].isStreaming = true

        case .textMessageContent(let messageId, let delta):
            let idx = ensureAssistantMessage(id: messageId)
            messages[idx].isStreaming = true
            messages[idx].content += delta

        case .textMessageEnd(let messageId):
            if let idx = indexOfMessage(id: messageId) {
                messages[idx].isStreaming = false
            }

        case .reasoningStart(let messageId):
            let idx = ensureAssistantMessage(id: messageId)
            messages[idx].isStreaming = true
            messages[idx].isReasoningStreaming = true
            activeReasoningParentID = messageId

        case .reasoningMessageStart(let reasoningId):
            let parentId = resolveReasoningParent(for: reasoningId)
            reasoningToParent[reasoningId] = parentId
            let idx = ensureAssistantMessage(id: parentId)
            messages[idx].isStreaming = true
            messages[idx].isReasoningStreaming = true

        case .reasoningMessageContent(let reasoningId, let delta):
            let parentId = resolveReasoningParent(for: reasoningId)
            reasoningToParent[reasoningId] = parentId
            let idx = ensureAssistantMessage(id: parentId)
            messages[idx].isStreaming = true
            messages[idx].isReasoningStreaming = true
            messages[idx].reasoning += delta

        case .reasoningMessageEnd(let reasoningId):
            let parentId = resolveReasoningParent(for: reasoningId)
            if let idx = indexOfMessage(id: parentId) {
                messages[idx].isReasoningStreaming = false
            }

        case .reasoningEnd(let messageId):
            if let idx = indexOfMessage(id: messageId) {
                messages[idx].isReasoningStreaming = false
            }
            if activeReasoningParentID == messageId {
                activeReasoningParentID = nil
            }

        case .toolCallStart(let callId, let name, let parentId):
            let targetMsgId = (parentId?.isEmpty == false ? parentId! : nil)
                ?? lastAssistantMessageID()
                ?? "assistant-\(callId)"
            let idx = ensureAssistantMessage(id: targetMsgId)
            messages[idx].isStreaming = true
            toolCallToMessageID[callId] = targetMsgId
            if !messages[idx].toolCalls.contains(where: { $0.id == callId }) {
                messages[idx].toolCalls.append(
                    ToolCallItem(id: callId, name: name, status: .running)
                )
            }

        case .toolCallArgs(let callId, let delta):
            updateToolCall(callId: callId) { tool in
                tool.argumentsJSON += delta
            }

        case .toolCallEnd(let callId):
            updateToolCall(callId: callId) { tool in
                if tool.status == .running && tool.resultText != nil {
                    tool.status = .completed
                }
            }

        case .toolCallResult(_, let callId, let text, let images, let display):
            let displayJSON = display.flatMap { JSONValue.object($0).toJSONString() }
            let diff = extractDiffCounts(from: display)
            let isError = display?["is_error"]?.boolValue ?? false
            var resolvedToolName: String?
            updateToolCall(callId: callId) { tool in
                resolvedToolName = tool.name
                tool.resultText = text
                if !images.isEmpty {
                    tool.resultImages = images
                }
                if let displayJSON {
                    tool.displayJSON = displayJSON
                }
                if let added = diff.added {
                    tool.diffAdded = added
                }
                if let removed = diff.removed {
                    tool.diffRemoved = removed
                }
                tool.status = isError ? .failed : .completed
            }
            if !isError, let toolName = resolvedToolName,
               let focus = StreamEnvironmentFocus.parseToolResult(toolName: toolName, resultText: text) {
                latestEnvironmentFocus = focus
                environmentFocusSeq &+= 1
            }
            // Settle any pending question bound to this tool call.
            pendingQuestions.removeAll(where: { $0.toolCallId == callId })

        case .custom(let name, let value):
            applyCustom(name: name, value: value)

        case .runFinished(_, _, let cancelled):
            isRunning = false
            isReplaying = false
            terminalOutcome = cancelled ? .cancelled : .succeeded
            closeStreamingMessages(cancelled: cancelled)

        case .runError(let message, _):
            isRunning = false
            isReplaying = false
            terminalOutcome = .failed
            let trouble = RunTroubleState(
                kind: .error,
                title: "运行失败",
                detail: message
            )
            latestTrouble = trouble
            if let idx = lastAssistantIndex() {
                messages[idx].errorText = message
                messages[idx].isIncomplete = true
                messages[idx].trouble = trouble
            } else {
                messages.append(
                    ChatMessageItem(
                        id: "error-\(UUID().uuidString)",
                        role: .assistant,
                        isIncomplete: true,
                        errorText: message,
                        senderName: runInfo?.agentName,
                        senderModel: runInfo?.model,
                        senderMode: runInfo?.mode,
                        senderAgentId: runInfo?.agentId,
                        trouble: trouble
                    )
                )
            }
            closeStreamingMessages(cancelled: false, markFailed: true)
            pendingQuestions.removeAll()

        case .unknown:
            break
        }
    }

    // MARK: - Helpers

    private mutating func closeStreamingMessages(cancelled: Bool, markFailed: Bool = false) {
        activeReasoningParentID = nil
        for i in messages.indices {
            messages[i].isStreaming = false
            messages[i].isReasoningStreaming = false
            for j in messages[i].toolCalls.indices {
                if messages[i].toolCalls[j].status == .running {
                    messages[i].toolCalls[j].status = cancelled ? .aborted : (markFailed ? .failed : .completed)
                }
            }
        }
        if cancelled {
            // runs.md §2: remove completely empty assistant placeholder on stop.
            messages.removeAll { msg in
                msg.role == .assistant
                    && msg.content.isEmpty
                    && msg.reasoning.isEmpty
                    && msg.toolCalls.isEmpty
                    && msg.attachments.isEmpty
                    && msg.errorText == nil
            }
        }
    }

    private func resolveReasoningParent(for reasoningId: String) -> String {
        if let mapped = reasoningToParent[reasoningId] {
            return mapped
        }
        if reasoningId.hasSuffix(":reasoning") {
            return String(reasoningId.dropLast(":reasoning".count))
        }
        if let active = activeReasoningParentID {
            return active
        }
        return reasoningId
    }

    func indexOfMessage(id: String) -> Int? {
        messages.lastIndex(where: { $0.id == id || $0.nodeId == id })
    }

    func lastAssistantIndex() -> Int? {
        messages.lastIndex(where: { $0.role == .assistant && !$0.isSuperseded })
    }

    func lastAssistantMessageID() -> String? {
        lastAssistantIndex().map { messages[$0].id }
    }

    mutating func ensureAssistantMessage(id: String) -> Int {
        let resolvedId = id.isEmpty ? "assistant-\(messages.count)" : id
        if let existing = indexOfMessage(id: resolvedId) {
            return existing
        }
        let msg = ChatMessageItem(
            id: resolvedId,
            role: .assistant,
            isStreaming: true,
            senderName: runInfo?.agentName,
            senderModel: runInfo?.model,
            senderMode: runInfo?.mode,
            senderAgentId: runInfo?.agentId
        )
        messages.append(msg)
        return messages.count - 1
    }

    private mutating func updateToolCall(callId: String, mutate: (inout ToolCallItem) -> Void) {
        if let msgId = toolCallToMessageID[callId], let msgIdx = indexOfMessage(id: msgId),
           let toolIdx = messages[msgIdx].toolCalls.firstIndex(where: { $0.id == callId }) {
            mutate(&messages[msgIdx].toolCalls[toolIdx])
            return
        }
        for msgIdx in messages.indices.reversed() {
            if let toolIdx = messages[msgIdx].toolCalls.firstIndex(where: { $0.id == callId }) {
                toolCallToMessageID[callId] = messages[msgIdx].id
                mutate(&messages[msgIdx].toolCalls[toolIdx])
                return
            }
        }
    }
}
